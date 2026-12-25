// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package antigravity

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

// typedPayload is a user step as agy writes it: the prompt at (19,2), with the
// injected <PLAN> block as a second prose string elsewhere in the blob.
func typedPayload(prompt string) []byte {
	inner := append(protoString(1, phantomID), protoString(2, prompt)...)
	plan := "<PLAN>The user is requesting that you think and plan carefully before acting.</PLAN>"
	return append(protoBytes(19, inner), protoString(20, plan)...)
}

func TestUserPromptFieldBeatsHeuristics(t *testing.T) {
	a := &Adapter{Home: t.TempDir()}
	const id = "bbbbbbbb-0000-1111-2222-333333333333"
	writeConvDB(t, a.Home, id, "placeholder prompt for the fixture")
	db, err := sql.Open("sqlite", filepath.Join(a.Home, "conversations", id+".db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("delete from steps"); err != nil {
		t.Fatal(err)
	}
	rows := []struct {
		typ     int
		payload []byte
	}{
		{userStepType, typedPayload("proceed")},
		{15, userPayload("The change is done and the tests pass.")},
		{8, olderToolStep(8, "view_file", `{"AbsolutePath":"/work/notes.md"}`)},
		{userStepType, typedPayload("\x1b[31mstatus\x1b[0m")},
		{15, nil},
	}
	for i, r := range rows {
		if _, err := db.Exec("insert into steps values (?, ?, ?)", i, r.typ, r.payload); err != nil {
			t.Fatal(err)
		}
	}
	_ = db.Close()

	sessions, err := a.ListSessions(context.Background(), adapter.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	var s adapter.Session
	for _, c := range sessions {
		if c.ID == id {
			s = c
		}
	}
	if s.Title != "proceed" {
		t.Errorf("title = %q, want proceed", s.Title)
	}
	msgs, err := a.Messages(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, m := range msgs {
		got = append(got, m.Speaker+": "+m.Text)
	}
	want := []string{"You: proceed", "Assistant: The change is done and the tests pass.", "You: \x1b[31mstatus\x1b[0m"}
	if len(got) != len(want) {
		t.Fatalf("turns = %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("turn %d = %q, want %q", i, got[i], want[i])
		}
	}
	if s.MessageCount != len(msgs) {
		t.Errorf("MessageCount = %d, Messages = %d", s.MessageCount, len(msgs))
	}
}
