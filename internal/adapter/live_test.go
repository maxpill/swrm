// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package adapter

import "testing"

func TestParseProcesses(t *testing.T) {
	out := "13862 ttys000  Tue Dec 22 10:25:18 2026     /bin/claude -r  x\n" +
		"  9 ??       Tue Dec  1 01:02:03 2026     codex app-server\n" +
		"garbage\n"
	got := parseProcesses(out)
	if len(got) != 2 {
		t.Fatalf("parsed %d rows: %+v", len(got), got)
	}
	want, _ := ParseStart("Tue Dec 22 10:25:18 2026")
	if p := got[0]; p.PID != 13862 || p.TTY != "/dev/ttys000" || !p.Start.Equal(want) || p.Command != "/bin/claude -r x" {
		t.Errorf("first row = %+v", p)
	}
	if got[1].TTY != "" || got[1].Start.Day() != 1 {
		t.Errorf("second row = %+v", got[1])
	}
}

func TestProcessesListsThisOne(t *testing.T) {
	procs, err := Processes(t.Context())
	if err != nil || len(procs) == 0 {
		t.Fatalf("%d processes, %v", len(procs), err)
	}
}
