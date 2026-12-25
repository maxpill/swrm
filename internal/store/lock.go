// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"time"
)

// LockEntry records what swrm last materialized into a target, keyed by
// cli+kind+path. Hash covers the managed payload only, so user edits outside
// managed regions never register as drift.
type LockEntry struct {
	CLI  string `json:"cli"`
	Kind string `json:"kind"` // "rules" | "mcp" | "hooks" | "skills" | "commands" | "agents" | "models" | "permissions"
	Path string `json:"path"`
	Hash string `json:"hash"`
	// SyncedAt is when Hash last changed, so an unchanged sync leaves the file alone.
	SyncedAt time.Time `json:"syncedAt"`
	// Items is the per-item baseline two-way sync compares against: what each
	// MCP server read back as after the write, or which skills were linked.
	// Absent in older locks, which only means no change can be detected yet.
	Items map[string]LockItem `json:"items,omitempty"`
}

// LockItem is one item as of the last sync. Seen is the server as parsed back
// from the CLI's file, Def the store definition it was written from. A skill
// carries only a Fingerprint of its store directory; one recorded by an older
// swrm has none and is presence-only.
type LockItem struct {
	Seen        *MCPDef `json:"seen,omitempty"`
	Def         *MCPDef `json:"def,omitempty"`
	Fingerprint string  `json:"fingerprint,omitempty"`
	// Source is the hash of the store command or agent a managed file was
	// rendered from; empty for a plugin's, which is never a deletion. For a model
	// setting it is the target's label, so a renamed profile keeps its entry.
	Source string `json:"source,omitempty"`
}

type Lock struct {
	Entries []LockEntry `json:"entries"`

	onDisk []byte // what the file holds, nil when there is none
}

func HashPayload(payload string) string {
	sum := sha256.Sum256([]byte(payload))
	return hex.EncodeToString(sum[:])
}

func LoadLock(path string) (*Lock, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return &Lock{}, nil
		}
		return nil, err
	}
	var l Lock
	if err := json.Unmarshal(data, &l); err != nil {
		_ = os.Rename(path, path+".corrupt-"+time.Now().Format("20060102T150405.000000000"))
		return &Lock{}, nil // sync re-records
	}
	l.onDisk = data
	return &l, nil
}

func (l *Lock) Save(path string) error {
	data, err := json.MarshalIndent(l, "", "  ")
	if err != nil {
		return err
	}
	if l.onDisk != nil && bytes.Equal(data, l.onDisk) {
		return nil
	}
	if err := writeFileAtomic(path, data, 0o600); err != nil {
		return err
	}
	l.onDisk = data
	return nil
}

// index finds the entry for cli+kind at path. An entry from an older lock
// with no path matches any path and is claimed by the first write.
func (l *Lock) index(cli, kind, path string) int {
	pathless := -1
	for i, e := range l.Entries {
		if e.CLI != cli || e.Kind != kind {
			continue
		}
		if e.Path == path {
			return i
		}
		if e.Path == "" && pathless < 0 {
			pathless = i
		}
	}
	return pathless
}

func (l *Lock) Record(cli, kind, path, payload string) {
	if i := l.index(cli, kind, path); i >= 0 {
		e := &l.Entries[i]
		if hash := HashPayload(payload); e.Path != path || e.Hash != hash {
			e.Path, e.Hash, e.SyncedAt = path, hash, time.Now()
		}
		return
	}
	l.Entries = append(l.Entries, LockEntry{
		CLI: cli, Kind: kind, Path: path,
		Hash: HashPayload(payload), SyncedAt: time.Now(),
	})
}

// Set records payload, or forgets the entry when nothing is materialized
// any more, so doctor never compares against a hash of removed content.
func (l *Lock) Set(cli, kind, path, payload string) {
	if payload != "" {
		l.Record(cli, kind, path, payload)
		return
	}
	if i := l.index(cli, kind, path); i >= 0 {
		l.Entries = append(l.Entries[:i], l.Entries[i+1:]...)
	}
}

// Find returns the entry for cli+kind recorded for the file at path: one CLI
// under several profile homes has one entry per file.
func (l *Lock) Find(cli, kind, path string) (LockEntry, bool) {
	if i := l.index(cli, kind, path); i >= 0 {
		return l.Entries[i], true
	}
	return LockEntry{}, false
}

// Baseline is the per-item state recorded for cli+kind at path by the last
// sync. Each file keeps its own: a CLI pointed at another home (a profile
// CLAUDE_CONFIG_DIR, CODEX_HOME) holds different items, not deleted ones.
func (l *Lock) Baseline(cli, kind, path string) map[string]LockItem {
	if i := l.index(cli, kind, path); i >= 0 && l.Entries[i].Path == path {
		return l.Entries[i].Items
	}
	return nil
}

// mcpBaseline is Baseline for an MCP file whichever CLI it belongs to.
func (l *Lock) mcpBaseline(path string) map[string]LockItem {
	for _, e := range l.Entries {
		if e.Kind == "mcp" && e.Path == path {
			return e.Items
		}
	}
	return nil
}

// ForgetBaselines drops the per-item baseline of every cli+path keep rejects.
// A CLI that is not installed, or a home that is no longer a target, is not
// synced, so its baseline would go stale; one reinstalled or re-added with a
// fresh config would then read as deletions. Permission entries stay known:
// nothing else tells them from the user's, and none is ever pulled back.
func (l *Lock) ForgetBaselines(keep func(cli, path string) bool) {
	for i := range l.Entries {
		if k := l.Entries[i].Kind; k == permissionsKind || k == "hooks" {
			continue
		}
		if !keep(l.Entries[i].CLI, l.Entries[i].Path) {
			l.Entries[i].Items = nil
		}
	}
}

// SetBaseline records the per-item state after a sync, forgetting the entry
// when nothing is left. A kind with no payload hash (skills) still gets one.
func (l *Lock) SetBaseline(cli, kind, path string, items map[string]LockItem) {
	if i := l.index(cli, kind, path); i >= 0 {
		if len(items) == 0 && l.Entries[i].Hash == "" {
			l.Entries = append(l.Entries[:i], l.Entries[i+1:]...)
			return
		}
		l.Entries[i].Path = path
		l.Entries[i].Items = items
		return
	}
	if len(items) > 0 {
		l.Entries = append(l.Entries, LockEntry{CLI: cli, Kind: kind, Path: path, Items: items, SyncedAt: time.Now()})
	}
}
