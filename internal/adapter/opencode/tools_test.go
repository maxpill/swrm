// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package opencode

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

func checkToolTurns(t *testing.T, msgs []adapter.Message, anchors [2]string) {
	t.Helper()
	if len(msgs) != 2 || msgs[0].Anchor != anchors[0] || msgs[1].Anchor != anchors[1] {
		t.Fatalf("messages = %#v", msgs)
	}
	first, second := msgs[0].Tools, msgs[1].Tools
	if len(first) != 1 || first[0].Name != "read" || first[0].Summary != "/w/a.go" || len(first[0].Files) != 0 {
		t.Errorf("first turn tools = %#v", first)
	}
	if len(second) != 4 || second[0].Name != "bash" || second[0].Summary != "go build ./..." {
		t.Fatalf("second turn tools = %#v", second)
	}
	if second[0].Output != "ok" || second[1].Output != "" {
		t.Errorf("outputs = %q, %q; want the bash output trimmed and none for the edit", second[0].Output, second[1].Output)
	}
	if !slices.Equal(second[1].Files, []string{"/w/a.go"}) || second[1].Name != "edit" {
		t.Errorf("edit = %#v", second[1])
	}
	if second[2].Name != "patch" || !slices.Equal(second[2].Files, []string{"/w/x.go", "/w/y.go"}) {
		t.Errorf("patch = %#v", second[2])
	}
	if second[3].Name != "write" || !slices.Equal(second[3].Files, []string{"/w/z.go"}) {
		t.Errorf("trailing write = %#v", second[3])
	}
}

func TestDatabaseMessagesFoldToolActivity(t *testing.T) {
	root := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(root, "opencode.db"))
	if err != nil {
		t.Fatal(err)
	}
	stmts := []string{
		`create table session (id text primary key, directory text, title text, time_created integer, time_updated integer, parent_id text, time_archived integer)`,
		`create table message (id text primary key, session_id text, time_created integer, time_updated integer, data text)`,
		`create table part (id text primary key, message_id text, session_id text, time_created integer, time_updated integer, data text)`,
		`insert into session values ('ses_t', '/w', 'T', 1, 9, null, null)`,
		`insert into message values ('m0', 'ses_t', 1, 1, '{"role":"assistant","time":{"created":1}}')`,
		`insert into message values ('m1', 'ses_t', 2, 2, '{"role":"user","time":{"created":2}}')`,
		`insert into message values ('m2', 'ses_t', 3, 3, '{"role":"assistant","time":{"created":3}}')`,
		`insert into message values ('m3', 'ses_t', 4, 4, '{"role":"assistant","time":{"created":4}}')`,
		`insert into message values ('m4', 'ses_t', 5, 5, '{"role":"assistant","time":{"created":5}}')`,
		`insert into part values ('p0', 'm0', 'ses_t', 1, 1, '{"type":"tool","callID":"c","tool":"read","state":{"status":"completed","input":{"filePath":"/w/a.go"}}}')`,
		`insert into part values ('p1', 'm1', 'ses_t', 2, 2, '{"type":"text","text":"build it"}')`,
		`insert into part values ('p2', 'm2', 'ses_t', 3, 3, '{"type":"text","text":"on it"}')`,
		`insert into part values ('p3', 'm2', 'ses_t', 4, 4, '{"type":"tool","tool":"bash","state":{"input":{"command":"go build ./...","description":"b"},"output":"ok  \n"}}')`,
		`insert into part values ('p4', 'm3', 'ses_t', 5, 5, '{"type":"tool","tool":"edit","state":{"input":{"filePath":"/w/a.go","oldString":"x"}}}')`,
		`insert into part values ('p5', 'm3', 'ses_t', 6, 6, '{"type":"patch","hash":"h","files":["/w/x.go","/w/y.go"]}')`,
		`insert into part values ('p6', 'm4', 'ses_t', 7, 7, '{"type":"tool","tool":"write","state":{"input":{"filePath":"/w/z.go","content":"c"}}}')`,
	}
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			t.Fatal(err)
		}
	}
	_ = db.Close()
	a := &Adapter{DataDir: root}
	msgs, err := a.databaseMessages(context.Background(), filepath.Join(root, "opencode.db"), "ses_t")
	if err != nil {
		t.Fatal(err)
	}
	checkToolTurns(t, msgs, [2]string{"m1", "m2"})

	sessions, err := a.ListSessions(context.Background(), adapter.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 1 || sessions[0].MessageCount != len(msgs) {
		t.Errorf("sessions = %#v, want MessageCount == %d rendered turns", sessions, len(msgs))
	}
}

func TestLegacyMessagesFoldToolActivity(t *testing.T) {
	data := t.TempDir()
	write := func(rel, body string) {
		p := filepath.Join(data, "storage", rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for i, role := range []string{"assistant", "user", "assistant", "assistant", "assistant"} {
		id := "m" + string(rune('0'+i))
		write("message/ses_l/"+id+".json", `{"id":"`+id+`","role":"`+role+`","time":{"created":`+string(rune('1'+i))+`}}`)
	}
	write("part/m0/p.json", `{"type":"tool","tool":"read","state":{"input":{"filePath":"/w/a.go"}}}`)
	write("part/m1/p.json", `{"type":"text","text":"build it"}`)
	write("part/m2/a.json", `{"type":"text","text":"on it"}`)
	write("part/m2/b.json", `{"type":"tool","tool":"bash","state":{"input":{"command":"go build ./..."},"output":"ok  \n"}}`)
	write("part/m3/a.json", `{"type":"tool","tool":"edit","state":{"input":{"filePath":"/w/a.go"}}}`)
	write("part/m3/b.json", `{"type":"patch","files":["/w/x.go","/w/y.go"]}`)
	write("part/m4/a.json", `{"type":"tool","tool":"write","state":{"input":{"filePath":"/w/z.go"}}}`)
	a := &Adapter{DataDir: data}
	msgs, err := a.Messages(context.Background(), adapter.Session{ID: "ses_l"})
	if err != nil {
		t.Fatal(err)
	}
	checkToolTurns(t, msgs, [2]string{"m1", "m2"})
}

func TestToolPartsCarryFailures(t *testing.T) {
	cases := []struct {
		name, part, err string
		failed          bool
	}{
		{"rejected call", `{"type":"tool","tool":"bash","state":{"status":"error","input":{"command":"ls"},"error":"The user rejected permission"}}`, "The user rejected permission", true},
		{"non-zero exit", `{"type":"tool","tool":"bash","state":{"status":"completed","input":{"command":"false"},"output":"","metadata":{"exit":1}}}`, "", true},
		{"success", `{"type":"tool","tool":"bash","state":{"status":"completed","input":{"command":"true"},"output":"ok","metadata":{"exit":0}}}`, "", false},
	}
	for _, c := range cases {
		if tc, ok := toolCall([]byte(c.part), "tool"); !ok || tc.Failed != c.failed || tc.Error != c.err {
			t.Errorf("%s: %#v", c.name, tc)
		}
	}
}

func TestToolPartsCarryAnswers(t *testing.T) {
	tc, _ := toolCall([]byte(`{"type":"tool","tool":"question","state":{"status":"completed",
		"input":{"questions":[{"question":"Which parser?"},{"question":"Commit?"},{"question":"Skipped?"}]},
		"metadata":{"answers":[["old","new"],["no"]]}}}`), "tool")
	want := []adapter.Question{{Text: "Which parser?", Answer: "old, new"}, {Text: "Commit?", Answer: "no"}, {Text: "Skipped?"}}
	if !slices.Equal(tc.Questions, want) {
		t.Errorf("got %+v, want %+v", tc.Questions, want)
	}
}
