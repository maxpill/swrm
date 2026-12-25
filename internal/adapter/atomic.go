// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package adapter

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// WriteLinesAtomic writes lines to a temp file in path's directory and renames
// it into place at 0600, so a half-written session never shows up in the CLI's
// own picker.
func WriteLinesAtomic(path string, lines [][]byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".swrm-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	w := bufio.NewWriter(tmp)
	for _, l := range lines {
		_, _ = w.Write(l)
		_ = w.WriteByte('\n')
	}
	if err := w.Flush(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// EnvValue is key's value in an environment list, the last entry winning as
// it does for a launched process.
func EnvValue(env []string, key string) (string, bool) {
	val, found := "", false
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok && k == key {
			val, found = v, true
		}
	}
	return val, found
}

// VersionToken is the leading version of a `--version` line such as
// "2.1.296 (Claude Code)", "codex-cli 0.162.1" or "opencode v2.5.1".
func VersionToken(s string) string {
	for _, f := range strings.Fields(s) {
		if f = strings.TrimPrefix(f, "v"); f != "" && f[0] >= '0' && f[0] <= '9' {
			return f
		}
	}
	return ""
}

// MarshalLine encodes v as one JSON line the way the CLIs write their own:
// no HTML escaping, so "<synthetic>" stays "<synthetic>".
func MarshalLine(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(b.Bytes(), "\n"), nil
}

// CompareVersions orders dotted versions numerically: -1, 0 or 1. A missing
// or non-numeric part counts as 0.
func CompareVersions(a, b string) int {
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := range max(len(pa), len(pb)) {
		x, y := versionPart(pa, i), versionPart(pb, i)
		switch {
		case x < y:
			return -1
		case x > y:
			return 1
		}
	}
	return 0
}

func versionPart(parts []string, i int) int {
	if i >= len(parts) {
		return 0
	}
	n := 0
	for _, c := range parts[i] {
		if c < '0' || c > '9' {
			break
		}
		n = n*10 + int(c-'0')
	}
	return n
}
