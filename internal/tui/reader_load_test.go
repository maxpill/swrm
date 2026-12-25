// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/session"
)

// Every name a transcript or its session carries is on the page somewhere.
func TestRecordedNamesCannotReachTheTerminal(t *testing.T) {
	const evil = "\x1b]52;c;aGk=\x07\x1b[2J\n"
	msgs := []adapter.Message{
		{Speaker: "You", Text: "go", Anchor: "u"},
		{Speaker: "Cla" + evil + "ude", Text: "ok", Anchor: "a", Tools: []adapter.ToolCall{{Name: "ed" + evil + "it", Files: []string{"/w/" + evil + "a.go"}}}},
		{Speaker: "Other", Text: "done", Anchor: "b"},
	}
	stripMessageControls(msgs)
	s := openTestReader(t, msgs)
	r := s.reader
	r.sess = adapter.Session{CLI: "claude", ID: "x", Title: "ti" + evil + "tle", Cwd: "/w/" + evil, Branch: "fe" + evil + "at", Model: "claude-" + evil + "opus-5"}
	r.confirmFork = true
	s.pane = excerptOf(msgs).layOut(s.t, r.sess, "", 80)
	fork := forkListState{sess: r.sess}
	for where, drawn := range map[string][]string{
		"page":          r.doc.lines,
		"header":        {r.titleLine(s.t, 200), r.subline(s.t, 400)},
		"pane":          append(s.previewHead(r.sess), s.pane.lines...),
		"fork question": {fork.prompt(s.t, 400)},
	} {
		for _, l := range drawn {
			if strings.Contains(l, "\x1b]52") || strings.Contains(l, "\x1b[2J") || strings.Contains(l, "\n") {
				t.Errorf("%s: %q", where, l)
			}
		}
	}
}

func TestReaderLoadStripsTerminalSequences(t *testing.T) {
	previous := slices.Clone(adapter.All())
	adapter.Reset([]adapter.Adapter{dirtyAdapter{}})
	t.Cleanup(func() { adapter.Reset(previous) })

	msg := readerLoadCmd(context.Background(), adapter.Session{CLI: "dirty", ID: "d"}, 1)().(readerLoadedMsg)
	if msg.err != nil || len(msg.msgs) != 1 {
		t.Fatalf("load = %+v", msg)
	}
	m := msg.msgs[0]
	want := adapter.ToolCall{Name: "Bash", Summary: "ls", Label: "list", Output: "out", Error: "err", Diff: "+new"}
	if m.Text != "hello" || !reflect.DeepEqual(m.Tools[0], want) {
		t.Fatalf("sequences survived: %q %+v", m.Text, m.Tools[0])
	}
}

type dirtyAdapter struct{ fakeResumeAdapter }

func (dirtyAdapter) Info() adapter.CLIInfo { return adapter.CLIInfo{ID: "dirty", DisplayName: "dirty"} }

func (dirtyAdapter) Messages(_ context.Context, _ adapter.Session) ([]adapter.Message, error) {
	return []adapter.Message{{
		Speaker: "Claude",
		Text:    "hel\x1b]52;c;QUJD\x07lo",
		Tools: []adapter.ToolCall{{
			Name: "Bash", Summary: "l\x1b[2Ks", Label: "li\x1b[2Jst", Output: "o\x1b[31mut\r",
			Error: "e\x1b]0;x\x07rr", Diff: "+n\x1b[1Aew",
		}},
	}}, nil
}

func TestReaderShowsRenderingBetweenLoadAndRender(t *testing.T) {
	s := openTestReader(t, nil)
	r := s.reader
	r.msgs, r.doc = readerFixtureMessages(), transcript{}
	if out := ansi.Strip(s.View(frameOf(wideWidth))); !strings.Contains(out, "rendering…") {
		t.Fatalf("no rendering notice:\n%s", out)
	}
}

type blockingAdapter struct{ fakeResumeAdapter }

var blockedDone = make(chan struct{}, 4)

func (blockingAdapter) Info() adapter.CLIInfo {
	return adapter.CLIInfo{ID: "blockrd", DisplayName: "blockrd"}
}

func (blockingAdapter) Messages(ctx context.Context, _ adapter.Session) ([]adapter.Message, error) {
	<-ctx.Done()
	blockedDone <- struct{}{}
	return nil, ctx.Err()
}

func TestAReaderLoadYouLeftIsCancelled(t *testing.T) {
	previous := slices.Clone(adapter.All())
	adapter.Reset([]adapter.Adapter{blockingAdapter{}})
	t.Cleanup(func() { adapter.Reset(previous) })
	s := openTestReader(t, nil)
	sess := adapter.Session{CLI: "blockrd", ID: "b"}
	cmd := s.openReader(sess)
	go cmd()
	s.Update(keyMsg("esc"))
	select {
	case <-blockedDone:
	case <-time.After(2 * time.Second):
		t.Fatal("closing the reader left its transcript read running")
	}
}

func TestReloadRetriesAfterAFailedFirstLoad(t *testing.T) {
	s := openTestReader(t, nil)
	r := s.reader
	r.loaded(nil, errors.New("read timed out"))
	if r.err == nil {
		t.Fatal("setup: the load did not fail")
	}
	cmd := s.updateReader(keyMsg("r"))
	if cmd == nil || r.err != nil || !r.loading {
		t.Errorf("r after a failed load: cmd %v, err %v, loading %v", cmd != nil, r.err, r.loading)
	}
}

func TestStaleReaderRenderIsDropped(t *testing.T) {
	s := openTestReader(t, readerFixtureMessages())
	r := s.reader
	raw := r.renderCmd()
	_, markdown := s.Update(keyMsg("m"))
	s.Update(raw())
	if strings.Contains(shown(r), "STALE") || r.renderedFor != r.vp.Width || !r.renderedRaw {
		t.Fatal("setup: the reader no longer shows its first render")
	}
	render := func(seq, width int, text string) {
		s.Update(readerRenderedMsg{key: session.Key(r.sess), seq: seq, width: width, msgs: r.msgs,
			doc: transcript{lines: []string{text}, plain: []string{text}, msgLine: make([]int, len(r.msgs))}})
	}
	render(r.renderSeq-1, r.vp.Width, "STALE RAW")
	if strings.Contains(shown(r), "STALE RAW") {
		t.Errorf("a render made for raw mode was adopted after the toggle")
	}
	render(r.renderSeq, r.vp.Width+7, "STALE WIDTH")
	if strings.Contains(shown(r), "STALE WIDTH") {
		t.Errorf("a render made for another width was adopted")
	}
	s.Update(markdown())
	if r.renderedRaw {
		t.Errorf("a current render was dropped")
	}
}

func TestReaderResizeIsDebounced(t *testing.T) {
	s := openTestReader(t, readerFixtureMessages())
	var ticks []tea.Cmd
	for _, w := range []int{100, 101, 102} {
		_, cmd := s.Update(tea.WindowSizeMsg{Width: w, Height: 30})
		ticks = append(ticks, cmd)
	}
	var first, last resizeTickMsg
	for i, c := range ticks {
		if c == nil {
			t.Fatalf("resize %d scheduled nothing", i)
		}
		m, ok := c().(resizeTickMsg)
		if !ok {
			t.Fatalf("resize %d did not return a debounce tick", i)
		}
		if i == 0 {
			first = m
		}
		last = m
	}
	if _, cmd := s.Update(first); cmd != nil {
		t.Fatal("a superseded resize tick started a render")
	}
	if _, cmd := s.Update(last); cmd == nil {
		t.Fatal("the latest resize tick did not render")
	}
}

func TestReaderEmptyTranscriptStatus(t *testing.T) {
	r := newReader(NewTheme(), adapter.Session{CLI: "claude", ID: "x"}, "", &readerPrefs{}, 80, 20)
	r.loading = false
	if strings.Contains(r.status(), "1/0") {
		t.Error("footer shows message 1/0")
	}
}
