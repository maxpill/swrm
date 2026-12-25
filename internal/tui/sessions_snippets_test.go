// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"context"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/maxpill/swrm/internal/search"
)

func contentSearchScreen(t *testing.T) *sessionsScreen {
	t.Helper()
	s := newTestSessions(t)
	s.index = &search.Index{
		Docs:     []search.Doc{{CLI: "opencode", SessionID: "ccc"}},
		Postings: map[string][]uint32{"adapters": {0}},
	}
	s.filter.SetValue("adapters")
	return s
}

func collectMsgs(cmd tea.Cmd) []tea.Msg {
	if cmd == nil {
		return nil
	}
	msg := cmd()
	if cmds, ok := cmdList(msg); ok {
		var out []tea.Msg
		for _, c := range cmds {
			out = append(out, collectMsgs(c)...)
		}
		return out
	}
	return []tea.Msg{msg}
}

func TestEachKeystrokeSchedulesOnlyADebounceTick(t *testing.T) {
	s := contentSearchScreen(t)
	var ticks []snippetTickMsg
	for _, m := range collectMsgs(s.applyFilter()) {
		switch m := m.(type) {
		case snippetsMsg:
			t.Fatal("the transcripts were read before the debounce elapsed")
		case snippetTickMsg:
			ticks = append(ticks, m)
		}
	}
	if len(ticks) != 1 || ticks[0].seq != s.snippetSeq {
		t.Fatalf("ticks = %+v, want one for seq %d", ticks, s.snippetSeq)
	}
}

func TestOnlyTheLatestQueryReadsExcerpts(t *testing.T) {
	s := contentSearchScreen(t)
	s.applyFilter()
	stale := snippetTickMsg{seq: s.snippetSeq}
	s.applyFilter()
	latest := snippetTickMsg{seq: s.snippetSeq, raw: "adapters"}

	if _, cmd := s.Update(stale); cmd != nil {
		t.Error("a superseded query's tick started a transcript read")
	}
	if _, cmd := s.Update(latest); cmd == nil || s.snippetCancel == nil {
		t.Error("the latest query's tick did not start its read")
	}
}

func TestANewQueryCancelsTheReadInFlight(t *testing.T) {
	s := contentSearchScreen(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	s.snippetCancel = cancel
	s.applyFilter()
	if ctx.Err() == nil {
		t.Fatal("the previous query's read kept running")
	}
}

func TestSnippetsOfASupersededQueryAreDropped(t *testing.T) {
	s := contentSearchScreen(t)
	s.applyFilter()
	old := s.snippetSeq
	s.applyFilter()
	s.Update(snippetsMsg{seq: old, forQuery: "adapters", byKey: map[string]search.Match{"opencode/ccc": {Text: "partial"}}})
	if got := s.contentHits["opencode/ccc"].snippet.Text; got != "" {
		t.Errorf("adopted excerpts from a cancelled read: %q", got)
	}
}
