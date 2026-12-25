// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/maxpill/swrm/internal/session"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/maxpill/swrm/internal/adapter"
)

func TestPreviewCacheEvictsOldestFirst(t *testing.T) {
	c := newPreviewCache()
	for i := range previewCacheSize + 10 {
		c.put(fmt.Sprintf("k%03d", i), excerpt{lines: []string{"body"}})
	}
	if len(c.entries) != previewCacheSize {
		t.Errorf("cache holds %d entries, want %d", len(c.entries), previewCacheSize)
	}
	if _, ok := c.get("k000"); ok {
		t.Error("oldest entry survived eviction")
	}
	if _, ok := c.get(fmt.Sprintf("k%03d", previewCacheSize+9)); !ok {
		t.Error("newest entry was evicted")
	}
}

// A hit must count as use, or scrolling up and down a short list would evict
// the very entries being reused.
func TestPreviewCacheGetRefreshesRecency(t *testing.T) {
	c := newPreviewCache()
	for i := range previewCacheSize {
		c.put(fmt.Sprintf("k%03d", i), excerpt{lines: []string{"body"}})
	}
	if _, ok := c.get("k000"); !ok {
		t.Fatal("k000 missing before eviction pressure")
	}
	c.put("newcomer", excerpt{lines: []string{"body"}})

	if _, ok := c.get("k000"); !ok {
		t.Error("recently used entry was evicted instead of the untouched one")
	}
	if _, ok := c.get("k001"); ok {
		t.Error("untouched oldest entry should have been evicted")
	}
}

func TestPreviewCacheClaimDedupesInFlightWork(t *testing.T) {
	c := newPreviewCache()
	if !c.claim("k", 0) {
		t.Fatal("first claim refused")
	}
	if c.claim("k", 0) {
		t.Error("second claim granted — the same preview would render twice")
	}
	c.put("k", excerpt{lines: []string{"body"}})
	if c.claim("k", 0) {
		t.Error("claim granted for an already-cached key")
	}
}

// The key carries the fingerprint so a session that gained messages
// re-renders instead of serving a truncated transcript.
func TestPreviewKeyChangesWithFingerprint(t *testing.T) {
	s := adapter.Session{CLI: "claude", ID: "abc", Fingerprint: "1:100"}
	grown := s
	grown.Fingerprint = "2:200"
	if previewKey(s) == previewKey(grown) {
		t.Error("preview key ignores fingerprint — stale previews would stick")
	}
}

func TestPreviewCacheConcurrentAccess(t *testing.T) {
	c := newPreviewCache()
	var wg sync.WaitGroup
	for i := range 50 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			k := fmt.Sprintf("k%d", i%10)
			c.claim(k, 0)
			c.put(k, excerpt{lines: []string{"body"}})
			c.get(k)
		}(i)
	}
	wg.Wait()
}

// paneText is the preview pane's visible text.
func paneText(s *sessionsScreen) string { return ansi.Strip(s.viewPreview(s.height - chromeHeight)) }

// showMessages puts a conversation in the pane for the selected session, the
// state the screen reaches once a previewMsg lands.
func showMessages(s *sessionsScreen, msgs []adapter.Message) {
	cur, _ := s.selected()
	s.previewSel = previewKey(cur)
	ex := excerptOf(msgs).layOut(s.t, cur, s.home, s.paneWidth())
	s.previews.put(s.previewSel, ex)
	s.showPreview(s.previewSel, ex)
}

// The pane shows the whole conversation, tool steps included, so anything under a step can be reached.
func TestPreviewIsTheConversation(t *testing.T) {
	s := previewScreen(t)
	s.cursor = firstSessionRow(s)
	msgs := []adapter.Message{
		{Speaker: "You", Text: "fix the bug"},
		{Speaker: "Claude", Text: "Let me look at the code", Tools: []adapter.ToolCall{{Name: "Read", Summary: "cache.go", Output: "package cache"}}},
		{Speaker: "Claude", Text: "Now running the tests", Tools: []adapter.ToolCall{{Name: "Bash", Label: "Run the tests", Output: "FAIL: TestKey", Failed: true}}},
		{Speaker: "Claude", Text: "Fixed: the cache key was wrong"},
	}
	showMessages(s, msgs)
	s.height = 60
	at := 0
	got := paneText(s)
	for _, want := range []string{"❯ fix the bug", "● Let me look", "read    cache.go", "● Now running", "run     Run the tests", "FAIL: TestKey", "● Fixed"} {
		i := strings.Index(got[at:], want)
		if i < 0 {
			t.Fatalf("pane lacks %q in its place:\n%s", want, got)
		}
		at += i
	}
	if strings.Contains(got, "package cache") {
		t.Errorf("the pane shows output nobody asked for:\n%s", got)
	}
	if msgs[1].Tools[0].Output == "" {
		t.Error("the pane's excerpt emptied the caller's messages")
	}
}

func TestPreviewLandsOnTheLastAnswerAndScrollsToBothEnds(t *testing.T) {
	s := previewScreen(t)
	s.cursor = firstSessionRow(s)
	var msgs []adapter.Message
	for i := range previewMessages + 30 {
		msgs = append(msgs, adapter.Message{Speaker: "Claude", Text: fmt.Sprintf("turn %03d", i)})
	}
	msgs[len(msgs)-1].Text = "ANSWER starts here\n\n" + strings.Repeat("word ", 600) + "THE-END"
	showMessages(s, msgs)
	if got := paneText(s); !strings.Contains(got, "ANSWER starts here") || !strings.Contains(got, fmt.Sprintf("turn %03d", len(msgs)-2)) {
		t.Errorf("the pane should open on the last answer with the work before it above:\n%s", got)
	}
	s.peek(10000)
	if got := paneText(s); !strings.Contains(got, "THE-END") {
		t.Errorf("the end cannot be scrolled into view:\n%s", got)
	}
	s.peek(-10000)
	if got := paneText(s); !strings.Contains(got, "… 30 earlier messages · v") || !strings.Contains(got, "turn 030") {
		t.Errorf("the top should say what it leaves to the reader:\n%s", got)
	}
}

// A drag fires dozens of resizes. The old lines are clipped until it settles,
// and then laid out again from the messages at hand.
func TestPreviewResizeLaysOutAgainWithoutReading(t *testing.T) {
	s := previewScreen(t)
	s.cursor = firstSessionRow(s) // its adapter blocks: a read would never land
	showMessages(s, longReaderMessages())
	s.peek(-12)
	held := s.pane.msgLine
	msg, into := msgAt(held, s.paneTop), s.paneTop-held[msgAt(held, s.paneTop)]
	_, tick := s.Update(tea.WindowSizeMsg{Width: 108, Height: 30})
	for _, l := range strings.Split(s.View(Frame{Width: 108, Height: 30 - chromeHeight, T: s.t}), "\n") {
		if w := ansi.StringWidth(l); w > 108 {
			t.Fatalf("line overflows while the resize settles: %d wide", w)
		}
	}
	_, cmd := s.Update(tick())
	var landed bool
	for _, m := range collectMsgs(cmd) {
		if pm, ok := m.(previewMsg); ok {
			landed = true
			s.Update(pm)
		}
	}
	if !landed || s.pane.width != s.paneWidth() {
		t.Fatalf("pane is laid out for %d columns, want %d", s.pane.width, s.paneWidth())
	}
	if got := s.paneTop - s.pane.msgLine[msg]; got != into {
		t.Errorf("the resize moved the pane: message %d starts %d lines above the top, want %d", msg, got, into)
	}
}

func TestPreviewClickOpensTheReader(t *testing.T) {
	previous := slices.Clone(adapter.All())
	t.Cleanup(func() { adapter.Reset(previous) })
	adapter.Register(fakeConvAdapter{})
	s := previewScreen(t)
	s.cache.Sessions[0].CLI = "fakeconv"
	s.rebuild()
	s.cursor = firstSessionRow(s)
	showMessages(s, readerFixtureMessages())
	s.click(s.listWidth(s.width)+5, 10)
	if s.reader == nil {
		t.Fatal("a click on the conversation did not open it")
	}
}

func TestPreviewKeyChangesWithTitle(t *testing.T) {
	s := adapter.Session{CLI: "claude", ID: "a", Title: "old", Fingerprint: "1:1"}
	renamed := s
	renamed.Title = "new"
	if previewKey(s) == previewKey(renamed) {
		t.Error("a renamed session reuses the preview rendered under its old title")
	}
}

func TestStalePreviewIsDropped(t *testing.T) {
	s := newTestSessions(t)
	for s.cursor = 0; s.cursor < len(s.rows); s.cursor++ {
		if _, ok := s.selected(); ok {
			break
		}
	}
	cur, ok := s.selected()
	if !ok {
		t.Fatal("no selection")
	}
	stale := cur
	stale.Fingerprint += "-old"
	s.Update(previewMsg{key: session.Key(cur), pkey: previewKey(stale), ex: excerpt{lines: []string{"STALE PREVIEW"}}})
	if s.previewOf == previewKey(cur) {
		t.Errorf("a preview computed for an older fingerprint was adopted")
	}
	s.Update(previewMsg{key: session.Key(cur), pkey: previewKey(cur), ex: excerpt{width: s.paneWidth(), lines: []string{"FRESH PREVIEW"}}})
	if s.previewOf != previewKey(cur) {
		t.Errorf("a current preview was dropped")
	}
	// A rescan that changed the transcript must repaint, not keep the old text.
	cur.Fingerprint += "-changed"
	for i := range s.rows {
		if !s.rows[i].isHeader && !s.rows[i].isNewChat && session.Key(s.rows[i].session) == session.Key(cur) {
			s.rows[i].session = cur
		}
	}
	if cmd := s.previewSelected(); cmd == nil || s.previewOf == previewKey(cur) {
		t.Errorf("a changed fingerprint did not re-render the preview")
	}
}

type slowPreviewAdapter struct{ fakeResumeAdapter }

func (slowPreviewAdapter) Info() adapter.CLIInfo {
	return adapter.CLIInfo{ID: "fakeslow", DisplayName: "slow", Binary: "slow"}
}

func (slowPreviewAdapter) Messages(ctx context.Context, s adapter.Session) ([]adapter.Message, error) {
	if s.Title == "slow" {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return []adapter.Message{{Speaker: "You", Text: "BODY " + s.ID}}, nil
}

func previewScreen(t *testing.T) *sessionsScreen {
	t.Helper()
	previous := slices.Clone(adapter.All())
	t.Cleanup(func() { adapter.Reset(previous) })
	adapter.Register(slowPreviewAdapter{})
	s := newTestSessions(t)
	s.cache.Sessions = []adapter.Session{
		{CLI: "fakeslow", ID: "one", Title: "slow", Fingerprint: "1:1", LastActiveAt: fixtureTime},
		{CLI: "fakeslow", ID: "two", Title: "fast", Fingerprint: "2:2", LastActiveAt: fixtureTime.Add(-time.Minute)},
	}
	s.cache.Meta = nil
	s.width, s.height = wideWidth, 30
	s.rebuild()
	return s
}

func TestPreviewHeaderIsLiveAndBodyCached(t *testing.T) {
	s := previewScreen(t)
	s.cursor = lastSessionRow(s)
	cur, _ := s.selected()
	showMessages(s, append(longReaderMessages(), adapter.Message{Speaker: "Claude", Text: "CACHED BODY\n\nand more\n\nto scroll"}))
	s.peek(-2)
	top := s.paneTop
	s.costsReq = 1
	s.Update(costsMsg{gen: 1, costs: map[string]float64{session.Key(cur): 2}})
	got := paneText(s)
	if !strings.Contains(got, "$2.00") || !strings.Contains(got, "CACHED BODY") {
		t.Fatalf("a costs refresh must repaint the header over the cached body:\n%s", got)
	}
	if s.paneTop != top {
		t.Errorf("a costs refresh scrolled the pane from %d to %d", top, s.paneTop)
	}
}

func TestPreviewMissPaintsLoadingNotThePreviousSession(t *testing.T) {
	s := previewScreen(t)
	s.cursor = lastSessionRow(s)
	showMessages(s, []adapter.Message{{Speaker: "You", Text: "PREVIOUS BODY"}})
	s.cursor = firstSessionRow(s)
	s.previewSelected()
	got := paneText(s)
	if strings.Contains(got, "PREVIOUS BODY") || !strings.Contains(got, "loading…") || !strings.Contains(got, "slow") {
		t.Fatalf("a miss must show the new header and loading:\n%s", got)
	}
}

func TestPreviewCmdSkipsKeyAlreadyInFlight(t *testing.T) {
	s := previewScreen(t)
	cur := s.rows[firstSessionRow(s)].session
	s.previews.claim(previewKey(cur), s.paneWidth())
	if s.previewCmd(context.Background(), cur) != nil {
		t.Fatal("a second parse started for a key a prefetch already has in flight")
	}
}

func TestPrefetchResultsArriveAsPreviewMsgs(t *testing.T) {
	s := previewScreen(t)
	var sessions []adapter.Session
	for _, r := range sessionRows(s) {
		sessions = append(sessions, r.session)
	}
	sessions = slices.DeleteFunc(sessions, func(x adapter.Session) bool { return x.Title == "slow" })
	msgs := collectMsgs(s.prefetchCmd(context.Background(), sessions))
	if len(msgs) != 1 {
		t.Fatalf("got %d msgs, want one per prefetched session", len(msgs))
	}
	pm, ok := msgs[0].(previewMsg)
	if !ok || !strings.Contains(strings.Join(pm.ex.lines, "\n"), "BODY two") {
		t.Fatalf("prefetch result = %#v", msgs[0])
	}
}

func TestSelectionChangeCancelsRenderAndNothingIsCached(t *testing.T) {
	s := previewScreen(t)
	s.cursor = firstSessionRow(s) // "slow" blocks until cancelled
	cur, _ := s.selected()
	cmd := s.previewSelected()
	done := make(chan []tea.Msg, 1)
	go func() { done <- collectMsgs(cmd) }()
	s.cursor = lastSessionRow(s)
	s.previewSelected()
	select {
	case msgs := <-done:
		var pm previewMsg
		for _, m := range msgs {
			if x, ok := m.(previewMsg); ok && x.key == session.Key(cur) {
				pm = x
			}
		}
		if !pm.canceled {
			t.Fatalf("render was not reported cancelled: %#v", msgs)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("moving the selection did not cancel the render")
	}
	if _, ok := s.previews.get(previewKey(cur)); ok {
		t.Fatal("a cancelled render was cached")
	}
}

func TestDeadlineIsNeverCachedAsPreviewText(t *testing.T) {
	s := previewScreen(t)
	cur := s.rows[firstSessionRow(s)].session
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	msg := s.previewCmd(ctx, cur)().(previewMsg)
	if msg.canceled {
		t.Fatal("a deadline is not a cancellation: the selected session should show it")
	}
	if text, ok := s.previews.get(previewKey(cur)); ok {
		t.Fatalf("deadline error cached as preview: %+v", text)
	}
	if !s.previews.claim(previewKey(cur), s.paneWidth()) {
		t.Fatal("the failed render's reservation was not released")
	}
}

func TestPrefetchSkipsHugeTranscripts(t *testing.T) {
	s := previewScreen(t)
	mk := func(fp string) adapter.Session {
		return adapter.Session{CLI: "fakeslow", ID: fp, Title: "fast", Fingerprint: fp}
	}
	if s.prefetchCmd(context.Background(), []adapter.Session{mk("1:20000000"), mk("1:20000000+wal:5:6")}) != nil {
		t.Fatal("sessions over 16 MB were prefetched")
	}
	for _, fp := range []string{"1:100", "1:100+wal:5:60000000", "garbage", "1:x"} {
		if s.prefetchCmd(context.Background(), []adapter.Session{mk(fp)}) == nil {
			t.Errorf("fingerprint %q was not prefetched", fp)
		}
	}
}

func TestReturningToACancelledRenderRendersAgain(t *testing.T) {
	s := previewScreen(t)
	s.cursor = firstSessionRow(s)
	slow, _ := s.selected()
	first := s.previewSelected()
	s.cursor = lastSessionRow(s)
	s.previewSelected() // cancels the slow render
	s.cursor = firstSessionRow(s)
	s.previewSelected() // still in flight: nothing new starts
	var landed previewMsg
	for _, m := range collectMsgs(first) {
		if x, ok := m.(previewMsg); ok && x.key == session.Key(slow) {
			landed = x
		}
	}
	if !landed.canceled {
		t.Fatalf("want the cancelled render, got %#v", landed)
	}
	_, cmd := s.Update(landed)
	if cmd == nil || s.previews.claim(previewKey(slow), s.paneWidth()) {
		t.Fatal("the selected session was left on loading… with no render running")
	}
	s.cancelPreview()
}

// Neighbours are read once the cursor rests, and the next move stops that batch.
func TestPrefetchWaitsForTheCursorToRestAndTheNextMoveStopsIt(t *testing.T) {
	s := previewScreen(t)
	s.cursor = lastSessionRow(s) // "fast"; its neighbour "slow" blocks until cancelled
	slow := s.rows[firstSessionRow(s)].session
	first := make(chan []tea.Msg, 1)
	cmd := s.previewSelected()
	go func() { first <- collectMsgs(cmd) }()
	var tick tea.Msg
	select {
	case msgs := <-first:
		for _, m := range msgs {
			if pm, ok := m.(previewMsg); ok && pm.key == session.Key(slow) {
				t.Fatal("a neighbour was read before the cursor rested")
			}
			if _, ok := m.(prefetchTickMsg); ok {
				tick = m
			}
		}
	case <-time.After(2 * time.Second):
		t.Fatal("moving the cursor started a read nothing can stop")
	}
	if tick == nil {
		t.Fatal("no debounce tick was scheduled")
	}
	_, pf := s.Update(tick)
	batch := make(chan []tea.Msg, 1)
	go func() { batch <- collectMsgs(pf) }()
	s.cursor = firstSessionRow(s)
	s.previewSelected()
	select {
	case msgs := <-batch:
		var pm previewMsg
		for _, m := range msgs {
			if x, ok := m.(previewMsg); ok && x.key == session.Key(slow) {
				pm = x
			}
		}
		if !pm.canceled {
			t.Fatalf("the prefetch was not reported cancelled: %#v", msgs)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the next move did not stop the prefetch batch")
	}
}

const hostile = "\x1b]52;c;ZXZpbA==\x07\x1b[2J"

type fakeEscAdapter struct{ fakeConvAdapter }

func (fakeEscAdapter) Info() adapter.CLIInfo {
	return adapter.CLIInfo{ID: "fakeesc", DisplayName: "esc", Binary: "esc"}
}

func (fakeEscAdapter) Messages(context.Context, adapter.Session) ([]adapter.Message, error) {
	return []adapter.Message{
		{Speaker: "You", Text: "hi " + hostile, Anchor: "u1"},
		{Speaker: "Esc", Text: "yo " + hostile, Anchor: "a1"},
	}, nil
}

func TestPreviewBodyAndHeaderStripRecordedControls(t *testing.T) {
	prev := slices.Clone(adapter.All())
	t.Cleanup(func() { adapter.Reset(prev) })
	adapter.Register(fakeEscAdapter{})
	th := NewTheme()
	sess := adapter.Session{CLI: "fakeesc", ID: "1", Cwd: "/tmp" + hostile}
	ex, _ := readExcerpt(context.Background(), th, sess)
	body := strings.Join(ex.layOut(th, sess, "", 60).lines, "\n")
	if strings.Contains(body, "\x1b") || !strings.Contains(body, "hi") {
		t.Errorf("preview body leaks controls: %q", body)
	}
	s := newTestSessions(t)
	hdr := strings.Join(s.previewHead(sess), "\n")
	if strings.Contains(hdr, "\x1b") {
		t.Errorf("preview header leaks controls: %q", hdr)
	}
}
