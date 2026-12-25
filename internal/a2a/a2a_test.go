// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package a2a

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/adapter/claude"
	"github.com/maxpill/swrm/internal/testenv"
)

func TestMain(m *testing.M) {
	os.Exit(testenv.Run(m))
}

const okTurn = `cat > stdin; echo "$@" > argv
echo '{"type":"assistant","session_id":"s1","message":{"content":[{"type":"tool_use","name":"Read","input":{"file_path":"a.go"}}]}}'
echo '{"type":"result","subtype":"success","session_id":"s1","result":"hello"}'`

type server struct {
	*httptest.Server
	dir  string
	stop func()
	wait func()
}

// serve offers a claude that runs script.
func serve(t *testing.T, script string) server {
	t.Helper()
	adapter.Reset([]adapter.Adapter{claude.New()})
	t.Cleanup(func() { adapter.Reset(nil) })
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	t.Setenv("SWRM_HOME", t.TempDir())
	token, err := ServerToken()
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(t.Context())
	s := server{dir: t.TempDir(), stop: stop}
	h, wait := newHandler(ctx, Config{CLI: "claude", Dir: s.dir, Timeout: time.Minute, Token: token, Version: "1", Log: func(string) {}})
	s.Server, s.wait = httptest.NewServer(h), wait
	t.Cleanup(func() { stop(); wait(); s.Close() })
	return s
}

func quiet(string) {}

func (s server) read(name string) string {
	data, _ := os.ReadFile(filepath.Join(s.dir, name))
	return string(data)
}

func TestAskAndContinue(t *testing.T) {
	s := serve(t, okTurn)
	var notes []string
	text, id, err := Ask(t.Context(), s.URL, "", "do it", func(n string) { notes = append(notes, n) })
	if err != nil || text != "hello" || id == "" {
		t.Fatalf("%q %q %v", text, id, err)
	}
	if len(notes) != 1 || notes[0] != "Read a.go" {
		t.Errorf("notes %q", notes)
	}
	if s.read("stdin") != "do it" || strings.Contains(s.read("argv"), "--resume") {
		t.Errorf("first turn: %q %q", s.read("stdin"), s.read("argv"))
	}
	text, again, err := Ask(t.Context(), s.URL, id, "and now", quiet)
	if err != nil || text != "hello" || again != id {
		t.Fatalf("%q %q %v", text, again, err)
	}
	if !strings.Contains(s.read("argv"), "--resume s1") {
		t.Errorf("second turn: %q", s.read("argv"))
	}
	if _, _, err := Ask(t.Context(), s.URL, "from-before-a-restart", "x", quiet); err == nil || !strings.Contains(err.Error(), "unknown contextId") {
		t.Errorf("an unknown conversation started over: %v", err)
	}
}

func TestAFailedTaskIsAnError(t *testing.T) {
	s := serve(t, `echo '{"type":"result","subtype":"success","is_error":true,"session_id":"s1","result":"limit reached"}'`)
	if _, id, err := Ask(t.Context(), s.URL, "", "x", quiet); err == nil || !strings.Contains(err.Error(), "limit reached") || id == "" {
		t.Fatalf("%q %v", id, err)
	}
}

const hang = `echo $$ > pid; echo '{"type":"system","session_id":"s1"}'; exec sleep 60`

func (s server) pid(t *testing.T) int {
	t.Helper()
	for range 100 {
		if pid, err := strconv.Atoi(strings.TrimSpace(s.read("pid"))); err == nil {
			return pid
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatal("the task never started")
	return 0
}

func gone(t *testing.T, pid int) {
	t.Helper()
	for range 100 {
		if syscall.Kill(pid, 0) != nil {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Error("the task still runs")
}

func TestGivingUpCancelsTheTask(t *testing.T) {
	s := serve(t, hang)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		_, _, err := Ask(ctx, s.URL, "", "x", quiet)
		done <- err
	}()
	pid := s.pid(t)
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
	gone(t, pid)
}

func TestStoppingTheServerStopsItsTasks(t *testing.T) {
	s := serve(t, hang)
	done := make(chan struct{})
	go func() {
		_, _, _ = Ask(t.Context(), s.URL, "", "x", quiet)
		close(done)
	}()
	pid := s.pid(t)
	s.stop()
	s.wait()
	if syscall.Kill(pid, 0) == nil {
		t.Error("wait returned while a task ran")
	}
	<-done
}

func TestTheServerRefuses(t *testing.T) {
	s := serve(t, "touch ran; "+okTurn)
	token, _ := readToken()
	const body = `{"jsonrpc":"2.0","id":1,"method":"SendMessage","params":{"message":{"messageId":"m","role":"ROLE_USER","parts":[{"text":"x"}]}}}`
	send := func(edit func(*http.Request)) int {
		req, _ := http.NewRequest("POST", s.URL+"/", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		edit(req)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		return resp.StatusCode
	}
	for name, tc := range map[string]struct {
		edit func(*http.Request)
		want int
	}{
		"no token":    {func(r *http.Request) { r.Header.Del("Authorization") }, 401},
		"wrong token": {func(r *http.Request) { r.Header.Set("Authorization", "Bearer no") }, 401},
		"rebound dns": {func(r *http.Request) { r.Host = "evil.example:7420" }, 403},
		"a web page":  {func(r *http.Request) { r.Header.Set("Origin", "http://127.0.0.1") }, 403},
	} {
		if got := send(tc.edit); got != tc.want {
			t.Errorf("%s: %d, want %d", name, got, tc.want)
		}
	}
	if s.read("stdin") != "" {
		t.Fatal("a refused request ran a task")
	}
	if got := send(func(*http.Request) {}); got != 200 {
		t.Errorf("a good request: %d", got)
	}
}

func TestTheCardSaysNothingPrivate(t *testing.T) {
	s := serve(t, okTurn)
	resp, err := http.Get(s.URL + "/.well-known/agent-card.json")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, _ := io.ReadAll(resp.Body)
	token, _ := readToken()
	if strings.Contains(string(data), s.dir) || strings.Contains(string(data), token) {
		t.Errorf("%s", data)
	}
	var c a2a.AgentCard
	if err := json.Unmarshal(data, &c); err != nil || c.SupportedInterfaces[0].URL != s.URL+"/" {
		t.Errorf("%v %s", err, data)
	}
}

func TestTheTokenStaysWithTheServerTheUserNamed(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	if _, err := ServerToken(); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(TokenPath()); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("token file %v %v", st, err)
	}
	var leaked string
	other := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { leaked = r.Header.Get("Authorization") }))
	defer other.Close()
	var reply http.HandlerFunc
	named := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { reply(w, r) }))
	defer named.Close()

	cardFor := func(url string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.Method == "POST" {
				http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
				return
			}
			_ = json.NewEncoder(w).Encode(card(Config{CLI: "claude"}, url))
		}
	}
	reply = cardFor(other.URL)
	if _, _, err := Ask(t.Context(), named.URL, "", "x", quiet); err == nil || !strings.Contains(err.Error(), "another address") {
		t.Error(err)
	}
	reply = cardFor(named.URL)
	if _, _, err := Ask(t.Context(), named.URL, "", "x", quiet); err == nil {
		t.Error("a redirect was followed")
	}
	if leaked != "" {
		t.Error("the token reached another server")
	}

	for _, bad := range []string{"http://example.com", "file:///etc/passwd", "nope"} {
		if _, err := parseEndpoint(bad); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
	far, _ := parseEndpoint("https://example.com")
	if tok, err := clientToken(far); tok != "" || err != nil {
		t.Errorf("this machine's token goes to %s", far)
	}
	t.Setenv(TokenEnv, "theirs")
	if tok, _ := clientToken(far); tok != "theirs" {
		t.Error("$" + TokenEnv + " ignored")
	}
	if tok, _ := ServerToken(); tok != "theirs" || os.Getenv(TokenEnv) != "" {
		t.Error("the server's agents inherit the token")
	}
}
