// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/adapter/claude"
	"github.com/maxpill/swrm/internal/handoff"
	"github.com/maxpill/swrm/internal/session"
)

// fakeConvAdapter is a source with a two-request conversation that, like the
// claude adapter, can be granted an extra directory.
type fakeConvAdapter struct{ fakeResumeAdapter }

func (fakeConvAdapter) Info() adapter.CLIInfo {
	return adapter.CLIInfo{ID: "fakeconv", DisplayName: "conv", Binary: "conv"}
}
func (fakeConvAdapter) Detect(context.Context) (adapter.Detection, error) {
	return adapter.Detection{Installed: true}, nil
}
func (fakeConvAdapter) Messages(context.Context, adapter.Session) ([]adapter.Message, error) {
	return []adapter.Message{
		{Speaker: "You", Text: "build the exporter"},
		{Speaker: "Assistant", Text: "done", Tools: []adapter.ToolCall{{Name: "Edit", Summary: "x.go", Files: []string{"x.go"}}}},
		{Speaker: "You", Text: "now add tests"},
	}, nil
}
func (fakeConvAdapter) AddDirArgs(dir string) []string { return []string{"--add-dir=" + dir} }

// openHandoff presses c and delivers what its commands return — the
// conversation and detection, then the first preview — the way the runtime
// would.
func openHandoff(t *testing.T, r *root, s *sessionsScreen) {
	t.Helper()
	msg := press(t, r, "c")
	if s.handoff == nil {
		t.Fatal("c did not open the handoff picker")
	}
	for range 3 {
		if msg == nil {
			return
		}
		_, cmd := r.Update(msg)
		msg = drain(cmd)
	}
}

func handoffScreen(t *testing.T, sess adapter.Session, extra ...newChatTarget) (*root, *sessionsScreen) {
	t.Helper()
	r := newTestRoot(t)
	registerFakeAdapter()
	prev := slices.Clone(adapter.All())
	t.Cleanup(func() { adapter.Reset(prev) })
	adapter.Register(fakeConvAdapter{})
	s := r.screens[ScreenSessions].(*sessionsScreen)
	s.newChatTargets = append(loadNewChatTargets(), extra...)
	s.cache.Sessions = []adapter.Session{sess}
	s.rebuild()
	press(t, r, "j")
	openHandoff(t, r, s)
	return r, s
}

func TestHandoffListsTheSourceCLIAndGroupsByCLI(t *testing.T) {
	_, s := handoffScreen(t, adapter.Session{CLI: "fakeresume", ID: "zzz", Title: "x", Cwd: "/tmp"})
	ids := s.handoffTargetIDs()
	if !slices.Contains(ids, "fakeresume") {
		t.Fatalf("the source CLI is not offered: %v", ids)
	}
	seen := map[string]bool{}
	last := ""
	for _, tg := range s.handoff.targets {
		if tg.cli != last && seen[tg.cli] {
			t.Fatalf("targets of %s are split: %v", tg.cli, ids)
		}
		seen[tg.cli], last = true, tg.cli
	}
	if out := s.View(frameOf(wideWidth)); !strings.Contains(out, "fakeresume (this CLI)") {
		t.Errorf("the source CLI entry is not labelled:\n%s", out)
	}
}

func TestAntigravityTextHandoffPreviewExplainsItsStateIsNotCopied(t *testing.T) {
	h := &handoffState{}
	line := h.modeLine(newChatTarget{cli: "antigravity"}, &handoff.Preview{
		Delivery: handoff.Delivery{Mode: handoff.ModePrompt, Reason: "no native session writer"},
	})
	if !strings.Contains(line, "internal state is not copied") {
		t.Fatalf("Antigravity mode line = %q", line)
	}
}

func TestHandoffPreselectsAnotherCLIOrTheLastTarget(t *testing.T) {
	_, s := handoffScreen(t, adapter.Session{CLI: "fakeresume", ID: "zzz", Title: "x", Cwd: "/tmp"})
	if cli := s.handoff.cli(); cli == "fakeresume" || cli == "" {
		t.Errorf("preselected %q, want a usable target in another CLI", cli)
	}

	r := newTestRoot(t)
	registerFakeAdapter()
	s = r.screens[ScreenSessions].(*sessionsScreen)
	r.Update(uiStateMsg{lastHandoff: "fakedrv2"})
	s.newChatTargets = loadNewChatTargets()
	s.cache.Sessions = []adapter.Session{{CLI: "claude", ID: "q", Title: "x", Cwd: "/tmp"}}
	s.rebuild()
	press(t, r, "j")
	openHandoff(t, r, s)
	if cur, _ := s.handoff.current(); cur.id != "fakedrv2" {
		t.Errorf("preselected %q, want the last target", cur.id)
	}
}

func TestHandoffTargetsExcludeTheSessionsOwnProfile(t *testing.T) {
	all := []newChatTarget{
		{id: "claude", label: "claude (standard)", cli: "claude"},
		{id: "account:claude:work", label: "claude (@work)", cli: "claude"},
		{id: "account:codex:work", label: "codex (@work)", cli: "codex"},
		{id: "account:claude:home", label: "claude (@home)", cli: "claude"},
	}
	var ids []string
	for _, tg := range handoffTargets(all, adapter.Session{CLI: "claude", Account: "work"}) {
		ids = append(ids, tg.id)
	}
	want := []string{"claude", "account:claude:home", "account:codex:work"}
	if !slices.Equal(ids, want) {
		t.Errorf("targets = %v, want %v", ids, want)
	}
}

func TestHandoffListsABrokenTargetAndDoesNotLaunchIt(t *testing.T) {
	broken := newChatTarget{id: "preset:broken", label: "broken", cli: "claude", err: errors.New("$BROKEN_KEY is not set")}
	r, s := handoffScreen(t, adapter.Session{CLI: "fakeresume", ID: "zzz", Title: "x", Cwd: "/tmp"}, broken)
	if !s.handoff.selectTarget("preset:broken") {
		t.Fatalf("broken target hidden: %v", s.handoffTargetIDs())
	}
	if out := s.View(frameOf(wideWidth)); !strings.Contains(out, "$BROKEN_KEY is not set") {
		t.Errorf("error not shown in the picker:\n%s", out)
	}
	if msg := press(t, r, "enter"); msg != nil {
		t.Fatalf("enter on a broken target produced %#v", msg)
	}
	if s.handoff == nil || !strings.Contains(s.handoff.msg, "$BROKEN_KEY") {
		t.Errorf("picker closed or gave no reason: %+v", s.handoff)
	}
}

func TestHandoffDimsAnUninstalledCLI(t *testing.T) {
	r, s := handoffScreen(t, adapter.Session{CLI: "fakeconv", ID: "zzz", Title: "x", Cwd: "/tmp"})
	if !s.handoff.selectTarget("fakeresume") {
		t.Fatalf("targets = %v", s.handoffTargetIDs())
	}
	if out := s.View(frameOf(wideWidth)); !strings.Contains(out, "fakeresume — not installed") {
		t.Errorf("uninstalled CLI not marked:\n%s", out)
	}
	if msg := press(t, r, "enter"); msg != nil || !strings.Contains(s.handoff.msg, "not installed") {
		t.Errorf("enter on an uninstalled CLI: %#v, %q", msg, s.handoff.msg)
	}
}

func TestHandoffMissingProjectFolderIsAnErrorBeforeExit(t *testing.T) {
	r, s := handoffScreen(t, adapter.Session{CLI: "fakeresume", ID: "zzz", Title: "x", Cwd: filepath.Join(t.TempDir(), "gone")})
	s.handoff.selectTarget("fakedrv2")
	s.handoff.dir = ""
	msg := press(t, r, "enter")
	e, ok := msg.(handoffErrMsg)
	if !ok || !strings.Contains(e.err.Error(), "no longer exists") {
		t.Fatalf("got %#v", msg)
	}
	r.Update(msg)
	if !strings.Contains(s.Status(), "handoff failed") {
		t.Errorf("failure not visible: %q", s.Status())
	}
}

// A session whose folder is gone continues where swrm was started, and the
// picker says so before anything is written.
func TestHandoffContinuesInTheStartupFolderWhenItsOwnIsGone(t *testing.T) {
	r, s := handoffScreen(t, adapter.Session{CLI: "fakeresume", ID: "zzz", Title: "x", Cwd: filepath.Join(t.TempDir(), "gone")})
	s.handoff.selectTarget("fakedrv2")
	if s.handoff.dir == "" {
		t.Fatal("the picker does not know the startup folder")
	}
	p, err := handoff.PreviewOf(s.handoff.request(s.handoff.targets[s.handoff.idx]))
	if err != nil || p.Dir != s.workDir {
		t.Errorf("preview dir = %q (%v), want %q", p.Dir, err, s.workDir)
	}
	s.handoff.preview, s.handoff.previewFor = &p, s.handoff.targets[s.handoff.idx].id
	if pane := ansi.Strip(s.handoff.paneView(s.t, "", 200)); !strings.Contains(pane, s.workDir) || !strings.Contains(pane, "own folder is gone") {
		t.Errorf("the picker does not name the folder:\n%s", pane)
	}
	if msg, ok := press(t, r, "enter").(tabLaunchDoneMsg); !ok || msg.err != nil {
		t.Errorf("got %#v", msg.err)
	}
}

func TestAFailedResumeOffersTheStartupFolder(t *testing.T) {
	r := newTestRoot(t)
	s := r.screens[ScreenSessions].(*sessionsScreen)
	s.workDir = "/start/here"
	r.Update(resumeFailedMsg{err: fmt.Errorf("cannot resume: /x %w", session.ErrDirGone)})
	if got := ansi.Strip(s.Status()); !strings.Contains(got, "c continues it in /start/here") {
		t.Errorf("status = %q", got)
	}
	r.Update(resumeFailedMsg{err: errors.New("binary no longer exists")})
	if got := ansi.Strip(s.Status()); strings.Contains(got, "continues it") {
		t.Errorf("offered for another failure: %q", got)
	}
}

func TestHandoffPromptCarriesTheConversationAndExtraDir(t *testing.T) {
	r, s := handoffScreen(t, adapter.Session{CLI: "fakeconv", ID: "abc12345", Title: "x", Cwd: "/tmp"})
	s.handoff.selectTarget("fakeconv")
	got, ok := press(t, r, "enter").(tabLaunchDoneMsg)
	if !ok {
		t.Fatal("no tabLaunchDoneMsg")
	}
	if len(got.spec.Args) != 2 || !strings.HasPrefix(got.spec.Args[0], "--add-dir=") ||
		!strings.HasSuffix(got.spec.Args[0], "/handoff") {
		t.Fatalf("args = %v", got.spec.Args)
	}
	for _, want := range []string{"build the exporter", "now add tests", "## Files touched\n\n- x.go", `<turn speaker="user">`} {
		if !strings.Contains(got.spec.Args[1], want) {
			t.Errorf("prompt missing %q: %s", want, got.spec.Args[1])
		}
	}
	files, _ := filepath.Glob(filepath.Join(strings.TrimPrefix(got.spec.Args[0], "--add-dir="), "*.md"))
	if len(files) != 1 {
		t.Fatalf("files = %v", files)
	}
	doc, _ := os.ReadFile(files[0])
	if !strings.Contains(string(doc), "## Files touched\n\n- x.go") {
		t.Errorf("tool files missing:\n%s", doc)
	}
}

func TestHandoffNoteBecomesTheFirstMessage(t *testing.T) {
	r, s := handoffScreen(t, adapter.Session{CLI: "fakeconv", ID: "n1", Title: "x", Cwd: "/tmp"})
	s.handoff.selectTarget("fakeconv")
	press(t, r, "i")
	if !s.Capturing() || !s.handoff.noting {
		t.Fatal("i did not focus the note")
	}
	for _, k := range []string{"q", "s", "1"} {
		press(t, r, k)
	}
	if s.handoff == nil || s.handoff.note.Value() != "qs1" {
		t.Fatalf("typing into the note was taken as keys: %+v", s.handoff)
	}
	press(t, r, "enter")
	if s.handoff.noting {
		t.Fatal("enter did not leave the note")
	}
	got, ok := press(t, r, "enter").(tabLaunchDoneMsg)
	if !ok || !strings.HasSuffix(got.spec.Args[len(got.spec.Args)-1], "\nqs1") {
		t.Fatalf("note not sent: %#v", got.spec.Args)
	}
}

func TestHandoffFilterNarrowsTheTargets(t *testing.T) {
	r, s := handoffScreen(t, adapter.Session{CLI: "fakeconv", ID: "f1", Title: "x", Cwd: "/tmp"})
	press(t, r, "/")
	for _, k := range []string{"d", "r", "v", "2"} {
		press(t, r, k)
	}
	if ids := s.handoffTargetIDs(); !slices.Equal(ids, []string{"fakedrv2"}) {
		t.Fatalf("filtered targets = %v", ids)
	}
	press(t, r, "esc")
	if len(s.handoffTargetIDs()) < 2 || s.handoff == nil {
		t.Errorf("esc did not clear the filter: %v", s.handoffTargetIDs())
	}
}

func TestHandoffPreviewDescribesTheDeliveryAndIgnoresStaleResults(t *testing.T) {
	r, s := handoffScreen(t, adapter.Session{CLI: "fakeconv", ID: "p1", Title: "x", Cwd: "/tmp"})
	s.handoff.selectTarget("fakedrv2")
	msg := drain(s.handoffPreviewCmd())
	r.Update(msg)
	out := s.View(frameOf(wideWidth))
	for _, want := range []string{"first message", "3/3 turns verbatim", "1 files", "“now add tests”", "waits for you"} {
		if !strings.Contains(out, want) {
			t.Errorf("preview lacks %q:\n%s", want, out)
		}
	}
	stale := msg.(handoffPreviewMsg)
	stale.target = "fakeconv"
	stale.preview.Last = "STALE"
	r.Update(stale)
	if strings.Contains(s.View(frameOf(wideWidth)), "STALE") {
		t.Error("a preview for another target replaced the current one")
	}

	press(t, r, "p")
	if s.handoff.full == nil || !strings.Contains(s.View(frameOf(wideWidth)), "Handoff from conv: x") {
		t.Fatal("p did not show the full text")
	}
	press(t, r, "esc")
	if s.handoff == nil || s.handoff.full != nil {
		t.Error("esc from the full preview must return to the picker")
	}

	press(t, r, "s")
	if !strings.Contains(s.handoff.msg, "nothing to summarize") || s.handoff.summarizing {
		t.Errorf("s on a conversation carried whole: %q", s.handoff.msg)
	}
}

func TestHandoffSummaryCanBeStopped(t *testing.T) {
	r, s := handoffScreen(t, adapter.Session{CLI: "fakeconv", ID: "s1", Title: "x", Cwd: "/tmp"})
	s.handoff.preview.Omitted = 5
	s.handoff.selectTarget("fakedrv2")
	s.handoff.previewFor = "fakedrv2"
	_, cmd := r.Update(keyMsg("s"))
	if !s.handoff.summarizing || cmd == nil {
		t.Fatal("s did not start a summary")
	}
	press(t, r, "enter")
	if s.handoff == nil || !strings.Contains(s.handoff.msg, "still being written") {
		t.Fatal("enter launched while the summary was running")
	}
	press(t, r, "esc")
	if s.handoff == nil || s.handoff.summarizing {
		t.Fatal("esc must stop the summary, not close the picker")
	}
	r.Update(handoffSummaryMsg{key: "fakeconv/s1", summary: "late", by: "x"})
	if s.handoff.summary != "" {
		t.Error("a stopped summary landed anyway")
	}
}

func TestHandoffRefreshesWhenTargetsLandLate(t *testing.T) {
	r := newTestRoot(t)
	registerFakeAdapter()
	s := r.screens[ScreenSessions].(*sessionsScreen)
	s.newChatTargets = nil
	s.cache.Sessions = []adapter.Session{{CLI: "fakeresume", ID: "zzz", Title: "x", Cwd: "/tmp"}}
	s.rebuild()
	press(t, r, "j")
	openHandoff(t, r, s)
	if len(s.handoff.targets) != 0 {
		t.Fatalf("picker = %+v", s.handoff.targets)
	}
	r.Update(newChatTargetsMsg{targets: loadNewChatTargets()})
	if !slices.Contains(s.handoffTargetIDs(), "fakedrv2") {
		t.Errorf("late targets not applied: %v", s.handoffTargetIDs())
	}
}

func TestReaderHandsOffWithC(t *testing.T) {
	s := openTestReader(t, readerFixtureMessages())
	s.Update(keyMsg("c"))
	if s.handoff == nil || s.handoff.sess.ID != "abc" {
		t.Fatalf("c in the reader did not open the picker: %+v", s.handoff)
	}
	if !s.Capturing() {
		t.Error("picker over the reader must capture keys")
	}
	s.Update(tea.KeyMsg{Type: tea.KeyEscape})
	if s.handoff != nil || s.reader == nil {
		t.Error("esc should return to the reader")
	}
}

func TestHandoffLoaderSettlesWhetherTheSourceCanFork(t *testing.T) {
	prev := slices.Clone(adapter.All())
	t.Cleanup(func() { adapter.Reset(prev) })
	adapter.Reset([]adapter.Adapter{&claude.Adapter{Home: t.TempDir()}})
	gone := adapter.Session{CLI: "claude", ID: "s2", Model: "claude-opus-5-5", Cwd: filepath.Join(t.TempDir(), "gone")}
	if handoffLoadCmd(gone)().(handoffLoadedMsg).canFork {
		t.Error("a session whose folder is gone is offered as a fork")
	}
	for account, want := range map[string]bool{"": true, "work": false} {
		sess := adapter.Session{CLI: "claude", ID: "s1", Account: account, Model: "claude-opus-5-5"}
		h := &handoffState{sess: sess}
		h.canFork = handoffLoadCmd(sess)().(handoffLoadedMsg).canFork
		if h.canFork != want {
			t.Errorf("account %q: canFork %v, want %v", account, h.canFork, want)
		}
		if got := h.mode(newChatTarget{id: "claude", cli: "claude"}); (got == handoff.ModeFork) != want {
			t.Errorf("account %q: mode %s", account, got)
		}
	}
}

// A target whose preview failed says why in the pane; p and s do not claim to
// be still working on it.
func TestHandoffPreviewKeysOnAFailedPreview(t *testing.T) {
	s := goldenHandoff(t)
	s.width, s.height = wideWidth, testHeight
	h := s.handoff
	h.previewErr = errors.New("no such project")
	s.updateHandoff(keyMsg("p"))
	s.updateHandoff(keyMsg("s"))
	if h.full != nil || strings.Contains(h.msg, "still") {
		t.Errorf("p/s on a failed preview: pager open %v, msg %q", h.full != nil, h.msg)
	}
}

func TestHandoffNoteKeepsALongInstruction(t *testing.T) {
	r, s := handoffScreen(t, adapter.Session{CLI: "fakeconv", ID: "n2", Title: "x", Cwd: "/tmp"})
	s.handoff.selectTarget("fakeconv")
	press(t, r, "i")
	long := strings.Repeat("word ", 120)
	s.handoff.note.SetValue(long)
	if got := s.handoff.note.Value(); got != long {
		t.Fatalf("note cut to %d of %d characters", len(got), len(long))
	}
	if s.handoff.note.Width == 0 {
		t.Error("the note has no width, so its end sits behind the clip")
	}
}

func TestHandoffDropsASummaryFromACancelledRequest(t *testing.T) {
	r, s := handoffScreen(t, adapter.Session{CLI: "fakeconv", ID: "g1", Title: "x", Cwd: "/tmp"})
	s.handoff.preview.Omitted = 5
	s.handoff.selectTarget("fakedrv2")
	s.handoff.previewFor = "fakedrv2"
	r.Update(keyMsg("s"))
	old := s.handoff.sumGen
	press(t, r, "esc")
	r.Update(keyMsg("s"))
	if !s.handoff.summarizing {
		t.Fatal("second s did not start a summary")
	}
	r.Update(handoffSummaryMsg{key: "fakeconv/g1", summary: "cancelled", by: "x", gen: old})
	if !s.handoff.summarizing || s.handoff.summary != "" {
		t.Fatalf("the cancelled summary landed: summarizing=%v summary=%q", s.handoff.summarizing, s.handoff.summary)
	}
	r.Update(handoffSummaryMsg{key: "fakeconv/g1", summary: "real", by: "x", gen: s.handoff.sumGen})
	if s.handoff.summarizing || s.handoff.summary != "real" {
		t.Errorf("the current summary was dropped: summarizing=%v summary=%q", s.handoff.summarizing, s.handoff.summary)
	}
}

// The pager's two heading lines sit above it, so it gets the frame less two.
func TestHandoffPagerFitsTheFrame(t *testing.T) {
	s := goldenHandoff(t)
	s.width, s.height = wideWidth, testHeight
	s.handoff.preview.Text = strings.Repeat("a line of the handoff\n", 200)
	s.updateHandoff(keyMsg("p"))
	if s.handoff.full == nil {
		t.Fatal("p did not open the pager")
	}
	f := frameOf(wideWidth)
	if n := lineCount(s.View(f)); n > f.Height {
		t.Errorf("pager is %d lines in a %d-line frame", n, f.Height)
	}
	s.Update(tea.WindowSizeMsg{Width: 30, Height: testHeight})
	if w := s.handoff.full.Width; w > 30 {
		t.Errorf("pager is %d columns wide in a 30-column terminal", w)
	}
}

// p and s act on the selected target's preview, never one left over from the
// target the cursor was on before.
func TestHandoffPreviewKeysIgnoreAnotherTargetsPreview(t *testing.T) {
	s := goldenHandoff(t)
	s.width, s.height = wideWidth, testHeight
	h := s.handoff
	h.preview.Omitted = 0
	h.idx = 0 // claude: its preview has not landed; codex's has
	s.updateHandoff(keyMsg("p"))
	if h.full != nil {
		t.Error("p opened codex's preview for claude")
	}
	if !strings.Contains(h.msg, "still") {
		t.Errorf("p says %q, want a wait", h.msg)
	}
	h.msg = ""
	s.updateHandoff(keyMsg("s"))
	if !strings.Contains(h.msg, "still") {
		t.Errorf("s says %q, want a wait rather than codex's turn count", h.msg)
	}
}

func TestHandoffSpinnerStopsWhenTheFilterLeavesNoTargets(t *testing.T) {
	s := goldenHandoff(t)
	h := s.handoff
	h.preview, h.previewFor = nil, ""
	h.filter.SetValue("no such target")
	h.applyFilter()
	if len(h.targets) != 0 {
		t.Fatalf("filter left %d targets", len(h.targets))
	}
	if _, cmd := s.Update(s.spin.Tick()); cmd != nil {
		t.Error("the spinner keeps ticking over an empty target list")
	}
}

// hangAdapter's detection never finishes on its own, like a vendor binary
// stuck on a prompt.
type hangAdapter struct{ fakeResumeAdapter }

func (hangAdapter) Info() adapter.CLIInfo {
	return adapter.CLIInfo{ID: "fakehang", DisplayName: "hang", Binary: "hang"}
}

func (hangAdapter) Detect(ctx context.Context) (adapter.Detection, error) {
	<-ctx.Done()
	return adapter.Detection{}, ctx.Err()
}

func returnsWithin(t *testing.T, d time.Duration, cmd tea.Cmd) []tea.Msg {
	t.Helper()
	done := make(chan []tea.Msg, 1)
	go func() { done <- collectMsgs(cmd) }()
	select {
	case msgs := <-done:
		return msgs
	case <-time.After(d):
		t.Fatal("the command never returned")
		return nil
	}
}

func TestHandoffDetectionHasADeadline(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	prev := slices.Clone(adapter.All())
	t.Cleanup(func() { adapter.Reset(prev) })
	adapter.Register(hangAdapter{})
	old := detectTimeout
	detectTimeout = 50 * time.Millisecond
	t.Cleanup(func() { detectTimeout = old })
	returnsWithin(t, 2*time.Second, handoffLoadCmd(adapter.Session{CLI: "fakehang", ID: "x"}))
}

func TestHandoffFooterFollowsItsSubState(t *testing.T) {
	s := goldenHandoff(t)
	s.width, s.height = wideWidth, testHeight
	s.updateHandoff(keyMsg("i"))
	if got := helps(s.Keys()); strings.Contains(got, "launch") || !strings.Contains(got, "esc") {
		t.Errorf("while noting the footer says %q", got)
	}
	s.updateHandoff(keyMsg("esc"))
	s.updateHandoff(keyMsg("/"))
	if got := helps(s.Keys()); strings.Contains(got, "launch") || strings.Contains(got, "summarize") {
		t.Errorf("while filtering the footer says %q", got)
	}
	s.updateHandoff(keyMsg("esc"))
	s.updateHandoff(keyMsg("p"))
	if got := helps(s.Keys()); !strings.Contains(got, "scroll") || strings.Contains(got, "launch") {
		t.Errorf("in the pager the footer says %q", got)
	}
}

func TestHandoffPickerStripsRecordedControls(t *testing.T) {
	r, s := handoffScreen(t, adapter.Session{CLI: "fakeconv", ID: "s1", Title: "x", Cwd: "/tmp"})
	h := s.handoff
	h.preview = &handoff.Preview{Text: "seed " + hostile, Last: "last " + hostile}
	h.previewFor = h.targets[h.idx].id
	h.loaded = true
	if out := s.View(frameOf(wideWidth)); strings.Contains(out, "\x1b]52") || strings.Contains(out, "\x1b[2J") {
		t.Errorf("pane leaks controls: %q", out)
	}
	press(t, r, "p")
	if out := s.View(frameOf(wideWidth)); h.full == nil || strings.Contains(out, "\x1b]52") || strings.Contains(out, "\x1b[2J") {
		t.Errorf("full pager leaks controls: %q", out)
	}
}

func TestHandoffListKeepsSelectionOnScreen(t *testing.T) {
	var extra []newChatTarget
	for i := range 15 {
		extra = append(extra, newChatTarget{id: fmt.Sprintf("t%02d", i), label: fmt.Sprintf("target-%02d", i), cli: fmt.Sprintf("zcli%02d", i/3)})
	}
	for _, w := range []int{80, 120} {
		_, s := handoffScreen(t, adapter.Session{CLI: "fakeconv", ID: "s1", Title: "x", Cwd: "/tmp"}, extra...)
		h := s.handoff
		for _, idx := range []int{0, len(h.targets) / 2, len(h.targets) - 1} {
			h.idx = idx
			f := Frame{Width: w, Height: 24 - chromeHeight, T: s.t}
			out := s.View(f)
			if got := strings.Count(out, "\n") + 1; got > f.Height {
				t.Errorf("w=%d idx=%d: frame is %d lines, want <= %d", w, idx, got, f.Height)
			}
			if !strings.Contains(out, "❯ ") || !strings.Contains(out, h.targets[idx].label) {
				t.Errorf("w=%d idx=%d: selected %q is off-screen:\n%s", w, idx, h.targets[idx].label, out)
			}
		}
	}
}

func TestHandoffFullPagerFollowsResize(t *testing.T) {
	r, s := handoffScreen(t, adapter.Session{CLI: "fakeconv", ID: "s1", Title: "x", Cwd: "/tmp"})
	s.handoff.preview = &handoff.Preview{Text: strings.Repeat("word ", 100)}
	s.width, s.height = 80, 30
	press(t, r, "p")
	if s.handoff.full.Width != 76 {
		t.Fatalf("width %d", s.handoff.full.Width)
	}
	s.Update(tea.WindowSizeMsg{Width: 140, Height: 50})
	if s.handoff.full.Width != 136 || s.handoff.full.Height != 44 {
		t.Errorf("pager %dx%d did not follow the resize", s.handoff.full.Width, s.handoff.full.Height)
	}
}

// handoffTargetIDs returns the picker ids in list order. Test-only.
func (s *sessionsScreen) handoffTargetIDs() []string {
	if s.handoff == nil {
		return nil
	}
	out := make([]string, len(s.handoff.targets))
	for i, t := range s.handoff.targets {
		out[i] = t.id
	}
	return out
}
