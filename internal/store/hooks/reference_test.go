// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package hooks

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// referenceEvaluate re-runs the whole analysis for every pattern.
// analysis re-run for every pattern. It is the oracle the single-walk
// implementation must agree with, verdict for verdict.
func referenceEvaluate(p *Policy, cliID, command string) Verdict {
	for _, tier := range []Decision{Deny, Ask, Allow} {
		for _, r := range p.Rules {
			if r.Decision != tier {
				continue
			}
			if len(r.Targets) > 0 && !slices.Contains(r.Targets, cliID) {
				continue
			}
			for _, pat := range r.Match {
				re, err := compile(pat, r.MatchType)
				if err != nil {
					continue
				}
				if referenceMatchesDepth(re, command, "", 0, tier != Allow, singleCommand(pat, r.MatchType)) {
					return Verdict{Decision: tier, RuleID: r.ID, Message: r.Message}
				}
			}
		}
	}
	return Verdict{Decision: Allow}
}

func referenceMatchesDepth(re *regexp.Regexp, command, mask string, depth int, normalize, single bool) bool {
	return referenceMatches(re, command, mask, depth, normalize, single, true)
}

func referenceMatches(re *regexp.Regexp, command, mask string, depth int, normalize, single, split bool) bool {
	// A one-command glob never matches a list, nor its respellings n, u and g:
	// it tries the list's top-level pieces instead.
	var pieces []string
	if mask == "" && split {
		pieces = listPieces(command)
	}
	whole := !single || pieces == nil
	if whole && re.MatchString(command) {
		return true
	}
	if depth > maxMatchDepth {
		// Nesting this deep is not a command anyone types; for a deny or ask
		// rule (normalize) it fails closed rather than letting it through.
		return normalize
	}
	var scripts []string
	if pieces == nil {
		scripts = wrappedScripts(command)
	}
	if normalize {
		n, launched := normalizeWords(command)
		if pieces == nil {
			scripts = append(scripts, launched...)
		}
		if n != "" {
			if n != command {
				if whole && re.MatchString(n) {
					return true
				}
				if pieces == nil {
					scripts = append(scripts, wrappedScripts(n)...)
				}
			}
			if u := unquoteAll(splitWords(n)); u != n {
				if whole && re.MatchString(u) {
					return true
				}
				if pieces == nil {
					scripts = append(scripts, wrappedScripts(u)...)
				}
			}
			if pieces == nil {
				scripts = append(scripts, findExecs(n)...)
			}
			for _, g := range gitWithoutConfig(n) {
				if whole && re.MatchString(g) {
					return true
				}
			}
		}
	}
	for _, script := range scripts {
		if referenceMatchesDepth(re, script, "", depth+1, normalize, single) {
			return true
		}
	}
	if !split {
		return false
	}
	if mask == "" {
		mask = maskLiterals(command)
	}
	locs := separators.FindAllStringIndex(mask, -1)
	start, last, piped := 0, "", false
	walked := make([]bool, len(pieces))
	for k := 0; k <= len(locs); k++ {
		end := len(command)
		if k < len(locs) {
			end = locs[k][0]
		}
		piece := command[start:end]
		if seg := strings.TrimSpace(piece); seg != "" {
			lo := start + strings.Index(piece, seg)
			if seg != command && referenceMatchesDepth(re, seg, mask[lo:lo+len(seg)], depth+1, normalize, single) {
				return true
			}
			if i := slices.Index(pieces, seg); i >= 0 {
				walked[i] = true
			}
			if normalize && piped && bareShell(seg) {
				// `echo '…' | sh`: what the left side prints is a script.
				for _, printed := range printedScripts(last) {
					if referenceMatchesDepth(re, printed, "", depth+1, normalize, single) {
						return true
					}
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
		if !walked[i] && referenceMatches(re, p, "", depth+1, normalize, single, false) {
			return true
		}
	}
	return false
}

// equivalencePatterns cover globs, regexes, trailing ` *`, and the rule shapes
// real policies use.
var equivalencePatterns = []struct{ pat, typ string }{
	{"rm -rf /*", "glob"}, {"rm -rf *", "glob"}, {"rm -fr *", "glob"}, {"rm *", "glob"},
	{"dd *of=/dev/sd*", "glob"}, {"mkfs*", "glob"}, {"reboot", "glob"}, {"reboot *", "glob"},
	{"shutdown *", "glob"}, {"flutter *", "glob"}, {"pip install*", "glob"},
	{"python3 -m pip install*", "glob"}, {"git push --force *", "glob"}, {"git push * -f", "glob"},
	{"git push +*", "glob"}, {"gh repo delete *", "glob"}, {"git status*", "glob"}, {"ls*", "glob"},
	{"curl * | sh", "glob"}, {"sudo *", "glob"}, {"echo *", "glob"}, {"*", "glob"},
	{`git push( .*)? -[A-Za-z]*f[A-Za-z]*( .*)?`, "regex"}, {`rm\s+-[a-z]*r[a-z]*f.*`, "regex"},
	{`(curl|wget) .*\| *(ba)?sh`, "regex"}, {`.*npm (i|install).*`, "regex"},
}

// equivalenceRegexps are equivalencePatterns compiled once: the corpus asks for
// them thousands of times.
var equivalenceRegexps = sync.OnceValue(func() []*regexp.Regexp {
	out := make([]*regexp.Regexp, len(equivalencePatterns))
	for i, p := range equivalencePatterns {
		re, err := compile(p.pat, p.typ)
		if err != nil {
			panic(err)
		}
		out[i] = re
	}
	return out
})

// guardCorpus is every string literal in this package's tests: the commands
// the suite already reasons about, plus the patterns and messages around them.
func guardCorpus(t testing.TB) []string {
	files, err := filepath.Glob("*_test.go")
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	var out []string
	fset := token.NewFileSet()
	for _, f := range files {
		file, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING {
				if s, err := strconv.Unquote(lit.Value); err == nil && s != "" && !seen[s] {
					seen[s] = true
					out = append(out, s)
				}
			}
			return true
		})
	}
	return out
}

// referenceBlanks is the regex that collapseBlanks must agree with.
var referenceBlanks = regexp.MustCompile(`[ \t]+`)

func agreeWithReference(t testing.TB, cmd string) {
	if got, want := collapseBlanks(cmd), referenceBlanks.ReplaceAllString(cmd, " "); got != want {
		t.Fatalf("collapseBlanks(%q) = %q, regex %q", cmd, got, want)
	}
	for _, normalize := range []bool{false, true} {
		set := newCandidateSet(cmd, normalize)
		for i, p := range equivalencePatterns {
			re := equivalenceRegexps()[i]
			single := singleCommand(p.pat, p.typ)
			if got, want := set.match(re, normalize, single), referenceMatchesDepth(re, cmd, "", 0, normalize, single); got != want {
				t.Fatalf("%q against %q (normalize=%v): candidates %v, reference %v", cmd, p.pat, normalize, got, want)
			}
		}
	}
}

// FuzzCandidatesAgreeWithReference checks the whole corpus in a plain go test too.
func FuzzCandidatesAgreeWithReference(f *testing.F) {
	corpus := guardCorpus(f)
	if len(corpus) < 300 {
		f.Fatalf("corpus has %d strings; the test files moved?", len(corpus))
	}
	for _, s := range corpus {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, cmd string) {
		if len(cmd) > 4096 {
			return
		}
		agreeWithReference(t, cmd)
	})
}
