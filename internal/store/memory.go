// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/maxpill/swrm/internal/adapter"
)

var (
	validTopicTypes = []string{"user", "project", "reference", "feedback"}
	linkRegex       = regexp.MustCompile(`\[(.*?)\]\((.*?\.md)\)`)
	// anyLinkRegex takes a link of any kind, a web page included.
	anyLinkRegex     = regexp.MustCompile(`\[[^\]]*\]\(([^)]*)\)`)
	indexBulletRegex = regexp.MustCompile(`^[ \t]*-[ \t]+\[`)
	topicNameRe      = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*[a-z0-9]$`)
	indexHookRegex   = regexp.MustCompile(`^[ \t]*-[ \t]+\[[^\]]*\]\([^)]*\.md\)[ \t]*(?:—|–|-|:)?[ \t]*(.*)$`)
)

// Every session loads the index, and agents cut long files and long lines short when they read them.
const (
	maxIndexBytes = 8 << 10
	maxHookRunes  = 130
	maxTopicBytes = 16 << 10
	maxLineRunes  = 600
)

// MemoryTopic represents a parsed topic file in personal memory.
type MemoryTopic struct {
	Name           string `json:"name"`
	File           string `json:"file"`
	Path           string `json:"path"`
	Type           string `json:"type"` // user, project, reference, feedback
	Description    string `json:"description"`
	LineCount      int    `json:"lineCount"`
	ByteSize       int64  `json:"byteSize"`
	HasOpenThreads bool   `json:"hasOpenThreads"`
}

// MemoryIssue represents a quality or consistency issue discovered during audit.
type MemoryIssue struct {
	File     string `json:"file"`
	Severity string `json:"severity"` // "error", "warn"
	Message  string `json:"message"`
}

// MemoryAction describes what swrm sync did or would do to a CLI's memory target.
type MemoryAction struct {
	CLI    string `json:"cli"`
	Target string `json:"target"`
	Action string `json:"action"` // "linked", "relinked", "kept", "skipped-foreign", "reconciled"
	Detail string `json:"detail,omitempty"`
}

// MemorySearchResult represents a search hit across memory topics.
type MemorySearchResult struct {
	File    string `json:"file"`
	Path    string `json:"path"`
	Line    int    `json:"line"`
	Content string `json:"content"`
}

// MemoryTopics returns all parsed memory topics in the store's memory directory.
func (l Layout) MemoryTopics() ([]MemoryTopic, error) {
	memDir := l.MemoryDir()
	if resolved, err := filepath.EvalSymlinks(memDir); err == nil {
		memDir = resolved
	}
	entries, err := os.ReadDir(memDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}

	var topics []MemoryTopic
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") || e.Name() == "MEMORY.md" || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		p := filepath.Join(memDir, e.Name())
		top, _, err := parseTopicFile(p)
		if err != nil {
			continue
		}
		topics = append(topics, top)
	}

	sort.Slice(topics, func(i, j int) bool {
		return topics[i].Name < topics[j].Name
	})
	return topics, nil
}

func extractTopicTitle(path, name, topicType string) string {
	data, err := os.ReadFile(path)
	if err == nil {
		lines := strings.Split(string(data), "\n")
		inFM := false
		fmCount := 0
		for _, l := range lines {
			trimmed := strings.TrimSpace(l)
			if trimmed == "---" {
				fmCount++
				inFM = (fmCount < 2)
				continue
			}
			if inFM {
				continue
			}
			if strings.HasPrefix(trimmed, "# ") {
				return strings.TrimSpace(strings.TrimPrefix(trimmed, "# "))
			}
		}
	}
	raw := strings.TrimPrefix(name, topicType+"-")
	words := strings.Split(raw, "-")
	for i, w := range words {
		if r, n := utf8.DecodeRuneInString(w); n > 0 {
			words[i] = string(unicode.ToUpper(r)) + w[n:]
		}
	}
	return strings.Join(words, " ")
}

// NewMemory scaffolds a new memory topic file with canonical frontmatter and
// indexes it in MEMORY.md, creating the index if this is the first topic. It
// returns the topic's path.
func (l Layout) NewMemory(name, topicType, desc string) (string, error) {
	name = strings.TrimSpace(name)
	name = strings.TrimSuffix(name, ".md")
	topicType = strings.TrimSpace(strings.ToLower(topicType))
	desc = strings.TrimSpace(desc)

	if name == "" {
		return "", errors.New("memory topic name cannot be empty")
	}
	if !slices.Contains(validTopicTypes, topicType) {
		return "", fmt.Errorf("invalid topic type %q (must be one of: %s)", topicType, strings.Join(validTopicTypes, ", "))
	}

	if !strings.HasPrefix(name, topicType+"-") {
		name = topicType + "-" + name
	}

	if !topicNameRe.MatchString(name) {
		return "", fmt.Errorf("invalid topic name %q (must be lowercase alphanumeric with hyphens)", name)
	}

	memDir := l.MemoryDir()
	if resolved, err := filepath.EvalSymlinks(memDir); err == nil {
		memDir = resolved
	}
	if err := os.MkdirAll(memDir, 0o755); err != nil {
		return "", err
	}

	targetFile := filepath.Join(memDir, name+".md")
	if _, err := os.Stat(targetFile); err == nil {
		return "", fmt.Errorf("memory topic %q already exists: %w", name, os.ErrExist)
	}

	rawTitle := strings.TrimPrefix(name, topicType+"-")
	words := strings.Split(rawTitle, "-")
	for i, w := range words {
		if r, n := utf8.DecodeRuneInString(w); n > 0 {
			words[i] = string(unicode.ToUpper(r)) + w[n:]
		}
	}
	title := strings.Join(words, " ")
	if desc == "" {
		desc = title
	}

	var b strings.Builder
	b.WriteString("---\n")
	fmt.Fprintf(&b, "name: %s\n", name)
	fmt.Fprintf(&b, "description: %q\n", desc)
	b.WriteString("metadata:\n")
	fmt.Fprintf(&b, "  type: %s\n", topicType)
	b.WriteString("---\n\n")
	fmt.Fprintf(&b, "# %s\n\n", title)
	if topicType == "project" {
		b.WriteString("## Open threads\n\n- [ ] Initial task\n\n")
	}

	if err := writeFileAtomic(targetFile, []byte(b.String()), 0o644); err != nil {
		return "", err
	}

	memPath := filepath.Join(memDir, "MEMORY.md")
	err := retryVendor(func() error {
		before, err := os.ReadFile(memPath)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		index := string(before)
		if err != nil {
			index = "# Memory Index\n"
		}
		return writeVendorFile(memPath, string(before), []byte(insertIndexEntry(index, topicType, title, name+".md", desc)), 0o644)
	})
	if err != nil {
		return targetFile, fmt.Errorf("index %s: %w", name, err)
	}
	return targetFile, nil
}

// SearchMemory searches all topic files in the store for lines matching query.
func (l Layout) SearchMemory(query string) ([]MemorySearchResult, error) {
	if query == "" {
		return nil, nil
	}
	memDir := l.MemoryDir()
	if resolved, err := filepath.EvalSymlinks(memDir); err == nil {
		memDir = resolved
	}
	entries, err := os.ReadDir(memDir)
	if err != nil {
		return nil, err
	}

	queryLower := strings.ToLower(query)
	var results []MemorySearchResult

	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		path := filepath.Join(memDir, e.Name())
		name := e.Name()
		_ = adapter.EachLine(context.Background(), path, func(n int, line []byte) {
			if strings.Contains(strings.ToLower(string(line)), queryLower) {
				results = append(results, MemorySearchResult{
					File:    name,
					Path:    path,
					Line:    n + 1,
					Content: string(line),
				})
			}
		})
	}

	return results, nil
}

// parseTopicFile parses a single markdown file's frontmatter and metadata.
func parseTopicFile(path string) (MemoryTopic, []MemoryIssue, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return MemoryTopic{}, nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return MemoryTopic{}, nil, err
	}

	base := filepath.Base(path)
	stem := strings.TrimSuffix(base, ".md")
	lineCount := bytes.Count(data, []byte("\n"))
	if len(data) > 0 && !bytes.HasSuffix(data, []byte("\n")) {
		lineCount++
	}

	hasOpenThreads := bytes.Contains(data, []byte("## Open threads"))

	top := MemoryTopic{
		File:           base,
		Path:           path,
		LineCount:      lineCount,
		ByteSize:       fi.Size(),
		HasOpenThreads: hasOpenThreads,
	}

	var issues []MemoryIssue
	name, desc, topicType, body, fmIssues := extractFrontmatter(data, base)
	issues = append(issues, fmIssues...)

	if name == "" {
		top.Name = stem
	} else {
		top.Name = name
		if name != stem {
			issues = append(issues, MemoryIssue{
				File:     base,
				Severity: "error",
				Message:  fmt.Sprintf("frontmatter name %q does not match filename %q", name, stem),
			})
		}
	}

	top.Description = desc
	top.Type = topicType

	if topicType != "" && !slices.Contains(validTopicTypes, topicType) {
		issues = append(issues, MemoryIssue{
			File:     base,
			Severity: "error",
			Message:  fmt.Sprintf("invalid topic type %q (must be user, project, reference, or feedback)", topicType),
		})
	}

	// Check for lingering completed tasks under ## Open threads
	if hasOpenThreads {
		if hasCompletedCheckboxInOpenThreads(body) {
			issues = append(issues, MemoryIssue{
				File:     base,
				Severity: "warn",
				Message:  "completed task (- [x]) found under '## Open threads' (archive or remove completed items)",
			})
		}
	}

	return top, issues, nil
}

func extractFrontmatter(data []byte, file string) (name, desc, topicType string, body []byte, issues []MemoryIssue) {
	str := string(data)
	if !strings.HasPrefix(str, "---") {
		return "", "", "", data, []MemoryIssue{{
			File:     file,
			Severity: "error",
			Message:  "missing opening frontmatter delimiter (---)",
		}}
	}

	// Find the second "---"
	rest := str[3:]
	idx := strings.Index(rest, "\n---")
	if idx < 0 {
		return "", "", "", data, []MemoryIssue{{
			File:     file,
			Severity: "error",
			Message:  "missing closing frontmatter delimiter (---)",
		}}
	}

	fmBlock := rest[:idx]
	body = []byte(strings.TrimSpace(rest[idx+4:]))

	lines := strings.Split(fmBlock, "\n")
	inMetadata := false
	for _, rawLine := range lines {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "name:") {
			name = unquoteYaml(strings.TrimSpace(strings.TrimPrefix(line, "name:")))
		} else if strings.HasPrefix(line, "description:") {
			desc = unquoteYaml(strings.TrimSpace(strings.TrimPrefix(line, "description:")))
		} else if strings.HasPrefix(line, "metadata:") {
			inMetadata = true
		} else if inMetadata && strings.HasPrefix(line, "type:") {
			topicType = unquoteYaml(strings.TrimSpace(strings.TrimPrefix(line, "type:")))
		} else if !inMetadata && strings.HasPrefix(line, "type:") {
			topicType = unquoteYaml(strings.TrimSpace(strings.TrimPrefix(line, "type:")))
		}
	}

	if name == "" {
		issues = append(issues, MemoryIssue{File: file, Severity: "error", Message: "missing 'name' in frontmatter"})
	}
	if desc == "" {
		issues = append(issues, MemoryIssue{File: file, Severity: "error", Message: "missing or empty 'description' in frontmatter"})
	}
	if topicType == "" {
		issues = append(issues, MemoryIssue{File: file, Severity: "error", Message: "missing 'metadata.type' in frontmatter"})
	}

	return name, desc, topicType, body, issues
}

func unquoteYaml(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 {
		if (s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'') {
			if unq, err := strconv.Unquote(s); err == nil {
				return unq
			}
			return strings.ReplaceAll(s[1:len(s)-1], `\"`, `"`)
		}
	}
	return s
}
