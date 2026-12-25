// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package terminaltab

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/maxpill/swrm/internal/process"
)

func TestBuildCommandQuotesWorkingDirectoryArgumentsAndEnvironment(t *testing.T) {
	spec := process.Spec{
		Cmd:  "/bin/vendor cli",
		Args: []string{"resume", "id'; echo bad"},
		Dir:  "/tmp/project dir",
	}
	got := buildCommand(spec, []string{"TOKEN=a'b", "PATH=/bin"})
	for _, want := range []string{"cd '/tmp/project dir'", "export TOKEN='a'\\''b'", "exec '/bin/vendor cli' 'resume' 'id'\\''; echo bad'"} {
		if !strings.Contains(got, want) {
			t.Errorf("command %q does not contain %q", got, want)
		}
	}
}

func TestOpenUsesDetectedTerminalAndReportsUnsupportedTerminal(t *testing.T) {
	var gotName, gotScript string
	open := func(name, script string) error {
		gotName, gotScript = name, script
		return nil
	}
	err := Open("ghostty", "codex", process.Spec{Cmd: "codex", Args: []string{"fork", "abc"}}, nil, open)
	if err != nil || gotName != "Ghostty" || !strings.Contains(gotScript, "new tab") {
		t.Fatalf("Open = %q %q %v", gotName, gotScript, err)
	}
	if err := Open("WezTerm", "codex", process.Spec{Cmd: "codex"}, nil, open); err == nil || !strings.Contains(err.Error(), "manually") {
		t.Fatalf("unsupported terminal error = %v", err)
	}
}

func TestOpenReportsAutomationFailureWithManualCommand(t *testing.T) {
	failure := errors.New("not authorized")
	err := Open("Apple_Terminal", "codex", process.Spec{Cmd: "codex", Args: []string{"fork", "abc"}, Dir: "/tmp/project"}, []string{"PROVIDER_KEY=top-secret"},
		func(_, _ string) error { return failure })
	if !errors.Is(err, failure) || !strings.Contains(err.Error(), "cd '/tmp/project'") || !strings.Contains(err.Error(), "'swrm' 'codex' 'fork' 'abc'") || strings.Contains(err.Error(), "top-secret") {
		t.Fatalf("Open error = %v", err)
	}
}

func TestScriptChoosesTerminalAppSpecificNewTabAPI(t *testing.T) {
	for terminal, marker := range map[string]string{
		"Ghostty":        "new tab in front window",
		"Apple_Terminal": "keystroke \"t\" using {command down}",
	} {
		script, err := scriptFor(terminal, "echo 'hi'", "/tmp/project")
		if err != nil || !strings.Contains(script, marker) {
			t.Errorf("scriptFor(%q) = %q, %v", terminal, script, err)
		}
	}
	var app string
	if err := Open("apple_terminal", "codex", process.Spec{Cmd: "codex"}, nil, func(name, script string) error {
		app = name
		return nil
	}); err != nil || app != "Terminal" {
		t.Fatalf("Terminal.app selection = %q, %v", app, err)
	}
}

func TestScriptPreservesMultilinePromptText(t *testing.T) {
	command := buildCommand(process.Spec{Cmd: "claude", Args: []string{"--", "first line\nsecond line"}}, nil)
	script, err := scriptFor("Ghostty", command, "/tmp/project")
	if err != nil || !strings.Contains(script, "linefeed") || !strings.Contains(script, "second line") {
		t.Fatalf("scriptFor multiline command = %q, %v", script, err)
	}
}

func TestOpenTypesOnlyAPrivateLauncher(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	spec := process.Spec{Cmd: "claude", Args: []string{"--", "prompt with \x03 ctrl-c\nand a second line"}, Dir: "/tmp/project"}
	var typed string
	if err := Open("Ghostty", "claude", spec, []string{"CLAUDE_CODE_OAUTH_TOKEN=top-secret"}, func(_, script string) error {
		typed = script
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{"top-secret", "ctrl-c", "second line"} {
		if strings.Contains(typed, leak) {
			t.Errorf("typed AppleScript carries %q:\n%s", leak, typed)
		}
	}
	launchers, _ := filepath.Glob(filepath.Join(os.Getenv("TMPDIR"), "swrm-tab-*.sh"))
	if len(launchers) != 1 {
		t.Fatalf("want one launcher, got %v", launchers)
	}
	if !strings.Contains(typed, launchers[0]) {
		t.Errorf("typed script does not run the launcher:\n%s", typed)
	}
	st, err := os.Stat(launchers[0])
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("launcher mode = %v, %v; want 0600", st.Mode().Perm(), err)
	}
	body, _ := os.ReadFile(launchers[0])
	for _, want := range []string{`rm -f -- "$0"`, "cd '/tmp/project'", "export CLAUDE_CODE_OAUTH_TOKEN='top-secret'", "exec 'claude' '--'"} {
		if !strings.Contains(string(body), want) {
			t.Errorf("launcher lacks %q:\n%s", want, body)
		}
	}
}

func TestOpenRemovesTheLauncherWhenTheTabFails(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	err := Open("Ghostty", "codex", process.Spec{Cmd: "codex"}, []string{"K=v"}, func(_, _ string) error { return errors.New("denied") })
	if err == nil {
		t.Fatal("want an error")
	}
	if left, _ := filepath.Glob(filepath.Join(os.Getenv("TMPDIR"), "swrm-tab-*.sh")); len(left) != 0 {
		t.Errorf("launcher left behind: %v", left)
	}
	if err := Open("WezTerm", "codex", process.Spec{Cmd: "codex"}, []string{"K=v"}, nil); err == nil {
		t.Fatal("unsupported terminal accepted")
	}
	if left, _ := filepath.Glob(filepath.Join(os.Getenv("TMPDIR"), "swrm-tab-*.sh")); len(left) != 0 {
		t.Errorf("launcher written for an unsupported terminal: %v", left)
	}
}

func TestLauncherRunsAndDeletesItself(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	out := filepath.Join(t.TempDir(), "out")
	path, err := writeLauncher(process.Spec{Cmd: "/bin/sh", Args: []string{"-c", `printf %s "$K" > "$0"`, out}}, []string{"K=it's set"})
	if err != nil {
		t.Fatal(err)
	}
	if err := exec.Command("/bin/sh", path).Run(); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(out); string(got) != "it's set" {
		t.Errorf("launcher env = %q", got)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("launcher still exists after running: %v", err)
	}
}

// A new tab starts from the user's shell, so a variable the launch drops
// (an inherited profile home) has to be unset there, not just left out.
func TestBuildCommandUnsetsBareNamesBeforeExports(t *testing.T) {
	got := buildCommand(process.Spec{Cmd: "claude"}, []string{"WHO=x", "CLAUDE_CONFIG_DIR", "bad name"})
	unset, export := strings.Index(got, "unset CLAUDE_CONFIG_DIR"), strings.Index(got, "export WHO='x'")
	if unset < 0 || export < 0 || unset > export || strings.Contains(got, "bad name") {
		t.Fatalf("command = %q", got)
	}
}

// In prompt mode the argv holds the whole conversation; the manual hint ends
// up in the TUI status bar, so it is cut short and stripped of escapes.
func TestOpenErrorKeepsTheManualCommandShortAndClean(t *testing.T) {
	prompt := "start \x1b]52;c;aGk=\x07 of a \x03 conversation\n" + strings.Repeat("x", 20000)
	spec := process.Spec{Cmd: "claude", Args: []string{"--resume", "abc", "--", prompt}, Dir: "/tmp/pro\x1b[2Jject"}
	err := Open("WezTerm", "claude", spec, nil, nil)
	if err == nil {
		t.Fatal("unsupported terminal accepted")
	}
	msg := err.Error()
	if len(msg) > 600 || !strings.Contains(msg, "…") || !strings.Contains(msg, "'--resume' 'abc'") {
		t.Fatalf("manual hint not cut (%d bytes): %q", len(msg), msg)
	}
	for _, bad := range []string{"\x1b", "\x07", "\x03", "\n"} {
		if strings.Contains(msg, bad) {
			t.Errorf("manual hint carries %q: %q", bad, msg)
		}
	}
}

// ⌘T is asynchronous, so the script waits for the tab count to grow before targeting the new tab,
// and opens a window when no tab appears.
func TestTerminalAppScriptWaitsForTheNewTab(t *testing.T) {
	script, err := scriptFor("Apple_Terminal", "echo hi", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"set win to front window",
		"set tabsBefore to count of tabs of win",
		"keystroke \"t\" using {command down}",
		"repeat 40 times",
		"if (count of tabs of win) > tabsBefore then exit repeat",
		"delay 0.05",
		"do script \"echo hi\" in last tab of win",
		"else\n do script \"echo hi\"\n",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("script lacks %q:\n%s", want, script)
		}
	}
	if strings.Contains(script, "delay 0.25") || strings.Contains(script, "selected tab") {
		t.Errorf("script still types after a fixed delay:\n%s", script)
	}
}

func TestOpenSweepsStaleLaunchers(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	old := time.Now().Add(-time.Hour)
	stale := filepath.Join(dir, "swrm-tab-stale.sh")
	fresh := filepath.Join(dir, "swrm-tab-fresh.sh")
	other := filepath.Join(dir, "other-old.sh")
	target := filepath.Join(dir, "target")
	link := filepath.Join(dir, "swrm-tab-link.sh")
	for _, p := range []string{stale, fresh, other, target} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{stale, other, target} {
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}
	if err := Open("Ghostty", "codex", process.Spec{Cmd: "codex"}, []string{"K=v"}, func(_, _ string) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale); err == nil {
		t.Error("stale launcher survived")
	}
	for _, p := range []string{fresh, other, target} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s was removed: %v", filepath.Base(p), err)
		}
	}
	if _, err := os.Lstat(link); err != nil {
		t.Errorf("symlink removed: %v", err)
	}
}

// The manual command names the swrm profile, since the bare vendor argv resumes on the default account,
// where a claude@work session is not found.
func TestManualCommandNamesTheSwrmProfile(t *testing.T) {
	spec := process.Spec{Cmd: "/usr/local/bin/claude", Args: []string{"-r", "abc"}, Dir: "/tmp/project"}
	err := Open("WezTerm", "claude@work", spec, []string{"CLAUDE_CONFIG_DIR=/secret/home"}, nil)
	if err == nil {
		t.Fatal("unsupported terminal accepted")
	}
	msg := err.Error()
	if !strings.Contains(msg, "cd '/tmp/project' && exec 'swrm' 'claude@work' '-r' 'abc'") {
		t.Errorf("manual command = %q", msg)
	}
	if strings.Contains(msg, "/usr/local/bin/claude") || strings.Contains(msg, "/secret/home") {
		t.Errorf("manual command carries the vendor binary or an env value: %q", msg)
	}
}

// Only a macOS Ghostty or Terminal.app takes AppleScript; everywhere else a
// fork or handoff continues in the terminal swrm runs in.
func TestSupported(t *testing.T) {
	for _, tc := range []struct {
		goos, terminal string
		want           bool
	}{
		{"darwin", "ghostty", true},
		{"darwin", "Ghostty", true},
		{"darwin", "Apple_Terminal", true},
		{"darwin", "iTerm.app", false},
		{"darwin", "tmux", false},
		{"darwin", "vscode", false},
		{"darwin", "WezTerm", false},
		{"darwin", "", false},
		{"linux", "ghostty", false},
		{"linux", "", false},
	} {
		if got := Supported(tc.goos, tc.terminal); got != tc.want {
			t.Errorf("Supported(%q, %q) = %v, want %v", tc.goos, tc.terminal, got, tc.want)
		}
	}
}

func TestFocusScriptNamesTheTerminal(t *testing.T) {
	for _, app := range []string{"Ghostty", "Apple_Terminal"} {
		s := focusScript(app, `/dev/ttys001" & x`)
		if !strings.Contains(s, `is "/dev/ttys001\" & x" then`) || !strings.Contains(s, `return "none"`) {
			t.Errorf("%s: %s", app, s)
		}
	}
	if err := Focus(""); err == nil {
		t.Error("a session without a terminal was focused")
	}
}
