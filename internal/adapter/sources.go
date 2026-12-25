// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package adapter

import (
	"encoding/json"
	"hash/crc64"
	"io"
	"os"
	"sync"
)

// SourceState is what a scan learned about one source beyond its Session: how
// far it folded an append-only file (Off, guarded by the file's identity and
// the hashes of the bytes either side) or a database's fingerprint (FP). Fold
// is the adapter's own state at that point, in the shape its version V names.
type SourceState struct {
	CLI  string          `json:"cli"`
	V    int             `json:"v"`
	Off  int64           `json:"off,omitempty"`
	Dev  uint64          `json:"dev,omitempty"`
	Ino  uint64          `json:"ino,omitempty"`
	Head uint64          `json:"head,omitempty"`
	Tail uint64          `json:"tail,omitempty"`
	FP   string          `json:"fp,omitempty"`
	Fold json.RawMessage `json:"fold,omitempty"`
}

// ResumeMin is the smallest file worth resuming: below it a re-read costs
// less than carrying the state.
const ResumeMin = 1 << 20

// sumWindow is how many bytes on each side of Off are hashed.
const sumWindow = 4 << 10

var crcTable = crc64.MakeTable(crc64.ECMA)

func rangeSum(r io.ReaderAt, from, to int64) (uint64, error) {
	buf := make([]byte, to-from)
	if _, err := r.ReadAt(buf, from); err != nil {
		return 0, err
	}
	return crc64.Checksum(buf, crcTable), nil
}

// Mark stamps s with off, the position just past the last byte folded from f,
// and what Resumes checks against: f's identity and its bytes around off.
func (s *SourceState) Mark(f *os.File, off int64) error {
	st, err := f.Stat()
	if err != nil {
		return err
	}
	head, err := rangeSum(f, 0, min(off, sumWindow))
	if err != nil {
		return err
	}
	tail, err := rangeSum(f, max(0, off-sumWindow), off)
	if err != nil {
		return err
	}
	s.Off, s.Head, s.Tail = off, head, tail
	s.Dev, s.Ino = FileID(st)
	return nil
}

// Resumes reports whether s, written at version v, still describes the first
// s.Off bytes of f, a file now size bytes long. A file rewritten in place,
// truncated or replaced reads from the start.
func (s SourceState) Resumes(f *os.File, size int64, v int) bool {
	if s.V != v || s.Off > size {
		return false
	}
	st, err := f.Stat()
	if err != nil {
		return false
	}
	if dev, ino := FileID(st); dev != s.Dev || ino != s.Ino {
		return false
	}
	head, err := rangeSum(f, 0, min(s.Off, sumWindow))
	if err != nil || head != s.Head {
		return false
	}
	tail, err := rangeSum(f, max(0, s.Off-sumWindow), s.Off)
	return err == nil && tail == s.Tail
}

// Sources carries one adapter's states from the last scan into this one, and
// collects this scan's. A nil *Sources resumes nothing and keeps nothing.
type Sources struct {
	mu   sync.Mutex
	prev map[string]SourceState
	next map[string]SourceState
	gone map[string]bool
	// Min is the smallest file whose state is kept, ResumeMin unless a test
	// lowers it.
	Min int64
}

func NewSources(prev map[string]SourceState) *Sources {
	return &Sources{prev: prev, next: map[string]SourceState{}, gone: map[string]bool{}, Min: ResumeMin}
}

// Get is the last scan's state for path.
func (s *Sources) Get(path string) (SourceState, bool) {
	if s == nil {
		return SourceState{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok := s.prev[path]
	return st, ok
}

// Keeps reports whether a file of size bytes is worth a state.
func (s *Sources) Keeps(size int64) bool { return s != nil && size >= s.Min }

// Put records this scan's state for path.
func (s *Sources) Put(path string, st SourceState) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.next[path] = st
}

// Drop forgets path's state: this scan read it and has none worth keeping.
func (s *Sources) Drop(path string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.next, path)
	s.gone[path] = true
}

// Keep carries the last scan's state of each path this scan neither put nor
// dropped: a file it did not need to read, or one whose read failed.
func (s *Sources) Keep(paths ...string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range paths {
		if _, done := s.next[p]; done || s.gone[p] {
			continue
		}
		if st, ok := s.prev[p]; ok {
			s.next[p] = st
		}
	}
}

// States is what this scan leaves for the next: a path neither put nor kept
// is no longer scanned and is gone.
func (s *Sources) States() map[string]SourceState {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.next
}
