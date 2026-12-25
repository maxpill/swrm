// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var skillNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// ValidSkillName reports whether a name is usable as a directory and as the
// name every CLI will see. Lowercase and hyphens: that is the convention the
// Agent Skills standard uses, and the name becomes a path.
func ValidSkillName(name string) bool {
	return name != ".." && skillNameRe.MatchString(name)
}

// SkillDir is where a skill lives in the store.
func (l Layout) SkillDir(name string) string { return filepath.Join(l.SkillsDir(), name) }

// SkillPath is a skill's SKILL.md.
func (l Layout) SkillPath(name string) string { return filepath.Join(l.SkillDir(name), "SKILL.md") }

// CreateSkill writes a new skill with usable frontmatter and returns its path.
// It refuses to overwrite an existing one.
func (l Layout) CreateSkill(name, description string) (string, error) {
	if !ValidSkillName(name) {
		return "", fmt.Errorf("%q is not a usable skill name (lowercase letters, digits, hyphens)", name)
	}
	if err := l.sourceGone("skills"); err != nil {
		return "", err
	}
	dir := l.SkillDir(name)
	if _, err := os.Stat(dir); err == nil {
		return "", fmt.Errorf("skill %q already exists at %s", name, dir)
	}
	if description == "" {
		description = "Describe when this skill should be used — the description is the trigger."
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	body := fmt.Sprintf(`---
name: %s
description: %s
---

# %s

Write the instructions here.
`, name, yamlString(description), name)
	path := l.SkillPath(name)
	if err := writeFileAtomic(path, []byte(body), 0o644); err != nil {
		return "", err
	}
	return path, nil
}

// RemoveSkill moves a skill into the backups directory rather than deleting it.
//
// Nothing in swrm destroys content outside an explicit purge: a skill is
// hand-written work, and the same rule that makes trashing a transcript
// recoverable applies to removing a skill. SyncSkills already unlinks owned
// symlinks for skills that are no longer in the store, so removal propagates on
// the next sync with no extra work.
func (l Layout) RemoveSkill(name string) (string, error) {
	if !ValidSkillName(name) {
		return "", fmt.Errorf("%q is not a skill name", name)
	}
	dir := l.SkillDir(name)
	if _, err := os.Stat(dir); err != nil {
		return "", fmt.Errorf("no skill %q in the store", name)
	}
	if err := l.forgetToggles("skill", name); err != nil {
		return "", err
	}
	return backupAs(l.BackupsDir(), dir, filepath.Join("skills", name), true)
}

// skillFingerprint is the newest mtime and total size of a skill's files in
// the store: cheap, and enough to tell that someone edited it.
func (l Layout) skillFingerprint(name string) string { return l.fingerprintSkill(name, false) }

// skillUnchanged also accepts a fingerprint from before junk files were left out.
func (l Layout) skillUnchanged(name, fingerprint string) bool {
	return fingerprint == l.fingerprintSkill(name, false) || fingerprint == l.fingerprintSkill(name, true)
}

func (l Layout) fingerprintSkill(name string, junk bool) string {
	var newest time.Time
	var size int64
	// WalkDir does not descend into a root that is a symlink.
	root, err := filepath.EvalSymlinks(l.SkillDir(name))
	if err != nil {
		root = l.SkillDir(name)
	}
	_ = filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if !junk && junkFile(d.Name()) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if info, err := d.Info(); err == nil {
			size += info.Size()
			if info.ModTime().After(newest) {
				newest = info.ModTime()
			}
		}
		return nil
	})
	return fmt.Sprintf("%d-%d", newest.UnixNano(), size)
}

// SaveHookPolicy writes the guard policy, refusing anything it would not load.
func (l Layout) SaveHookPolicy(p interface {
	Validate() error
	Encode() ([]byte, error)
}) error {
	if err := p.Validate(); err != nil {
		return err
	}
	if err := l.sourceGone("hooks"); err != nil {
		return err
	}
	data, err := p.Encode()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(l.HookPolicyPath()), 0o755); err != nil {
		return err
	}
	return writeFileAtomic(l.HookPolicyPath(), data, 0o644)
}

// yamlScalar quotes a frontmatter value that plain YAML would misread.
func yamlScalar(v string) string {
	if v == "" || strings.ContainsAny(v, "\n\r\t") || strings.Contains(v, ": ") || strings.Contains(v, " #") ||
		strings.HasSuffix(v, ":") || strings.ContainsAny(v[:1], "!&*-?|>'\"%@`{}[],#") || v != strings.TrimSpace(v) {
		b, _ := json.Marshal(v)
		return string(b)
	}
	return v
}

// yamlString is yamlScalar for a value that must stay a string (a name, a
// description): one YAML would read as null, a bool or a number is quoted.
func yamlString(v string) string {
	if yamlNonString(v) {
		b, _ := json.Marshal(v)
		return string(b)
	}
	return yamlScalar(v)
}

func yamlNonString(v string) bool {
	switch strings.ToLower(v) {
	case "null", "~", "true", "false", "yes", "no", "on", "off", "y", "n", ".inf", "-.inf", ".nan":
		return true
	}
	_, err := strconv.ParseFloat(strings.ReplaceAll(v, "_", ""), 64)
	return err == nil
}
