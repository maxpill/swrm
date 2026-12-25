// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package codex

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

const (
	legacyID = "f6633f46-3c8a-4791-b6b3-d985eeb70143"
	newID    = "01a0aecd-81ba-7e52-943a-8a2126cc4f8e"
)

func writeRollout(t *testing.T, home, name string, lines ...string) string {
	t.Helper()
	dir := filepath.Join(home, "sessions", "2026", "09", "01")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func listByID(t *testing.T, home string) map[string]adapter.Session {
	t.Helper()
	ss, err := (&Adapter{Home: home}).ListSessions(context.Background(), adapter.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]adapter.Session{}
	for _, s := range ss {
		out[s.ID] = s
	}
	return out
}

func eventRollout(id, extra string) []string {
	return []string{
		`{"timestamp":"2026-09-01T10:00:00.000Z","type":"session_meta","payload":{"id":"` + id + `","cwd":"/w"` + extra + `}}`,
		`{"timestamp":"2026-09-01T10:00:01.000Z","type":"turn_context","payload":{"model":"gpt-first"}}`,
		`{"timestamp":"2026-09-01T10:00:02.000Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"# AGENTS.md instructions for /w\n\nrules"}]}}`,
		`{"timestamp":"2026-09-01T10:00:03.000Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"<environment_context><cwd>/w</cwd></environment_context>"}]}}`,
		`{"timestamp":"2026-09-01T10:00:04.000Z","type":"event_msg","payload":{"type":"user_message","message":"fix the flaky test"}}`,
		`{"timestamp":"2026-09-01T10:00:05.000Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"fix the flaky test"}]}}`,
		`{"timestamp":"2026-09-01T10:00:06.000Z","type":"turn_context","payload":{"model":"gpt-last"}}`,
		`{"timestamp":"2026-09-01T10:00:07.000Z","type":"event_msg","payload":{"type":"agent_message","message":"done","phase":"final_answer"}}`,
		`{"timestamp":"2026-09-01T10:05:00.000Z","type":"event_msg","payload":{"type":"token_count"}}`,
	}
}

func TestLegacyRolloutUsesHeaderAndFullUUID(t *testing.T) {
	home := t.TempDir()
	writeRollout(t, home, "rollout-2025-08-20T09-50-23-"+legacyID+".jsonl",
		`{"id":"`+legacyID+`","timestamp":"2025-08-20T07:50:23.554Z","instructions":null,"git":{"branch":"dev"}}`,
		`{"record_type":"state"}`,
		`{"type":"message","id":null,"role":"user","content":[{"type":"input_text","text":"<environment_context>\n<cwd>/Users/x/proj</cwd>\n</environment_context>"}]}`,
		`{"type":"message","id":null,"role":"user","content":[{"type":"input_text","text":"analyze the codebase"}]}`,
		`{"type":"message","id":null,"role":"assistant","content":[{"type":"output_text","text":"ok"}]}`,
	)
	s, ok := listByID(t, home)[legacyID]
	if !ok {
		t.Fatalf("legacy session missing or wrong id: %v", listByID(t, home))
	}
	if s.Cwd != "/Users/x/proj" || s.Branch != "dev" || s.CreatedAt.IsZero() {
		t.Errorf("cwd=%q branch=%q created=%v", s.Cwd, s.Branch, s.CreatedAt)
	}
	if s.Title != "analyze the codebase" || s.MessageCount != 2 {
		t.Errorf("title=%q count=%d", s.Title, s.MessageCount)
	}
	msgs, err := (&Adapter{Home: home}).Messages(context.Background(), s)
	if err != nil || len(msgs) != 2 || msgs[0].Text != "analyze the codebase" || msgs[1].Speaker != "Codex" {
		t.Errorf("messages = %+v, err %v", msgs, err)
	}
}

func TestIDFromFilenameIsFullUUID(t *testing.T) {
	got := idFromFilename("/x/rollout-2025-08-20T09-50-23-" + legacyID + ".jsonl")
	if got != legacyID {
		t.Errorf("id = %q", got)
	}
	if idFromFilename("/x/rollout-garbage.jsonl") != "" {
		t.Error("non-UUID tail accepted")
	}
}

func TestSubagentRolloutSkipped(t *testing.T) {
	home := t.TempDir()
	writeRollout(t, home, "rollout-2026-09-01T10-00-00-"+newID+".jsonl",
		eventRollout(newID, `,"source":{"subagent":{"other":"guardian"}}`)...)
	if got := listByID(t, home); len(got) != 0 {
		t.Errorf("subagent rollout listed: %v", got)
	}
}

func TestSubagentRolloutStopsAtSessionMeta(t *testing.T) {
	p := writeRollout(t, t.TempDir(), "rollout-2026-09-01T10-00-00-"+newID+".jsonl",
		eventRollout(newID, `,"source":{"subagent":{"other":"guardian"}}`)...)
	m, err := scanRollout(context.Background(), p)
	if err != nil || !m.subagent {
		t.Fatalf("subagent = %v, err = %v", m.subagent, err)
	}
	if m.model != "" {
		t.Errorf("read past session_meta: model = %q", m.model)
	}
}

func TestStringSourceIsNotASubagent(t *testing.T) {
	home := t.TempDir()
	writeRollout(t, home, "rollout-2026-09-01T10-00-00-"+newID+".jsonl", eventRollout(newID, `,"source":"cli"`)...)
	if _, ok := listByID(t, home)[newID]; !ok {
		t.Error(`source:"cli" session dropped`)
	}
}

func TestSessionIndexTitleWinsAndRenamesRefresh(t *testing.T) {
	home := t.TempDir()
	writeRollout(t, home, "rollout-2026-09-01T10-00-00-"+newID+".jsonl", eventRollout(newID, "")...)
	if got := listByID(t, home)[newID].Title; got != "fix the flaky test" {
		t.Fatalf("title without index = %q, want the first typed message", got)
	}

	idx := filepath.Join(home, "session_index.jsonl")
	rows := `{"id":"` + newID + `","thread_name":"old name","updated_at":"x"}` + "\n" +
		`{"id":"` + newID + `","thread_name":"Przeprowadź audyt","updated_at":"y"}` + "\n"
	if err := os.WriteFile(idx, []byte(rows), 0o644); err != nil {
		t.Fatal(err)
	}
	a := &Adapter{Home: home}
	first, err := a.ListSessions(context.Background(), adapter.ListOpts{})
	if err != nil || first[0].Title != "Przeprowadź audyt" {
		t.Fatalf("index title = %+v, err %v", first, err)
	}

	// Rename after the rollout was cached: the fingerprint is unchanged, the
	// title must still follow the index.
	known := map[string]adapter.Session{first[0].SourcePath: first[0]}
	rows += `{"id":"` + newID + `","thread_name":"Renamed","updated_at":"z"}` + "\n"
	if err := os.WriteFile(idx, []byte(rows), 0o644); err != nil {
		t.Fatal(err)
	}
	second, err := a.ListSessions(context.Background(), adapter.ListOpts{Known: known})
	if err != nil || second[0].Title != "Renamed" {
		t.Fatalf("cached title = %+v, err %v", second, err)
	}
}

func TestSessionsWithoutTypedInputAreDropped(t *testing.T) {
	home := t.TempDir()
	imported := "01a0aecd-0000-7e52-943a-8a2126cc4f01"
	writeRollout(t, home, "rollout-2026-09-01T10-00-00-"+imported+".jsonl",
		`{"timestamp":"2026-09-01T10:00:00Z","type":"session_meta","payload":{"id":"`+imported+`","cwd":"/w"}}`,
		`{"timestamp":"2026-09-01T10:00:01Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"<command-name>/usage</command-name>"}]}}`,
	)
	writeRollout(t, home, "rollout-2026-09-01T11-00-00-"+newID+".jsonl", eventRollout(newID, "")...)
	got := listByID(t, home)
	if _, ok := got[imported]; ok {
		t.Error("session with only a slash-command echo was listed")
	}
	if _, ok := got[newID]; !ok {
		t.Error("real session dropped")
	}
}

func TestLastModelLastTimestampAndCount(t *testing.T) {
	home := t.TempDir()
	writeRollout(t, home, "rollout-2026-09-01T10-00-00-"+newID+".jsonl", eventRollout(newID, "")...)
	s := listByID(t, home)[newID]
	if s.Model != "gpt-last" {
		t.Errorf("model = %q, want the last turn_context", s.Model)
	}
	if got := s.LastActiveAt.UTC().Format("15:04:05"); got != "10:05:00" {
		t.Errorf("LastActiveAt = %s, want the last record's timestamp", got)
	}
	if s.MessageCount != 2 {
		t.Errorf("MessageCount = %d, want user_message + agent_message", s.MessageCount)
	}
}

func TestMessagesUseEventsNotInjectedBlocks(t *testing.T) {
	home := t.TempDir()
	p := writeRollout(t, home, "rollout-2026-09-01T10-00-00-"+newID+".jsonl", eventRollout(newID, "")...)
	a := &Adapter{Home: home}
	msgs, err := a.Messages(context.Background(), adapter.Session{SourcePath: p})
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 2 || msgs[0].Text != "fix the flaky test" || msgs[1].Text != "done" {
		t.Fatalf("messages = %+v", msgs)
	}
	// The user event's response_item twin follows on line 5; a fork cut there keeps it.
	if msgs[0].Anchor != "line:5" || msgs[1].Anchor != "line:7" {
		t.Errorf("anchors = %q, %q", msgs[0].Anchor, msgs[1].Anchor)
	}
	tr, err := a.Transcript(context.Background(), adapter.Session{SourcePath: p})
	if err != nil || strings.Contains(tr, "AGENTS.md") || strings.Contains(tr, "environment_context") {
		t.Errorf("transcript leaked injected context: %q, err %v", tr, err)
	}
}

func TestSlashCommandOnlyEventSessionIsDropped(t *testing.T) {
	home := t.TempDir()
	writeRollout(t, home, "rollout-2026-09-01T10-00-00-"+newID+".jsonl",
		`{"timestamp":"2026-09-01T10:00:00Z","type":"session_meta","payload":{"id":"`+newID+`","cwd":"/w"}}`,
		`{"timestamp":"2026-09-01T10:00:01Z","type":"event_msg","payload":{"type":"user_message","message":"<command-name>/model</command-name> <command-message>model</command-message>"}}`,
	)
	if _, ok := listByID(t, home)[newID]; ok {
		t.Error("session whose only typed input is a slash command was listed")
	}
}

func TestExternalImportUsesTurnStartTimes(t *testing.T) {
	home := t.TempDir()
	writeRollout(t, home, "rollout-2026-12-16T14-31-52-"+newID+".jsonl",
		append(eventRollout(newID, ""),
			`{"timestamp":"2026-12-16T13:31:52.042Z","type":"event_msg","payload":{"type":"task_started","turn_id":"external-import-turn-1","started_at":1795513964}}`,
			`{"timestamp":"2026-12-16T13:31:52.048Z","type":"event_msg","payload":{"type":"task_started","turn_id":"external-import-turn-2","started_at":1795511056}}`,
			`{"timestamp":"2026-12-16T13:31:52.049Z","type":"event_msg","payload":{"type":"task_started","turn_id":"external-import-turn-3","started_at":1795513947}}`)...)
	s := listByID(t, home)[newID]
	if got, want := s.LastActiveAt.Unix(), int64(1795513964); got != want {
		t.Errorf("LastActiveAt = %d, want max started_at %d", got, want)
	}
	if got, want := s.CreatedAt.Unix(), int64(1795511056); got != want {
		t.Errorf("CreatedAt = %d, want min started_at %d", got, want)
	}
}

// Codex Desktop names a thread in state_5.sqlite and never appends it to
// session_index.jsonl; its "Imported session" placeholder is not a name.
func TestStateDBNamesTitleSessions(t *testing.T) {
	home := t.TempDir()
	desktop := "01a0aecd-0000-7e52-943a-8a2126cc4f02"
	imported := "01a0aecd-0000-7e52-943a-8a2126cc4f03"
	for _, id := range []string{newID, desktop, imported} {
		writeRollout(t, home, "rollout-2026-09-01T10-00-00-"+id+".jsonl", eventRollout(id, "")...)
	}
	idx := `{"id":"` + newID + `","thread_name":"index name"}` + "\n"
	if err := os.WriteFile(filepath.Join(home, "session_index.jsonl"), []byte(idx), 0o644); err != nil {
		t.Fatal(err)
	}
	writeStateDB(t, home,
		stateThread{id: newID, name: "renamed in the app"},
		stateThread{id: desktop, name: "Named in Desktop"},
		stateThread{id: imported, name: "Imported session"})
	a := &Adapter{Home: home}
	first, err := a.ListSessions(context.Background(), adapter.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{newID: "renamed in the app", desktop: "Named in Desktop", imported: "fix the flaky test"}
	known := map[string]adapter.Session{}
	for _, s := range first {
		if s.Title != want[s.ID] {
			t.Errorf("%s title = %q, want %q", s.ID, s.Title, want[s.ID])
		}
		s.Title = "stale"
		known[s.SourcePath] = s
	}
	cached, err := a.ListSessions(context.Background(), adapter.ListOpts{Known: known})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range cached {
		if s.ID == desktop && s.Title != "Named in Desktop" {
			t.Errorf("cached session title = %q; a state name applies after the scan", s.Title)
		}
	}
}

// A started_at in milliseconds is a date in the year 58000, which no session
// cache can save.
func TestExternalImportMillisecondStartedAtIsIgnored(t *testing.T) {
	home := t.TempDir()
	writeRollout(t, home, "rollout-2026-12-16T14-31-52-"+newID+".jsonl",
		append(eventRollout(newID, ""),
			`{"timestamp":"2026-12-16T13:31:52.042Z","type":"event_msg","payload":{"type":"task_started","turn_id":"external-import-turn-1","started_at":1795513964000}}`)...)
	s := listByID(t, home)[newID]
	if _, err := json.Marshal(s); err != nil {
		t.Fatalf("session does not marshal: %v", err)
	}
	if got := s.LastActiveAt.Year(); got != 2026 {
		t.Errorf("LastActiveAt year = %d, want the records' 2026", got)
	}
}
