// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"
)

// CheckMemory audits the health of personal memory: presence of MEMORY.md, index
// consistency, frontmatter validity, project conventions, and open thread hygiene.
func (l Layout) CheckMemory() ([]MemoryIssue, error) {
	memDir := l.MemoryDir()
	if resolved, err := filepath.EvalSymlinks(memDir); err == nil {
		memDir = resolved
	}

	st, err := os.Stat(memDir)
	if err != nil {
		return nil, fmt.Errorf("memory directory inaccessible: %w", err)
	}
	if !st.IsDir() {
		return nil, fmt.Errorf("memory path %s is not a directory", memDir)
	}

	memPath := filepath.Join(memDir, "MEMORY.md")
	memData, err := os.ReadFile(memPath)
	if err != nil {
		return []MemoryIssue{{File: "MEMORY.md", Severity: "error", Message: "MEMORY.md is missing or unreadable"}}, nil
	}

	var issues []MemoryIssue
	indexed, missingOnDisk, dangling, err := l.MemoryIndex()
	if err != nil {
		issues = append(issues, MemoryIssue{File: "MEMORY.md", Severity: "error", Message: err.Error()})
	}

	for _, f := range missingOnDisk {
		issues = append(issues, MemoryIssue{File: "MEMORY.md", Severity: "error", Message: fmt.Sprintf("links to %s which does not exist on disk", f)})
	}
	for _, f := range dangling {
		issues = append(issues, MemoryIssue{File: f, Severity: "warn", Message: "exists on disk but is not indexed in MEMORY.md"})
	}

	issues = append(issues, indexSizeIssues(memData)...)

	// Identify dormant/parked projects in MEMORY.md to avoid false positive "missing open threads"
	dormantProjects := parseDormantProjects(string(memData))

	// Check all markdown files on disk
	entries, err := os.ReadDir(memDir)
	if err != nil {
		return issues, err
	}

	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") || e.Name() == "MEMORY.md" || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		p := filepath.Join(memDir, e.Name())
		top, fileIssues, err := parseTopicFile(p)
		if err != nil {
			issues = append(issues, MemoryIssue{File: e.Name(), Severity: "error", Message: err.Error()})
			continue
		}
		issues = append(issues, fileIssues...)
		issues = append(issues, topicBodyIssues(memDir, e.Name())...)

		// Active project check: if topic starts with "project-", check open threads
		if strings.HasPrefix(e.Name(), "project-") && !dormantProjects[e.Name()] {
			if !top.HasOpenThreads {
				issues = append(issues, MemoryIssue{
					File:     e.Name(),
					Severity: "warn",
					Message:  "active project topic missing '## Open threads' section",
				})
			}
		}
	}

	_ = indexed
	return issues, nil
}

func indexSizeIssues(data []byte) []MemoryIssue {
	var issues []MemoryIssue
	if len(data) > maxIndexBytes {
		issues = append(issues, MemoryIssue{File: "MEMORY.md", Severity: "warn", Message: fmt.Sprintf("index is %d bytes, over %d (every session loads it)", len(data), maxIndexBytes)})
	}
	for i, line := range strings.Split(string(data), "\n") {
		m := indexHookRegex.FindStringSubmatch(strings.TrimRight(line, "\r"))
		if m == nil {
			continue
		}
		if n := utf8.RuneCountInString(m[1]); n > maxHookRunes {
			issues = append(issues, MemoryIssue{File: "MEMORY.md", Severity: "warn", Message: fmt.Sprintf("line %d: hook is %d characters, over %d", i+1, n, maxHookRunes)})
		}
	}
	return issues
}

// topicBodyIssues reports a topic too big to read in one go, lines too long to
// read whole, and links to files that are gone.
func topicBodyIssues(memDir, name string) []MemoryIssue {
	data, err := os.ReadFile(filepath.Join(memDir, name))
	if err != nil {
		return nil // parseTopicFile already reported it
	}
	var issues []MemoryIssue
	if len(data) > maxTopicBytes {
		issues = append(issues, MemoryIssue{File: name, Severity: "warn", Message: fmt.Sprintf("topic is %d bytes, over %d (split it or move history to archive/)", len(data), maxTopicBytes)})
	}
	var long []string
	for i, line := range strings.Split(string(data), "\n") {
		if utf8.RuneCountInString(line) > maxLineRunes {
			long = append(long, strconv.Itoa(i+1))
		}
	}
	if len(long) > 0 {
		issues = append(issues, MemoryIssue{File: name, Severity: "warn", Message: fmt.Sprintf("lines over %d characters: %s", maxLineRunes, strings.Join(long, ", "))})
	}
	for _, m := range linkRegex.FindAllStringSubmatch(string(data), -1) {
		target := m[2]
		if strings.Contains(target, "://") || strings.HasPrefix(target, "~") || filepath.IsAbs(target) {
			continue
		}
		if _, err := os.Stat(filepath.Join(memDir, target)); os.IsNotExist(err) {
			issues = append(issues, MemoryIssue{File: name, Severity: "warn", Message: fmt.Sprintf("links to %s which does not exist", target)})
		}
	}
	return issues
}

func hasCompletedCheckboxInOpenThreads(body []byte) bool {
	str := string(body)
	idx := strings.Index(str, "## Open threads")
	if idx < 0 {
		return false
	}
	section := str[idx+len("## Open threads"):]
	// section ends at next heading
	if nextH := strings.Index(section, "\n## "); nextH >= 0 {
		section = section[:nextH]
	}
	lines := strings.Split(section, "\n")
	for _, l := range lines {
		trimmed := strings.TrimSpace(l)
		if strings.HasPrefix(trimmed, "- [x]") || strings.HasPrefix(trimmed, "- [X]") {
			return true
		}
	}
	return false
}

func parseDormantProjects(memText string) map[string]bool {
	dormant := make(map[string]bool)
	idx := strings.Index(memText, "## Projects — dormant / parked")
	if idx < 0 {
		return dormant
	}
	section := memText[idx:]
	if nextH := strings.Index(section[1:], "\n## "); nextH >= 0 {
		section = section[:nextH+1]
	}
	matches := linkRegex.FindAllStringSubmatch(section, -1)
	for _, m := range matches {
		if len(m) >= 3 {
			dormant[filepath.Base(m[2])] = true
		}
	}
	return dormant
}
