// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

// Package trash moves session transcripts out of a CLI's storage into a
// recoverable graveyard.
//
// swrm never deletes a vendor's file. Trashing moves it under swrm's own
// directory with a manifest describing where it came from; Restore puts it
// back; Purge is the only thing here that destroys anything, and only when
// asked. That way reclaiming disk is undoable, and a mistake costs a
// keystroke rather than a conversation.
package trash

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/config"
)

// Entry describes one trashed session and how to put it back.
//
// OriginalPath and FileName describe the transcript and are kept for entries
// written before Files existed — this is user data, migrated rather than
// discarded, the same rule Cache.Meta follows.
type Entry struct {
	CLI          string    `json:"cli"`
	SessionID    string    `json:"sessionId"`
	Title        string    `json:"title,omitempty"`
	Cwd          string    `json:"cwd,omitempty"`
	OriginalPath string    `json:"originalPath"`
	FileName     string    `json:"fileName"`
	Bytes        int64     `json:"bytes"`
	LastActiveAt time.Time `json:"lastActiveAt,omitempty"`
	TrashedAt    time.Time `json:"trashedAt"`
	// Files is every file the session owns. A session is not always one file: OpenCode spreads one across session/,
	// message/ and part/, and an antigravity conversation has SQLite sidecars that can hold committed data.
	// Moving only the transcript would orphan the rest.
	Files []TrashedFile `json:"files,omitempty"`
}

// TrashedFile is one file inside a trashed session.
type TrashedFile struct {
	// RelPath is where the file sits inside the entry's directory. It is
	// flattened and prefixed by index so that two source directories holding
	// the same basename cannot collide.
	RelPath      string `json:"relPath"`
	OriginalPath string `json:"originalPath"`
	Bytes        int64  `json:"bytes"`
}

// files returns the entry's file list, synthesising one for entries written
// before Files existed so every caller can treat them alike.
func (e Entry) files() []TrashedFile {
	if len(e.Files) > 0 {
		return e.Files
	}
	if e.FileName == "" {
		return nil
	}
	return []TrashedFile{{RelPath: e.FileName, OriginalPath: e.OriginalPath, Bytes: e.Bytes}}
}

// Key identifies an entry on the command line.
func (e Entry) Key() string { return e.CLI + "/" + e.SessionID }

func root() string { return filepath.Join(config.Home(), "trash") }

// entryDir is keyed by CLI and session id, which are already filesystem-safe
// in every adapter, but sanitised anyway — this builds a path.
func entryDir(cli, sessionID string) (string, error) {
	if cli == "" || sessionID == "" {
		return "", errors.New("trash: empty cli or session id")
	}
	for _, s := range []string{cli, sessionID} {
		if strings.ContainsAny(s, `/\`) || s == "." || s == ".." {
			return "", fmt.Errorf("trash: unsafe identifier %q", s)
		}
	}
	return filepath.Join(root(), cli, sessionID), nil
}

// Move relocates every file a session owns into the graveyard. A session with no local file is refused with an error.
//
// The file list comes from the session's adapter, so a format that spreads one
// session over several directories is trashed whole.
func Move(s adapter.Session) (Entry, error) {
	if s.SourcePath == "" {
		return Entry{}, fmt.Errorf("%s has no local file to trash", s.CLI)
	}
	paths := []string{s.SourcePath}
	if a, ok := adapter.ByID(s.CLI); ok {
		owned := a.SessionFiles(s)
		if len(owned) == 0 {
			return Entry{}, fmt.Errorf("%s/%s has no individually-owned files to trash", s.CLI, s.ID)
		}
		paths = owned
	}

	dir, err := entryDir(s.CLI, s.ID)
	if err != nil {
		return Entry{}, err
	}
	if _, err := readManifest(dir); err == nil {
		return Entry{}, fmt.Errorf("%s/%s is already in the trash — restore or purge it first", s.CLI, s.ID)
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return Entry{}, err
	}
	// Exclusive: two concurrent moves of one session must not share a
	// directory, or the loser's unwind removes the winner's files.
	err = os.Mkdir(dir, 0o755)
	if os.IsExist(err) && removeLeftover(dir) {
		err = os.Mkdir(dir, 0o755)
	}
	if err != nil {
		if os.IsExist(err) {
			return Entry{}, fmt.Errorf("%s/%s is already being moved to the trash", s.CLI, s.ID)
		}
		return Entry{}, err
	}

	e := Entry{
		CLI: s.CLI, SessionID: s.ID, Title: s.Title, Cwd: s.Cwd,
		OriginalPath: s.SourcePath, FileName: filepath.Base(s.SourcePath),
		LastActiveAt: s.LastActiveAt, TrashedAt: time.Now(),
	}
	for i, p := range paths {
		st, err := os.Stat(p)
		if err != nil {
			continue // already gone; not a reason to abandon the rest
		}
		// Flattened and index-prefixed: two source directories can hold the
		// same basename, and a graveyard that silently overwrote one with the
		// other would restore the wrong bytes.
		e.Files = append(e.Files, TrashedFile{
			RelPath:      fmt.Sprintf("%d-%s", i, filepath.Base(p)),
			OriginalPath: p,
			Bytes:        st.Size(),
		})
		e.Bytes += st.Size()
	}
	if len(e.Files) == 0 {
		_ = os.RemoveAll(dir)
		return Entry{}, fmt.Errorf("no files found for %s/%s", s.CLI, s.ID)
	}

	// Write the manifest first: a file in the graveyard with no manifest is
	// unrecoverable, whereas a manifest with no file is merely noise.
	if err := writeManifest(dir, e); err != nil {
		_ = os.RemoveAll(dir)
		return Entry{}, err
	}
	for _, f := range e.Files {
		if err := move(f.OriginalPath, filepath.Join(dir, f.RelPath)); err != nil {
			// Put back whatever already moved. If that fails too, the graveyard
			// holds the only copy, so it stays, manifest and all.
			if rerr := restoreFiles(dir, e); rerr != nil {
				return Entry{}, fmt.Errorf("%w (and putting files back failed: %v; they remain in %s)", err, rerr, dir)
			}
			_ = os.RemoveAll(dir)
			return Entry{}, err
		}
	}
	return e, nil
}

// removeLeftover clears an empty, manifest-less entry dir left by a crash
// between Mkdir and writeManifest. A fresh one may be a concurrent move's.
func removeLeftover(dir string) bool {
	st, err := os.Stat(dir)
	if err != nil || time.Since(st.ModTime()) < time.Minute {
		return false
	}
	if _, err := readManifest(dir); err == nil {
		return false
	}
	names, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, n := range names {
		if n.Name() != "manifest.json" && !strings.HasPrefix(n.Name(), ".swrm-") {
			return false
		}
	}
	for _, n := range names {
		if os.Remove(filepath.Join(dir, n.Name())) != nil {
			return false
		}
	}
	return os.Remove(dir) == nil
}

// restoreFiles moves an entry's files back, skipping the ones that are not in
// the graveyard. Used both by Restore and to unwind a partial Move.
func restoreFiles(dir string, e Entry) error {
	var firstErr error
	for _, f := range e.files() {
		src := filepath.Join(dir, f.RelPath)
		if _, err := os.Stat(src); err != nil {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(f.OriginalPath), 0o755); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if err := moveNoReplace(src, f.OriginalPath); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// Restore puts a trashed session back where it came from. It refuses to
// overwrite a file that reappeared at the original path.
func Restore(cli, sessionID string) (Entry, error) {
	dir, err := entryDir(cli, sessionID)
	if err != nil {
		return Entry{}, err
	}
	e, err := readManifest(dir)
	if err != nil {
		return Entry{}, err
	}
	// Refuse if anything reappeared: restoring over a live file would destroy
	// whatever the CLI has written since. Files already put back by an earlier
	// partial restore are no longer in the graveyard and are not re-checked.
	for _, f := range e.files() {
		if _, err := os.Stat(filepath.Join(dir, f.RelPath)); err != nil {
			continue
		}
		if _, err := os.Stat(f.OriginalPath); err == nil {
			return Entry{}, fmt.Errorf("%s already exists — not overwriting", f.OriginalPath)
		}
	}
	if err := restoreFiles(dir, e); err != nil {
		return Entry{}, err
	}
	return e, os.RemoveAll(dir)
}

// List returns every trashed session, newest first.
func List() ([]Entry, error) {
	var out []Entry
	clis, err := os.ReadDir(root())
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	for _, cli := range clis {
		if !cli.IsDir() {
			continue
		}
		sessions, err := os.ReadDir(filepath.Join(root(), cli.Name()))
		if err != nil {
			continue
		}
		for _, s := range sessions {
			if !s.IsDir() {
				continue
			}
			if e, err := readManifest(filepath.Join(root(), cli.Name(), s.Name())); err == nil {
				out = append(out, e)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].TrashedAt.After(out[j].TrashedAt) })
	return out, nil
}

// Purge permanently deletes exactly the given entries and reports what it
// removed. Callers pass what the user confirmed, so anything trashed since is
// untouched.
func Purge(entries []Entry) ([]Entry, error) {
	var removed []Entry
	for _, e := range entries {
		dir, err := entryDir(e.CLI, e.SessionID)
		if err != nil {
			continue
		}
		if cur, err := readManifest(dir); err != nil || !cur.TrashedAt.Equal(e.TrashedAt) {
			continue
		}
		if err := os.RemoveAll(dir); err != nil {
			return removed, err
		}
		removed = append(removed, e)
	}
	return removed, nil
}

func manifestPath(dir string) string { return filepath.Join(dir, "manifest.json") }

func writeManifest(dir string, e Entry) error {
	data, err := json.MarshalIndent(e, "", "  ")
	if err != nil {
		return err
	}
	return config.WriteFileAtomic(manifestPath(dir), data, 0o644)
}

func readManifest(dir string) (Entry, error) {
	data, err := os.ReadFile(manifestPath(dir))
	if err != nil {
		return Entry{}, err
	}
	var e Entry
	if err := json.Unmarshal(data, &e); err != nil {
		return Entry{}, err
	}
	return e, nil
}

// move renames, falling back to copy+remove across filesystems — swrm's home
// and a CLI's storage are often on the same volume, but not always. Any other
// rename error is returned: a copy would not move what rename could not.
func move(from, to string) error {
	err := os.Rename(from, to)
	if err == nil || !errors.Is(err, syscall.EXDEV) {
		return err
	}
	return copyMove(from, to)
}

// moveNoReplace is move for restoring: it never replaces what is already at
// to, whether it appeared before or after the caller's own check.
func moveNoReplace(from, to string) error {
	exists := fmt.Errorf("%s already exists — not overwriting", to)
	if st, err := os.Lstat(from); err == nil && st.IsDir() {
		// rename(2) never replaces a non-empty directory, and nothing is lost
		// replacing an empty one; a directory cannot be hard-linked.
		if _, err := os.Lstat(to); err == nil {
			return exists
		}
		return move(from, to)
	}
	err := os.Link(from, to)
	switch {
	case err == nil:
		return os.Remove(from)
	case errors.Is(err, os.ErrExist):
		return exists
	}
	if err := copyMoveFlags(from, to, os.O_CREATE|os.O_EXCL|os.O_WRONLY); err != nil {
		if errors.Is(err, os.ErrExist) {
			return exists
		}
		return err
	}
	return nil
}

// copyMove is the cross-filesystem fallback: copy, keep the source's mode,
// then unlink.
func copyMove(from, to string) error {
	return copyMoveFlags(from, to, os.O_CREATE|os.O_WRONLY|os.O_TRUNC)
}

func copyMoveFlags(from, to string, flags int) error {
	src, err := os.Open(from)
	if err != nil {
		return err
	}
	defer func() { _ = src.Close() }()
	st, err := src.Stat()
	if err != nil {
		return err
	}

	dst, err := os.OpenFile(to, flags, st.Mode().Perm())
	if err != nil {
		return err
	}
	if err := dst.Chmod(st.Mode().Perm()); err != nil {
		_ = dst.Close()
		_ = os.Remove(to)
		return err
	}
	if _, err := io.Copy(dst, src); err != nil {
		_ = dst.Close()
		_ = os.Remove(to)
		return err
	}
	if err := dst.Sync(); err != nil {
		_ = dst.Close()
		_ = os.Remove(to)
		return err
	}
	if err := dst.Close(); err != nil {
		_ = os.Remove(to)
		return err
	}
	// Only unlink the original once the copy is safely on disk, and drop the
	// copy if it cannot be unlinked: a manifest must never claim a live file.
	if err := src.Close(); err != nil {
		_ = os.Remove(to)
		return err
	}
	if err := os.Remove(from); err != nil {
		_ = os.Remove(to)
		return err
	}
	return nil
}
