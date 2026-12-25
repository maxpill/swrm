// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package adapter

import (
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
)

var (
	tagRe = regexp.MustCompile(`<[^>]*>`)
	// wrappedRe is a message that is one tagged block from end to end — the
	// shape every CLI uses to inject context it does not name in advance.
	wrappedRe = regexp.MustCompile(`(?s)^<([A-Za-z][\w-]*)[^>]*>.*</([A-Za-z][\w-]*)>$`)
)

// injectedPrefixes open blocks a CLI writes into the user role itself:
// harness context, slash-command echoes, instruction files. Matching on the
// known set rather than any leading "<" keeps prompts that merely start
// with markup.
var injectedPrefixes = []string{
	"<system-reminder", "<local-command-", "<command-name", "<command-message",
	"<command-args", "<command-stdout", "<command-stderr", "<environment_context",
	"<user_instructions", "<user-prompt-submit-hook", "<bash-input", "<bash-stdout",
	"<bash-stderr", "<task-notification", "<turn_aborted", "<teammate-message",
	"another claude session sent a message",
	"caveat:", "[request interrupted", "[tool result", "[tool:",
	"# agents.md instructions", "# claude.md instructions", "# gemini.md instructions",
	"<recommended_plugins", "here is a list of plugins that are available but not installed",
}

const (
	titleRunes    = 60
	maxTitleInput = 4 << 10
)

var (
	placeholderRe = regexp.MustCompile(`\[(?:Image|Pasted text) #\d+[^\]]*\]`)
	slugRe        = regexp.MustCompile(`^[A-Za-z0-9]+(?:[-_][A-Za-z0-9]+)+$`)
	fileExtRe     = regexp.MustCompile(`(?i)\.(?:md|txt|json)$`)
	secretRe      = regexp.MustCompile(`\b(?:sk-[\w-]{8,}|sntrys_[\w=+/-]+|gh[pousr]_\w{16,}|AKIA[0-9A-Z]{16}|xox[baprs]-[\w-]+|eyJ[\w-]{8,}(?:\.[\w-]*)*)`)
	// emailRe ends in an alphabetic TLD, so `react@18.2.0` is no email; its
	// optional tail catches `git@host:path`, which redact leaves alone.
	emailRe      = regexp.MustCompile(`[\w.+-]+@[\w-]+(?:\.[\w-]+)*\.[A-Za-z]{2,}\b(:[\w./~-])?`)
	tokenRe      = regexp.MustCompile(`[A-Za-z0-9=_-]{32,}`)
	hexRe        = regexp.MustCompile(`^[0-9a-fA-F]{32,}$`)
	sentenceRe   = regexp.MustCompile(`[.?!](?:\s|$)`)
	originalTask = regexp.MustCompile(`Original task: ("(?:[^"\\]|\\.)*")`)
)

// cleanTitle is the one title normalizer: placeholders, markdown, paths and
// secrets out, slugs to words, cut at a word. A prompt keeps one sentence.
func cleanTitle(s string, prompt bool) string {
	s = StripControls(truncateBytes(s, maxTitleInput))
	s = collapse(placeholderRe.ReplaceAllString(s, " "))
	s = collapse(strings.ReplaceAll(strings.TrimLeft(s, "#>-` "), "`", ""))
	if first, rest, _ := strings.Cut(s, " "); (strings.HasPrefix(first, "/") || strings.HasPrefix(first, "~/")) && strings.Count(first, "/") > 1 && strings.Trim(first, "/~") != "" {
		s = strings.TrimSpace(filepath.Base(first) + " " + rest)
	}
	if !strings.Contains(s, " ") {
		s = fileExtRe.ReplaceAllString(s, "")
	}
	if IsSlug(s) {
		s = slugWords(s)
		r, n := utf8.DecodeRuneInString(s)
		s = string(unicode.ToUpper(r)) + s[n:]
	}
	s = redact(s)
	if prompt && utf8.RuneCountInString(s) > titleRunes {
		for _, loc := range sentenceRe.FindAllStringIndex(s, -1) {
			if utf8.RuneCountInString(s[:loc[0]]) >= 20 {
				s = s[:loc[0]+1]
				break
			}
		}
	}
	return trimTail(cutWords(s, titleRunes))
}

// slugWords turns slug separators into spaces, except between digits, so a
// date in the name survives.
func slugWords(s string) string {
	r := []rune(s)
	for i, c := range r {
		if (c == '-' || c == '_') && (i == 0 || i+1 >= len(r) || !unicode.IsDigit(r[i-1]) || !unicode.IsDigit(r[i+1])) {
			r[i] = ' '
		}
	}
	return string(r)
}

// ShortModel drops the vendor prefix a CLI badge already implies, so what is
// left tells one model from another.
func ShortModel(model string) string {
	for _, prefix := range []string{"claude-", "anthropic/", "openai/", "models/"} {
		model = strings.TrimPrefix(model, prefix)
	}
	return model
}

// IsSlug reports a title that is one hyphenated identifier, the shape of an
// agent name rather than a summary.
func IsSlug(s string) bool {
	return slugRe.MatchString(s)
}

func collapse(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func redact(s string) string {
	s = secretRe.ReplaceAllString(s, "…")
	s = emailRe.ReplaceAllStringFunc(s, func(m string) string {
		if strings.Contains(m, ":") {
			return m
		}
		return "…"
	})
	s = tokenRe.ReplaceAllStringFunc(s, func(t string) string {
		if hexRe.MatchString(t) || hexRe.MatchString(t[strings.LastIndexAny(t, "-_")+1:]) || (strings.ContainsAny(t, "0123456789") && strings.ToLower(t) != t && strings.ToUpper(t) != t) {
			return "…"
		}
		return t
	})
	for strings.Contains(s, "… …") {
		s = strings.ReplaceAll(s, "… …", "…")
	}
	return s
}

// truncateBytes cuts s to at most n bytes without splitting a rune.
func truncateBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// StripControls removes escape sequences and control characters from
// transcript text, keeping newlines and tabs, so a recorded OSC 52 clipboard
// write or cursor move cannot reach the terminal that displays it.
func StripControls(s string) string {
	if !strings.ContainsFunc(s, isStrippable) {
		return s
	}
	return strings.Map(func(r rune) rune {
		if isStrippable(r) {
			return -1
		}
		return r
	}, ansi.Strip(s))
}

func isStrippable(r rune) bool {
	return r != '\n' && r != '\t' && (r < 0x20 || r >= 0x7f && r <= 0x9f)
}

// cutWords truncates to n runes at a word boundary, marking the cut with "…".
func cutWords(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	cut := string(r[:n-1])
	if i := strings.LastIndex(cut, " "); r[n-1] != ' ' && i > n/2 {
		cut = cut[:i]
	}
	return strings.TrimRight(cut, " ,;:.-") + "…"
}

func trimTail(s string) string {
	return strings.TrimRight(s, " .:")
}

// PickTitle chooses a human-readable session title from the first user
// messages, skipping injected blocks and slash commands; "(empty)" when none
// is a real prompt.
func PickTitle(users []string) string {
	for _, s := range users {
		if title, ok := HandoffTitle(s); ok {
			return title
		}
		if v, ok := summaryAttr(s); ok {
			if title := cleanTitle(titleCandidate(v), true); title != "" {
				return title
			}
		}
		if title := cleanTitle(titleCandidate(s), true); title != "" {
			return title
		}
	}
	return "(empty)"
}

// summaryAttr is the summary="…" value of the tag a prompt opens with.
func summaryAttr(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "<") {
		return "", false
	}
	end := strings.Index(s, ">")
	if end < 0 {
		return "", false
	}
	tag := s[:end]
	idx := strings.Index(tag, "summary=\"")
	if idx < 0 {
		return "", false
	}
	rest := tag[idx+len("summary=\""):]
	v, _, ok := strings.Cut(rest, "\"")
	return v, ok
}

// HandoffPrefix opens the first message of a session seeded by a handoff;
// the rest of that line is the original conversation's title.
const HandoffPrefix = "Handoff from "

// HandoffTitle reads the original title out of a seeded session's first
// message, so the browser lists it under that name rather than the preamble.
// Older swrm builds seeded "Continue a <src> conversation … Original task:
// "…"" and "Read <config>/handoff/<src>-<id>… — …"; those name the task or,
// failing that, the source.
func HandoffTitle(s string) (string, bool) {
	s = strings.TrimSpace(s)
	line, _, _ := strings.Cut(s, "\n")
	if rest, ok := strings.CutPrefix(line, HandoffPrefix); ok {
		_, title, ok := strings.Cut(rest, ": ")
		title = cleanTitle(title, false)
		return title, ok && title != ""
	}
	if rest, ok := strings.CutPrefix(line, "Continue a "); ok && strings.Contains(line, "The full handoff is in ") {
		if m := originalTask.FindStringSubmatch(line); m != nil {
			if task, err := strconv.Unquote(m[1]); err == nil {
				if title := cleanTitle(task, true); title != "" {
					return title, true
				}
			}
		}
		src, _, _ := strings.Cut(rest, " conversation")
		return "Handoff: " + src, true
	}
	if rest, ok := strings.CutPrefix(line, "Read "); ok {
		path, _, _ := strings.Cut(rest, " ")
		if dir, name := filepath.Split(path); strings.HasSuffix(dir, "/swrm/handoff/") {
			src, _, _ := strings.Cut(name, "-")
			return "Handoff: " + src, true
		}
	}
	return "", false
}

// ExplicitTitle normalizes a title the CLI itself stored (a rename, an
// AI-generated name). It is not a prompt, so none of PickTitle's prompt
// filters apply; "" means there is none.
func ExplicitTitle(s string) string {
	if title, ok := HandoffTitle(s); ok {
		return title
	}
	return cleanTitle(s, false)
}

// IsNoisePrompt reports whether a user-role text is injected context or a
// slash command rather than something a person typed as a request.
func IsNoisePrompt(raw string) bool {
	return titleCandidate(raw) == ""
}

func titleCandidate(raw string) string {
	raw = strings.TrimSpace(raw)
	low := strings.ToLower(raw)
	for _, p := range injectedPrefixes {
		if strings.HasPrefix(low, p) {
			return ""
		}
	}
	if m := wrappedRe.FindStringSubmatch(raw); m != nil && m[1] == m[2] {
		return ""
	}
	line := strings.Join(strings.Fields(tagRe.ReplaceAllString(raw, " ")), " ")
	if line == "" {
		return raw
	}
	if isSlashCommand(line) {
		return ""
	}
	return line
}

// isSlashCommand is "/model" or "/compact keep the tests", never a path like
// "/Users/test/api.json what is this".
func isSlashCommand(line string) bool {
	first, rest, _ := strings.Cut(line, " ")
	if rest != "" && rootDirs[first] {
		return false
	}
	return strings.HasPrefix(first, "/") && !strings.Contains(first[1:], "/")
}

var rootDirs = map[string]bool{
	"/tmp": true, "/Users": true, "/home": true, "/etc": true, "/var": true, "/opt": true,
	"/usr": true, "/private": true, "/Volumes": true, "/dev": true, "/bin": true, "/sbin": true,
	"/Library": true, "/Applications": true, "/System": true,
}

func Truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

// FormatLastAIOutput formats the last AI output and the user turn that prompted it.
func FormatLastAIOutput(msgs []Message) string {
	if len(msgs) == 0 {
		return "(no messages)"
	}
	lastAIIdx := -1
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Speaker != "You" {
			lastAIIdx = i
			break
		}
	}
	if lastAIIdx < 0 {
		m := msgs[len(msgs)-1]
		return "▸ " + m.Speaker + "\n" + Truncate(m.Text, 2000)
	}

	start := lastAIIdx
	for i := lastAIIdx - 1; i >= 0; i-- {
		if msgs[i].Speaker == "You" {
			start = i
			break
		}
	}

	var b strings.Builder
	lastSpeaker := ""
	for i := start; i <= lastAIIdx; i++ {
		m := msgs[i]
		if m.Speaker != lastSpeaker {
			if b.Len() > 0 {
				b.WriteString("\n\n")
			}
			b.WriteString("▸ ")
			b.WriteString(m.Speaker)
			b.WriteByte('\n')
			lastSpeaker = m.Speaker
		} else {
			b.WriteString("\n\n")
		}
		b.WriteString(Truncate(m.Text, 2000))
	}
	return b.String()
}
