// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package variant

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"time"

	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/process"
)

// AgyShared is the global agy config every profile HOME links to, so each
// account has the same rules, skills, agents, MCP servers and guard hooks.
// The paths are antigravity.ConfigTargets' relative to HOME, plus agy's own
// GEMINI.md; a test keeps them in step.
var AgyShared = []string{
	".gemini/AGENTS.md",
	".gemini/GEMINI.md",
	".gemini/config/skills",
	".gemini/config/agents",
	".gemini/config/hooks.json",
	".gemini/config/mcp_config.json",
	".gemini/config/memory-global",
}

// ensureProfileDotfiles links what a profile HOME shares with the real one.
// A path the profile already has is its own and is left alone.
func ensureProfileDotfiles(profileHome string) error {
	realHome, err := config.UserHome()
	if err != nil || realHome == "" || realHome == profileHome {
		return nil
	}
	_ = os.MkdirAll(filepath.Join(profileHome, ".gemini", "config"), 0o700)
	dotfiles := append([]string{".gitconfig", ".ssh", ".zshrc", ".bashrc", ".claude"}, AgyShared...)
	for _, name := range dotfiles {
		src := filepath.Join(realHome, name)
		dst := filepath.Join(profileHome, name)
		if _, err := os.Lstat(src); err == nil {
			if _, err := os.Lstat(dst); os.IsNotExist(err) {
				_ = os.Symlink(src, dst)
			}
		}
	}
	if runtime.GOOS == "darwin" {
		if err := ensureProfileKeychain(profileHome, realHome); err != nil {
			return err
		}
	}
	_ = os.MkdirAll(filepath.Join(profileHome, ".config"), 0o755)
	for _, name := range []string{"gh", "git"} {
		src := filepath.Join(realHome, ".config", name)
		dst := filepath.Join(profileHome, ".config", name)
		if _, err := os.Lstat(src); err == nil {
			if _, err := os.Lstat(dst); os.IsNotExist(err) {
				_ = os.Symlink(src, dst)
			}
		}
	}
	return nil
}

// ensureProfileKeychain gives a profile a default keychain of its own: agy keeps
// its login in the default keychain (service "gemini", account "antigravity"), so
// a profile sharing the user's keychain shares the account. The user's login
// keychain (gh, git, docker credentials) is searched after it only once the
// profile holds an agy login, because a lookup would otherwise fall through to
// the global account.
func ensureProfileKeychain(profileHome, realHome string) error {
	dir := filepath.Join(profileHome, "Library", "Keychains")
	realDir := filepath.Join(realHome, "Library", "Keychains")
	if target, err := os.Readlink(dir); err == nil && filepath.Clean(target) == realDir {
		if err := os.Remove(dir); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(profileHome, "Library", "Preferences"), 0o755); err != nil {
		return err
	}
	security := func(args ...string) error {
		ctx, cancel := context.WithTimeout(context.Background(), keychainTimeout)
		defer cancel()
		return profileSecurityCommand(ctx, profileHome, args...).Run()
	}
	// Not login.keychain-db: securityd will not unlock a keychain of that name
	// with an empty password.
	kc := filepath.Join(dir, "swrm.keychain-db")
	if _, err := os.Stat(kc); os.IsNotExist(err) {
		if err := security("create-keychain", "-p", "", kc); err != nil {
			return err
		}
	}
	// Every time: no timeout or lock-on-sleep, or agy hits a locked keychain mid-session.
	if err := security("set-keychain-settings", kc); err != nil {
		return err
	}
	if err := security("unlock-keychain", "-p", "", kc); err != nil {
		return err
	}
	if err := security("default-keychain", "-d", "user", "-s", kc); err != nil {
		return err
	}
	search := []string{"list-keychains", "-d", "user", "-s", kc}
	realKC := filepath.Join(realDir, "login.keychain-db")
	if _, err := os.Stat(realKC); err == nil && security("find-generic-password", "-s", "gemini", "-a", "antigravity", kc) == nil {
		search = append(search, realKC)
	}
	return security(search...)
}

// profileSecurityCommand runs macOS `security` against a profile HOME's keychains.
func profileSecurityCommand(ctx context.Context, profileHome string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "security", args...)
	cmd.Env = process.MergeEnv(os.Environ(), []string{"HOME=" + profileHome})
	return cmd
}

var antigravitySyncFiles = []string{
	"oauth_creds.json",
	"google_accounts.json",
	"installation_id",
	"user_id",
	"state.json",
	"projects.json",
}

func antigravityBackupDir() string {
	return filepath.Join(config.Home(), "state", "backups", "antigravity-gemini")
}

const antigravityManifest = "manifest.json"

// SyncAntigravityToGlobal makes ~/.gemini's credential files match a profile's:
// files the profile lacks are removed so the previous account's login cannot
// linger. The first time, the global files are backed up (with a manifest of
// which existed) so switching back to standard restores the pre-swrm login.
func SyncAntigravityToGlobal(profileHome string) error {
	realHome, err := config.UserHome()
	if err != nil || realHome == "" || realHome == profileHome {
		return nil
	}
	dstDir := filepath.Join(realHome, ".gemini")
	if err := os.MkdirAll(dstDir, 0o700); err != nil {
		return err
	}
	backup := antigravityBackupDir()
	if !antigravityBackedUp(backup) {
		if err := backupAntigravityFiles(dstDir, backup); err != nil {
			return err
		}
	}
	return mirrorAntigravityFiles(filepath.Join(profileHome, ".gemini"), dstDir)
}

// RestoreAntigravityGlobal puts ~/.gemini back as it was before the first
// SyncAntigravityToGlobal. Without a backup there is nothing to undo.
func RestoreAntigravityGlobal() error {
	backup := antigravityBackupDir()
	if !antigravityBackedUp(backup) {
		if holdsAntigravityFiles(backup) {
			return fmt.Errorf("the ~/.gemini backup in %s has no readable manifest, so it may be incomplete — copy its files back yourself, then remove it", backup)
		}
		return nil
	}
	realHome, err := config.UserHome()
	if err != nil || realHome == "" {
		return nil
	}
	if err := mirrorAntigravityFiles(backup, filepath.Join(realHome, ".gemini")); err != nil {
		return err
	}
	return os.RemoveAll(backup)
}

// antigravityBackedUp reports a finished backup: its manifest, written last,
// is there and parses.
func antigravityBackedUp(backup string) bool {
	var present []string
	data, err := os.ReadFile(filepath.Join(backup, antigravityManifest))
	return err == nil && json.Unmarshal(data, &present) == nil
}

func holdsAntigravityFiles(dir string) bool {
	return slices.ContainsFunc(antigravitySyncFiles, func(file string) bool {
		_, err := os.Stat(filepath.Join(dir, file))
		return err == nil
	})
}

// backupAntigravityFiles builds the backup beside its place and renames it in whole.
// A backup without a manifest is half-made or from an older swrm; it may hold the only copy of the login, so it must never be deleted.
func backupAntigravityFiles(srcDir, backup string) error {
	tmp := backup + ".partial"
	if err := os.RemoveAll(tmp); err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	if _, err := copyAntigravityFiles(srcDir, tmp); err != nil {
		return err
	}
	existed := []string{}
	for _, file := range antigravitySyncFiles {
		if _, err := os.Stat(filepath.Join(srcDir, file)); err == nil {
			existed = append(existed, file)
		}
	}
	data, err := json.Marshal(existed)
	if err != nil {
		return err
	}
	if err := config.WriteFileAtomic(filepath.Join(tmp, antigravityManifest), data, 0o600); err != nil {
		return err
	}
	if holdsAntigravityFiles(backup) {
		aside := fmt.Sprintf("%s.no-manifest-%s", backup, time.Now().Format("20060102-150405.000"))
		if err := os.Rename(backup, aside); err != nil {
			return err
		}
	} else if err := os.RemoveAll(backup); err != nil {
		return err
	}
	return os.Rename(tmp, backup)
}

// mirrorAntigravityFiles copies srcDir's managed files into dstDir and removes
// managed files srcDir lacks. A manifest in srcDir (a backup) lists the files
// that count as present. Nothing outside antigravitySyncFiles is touched.
func mirrorAntigravityFiles(srcDir, dstDir string) error {
	present := antigravitySyncFiles
	if data, err := os.ReadFile(filepath.Join(srcDir, antigravityManifest)); err == nil {
		if err := json.Unmarshal(data, &present); err != nil {
			return fmt.Errorf("antigravity backup manifest: %w", err)
		}
	}
	if _, err := copyAntigravityFiles(srcDir, dstDir); err != nil {
		return err
	}
	for _, file := range antigravitySyncFiles {
		if _, err := os.Stat(filepath.Join(srcDir, file)); err == nil && slices.Contains(present, file) {
			continue
		}
		if err := os.Remove(filepath.Join(dstDir, file)); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

// ImportAntigravityGlobal copies the current global ~/.gemini credentials into
// a profile home and names the files it copied.
func ImportAntigravityGlobal(profileHome string) ([]string, error) {
	realHome, err := config.UserHome()
	if err != nil || realHome == "" || profileHome == "" {
		return nil, nil
	}
	return copyAntigravityFiles(filepath.Join(realHome, ".gemini"), filepath.Join(profileHome, ".gemini"))
}

func copyAntigravityFiles(srcDir, dstDir string) (copied []string, err error) {
	if err := os.MkdirAll(dstDir, 0o700); err != nil {
		return nil, err
	}
	for _, file := range antigravitySyncFiles {
		data, err := os.ReadFile(filepath.Join(srcDir, file))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return copied, err
		}
		if err := config.WriteFileAtomic(filepath.Join(dstDir, file), data, 0o600); err != nil {
			return copied, err
		}
		copied = append(copied, file)
	}
	return copied, nil
}
