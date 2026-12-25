// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package codex

import (
	"context"
	"path/filepath"
	"testing"
)

func TestHistoryNotesWhyAPromptGotNoReply(t *testing.T) {
	home := historyHome(t)
	user := func(turn, id string, ord int, text string) string {
		return `insert into thread_items (thread_id, turn_id, item_id, rollout_ordinal, created_at_ms, item_json, item_type)
			values ('` + threadA + `', '` + turn + `', '` + id + `', ` + string(rune('0'+ord/10)) + string(rune('0'+ord%10)) + `, 1797000020000,
			'{"type":"userMessage","id":"` + id + `","content":[{"type":"text","text":"` + text + `","text_elements":[]}]}', 'userMessage')`
	}
	execSQL(t, filepath.Join(home, "thread_history_1.sqlite"),
		`create table thread_turns (thread_id text not null, turn_id text not null, rollout_ordinal integer not null,
			status text not null, error_json text, primary key (thread_id, turn_id))`,
		user("t3", "u3", 13, "try the deploy again"),
		user("t4", "u4", 14, "and once more please"),
		`insert into thread_turns values ('`+threadA+`', 't3', 13, 'failed', '{"message":"Selected model is at\u001b[31m capacity."}')`,
		`insert into thread_turns values ('`+threadA+`', 't4', 14, 'interrupted', null)`,
		`insert into thread_turns values ('`+threadA+`', 't2', 11, 'failed', '{"message":"late"}')`)
	s := listByID(t, home)[threadA]
	msgs, err := (&Adapter{Home: home}).Messages(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 7 {
		t.Fatalf("turns = %d: %+v", len(msgs), msgs)
	}
	notes := map[string]string{}
	for _, m := range msgs {
		if m.Note != "" {
			notes[m.Text] = m.Note
		}
	}
	// t2 failed too, but its prompt was answered.
	if len(notes) != 2 || notes["try the deploy again"] != "stopped: Selected model is at capacity." || notes["and once more please"] != "interrupted" {
		t.Errorf("notes = %v", notes)
	}
}
