// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package conformance

import (
	"bufio"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

// Task checks a TaskRunner against testdata/task.jsonl, the recorded output of
// one real turn of session, whose answer holds answer.
func Task(t *testing.T, a adapter.TaskRunner, session, answer string) {
	t.Helper()
	const prompt = "-the prompt"
	seen := map[string]adapter.Access{}
	for _, access := range []adapter.Access{adapter.ReadOnly, adapter.Write, adapter.Full} {
		spec, err := a.TaskCommand(adapter.TaskOptions{Dir: "/w", SessionID: session, Access: access})
		if errors.Is(err, adapter.ErrNotSupported) && access != adapter.Full {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if spec.Cmd == "" || spec.Dir != "/w" || !slices.Contains(spec.Args, session) {
			t.Errorf("access %d: %+v does not continue %s in /w", access, spec, session)
		}
		argv := strings.Join(spec.Args, " ")
		bad := []string{prompt}
		if access != adapter.Full {
			bad = append(bad, "dangerous", "bypass", "danger-full-access", "--auto")
		}
		for _, b := range bad {
			if strings.Contains(argv, b) {
				t.Errorf("access %d: %q in %s", access, b, argv)
			}
		}
		if other, dup := seen[argv]; dup {
			t.Errorf("access %d runs the same command as access %d", access, other)
		}
		seen[argv] = access
	}

	f, err := os.Open("testdata/task.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	var id, last, result string
	var tools, done int
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		ev := a.ParseTaskEvent(sc.Bytes())
		if ev.SessionID != "" {
			id = ev.SessionID
		}
		if ev.Text != "" {
			last = ev.Text
		}
		if ev.Tool != nil {
			tools++
			if ev.Tool.Name == "" {
				t.Errorf("a tool without a name: %s", sc.Bytes())
			}
		}
		if ev.Done {
			done++
			result = ev.Result
			if ev.Err != "" {
				t.Errorf("a turn that ended well reports %q", ev.Err)
			}
		}
	}
	if result == "" {
		result = last
	}
	if id != session || done != 1 || tools == 0 || !strings.Contains(result, answer) {
		t.Errorf("session %q, done %d, %d tools, answer %q", id, done, tools, result)
	}
	for _, junk := range []string{"", "not json", `{"type":1}`, "[]", "null"} {
		if ev := a.ParseTaskEvent([]byte(junk)); ev.Done {
			t.Errorf("%q ends the turn", junk)
		}
	}
}
