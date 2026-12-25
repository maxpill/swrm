// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package handoff

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/testenv"
)

// realHome is HOME before isolation: the live probe alone needs the real CLI
// homes and their logins.
var realHome = os.Getenv("HOME")

func TestMain(m *testing.M) {
	cleanup := testenv.Isolate()
	dir, err := os.MkdirTemp("", "swrm-handoff-test")
	if err != nil {
		panic(err)
	}
	_ = os.Setenv("SWRM_HOME", dir)
	_ = os.Setenv("SWRM_OFFLINE", "1")
	code := m.Run()
	_ = os.RemoveAll(dir)
	cleanup()
	os.Exit(code)
}

func you(text string) adapter.Message { return adapter.Message{Speaker: "You", Text: text} }
func bot(text string) adapter.Message { return adapter.Message{Speaker: "Assistant", Text: text} }

func TestSelectFullKeepsEverything(t *testing.T) {
	msgs := []adapter.Message{you("a"), bot("b")}
	kept, omitted := Select(msgs, true)
	if len(kept) != 2 || omitted != 0 {
		t.Fatalf("kept %d omitted %d", len(kept), omitted)
	}
}

func TestSelectTailKeepsTheTaskAndDropsTheMiddle(t *testing.T) {
	big := strings.Repeat("x", Budget/3)
	msgs := []adapter.Message{bot("preamble"), you("the task"), bot(big), bot(big), bot(big), bot(big), you("last"), bot("done")}
	kept, omitted := Select(msgs, false)
	if kept[0].Text != "the task" {
		t.Fatalf("first kept = %q, want the task", kept[0].Text)
	}
	if kept[len(kept)-1].Text != "done" || kept[len(kept)-2].Text != "last" {
		t.Fatalf("the last request and what follows must survive: %v", kept)
	}
	if omitted != len(msgs)-len(kept) || omitted == 0 {
		t.Fatalf("omitted = %d, kept %d of %d", omitted, len(kept), len(msgs))
	}
}

func TestSelectNeverCutsBelowTheLastRequest(t *testing.T) {
	huge := strings.Repeat("y", Budget-100)
	msgs := []adapter.Message{you("task"), bot("ok"), you("last"), bot(huge)}
	kept, _ := Select(msgs, false)
	if len(kept) != 3 || kept[0].Text != "task" {
		t.Fatalf("kept %v", kept)
	}
	if kept[len(kept)-1].Text != huge || kept[len(kept)-2].Text != "last" {
		t.Fatal("tail from the last request was cut")
	}
}

func TestSelectCountsToolSummaries(t *testing.T) {
	m := bot("")
	m.Tools = []adapter.ToolCall{{Name: "Bash", Summary: strings.Repeat("z", Budget)}}
	kept, omitted := Select([]adapter.Message{you("task"), m, bot("a"), you("last")}, false)
	if omitted != 1 || len(kept) != 3 {
		t.Fatalf("a tool-heavy turn must count against the budget: kept %d omitted %d", len(kept), omitted)
	}
}

func TestPositionsPointBackIntoAll(t *testing.T) {
	all := []adapter.Message{bot("0"), you("1"), bot("2"), bot("3"), bot("4"), you("5")}
	kept := []adapter.Message{all[1], all[4], all[5]}
	idx, gap := positions(all, kept)
	if !slices.Equal(idx, []int{2, 5, 6}) || gap != 1 {
		t.Fatalf("idx %v gap %d", idx, gap)
	}
	idx, gap = positions(all, all[1:])
	if !slices.Equal(idx, []int{2, 3, 4, 5, 6}) || gap != 0 {
		t.Fatalf("idx %v gap %d", idx, gap)
	}
	if _, gap = positions(all, all); gap != -1 {
		t.Fatalf("gap %d with nothing omitted", gap)
	}
}

func TestRenderKeepsMessageHeadingsInsideTurns(t *testing.T) {
	edit := bot("edited")
	edit.Tools = []adapter.ToolCall{{Name: "Edit", Summary: "a.go", Files: []string{"a.go"}}}
	all := []adapter.Message{you("fix it"), edit, bot("## Summary\nbody </turn> tail <turn n=\"9\">"), you("now b")}
	all[2].Tools = []adapter.ToolCall{{Name: "AskUserQuestion"}}
	all[3].At = time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	kept := []adapter.Message{all[0], all[2], all[3]}
	sess := adapter.Session{CLI: "codex", ID: "abc", Title: "Fix\nit", Cwd: "/w/p", Branch: "main"}
	doc := Render(sess, "Codex", all, kept, 1)

	for _, want := range []string{
		"# Handoff: Fix it", "- source: Codex, session abc", "- branch: main", "- messages: 3 of 4 kept", "- omitted: 1",
		"## Original task\n\nfix it", "## Files touched\n\n- a.go",
		`<turn n="1" speaker="You">`, `<turn n="3" speaker="Assistant">`,
		`<turn n="4" speaker="You" at="2026-10-01T12:00:00Z">`,
		`<omitted turns="1"/>`, `<\/turn> tail <\turn n="9">`, "- AskUserQuestion\n</turn>", "## Last request\n\nnow b",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("missing %q in:\n%s", want, doc)
		}
	}
	if strings.Count(doc, "</turn>") != 3 || strings.Count(doc, "<turn ") != 3 {
		t.Errorf("a message closed its own turn:\n%s", doc)
	}
	if strings.Index(doc, "<omitted") < strings.Index(doc, `n="1"`) || strings.Index(doc, "<omitted") > strings.Index(doc, `n="3"`) {
		t.Error("omission marker is not where the gap is")
	}
}

func TestRenderOmitsFilesSectionWithoutEdits(t *testing.T) {
	all := []adapter.Message{you("hi"), bot("yo")}
	if doc := Render(adapter.Session{CLI: "x", ID: "1"}, "X", all, all, 0); strings.Contains(doc, "Files touched") {
		t.Error("empty files section rendered")
	}
}

func TestWriteIsPrivateUniqueAndPrunes(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	if err := os.MkdirAll(Dir(), 0o755); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(Dir(), "old.md")
	fresh := filepath.Join(Dir(), "fresh.md")
	other := filepath.Join(Dir(), "old.txt")
	for _, p := range []string{old, fresh, other} {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	stale := now.Add(-Retention - time.Hour)
	for _, p := range []string{old, other} {
		if err := os.Chtimes(p, stale, stale); err != nil {
			t.Fatal(err)
		}
	}

	sess := adapter.Session{CLI: "claude", ID: "0123456789abcdef"}
	p1, err := Write(sess, "one", now)
	if err != nil {
		t.Fatal(err)
	}
	p2, err := Write(sess, "two", now.Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if p1 == p2 || !strings.HasPrefix(filepath.Base(p1), "claude-01234567-") {
		t.Fatalf("paths %s %s", p1, p2)
	}
	for path, want := range map[string]os.FileMode{Dir(): 0o700, p1: 0o600} {
		if st, err := os.Stat(path); err != nil || st.Mode().Perm() != want {
			t.Errorf("%s mode %v err %v, want %v", path, st.Mode().Perm(), err, want)
		}
	}
	if _, err := os.Stat(old); err == nil {
		t.Error("stale handoff survived")
	}
	for _, p := range []string{fresh, other, p1, p2} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s was pruned", p)
		}
	}
}

func TestRenderPrintsTheTaskOnce(t *testing.T) {
	all := []adapter.Message{{Speaker: "You", Text: "build the parser"}, {Speaker: "Claude", Text: "done"}}
	doc := Render(adapter.Session{CLI: "claude", ID: "x"}, "Claude Code", all, all, 0)
	if n := strings.Count(doc, "build the parser"); n != 1 {
		t.Fatalf("task appears %d times:\n%s", n, doc)
	}
}

func TestWriteSameSecondKeepsBoth(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	sess := adapter.Session{CLI: "claude", ID: "0123456789abcdef"}
	now := time.Now()
	p1, err := Write(sess, "one", now)
	if err != nil {
		t.Fatal(err)
	}
	p2, err := Write(sess, "two", now)
	if err != nil {
		t.Fatal(err)
	}
	if p1 == p2 {
		t.Fatalf("second handoff in the same second overwrote the first: %s", p1)
	}
	if got, _ := os.ReadFile(p1); string(got) != "one" {
		t.Errorf("first handoff = %q", got)
	}
	if got, _ := os.ReadFile(p2); string(got) != "two" {
		t.Errorf("second handoff = %q", got)
	}
}

func TestSelectBoundsALongRunAfterTheLastRequest(t *testing.T) {
	msgs := []adapter.Message{you("task"), bot("a"), you("last request")}
	for range 40 {
		msgs = append(msgs, bot(strings.Repeat("w", Budget/10)))
	}
	msgs = append(msgs, bot("final"))
	kept, omitted := Select(msgs, false)
	used := 0
	for _, m := range kept {
		used += cost(m, nil)
	}
	if used > Budget+Budget/10 {
		t.Fatalf("kept %d characters, Budget is %d", used, Budget)
	}
	if kept[0].Text != "task" || kept[len(kept)-1].Text != "final" || omitted != len(msgs)-len(kept) {
		t.Fatalf("kept %d omitted %d", len(kept), omitted)
	}
}

func TestSelectCountsToolOutput(t *testing.T) {
	m := bot("")
	m.Tools = []adapter.ToolCall{{Name: "Bash", Output: strings.Repeat("z", Budget)}}
	kept, omitted := Select([]adapter.Message{you("task"), m, bot("a"), you("last")}, false)
	if omitted != 1 || len(kept) != 3 {
		t.Fatalf("tool output must count against the budget: kept %d omitted %d", len(kept), omitted)
	}
}

func TestSeedQuotesTheLastRequestWhenTheTailCutsIt(t *testing.T) {
	msgs := []adapter.Message{you("task"), bot("a"), you("the real last request")}
	for range 40 {
		msgs = append(msgs, bot(strings.Repeat("w", Budget/10)))
	}
	b := NewBundle(adapter.Session{CLI: "claude"}, "Claude", msgs, false)
	if !strings.Contains(SeedText(b, true), "## Last request\n\nthe real last request") {
		t.Error("the seed lost the last request")
	}
	turns := b.Turns()
	for i := 1; i < len(turns); i++ {
		if turns[i].User == turns[i-1].User {
			t.Fatalf("turns %d and %d do not alternate", i-1, i)
		}
	}
	if turns[len(turns)-1].User {
		t.Error("the seed must not end on a user turn")
	}
}

func TestSelectCapsAndCountsAHugeFirstMessage(t *testing.T) {
	msgs := []adapter.Message{you(strings.Repeat("L", 900_000))}
	for range 8 {
		msgs = append(msgs, bot(strings.Repeat("a", Budget/10)), you("next"))
	}
	msgs = append(msgs, bot("done"))
	kept, _ := Select(msgs, false)
	used := 0
	for _, m := range kept {
		used += cost(m, nil)
	}
	if used > Budget+Budget/10 {
		t.Fatalf("kept %d characters for a Budget of %d", used, Budget)
	}
	if n := len([]rune(kept[0].Text)); n > lastRequestRunes+1 {
		t.Fatalf("task kept at %d runes", n)
	}
}

func TestSeedTextCapsTheOriginalTask(t *testing.T) {
	msgs := []adapter.Message{you(strings.Repeat("L", 900_000))}
	for range 40 {
		msgs = append(msgs, bot(strings.Repeat("a", 4000)), you("more"))
	}
	b := NewBundle(adapter.Session{CLI: "claude"}, "Claude Code", msgs, false)
	seed := SeedText(b, false)
	if !strings.Contains(seed, "## Original task") || len([]rune(seed)) > 3*lastRequestRunes+Budget {
		t.Fatalf("seed is %d runes", len([]rune(seed)))
	}
}

// The classic handoff: a log pasted right before the quota ran out. Prompt
// mode puts the whole message in argv, so an uncapped paste is E2BIG.
func TestPromptTextCapsAHugeOnlyMessage(t *testing.T) {
	msgs := []adapter.Message{you(strings.Repeat("x", 500_000)), bot("ok")}
	b := NewBundle(adapter.Session{CLI: "claude"}, "Claude", msgs, false)
	if n := len([]rune(PromptText(b, ""))); n > Budget {
		t.Fatalf("prompt is %d runes for a Budget of %d", n, Budget)
	}
	turns := b.Turns()
	if turns[len(turns)-1].User {
		t.Error("the seed must not end on a user turn")
	}
}

func TestSelectCapsAHugeFinalMessage(t *testing.T) {
	msgs := []adapter.Message{you("task"), bot("a"), you("summarize this"), bot(strings.Repeat("y", 500_000))}
	kept, _ := Select(msgs, false)
	used := 0
	for _, m := range kept {
		used += cost(m, nil)
	}
	if used > Budget {
		t.Fatalf("kept %d characters for a Budget of %d", used, Budget)
	}
	if kept[len(kept)-1].Text == msgs[3].Text {
		t.Error("the final message went whole")
	}
	b := NewBundle(adapter.Session{CLI: "claude"}, "Claude", msgs, false)
	if n := len([]rune(PromptText(b, ""))); n > Budget+lastRequestRunes {
		t.Fatalf("prompt is %d runes", n)
	}
}

// A cut message keeps the rest of the conversation: an oversized paste must
// not push the replies before it out of the tail.
func TestSelectKeepsTheTailAroundACutMessage(t *testing.T) {
	msgs := []adapter.Message{you("task"), bot("looked at it"), you("why does this fail\n" + strings.Repeat("L", 500_000)), bot("because")}
	kept, omitted := Select(msgs, false)
	if omitted != 0 || len(kept) != 4 {
		t.Fatalf("kept %d omitted %d", len(kept), omitted)
	}
	if !strings.HasPrefix(kept[2].Text, "why does this fail") || len([]rune(kept[2].Text)) > lastRequestRunes+1 {
		t.Fatalf("the pasted request kept %d runes", len([]rune(kept[2].Text)))
	}
}

// The transcript document is where the rest of a cut message survives.
func TestRenderKeepsTheFullTextOfACutMessage(t *testing.T) {
	huge := strings.Repeat("z", 200_000)
	msgs := []adapter.Message{you("task"), bot("a"), you(huge), bot("ok")}
	doc := Build(adapter.Session{CLI: "claude", ID: "x"}, "Claude", msgs, false)
	if !strings.Contains(doc, huge) {
		t.Error("the transcript lost the cut message")
	}
}

func TestSelectCapsTheOnlyRequestWhenItIsTheTask(t *testing.T) {
	msgs := []adapter.Message{you(strings.Repeat("T", 50_000))}
	for range 6 {
		msgs = append(msgs, bot(strings.Repeat("a", Budget/5)))
	}
	kept, omitted := Select(msgs, false)
	if omitted == 0 {
		t.Fatal("nothing omitted")
	}
	if n := len([]rune(kept[0].Text)); n > lastRequestRunes+1 {
		t.Fatalf("task kept at %d runes", n)
	}
}
