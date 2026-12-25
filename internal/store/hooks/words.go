// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package hooks

import (
	"regexp"
	"strconv"
	"strings"
	"sync"
	"unicode"
)

// ifsVariable is built on first use: only a command that names IFS needs it.
var ifsVariable = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`\$\{IFS\}|\$IFS\b`) })

// splitWords splits on blanks and newlines outside quotes, `$(…)` and
// backticks, keeping each word's quotes, so `X="a b" rm` and `R=$(fvm x) rm`
// are an assignment and a command, not `b"` or `x)` run as a command.
func splitWords(s string) []string {
	var words []string
	var cur strings.Builder
	var quote rune
	escaped, tick, dollar := false, false, false
	depth := 0 // open $( … ) parentheses
	for _, r := range s {
		afterDollar := dollar
		dollar = false
		switch {
		case escaped:
			escaped = false
		case r == '\\' && quote != '\'':
			escaped = true
		case quote != 0:
			if r == quote {
				quote = 0
			}
		case r == '\'' || r == '"':
			quote = r
		case r == '`':
			tick = !tick
		case r == '(' && (afterDollar || depth > 0):
			depth++
		case r == ')' && depth > 0:
			depth--
		case depth > 0 || tick:
		case r == '$':
			dollar = true
		case r == ' ' || r == '\t' || r == '\n':
			if cur.Len() > 0 {
				words = append(words, cur.String())
				cur.Reset()
			}
			continue
		case (r == '<' || r == '>') && strings.Trim(cur.String(), "0123456789&<>") != "":
			// `reboot>/dev/null`: the operator ends the word; `2>&1` keeps its fd.
			words = append(words, cur.String())
			cur.Reset()
		}
		cur.WriteRune(r)
	}
	if cur.Len() > 0 {
		words = append(words, cur.String())
	}
	return words
}

// commandName is how the shell finds a word: quotes and backslashes do not
// change it (`r""m`, `\rm`, `$'\x72m'`), nor does a path (`/bin/rm`), nor, on
// a case-insensitive filesystem, all-caps case (`RM`; a capitalised `Reboot` is prose).
func commandName(word string) string {
	w := unquoteWord(word)
	if i := strings.LastIndexByte(w, '/'); i >= 0 && i < len(w)-1 {
		w = w[i+1:]
	}
	if strings.ContainsFunc(w, unicode.IsLower) {
		return w
	}
	return strings.ToLower(w)
}

// collapseBlanks turns each run of spaces and tabs into one space, without a regex.
func collapseBlanks(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if c := s[i]; c != ' ' && c != '\t' {
			b.WriteByte(c)
		} else if i == 0 || s[i-1] != ' ' && s[i-1] != '\t' {
			b.WriteByte(' ')
		}
	}
	return b.String()
}

func normalizeCommand(command string) string {
	n, _ := normalizeWords(command)
	return n
}

// normalizeWords joins line continuations, collapses blanks ($IFS is one),
// drops leading assignments, redirections and prefix words (with their flags),
// and reduces the command word to the name the shell looks up. It also returns
// the scripts prefix words hand to a shell (`env -S`, `su -c`, `watch`).
func normalizeWords(command string) (string, []string) {
	words, scripts := commandWords(command)
	if len(words) == 0 {
		return "", scripts
	}
	words[0] = commandName(words[0])
	if words[0] == "git" {
		words = gitSubcommand(words, false)
	}
	return strings.Join(words, " "), scripts
}

// commandWords is normalizeWords up to the command word, which is still as written.
func commandWords(command string) ([]string, []string) {
	s := strings.ReplaceAll(command, "\\\n", "")
	if strings.Contains(s, "IFS") {
		s = ifsVariable().ReplaceAllString(s, " ")
	}
	s = strings.TrimSpace(collapseBlanks(s))
	words := splitWords(s)
	var scripts []string
	prefixed := false
	for len(words) > 0 {
		w := words[0]
		// `env "A=b" cmd`: env and sudo parse assignments after quote removal.
		if assignment.MatchString(w) || prefixed && assignment.MatchString(unquoteWord(w)) {
			words = words[1:]
			continue
		}
		if m := redirection.FindStringSubmatch(w); m != nil {
			words = words[1:]
			if m[1] == "" && len(words) > 0 {
				words = words[1:] // `> file`: the target is the next word
			}
			continue
		}
		if alts := braceAlternatives(w); alts != nil {
			words = append(alts, words[1:]...)
			continue
		}
		pw, ok := prefixWords[commandName(w)]
		if !ok || lookupOnly(commandName(w), words[1:]) {
			break
		}
		var found []string
		orig, before := words, pw
		if pw.sub != nil {
			before.positional, before.dashed = 0, false
		}
		words, found = skipPrefixArgs(before, words[1:])
		if pw.sub != nil {
			k := subcommand(pw.sub, words)
			if k == 0 {
				words = orig // `uv pip install`: not a runner
				break
			}
			var more []string
			words, more = skipPrefixArgs(pw, words[k:])
			found = append(found, more...)
		}
		prefixed = true
		scripts = append(scripts, found...)
		if pw.shell && len(words) > 0 {
			scripts = append(scripts, unquoteAll(words))
		}
	}
	return words, scripts
}

// braceAlternatives expands a word's innermost unquoted `{a,b}`: `{reboot,}` runs `reboot`.
func braceAlternatives(w string) []string {
	end := strings.IndexByte(w, '}')
	if end < 0 || strings.ContainsAny(w, `'"\`) {
		return nil
	}
	start := strings.LastIndexByte(w[:end], '{')
	if start < 0 || start > 0 && w[start-1] == '$' || !strings.Contains(w[start:end], ",") {
		return nil
	}
	var out []string
	for _, alt := range strings.Split(w[start+1:end], ",") {
		if s := w[:start] + alt + w[end+1:]; s != "" {
			out = append(out, s)
		}
	}
	return out
}

func unquoteAll(words []string) string {
	out := make([]string, len(words))
	for i, w := range words {
		out[i] = unquoteWord(w)
	}
	return strings.Join(out, " ")
}

// unquoteWord removes quotes and backslashes the way the shell does, decoding $'…'.
func unquoteWord(w string) string {
	var b strings.Builder
	for i := 0; i < len(w); i++ {
		switch c := w[i]; {
		case c == '\\':
			if i+1 < len(w) {
				i++
				b.WriteByte(w[i])
			}
		case c == '\'':
			end := strings.IndexByte(w[i+1:], '\'')
			if end < 0 {
				b.WriteString(w[i+1:])
				return b.String()
			}
			b.WriteString(w[i+1 : i+1+end])
			i += end + 1
		case c == '"':
			for i++; i < len(w) && w[i] != '"'; i++ {
				if w[i] == '\\' && i+1 < len(w) && strings.IndexByte("$`\"\\", w[i+1]) >= 0 {
					i++
				}
				b.WriteByte(w[i])
			}
		case c == '$' && at(w, i+1) == '\'':
			end := i + 2
			for end < len(w) && w[end] != '\'' {
				if w[end] == '\\' {
					end++
				}
				end++
			}
			b.WriteString(ansiDecode(w[i+2 : min(end, len(w))]))
			i = end
		case c == '$' && at(w, i+1) == '"':
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

// ansiDecode expands the escapes of a `$'…'` string.
func ansiDecode(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+1 >= len(s) {
			b.WriteByte(s[i])
			continue
		}
		i++
		switch c := s[i]; {
		case strings.IndexByte("abeEfnrtv", c) >= 0:
			b.WriteByte(map[byte]byte{'a': 7, 'b': 8, 'e': 27, 'E': 27, 'f': 12, 'n': 10, 'r': 13, 't': 9, 'v': 11}[c])
		case c == 'x' || c == 'u' || c == 'U':
			width := map[byte]int{'x': 2, 'u': 4, 'U': 8}[c]
			n := 0
			for n < width && i+1+n < len(s) && strings.IndexByte("0123456789abcdefABCDEF", s[i+1+n]) >= 0 {
				n++
			}
			v, _ := strconv.ParseUint(s[i+1:i+1+n], 16, 32)
			if c == 'x' {
				b.WriteByte(byte(v))
			} else {
				b.WriteRune(rune(v))
			}
			i += n
		case c >= '0' && c <= '7':
			n := 1
			for n < 3 && i+n < len(s) && s[i+n] >= '0' && s[i+n] <= '7' {
				n++
			}
			v, _ := strconv.ParseUint(s[i:i+n], 8, 32)
			b.WriteByte(byte(v))
			i += n - 1
		case strings.IndexByte(`\'"?`, c) >= 0:
			b.WriteByte(c)
		default:
			b.WriteByte('\\')
			b.WriteByte(c)
		}
	}
	return b.String()
}

func unquote(s string) string {
	if len(s) >= 3 && strings.HasPrefix(s, "$'") && s[len(s)-1] == '\'' {
		return ansiDecode(s[2 : len(s)-1])
	}
	if len(s) >= 2 && (s[0] == '\'' || s[0] == '"') && s[len(s)-1] == s[0] {
		return s[1 : len(s)-1]
	}
	return s
}
