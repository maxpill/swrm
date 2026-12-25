// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package adapter

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
)

// ErrNotSupported is returned by operations the CLI's storage model cannot
// support (e.g. cursor-agent has no local session enumeration).
var ErrNotSupported = errors.New("operation not supported by this CLI")

// PartialError means some of a CLI's homes could not be read. The sessions
// returned with it are still safe to merge: a failed home contributes its
// previously known entries (see KnownUnder), so one unreadable profile
// neither erases its history nor freezes every other home's.
type PartialError struct {
	Errs []error
}

func (e *PartialError) Error() string { return errors.Join(e.Errs...).Error() }

func (e *PartialError) Unwrap() []error { return e.Errs }

// Partial wraps per-home failures, nil when there are none.
func Partial(errs []error) error {
	if len(errs) == 0 {
		return nil
	}
	return &PartialError{Errs: errs}
}

// KnownUnder returns the cached sessions of cli whose source lives under root.
func KnownUnder(known map[string]Session, cli, root string) []Session {
	var out []Session
	prefix := filepath.Clean(root) + string(filepath.Separator)
	for path, s := range known {
		if s.CLI == cli && strings.HasPrefix(path, prefix) {
			out = append(out, s)
		}
	}
	return out
}

// KnownOutside returns the cached sessions of cli whose source lives under none
// of roots: what a scan that could not enumerate every home must carry over.
func KnownOutside(known map[string]Session, cli string, roots []string) []Session {
	var out []Session
	for path, s := range known {
		if s.CLI == cli && !slices.ContainsFunc(roots, func(r string) bool { return UnderDir(path, r) }) {
			out = append(out, s)
		}
	}
	return out
}

// UnderDir reports whether path is dir itself or inside it.
func UnderDir(path, dir string) bool {
	path, dir = filepath.Clean(path), filepath.Clean(dir)
	return path == dir || strings.HasPrefix(path, strings.TrimSuffix(dir, string(filepath.Separator))+string(filepath.Separator))
}

// StampAccounts sets each session's Account to the profile whose home holds
// its source (homes maps home → profile name), "" for the default home. It runs
// over cached entries too, so a renamed profile never resumes under its old
// name and the vendor CLI is pointed at the home the conversation lives in.
func StampAccounts(sessions []Session, homes map[string]string) {
	for i := range sessions {
		sessions[i].Account = ""
		for h, name := range homes {
			if UnderDir(sessions[i].SourcePath, h) {
				sessions[i].Account = name
				break
			}
		}
	}
}

// GlobIn expands pattern beneath dir, reading any glob metacharacter in dir
// itself literally: a home like "/Users/a[1]" or "/tmp/a\b" must not turn into a pattern.
func GlobIn(dir string, pattern ...string) ([]string, error) {
	esc := strings.NewReplacer("*", "[*]", "?", "[?]", "[", "[[]", `\`, `\\`).Replace(filepath.Clean(dir))
	return filepath.Glob(filepath.Join(append([]string{esc}, pattern...)...))
}
