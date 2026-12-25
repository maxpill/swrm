// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package antigravity

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
)

func timed(payload []byte, sec int) []byte {
	return append(protoBytes(5, protoBytes(1, protoVarint(1, sec))), payload...)
}

func TestAgyReadsModelBranchAndStepTimes(t *testing.T) {
	a := &Adapter{Home: t.TempDir()}
	const id = "dddddddd-0000-1111-2222-333333333333"
	writeSteps(t, a.Home, id,
		stepRow{userStepType, timed(typedPayload("rename the helper"), 1790000000)},
		stepRow{15, timed(plannerStep("Renamed it.", "thinking about names for a while"), 1790000042)},
	)
	db, err := sql.Open("sqlite", filepath.Join(a.Home, "conversations", id+".db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	for _, q := range []string{
		"create table gen_metadata (idx integer primary key, data blob)",
		"create table trajectory_metadata_blob (id text default 'main' primary key, data blob)",
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	gen := func(model string) []byte { return protoBytes(3, protoString(28, model)) }
	if _, err := db.Exec("insert into gen_metadata values (0, ?), (1, ?)", gen("old-model"), gen("gemini-3.8-flash-high")); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("insert into trajectory_metadata_blob (data) values (?)", protoBytes(1, protoString(4, "main"))); err != nil {
		t.Fatal(err)
	}

	sessions, err := a.ListSessions(context.Background(), adapter.ListOpts{})
	if err != nil || len(sessions) != 1 {
		t.Fatalf("%v %v", sessions, err)
	}
	if s := sessions[0]; s.Model != "gemini-3.8-flash-high" || s.Branch != "main" {
		t.Errorf("model %q branch %q", s.Model, s.Branch)
	}
	msgs, err := a.Messages(context.Background(), sessions[0])
	if err != nil || len(msgs) != 2 {
		t.Fatalf("%v %v", msgs, err)
	}
	if !msgs[0].At.Equal(time.Unix(1790000000, 0)) || !msgs[1].At.Equal(time.Unix(1790000042, 0)) {
		t.Errorf("times %v %v", msgs[0].At, msgs[1].At)
	}
}

func TestAgyWithoutMetaTablesStaysBlank(t *testing.T) {
	a := &Adapter{Home: t.TempDir()}
	writeConvDB(t, a.Home, "eeeeeeee-0000-1111-2222-333333333333", "a prompt long enough to title")
	sessions, err := a.ListSessions(context.Background(), adapter.ListOpts{})
	if err != nil || len(sessions) != 1 || sessions[0].Model != "" || sessions[0].Branch != "" {
		t.Fatalf("%+v %v", sessions, err)
	}
	msgs, _ := a.Messages(context.Background(), sessions[0])
	if len(msgs) == 0 || !msgs[0].At.IsZero() {
		t.Errorf("%+v", msgs)
	}
}

func errorStep(msg string) []byte {
	return append(protoVarint(1, errorStepType), protoBytes(24, protoBytes(3, protoString(1, msg)))...)
}

func TestAgyErrorStepNotesTheUnansweredPrompt(t *testing.T) {
	a := &Adapter{Home: t.TempDir()}
	const id = "ffffffff-0000-1111-2222-333333333333"
	writeSteps(t, a.Home, id,
		stepRow{userStepType, typedPayload("first question")},
		stepRow{errorStepType, errorStep("API error (attempt 1): unavailable")},
		stepRow{15, plannerStep("Here you go.", "thinking about the question for a while")},
		stepRow{userStepType, typedPayload("second question")},
		stepRow{errorStepType, errorStep("Individual quota reached.\x1b[31m Upgrade.")},
	)
	ss, err := a.ListSessions(context.Background(), adapter.ListOpts{})
	if err != nil || len(ss) != 1 {
		t.Fatalf("%v %v", ss, err)
	}
	msgs, err := a.Messages(context.Background(), ss[0])
	if err != nil || len(msgs) != 3 || ss[0].MessageCount != 3 {
		t.Fatalf("count %d, turns %+v, %v", ss[0].MessageCount, msgs, err)
	}
	if msgs[0].Note != "" || msgs[2].Note != "stopped: Individual quota reached. Upgrade." {
		t.Errorf("notes %q / %q", msgs[0].Note, msgs[2].Note)
	}
	if tr, _ := a.Transcript(context.Background(), ss[0]); strings.Contains(tr, "quota") {
		t.Errorf("the note reached the search text: %q", tr)
	}
}
