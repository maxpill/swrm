// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package doctor

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Doctor warns when Claude Code's transcript retention is left at its default, which deletes old transcripts.
func TestRetentionWarnsOnTheDefault(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "settings.json"), []byte(`{"model":"opus"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	got := retentionChecks(home, nil)
	if len(got) != 1 || got[0].Status != Warn || !strings.Contains(got[0].Detail, "cleanupPeriodDays") {
		t.Fatalf("got %+v, want one warning naming cleanupPeriodDays", got)
	}

	if err := os.WriteFile(filepath.Join(home, "settings.json"), []byte(`{"cleanupPeriodDays":36500}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := retentionChecks(home, nil); got[0].Status != OK {
		t.Errorf("got %+v, want OK once retention is set", got)
	}
}

// Claude Code's minimum is 1: 0 is a schema error, and a settings file with
// one does not load at all — hooks included.
func TestRetentionWarnsOnAnInvalidPeriod(t *testing.T) {
	home := t.TempDir()
	for _, v := range []string{"0", "-5"} {
		if err := os.WriteFile(filepath.Join(home, "settings.json"), []byte(`{"cleanupPeriodDays":`+v+`}`), 0o600); err != nil {
			t.Fatal(err)
		}
		got := retentionChecks(home, nil)
		if len(got) != 1 || got[0].Status != Warn || !strings.Contains(got[0].Detail, "cleanupPeriodDays") {
			t.Errorf("cleanupPeriodDays %s: %+v", v, got)
		}
	}
}
