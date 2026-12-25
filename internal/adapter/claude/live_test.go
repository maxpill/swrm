// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package claude

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
)

func writeLive(t *testing.T, home string, pid int, body string) {
	t.Helper()
	dir := filepath.Join(home, "sessions")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("%d.json", pid)), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestLiveReadsOnlyRunningSessions(t *testing.T) {
	home := t.TempDir()
	start := "Tue Dec 22 10:25:18 2026"
	at, _ := adapter.ParseStart(start)
	for pid, status := range map[int]string{1: "busy", 2: "waiting", 3: "idle", 4: "shell", 5: "busy", 6: "busy"} {
		writeLive(t, home, pid, fmt.Sprintf(`{"pid":%d,"sessionId":"s%d","cwd":"/w","procStart":%q,"status":%q,"waitingFor":"input needed","statusUpdatedAt":1797935282561}`, pid, pid, start, status))
	}
	writeLive(t, home, 8, fmt.Sprintf(`{"pid":8,"sessionId":"s8","entrypoint":"sdk-cli","procStart":%q,"status":"busy"}`, start))
	writeLive(t, home, 7, `{"pid":7,"sess`)
	if err := os.WriteFile(filepath.Join(home, "sessions", "1.abc.key"), []byte("secret"), 0o000); err != nil {
		t.Fatal(err)
	}
	var procs []adapter.Process
	for pid := 1; pid <= 4; pid++ {
		procs = append(procs, adapter.Process{PID: pid, TTY: "/dev/ttys001", Start: at})
	}
	// 5 has gone; 6 is another program that got its pid; 7 is half-written; 8 is a claude -p.
	procs = append(procs, adapter.Process{PID: 6, Start: at.Add(time.Hour)}, adapter.Process{PID: 7, Start: at}, adapter.Process{PID: 8, Start: at})
	got, err := (&Adapter{Home: home}).Live(t.Context(), procs)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]adapter.LiveState{"s1": adapter.LiveWorking, "s2": adapter.LiveWaiting, "s3": adapter.LiveIdle, "s4": adapter.LiveUnknown}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for _, s := range got {
		if s.State != want[s.ID] || s.TTY != "/dev/ttys001" || s.Since.IsZero() {
			t.Errorf("%+v, want state %s", s, want[s.ID])
		}
		if (s.Reason != "") != (s.State == adapter.LiveWaiting) {
			t.Errorf("reason %q on %s", s.Reason, s.State)
		}
	}
}

func TestLiveWithoutADateUsesTheSessionStart(t *testing.T) {
	at := time.Now().Truncate(time.Second)
	r := liveRecord{ProcStart: "123456", StartedAt: at.Add(3 * time.Second).UnixMilli()}
	if !r.startedAs(adapter.Process{Start: at}) || r.startedAs(adapter.Process{Start: at.Add(-time.Hour)}) {
		t.Error("startedAs misjudged a record without a date")
	}
}

func TestLiveWithoutARegistryIsEmpty(t *testing.T) {
	if got, err := (&Adapter{Home: t.TempDir()}).Live(t.Context(), nil); err != nil || len(got) != 0 {
		t.Errorf("%v, %v", got, err)
	}
}
