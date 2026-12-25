// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// MemoryIndex parses MEMORY.md and reports the files indexed, files referenced
// that are missing on disk, and unindexed markdown files present in the directory.
func (l Layout) MemoryIndex() (indexed []string, missingOnDisk []string, danglingInIndex []string, err error) {
	memDir := l.MemoryDir()
	if resolved, err := filepath.EvalSymlinks(memDir); err == nil {
		memDir = resolved
	}

	memPath := filepath.Join(memDir, "MEMORY.md")
	data, err := os.ReadFile(memPath)
	if err != nil {
		return nil, nil, nil, err
	}

	indexedMap := make(map[string]bool)
	matches := linkRegex.FindAllStringSubmatch(string(data), -1)
	for _, m := range matches {
		if len(m) >= 3 {
			filename := filepath.Base(m[2])
			if !indexedMap[filename] {
				indexedMap[filename] = true
				indexed = append(indexed, filename)
			}
		}
	}
	sort.Strings(indexed)

	entries, err := os.ReadDir(memDir)
	if err != nil {
		return indexed, nil, nil, err
	}

	diskMap := make(map[string]bool)
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") || e.Name() == "MEMORY.md" || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		diskMap[e.Name()] = true
	}

	for f := range indexedMap {
		if !diskMap[f] {
			missingOnDisk = append(missingOnDisk, f)
		}
	}
	sort.Strings(missingOnDisk)

	for f := range diskMap {
		if !indexedMap[f] {
			danglingInIndex = append(danglingInIndex, f)
		}
	}
	sort.Strings(danglingInIndex)

	return indexed, missingOnDisk, danglingInIndex, nil
}

// ReconcileIndex indexes topic files that exist on disk but not in MEMORY.md,
// and reports dead links (indexed files missing on disk). Dead links are
// removed only with prune, after MEMORY.md is backed up: a file that is
// missing for a moment (a rename, a checkout) must not cost the user the
// hand-written index line. Files without a valid topic type are left alone.
// A line goes only when every link on it is dead; with prune, dead names only the removed ones.
func (l Layout) ReconcileIndex(dryRun, prune bool) (added []string, dead []string, err error) {
	added, dead, kept, err := l.reconcileIndex(dryRun, prune)
	if !prune {
		dead = append(dead, kept...)
		slices.Sort(dead)
	}
	return added, dead, err
}

// reconcileIndex also returns in kept the dead links beside a live one, which a prune leaves.
func (l Layout) reconcileIndex(dryRun, prune bool) (added, dead, kept []string, err error) {
	err = retryVendor(func() error {
		added, dead, kept, err = l.reconcileIndexOnce(dryRun, prune)
		return err
	})
	return added, dead, kept, err
}

func (l Layout) reconcileIndexOnce(dryRun, prune bool) (added, dead, kept []string, err error) {
	memDir, ok := l.activeMemoryDir()
	if !ok {
		return nil, nil, nil, nil
	}

	memPath := filepath.Join(memDir, "MEMORY.md")
	data, err := os.ReadFile(memPath)
	if err != nil {
		return nil, nil, nil, err
	}

	_, missingOnDisk, dangling, err := l.MemoryIndex()
	if err != nil {
		return nil, nil, nil, err
	}

	content, dead, kept := pruneIndexLines(string(data), missingOnDisk)
	pruned := prune && content != string(data)
	if !prune {
		content = string(data)
	}

	for _, f := range dangling {
		topicPath := filepath.Join(memDir, f)
		top, _, err := parseTopicFile(topicPath)
		if err != nil || !slices.Contains(validTopicTypes, top.Type) {
			continue
		}
		title := extractTopicTitle(topicPath, top.Name, top.Type)
		content = insertIndexEntry(content, top.Type, title, f, indexHook(top.Description, title))
		added = append(added, f)
	}

	if dryRun || (len(added) == 0 && !pruned) {
		return added, dead, kept, nil
	}
	if pruned {
		if _, err := backup(l.BackupsDir(), memPath); err != nil {
			return added, dead, kept, err
		}
	}
	return added, dead, kept, writeVendorFile(memPath, string(data), []byte(content), 0o644)
}

// pruneIndexLines drops bullets with only dead links; kept are the dead links still on a line.
func pruneIndexLines(content string, missing []string) (_ string, dead, kept []string) {
	var out strings.Builder
	dropped, left := map[string]bool{}, map[string]bool{}
	for _, line := range strings.SplitAfter(content, "\n") {
		var gone []string
		live := false
		for _, m := range anyLinkRegex.FindAllStringSubmatch(line, -1) {
			if slices.Contains(missing, m[1]) {
				gone = append(gone, m[1])
			} else {
				live = true
			}
		}
		into := left
		if len(gone) > 0 && !live && indexBulletRegex.MatchString(line) {
			into = dropped
		} else {
			out.WriteString(line)
		}
		for _, f := range gone {
			into[f] = true
		}
	}
	for _, f := range missing {
		if left[f] {
			kept = append(kept, f)
		} else if dropped[f] {
			dead = append(dead, f)
		}
	}
	return out.String(), dead, kept
}

func indexHook(desc, title string) string {
	d := strings.Join(strings.Fields(desc), " ")
	switch d {
	case "", ">", ">-", ">+", "|", "|-", "|+":
		d = strings.Join(strings.Fields(title), " ")
	}
	r := []rune(d)
	if len(r) <= 120 {
		return d
	}
	cut := string(r[:119])
	if i := strings.LastIndex(cut, " "); i > 60 {
		cut = cut[:i]
	}
	return strings.TrimRight(cut, " ,;:.-") + "…"
}

func insertIndexEntry(content, topicType, title, filename, desc string) string {
	heading := ""
	switch topicType {
	case "user":
		heading = "## User"
	case "project":
		heading = "## Projects — active"
	case "reference":
		heading = "## Reference"
	case "feedback":
		heading = "## Feedback"
	default:
		return content
	}

	nl := "\n"
	if strings.Contains(content, "\r\n") {
		nl = "\r\n"
	}
	newEntry := fmt.Sprintf("- [%s](%s) — %s", title, filename, desc) + nl

	idx := -1
	if loc := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(heading) + `[ \t]*\r?$`).FindStringIndex(content); loc != nil {
		idx = loc[0]
	}
	if idx < 0 {
		// Section not found, append at end
		if !strings.HasSuffix(content, "\n") {
			content += nl
		}
		return content + nl + heading + nl + nl + newEntry
	}

	// Find the end of this section (next ## heading or end of file)
	afterHeading := content[idx+len(heading):]
	nextSection := strings.Index(afterHeading, "\n## ")
	if nextSection < 0 {
		// End of file
		if !strings.HasSuffix(content, "\n") {
			content += nl
		}
		return content + newEntry
	}

	// Insert at the newline before the next heading; without a blank line
	// there, the entry must not be glued onto the section's last line.
	insertPoint := idx + len(heading) + nextSection
	if content[insertPoint-1] == '\r' {
		insertPoint--
	}
	if content[insertPoint-1] != '\n' {
		return content[:insertPoint] + nl + strings.TrimSuffix(newEntry, nl) + content[insertPoint:]
	}
	return content[:insertPoint] + newEntry + content[insertPoint:]
}
