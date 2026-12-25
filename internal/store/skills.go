// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"syscall"
)

// Skills returns the names of all skills in the store (dirs containing a
// SKILL.md). A skill may be a symlink to a directory kept elsewhere.
func (l Layout) Skills() ([]string, error) {
	names, _, err := l.skillScan()
	return names, err
}

// skillScan is Skills plus the entries that exist but whose SKILL.md cannot be
// read (a link into an unmounted dir, EACCES): unknown, so their links stay.
func (l Layout) skillScan() (names []string, frozen map[string]error, err error) {
	entries, err := os.ReadDir(l.SkillsDir())
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil, nil
		}
		return nil, nil, err
	}
	for _, e := range entries {
		dir := filepath.Join(l.SkillsDir(), e.Name())
		_, serr := os.Stat(filepath.Join(dir, "SKILL.md"))
		if serr == nil {
			names = append(names, e.Name())
			continue
		}
		link := e.Type()&os.ModeSymlink != 0
		if !e.IsDir() && !link {
			continue
		}
		if (link && !statOK(dir)) || (!os.IsNotExist(serr) && !errors.Is(serr, syscall.ENOTDIR)) {
			if frozen == nil {
				frozen = map[string]error{}
			}
			frozen[e.Name()] = serr
		}
	}
	sort.Strings(names)
	return names, frozen, nil
}

type SkillAction struct {
	CLI    string
	Skill  string
	Action string // "linked", "unlinked", "kept", "skipped-foreign", "disabled"
	Detail string
}

// SyncSkills materializes the store's skills into one CLI's skills dir as
// symlinks. Ownership rule: only symlinks pointing into swrm's own root are
// ever touched; foreign dirs/links with a colliding name are reported, not
// replaced.
func (l Layout) SyncSkills(cliID, skillsDir string, m *Manifest, dryRun bool, reconcile ...bool) ([]SkillAction, error) {
	skills, err := l.Skills()
	if err != nil {
		return nil, err
	}
	want := map[string]string{}
	for _, name := range skills {
		if m.Skills.Enabled(cliID, name) {
			want[name] = l.SkillDir(name)
		}
	}
	return l.syncSkillsShared(cliID, skillsDir, want, dryRun, len(reconcile) > 0 && reconcile[0], nil)
}

// syncSkillsShared makes skillsDir hold exactly the links in want (entry name
// → what it points at), which is everything any CLI sharing the dir has
// enabled: store skills, plugin skills and commands rendered as skills.
//
// Only a real directory identical to the store's copy is converted unasked: a
// symlink is the user's own copy kept elsewhere. staged is what a dry run's
// adoption would have copied into the store, so it reports the real run.
func (l Layout) syncSkillsShared(cliID, skillsDir string, want map[string]string, dryRun, doReconcile bool, staged map[string]Adoptable) ([]SkillAction, error) {
	if skillsDir == "" {
		return nil, nil
	}
	if !dryRun {
		if err := os.MkdirAll(skillsDir, 0o755); err != nil {
			return nil, err
		}
	}

	var actions []SkillAction
	entries, err := os.ReadDir(skillsDir)
	if err != nil && (!dryRun || !os.IsNotExist(err)) {
		return nil, err
	}
	present := map[string]bool{}
	for _, e := range entries {
		full := filepath.Join(skillsDir, e.Name())
		owned, target := l.ownsLink(full)
		src, desired := want[e.Name()]
		switch {
		case desired && SameFile(full, src), owned && desired && filepath.Clean(target) == filepath.Clean(src):
			present[e.Name()] = true
			actions = append(actions, SkillAction{CLI: cliID, Skill: e.Name(), Action: "kept"})
		case owned && desired:
			if !dryRun {
				if err := os.Remove(full); err != nil {
					return actions, err
				}
				if err := os.Symlink(src, full); err != nil {
					return actions, err
				}
			}
			present[e.Name()] = true
			actions = append(actions, SkillAction{CLI: cliID, Skill: e.Name(), Action: "linked", Detail: "now " + l.describeTarget(src)})
		case owned:
			if !dryRun {
				if err := os.Remove(full); err != nil {
					return actions, err
				}
			}
			actions = append(actions, SkillAction{CLI: cliID, Skill: e.Name(), Action: "unlinked"})
		case desired && target != "" && !statOK(full):
			if !dryRun {
				if _, err := backup(l.BackupsDir(), full); err != nil {
					return actions, err
				}
				if err := os.Remove(full); err != nil {
					return actions, err
				}
				if err := os.Symlink(src, full); err != nil {
					return actions, err
				}
			}
			present[e.Name()] = true
			actions = append(actions, SkillAction{CLI: cliID, Skill: e.Name(), Action: "linked", Detail: "replaced dangling link (backup created)"})
		case desired:
			st, err := os.Lstat(full)
			realDir := err == nil && st.IsDir()
			cmp := src
			if it, ok := staged[e.Name()]; ok {
				if realDir && !it.keep && SameFile(full, it.entry) {
					present[e.Name()] = true // adoption has made it a store link
					actions = append(actions, SkillAction{CLI: cliID, Skill: e.Name(), Action: "kept"})
					continue
				}
				cmp = it.Path
			}
			identical := realDir && isSameSkillDir(full, cmp)
			if identical || doReconcile {
				if !dryRun {
					if !identical {
						if _, err := backup(l.BackupsDir(), full); err != nil {
							return actions, err
						}
					}
					if err := os.RemoveAll(full); err != nil {
						return actions, err
					}
					if err := os.Symlink(src, full); err != nil {
						return actions, err
					}
				}
				present[e.Name()] = true
				detail := "reconciled directory into symlink"
				if !identical {
					detail += " (backup created)"
				}
				actions = append(actions, SkillAction{
					CLI: cliID, Skill: e.Name(), Action: "linked", Detail: detail,
				})
				continue
			}
			present[e.Name()] = true // name occupied by a foreign entry
			actions = append(actions, SkillAction{
				CLI: cliID, Skill: e.Name(), Action: "skipped-foreign",
				Detail: fmt.Sprintf("existing entry not owned by swrm (%s)", target),
			})
		}
	}

	for name, src := range want {
		if present[name] {
			continue
		}
		dst := filepath.Join(skillsDir, name)
		// A differently-cased entry is the same name on a case-insensitive volume, and the user's.
		if _, err := os.Lstat(dst); err == nil {
			actions = append(actions, SkillAction{CLI: cliID, Skill: name, Action: "skipped-foreign",
				Detail: fmt.Sprintf("existing entry not owned by swrm (%s)", dst)})
			continue
		}
		if !dryRun {
			if err := os.Symlink(src, dst); err != nil {
				return actions, err
			}
		}
		act := SkillAction{CLI: cliID, Skill: name, Action: "linked"}
		if !strings.HasPrefix(src, l.SkillsDir()+string(filepath.Separator)) {
			act.Detail = l.describeTarget(src)
		}
		actions = append(actions, act)
	}
	sort.Slice(actions, func(i, j int) bool { return actions[i].Skill < actions[j].Skill })
	return actions, nil
}

// describeTarget names where a non-store link points, for report lines.
func (l Layout) describeTarget(src string) string {
	if rel, err := filepath.Rel(l.PluginsDir(), src); err == nil && !strings.HasPrefix(rel, "..") {
		plugin, _, _ := strings.Cut(rel, string(filepath.Separator))
		return "from plugin " + plugin
	}
	if rel, err := filepath.Rel(l.RenderDir(), src); err == nil && !strings.HasPrefix(rel, "..") {
		return "command as a skill"
	}
	return src
}

// UnlinkSkills removes every swrm-owned link from a dir swrm no longer
// materializes into. Everything else there is left alone.
func (l Layout) UnlinkSkills(cliID, dir string, dryRun bool) ([]SkillAction, error) {
	return l.unlinkSkills(cliID, dir, dryRun, nil)
}

// unlinkSkills is UnlinkSkills; staged is what a dry run's adoption would have
// turned into store links in dir.
func (l Layout) unlinkSkills(cliID, dir string, dryRun bool, staged map[string]Adoptable) ([]SkillAction, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var actions []SkillAction
	for _, e := range entries {
		full := filepath.Join(dir, e.Name())
		owned, _ := l.ownsLink(full)
		if it, ok := staged[e.Name()]; ok && e.IsDir() && !it.keep && SameFile(full, it.entry) {
			owned = true
		}
		if !owned {
			continue
		}
		if !dryRun {
			if err := os.Remove(full); err != nil {
				return actions, err
			}
		}
		actions = append(actions, SkillAction{CLI: cliID, Skill: e.Name(), Action: "unlinked", Detail: "from " + dir})
	}
	return actions, nil
}

// physicalDir resolves symlinks so two CLIs whose skills dirs are one
// directory are recognised as sharing it, before that directory exists too.
func physicalDir(dir string) string {
	if dir == "" {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		return resolved
	}
	dir = filepath.Clean(dir)
	parent := filepath.Dir(dir)
	if parent == dir {
		return dir
	}
	return filepath.Join(physicalDir(parent), filepath.Base(dir))
}

// OwnsLink reports whether path is a symlink into swrm's own root,
// and what it points at. Exported so doctor can tell a swrm-managed link
// apart from a hand-made directory that merely has the same name.
func (l Layout) OwnsLink(path string) (bool, string) { return l.ownsLink(path) }

// ownsLink reports whether path is a symlink swrm made: one into the store's
// skills, its plugin links or its rendered conversions.
func (l Layout) ownsLink(path string) (bool, string) {
	target, err := os.Readlink(path)
	if err != nil {
		return false, "" // not a symlink
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(path), target)
	}
	clean := filepath.Clean(target)
	for _, root := range []string{l.SkillsDir(), l.PluginsDir(), l.RenderDir()} {
		if strings.HasPrefix(clean, root+string(filepath.Separator)) {
			return true, target
		}
	}
	return false, target
}

// isSameSkillDir reports whether two skill directories have identical directory
// structure and file contents, ignoring junk files.
func isSameSkillDir(a, b string) bool {
	stA, errA := os.Stat(a)
	stB, errB := os.Stat(b)
	if errA != nil || errB != nil || !stA.IsDir() || !stB.IsDir() {
		return false
	}
	entriesA, errA := readFilteredSkillDir(a)
	entriesB, errB := readFilteredSkillDir(b)
	if errA != nil || errB != nil || len(entriesA) != len(entriesB) {
		return false
	}
	mapB := map[string]os.DirEntry{}
	for _, e := range entriesB {
		mapB[e.Name()] = e
	}
	for _, eA := range entriesA {
		eB, ok := mapB[eA.Name()]
		if !ok || eA.IsDir() != eB.IsDir() {
			return false
		}
		pathA := filepath.Join(a, eA.Name())
		pathB := filepath.Join(b, eB.Name())
		if eA.IsDir() {
			if !isSameSkillDir(pathA, pathB) {
				return false
			}
		} else {
			dA, errA := os.ReadFile(pathA)
			dB, errB := os.ReadFile(pathB)
			if errA != nil || errB != nil || !slices.Equal(dA, dB) {
				return false
			}
		}
	}
	return true
}

func readFilteredSkillDir(path string) ([]os.DirEntry, error) {
	raw, err := os.ReadDir(path)
	if err != nil {
		return nil, err
	}
	var filtered []os.DirEntry
	for _, e := range raw {
		if !junkFile(e.Name()) {
			filtered = append(filtered, e)
		}
	}
	return filtered, nil
}

// junkFile names what macOS and Python leave beside a skill's own files.
func junkFile(name string) bool {
	return name == ".DS_Store" || name == "__pycache__" || strings.HasPrefix(name, "._")
}

// statOK reports whether path resolves, following symlinks.
func statOK(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// BuiltinSkills names the skills a CLI bundles in dir (a ConfigTargets
// BuiltinSkillsDir).
func BuiltinSkills(dir string) map[string]bool {
	out := map[string]bool{}
	if dir == "" {
		return out
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if statOK(filepath.Join(dir, e.Name(), "SKILL.md")) {
			out[e.Name()] = true
		}
	}
	return out
}
