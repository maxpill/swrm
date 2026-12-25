// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package opencode

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"slices"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

func execDB(t *testing.T, a *Adapter, statements ...string) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(a.DataDir, "opencode.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	for _, s := range statements {
		if _, err := db.Exec(s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
}

// OpenCode writes a reply's text after the session row's last update, so a
// scan in between saw the same session row and the same number of messages.
func TestTextWrittenAfterTheSessionRowIsRescanned(t *testing.T) {
	for _, tc := range []struct {
		name, id      string
		v2, parts     bool
		before, after string
	}{
		{"1.x new part", "ses_db_2", false, false,
			`insert into message values ('msg_late', 'ses_db_2', 1769699632000, 1769699632000, '{"role":"assistant"}')`,
			`insert into part values ('part_late', 'msg_late', 'ses_db_2', 1769699645000, 1769699645000, '{"type":"text","text":"Rebuilt."}')`},
		{"1.x longer part", "ses_db_1", false, false,
			`update part set time_updated = 1 where id = 'part_db_2'`,
			`update part set time_updated = 1769699629000, data = '{"type":"text","text":"I updated the parser."}' where id = 'part_db_2'`},
		{"2.x inline content", "ses_v2_only", true, false,
			`insert into session_message values ('msg_late', 'ses_v2_only', 'assistant', 3, 1769699803000, 1769699803000, '{"content":[]}')`,
			`update session_message set time_updated = 1769699815000, data = '{"content":[{"type":"text","text":"OK again"}]}' where id = 'msg_late'`},
		{"2.x part row", "ses_v2_parts", true, true,
			`insert into session_message values ('msg_late', 'ses_v2_parts', 'assistant', 3, 1796394704000, 1796394704000, '{"content":[]}')`,
			`insert into session_part values ('msg_late', 'ses_v2_parts', 0, 'text', null, 1796394790000, 1796394790000, '{"type":"text","text":"One more thing."}')`},
		{"2.x longer part row", "ses_v2_parts", true, true,
			`update session_part set time_updated = 1 where ordinal = 4`,
			`update session_part set time_updated = 1796394790000, data = '{"type":"text","text":"Two files; both are fixed and tested."}' where ordinal = 4`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := databaseFixture(t)
			if tc.v2 {
				addV2Tables(t, a)
			}
			if tc.parts {
				execFixture(t, a, "v2_tools.sql")
			}
			execDB(t, a, tc.before)
			first := scanOne(t, a, nil, tc.id)
			execDB(t, a, tc.after)
			second := scanOne(t, a, &first, tc.id)
			if second.Fingerprint == first.Fingerprint {
				t.Errorf("fingerprint stayed %q, so the search index keeps the old text", first.Fingerprint)
			}
			msgs, err := a.Messages(context.Background(), second)
			if err != nil || second.MessageCount != len(msgs) {
				t.Errorf("MessageCount %d, Messages %d, %v", second.MessageCount, len(msgs), err)
			}
			if again := scanOne(t, a, &second, tc.id); again.Fingerprint != second.Fingerprint {
				t.Errorf("an unchanged session changed fingerprint: %q, %q", second.Fingerprint, again.Fingerprint)
			}
		})
	}
}

func scanOne(t *testing.T, a *Adapter, known *adapter.Session, id string) adapter.Session {
	t.Helper()
	opts := adapter.ListOpts{Known: map[string]adapter.Session{}}
	if known != nil {
		opts.Known[known.SourcePath] = *known
	}
	sessions, err := a.ListSessions(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(sessions, func(s adapter.Session) bool { return s.ID == id })
	if i < 0 {
		t.Fatalf("%s not listed", id)
	}
	return sessions[i]
}

func TestOpenCode2ToolsCarryExitAndAnswers(t *testing.T) {
	call := func(raw string) adapter.ToolCall {
		t.Helper()
		var it v2Item
		if err := json.Unmarshal([]byte(raw), &it); err != nil {
			t.Fatal(err)
		}
		return it.toolCall()
	}
	bash := func(exit string) adapter.ToolCall {
		return call(`{"type":"tool","name":"bash","state":{"status":"completed","input":{"command":"go vet"},
			"content":[{"type":"text","text":"vet: bad"}],"metadata":{"output":"vet: bad","exit":` + exit + `}}}`)
	}
	if tc := bash("1"); !tc.Failed || tc.Output != "vet: bad" {
		t.Errorf("a command that exited 1 = %#v", tc)
	}
	for _, exit := range []string{"0", "null"} {
		if tc := bash(exit); tc.Failed || tc.Output != "vet: bad" {
			t.Errorf("exit %s = %#v", exit, tc)
		}
	}
	asked := call(`{"type":"tool","name":"question","state":{"status":"completed",
		"input":{"questions":[{"question":"Which parser?"},{"question":"Commit?"}]},"content":[],
		"metadata":{"answers":[["old","new"],["no"]]}}}`)
	want := []adapter.Question{{Text: "Which parser?", Answer: "old, new"}, {Text: "Commit?", Answer: "no"}}
	if !slices.Equal(asked.Questions, want) || asked.Failed {
		t.Errorf("got %+v, want %+v", asked, want)
	}
}
