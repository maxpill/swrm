// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/process"
	"github.com/maxpill/swrm/internal/session"
)

func readerFixtureMessages() []adapter.Message {
	at := time.Date(2026, 8, 1, 9, 30, 0, 0, time.UTC)
	return []adapter.Message{
		{Speaker: "You", Text: "why does the parser drop unicode?", At: at, Anchor: "u1"},
		{Speaker: "Claude", Text: "Because it slices **bytes**, not runes.", At: at, Anchor: "a1"},
		{Speaker: "You", Text: "fix it then", At: at, Anchor: "u2"},
		{Speaker: "Claude", Text: "Done — see `textutil.go`.", At: at, Anchor: "a2"},
	}
}

// openTestReader builds a reader already holding a rendered transcript, the
// state the screen reaches after readerLoadedMsg and readerRenderedMsg land.
func openTestReader(t *testing.T, msgs []adapter.Message) *sessionsScreen {
	t.Helper()
	t.Setenv("SWRM_HOME", t.TempDir())
	s := newSessionsScreen(NewTheme())
	s.width, s.height = wideWidth, 30
	sess := adapter.Session{CLI: "claude", ID: "abc", Title: "unicode parser bug", Cwd: "/tmp/proj"}
	s.readerPrefs.raw = true
	s.reader = newReader(s.t, sess, "", &s.readerPrefs, s.width, 20)
	if cmd := s.reader.loaded(msgs, nil); len(msgs) > 0 {
		s.Update(cmd())
	}
	return s
}

// layOut is a transcript laid out outside a reader: the styled document and
// the line each message starts on.
func layOut(t *Theme, msgs []adapter.Message, width int, raw bool, d detail) (string, []int) {
	doc := renderTranscript(t, msgs, transcriptOpts{cli: "claude", width: width, raw: raw, detail: d}, nil)
	return strings.Join(doc.lines, "\n"), doc.msgLine
}

// shown is the reader's visible text without styling.
func shown(r *reader) string { return ansi.Strip(strings.Join(r.window(), "\n")) }

func TestReaderRendersEveryTurn(t *testing.T) {
	s := openTestReader(t, readerFixtureMessages())
	out := ansi.Strip(readerFrame(s, frameOf(wideWidth)))
	for _, want := range []string{
		"unicode parser bug",
		"why does the parser drop unicode?",
		"Because it slices",
		"fix it then",
		"textutil.go",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("reader is missing %q:\n%s", want, out)
		}
	}
}

// The preview pane shows one exchange; the whole point of the reader is that
// the earliest turn is reachable too.
func TestReaderShowsTheFirstTurnNotJustTheLast(t *testing.T) {
	s := openTestReader(t, readerFixtureMessages())
	s.reader.vp.GotoTop()
	out := ansi.Strip(s.reader.vp.View())
	if !strings.Contains(out, "why does the parser drop unicode?") {
		t.Errorf("first turn not reachable from the top:\n%s", out)
	}
}

func TestReaderEscReturnsToTheList(t *testing.T) {
	s := openTestReader(t, readerFixtureMessages())
	s.Update(keyMsg("esc"))
	if s.reader != nil {
		t.Fatal("esc did not close the reader")
	}
}

func TestReaderScrollsOnArrowKeys(t *testing.T) {
	msgs := make([]adapter.Message, 0, 40)
	for i := 0; i < 40; i++ {
		msgs = append(msgs, adapter.Message{Speaker: "You", Text: strings.Repeat("line\n", 5), Anchor: string(rune('a' + i))})
	}
	s := openTestReader(t, msgs)
	s.reader.vp.GotoTop()

	before := s.reader.vp.YOffset
	s.Update(keyMsg("down"))
	if s.reader.vp.YOffset <= before {
		t.Errorf("↓ did not scroll the document: offset %d → %d", before, s.reader.vp.YOffset)
	}
	mid := s.reader.vp.YOffset
	s.Update(keyMsg("up"))
	if s.reader.vp.YOffset >= mid {
		t.Errorf("↑ did not scroll back: offset %d → %d", mid, s.reader.vp.YOffset)
	}
}

// u means undo-trash on the list, so the reader must not page on bare u — and
// ctrl+u must be what pages instead.
func TestReaderHalfPageIsCtrlUNotU(t *testing.T) {
	msgs := make([]adapter.Message, 0, 40)
	for i := 0; i < 40; i++ {
		msgs = append(msgs, adapter.Message{Speaker: "You", Text: strings.Repeat("line\n", 5), Anchor: string(rune('a' + i))})
	}
	s := openTestReader(t, msgs)
	s.reader.vp.GotoBottom()

	atBottom := s.reader.vp.YOffset
	s.Update(keyMsg("u"))
	if s.reader.vp.YOffset != atBottom {
		t.Errorf("bare u scrolled the reader; it must not (offset %d → %d)", atBottom, s.reader.vp.YOffset)
	}
	s.Update(keyMsg("ctrl+u"))
	if s.reader.vp.YOffset >= atBottom {
		t.Errorf("ctrl+u did not page up: offset %d → %d", atBottom, s.reader.vp.YOffset)
	}
}

func TestReaderSearchFindsAndCountsMatches(t *testing.T) {
	s := openTestReader(t, readerFixtureMessages())

	s.Update(keyMsg("/"))
	if !s.reader.searching {
		t.Fatal("/ did not open the in-page search")
	}
	// While the search input has focus the screen must report it, or q quits
	// mid-query and plain keys stop reaching the field.
	if !s.Capturing() {
		t.Error("Capturing() is false while the reader's search input has focus")
	}
	for _, r := range "unicode" {
		s.Update(keyMsg(string(r)))
	}
	s.Update(keyMsg("enter"))

	if s.reader.searching {
		t.Error("enter did not close the search input")
	}
	if s.reader.query != "unicode" {
		t.Fatalf("query = %q, want %q", s.reader.query, "unicode")
	}
	if len(s.reader.matches) == 0 {
		t.Fatal("no matching lines for a term that is in the transcript")
	}
	if got := ansi.Strip(s.Status()); !strings.Contains(got, "match 1/") {
		t.Errorf("status does not report the match position: %q", got)
	}
}

func TestReaderSearchMissReportsItRatherThanLookingBroken(t *testing.T) {
	s := openTestReader(t, readerFixtureMessages())
	s.reader.query = "zzzznotpresent"
	s.reader.applyQuery()
	if got := ansi.Strip(s.Status()); !strings.Contains(got, "no line matches") {
		t.Errorf("status = %q, want it to say nothing matched", got)
	}
}

func TestReaderNextMatchAdvances(t *testing.T) {
	s := openTestReader(t, readerFixtureMessages())
	s.reader.query = "the"
	s.reader.applyQuery()
	if len(s.reader.matches) < 2 {
		t.Skipf("fixture has %d matches, need 2", len(s.reader.matches))
	}
	s.Update(keyMsg("n"))
	if s.reader.matchAt != 1 {
		t.Errorf("matchAt = %d after n, want 1", s.reader.matchAt)
	}
	s.Update(keyMsg("N"))
	if s.reader.matchAt != 0 {
		t.Errorf("matchAt = %d after N, want 0", s.reader.matchAt)
	}
}

func TestReaderMessageJumpMovesTheCursor(t *testing.T) {
	s := openTestReader(t, readerFixtureMessages())
	s.reader.cursorMsg = 0

	s.Update(keyMsg("]"))
	if s.reader.cursorMsg != 1 {
		t.Errorf("cursorMsg = %d after ], want 1", s.reader.cursorMsg)
	}
	s.Update(keyMsg("["))
	if s.reader.cursorMsg != 0 {
		t.Errorf("cursorMsg = %d after [, want 0", s.reader.cursorMsg)
	}
	// The ends must clamp rather than wrap: wrapping past the last turn reads
	// as the transcript having restarted.
	s.Update(keyMsg("["))
	if s.reader.cursorMsg != 0 {
		t.Errorf("cursorMsg = %d, want it clamped at 0", s.reader.cursorMsg)
	}
}

func TestReaderMarkdownToggleRerenders(t *testing.T) {
	s := openTestReader(t, readerFixtureMessages())

	_, cmd := s.Update(keyMsg("m"))
	if s.reader.raw {
		t.Error("m did not toggle markdown back on")
	}
	if cmd == nil {
		t.Fatal("m produced no re-render command")
	}
	msg := cmd()
	rendered, ok := msg.(readerRenderedMsg)
	if !ok {
		t.Fatalf("m produced %T, want readerRenderedMsg", msg)
	}
	if len(rendered.doc.lines) == 0 {
		t.Error("markdown render produced an empty document")
	}
	// Bold markup must be consumed by the renderer, not printed literally.
	if strings.Contains(ansi.Strip(strings.Join(rendered.doc.lines, "\n")), "**bytes**") {
		t.Error("markdown was not rendered: ** survived into the document")
	}
}

// Toggling m must not shift the transcript sideways: raw and
// rendered bodies start on the same column.
func TestReaderAlignsRawAndMarkdownBodies(t *testing.T) {
	th := NewTheme()
	msgs := []adapter.Message{{Speaker: "Claude", Text: "first\n\naligned?", Anchor: "a"}}

	rawDoc, _ := layOut(th, msgs, wideWidth, true, detailNormal)
	mdDoc, _ := layOut(th, msgs, wideWidth, false, detailNormal)

	indent := func(doc string) int {
		for _, l := range strings.Split(ansi.Strip(doc), "\n") {
			if strings.Contains(l, "aligned?") {
				return len(l) - len(strings.TrimLeft(l, " "))
			}
		}
		return -1
	}
	if r, m := indent(rawDoc), indent(mdDoc); r != m || r != len(readerGutter)+markCol {
		t.Errorf("raw body indents %d, markdown indents %d — toggling m shifts the text", r, m)
	}
}

func TestReaderEnterResumesTheSession(t *testing.T) {
	registerFakeAdapter()
	s := openTestReader(t, readerFixtureMessages())
	s.reader.sess.CLI = "fakeresume"
	s.reader.sess.Cwd = t.TempDir()
	_, cmd := s.Update(keyMsg("enter"))
	if cmd == nil {
		t.Fatal("enter produced no command")
	}
	if _, ok := cmd().(resumeMsg); !ok {
		t.Errorf("enter produced %T, want resumeMsg", cmd())
	}
}

// A render that lands after the reader closed, or for a different session,
// must be dropped rather than painted over whatever is on screen now.
func TestReaderIgnoresStaleAsyncResults(t *testing.T) {
	s := openTestReader(t, readerFixtureMessages())
	s.Update(readerRenderedMsg{key: "claude/someone-else", seq: s.reader.renderSeq, width: s.reader.vp.Width,
		doc: transcript{lines: []string{"WRONG"}, msgLine: []int{0}}})
	if strings.Contains(shown(s.reader), "WRONG") {
		t.Error("a render for another session overwrote the open reader")
	}

	s.reader = nil
	s.Update(readerLoadedMsg{key: "claude/abc", msgs: readerFixtureMessages()})
	if s.reader != nil {
		t.Error("a load that landed after the reader closed reopened it")
	}
}

// The pane scrolls on its own two keys, so no key means both the list and it.
func TestPreviewPaneScrollsOnlyOnShiftArrows(t *testing.T) {
	s := previewScreen(t)
	s.cursor = firstSessionRow(s)
	showMessages(s, longReaderMessages())
	s.peek(-1000)
	for _, k := range []string{"d", "b", "u"} {
		s.Update(keyMsg(k))
		if s.paneTop != 0 {
			t.Errorf("%q scrolled the preview pane; it must mean only what the footer says", k)
		}
	}
	s.Update(keyMsg("shift+down"))
	if s.paneTop == 0 {
		t.Error("shift+↓ did not scroll the preview pane")
	}
	s.Update(keyMsg("shift+up"))
	if s.paneTop != 0 {
		t.Error("shift+↑ did not scroll it back")
	}
}

// ↑/↓ move the list cursor on every screen. They must keep doing that here
// even though the preview pane could also consume them.
func TestListArrowsMoveTheCursorNotThePreview(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	s := newSessionsScreen(NewTheme())
	s.width, s.height = wideWidth, 30
	s.cache.Sessions = []adapter.Session{
		{CLI: "claude", ID: "1", Title: "first", LastActiveAt: time.Now()},
		{CLI: "claude", ID: "2", Title: "second", LastActiveAt: time.Now().Add(-time.Hour)},
	}
	s.rebuild()
	s.cursor = firstSessionRow(s)
	showMessages(s, longReaderMessages())

	before := s.cursor
	s.Update(keyMsg("down"))
	if s.cursor == before {
		t.Error("↓ did not move the list cursor")
	}
}

func TestReaderForkKeyOnAnUnforkableCLIExplainsInsteadOfDoingNothing(t *testing.T) {
	s := openTestReader(t, readerFixtureMessages())
	s.Update(keyMsg("f"))
	if s.reader.confirmFork {
		t.Fatal("claude cannot fork; the confirm prompt must not open")
	}
	if !strings.Contains(s.reader.note, "can't fork") {
		t.Errorf("note = %q, want an explanation", s.reader.note)
	}
}

func TestReaderForkKeepsTheSelectedAnchorAndOpensTheForkInANewTab(t *testing.T) {
	previousAdapters := slices.Clone(adapter.All())
	t.Cleanup(func() { adapter.Reset(previousAdapters) })
	adapter.Register(fakeForkAdapter{})
	previousOpenTab := openTab
	var launched process.Spec
	openTab = func(_, _ string, spec process.Spec, _ []string) (string, error) {
		launched = spec
		return "", nil
	}
	t.Cleanup(func() { openTab = previousOpenTab })

	s := openTestReader(t, []adapter.Message{
		{Speaker: "You", Text: "first", Anchor: "u1"},
		{Speaker: "Assistant", Text: "answer", Anchor: "a1"},
	})
	s.reader.sess = adapter.Session{CLI: "fakefork", ID: "source", Title: "branch me", Cwd: t.TempDir()}
	s.reader.cursorMsg = 1
	_, _ = s.Update(keyMsg("f"))
	if !s.reader.confirmFork {
		t.Fatal("f did not ask before forking")
	}
	_, cmd := s.Update(keyMsg("y"))
	msg, ok := drain(cmd).(forkDoneMsg)
	if !ok || msg.err != nil || msg.launchErr != nil || msg.fork.ID != "source-fork" {
		t.Fatalf("reader fork result = %#v", msg)
	}
	if !strings.Contains(launched.Args[1], "source-fork") {
		t.Fatalf("new tab command = %+v", launched)
	}
}

func TestReaderNamesTheSpeakerOnlyWhenItChanges(t *testing.T) {
	msgs := []adapter.Message{
		{Speaker: "You", Text: "go", Anchor: "u"},
		{Speaker: "Claude", Text: "first", Anchor: "a1"},
		{Speaker: "Claude", Text: "second", Anchor: "a2"},
	}
	doc, msgLine := layOut(NewTheme(), msgs, wideWidth, true, detailNormal)
	plain := ansi.Strip(doc)
	if strings.Contains(plain, "Claude") || strings.Count(plain, "●") != 2 {
		t.Errorf("a one-speaker session needs marks, not names:\n%s", plain)
	}
	if len(msgLine) != 3 || !strings.Contains(strings.Split(plain, "\n")[msgLine[2]], "second") {
		t.Errorf("message 3 does not start on its own line: %v\n%s", msgLine, plain)
	}
	msgs = append(msgs, adapter.Message{Speaker: "glm-4.6", Text: "third", Anchor: "a3"},
		adapter.Message{Speaker: "glm-4.6", Text: "fourth", Anchor: "a4"})
	doc, _ = layOut(NewTheme(), msgs, wideWidth, true, detailNormal)
	if plain = ansi.Strip(doc); strings.Count(plain, "Claude") != 1 || strings.Count(plain, "glm-4.6") != 1 {
		t.Errorf("each speaker of a mixed session is named once, where it starts:\n%s", plain)
	}
}

func TestReaderWrapsRawLinesSoTheEndIsReachable(t *testing.T) {
	long := strings.Repeat("word ", 200)
	doc, _ := layOut(NewTheme(), []adapter.Message{{Speaker: "Claude", Text: long + "THE-END", Anchor: "a"}}, 60, true, detailNormal)
	for _, l := range strings.Split(doc, "\n") {
		if w := ansi.StringWidth(l); w > 60 {
			t.Fatalf("line of width %d in a 60-column pane: %q", w, ansi.Strip(l))
		}
	}
}

func longReaderMessages() []adapter.Message {
	msgs := make([]adapter.Message, 0, 30)
	for i := 0; i < 30; i++ {
		sp := "You"
		if i%2 == 1 {
			sp = "Claude"
		}
		msgs = append(msgs, adapter.Message{Speaker: sp, Text: strings.Repeat("text\n\n", 4), Anchor: string(rune('a' + i))})
	}
	return msgs
}

func TestReaderCursorFollowsScrolling(t *testing.T) {
	s := openTestReader(t, longReaderMessages())
	r := s.reader
	s.Update(keyMsg("g"))
	if r.cursorMsg != 0 {
		t.Fatalf("g left the cursor on %d", r.cursorMsg)
	}
	for range 40 {
		s.Update(keyMsg("j"))
	}
	if r.cursorMsg == 0 {
		t.Fatal("scrolling down 40 lines did not move the message cursor")
	}
	if r.doc.msgLine[r.cursorMsg] > r.vp.YOffset+r.vp.Height {
		t.Errorf("cursor message %d starts below the screen", r.cursorMsg)
	}
	at := r.cursorMsg
	s.Update(keyMsg("]"))
	if r.cursorMsg != at+1 {
		t.Errorf("] stepped from %d to %d, not from what is on screen", at, r.cursorMsg)
	}
}

func TestReaderSearchFindsAPhraseSplitByTheWrap(t *testing.T) {
	s := openTestReader(t, readerFixtureMessages())
	r := s.reader
	r.doc.plain = []string{"the quick brown", "fox jumps"}
	r.query = "brown fox"
	r.applyQuery()
	if len(r.matches) != 1 || r.matches[0] != 0 {
		t.Errorf("wrapped phrase matches = %v, want [0]", r.matches)
	}
}

func TestReaderForkFailureKeepsTheTranscript(t *testing.T) {
	s := openTestReader(t, readerFixtureMessages())
	s.Update(forkDoneMsg{origin: s.reader.sess, err: errors.New("boom")})
	out := ansi.Strip(readerFrame(s, frameOf(wideWidth)))
	if !strings.Contains(out, "why does the parser drop unicode?") {
		t.Errorf("a failed fork hid the transcript:\n%s", out)
	}
	if !strings.Contains(s.reader.status(), "boom") {
		t.Errorf("fork error not in the status: %q", s.reader.status())
	}
}

func TestReaderDropsALoadFromAnEarlierOpen(t *testing.T) {
	s := openTestReader(t, readerFixtureMessages())
	sess := s.reader.sess
	s.reader = nil
	_ = s.openReader(sess)
	s.Update(readerLoadedMsg{key: session.Key(sess), gen: s.reader.gen - 1, msgs: []adapter.Message{{Speaker: "You", Text: "old"}}})
	if !s.reader.loading || len(s.reader.msgs) != 0 {
		t.Error("a load from the previous open was adopted")
	}
}

func TestReaderNewSearchStartsAtTheFirstMatchOnScreen(t *testing.T) {
	s := openTestReader(t, readerFixtureMessages())
	s.Update(keyMsg("g"))
	s.Update(keyMsg("/"))
	for _, r := range "parser" {
		s.Update(keyMsg(string(r)))
	}
	s.Update(keyMsg("enter"))
	if s.reader.matchAt != 0 || s.reader.cursorMsg != 0 {
		t.Errorf("new search landed on match %d, message %d", s.reader.matchAt, s.reader.cursorMsg)
	}
}

func TestReaderPromptJumpSkipsReplies(t *testing.T) {
	msgs := []adapter.Message{
		{Speaker: "You", Text: "one", Anchor: "u1"},
		{Speaker: "Claude", Text: "a", Anchor: "a1"},
		{Speaker: "Claude", Text: "b", Anchor: "a2"},
		{Speaker: "Claude", Text: "c", Anchor: "a3"},
		{Speaker: "You", Text: "two", Anchor: "u2"},
		{Speaker: "Claude", Text: "d", Anchor: "a4"},
	}
	s := openTestReader(t, msgs)
	r := s.reader
	s.Update(keyMsg("g"))
	s.Update(keyMsg("}"))
	if r.cursorMsg != 4 {
		t.Fatalf("} landed on %d, want the second prompt (4)", r.cursorMsg)
	}
	s.Update(keyMsg("}"))
	if r.cursorMsg != 4 || r.note != "no later prompt" {
		t.Errorf("} past the last prompt: cursor %d, note %q", r.cursorMsg, r.note)
	}
	s.Update(keyMsg("{"))
	if r.cursorMsg != 0 {
		t.Errorf("{ landed on %d, want 0", r.cursorMsg)
	}
}

func TestReaderDetailKeyCyclesNormalFullBrief(t *testing.T) {
	s := openTestReader(t, readerFixtureMessages())
	r := s.reader
	for _, want := range []detail{detailFull, detailBrief, detailNormal} {
		s.Update(keyMsg("t"))
		if r.detail != want {
			t.Fatalf("t gave %v, want %v", r.detail, want)
		}
	}
}

func TestReaderMarksTheCursorMessageInTheGutter(t *testing.T) {
	s := openTestReader(t, readerFixtureMessages())
	r := s.reader
	s.Update(keyMsg("g"))
	s.Update(keyMsg("]"))
	lines := strings.Split(shown(r), "\n")
	var marked []string
	for _, l := range lines {
		if strings.HasPrefix(l, "▎") {
			marked = append(marked, l)
		}
	}
	if len(marked) != 1 || !strings.Contains(marked[0], "● Because it slices") {
		t.Errorf("want the mark on the first reply alone, got %q", marked)
	}
}

func TestReaderHighlightsTheMatchedText(t *testing.T) {
	s := openTestReader(t, readerFixtureMessages())
	r := s.reader
	r.query = "SLICES"
	r.applyQuery()
	r.jumpToMatch()
	if plain := shown(r); !strings.Contains(plain, "▎ ● Because it slices **bytes**") {
		t.Errorf("match line not marked or its text changed:\n%s", plain)
	}
	ln := strings.TrimPrefix(r.doc.lines[r.matches[0]], readerGutter)
	if _, inked := r.inkMatch(ln, "slices", true); !inked {
		t.Error("the match itself is not highlighted")
	}
}

func TestReaderDrawsAScrollbarOnlyWhenItScrolls(t *testing.T) {
	short := openTestReader(t, readerFixtureMessages())
	if body := strings.Join(short.reader.body(), ""); strings.Contains(body, "┃") {
		t.Error("scrollbar drawn for a transcript that fits")
	}
	s := openTestReader(t, longReaderMessages())
	r := s.reader
	s.Update(keyMsg("g"))
	lines := strings.Split(ansi.Strip(strings.Join(r.body(), "\n")), "\n")
	if !strings.HasSuffix(lines[0], "┃") || !strings.HasSuffix(lines[len(lines)-1], " ") {
		t.Errorf("thumb not at the top: first %q last %q", lines[0], lines[len(lines)-1])
	}
	for _, l := range lines {
		if w := ansi.StringWidth(l); w > s.width {
			t.Fatalf("scrollbar pushed a line to %d columns", w)
		}
	}
}

func TestReaderExpandsTabsSoOutputStaysInThePane(t *testing.T) {
	calls := []adapter.ToolCall{{Name: "Bash", Summary: "jira", Output: strings.Repeat("ACME-162\tSub-task\tIn work\t", 6)}}
	doc, _ := layOut(NewTheme(), []adapter.Message{{Speaker: "Claude", Text: "ok", Tools: calls}}, 60, true, detailFull)
	if !strings.Contains(doc, "ACME-162") {
		t.Fatalf("no tool output:\n%s", doc)
	}
	for _, l := range strings.Split(doc, "\n") {
		if strings.Contains(l, "\t") || ansi.StringWidth(l) > 60 {
			t.Fatalf("tool output line overflows the pane: %q", ansi.Strip(l))
		}
	}
	if got := expandTabs("ab\tc"); got != "ab  c" {
		t.Errorf("expandTabs = %q", got)
	}
}
