// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package terminaltab

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/process"
)

const staleLauncherAge = 10 * time.Minute

const manualHint = "run it yourself: "

// Open starts spec in a new tab of terminal with env (the variables that
// differ from swrm's own) set. Nothing but a launcher path is typed into the
// tab: typed text lands in scrollback and shell history, so a token in it
// leaks, and control characters in a prompt would reach the line editor. The
// cd, exports and argv go into a private script that deletes itself first.
// target (cli or cli@profile) is what a failure's manual command launches.
func Open(terminal, target string, spec process.Spec, env []string, open func(app, script string) error) error {
	terminal = normalizeTerminal(terminal)
	manual := manualCommand(target, spec)
	if _, err := scriptFor(terminal, "", ""); err != nil {
		return fmt.Errorf("%w; %s%s", err, manualHint, manual)
	}
	sweepStaleLaunchers(os.TempDir(), time.Now())
	launcher, err := writeLauncher(spec, env)
	if err != nil {
		return fmt.Errorf("could not prepare the new tab: %w; %s%s", err, manualHint, manual)
	}
	script, err := scriptFor(terminal, " exec /bin/sh "+shellQuote(launcher), spec.Dir)
	if err == nil {
		err = open(terminalApp(terminal), script)
	}
	if err != nil {
		_ = os.Remove(launcher)
		return fmt.Errorf("could not open a new %s tab: %w; %s%s", terminal, err, manualHint, manual)
	}
	return nil
}

// sweepStaleLaunchers removes launchers a tab never ran: they hold env values.
func sweepStaleLaunchers(dir string, now time.Time) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, "swrm-tab-") || !strings.HasSuffix(name, ".sh") {
			continue
		}
		info, err := os.Lstat(filepath.Join(dir, name))
		if err != nil || !info.Mode().IsRegular() || now.Sub(info.ModTime()) < staleLauncherAge {
			continue
		}
		if st, ok := info.Sys().(*syscall.Stat_t); !ok || int(st.Uid) != os.Getuid() {
			continue
		}
		_ = os.Remove(filepath.Join(dir, name))
	}
}

// writeLauncher writes the tab's command to a 0600 temp file in the user's
// private temp dir; the script removes itself before doing anything else.
func writeLauncher(spec process.Spec, env []string) (string, error) {
	f, err := os.CreateTemp("", "swrm-tab-*.sh")
	if err != nil {
		return "", err
	}
	body := "rm -f -- \"$0\"\n" + buildCommand(spec, env) + "\n"
	if _, err := f.WriteString(body); err != nil {
		_ = f.Close()
		_ = os.Remove(f.Name())
		return "", err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

func OpenDetected(target string, spec process.Spec, env []string) error {
	terminal := terminalFromEnv()
	return Open(terminal, target, spec, env, func(app, script string) error {
		cmd := exec.Command("osascript")
		cmd.Stdin = strings.NewReader(script)
		out, err := cmd.CombinedOutput()
		if msg := strings.TrimSpace(string(out)); err != nil && msg != "" {
			return fmt.Errorf("%w: %s", err, msg)
		}
		return err
	})
}

// Focus brings the tab whose terminal device is tty to the front.
func Focus(tty string) error {
	terminal := terminalFromEnv()
	if tty == "" {
		return errors.New("its terminal is not known")
	}
	if !SupportedHere() {
		return fmt.Errorf("cannot switch tabs in %s", cmp.Or(terminal, "this terminal"))
	}
	cmd := exec.Command("osascript")
	cmd.Stdin = strings.NewReader(focusScript(terminal, tty))
	out, err := cmd.CombinedOutput()
	switch said := strings.TrimSpace(string(out)); {
	case err != nil:
		return fmt.Errorf("%s would not switch tabs: %s", terminal, cmp.Or(said, err.Error()))
	case said != "ok":
		return fmt.Errorf("%s has no tab on %s", terminal, tty)
	}
	return nil
}

func focusScript(terminal, tty string) string {
	if terminal == "Apple_Terminal" {
		return "tell application \"Terminal\"\nrepeat with w in windows\nrepeat with t in tabs of w\n" +
			"if tty of t is " + appleQuote(tty) + " then\nset selected of t to true\nset index of w to 1\nactivate\nreturn \"ok\"\nend if\n" +
			"end repeat\nend repeat\nend tell\nreturn \"none\""
	}
	return "tell application \"Ghostty\"\nrepeat with t in terminals\n" +
		"if tty of t is " + appleQuote(tty) + " then\nfocus t\nreturn \"ok\"\nend if\n" +
		"end repeat\nend tell\nreturn \"none\""
}

// Supported reports whether Open can reach terminal, a TERM_PROGRAM value, on
// goos: only macOS Ghostty and Terminal.app take AppleScript.
func Supported(goos, terminal string) bool {
	switch normalizeTerminal(terminal) {
	case "Ghostty", "Apple_Terminal":
		return goos == "darwin"
	}
	return false
}

// SupportedHere is Supported for the terminal swrm runs in.
func SupportedHere() bool { return Supported(runtime.GOOS, terminalFromEnv()) }

func terminalFromEnv() string {
	return normalizeTerminal(os.Getenv("TERM_PROGRAM"))
}

func normalizeTerminal(terminal string) string {
	switch strings.ToLower(strings.TrimSpace(terminal)) {
	case "ghostty":
		return "Ghostty"
	case "apple_terminal":
		return "Apple_Terminal"
	default:
		return strings.TrimSpace(terminal)
	}
}

func terminalApp(terminal string) string {
	if terminal == "Apple_Terminal" {
		return "Terminal"
	}
	return terminal
}

// manualCommand is the launch for an error message, through swrm so the
// profile's env comes with it: escapes and newlines out and long arguments
// cut, since the error lands in the TUI's status line.
func manualCommand(target string, spec process.Spec) string {
	oneLine := strings.NewReplacer("\n", " ", "\t", " ")
	clean := func(s string) string { return oneLine.Replace(adapter.StripControls(s)) }
	short := process.Spec{Cmd: "swrm", Dir: clean(spec.Dir), Args: []string{clean(target)}}
	for _, a := range spec.Args {
		short.Args = append(short.Args, process.ShortArg(clean(a)))
	}
	return buildCommand(short, nil)
}

// Command is the whole launch for a user to run in a terminal of their own.
func Command(target string, spec process.Spec) string {
	where := ""
	if spec.Dir != "" {
		where = "cd " + shellQuote(spec.Dir) + " && "
	}
	words := []string{"swrm", target}
	for _, a := range spec.Args {
		words = append(words, shellQuote(a))
	}
	return where + strings.Join(words, " ")
}

func buildCommand(spec process.Spec, env []string) string {
	var parts []string
	if spec.Dir != "" {
		parts = append(parts, "cd "+shellQuote(spec.Dir))
	}
	// A bare NAME in env is a variable the launch removes.
	for _, entry := range env {
		if !strings.Contains(entry, "=") && validEnvName(entry) {
			parts = append(parts, "unset "+entry)
		}
	}
	for _, entry := range env {
		name, value, ok := strings.Cut(entry, "=")
		if !ok || !validEnvName(name) {
			continue
		}
		parts = append(parts, "export "+name+"="+shellQuote(value))
	}
	argv := make([]string, 0, len(spec.Args)+1)
	argv = append(argv, shellQuote(spec.Cmd))
	for _, arg := range spec.Args {
		argv = append(argv, shellQuote(arg))
	}
	parts = append(parts, "exec "+strings.Join(argv, " "))
	return strings.Join(parts, " && ")
}

func scriptFor(terminal, command, cwd string) (string, error) {
	shell := appleStringExpr(command)
	path := appleStringExpr(cwd)
	switch terminal {
	case "Ghostty":
		config := "set cfg to new surface configuration\n"
		if cwd != "" {
			config += "set initial working directory of cfg to " + path + "\n"
		}
		return "tell application \"Ghostty\"\nactivate\n" +
			"if (count of windows) = 0 then\n" + config +
			"set win to new window with configuration cfg\n" +
			"set term to focused terminal of selected tab of win\n" +
			"else\n" + config + "set tabRef to new tab in front window with configuration cfg\n" +
			"set term to focused terminal of tabRef\nend if\n" +
			"input text " + shell + " to term\nsend key \"enter\" to term\nend tell", nil
	case "Apple_Terminal":
		// ⌘T is asynchronous: wait for the tab to exist, or the launcher runs in swrm's own tab.
		return "tell application \"Terminal\"\nactivate\n" +
			"if (count of windows) = 0 then\n do script " + shell + "\n" +
			"else\n set win to front window\n set tabsBefore to count of tabs of win\n" +
			" tell application \"System Events\" to tell process \"Terminal\" to keystroke \"t\" using {command down}\n" +
			" repeat 40 times\n  if (count of tabs of win) > tabsBefore then exit repeat\n  delay 0.05\n end repeat\n" +
			" if (count of tabs of win) > tabsBefore then\n  do script " + shell + " in last tab of win\n" +
			" else\n do script " + shell + "\n end if\nend if\nend tell", nil
	default:
		return "", fmt.Errorf("unsupported terminal %q; use Ghostty or Terminal.app and launch manually", terminal)
	}
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}

func appleQuote(value string) string {
	value = strings.ReplaceAll(value, "\\", "\\\\")
	value = strings.ReplaceAll(value, "\"", "\\\"")
	return "\"" + value + "\""
}

func appleStringExpr(value string) string {
	parts := strings.Split(value, "\n")
	quoted := make([]string, len(parts))
	for i, part := range parts {
		quoted[i] = appleQuote(part)
	}
	return strings.Join(quoted, " & linefeed & ")
}

func validEnvName(name string) bool {
	if name == "" || name[0] >= '0' && name[0] <= '9' {
		return false
	}
	for _, c := range name {
		if c != '_' && (c < 'A' || c > 'Z') && (c < 'a' || c > 'z') && (c < '0' || c > '9') {
			return false
		}
	}
	return true
}
