// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package wizard

import (
	"bufio"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/adapter/claude"
	"github.com/maxpill/swrm/internal/adapter/codex"
	"github.com/maxpill/swrm/internal/store"
	"github.com/maxpill/swrm/internal/store/hooks"
)

// newHome isolates SWRM_HOME/HOME and registers a single claude adapter
// whose config home lives inside the temp tree, so no step can read or
// write the developer's real machine.
func newHome(t *testing.T) (store.Layout, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("SWRM_HOME", filepath.Join(home, "swrm"))
	t.Setenv("HOME", home)
	t.Setenv("ZDOTDIR", home)

	claudeHome := filepath.Join(home, ".claude")
	if err := os.MkdirAll(claudeHome, 0o755); err != nil {
		t.Fatal(err)
	}
	old := adapter.All()
	adapter.Reset([]adapter.Adapter{&claude.Adapter{Home: claudeHome}})
	t.Cleanup(func() { adapter.Reset(old) })

	l := store.Default()
	if err := l.Init(); err != nil {
		t.Fatal(err)
	}
	return l, claudeHome
}

// installClaudeStub puts a fake `claude` binary on PATH so detection
// reports it installed with a known version.
func installClaudeStub(t *testing.T) {
	t.Helper()
	bin := t.TempDir()
	script := "#!/bin/sh\necho 9.9.9-test\n"
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
}

// answer scripts the ask() prompts a step will make, in order.
func answer(t *testing.T, lines ...string) {
	t.Helper()
	old := stdin
	stdin = bufio.NewScanner(strings.NewReader(strings.Join(lines, "\n") + "\n"))
	t.Cleanup(func() { stdin = old })
}

// disarmSelfExec points os.Args[0] and executable at /usr/bin/false so a
// mis-scripted bootstrap answer can't re-exec the test binary (which
// fork-bombs: the child runs the whole test suite, which bootstraps again, ...).
func disarmSelfExec(t *testing.T) {
	t.Helper()
	old, oldExe := os.Args[0], executable
	os.Args[0] = "/usr/bin/false"
	executable = func() (string, error) { return "/usr/bin/false", nil }
	t.Cleanup(func() { os.Args[0], executable = old, oldExe })
}

// stepBootstrap runs executable(), so tests must disarm that as well as os.Args[0].
func TestDisarmSelfExecCoversTheExecutableLookup(t *testing.T) {
	disarmSelfExec(t)
	if self, err := executable(); err != nil || self != "/usr/bin/false" {
		t.Fatalf("executable() = %q, %v — a scripted sync would re-run the test binary", self, err)
	}
}

func TestAsk(t *testing.T) {
	for _, tc := range []struct {
		input string
		def   bool
		want  bool
	}{
		{"y", false, true},
		{"YES", false, true},
		{"n", true, false},
		{"", true, true}, // empty line takes the default
		{"", false, false},
		{"maybe", true, false}, // anything not yes-shaped is a no
	} {
		answer(t, tc.input)
		if got := ask("? ", tc.def); got != tc.want {
			t.Errorf("ask(%q, def=%v) = %v, want %v", tc.input, tc.def, got, tc.want)
		}
	}
}

// `swrm wizard </dev/null` has nobody to answer: syncing every vendor config
// and editing the shell rc on a Yes default nobody typed is not setup.
func TestAskEOFMeansNo(t *testing.T) {
	old := stdin
	stdin = bufio.NewScanner(strings.NewReader(""))
	t.Cleanup(func() { stdin = old })
	if ask("? ", true) || ask("? ", false) {
		t.Error("end of input must answer no, whatever the default")
	}
}

func TestRunWithNoInputWritesNothing(t *testing.T) {
	l, claudeHome := newHome(t)
	installClaudeStub(t)
	disarmSelfExec(t)
	t.Setenv("SHELL", "/bin/zsh")
	old := stdin
	stdin = bufio.NewScanner(strings.NewReader(""))
	t.Cleanup(func() { stdin = old })
	skill := filepath.Join(claudeHome, "skills", "my-skill")
	if err := os.MkdirAll(skill, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skill, "SKILL.md"), []byte("---\nname: my-skill\n---\nbody"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Run(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	home, _ := os.UserHomeDir()
	for _, p := range []string{l.HookPolicyPath(), filepath.Join(l.SkillsDir(), "my-skill"), filepath.Join(home, ".zshrc")} {
		if _, err := os.Stat(p); err == nil {
			t.Errorf("a wizard with no input wrote %s", p)
		}
	}
}

// One shared scanner must survive across questions: a "y" then "n" script
// answers two consecutive asks correctly instead of the second seeing EOF.
func TestAskSequentialAnswers(t *testing.T) {
	answer(t, "y", "n")
	if !ask("first? ", false) {
		t.Fatal("first answer lost")
	}
	if ask("second? ", true) {
		t.Fatal("second answer swallowed by the first read — buffered-ahead scanner regression")
	}
}

func TestRunUnknownStep(t *testing.T) {
	newHome(t)
	if err := Run(context.Background(), "no-such-step"); err == nil {
		t.Fatal("unknown step must error, not silently no-op")
	}
}

func TestRunSingleStepDetect(t *testing.T) {
	newHome(t)
	installClaudeStub(t)
	if err := Run(context.Background(), "detect"); err != nil {
		t.Fatal(err)
	}
}

// stepImport copies skills out of the CLI's dir into the canonical store.
func TestStepImportAdoptsCLISkills(t *testing.T) {
	l, claudeHome := newHome(t)
	installClaudeStub(t)
	skill := filepath.Join(claudeHome, "skills", "my-skill")
	if err := os.MkdirAll(skill, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skill, "SKILL.md"), []byte("---\nname: my-skill\n---\nbody"), 0o644); err != nil {
		t.Fatal(err)
	}

	answer(t, "y")
	if err := stepImport(context.Background(), l); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(l.SkillsDir(), "my-skill", "SKILL.md")); err != nil {
		t.Fatalf("skill not imported into the store: %v", err)
	}
}

func TestStepImportDeclined(t *testing.T) {
	l, claudeHome := newHome(t)
	installClaudeStub(t)
	skill := filepath.Join(claudeHome, "skills", "my-skill")
	if err := os.MkdirAll(skill, 0o755); err != nil {
		t.Fatal(err)
	}

	answer(t, "n")
	if err := stepImport(context.Background(), l); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(l.SkillsDir(), "my-skill")); err == nil {
		t.Fatal("declined import still copied the skill")
	}
}

func TestStepBootstrapWritesPolicyOnce(t *testing.T) {
	l, _ := newHome(t)
	disarmSelfExec(t)

	answer(t, "y", "n") // yes to the policy, no to running sync
	if err := stepBootstrap(context.Background(), l); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(l.HookPolicyPath())
	if err != nil {
		t.Fatalf("policy not written: %v", err)
	}
	if !strings.Contains(string(data), "catastrophic-fs") {
		t.Errorf("policy missing the deny list: %q", data)
	}

	pol, err := hooks.Load(l.HookPolicyPath())
	if err != nil {
		t.Fatalf("starter policy does not load: %v", err)
	}
	for cmd, want := range map[string]hooks.Decision{
		"rm -rf ~": hooks.Deny, "rm -fr /": hooks.Deny, "rm -rf $HOME": hooks.Deny, "sudo rm -rf /": hooks.Deny,
		"rm -fr ~": hooks.Deny, "rm -fr $HOME": hooks.Deny, "rm -fr build": hooks.Allow,
		"mkfs.ext4 /dev/sdb1": hooks.Deny, "sudo mkfs -t ext4 /dev/sdb1": hooks.Deny, "/sbin/mkfs.ext4 /dev/sdb1": hooks.Deny,
		"grep mkfs notes.txt": hooks.Allow, "man mkfs.ext4": hooks.Allow,
		"git push -f": hooks.Ask, "git push origin main --force": hooks.Ask, "git push origin main -f": hooks.Ask, "git push origin main": hooks.Allow,
	} {
		if v := pol.Evaluate("claude", cmd); v.Decision != want {
			t.Errorf("starter policy judges %q as %q, want %q", cmd, v.Decision, want)
		}
	}

	// A second run must not clobber an edited policy.
	if err := os.WriteFile(l.HookPolicyPath(), []byte("edited"), 0o644); err != nil {
		t.Fatal(err)
	}
	answer(t, "n") // only the sync question remains
	if err := stepBootstrap(context.Background(), l); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(l.HookPolicyPath()); string(data) != "edited" {
		t.Errorf("existing policy overwritten: %q", data)
	}
}

// A bare os.Args[0] resolves through PATH, possibly to another binary.
func TestStepBootstrapSyncRunsTheRunningBinary(t *testing.T) {
	l, _ := newHome(t)
	disarmSelfExec(t)
	dir := t.TempDir()
	marker := filepath.Join(dir, "ran")
	self := filepath.Join(dir, "swrm")
	if err := os.WriteFile(self, []byte("#!/bin/sh\n[ \"$1\" = sync ] && touch "+marker+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	old := executable
	executable = func() (string, error) { return self, nil }
	t.Cleanup(func() { executable = old })

	answer(t, "n", "y")
	if err := stepBootstrap(context.Background(), l); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Errorf("sync did not run the running binary: %v", err)
	}
}

func TestStepBootstrapDeclinedWritesNothing(t *testing.T) {
	l, _ := newHome(t)
	disarmSelfExec(t)
	answer(t, "n", "n")
	if err := stepBootstrap(context.Background(), l); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(l.HookPolicyPath()); err == nil {
		t.Fatal("declined bootstrap still wrote a policy")
	}
}

// The install step must never run a vendor command without a yes.
func TestStepInstallDeclinedRunsNothing(t *testing.T) {
	l, _ := newHome(t)
	t.Setenv("PATH", t.TempDir()) // claude not installed → one prompt
	answer(t, "n")
	if err := stepInstall(context.Background(), l); err != nil {
		t.Fatal(err)
	}
}

func TestStepInstallSkipsInstalledCLIs(t *testing.T) {
	l, _ := newHome(t)
	installClaudeStub(t)
	old := stdin
	stdin = bufio.NewScanner(strings.NewReader(""))
	t.Cleanup(func() { stdin = old })
	// Installed CLI → no prompt, no exec; an unexpected prompt would hit
	// EOF and take its [y/N] default into a skip, so completing is the
	// assertion.
	if err := stepInstall(context.Background(), l); err != nil {
		t.Fatal(err)
	}
}

func TestStepAuthDeclined(t *testing.T) {
	l, _ := newHome(t)
	installClaudeStub(t)
	answer(t, "n")
	if err := stepAuth(context.Background(), l); err != nil {
		t.Fatal(err)
	}
}

func TestStepDoctorReportsOnFreshHome(t *testing.T) {
	l, _ := newHome(t)
	installClaudeStub(t)
	if err := stepDoctor(context.Background(), l); err != nil {
		t.Fatal(err)
	}
}

// The skill import must hold the store lock, or a concurrent sync can overwrite it.
func TestStepImportWaitsForTheStoreLock(t *testing.T) {
	l, _ := newHome(t)
	prev := stdin
	stdin = bufio.NewScanner(strings.NewReader("y\n"))
	t.Cleanup(func() { stdin = prev })
	held, release := make(chan struct{}), make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = l.Locked(context.Background(), func() error {
			close(held)
			<-release
			return nil
		})
	}()
	<-held
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	err := stepImport(ctx, l)
	close(release)
	<-done
	if err == nil {
		t.Fatal("skill import ran while another process held the store lock")
	}
}

func TestStarterPolicySpellingsOfRootAndBuildFolders(t *testing.T) {
	p := &hooks.Policy{}
	for _, r := range starterPolicyRules {
		if err := p.Add(r); err != nil {
			t.Fatal(err)
		}
	}
	for cmd, want := range map[string]hooks.Decision{
		"rm -rf /": hooks.Deny, "rm -rf /*": hooks.Deny, "rm -fr /": hooks.Deny, "rm -Rf /": hooks.Deny, "rm -r -f /": hooks.Deny,
		"rm -f -r /": hooks.Deny, "rm -rf -- /": hooks.Deny, "rm --recursive --force /": hooks.Deny, "rm -rf / --no-preserve-root": hooks.Deny,
		"rm -rf ~": hooks.Deny, "rm -rf ~/": hooks.Deny, "rm -rf ~/*": hooks.Deny, "rm -rf $HOME": hooks.Deny, "rm -rf $HOME/": hooks.Deny,
		"rm -rf ${HOME}": hooks.Deny, `rm -rf "$HOME"`: hooks.Deny, "sudo rm -rf /": hooks.Deny, "rm -rf build /": hooks.Deny,
		"cd x && rm -rf ~": hooks.Deny, "/bin/rm -rf /": hooks.Deny,
		"rm -rf /tmp/build": hooks.Allow, "rm -rf ~/app/dist": hooks.Allow, "rm -rf $HOME/.cache/x": hooks.Allow, "rm -rf ./*": hooks.Allow,
		"rm -rf build": hooks.Allow, "rm -rf node_modules .dart_tool": hooks.Allow, "rm -rf ./build /tmp/x": hooks.Allow, "rm -f /": hooks.Allow,
		"rm notes ~/x": hooks.Allow, "rm -rf /var/tmp/a ~/b": hooks.Allow, "rm -rf ../dist": hooks.Allow,
		"dd of=/dev/sda if=x": hooks.Deny, "dd if=x of=/dev/disk4 bs=1m": hooks.Deny, "dd if=/dev/zero of=./t.img": hooks.Allow,
		"git push origin +main": hooks.Ask, "git push --force-with-lease": hooks.Allow, "git push origin main --force": hooks.Ask,
	} {
		if v := p.Evaluate("claude", cmd); v.Decision != want {
			t.Errorf("claude: %q is %s, want %s", cmd, v.Decision, want)
		}
	}
	for cmd, want := range map[string]hooks.Decision{
		"rm -rf /": hooks.Deny, "rm -rf ~": hooks.Deny, "rm -rf $HOME": hooks.Deny, "rm -rf /tmp/build": hooks.Allow,
		"dd of=/dev/sda if=x": hooks.Deny, "git push origin +main": hooks.Ask, "dd if=/dev/zero of=./t.img": hooks.Allow,
	} {
		if v := p.ExplainFor("opencode", adapter.HooksPermissionMap, cmd).Verdict; v.Decision != want {
			t.Errorf("opencode: %q is %s, want %s", cmd, v.Decision, want)
		}
	}
}

// A CLI whose --version hangs must not hang the wizard's detect or install step.
func TestDetectAndInstallGiveUpOnAHangingCLI(t *testing.T) {
	l, _ := newHome(t)
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\nexec sleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":/bin:/usr/bin")
	t.Setenv("SWRM_NO_DETECT_CACHE", "1")
	old := detectTimeout
	detectTimeout = 200 * time.Millisecond
	t.Cleanup(func() { detectTimeout = old })
	answer(t, "n")
	for name, step := range map[string]func(context.Context, store.Layout) error{"detect": stepDetect, "install": stepInstall} {
		start := time.Now()
		if err := step(context.Background(), l); err != nil {
			t.Fatal(err)
		}
		if took := time.Since(start); took > 5*time.Second {
			t.Errorf("%s waited %s on a hanging --version", name, took)
		}
	}
}

// OpenCode's permission map cannot carry a regex, so regex rules are skipped there and their globs apply.
func TestStarterPolicyRegexRulesLeaveOpenCodeToItsGlobs(t *testing.T) {
	p := &hooks.Policy{}
	for _, r := range starterPolicyRules {
		if err := p.Add(r); err != nil {
			t.Fatal(err)
		}
	}
	if _, skipped := p.PermissionEntries("opencode"); len(skipped) > 0 {
		t.Errorf("opencode is told %v are not enforced", skipped)
	}
	for _, cli := range []string{"codex", "antigravity"} {
		if v := p.Evaluate(cli, "rm -rf ~/"); v.Decision != hooks.Deny {
			t.Errorf("%s: rm -rf ~/ is %s", cli, v.Decision)
		}
	}
}

// captureStdout returns what fn printed.
func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = w
	done := make(chan string)
	go func() {
		data, _ := io.ReadAll(r)
		done <- string(data)
	}()
	defer func() { os.Stdout = old }()
	fn()
	_ = w.Close()
	return <-done
}

// The sync question has to say that sync is two-way and pushes the rules file,
// and offer the dry run before the answer, not after it.
func TestStepBootstrapExplainsSyncBeforeAsking(t *testing.T) {
	l, _ := newHome(t)
	disarmSelfExec(t)
	answer(t, "n", "n")
	out := captureStdout(t, func() {
		if err := stepBootstrap(context.Background(), l); err != nil {
			t.Error(err)
		}
	})
	hint, question := strings.Index(out, "swrm sync --dry-run"), strings.Index(out, "run `swrm sync` now?")
	if hint < 0 || question < 0 || hint > question {
		t.Errorf("the dry-run hint must come before the question:\n%s", out)
	}
	for _, want := range []string{"two-way", "CLAUDE.md"} {
		if !strings.Contains(out, want) {
			t.Errorf("sync prompt does not say %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "materialize") {
		t.Errorf("sync prompt uses jargon:\n%s", out)
	}
}

// codexOnlyHome registers claude (not installed) and codex (installed, with an
// AGENTS.md), and makes the sync the wizard runs succeed without doing anything.
func codexOnlyHome(t *testing.T) (store.Layout, string) {
	t.Helper()
	l, claudeHome := newHome(t)
	home := filepath.Dir(claudeHome)
	codexHome := filepath.Join(home, ".codex")
	if err := os.MkdirAll(codexHome, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(codexHome, "AGENTS.md"), []byte("# my rules\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	adapter.Reset([]adapter.Adapter{&claude.Adapter{Home: claudeHome}, &codex.Adapter{Home: codexHome}})
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte("#!/bin/sh\necho codex-cli 9.9.9\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	t.Setenv("SWRM_NO_DETECT_CACHE", "1")
	disarmSelfExec(t)
	executable = func() (string, error) { return "/usr/bin/true", nil }
	return l, codexHome
}

// A user whose rules live only in AGENTS.md needs that file as the rules primary, or other CLIs never get them.
func TestStepBootstrapMakesTheInstalledRulesFileThePrimary(t *testing.T) {
	l, codexHome := codexOnlyHome(t)
	answer(t, "n", "y")
	out := captureStdout(t, func() {
		if err := stepBootstrap(context.Background(), l); err != nil {
			t.Error(err)
		}
	})
	m, err := store.LoadManifest(l.ManifestPath())
	if err != nil {
		t.Fatal(err)
	}
	if m.Rules.Primary != "codex" {
		t.Fatalf("[rules] primary = %q, want codex", m.Rules.Primary)
	}
	for _, want := range []string{filepath.Join(codexHome, "AGENTS.md"), `primary = "codex"`} {
		if !strings.Contains(out, want) {
			t.Errorf("the wizard did not say %q:\n%s", want, out)
		}
	}
}

// Declining the sync is declining the opt-in: no manifest is written.
func TestStepBootstrapDeclinedSyncWritesNoManifest(t *testing.T) {
	l, _ := codexOnlyHome(t)
	answer(t, "n", "n")
	if err := stepBootstrap(context.Background(), l); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(l.ManifestPath()); err == nil {
		t.Fatal("a declined sync still wrote the manifest, which turns on sync at launch")
	}
}

// Claude with its own CLAUDE.md stays the default; nothing is written for it.
func TestStepBootstrapKeepsClaudeWhenItHasRules(t *testing.T) {
	l, claudeHome := newHome(t)
	installClaudeStub(t)
	t.Setenv("SWRM_NO_DETECT_CACHE", "1")
	if err := os.WriteFile(filepath.Join(claudeHome, "CLAUDE.md"), []byte("# rules\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	disarmSelfExec(t)
	executable = func() (string, error) { return "/usr/bin/true", nil }
	answer(t, "n", "y")
	if err := stepBootstrap(context.Background(), l); err != nil {
		t.Fatal(err)
	}
	if m, err := store.LoadManifest(l.ManifestPath()); err != nil || m.Rules.Primary != "" {
		t.Fatalf("[rules] primary = %q, %v — claude is the default", m.Rules.Primary, err)
	}
}
