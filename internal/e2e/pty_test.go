// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

//go:build unix

package e2e

import (
	"bytes"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"
	"github.com/hinshun/vt10x"
)

// The TUI can only be tested through a terminal. Golden View() tests render a model directly and cannot see the event loop,
// where a deadlock in Update leaves the alt screen blank with no error.
//
// The harness must answer the terminal capability queries the program sends
// (OSC 11 for the background colour, ESC[6n for the cursor position) or it
// blocks waiting for a reply that never comes — which looks exactly like the
// bug it is meant to detect.
//
// Output goes through a real VT emulator rather than being string-stripped.
// bubbletea repaints differentially, moving the cursor and rewriting only
// what changed, so concatenating escape-stripped output yields a soup of
// frame fragments in which a line like "swrm — keys" may never appear
// contiguously even though the user plainly sees it.
type terminal struct {
	t    *testing.T
	cmd  *exec.Cmd
	tty  *os.File
	done chan struct{}

	mu       sync.Mutex
	vt       vt10x.Terminal
	raw      bytes.Buffer // kept for assertions about escape sequences themselves
	lastRead time.Time
}

func startTUI(t *testing.T, h *Home, args ...string) *terminal {
	t.Helper()
	if testing.Short() {
		t.Skip("drives a pty")
	}
	bin, err := swrmBinary()
	if err != nil {
		t.Fatalf("build swrm: %v", err)
	}

	cmd := exec.Command(bin, args...)
	cmd.Env = append(h.env(), "TERM=xterm-256color")
	cmd.Dir = h.Root

	f, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: 30, Cols: 120})
	if err != nil {
		t.Skipf("cannot allocate a pty: %v", err)
	}

	term := &terminal{
		t: t, cmd: cmd, tty: f, done: make(chan struct{}), lastRead: time.Now(),
		vt: vt10x.New(vt10x.WithSize(120, 30)),
	}
	go term.pump()
	t.Cleanup(term.stop)
	return term
}

// pump reads output continuously and answers capability queries inline.
func (tm *terminal) pump() {
	defer close(tm.done)
	buf := make([]byte, 32*1024)
	for {
		n, err := tm.tty.Read(buf)
		if n > 0 {
			chunk := buf[:n]
			tm.mu.Lock()
			_, _ = tm.vt.Write(chunk)
			tm.raw.Write(chunk)
			tm.lastRead = time.Now()
			tm.mu.Unlock()
			if bytes.Contains(chunk, []byte("\x1b]11;?")) {
				_, _ = tm.tty.Write([]byte("\x1b]11;rgb:1c1c/1c1c/1c1c\x1b\\"))
			}
			if bytes.Contains(chunk, []byte("\x1b[6n")) {
				_, _ = tm.tty.Write([]byte("\x1b[1;1R"))
			}
		}
		if err != nil {
			return
		}
	}
}

// send waits for the program to stop painting before typing. Keys written
// while bubbletea is still starting up land in the tty's canonical-mode
// buffer and are silently lost, which looks exactly like a broken keybinding.
func (tm *terminal) send(keys string) {
	tm.t.Helper()
	tm.waitQuiet(150*time.Millisecond, 10*time.Second)
	if _, err := tm.tty.WriteString(keys); err != nil {
		tm.t.Fatalf("write to pty: %v", err)
	}
}

// press sends a key and waits for its visible effect, re-sending if nothing
// happens. Keystroke delivery during startup is genuinely racy — the program
// has to finish switching the tty to raw mode before it can see anything —
// and a lost first keypress is indistinguishable from a broken binding
// unless we retry. A binding that is actually broken still fails, on timeout.
func (tm *terminal) press(keys, want string, timeout time.Duration) {
	tm.t.Helper()
	deadline := time.Now().Add(timeout)
	for attempt := 0; time.Now().Before(deadline); attempt++ {
		tm.send(keys)
		inner := time.Now().Add(1500 * time.Millisecond)
		for time.Now().Before(inner) && time.Now().Before(deadline) {
			if strings.Contains(tm.screen(), want) {
				return
			}
			time.Sleep(25 * time.Millisecond)
		}
	}
	tm.t.Fatalf("pressing %q never produced %q within %s. Screen:\n%s",
		keys, want, timeout, tm.screen())
}

// waitQuiet blocks until nothing has been painted for quiet.
func (tm *terminal) waitQuiet(quiet, timeout time.Duration) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		tm.mu.Lock()
		idle := time.Since(tm.lastRead)
		tm.mu.Unlock()
		if idle >= quiet {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func (tm *terminal) stop() {
	if tm.cmd.Process != nil {
		_ = tm.cmd.Process.Signal(syscall.SIGKILL)
	}
	_ = tm.tty.Close()
	select {
	case <-tm.done:
	case <-time.After(2 * time.Second):
	}
}

// screen is what the user would actually see: the emulator's current
// buffer, not the byte stream that produced it.
func (tm *terminal) screen() string {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	return tm.vt.String()
}

// waitFor polls until the text appears, and fails with the screen contents
// if it doesn't. Polling rather than sleeping keeps the suite fast.
func (tm *terminal) waitFor(text string, timeout time.Duration) {
	tm.t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if strings.Contains(tm.screen(), text) {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	tm.t.Fatalf("never saw %q within %s. Screen:\n%s", text, timeout, tm.screen())
}

// The program must actually paint: a deadlock shows up as an alt screen and nothing else.
func TestTUIPaintsTheSessionBrowser(t *testing.T) {
	h := newHome(t)
	h.seedClaude("projA", "aaaa-1111", "fix pricing")
	h.seedCodex("cccc-3333", "refactor the adapter layer")

	tm := startTUI(t, h)
	tm.waitFor("sessions", 15*time.Second)
	tm.waitFor("fix pricing", 15*time.Second)

	screen := tm.screen()
	for _, want := range []string{"stats", "manage"} {
		if !strings.Contains(screen, want) {
			t.Errorf("header missing %q:\n%s", want, screen)
		}
	}
}

// "new chat" has to be the first thing in the list on a real terminal, above
// every session — a golden View() can't prove where it lands on screen.
func TestTUINewChatSitsAtTheTopOfTheList(t *testing.T) {
	h := newHome(t)
	h.seedClaude("projA", "aaaa-1111", "fix pricing")

	tm := startTUI(t, h)
	tm.waitFor("new chat", 15*time.Second)
	tm.waitFor("fix pricing", 15*time.Second)

	screen := tm.screen()
	lines := strings.Split(screen, "\n")
	action, session := -1, -1
	for i, line := range lines {
		if action < 0 && strings.Contains(line, "new chat") {
			action = i
		}
		if session < 0 && strings.Contains(line, "fix pricing") {
			session = i
		}
	}
	if action < 0 || session < 0 || action >= session {
		t.Errorf("new chat on line %d, first session on line %d — want it above:\n%s",
			action, session, screen)
	}
	// It is also where the cursor starts, so enter is live on it.
	if !strings.Contains(lines[action], "enter ") {
		t.Errorf("the action row is not the selected row:\n%s", screen)
	}
}

// The backend picker has to respond to real arrow-key escape sequences, not
// just to the tea.KeyMsg values the unit tests synthesize.
func TestTUINewChatArrowsPickTheBackend(t *testing.T) {
	h := newHome(t)
	h.seedClaude("projA", "aaaa-1111", "fix pricing")

	tm := startTUI(t, h)
	tm.waitFor("new chat", 15*time.Second)

	first := backendOnActionRow(t, tm)
	// Bounded re-sends, because early keystrokes can land before the program
	// is reading. Fewer attempts than there are backends, so a success can't
	// be a full wrap back to where it started.
	for range 3 {
		tm.send("\x1b[C") // →
		inner := time.Now().Add(2 * time.Second)
		for time.Now().Before(inner) {
			if backendOnActionRow(t, tm) != first {
				return
			}
			time.Sleep(25 * time.Millisecond)
		}
	}
	t.Errorf("→ never moved the backend off %q. Screen:\n%s", first, tm.screen())
}

// backendOnActionRow reads what sits between the chevrons.
func backendOnActionRow(t *testing.T, tm *terminal) string {
	t.Helper()
	for _, line := range strings.Split(tm.screen(), "\n") {
		if !strings.Contains(line, "new chat") {
			continue
		}
		_, rest, ok := strings.Cut(line, "‹")
		if !ok {
			t.Fatalf("action row has no backend picker: %q", line)
		}
		name, _, ok := strings.Cut(rest, "›")
		if !ok {
			t.Fatalf("action row picker is not closed: %q", line)
		}
		return strings.TrimSpace(name)
	}
	t.Fatalf("no action row on screen:\n%s", tm.screen())
	return ""
}

func TestTUISwitchesScreens(t *testing.T) {
	h := newHome(t)
	h.seedClaude("projA", "aaaa-1111", "hello")

	tm := startTUI(t, h)
	tm.waitFor("sessions", 15*time.Second)

	tm.press("2", "all time", 15*time.Second) // stats
	tm.press("3", "skills 0", 15*time.Second) // manage
	tm.press("1", "hello", 15*time.Second)    // back to sessions
}

func TestTUIFilterAcceptsTyping(t *testing.T) {
	h := newHome(t)
	h.seedClaude("projA", "aaaa-1111", "fix pricing")
	h.seedClaude("projB", "bbbb-2222", "unrelated gardening notes")

	tm := startTUI(t, h)
	tm.waitFor("fix pricing", 15*time.Second)

	tm.press("/", "find /", 15*time.Second)
	tm.send("pricing")
	tm.waitFor("find /pricing", 10*time.Second)
}

// A digit typed into the filter must reach the input, not switch screens.
// This is the bug the Capturing() contract exists to prevent.
func TestTUIFilterSwallowsScreenDigits(t *testing.T) {
	h := newHome(t)
	h.seedClaude("projA", "aaaa-1111", "session 3 notes")

	tm := startTUI(t, h)
	tm.waitFor("session 3 notes", 15*time.Second)

	tm.press("/", "find /", 15*time.Second)
	tm.send("3")
	tm.waitFor("find /3", 10*time.Second)

	if strings.Contains(tm.screen(), "all time") {
		t.Error("a digit typed into the filter switched to the stats screen")
	}
}

func TestTUIHelpOpens(t *testing.T) {
	h := newHome(t)
	h.seedClaude("projA", "aaaa-1111", "hello")

	tm := startTUI(t, h)
	tm.waitFor("sessions", 15*time.Second)
	tm.press("?", "swrm — keys", 15*time.Second)
	tm.waitFor("cycle screens", 10*time.Second)
}

// A focused text input captures every plain key, so ctrl+arrows are the
// only way off such a screen — verified with real escape sequences.
func TestTUICtrlArrowEscapesACapturingScreen(t *testing.T) {
	h := newHome(t)
	h.seedClaude("projA", "aaaa-1111", "hello")

	tm := startTUI(t, h)
	tm.waitFor("sessions", 15*time.Second)

	tm.press("/", "find /", 15*time.Second)                   // focus the filter
	tm.press("\x1b[1;5D", "sync walkthrough", 15*time.Second) // ctrl+left wraps → sync
}

// tab and shift+tab are the primary way between screens, so they are worth
// proving against real escape sequences rather than a synthetic KeyMsg.
func TestTUITabCyclesScreens(t *testing.T) {
	h := newHome(t)
	h.seedClaude("projA", "aaaa-1111", "hello")

	tm := startTUI(t, h)
	tm.waitFor("sessions", 15*time.Second)

	tm.press("\t", "all time", 15*time.Second)             // → stats
	tm.press("\x1b[Z", "hello", 15*time.Second)            // shift+tab → sessions
	tm.press("\x1b[Z", "sync walkthrough", 15*time.Second) // shift+tab wraps → sync
}

// Quitting must restore the terminal: leave the alt screen and show the
// cursor again. A crash skips this and wrecks the user's shell.
func TestTUIRestoresTerminalOnQuit(t *testing.T) {
	h := newHome(t)
	h.seedClaude("projA", "aaaa-1111", "hello")

	tm := startTUI(t, h)
	tm.waitFor("sessions", 15*time.Second)
	tm.waitQuiet(300*time.Millisecond, 10*time.Second)
	tm.send("q")

	select {
	case <-tm.done:
	case <-time.After(10 * time.Second):
		t.Fatal("swrm did not exit on q")
	}

	tm.mu.Lock()
	raw := tm.raw.String()
	tm.mu.Unlock()
	if !strings.Contains(raw, "\x1b[?1049l") {
		t.Error("never left the alt screen — the shell would be left in it")
	}
	if !strings.Contains(raw, "\x1b[?25h") {
		t.Error("never restored the cursor")
	}
}

// The reader renders a whole transcript. A terminal query issued while bubbletea owns stdin deadlocks,
// and a golden View() call cannot see that. So the reader is opened, scrolled, searched and closed against a real pty.
func TestTUIReaderOpensScrollsAndCloses(t *testing.T) {
	h := newHome(t)
	h.seedClaude("projA", "aaaa-1111", "why does the parser drop unicode")

	tm := startTUI(t, h)
	tm.waitFor("why does the parser", 15*time.Second)

	// Move off the "new chat" action row onto the session. Waiting on the
	// footer rather than on the title is what proves the cursor actually moved:
	// the title is already on screen, so a wait for it would pass without the
	// keystroke ever landing.
	tm.press("\x1b[B", "v whole chat", 15*time.Second) // ↓
	tm.press("v", "message ", 15*time.Second)

	// "message " is the reader's status line, so this is the reader's own text.
	tm.waitFor("understood", 10*time.Second)

	// Scrolling must not wedge the loop, and markdown must toggle without one.
	tm.send("j")
	tm.send("m")
	tm.waitQuiet(300*time.Millisecond, 10*time.Second)
	if screen := tm.screen(); !strings.Contains(screen, "message ") {
		t.Errorf("reader stopped painting after scroll and markdown toggle:\n%s", screen)
	}

	// In-page search, then back to the list.
	tm.press("/", "find /", 10*time.Second)
	tm.send("unicode")
	tm.waitFor("find /unicode", 10*time.Second)
	tm.send("\r")
	tm.waitQuiet(300*time.Millisecond, 10*time.Second)

	tm.send("\x1b") // the first esc takes the find back, the second closes
	tm.waitQuiet(500*time.Millisecond, 10*time.Second)
	if screen := tm.screen(); !strings.Contains(screen, "message ") {
		t.Errorf("esc closed the reader with a find still on:\n%s", screen)
	}
	tm.send("\x1b")
	tm.waitFor("sessions", 10*time.Second)
	tm.waitQuiet(500*time.Millisecond, 10*time.Second)
	if screen := tm.screen(); strings.Contains(screen, "message ") {
		t.Errorf("esc did not return to the list:\n%s", screen)
	}
}

// Quit waits for a running startup sync instead of killing it mid-write, and says so only when it waits.
func TestTUIQuitWaitsForTheBackgroundSync(t *testing.T) {
	h := newHome(t)
	h.seedClaude("projA", "aaaa-1111", "hello")
	h.mustRun("sync") // the lock a real sync writes turns the startup sync on

	// Holding the sync lock keeps the startup sync from finishing.
	lock, err := os.OpenFile(h.path(".config", "swrm", "store", ".sync.lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Close() }()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}

	tm := startTUI(t, h)
	tm.waitFor("sessions", 15*time.Second)
	tm.waitQuiet(300*time.Millisecond, 10*time.Second)
	tm.send("q")

	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(tm.rawString(), "finishing sync") {
		if time.Now().After(deadline) {
			t.Fatalf("q did not wait for the background sync. Output:\n%q", tm.rawString())
		}
		select {
		case <-tm.done:
			t.Fatalf("swrm exited under a running sync. Output:\n%q", tm.rawString())
		case <-time.After(25 * time.Millisecond):
		}
	}
	select {
	case <-tm.done:
		t.Fatal("swrm exited while the sync still waited on its lock")
	case <-time.After(500 * time.Millisecond):
	}
	released := time.Now()
	_ = lock.Close()
	select {
	case <-tm.done:
		if waited := time.Since(released); waited > 3*time.Second {
			t.Errorf("swrm took %s to exit once the sync could finish", waited)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("swrm did not exit after the sync finished")
	}
}

// A quit with no sync in flight exits at once and says nothing about one.
func TestTUIQuitWithoutASyncSaysNothing(t *testing.T) {
	h := newHome(t)
	h.seedClaude("projA", "aaaa-1111", "hello")

	tm := startTUI(t, h)
	tm.waitFor("sessions", 15*time.Second)
	tm.waitQuiet(300*time.Millisecond, 10*time.Second)
	tm.send("q")
	select {
	case <-tm.done:
	case <-time.After(10 * time.Second):
		t.Fatal("swrm did not exit on q")
	}
	if strings.Contains(tm.rawString(), "finishing sync") {
		t.Error("swrm claimed to wait for a sync that never ran")
	}
}

func (tm *terminal) rawString() string {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	return tm.raw.String()
}
