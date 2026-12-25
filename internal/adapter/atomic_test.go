// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package adapter

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWriteLinesAtomicIsPrivate(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.jsonl")
	if err := WriteLinesAtomic(p, [][]byte{[]byte(`{"a":1}`), []byte(`{"b":2}`)}); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(p)
	st, _ := os.Stat(p)
	if string(data) != "{\"a\":1}\n{\"b\":2}\n" || st.Mode().Perm() != 0o600 {
		t.Fatalf("got %q mode %v", data, st.Mode().Perm())
	}
	if m, _ := filepath.Glob(filepath.Join(filepath.Dir(p), ".swrm-*")); len(m) != 0 {
		t.Fatalf("temp files left behind: %v", m)
	}
}

func TestEnvValueLastWins(t *testing.T) {
	env := []string{"A=1", "B=x=y", "A=2"}
	if v, ok := EnvValue(env, "A"); !ok || v != "2" {
		t.Errorf("A = %q %v", v, ok)
	}
	if v, ok := EnvValue(env, "B"); !ok || v != "x=y" {
		t.Errorf("B = %q %v", v, ok)
	}
	if _, ok := EnvValue(env, "C"); ok {
		t.Error("C found")
	}
}

func TestVersionToken(t *testing.T) {
	for in, want := range map[string]string{"2.1.296 (Claude Code)": "2.1.296", "codex-cli 0.162.1": "0.162.1", "1.18.32": "1.18.32", "opencode v2.5.1": "2.5.1", "": "", "unknown": "", "vim": ""} {
		if got := VersionToken(in); got != want {
			t.Errorf("VersionToken(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCompareVersions(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want int
	}{{"2.1.296", "2.1.296", 0}, {"2.1.297", "2.1.296", 1}, {"2.2", "2.1.296", 1}, {"0.99.0", "0.162.1", -1}, {"1.18.32-beta", "1.18.32", 0}, {"", "1", -1}} {
		if got := CompareVersions(c.a, c.b); got != c.want {
			t.Errorf("CompareVersions(%q, %q) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
}
