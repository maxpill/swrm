// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package install

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/store"
)

// DefaultAliasName is the short name suggested everywhere — one keystroke,
// free on a stock macOS/Linux shell (no builtin, no coreutils binary).
const DefaultAliasName = "s"

// shellMarkers delimit the alias inside a shell rc swrm does not own.
var shellMarkers = store.Markers{
	Start: "# swrm:managed:start — alias, edit via `swrm alias`",
	End:   "# swrm:managed:end",
}

// Shell is the user's shell and the rc file an interactive session reads.
type Shell struct {
	Name string
	RC   string
}

// DetectShell resolves $SHELL to the rc file the alias belongs in.
func DetectShell() (Shell, error) {
	home, err := config.UserHome()
	if err != nil {
		return Shell{}, err
	}
	name := filepath.Base(os.Getenv("SHELL"))
	switch name {
	case "zsh":
		dir := home
		if z := os.Getenv("ZDOTDIR"); filepath.IsAbs(z) {
			dir = z
		}
		return Shell{Name: "zsh", RC: filepath.Join(dir, ".zshrc")}, nil
	case "bash":
		// Interactive bash reads .bashrc, but macOS login shells read only
		// .bash_profile. Follow whichever the user already keeps.
		rc := filepath.Join(home, ".bashrc")
		if _, err := os.Stat(rc); err != nil {
			if profile := filepath.Join(home, ".bash_profile"); fileExists(profile) {
				rc = profile
			}
		}
		return Shell{Name: "bash", RC: rc}, nil
	case "fish":
		cfg := filepath.Join(home, ".config")
		if x := os.Getenv("XDG_CONFIG_HOME"); filepath.IsAbs(x) {
			cfg = x
		}
		return Shell{Name: "fish", RC: filepath.Join(cfg, "fish", "config.fish")}, nil
	}
	return Shell{}, fmt.Errorf("unsupported shell %q — add `alias %s=swrm` to your rc by hand",
		name, DefaultAliasName)
}

// aliasLine renders the alias in the shell's own syntax.
func (s Shell) aliasLine(name, target string) string {
	if s.Name == "fish" {
		return fmt.Sprintf("alias %s %s", name, shellQuote(target))
	}
	return fmt.Sprintf("alias %s=%s", name, shellQuote(target))
}

// shellQuote single-quotes s: unlike Go's %q, $ and backticks stay literal.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// AliasState is what `swrm alias` reports and acts on.
type AliasState struct {
	Shell     Shell
	Name      string
	Target    string
	Line      string
	Installed bool   // the managed block already carries exactly this alias
	Stale     bool   // a managed block exists but names something else
	Conflict  string // name already means something outside swrm's block
}

// AliasStatus inspects the rc without touching it.
func AliasStatus(name string) (AliasState, error) {
	sh, err := DetectShell()
	if err != nil {
		return AliasState{}, err
	}
	if name == "" {
		name = DefaultAliasName
	}
	if !aliasNameRe.MatchString(name) {
		return AliasState{}, fmt.Errorf("%q is not a usable alias name (letters, digits, _ and -, not starting with -)", name)
	}
	target := aliasTarget()
	st := AliasState{Shell: sh, Name: name, Target: target, Line: sh.aliasLine(name, target)}

	data, err := os.ReadFile(sh.RC)
	if err != nil && !os.IsNotExist(err) {
		return st, err
	}
	content := string(data)
	if payload, ok := store.ExtractBlock(content, shellMarkers); ok {
		st.Installed = payload == st.Line
		st.Stale = !st.Installed
	}
	st.Conflict = aliasConflict(name, stripBlock(content))
	return st, nil
}

// InstallAlias writes the alias into the rc's managed block. A name that
// already means something else is refused unless force is set — silently
// shadowing an existing command is how a shell stops behaving.
func InstallAlias(name string, force bool) (AliasState, bool, error) {
	st, err := AliasStatus(name)
	if err != nil {
		return st, false, err
	}
	if st.Conflict != "" && !force {
		return st, false, fmt.Errorf("%s — pass --force to shadow it, or pick another name", st.Conflict)
	}
	data, err := os.ReadFile(st.Shell.RC)
	if err != nil && !os.IsNotExist(err) {
		return st, false, err
	}
	updated, changed, err := store.UpsertBlock(string(data), st.Line, shellMarkers)
	if err != nil {
		return st, false, err
	}
	if !changed {
		return st, false, nil
	}
	if err := os.MkdirAll(filepath.Dir(st.Shell.RC), 0o755); err != nil {
		return st, false, err
	}
	if err := backupRC(st.Shell.RC, data); err != nil {
		return st, false, err
	}
	if err := store.WriteFileAtomic(st.Shell.RC, []byte(updated), 0o644); err != nil {
		return st, false, err
	}
	st.Installed, st.Stale = true, false
	return st, true, nil
}

var aliasNameRe = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_-]*$`)

// backupRC keeps a copy of the rc as it was before swrm's first edit; later
// edits leave it alone so the original survives. Nothing to copy when the file
// does not exist yet.
func backupRC(rc string, data []byte) error {
	if len(data) == 0 {
		return nil
	}
	f, err := os.OpenFile(rc+".swrm-bak", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if os.IsExist(err) {
			return nil
		}
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// RemoveAlias drops the managed block, leaving the rest of the rc untouched.
func RemoveAlias(name string) (AliasState, bool, error) {
	st, err := AliasStatus(name)
	if err != nil {
		return st, false, err
	}
	data, err := os.ReadFile(st.Shell.RC)
	if err != nil {
		if os.IsNotExist(err) {
			return st, false, nil
		}
		return st, false, err
	}
	payload, ok := store.ExtractBlock(string(data), shellMarkers)
	if !ok {
		return st, false, nil
	}
	if installed := blockAliasName(payload); name != "" && installed != name {
		return st, false, fmt.Errorf("the swrm-managed alias in %s is `%s`, not `%s`", st.Shell.RC, installed, name)
	}
	if err := backupRC(st.Shell.RC, data); err != nil {
		return st, false, err
	}
	if err := store.WriteFileAtomic(st.Shell.RC, []byte(stripBlock(string(data))), 0o644); err != nil {
		return st, false, err
	}
	st.Installed, st.Stale = false, false
	return st, true, nil
}

// blockAliasName is the name a managed block's alias line defines.
func blockAliasName(payload string) string {
	rest, _ := strings.CutPrefix(strings.TrimSpace(payload), "alias ")
	if end := strings.IndexAny(rest, "= "); end >= 0 {
		return rest[:end]
	}
	return rest
}

// aliasTarget prefers the bare name when PATH already resolves to this very
// binary — the alias then survives swrm moving with its install dir. It falls
// back to the absolute path so the alias works before PATH is fixed.
func aliasTarget() string {
	self := ""
	if exe, err := os.Executable(); err == nil {
		self = exe
		if resolved, err := filepath.EvalSymlinks(exe); err == nil {
			self = resolved
		}
	}
	isTemp := config.IsTempPath(self) || config.InNodeModules(self)

	if p, err := exec.LookPath("swrm"); err == nil {
		if resolved, err := filepath.EvalSymlinks(p); err == nil && (resolved == self || isTemp) {
			return "swrm"
		}
	}
	if isTemp {
		if p, err := exec.LookPath("swrm"); err == nil && p != "" {
			return "swrm"
		}
		return config.SwrmBinary()
	}
	if self == "" {
		return "swrm"
	}
	return self
}

// aliasConflict reports what else the name already means: a real command on
// PATH, or a definition the user wrote in the rc themselves.
func aliasConflict(name, rc string) string {
	if p, err := exec.LookPath(name); err == nil {
		return fmt.Sprintf("`%s` is already a command on your PATH (%s)", name, p)
	}
	prefixes := []string{
		"alias " + name + "=",
		"alias " + name + " ",
		"function " + name + " ",
		"function " + name + "(",
		name + "()",
		name + " ()",
	}
	for i, line := range strings.Split(rc, "\n") {
		trimmed := strings.TrimSpace(line)
		// A hand-written alias that already points at swrm is not a conflict:
		// it means the same thing, and refusing would block the very command
		// that takes ownership of it.
		if strings.Contains(trimmed, "swrm") {
			continue
		}
		for _, p := range prefixes {
			if strings.HasPrefix(trimmed, p) {
				return fmt.Sprintf("`%s` is already defined in your shell config (line %d: %s)",
					name, i+1, trimmed)
			}
		}
	}
	return ""
}

// stripBlock returns content without swrm's managed region.
func stripBlock(content string) string {
	si := strings.Index(content, shellMarkers.Start)
	ei := strings.Index(content, shellMarkers.End)
	if si == -1 || ei == -1 || ei < si {
		return content
	}
	rest := strings.TrimPrefix(content[ei+len(shellMarkers.End):], "\n")
	return strings.TrimRight(content[:si], "\n") + "\n" + rest
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
