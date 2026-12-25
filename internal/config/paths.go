// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

// Package config resolves swrm's own directories (XDG-respecting).
package config

import (
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
)

// UserHomeEnv carries the real home into an antigravity profile session, whose HOME is the profile.
const UserHomeEnv = "SWRM_USER_HOME"

// UserHome is the user's real home, also inside a profile session that fakes HOME.
func UserHome() (string, error) {
	if h := os.Getenv(UserHomeEnv); filepath.IsAbs(h) {
		return filepath.Clean(h), nil
	}
	home, err := os.UserHomeDir()
	if err == nil {
		if real, ok := legacyProfileHome(home); ok {
			return real, nil
		}
	}
	return home, err
}

var accountHome = func() (string, error) {
	u, err := user.Current()
	if err != nil {
		return "", err
	}
	return u.HomeDir, nil
}

// legacyProfileHome finds the real home for a profile session from before UserHomeEnv; only a store inside it counts.
func legacyProfileHome(home string) (string, bool) {
	store := os.Getenv("SWRM_HOME")
	if store == "" || !within(home, filepath.Join(store, "accounts")) {
		return "", false
	}
	real, err := accountHome()
	if err != nil || !filepath.IsAbs(real) || !within(store, real) {
		return "", false
	}
	return filepath.Clean(real), true
}

func within(path, dir string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && filepath.IsLocal(rel)
}

func Home() string {
	if x := os.Getenv("SWRM_HOME"); x != "" {
		return x
	}
	if x := os.Getenv("XDG_CONFIG_HOME"); filepath.IsAbs(x) { // the XDG spec says relative values are invalid
		return filepath.Join(x, "swrm")
	}
	home, err := UserHome()
	if err != nil {
		// No home: a fixed absolute location, never one relative to the cwd.
		return filepath.Join(os.TempDir(), "swrm-config")
	}
	return filepath.Join(home, ".config", "swrm")
}

func CacheDir() string {
	return filepath.Join(Home(), "cache")
}

// WriteFileAtomic writes data to a uniquely named temp file beside path and
// renames it into place, so a reader never sees a half-written file and two
// writers (the TUI and a CLI run) never share one temp name. A symlinked path
// is written through (renaming over the link would replace it), a dangling one
// is refused, and an existing file never ends up with looser permissions.
func WriteFileAtomic(path string, data []byte, perm os.FileMode) error {
	return WriteFileAtomicIf(path, data, perm, nil)
}

// WriteFileAtomicIf calls check right before the rename; its error leaves path untouched.
func WriteFileAtomicIf(path string, data []byte, perm os.FileMode, check func() error) error {
	if st, err := os.Lstat(path); err == nil && st.Mode()&os.ModeSymlink != 0 {
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil {
			return fmt.Errorf("%s is a symlink whose target is unavailable: %w", path, err)
		}
		path = resolved
	}
	if st, err := os.Stat(path); err == nil {
		perm &= st.Mode().Perm()
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".swrm-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), perm); err != nil {
		return err
	}
	if check != nil {
		if err := check(); err != nil {
			return err
		}
	}
	return os.Rename(tmp.Name(), path)
}

func SessionCachePath() string {
	return filepath.Join(CacheDir(), "sessions.json")
}

var executable = os.Executable

// tempRoots is a var so tests can keep their fixtures there.
var tempRoots = []string{"/tmp", "/private/tmp"}

// runnerCache matches where npx, pnpm dlx, uvx and pipx run keep a one-off install, which they prune.
var runnerCache = regexp.MustCompile(`/(_npx|pnpm/dlx(-[^/]*)?|(archive|builds|environments)-v\d+|(\.cache|Caches)/pipx|pipx/\.cache)/`)

// IsTempPath reports whether p lives under a temp directory, the go build cache or a one-off runner's cache.
func IsTempPath(p string) bool {
	if strings.Contains(p, "go-build") || runnerCache.MatchString(filepath.ToSlash(p)) {
		return true
	}
	roots := append(slices.Clone(tempRoots), os.TempDir())
	if r, err := filepath.EvalSymlinks(os.TempDir()); err == nil {
		roots = append(roots, r)
	}
	for _, r := range roots {
		r = filepath.Clean(r)
		if p == r || strings.HasPrefix(p, r+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// InNodeModules reports a file an npm-style install may move on an update or drop with its project.
func InNodeModules(p string) bool {
	return strings.Contains(filepath.ToSlash(p), "/node_modules/")
}

// swrmOnPath is the first swrm on PATH that outlives this run, or "".
func swrmOnPath() string {
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		p := filepath.Join(dir, "swrm")
		if !filepath.IsAbs(p) || IsTempPath(p) || InNodeModules(p) {
			continue
		}
		if _, err := exec.LookPath(p); err == nil {
			return p
		}
	}
	return ""
}

// InstalledSwrm is SwrmBinary for a sync nobody asked for: the swrm on PATH
// wins, so running another build never moves every CLI's guard hook to it.
func InstalledSwrm() string {
	if os.Getenv("SWRM_BIN") == "" {
		if p := swrmOnPath(); p != "" {
			return p
		}
	}
	return SwrmBinary()
}

// SwrmBinary resolves the stable swrm executable path that hook entries invoke.
// The running binary wins (so a Homebrew install is never pinned to a stale
// ~/.local/bin copy), under its PATH name when that is the same file or an npm
// launcher for it, unless it is an ephemeral go-run, npx or temp build; then
// the installed copy, PATH, and finally the bare name.
func SwrmBinary() string {
	if bin := os.Getenv("SWRM_BIN"); bin != "" {
		return bin
	}
	onPath := swrmOnPath()
	if exe, err := executable(); err == nil && filepath.Base(exe) == "swrm" {
		resolved := exe
		if r, err := filepath.EvalSymlinks(exe); err == nil {
			resolved = r
		}
		switch {
		case IsTempPath(resolved) || IsTempPath(exe):
		case InNodeModules(resolved):
			if onPath != "" {
				return onPath
			}
		case onPath != "" && sameFile(onPath, exe):
			// Linux resolves os.Executable to the Cellar target, which an upgrade deletes; the brew link on PATH survives.
			return onPath
		default:
			return exe
		}
	}
	if home, err := UserHome(); err == nil {
		candidate := filepath.Join(home, ".local", "bin", "swrm")
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}
	if onPath != "" {
		return onPath
	}
	return "swrm"
}

func sameFile(a, b string) bool {
	sa, err := os.Stat(a)
	if err != nil {
		return false
	}
	sb, err := os.Stat(b)
	return err == nil && os.SameFile(sa, sb)
}

// CaseInsensitiveFS is true where paths differ only by case on the same
// directory (macOS APFS defaults), so ~/Projects/x and ~/projects/x are one.
var CaseInsensitiveFS = runtime.GOOS == "darwin"

// PathKey is p as the file system compares it.
func PathKey(p string) string {
	if CaseInsensitiveFS {
		return strings.ToLower(p)
	}
	return p
}

// RealPathKey is PathKey over the path with symlinks resolved, or cleaned when
// it no longer exists. It touches the disk: never call it from Update or View.
func RealPathKey(p string) string {
	if real, err := filepath.EvalSymlinks(p); err == nil {
		p = real
	}
	return PathKey(filepath.Clean(p))
}
