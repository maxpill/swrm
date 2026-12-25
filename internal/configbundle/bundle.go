// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

// Package configbundle moves swrm's whole canonical config in and out of one
// self-describing JSON file: the store (skills, rules, MCP definitions, hook
// policy, memory) plus accounts.toml, alongside a reference-only
// snapshot of the vendor files sync materializes into.
//
// Secret redaction is on by default. It scans text content only — a secret
// embedded in a binary file lands in the bundle verbatim, which is why
// Redacted is a claim about text and nothing more.
package configbundle

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"path"
	"strings"
	"time"
	"unicode/utf8"
)

// SchemaVersion is the only bundle shape this build reads or writes.
const SchemaVersion = 1

// Bundle is a whole swrm config, portable between machines.
//
// Files and Vendor are separate slices rather than one list keyed by a path
// prefix: Vendor is a record of what the vendor CLIs looked like, never
// something to write back, and Apply cannot be handed it by accident.
type Bundle struct {
	SwrmBundle  int         `json:"swrm_bundle"`
	Created     time.Time   `json:"created"`
	SwrmVersion string      `json:"swrm_version"`
	Hostname    string      `json:"hostname,omitempty"`
	Redacted    bool        `json:"redacted"`
	Redactions  []Redaction `json:"redactions,omitempty"`
	Files       []File      `json:"files"`
	Vendor      []File      `json:"vendor,omitempty"`
}

// File is one bundled file. Exactly one of Text and B64 is set: Text for
// valid UTF-8 without NUL bytes, B64 for everything else.
type File struct {
	Path string      `json:"path"`
	Mode fs.FileMode `json:"mode"`
	Text string      `json:"text,omitempty"`
	B64  string      `json:"b64,omitempty"`
}

// Redaction counts one kind of substitution in one file. It deliberately
// records no surrounding context — a redaction report must not leak the thing
// it redacted.
type Redaction struct {
	Path  string `json:"path"`
	Kind  string `json:"kind"`
	Count int    `json:"count"`
}

// newFile encodes content, choosing text or base64. A NUL byte forces base64
// even when the bytes are technically valid UTF-8: config and skill scripts
// never contain one, so it is a reliable sign of binary content.
func newFile(bundlePath string, data []byte, mode fs.FileMode) File {
	f := File{Path: bundlePath, Mode: mode.Perm()}
	if isText(data) {
		f.Text = string(data)
		return f
	}
	f.B64 = base64.StdEncoding.EncodeToString(data)
	return f
}

func isText(data []byte) bool {
	for _, b := range data {
		if b == 0 {
			return false
		}
	}
	return utf8.Valid(data)
}

// Bytes returns the file's content, decoding base64 when that is how it was
// stored.
func (f File) Bytes() ([]byte, error) {
	if f.B64 == "" {
		return []byte(f.Text), nil
	}
	data, err := base64.StdEncoding.DecodeString(f.B64)
	if err != nil {
		return nil, fmt.Errorf("%s: bad base64 content: %w", f.Path, err)
	}
	return data, nil
}

// Write serializes a bundle as indented JSON — a bundle is meant to be
// diffable in a git repo or readable in a gist.
func Write(w io.Writer, b Bundle) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(b)
}

// Read parses and validates a bundle. A bundle is a shared artifact and is
// treated as untrusted input: the schema version must match exactly, and
// every path must be safe to join with a directory before Apply sees it.
func Read(r io.Reader) (Bundle, error) {
	var b Bundle
	if err := json.NewDecoder(r).Decode(&b); err != nil {
		return Bundle{}, fmt.Errorf("not a swrm config bundle: %w", err)
	}
	if b.SwrmBundle != SchemaVersion {
		return Bundle{}, fmt.Errorf(
			"bundle schema %d, this swrm reads %d — update swrm (`swrm self-update`) or re-export",
			b.SwrmBundle, SchemaVersion)
	}
	if err := validatePaths(b.Files, prefixSwrm); err != nil {
		return Bundle{}, err
	}
	if err := validatePaths(b.Vendor, prefixVendor); err != nil {
		return Bundle{}, err
	}
	return b, nil
}

const (
	prefixSwrm   = "swrm/"
	prefixVendor = "vendor/"
)

// validatePaths rejects anything that could escape the directory it will be
// joined with, plus duplicates (a sign of a corrupted or hand-edited bundle,
// where last-write-wins would silently pick one).
func validatePaths(files []File, prefix string) error {
	seen := make(map[string]struct{}, len(files))
	for _, f := range files {
		if !strings.HasPrefix(f.Path, prefix) {
			return fmt.Errorf("bundle path %q does not start with %q", f.Path, prefix)
		}
		if path.IsAbs(f.Path) || strings.HasPrefix(f.Path, "/") {
			return fmt.Errorf("bundle path %q is absolute", f.Path)
		}
		if path.Clean(f.Path) != f.Path {
			return fmt.Errorf("bundle path %q is not clean", f.Path)
		}
		for _, seg := range strings.Split(f.Path, "/") {
			if seg == ".." {
				return fmt.Errorf("bundle path %q escapes the store", f.Path)
			}
		}
		if f.Text != "" && f.B64 != "" {
			return fmt.Errorf("bundle path %q has both text and b64 content", f.Path)
		}
		if _, dup := seen[f.Path]; dup {
			return fmt.Errorf("bundle lists %q twice", f.Path)
		}
		seen[f.Path] = struct{}{}
	}
	return nil
}
