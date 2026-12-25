// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package hooks

import (
	"regexp"
	"slices"
	"strings"
)

// separators split a compound command into the commands it runs, including
// backgrounded (`&`) and substituted (`$(…)`, backticks, `<(…)`) ones. Quoting
// is ignored: a separator inside quotes only adds a segment, which can tighten
// a verdict but never loosen it.
var separators = regexp.MustCompile("\\n|;|&&|\\|\\||\\||&|\\$\\(|\\(|\\)|`")

// shellNames are the shells `NAME -c '…'` and `NAME <<< '…'` hand a script to.
var shellNames = []string{"bash", "sh", "zsh", "dash", "ksh", "ash", "fish", "csh", "tcsh"}

// shellWrapper captures the script of `bash -c '…'`, flags and option
// arguments before the -c included.
var shellWrapper = regexp.MustCompile(`(?s)^(?:\S*/)?(?:` + strings.Join(shellNames, "|") + `)\s+(?:\S+\s+)*?-[a-zA-Z]*c[a-zA-Z]*\s+(?:--\s+)?(.+)$`)

// commandCandidates holds, per mode, every string a pattern is tested against
// for one command: the whole command, the script of a shell wrapper and each
// segment — a whole-string pattern otherwise never sees `echo hi && rm -rf /`
// or `bash -c 'rm -rf /'`. In the normalize mode (deny and ask) each candidate
// is also tried with its prefix words, assignments, path and odd whitespace
// stripped (`sudo /bin/rm  -rf /`). Allow rules skip that: widening
// `git status*` to `sudo git status` would grant what nobody wrote.
//
// The sets are built once per command, not once per pattern, so a long heredoc is walked once for all patterns.
type commandCandidates struct {
	command        string
	raw, normalize *candidateSet
}

func (c *commandCandidates) match(re *regexp.Regexp, normalize, single bool) bool {
	set := &c.raw
	if normalize {
		set = &c.normalize
	}
	if *set == nil {
		*set = newCandidateSet(c.command, normalize)
	}
	return (*set).match(re, normalize, single)
}

// singleCommand: a glob naming no separator matches one command, never a list (`git push && rm -f x`).
func singleCommand(pattern, matchType string) bool {
	return matchType != "regex" && !strings.ContainsAny(pattern, ";&|\n")
}

type candidateSet struct {
	list     []string
	all, one []bool // list[i] is tried by every pattern; by a one-command glob (a list's pieces, never the list)
	seen     map[string]int
	deep     bool           // the walk passed maxMatchDepth somewhere
	walked   map[string]int // each whole string walked → the greatest depth it was walked at
}

func newCandidateSet(command string, normalize bool) *candidateSet {
	c := &candidateSet{seen: map[string]int{}, walked: map[string]int{}}
	c.walk(command, "", 0, normalize)
	return c
}

func (c *candidateSet) match(re *regexp.Regexp, normalize, single bool) bool {
	// Nesting this deep is not a command anyone types; for a deny or ask rule
	// (normalize) it fails closed rather than letting it through.
	if c.deep && normalize {
		return true
	}
	tried := c.all
	if single {
		tried = c.one
	}
	for i, s := range c.list {
		if tried[i] && re.MatchString(s) {
			return true
		}
	}
	return false
}

func (c *candidateSet) add(s string, all, one bool) {
	if i, ok := c.seen[s]; ok {
		c.all[i] = c.all[i] || all
		c.one[i] = c.one[i] || one
		return
	}
	c.seen[s] = len(c.list)
	c.list = append(c.list, s)
	c.all = append(c.all, all)
	c.one = append(c.one, one)
}

var (
	assignment    = regexp.MustCompile(`(?s)^[A-Za-z_][A-Za-z0-9_]*=`)
	redirection   = regexp.MustCompile(`^(?:[0-9]*|&)(?:>>|>&|>\||<>|<<<|<<|<&|>|<)(.*)$`)
	evalCommand   = regexp.MustCompile(`(?s)^eval\s+(.+)$`)
	hereString    = regexp.MustCompile(`(?s)^(?:(?:\S*/)?(?:` + strings.Join(shellNames, "|") + `)\b|(?:source|\.)\s)[^<]*<<<\s*(.+)$`)
	maxMatchDepth = 16
)

// walk carries mask (command with inert literals blanked; "" computes it) down to segments.
func (c *candidateSet) walk(command, mask string, depth int, normalize bool) {
	c.walkIn(command, mask, depth, normalize, true)
}

// walkIn is walk; split false skips cutting the string into segments, for a list piece whose segments its list's walk already visited.
func (c *candidateSet) walkIn(command, mask string, depth int, normalize, split bool) {
	// Only a fresh string is cut: a segment holds no top-level cut, and alone it loses its heredoc context.
	var pieces []string
	if mask == "" {
		// `watch watch … ls` hands every suffix on at every level: a walk from
		// the same depth or deeper already found all this one would.
		if at, ok := c.walked[command]; ok && at >= depth {
			return
		}
		c.walked[command] = depth
		if split {
			pieces = listPieces(command)
		}
	}
	one := pieces == nil // n, u and g respell command: lists exactly when it is
	c.add(command, true, one)
	if depth > maxMatchDepth {
		c.deep = true
		return
	}
	if c.deep && normalize {
		return // already a match for every rule
	}
	// A list's scripts come from its pieces, each read as its own command.
	var scripts []string
	if one {
		scripts = wrappedScripts(command)
	}
	if normalize {
		n, launched := normalizeWords(command)
		if one {
			scripts = append(scripts, launched...)
		}
		if n != "" {
			if n != command {
				c.add(n, true, one)
				if one {
					scripts = append(scripts, wrappedScripts(n)...)
				}
			}
			if u := unquoteAll(splitWords(n)); u != n {
				c.add(u, true, one)
				if one {
					scripts = append(scripts, wrappedScripts(u)...)
				}
			}
			if one {
				scripts = append(scripts, findExecs(n)...)
			}
			for _, g := range gitWithoutConfig(n) {
				c.add(g, true, one)
			}
		}
	}
	for _, script := range scripts {
		c.walk(script, "", depth+1, normalize)
	}
	if !split {
		return
	}
	if mask == "" {
		mask = maskLiterals(command)
	}
	locs := separators.FindAllStringIndex(mask, -1)
	start, last, piped := 0, "", false
	walked := make([]bool, len(pieces)) // a piece the mask left whole is walked as a segment
	for k := 0; k <= len(locs); k++ {
		end := len(command)
		if k < len(locs) {
			end = locs[k][0]
		}
		piece := command[start:end]
		if seg := strings.TrimSpace(piece); seg != "" {
			lo := start + strings.Index(piece, seg)
			if seg != command {
				c.walk(seg, mask[lo:lo+len(seg)], depth+1, normalize)
			}
			if i := slices.Index(pieces, seg); i >= 0 {
				walked[i] = true
			}
			if normalize && piped && bareShell(seg) {
				// `echo '…' | sh`: what the left side prints is a script.
				for _, printed := range printedScripts(last) {
					c.walk(printed, "", depth+1, normalize)
				}
			}
			last, piped = seg, false
		}
		if k < len(locs) {
			piped = piped || command[locs[k][0]:locs[k][1]] == "|"
			start = locs[k][1]
		}
	}
	for i, p := range pieces {
		if !walked[i] {
			c.walkIn(p, "", depth+1, normalize, false)
		}
	}
}
