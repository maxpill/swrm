// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

// Package session maintains the cross-CLI session index and its disk cache.
package session

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/filelock"
)

// Cache is the on-disk index: everything needed to paint the sessions list
// without touching any CLI's storage. Meta carries user-attached state
// (pins/tags/trash) keyed by "<cli>/<id>" so it survives re-scans.
type Cache struct {
	Version  int               `json:"version"`
	Sessions []adapter.Session `json:"sessions"`
	// Sources is what the last scan learned about each source file beyond its
	// session, so a grown one is resumed. Derived like Sessions, and saved
	// last-writer-wins with them.
	Sources map[string]adapter.SourceState `json:"sources,omitempty"`
	Meta    map[string]*SessionMeta        `json:"meta,omitempty"`

	// base is Meta as last read from or written to disk; Save applies only the
	// difference to what is on disk by then.
	base map[string]*SessionMeta
	// disk is the file base was read from or written to, zero once base moves.
	disk diskFile
}

// diskFile is a cache file's stat and a hash of its bytes.
type diskFile struct {
	fp       string
	dev, ino uint64
	sum      [sha256.Size]byte
}

func newDiskFile(st os.FileInfo, data []byte) diskFile {
	dev, ino := adapter.FileID(st)
	return diskFile{fp: adapter.FileFingerprint(st), dev: dev, ino: ino, sum: sha256.Sum256(data)}
}

func (d diskFile) describes(st os.FileInfo) bool {
	dev, ino := adapter.FileID(st)
	return d.fp != "" && d.fp == adapter.FileFingerprint(st) && d.dev == dev && d.ino == ino
}

// readFile reads path with the stat of the file it read, not of whatever
// replaced it meanwhile.
func readFile(path string) ([]byte, os.FileInfo, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return nil, nil, err
	}
	data, err := io.ReadAll(f)
	return data, st, err
}

// CacheVersion is bumped whenever the Sessions shape changes. On a mismatch
// the session list is discarded and rebuilt (a sub-second rescan), but Meta
// is carried across — pins, tags and trash are user data that can't
// regenerate.
const CacheVersion = 19

type SessionMeta struct {
	Pinned  bool     `json:"pinned,omitempty"`
	Tags    []string `json:"tags,omitempty"`
	Trashed bool     `json:"trashed,omitempty"`
	// ForkedFrom is the session this one was branched from, as a Key. It lives
	// in swrm's own metadata rather than in the vendor's files: a fork is an
	// ordinary session to the CLI that owns it, and swrm has no business
	// writing its own bookkeeping into someone else's transcript.
	ForkedFrom string `json:"forkedFrom,omitempty"`
}

func Key(s adapter.Session) string { return s.CLI + "/" + s.ID }

func Load(path string) (*Cache, error) {
	data, st, err := readFile(path)
	if err != nil {
		return empty(), err
	}
	var c Cache
	if err := json.Unmarshal(data, &c); err != nil {
		// Meta is user data the next Save would overwrite; keep the file.
		_ = os.Rename(path, path+".corrupt-"+time.Now().Format("20060102T150405.000000000"))
		return empty(), err
	}
	if c.Meta == nil {
		c.Meta = map[string]*SessionMeta{}
	}
	c.disk = newDiskFile(st, data)
	if c.Version != CacheVersion {
		return withBase(&Cache{Version: CacheVersion, Meta: c.Meta, disk: c.disk}), nil
	}
	SortByRecency(c.Sessions)
	return withBase(&c), nil
}

func empty() *Cache {
	return withBase(&Cache{Version: CacheVersion, Meta: map[string]*SessionMeta{}})
}

func withBase(c *Cache) *Cache {
	c.base = cloneMeta(c.Meta)
	return c
}

func cloneMeta(m map[string]*SessionMeta) map[string]*SessionMeta {
	out := make(map[string]*SessionMeta, len(m))
	for k, v := range m {
		if v == nil {
			continue
		}
		cp := *v
		cp.Tags = slices.Clone(v.Tags)
		out[k] = &cp
	}
	return out
}

func metaEmpty(m *SessionMeta) bool {
	return m == nil || (!m.Pinned && !m.Trashed && len(m.Tags) == 0 && m.ForkedFrom == "")
}

func metaEqual(a, b *SessionMeta) bool {
	if metaEmpty(a) || metaEmpty(b) {
		return metaEmpty(a) && metaEmpty(b)
	}
	return reflect.DeepEqual(a, b)
}

// Detach returns a snapshot to Save from another goroutine while c keeps
// changing, and rebases c so later saves carry only newer edits.
func (c *Cache) Detach() *Cache {
	snap := &Cache{
		Version:  c.Version,
		Sessions: slices.Clone(c.Sessions),
		Sources:  maps.Clone(c.Sources),
		Meta:     cloneMeta(c.Meta),
		base:     c.base,
		disk:     c.disk,
	}
	c.base, c.disk = cloneMeta(c.Meta), diskFile{}
	return snap
}

// RebaseOnto makes c's next Save also carry the edits of prev, an earlier
// snapshot whose own Save failed.
func (c *Cache) RebaseOnto(prev *Cache) {
	c.base, c.disk = prev.base, diskFile{}
}

// mergeMeta applies c's Meta edits (against base) onto disk's Meta.
func (c *Cache) mergeMeta(disk map[string]*SessionMeta) map[string]*SessionMeta {
	if disk == nil {
		disk = map[string]*SessionMeta{}
	}
	for k, cur := range c.Meta {
		if metaEqual(cur, c.base[k]) {
			continue
		}
		if m := mergeEdits(orZero(disk[k]), orZero(c.base[k]), orZero(cur)); metaEmpty(&m) {
			delete(disk, k)
		} else {
			disk[k] = &m
		}
	}
	for k := range c.base {
		if _, ok := c.Meta[k]; !ok {
			delete(disk, k)
		}
	}
	return disk
}

func orZero(m *SessionMeta) SessionMeta {
	if m == nil {
		return SessionMeta{}
	}
	return *m
}

// mergeEdits applies what changed between base and cur onto disk, so another
// process's edit of the same session survives unless both changed one field.
func mergeEdits(disk, base, cur SessionMeta) SessionMeta {
	if cur.Pinned != base.Pinned {
		disk.Pinned = cur.Pinned
	}
	if cur.Trashed != base.Trashed {
		disk.Trashed = cur.Trashed
	}
	if cur.ForkedFrom != base.ForkedFrom {
		disk.ForkedFrom = cur.ForkedFrom
	}
	tags := slices.DeleteFunc(slices.Clone(disk.Tags), func(tag string) bool {
		return slices.Contains(base.Tags, tag) && !slices.Contains(cur.Tags, tag)
	})
	for _, tag := range cur.Tags {
		if !slices.Contains(base.Tags, tag) && !slices.Contains(tags, tag) {
			tags = append(tags, tag)
		}
	}
	disk.Tags = tags
	return disk
}

// ByKey finds a cached session by its "cli/id" key (nil when unknown).
func (c *Cache) ByKey(key string) *adapter.Session {
	for i := range c.Sessions {
		if Key(c.Sessions[i]) == key {
			return &c.Sessions[i]
		}
	}
	return nil
}

// KnownByPath indexes the cached sessions by source file, for adapters to
// skip re-parsing files that haven't changed.
func (c *Cache) KnownByPath() map[string]adapter.Session {
	known := make(map[string]adapter.Session, len(c.Sessions))
	for _, s := range c.Sessions {
		// An empty fingerprint (an unreadable file) never matches, so it is re-read, but it must stay known.
		if s.SourcePath != "" {
			known[s.SourcePath] = s
		}
	}
	return known
}

// onDisk is the Meta in the file at path, and the file. One whose stat still
// matches what c read or wrote holds c.base and is not decoded again.
func (c *Cache) onDisk(path string) (map[string]*SessionMeta, diskFile, error) {
	if st, err := os.Stat(path); err == nil && c.disk.describes(st) {
		return cloneMeta(c.base), c.disk, nil
	}
	disk, err := Load(path)
	if err != nil && !os.IsNotExist(err) {
		if _, serr := os.Stat(path); serr == nil {
			return nil, diskFile{}, fmt.Errorf("session cache %s is unreadable (%w); not overwriting it", path, err)
		}
	}
	return disk.Meta, disk.disk, nil
}

// Save writes atomically: tmp file in the same directory, then rename. It
// holds a cross-process lock and re-reads the file first, so Meta edits made
// elsewhere since this Cache was loaded survive; only this Cache's own Meta
// changes are applied on top. Bytes equal to the file's are not written.
func (c *Cache) Save(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	unlock, err := filelock.Acquire(ctx, path+".lock")
	if err != nil {
		return err
	}
	defer unlock()
	diskMeta, disk, err := c.onDisk(path)
	if err != nil {
		return err
	}
	// c changes only once the write lands: a failed save keeps its edits
	// pending against the old base, so a later one can still carry them.
	merged := c.mergeMeta(diskMeta)
	for i := range c.Sessions {
		c.Sessions[i].CreatedAt = adapter.SaneTime(c.Sessions[i].CreatedAt)
		c.Sessions[i].LastActiveAt = adapter.SaneTime(c.Sessions[i].LastActiveAt)
	}
	SortByRecency(c.Sessions)
	data, err := json.Marshal(Cache{Version: CacheVersion, Sessions: c.Sessions, Sources: c.Sources, Meta: merged})
	if err != nil {
		return err
	}
	if sha256.Sum256(data) == disk.sum {
		c.Meta, c.base, c.Version, c.disk = merged, cloneMeta(merged), CacheVersion, disk
		return nil
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".sessions-*.json")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
		return err
	}
	st, err := tmp.Stat()
	if err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	c.Meta, c.base, c.Version, c.disk = merged, cloneMeta(merged), CacheVersion, newDiskFile(st, data)
	return nil
}

// MergeResult takes one adapter's scan when it is a whole picture of its CLI:
// its sessions and source states replace what c held for that CLI.
func (c *Cache) MergeResult(r ScanResult) {
	if !r.Mergeable() {
		return
	}
	c.Merge(r.CLIID, r.Sessions)
	maps.DeleteFunc(c.Sources, func(_ string, st adapter.SourceState) bool { return st.CLI == r.CLIID })
	if len(r.Sources) > 0 && c.Sources == nil {
		c.Sources = map[string]adapter.SourceState{}
	}
	maps.Copy(c.Sources, r.Sources)
}

// Merge replaces all sessions of the given CLI with fresh results, keeping
// other CLIs' entries untouched, and re-sorts by recency.
func (c *Cache) Merge(cliID string, fresh []adapter.Session) {
	kept := c.Sessions[:0]
	for _, s := range c.Sessions {
		if s.CLI != cliID {
			kept = append(kept, s)
		}
	}
	c.Sessions = append(kept, fresh...)
	SortByRecency(c.Sessions)
}

func SortByRecency(sessions []adapter.Session) {
	slices.SortStableFunc(sessions, func(a, b adapter.Session) int {
		if cmp := b.LastActiveAt.Compare(a.LastActiveAt); cmp != 0 {
			return cmp
		}
		if cmp := strings.Compare(a.CLI, b.CLI); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.ID, b.ID)
	})
}
