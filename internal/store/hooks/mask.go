// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package hooks

import (
	"regexp"
	"slices"
	"strings"
	"sync"
)

// Commands that treat a quoted literal (quoteOwners) or a heredoc body (heredocOwners) as data; under any other it may run.
var (
	dataOwners    = []string{"cat", "tee", "echo", "printf", "grep", "rg", "pgrep", "pkill", "sed", "jq"}
	quoteOwners   = append(slices.Clone(dataOwners), "git grep", "git log")
	heredocOwners = append(slices.Clone(dataOwners), "python", "python3", "node", "ruby", "perl")
)

// pagerFlag is `git grep -O[PROGRAM]` or --open-files-in-pager, clustered and abbreviated forms included.
var pagerFlag = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`(?:^|\s)(?:-[A-Za-z0-9]*O|--op)`) })

// plainTail is all that may follow `<<'X'` on its line: nothing, or plain redirections.
var plainTail = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`^(?:\s*(?:[0-9]*(?:>>?|<|<<-?|>\|)|&>>?|[0-9]*[<>]&)\s*` +
		"(?:'[^'\\n]*'|\"[^\"$`\\\\\\n]*\"|[\\w./~+:@,=%-]+))*[ \\t]*$")
})

type scanFrame struct {
	dq       bool // inside "…"
	dqInert  bool // inside "…" whose plain text is data
	sub      bool // inside $( … )
	depth    int  // open ( inside this command frame
	cmdStart int  // where the current simple command begins

	// The current command's name and first argument, once both are complete.
	// Recomputing them over the whole prefix at every quote would be quadratic, and a hook that outruns
	// the vendor's timeout lets the tool run.
	ownerAt    int
	ownerTries int
	ownerDone  bool
	ownerName  string
	ownerArg   string

	// Whether the command has a pagerFlag before pagerAt, scanned once for the same reason.
	pager   bool
	pagerAt int
}

// maxOwnerTries bounds the prefix normalizations per command; a command whose
// words are still incomplete after that many quotes masks nothing.
const maxOwnerTries = 8

type pendingHeredoc struct {
	delim    string
	strip    bool // <<-: tabs before the terminator are ignored
	maskable bool
	expands  bool // unquoted delimiter: the body is masked only when it holds no $ or `
}

// maskLiterals blanks comments and inert literals (same length) so separators are found only outside them; input it cannot parse is returned as is.
func maskLiterals(cmd string) string {
	out := []byte(cmd)
	if _, ok := scanLiterals(cmd, out); !ok {
		return cmd
	}
	return string(out)
}

// listPieces cuts cmd at its top-level separators; nil for one command or input it cannot parse.
func listPieces(cmd string) []string {
	cuts, ok := scanLiterals(cmd, nil)
	if !ok || len(cuts) == 0 {
		return nil
	}
	var pieces []string
	start := 0
	for _, k := range append(cuts, len(cmd)) {
		if p := strings.TrimSpace(cmd[start:k]); p != "" {
			pieces = append(pieces, p)
		}
		start = k + 1
	}
	return pieces
}

// scanLiterals blanks comments and inert literals into out (nil only scans) and returns the top-level separators.
func scanLiterals(s string, out []byte) (cuts []int, ok bool) {
	stack := []scanFrame{{}}
	var pending []pendingHeredoc
	escaped := -1 // where the last backslash pair ended
	for i := 0; i < len(s); {
		f := &stack[len(stack)-1]
		c := s[i]
		if f.dq {
			switch {
			case c == '\\':
				if f.dqInert {
					blank(out, i, min(i+2, len(s)))
				}
				i += 2
			case c == '"':
				stack = stack[:len(stack)-1]
				i++
			case c == '$' && at(s, i+1) == '(':
				if end := skipArithmetic(s, i); end > 0 {
					i = end
					continue
				}
				stack = append(stack, scanFrame{sub: true, cmdStart: i + 2})
				i += 2
			case c == '$' && at(s, i+1) == '{':
				if i = skipBraces(s, i); i < 0 {
					return nil, false
				}
			case c == '`':
				if i = closeBacktick(s, i); i < 0 {
					return nil, false
				}
			default:
				if f.dqInert {
					out[i] = 'x'
				}
				i++
			}
			continue
		}
		switch {
		case c == '\\':
			i += 2
			escaped = i
		case c == '\'':
			end := strings.IndexByte(s[i+1:], '\'')
			if end < 0 {
				return nil, false
			}
			end += i + 1
			if out != nil && f.inert(s, i, quoteOwners) {
				blank(out, i+1, end)
			}
			i = end + 1
		case c == '"':
			stack = append(stack, scanFrame{dq: true, dqInert: out != nil && f.inert(s, i, quoteOwners)})
			i++
		case c == '`':
			if i = closeBacktick(s, i); i < 0 {
				return nil, false
			}
		case c == '$' && at(s, i+1) == '(':
			if end := skipArithmetic(s, i); end > 0 {
				i = end
				continue
			}
			stack = append(stack, scanFrame{sub: true, cmdStart: i + 2})
			i += 2
		case c == '$' && at(s, i+1) == '"':
			stack = append(stack, scanFrame{dq: true, dqInert: out != nil && f.inert(s, i, quoteOwners)})
			i += 2
		case c == '$' && at(s, i+1) == '\'':
			j := i + 2
			for j < len(s) && s[j] != '\'' {
				if s[j] == '\\' {
					j++
				}
				j++
			}
			if j >= len(s) {
				return nil, false
			}
			i = j + 1
		case c == '$' && at(s, i+1) == '{':
			if i = skipBraces(s, i); i < 0 {
				return nil, false
			}
		case c == '#' && (i == 0 || strings.IndexByte(" \t\n;&|()", s[i-1]) >= 0):
			end := len(s)
			if k := strings.IndexByte(s[i:], '\n'); k >= 0 {
				end = i + k
			}
			// `foo\ #x` is one word, and in an open parenthesis zsh may read `#` as part of a glob: those stay visible.
			glob := f.depth > 0 && strings.Contains(s[i:end], ")") || i > 0 && (s[i-1] == '(' || s[i-1] == ')')
			if out != nil && !glob && escaped != i {
				blank(out, i, end)
			}
			i = end
		case c == '<' && at(s, i+1) == '<':
			if at(s, i+2) == '<' {
				i += 3
				continue
			}
			h, next, ok := parseHeredocOp(s, i, f, out != nil)
			if !ok {
				return nil, false
			}
			pending = append(pending, h)
			i = next
		case c == '\n':
			f.cmdStart = i + 1
			if len(pending) > 0 {
				end, ok := readHeredocs(s, out, i, pending)
				if !ok {
					return nil, false
				}
				pending, i = nil, end
				continue
			}
			if len(stack) == 1 && f.depth == 0 {
				cuts = append(cuts, i)
			}
			i++
		case c == ';', c == '|' && at(s, i-1) != '>', c == '&' && at(s, i-1) != '>' && at(s, i-1) != '<' && at(s, i+1) != '>':
			f.cmdStart = i + 1
			if len(stack) == 1 && f.depth == 0 {
				cuts = append(cuts, i)
			}
			i++
		case c == '(':
			f.depth++
			f.cmdStart = i + 1
			i++
		case c == ')':
			switch {
			case f.depth > 0:
				f.depth--
				f.cmdStart = i + 1
			case f.sub:
				stack = stack[:len(stack)-1]
			}
			i++
		default:
			i++
		}
	}
	return cuts, len(stack) == 1 && len(pending) == 0
}

func at(s string, i int) byte {
	if i < 0 || i >= len(s) {
		return 0
	}
	return s[i]
}

func blank(out []byte, from, to int) {
	for k := from; k < to; k++ {
		out[k] = 'x'
	}
}

// closeBacktick returns the index after the backtick pair opening at i, or -1.
func closeBacktick(s string, i int) int {
	for j := i + 1; j < len(s); j++ {
		switch s[j] {
		case '\\':
			j++
		case '`':
			return j + 1
		}
	}
	return -1
}

// skipBraces returns the index after the ${…} opening at i, or -1 if it is unterminated.
func skipBraces(s string, i int) int {
	return skipTo(s, i+2, '}')
}

// skipParens returns the index after the `)` closing the `(` before j, or -1.
func skipParens(s string, j int) int {
	return skipTo(s, j, ')')
}

// skipTo scans from j to the unquoted closer, stepping over quotes and nested ${…}, $(…) and backticks.
func skipTo(s string, j int, closer byte) int {
	depth := 0
	for j < len(s) {
		switch c := s[j]; {
		case c == '\\':
			j += 2
		case c == '\'':
			end := strings.IndexByte(s[j+1:], '\'')
			if end < 0 {
				return -1
			}
			j += end + 2
		case c == '"':
			if j = skipDouble(s, j+1); j < 0 {
				return -1
			}
		case c == '`':
			if j = closeBacktick(s, j); j < 0 {
				return -1
			}
		case c == '$' && at(s, j+1) == '{':
			if j = skipBraces(s, j); j < 0 {
				return -1
			}
		case c == '$' && at(s, j+1) == '(':
			if j = skipParens(s, j+2); j < 0 {
				return -1
			}
		case closer == ')' && c == '(':
			depth++
			j++
		case c == closer && depth > 0:
			depth--
			j++
		case c == closer:
			return j + 1
		default:
			j++
		}
	}
	return -1
}

// skipDouble returns the index after the `"` closing the string whose body starts at j, or -1.
func skipDouble(s string, j int) int {
	for j < len(s) {
		switch c := s[j]; {
		case c == '\\':
			j += 2
		case c == '"':
			return j + 1
		case c == '`':
			if j = closeBacktick(s, j); j < 0 {
				return -1
			}
		case c == '$' && at(s, j+1) == '{':
			if j = skipBraces(s, j); j < 0 {
				return -1
			}
		case c == '$' && at(s, j+1) == '(':
			if j = skipParens(s, j+2); j < 0 {
				return -1
			}
		default:
			j++
		}
	}
	return -1
}

// maxArithmetic bounds the look-ahead for a `$((…))`, so a run of unclosed ones is not quadratic.
const maxArithmetic = 512

// skipArithmetic returns the index after `$((…))` at i, or -1 when i is not one.
func skipArithmetic(s string, i int) int {
	if at(s, i+2) != '(' {
		return -1
	}
	if end := skipParens(s[:min(len(s), i+maxArithmetic)], i+2); end >= 2 && s[end-2] == ')' {
		return end
	}
	return -1
}

// parseHeredocOp reads the `<<[-]WORD` at i and returns the index after WORD.
func parseHeredocOp(s string, i int, f *scanFrame, mask bool) (pendingHeredoc, int, bool) {
	h := pendingHeredoc{}
	j := i + 2
	if at(s, j) == '-' {
		h.strip = true
		j++
	}
	for at(s, j) == ' ' || at(s, j) == '\t' {
		j++
	}
	var delim strings.Builder
	quoted := false
	for j < len(s) && strings.IndexByte(" \t\n;&|<>()", s[j]) < 0 {
		switch c := s[j]; {
		case c == '\'' || c == '"':
			end := strings.IndexByte(s[j+1:], c)
			if end < 0 {
				return h, 0, false
			}
			delim.WriteString(s[j+1 : j+1+end])
			j += end + 2
			quoted = true
		case c == '\\':
			if j+1 >= len(s) || s[j+1] == '\n' {
				return h, 0, false
			}
			delim.WriteByte(s[j+1])
			j += 2
			quoted = true
		case c == '$' && (at(s, j+1) == '\'' || at(s, j+1) == '"'):
			return h, 0, false
		default:
			delim.WriteByte(c)
			j++
		}
	}
	if delim.Len() == 0 {
		return h, 0, false
	}
	eol := strings.IndexByte(s[j:], '\n')
	if eol < 0 {
		eol = len(s) - j
	}
	h.delim = delim.String()
	h.expands = !quoted
	h.maskable = mask && f.inert(s, i, heredocOwners) && plainTail().MatchString(s[j:j+eol])
	return h, j, true
}

// readHeredocs blanks the maskable pending bodies after the newline at nl and returns the index of the newline after the last terminator.
func readHeredocs(s string, out []byte, nl int, pending []pendingHeredoc) (int, bool) {
	rangeStart, pos := nl, nl+1
	for _, h := range pending {
		for {
			if pos > len(s) {
				return 0, false
			}
			eol := strings.IndexByte(s[pos:], '\n')
			last := eol < 0
			if last {
				eol = len(s)
			} else {
				eol += pos
			}
			line := s[pos:eol]
			if h.strip {
				line = strings.TrimLeft(line, "\t")
			}
			if line == h.delim {
				if h.maskable && (!h.expands || !strings.ContainsAny(s[rangeStart:pos], "$`")) {
					blank(out, rangeStart, pos)
				}
				rangeStart, pos = eol, eol+1
				break
			}
			if last {
				return 0, false
			}
			pos = eol + 1
		}
	}
	return rangeStart, true
}

// inert reports whether the simple command written up to i treats its literals as data.
func (f *scanFrame) inert(s string, i int, owners []string) bool {
	name, arg, ok := f.owner(s, i)
	switch {
	case !ok:
		return false
	case name == "git":
		// Messages, pathspecs and patterns are data; `git -c …` never reaches here.
		if arg == "grep" && f.opensPager(s, i) {
			return false
		}
		return slices.Contains([]string{"commit", "commit-tree", "tag", "stash", "merge", "notes"}, arg) || slices.Contains(owners, "git "+arg)
	case name == "gh" || name == "glab":
		// Titles and bodies are data; `gh api`, `gh alias` and extensions can run commands.
		return slices.Contains([]string{"pr", "issue", "release", "discussion", "gist"}, arg)
	case name == "rg":
		// ripgrep runs the command named by --pre and --hostname-bin.
		text := s[f.cmdStart:i]
		return slices.Contains(owners, name) && !strings.Contains(text, "--pre") && !strings.Contains(text, "--hostname-bin")
	}
	return slices.Contains(owners, name)
}

// opensPager reports whether the literal at i can be the program `git grep -O` runs.
func (f *scanFrame) opensPager(s string, i int) bool {
	if f.pagerAt < f.cmdStart {
		f.pager, f.pagerAt = false, f.cmdStart
	}
	f.pager = f.pager || pagerFlag().MatchString(s[f.pagerAt:i])
	f.pagerAt = i
	return f.pager || strings.HasPrefix(strings.TrimLeft(s[i:min(i+3, len(s))], `$"'`), "-")
}

// owner returns the name and first argument of the command written up to i.
func (f *scanFrame) owner(s string, i int) (name, arg string, ok bool) {
	if f.ownerAt != f.cmdStart {
		f.ownerAt, f.ownerTries, f.ownerDone = f.cmdStart, 0, false
	}
	if f.ownerDone {
		return f.ownerName, f.ownerArg, true
	}
	if f.ownerTries >= maxOwnerTries {
		return "", "", false
	}
	f.ownerTries++
	written, _ := commandWords(s[f.cmdStart:i])
	// A quoted word holding a separator is a script (`ssh host 'a && b'`), not a command name.
	if len(written) > 0 && strings.ContainsAny(unquoteWord(written[0]), ";&|\n") && unquoteWord(written[0]) != written[0] {
		return "", "", false
	}
	words := strings.SplitN(normalizeCommand(s[f.cmdStart:i]), " ", 3)
	name = words[0]
	if len(words) > 1 {
		arg = words[1]
	}
	// A third word means the first two ended at a blank and cannot change.
	if len(words) == 3 {
		f.ownerDone, f.ownerName, f.ownerArg = true, name, arg
	}
	return name, arg, true
}
