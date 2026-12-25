// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package opencode

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/maxpill/swrm/internal/account"
	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/config"
)

// Fork copies the conversation up to the anchored message into a new session.
//
// It goes through `opencode export` and `opencode import` rather than writing
// storage directly. OpenCode spreads one session across session/, message/ and
// part/ directories, and part/ is keyed by message id alone — so two sessions
// sharing message ids would share their parts, and deleting either would gut
// the other. import also keeps the ids it is given, so every id is re-minted
// (ids.go) or the "fork" would overwrite the original.
//
// Capabilities().Fork stays true even though this shells out: a capability
// describes the format, not the installation. ResumeByID behaves the same way —
// it does not go false when the binary is missing. A missing binary is a plain
// error here.
func (a *Adapter) Fork(ctx context.Context, s adapter.Session, anchor string) (adapter.Session, error) {
	bin, ok := a.binary()
	if !ok {
		return adapter.Session{}, fmt.Errorf("opencode is not installed, so it cannot export %s", s.ID)
	}
	if anchor == "" {
		return adapter.Session{}, fmt.Errorf("fork needs a message anchor")
	}

	// A profile's session only exists in the profile's data home.
	env, err := account.ResumeEnv("opencode", s.Account, s.SourcePath)
	if err != nil {
		return adapter.Session{}, err
	}
	m, err := major(ctx, bin, "")
	if err != nil {
		return adapter.Session{}, err
	}
	v2 := m >= 2
	// The import runs in the original's directory: it sets the session's
	// directory from the importing process's cwd, and a 2.x export only finds
	// sessions of the cwd's project. A project folder that is gone cannot be a
	// cwd, so the fork lands where swrm runs.
	dir := existingDir(s.Cwd)
	exported, err := exportSession(ctx, bin, s.ID, dir, env, v2)
	if err != nil {
		return adapter.Session{}, err
	}
	truncate, remint := truncateExport, remintExport
	if v2 {
		truncate, remint = truncateExportV2, remintExportV2
	}
	truncated, kept, err := truncate(exported, anchor)
	if err != nil {
		return adapter.Session{}, err
	}
	if kept == 0 {
		return adapter.Session{}, fmt.Errorf("anchor %q matches no message in session %s", anchor, s.ID)
	}

	reminted, err := remint(truncated)
	if err != nil {
		return adapter.Session{}, err
	}
	forkID, err := a.importDoc(ctx, bin, reminted, dir, env, a.dataDirOf(s), v2)
	if err != nil {
		return adapter.Session{}, err
	}
	return a.listed(ctx, forkID)
}

// existingDir is dir when it is a directory that exists, else "".
func existingDir(dir string) string {
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return ""
	}
	return dir
}

// listed finds a session by id in a fresh scan.
func (a *Adapter) listed(ctx context.Context, id string) (adapter.Session, error) {
	sessions, err := a.ListSessions(ctx, adapter.ListOpts{})
	// Another profile's unreadable database makes the list partial, not this
	// session missing: it was just imported.
	var partial *adapter.PartialError
	if err != nil && !errors.As(err, &partial) {
		return adapter.Session{}, err
	}
	for _, s := range sessions {
		if s.ID == id {
			return s, nil
		}
	}
	if err != nil {
		return adapter.Session{}, err
	}
	return adapter.Session{}, fmt.Errorf("opencode import produced session %s that does not list", id)
}

var importedLine = regexp.MustCompile(`(?m)^Imported session: (ses_\S+)\s*$`)

// importDoc stages doc privately and runs opencode's import in dir, returning
// the session id. import keeps the ids in the file, so the id is read from its
// "Imported session:" line; diffing dataDir's sessions is only the fallback
// for a build that words it differently.
func (a *Adapter) importDoc(ctx context.Context, bin string, doc []byte, dir string, env []string, dataDir string, v2 bool) (string, error) {
	// The payload is the user's conversation, so it goes in swrm's own home
	// with restrictive permissions rather than a world-readable temp dir.
	stage := filepath.Join(config.CacheDir(), "fork")
	if err := os.MkdirAll(stage, 0o700); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(stage, "export-*.json")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	if err := os.Chmod(f.Name(), 0o600); err != nil {
		_ = f.Close()
		return "", err
	}
	if _, err := f.Write(doc); err != nil {
		_ = f.Close()
		return "", err
	}
	if err := f.Close(); err != nil {
		return "", err
	}

	before := sessionIDs(dataDir)
	imp := exec.CommandContext(ctx, bin, importArgs(v2, f.Name(), dir)...)
	imp.Dir = dir
	imp.Env = env
	out, err := adapter.CombinedOutput(imp)
	if err != nil {
		return "", fmt.Errorf("opencode import: %w: %s", err, strings.TrimSpace(string(out)))
	}
	if m := importedLine.FindSubmatch(out); m != nil {
		return string(m[1]), nil
	}
	for id := range sessionIDs(dataDir) {
		if !before[id] {
			return id, nil
		}
	}
	return "", fmt.Errorf("opencode import created no new session")
}

// remintExport gives the session, every message and every part a fresh id
// (rewriting the references between them), because import keeps the ids it is
// given and would otherwise overwrite the original.
func remintExport(doc []byte) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(doc))
	dec.UseNumber()
	var root map[string]any
	if err := dec.Decode(&root); err != nil {
		return nil, err
	}
	info, _ := root["info"].(map[string]any)
	if info == nil {
		return nil, fmt.Errorf("export has no session info")
	}
	sid := newID("ses", true)
	info["id"] = sid
	messages, _ := root["messages"].([]any)
	msgIDs := map[string]string{}
	for _, m := range messages {
		mm, _ := m.(map[string]any)
		mi, ok := mm["info"].(map[string]any)
		if !ok {
			return nil, fmt.Errorf("export message has no info")
		}
		if old, ok := mi["id"].(string); ok {
			msgIDs[old] = newID("msg", false)
		}
	}
	for _, m := range messages {
		mm, _ := m.(map[string]any)
		mi, _ := mm["info"].(map[string]any)
		old, _ := mi["id"].(string)
		mid := msgIDs[old]
		mi["id"] = mid
		mi["sessionID"] = sid
		if p, ok := mi["parentID"].(string); ok && msgIDs[p] != "" {
			mi["parentID"] = msgIDs[p]
		}
		parts, _ := mm["parts"].([]any)
		for _, p := range parts {
			pm, ok := p.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("export part is not an object")
			}
			pm["id"] = newID("prt", false)
			pm["sessionID"] = sid
			pm["messageID"] = mid
		}
	}
	return json.Marshal(root)
}

// exportSession runs opencode's export in dir and returns just the JSON.
//
// 1.x prints "Exporting session: <id>" before the document, so the output
// does not parse as-is. This is the same trap as `gh gist view --raw`
// prepending a gist description: a flag's output is not always only what its
// name implies.
func exportSession(ctx context.Context, bin, id, dir string, env []string, v2 bool) ([]byte, error) {
	cmd := exec.CommandContext(ctx, bin, exportArgs(v2, id)...)
	cmd.Dir = dir
	cmd.Env = env
	out, err := adapter.Output(cmd)
	if err != nil {
		return nil, fmt.Errorf("opencode export %s: %w", id, err)
	}
	if i := bytes.IndexByte(out, '{'); i > 0 {
		out = out[i:]
	}
	if !json.Valid(out) {
		return nil, fmt.Errorf("opencode export %s did not return JSON", id)
	}
	return out, nil
}

// truncateExport drops every message after the anchored one, and reports how
// many survived.
func truncateExport(doc []byte, anchor string) ([]byte, int, error) {
	var root map[string]json.RawMessage
	if err := json.Unmarshal(doc, &root); err != nil {
		return nil, 0, err
	}
	raw, ok := root["messages"]
	if !ok {
		return nil, 0, fmt.Errorf("export has no messages")
	}
	var messages []json.RawMessage
	if err := json.Unmarshal(raw, &messages); err != nil {
		return nil, 0, err
	}

	// Sort by recorded creation time rather than trusting the export's order.
	// "Everything after the anchor" is only meaningful against the conversation's
	// own sequence, and this is a boundary with an external tool whose ordering
	// swrm does not control.
	type wrapper struct {
		Info struct {
			ID   string `json:"id"`
			Time struct {
				Created int64 `json:"created"`
			} `json:"time"`
		} `json:"info"`
	}
	decoded := make([]wrapper, len(messages))
	order := make([]int, len(messages))
	for i, m := range messages {
		_ = json.Unmarshal(m, &decoded[i])
		order[i] = i
	}
	sort.SliceStable(order, func(x, y int) bool {
		return decoded[order[x]].Info.Time.Created < decoded[order[y]].Info.Time.Created
	})
	sorted := make([]json.RawMessage, len(messages))
	for i, idx := range order {
		sorted[i] = messages[idx]
	}
	messages = sorted

	cut := -1
	for i, idx := range order {
		if decoded[idx].Info.ID == anchor {
			cut = i
			break
		}
	}
	if cut < 0 {
		return nil, 0, nil
	}

	kept := messages[:cut+1]
	encoded, err := json.Marshal(kept)
	if err != nil {
		return nil, 0, err
	}
	root["messages"] = encoded
	out, err := json.Marshal(root)
	return out, len(kept), err
}

// sessionIDs is the set of session ids currently in OpenCode storage.
func sessionIDs(dataDir string) map[string]bool {
	out := map[string]bool{}
	if ids, err := readDatabaseIDs(context.Background(), filepath.Join(dataDir, "opencode.db")); err == nil {
		for _, id := range ids {
			out[id] = true
		}
	}
	matches, _ := adapter.GlobIn(dataDir, "storage", "session", "*", "ses_*.json")
	direct, _ := adapter.GlobIn(dataDir, "storage", "session", "ses_*.json")
	for _, p := range append(matches, direct...) {
		out[strings.TrimSuffix(filepath.Base(p), ".json")] = true
	}
	return out
}

// Delete asks opencode to forget a session. Its storage spans three
// directories, so a file move alone always leaves something behind — this is
// what makes removal complete.
func (a *Adapter) Delete(ctx context.Context, s adapter.Session) error {
	bin, ok := a.binary()
	if !ok {
		return fmt.Errorf("opencode is not installed, so it cannot be asked to forget %s", s.ID)
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	env, err := account.ResumeEnv("opencode", s.Account, s.SourcePath)
	if err != nil {
		return err
	}
	m, err := major(ctx, bin, "")
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, bin, deleteArgs(m >= 2, s.ID)...)
	cmd.Dir = existingDir(s.Cwd)
	cmd.Env = env
	out, err := adapter.CombinedOutput(cmd)
	if err != nil {
		return fmt.Errorf("opencode session delete %s: %w: %s", s.ID, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// SessionFiles is the whole individually-owned JSON storage triple. The
// SQLite database is shared by all sessions, so a database-backed session has
// no safely movable file of its own.
func (a *Adapter) SessionFiles(s adapter.Session) []string {
	if s.SourcePath == "" || isDatabaseSession(s) {
		return nil
	}
	files := []string{s.SourcePath}

	dataDir := a.dataDirOf(s)
	msgDir := filepath.Join(dataDir, "storage", "message", s.ID)
	entries, err := os.ReadDir(msgDir)
	if err != nil {
		return files
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		files = append(files, filepath.Join(msgDir, e.Name()))
		msgID := strings.TrimSuffix(e.Name(), ".json")
		partDir := filepath.Join(dataDir, "storage", "part", msgID)
		parts, err := os.ReadDir(partDir)
		if err != nil {
			continue
		}
		for _, p := range parts {
			if !p.IsDir() {
				files = append(files, filepath.Join(partDir, p.Name()))
			}
		}
	}
	return files
}
