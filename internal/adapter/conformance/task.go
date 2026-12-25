// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package conformance

import (
	"bufio"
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
	var argv [2]string
	for i, write := range []bool{false, true} {
		spec, err := a.TaskCommand(adapter.TaskOptions{Dir: "/w", SessionID: session, Write: write})
		if err != nil {
			t.Fatal(err)
		}
		if spec.Cmd == "" || spec.Dir != "/w" || !slices.Contains(spec.Args, session) {
			t.Errorf("write=%v: %+v does not continue %s in /w", write, spec, session)
		}
		argv[i] = strings.Join(spec.Args, " ")
		for _, bad := range []string{"dangerous", "bypass", "danger-full-access", prompt} {
			if strings.Contains(argv[i], bad) {
				t.Errorf("write=%v: %q in %s", write, bad, argv[i])
			}
		}
	}
	if argv[0] == argv[1] {
		t.Error("a read-only task runs the same command as a writing one")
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
