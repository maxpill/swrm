// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package antigravity

import (
	"context"
	"database/sql"
	"encoding/binary"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/adapter/conformance"
	"github.com/maxpill/swrm/internal/variant"
)

// The ids the fixture builds. realID also appears in the agy metadata cache;
// phantomID appears only there, so only files on disk may make a session.
const (
	realID    = "0114ba2a-be44-40da-8175-31899384dfb3"
	freshID   = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
	phantomID = "99999999-0000-1111-2222-333333333333"
)

// newFixture builds an agy home: two conversation databases, the stale JSON
// cache that mentions one of them plus a conversation that no longer exists,
// Only the fixture's homes are scanned: SWRM_HOME points at a fresh temp dir,
// so variant.Load() finds no profiles on the developer's machine.
func newFixture(t *testing.T) *Adapter {
	t.Helper()
	t.Setenv("SWRM_HOME", t.TempDir())
	home := t.TempDir()
	mustWrite(t, filepath.Join(home, "cache", "conversation_metadata.json"), `{
	  "conversations": {
	    "`+realID+`": {
	      "summary": {"ID": "`+realID+`", "Title": "", "Preview": "Backend Refactor Verification",
	        "NumSteps": 263, "UpdatedAt": "2025-12-18T10:35:35.102959Z",
	        "WorkspaceURIs": ["file:///Users/test/proj"]},
	      "is_internal": false, "last_modified_time": "2025-12-18T12:01:52.463796258+01:00"
	    },
	    "`+phantomID+`": {
	      "summary": {"ID": "`+phantomID+`", "Title": "long gone", "NumSteps": 2,
	        "UpdatedAt": "2025-12-19T10:00:00Z", "WorkspaceURIs": []},
	      "is_internal": false, "last_modified_time": "2025-12-19T10:00:00Z"
	    }
	  }
	}`)
	mustWrite(t, filepath.Join(home, "cache", "last_conversations.json"),
		`{"/w/from-last-conversations": "`+realID+`"}`)
	mustWrite(t, filepath.Join(home, "history.jsonl"),
		`{"display":"hi","timestamp":1,"workspace":"/w/no-id"}`+"\n"+
			`{"display":"hi","timestamp":2,"workspace":"/w/from-history","conversationId":"`+freshID+`"}`+"\n")

	writeConvDB(t, home, realID, "Verify the backend refactor end to end")
	writeConvDB(t, home, freshID, "Draw a hand illustrated map of the archipelago")
	return &Adapter{Home: home}
}

// writeConvDB creates a conversation database shaped like agy's: a steps
// table whose first row is a user step carrying a protobuf payload.
func writeConvDB(t *testing.T, home, id, prompt string) {
	t.Helper()
	dir := filepath.Join(home, "conversations")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, id+".db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.Exec(`create table steps (idx integer primary key,
		step_type integer not null default 0, step_payload blob)`); err != nil {
		t.Fatal(err)
	}
	rows := []struct {
		typ     int
		payload []byte
	}{
		{userStepType, userPayload(prompt)},
		{15, userPayload("an assistant step nobody should read as the title")},
		{23, nil},
		{8, olderToolStep(8, "view_file", `{"AbsolutePath":"/work/notes.md"}`)},
		{99999, userPayload("a step kind from a future agy nobody can label")},
	}
	for i, r := range rows {
		if _, err := db.Exec("insert into steps values (?, ?, ?)", i, r.typ, r.payload); err != nil {
			t.Fatal(err)
		}
	}
}

// userPayload wraps text the way agy does: a string nested two messages deep,
// behind an id field that must not be mistaken for the prompt.
func userPayload(text string) []byte {
	inner := append(protoString(3, phantomID), protoString(2, text)...)
	return append(protoVarint(1, userStepType), protoBytes(9, inner)...)
}

func protoVarint(field, v int) []byte {
	return append(binary.AppendUvarint(nil, uint64(field)<<3), binary.AppendUvarint(nil, uint64(v))...)
}

func protoBytes(field int, b []byte) []byte {
	out := binary.AppendUvarint(nil, uint64(field)<<3|2)
	out = binary.AppendUvarint(out, uint64(len(b)))
	return append(out, b...)
}

func protoString(field int, s string) []byte { return protoBytes(field, []byte(s)) }

func mustWrite(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func list(t *testing.T, a *Adapter, opts adapter.ListOpts) map[string]adapter.Session {
	t.Helper()
	sessions, err := a.ListSessions(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	out := make(map[string]adapter.Session, len(sessions))
	for _, s := range sessions {
		out[s.ID] = s
	}
	if len(out) != len(sessions) {
		t.Fatalf("duplicate ids in %d sessions", len(sessions))
	}
	return out
}

func TestConformance(t *testing.T) {
	conformance.Run(t, newFixture(t))
}

// The JSON cache may describe conversations that no longer exist, so only files on disk may produce a session.
func TestListsConversationsOnDiskNotTheStaleCache(t *testing.T) {
	got := list(t, newFixture(t), adapter.ListOpts{})
	if len(got) != 2 {
		t.Fatalf("listed %d sessions, want the 2 databases on disk", len(got))
	}
	if _, ok := got[phantomID]; ok {
		t.Error("listed a conversation that only the stale cache knows about — resume would fail")
	}
	for _, id := range []string{realID, freshID} {
		if _, ok := got[id]; !ok {
			t.Errorf("conversation %s is on disk but was not listed", id)
		}
	}
}

// The title comes from the first user step's payload, not from the cache and
// not from the ids that share the blob with it.
func TestTitleComesFromTheOpeningPrompt(t *testing.T) {
	got := list(t, newFixture(t), adapter.ListOpts{})

	fresh := got[freshID]
	if want := "Draw a hand illustrated map of the archipelago"; fresh.Title != want {
		t.Errorf("Title = %q, want %q", fresh.Title, want)
	}
	if fresh.MessageCount != 2 {
		t.Errorf("MessageCount = %d, want the 2 text turns", fresh.MessageCount)
	}
	// The database wins over the cache: the cache's step count is from a
	// version of this conversation that is years stale.
	real := got[realID]
	if want := "Verify the backend refactor end to end"; real.Title != want {
		t.Errorf("Title = %q, want the payload's %q over the cache's preview", real.Title, want)
	}
	if real.MessageCount != 2 {
		t.Errorf("MessageCount = %d, want the database's 2 turns over the cache's 263", real.MessageCount)
	}
}

// Neither of agy's two workspace sources covers every conversation, so both
// are read and a conversation in neither simply has no cwd.
func TestWorkspaceComesFromBothSources(t *testing.T) {
	got := list(t, newFixture(t), adapter.ListOpts{})
	if want := "/w/from-last-conversations"; got[realID].Cwd != want {
		t.Errorf("Cwd = %q, want %q from last_conversations.json", got[realID].Cwd, want)
	}
	if want := "/w/from-history"; got[freshID].Cwd != want {
		t.Errorf("Cwd = %q, want %q from history.jsonl", got[freshID].Cwd, want)
	}
}

// Reopening 78 databases on every keystroke would make rescan unusable, so an
// unchanged file must be served from the cache untouched.
func TestUnchangedConversationsAreNotReopened(t *testing.T) {
	a := newFixture(t)
	first := list(t, a, adapter.ListOpts{})

	known := map[string]adapter.Session{}
	for _, s := range first {
		s.Title = "sentinel: served from cache"
		known[s.SourcePath] = s
	}
	for _, s := range list(t, a, adapter.ListOpts{Known: known}) {
		if s.Title != "sentinel: served from cache" {
			t.Errorf("%s was re-read despite an unchanged fingerprint", s.ID)
		}
	}

	// A changed file must be re-read: same path, new fingerprint.
	stale := map[string]adapter.Session{}
	for _, s := range first {
		s.Title, s.Fingerprint = "sentinel", "0:0"
		stale[s.SourcePath] = s
	}
	for _, s := range list(t, a, adapter.ListOpts{Known: stale}) {
		if s.Title == "sentinel" {
			t.Errorf("%s kept a cached entry whose fingerprint no longer matches", s.ID)
		}
	}
}

// A conversation whose database is unreadable still belongs in the list — the
// file is the evidence it exists. Losing the title is the acceptable part.
func TestUnreadableConversationStillLists(t *testing.T) {
	a := newFixture(t)
	mustWrite(t, filepath.Join(a.Home, "conversations", "cccccccc-0000-0000-0000-000000000000.db"),
		"this is not a database")

	got := list(t, a, adapter.ListOpts{})
	if len(got) != 3 {
		t.Fatalf("listed %d sessions, want 3", len(got))
	}
	s := got["cccccccc-0000-0000-0000-000000000000"]
	if s.Title != "(untitled)" {
		t.Errorf("Title = %q, want the untitled placeholder", s.Title)
	}
	if s.LastActiveAt.IsZero() {
		t.Error("LastActiveAt is zero — the file's mtime is always available")
	}
}

// The -shm and -wal files agy leaves next to a live conversation are not
// conversations.
func TestWALSiblingsAreNotSessions(t *testing.T) {
	a := newFixture(t)
	for _, suffix := range []string{".db-shm", ".db-wal", ".tmp"} {
		mustWrite(t, filepath.Join(a.Home, "conversations", freshID+suffix), "x")
	}
	if got := list(t, a, adapter.ListOpts{}); len(got) != 2 {
		t.Errorf("listed %d sessions, want 2 — WAL siblings were counted", len(got))
	}
}

// agy installed but never used is the first-run state, not an error.
func TestNoConversationsDirIsEmptyNotAnError(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	a := &Adapter{Home: t.TempDir()}
	sessions, err := a.ListSessions(context.Background(), adapter.ListOpts{})
	if err != nil || len(sessions) != 0 {
		t.Errorf("got %d sessions, err %v", len(sessions), err)
	}
}

// Transcript must carry every turn's prose, or those sessions are not searchable.
func TestTranscriptCarriesEveryTurnsProse(t *testing.T) {
	a := newFixture(t)
	sessions := list(t, a, adapter.ListOpts{})

	got, err := a.Transcript(context.Background(), sessions[freshID])
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Draw a hand illustrated map of the archipelago", // user
		"an assistant step nobody should read as the title",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("transcript is missing %q:\n%s", want, got)
		}
	}
	// A step kind this build cannot label is skipped, not guessed at, and
	// what a tool read is not the conversation.
	if strings.Contains(got, "future agy") || strings.Contains(got, "what the tool printed") {
		t.Errorf("more than the turns was indexed:\n%s", got)
	}
	// The capability and the method have to agree; conformance enforces it,
	// but state it here too since flipping one is the easy mistake.
	if !a.Capabilities().IndexableTranscript {
		t.Error("Transcript works but IndexableTranscript is false, so nothing indexes it")
	}
}

func TestPreviewRendersTheConversation(t *testing.T) {
	a := newFixture(t)
	sessions := list(t, a, adapter.ListOpts{})

	got, err := a.Preview(context.Background(), sessions[freshID], 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"▸ You", "▸ Assistant",
		"Draw a hand illustrated map of the archipelago"} {
		if !strings.Contains(got, want) {
			t.Errorf("preview is missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "future agy") {
		t.Errorf("an unrecognised step kind was rendered:\n%s", got)
	}
	if strings.Contains(got, "▸ tool") {
		t.Errorf("a tool step was rendered as a turn:\n%s", got)
	}

	// An unreadable database must still produce a pane rather than an error:
	// the session is real, only its body is missing.
	broken := adapter.Session{ID: "x", SourcePath: filepath.Join(a.Home, "nope.db"), MessageCount: 3}
	out, err := a.Preview(context.Background(), broken, 0)
	if err != nil {
		t.Errorf("Preview errored on an unreadable database: %v", err)
	}
	if !strings.Contains(out, "no readable transcript") {
		t.Errorf("preview = %q", out)
	}
}

func TestResumeCommand(t *testing.T) {
	spec, err := newFixture(t).ResumeCommand(adapter.Session{ID: "abc", Cwd: "/tmp"})
	if err != nil {
		t.Fatal(err)
	}
	if len(spec.Args) != 2 || spec.Args[0] != "--conversation" {
		t.Errorf("Args = %v", spec.Args)
	}
}

func TestListSessionsMultiAccount(t *testing.T) {
	a := newFixture(t)
	swrmHome := t.TempDir()
	t.Setenv("SWRM_HOME", swrmHome)

	s, err := variant.Load()
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.Add(variant.Variant{CLI: "antigravity", Name: "work"})
	if err != nil {
		t.Fatal(err)
	}

	profileCliHome := filepath.Join(p.Home, ".gemini", "antigravity-cli")
	profileConvID := "11111111-2222-3333-4444-555555555555"
	writeConvDB(t, profileCliHome, profileConvID, "Work account conversation")

	sessions := list(t, a, adapter.ListOpts{})
	if _, ok := sessions[profileConvID]; !ok {
		t.Errorf("expected session %s from profile home to be listed", profileConvID)
	}
}

const childID = "cccccccc-0000-1111-2222-333333333333"

// writeSummaries creates conversation_summaries.db with the columns swrm reads.
func writeSummaries(t *testing.T, home string, rows [][]any) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(home, "conversation_summaries.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.Exec(`create table conversation_summaries (conversation_id text,
		title text not null default "", preview text not null default "",
		last_modified_time datetime not null, last_user_input_time datetime not null,
		workspace_uris text not null, parent_conversation_id text not null default "",
		raw_summary blob)`); err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if _, err := db.Exec("insert into conversation_summaries values (?, ?, ?, ?, ?, ?, ?, ?)", r...); err != nil {
			t.Fatal(err)
		}
	}
}

func createdSummary(sec int) []byte {
	return protoBytes(summaryCreatedField, protoVarint(1, sec))
}

func TestSummariesDriveTitleCwdTimesAndChildren(t *testing.T) {
	a := newFixture(t)
	writeConvDB(t, a.Home, childID, "a subagent task")
	writeSummaries(t, a.Home, [][]any{
		{realID, "AcmeWorker Phase One", "raw prompt", "2026-09-25 14:17:20.028925+00:00",
			"2026-09-25 14:08:43.341015+00:00", `["file:///Users/test/My%20Proj"]`, "", createdSummary(1790000000)},
		{freshID, "", "Generated Name", "2026-09-26 10:00:00+00:00",
			"0001-01-01 00:00:00+00:00", `[]`, "", createdSummary(0)},
		{childID, "child", "child", "2026-09-26 10:00:00+00:00",
			"0001-01-01 00:00:00+00:00", `[]`, realID, nil},
	})

	got := list(t, a, adapter.ListOpts{})
	if _, ok := got[childID]; ok {
		t.Error("subagent conversation was listed")
	}
	real := got[realID]
	if real.Title != "AcmeWorker Phase One" || real.Cwd != "/Users/test/My Proj" {
		t.Errorf("real = %q in %q, want the summary's title and decoded workspace", real.Title, real.Cwd)
	}
	if real.CreatedAt.Unix() != 1790000000 {
		t.Errorf("CreatedAt = %v, want the summary's creation time", real.CreatedAt)
	}
	if want := "2026-09-25T14:17:20Z"; real.LastActiveAt.UTC().Format(time.RFC3339) != want {
		t.Errorf("LastActiveAt = %v, want %s", real.LastActiveAt, want)
	}
	fresh := got[freshID]
	if fresh.Title != "Generated Name" || fresh.Cwd != "/w/from-history" || !fresh.CreatedAt.IsZero() {
		t.Errorf("fresh = %q in %q created %v, want preview title, fallback cwd, no creation time",
			fresh.Title, fresh.Cwd, fresh.CreatedAt)
	}

	known := map[string]adapter.Session{}
	for _, s := range got {
		s.Title = "stale"
		known[s.SourcePath] = s
	}
	for _, s := range list(t, a, adapter.ListOpts{Known: known}) {
		if s.Title == "stale" {
			t.Errorf("%s: cached session did not pick up the summary title", s.ID)
		}
	}
}

func TestPromptTitleDropsWrapperTags(t *testing.T) {
	a := newFixture(t)
	writeConvDB(t, a.Home, childID, "<PLAN>The user is requesting a refactor</PLAN>")
	got := list(t, a, adapter.ListOpts{})
	if want := "The user is requesting a refactor"; got[childID].Title != want {
		t.Errorf("Title = %q, want %q", got[childID].Title, want)
	}
}

// A tool step rides on the turn it belongs to; it is never a turn of its own.
func TestMessagesFoldToolSteps(t *testing.T) {
	a := newFixture(t)
	s := adapter.Session{SourcePath: filepath.Join(a.Home, "conversations", realID+".db")}
	msgs, err := a.Messages(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 2 || msgs[0].Speaker != "You" || msgs[1].Speaker != "Assistant" {
		t.Fatalf("turns = %#v", msgs)
	}
	if len(msgs[0].Tools) != 0 || len(msgs[1].Tools) != 1 || msgs[1].Tools[0].Summary != "/work/notes.md" {
		t.Errorf("tools = %#v / %#v", msgs[0].Tools, msgs[1].Tools)
	}
}

func TestLegacyStoredTitleBeatsTheOpeningPrompt(t *testing.T) {
	a := newFixture(t)
	mustWrite(t, filepath.Join(a.Home, "cache", "conversation_metadata.json"), `{"conversations": {"`+realID+`": {
	  "summary": {"ID": "`+realID+`", "Title": "Backend refactor", "Preview": "ignored", "NumSteps": 1}}}}`)
	if got := list(t, a, adapter.ListOpts{})[realID].Title; got != "Backend refactor" {
		t.Errorf("Title = %q, want the stored title", got)
	}
}

// agy records an --add-dir as the conversation's workspace, so a handoff
// that granted swrm's handoff dir filed the conversation under it.
func TestHandoffDirIsNeverAWorkspace(t *testing.T) {
	if _, ok := any(New()).(adapter.ExtraDirs); ok {
		t.Error("antigravity takes extra dirs, which agy turns into the workspace")
	}
}

// agy 1.6 has `agy login`, so a profile can sign in from `swrm profile login`.
func TestLoginIsScripted(t *testing.T) {
	if got := New().Descriptor().LoginArgs; !slices.Equal(got, []string{"login"}) {
		t.Errorf("LoginArgs = %q", got)
	}
}
