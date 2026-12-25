// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package codex

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

const planText = "# Retry plan\n\n- back off twice\n- log the attempt"

// planRollout ends a turn on a plan: an item_completed Plan, then a
// response_item repeating it inside <proposed_plan>.
func planRollout(id string) []string {
	lines := currentRollout(id)
	return append(lines[:len(lines)-1:len(lines)-1],
		icUser("plan the retry"), riMessage("user", "plan the retry"),
		icLine(`{"type":"Plan","id":"t1-plan","text":`+jsonStr(planText+"\n")+`}`),
		riMessage("assistant", "<proposed_plan>\n"+planText+"\n</proposed_plan>"),
		lines[len(lines)-1])
}

func TestRolloutPlanIsATurn(t *testing.T) {
	home := t.TempDir()
	writeRollout(t, home, "rollout-2026-12-15T10-00-00-"+newID+".jsonl", planRollout(newID)...)
	a := &Adapter{Home: home}
	s := listByID(t, home)[newID]
	msgs, err := a.Messages(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 6 || s.MessageCount != len(msgs) {
		t.Fatalf("MessageCount %d, messages %+v", s.MessageCount, msgs)
	}
	plan := msgs[5]
	if plan.Speaker != "Codex" || plan.Text != planText || plan.Anchor != "line:18" {
		t.Errorf("plan = %+v", plan)
	}
	tr, err := a.Transcript(context.Background(), s)
	if err != nil || strings.Count(tr, "back off twice") != 1 {
		t.Errorf("transcript = %q, %v; want the plan once", tr, err)
	}

	fork, err := a.Fork(context.Background(), s, plan.Anchor)
	if err != nil {
		t.Fatal(err)
	}
	lines, err := readLines(context.Background(), fork.SourcePath)
	if err != nil {
		t.Fatal(err)
	}
	var last rolloutLine
	if err := json.Unmarshal(lines[len(lines)-1], &last); err != nil {
		t.Fatal(err)
	}
	if role, text := itemMessage(last); role != "assistant" || !strings.Contains(text, planText) {
		t.Errorf("fork ends with %s %q; want the response_item holding the plan", role, text)
	}
}

func TestThreadHistoryPlanIsATurn(t *testing.T) {
	home := historyHome(t)
	item, _ := json.Marshal(map[string]string{"type": "plan", "id": "t2-plan", "text": planText})
	db := execSQL(t, filepath.Join(home, threadHistoryDB))
	if _, err := db.Exec(`insert into thread_items (thread_id, turn_id, item_id, rollout_ordinal, created_at_ms, item_json, item_type)
		values (?, 't2', 't2-plan', 13, 1797000013000, ?, 'plan')`, threadA, string(item)); err != nil {
		t.Fatal(err)
	}
	a := &Adapter{Home: home}
	s := listByID(t, home)[threadA]
	msgs, err := a.Messages(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(msgs, func(m adapter.Message) bool { return m.Anchor == "ordinal:13" })
	if i < 0 || msgs[i].Speaker != "Codex" || msgs[i].Text != planText || s.MessageCount != len(msgs) {
		t.Fatalf("MessageCount %d, messages %+v", s.MessageCount, msgs)
	}
	if tr, err := a.Transcript(context.Background(), s); err != nil || !strings.Contains(tr, "back off twice") {
		t.Errorf("transcript = %q, %v", tr, err)
	}
}
