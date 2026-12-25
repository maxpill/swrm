// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package hooks

import (
	"strings"
	"testing"
	"time"
)

func frobPolicy(t *testing.T) *Policy {
	t.Helper()
	return policyOf(t, Rule{ID: "no-frob", Decision: Deny, Match: []string{"frob *"}})
}

// A comment runs nothing, and neither does what git searches for.
func TestCommentsAndGitPatternsAreNotCommands(t *testing.T) {
	p := frobPolicy(t)
	for _, cmd := range []string{
		"# Install deps (frob install -r x.txt)\nuv sync",
		"# don't call frob; frob is wrapped\nfvm frob test",
		"uv sync # not frob; frob x would bypass uv",
		"ls\t# a | frob x",
		"ls;# a; frob x",
		"(\n  # one; frob x\n  ls\n)",
		"x=$(\n# one; frob x\nls)",
		`git grep -nE "fvm|frob test"`,
		`git grep -e'a|frob x' -- src`,
		`git -C /r grep 'a; frob x'`,
		`git log --grep "a; frob x"`,
		`git log -S'a; frob x' --format="%h|frob x"`,
		`grep -nE "fvm|frob test" .`,
	} {
		wantDecision(t, p, cmd, Allow)
	}
}

// What a shell may still run stays visible.
func TestCommentAndGitPatternMaskingFailsClosed(t *testing.T) {
	p := frobPolicy(t)
	for _, cmd := range []string{
		"# a comment\nfrob x",
		"ls # a\\\nfrob x",
		"ls # it's\nfrob x",
		"echo a#b; frob x",
		`ls foo\ #bar; frob x`,
		"ls \\\n#bar; frob x",
		"ls (#i)foo; frob x",
		"ls (a)#; frob x",
		"ls (a|#b); frob x",
		"ls (a| #b); frob x",
		"echo $(( 1 + #c )); frob x",
		"echo ${#x}; frob x",
		"echo $#; frob x",
		"echo \"# \"; frob x",
		"echo '#'; frob x",
		"ls # $(\nfrob x",
		`git grep -O'less; frob x' a`,
		`git grep -nO"less; frob x" a`,
		`git grep --open-files-in-pager='less; frob x' a`,
		`git grep --open 'less; frob x' a`,
		`git grep '-Oless; frob x' a`,
		`git grep "--open-files-in-pager=less; frob x" a`,
		`git -c core.pager='less; frob x' log`,
		`git grep "a" && frob x`,
		`git grep "$(frob x)"`,
		`git log --grep 'a; b' | frob x`,
		"git grep a <<X\nb; frob x\nX",
		"git log <<'X'\nb; frob x\nX",
	} {
		wantDecision(t, p, cmd, Deny)
	}
}

func TestMoreRunnersAreSeenThrough(t *testing.T) {
	p := frobPolicy(t)
	for cmd, want := range map[string]Decision{
		"timeout 300 frob test":                        Deny,
		"gtimeout 300 frob test":                       Deny,
		"gtimeout -k 5 --signal=KILL 300 frob test":    Deny,
		"mise exec -- frob test":                       Deny,
		"mise x node@20 python@3 -- frob test":         Deny,
		"mise -C /r -q exec -j 4 node@20 -- frob test": Deny,
		"mise --cd /r x --env prod -- sudo frob test":  Deny,
		"mise exec node@20 -c 'frob test'":             Deny,
		"mise x --command 'ls; frob test'":             Deny,
		"direnv exec . frob test":                      Deny,
		"direnv exec /a/b env A=b frob test":           Deny,
		"sudo direnv exec '/a b' frob test":            Deny,
		"mise run frob test":                           Allow,
		"mise use frob test":                           Allow,
		"mise exec frob test":                          Allow,
		"mise exec frob -- ls":                         Allow,
		"direnv allow frob test":                       Allow,
		"direnv exec frob test":                        Allow,
		"fvm exec frob test":                           Allow,
		"gtimeout 300 ls frob test":                    Allow,
	} {
		wantDecision(t, p, cmd, want)
	}
}

// A launcher that hands the rest to a shell must not double the walk: a hook that outruns its timeout lets the tool run.
func TestChainedLaunchersStayCheap(t *testing.T) {
	p := frobPolicy(t)
	for _, launcher := range []string{"watch ", "ssh h ", "eval ", "sudo watch "} {
		for _, tc := range []struct {
			n    int
			tail string
			want Decision
		}{{8, "ls", Allow}, {8, "frob x", Deny}, {14, "ls", Allow}, {15, "frob x", Deny}, {40, "ls", Deny}} {
			cmd := strings.Repeat(launcher, tc.n) + tc.tail
			start := time.Now()
			got := p.Evaluate("claude", cmd).Decision
			if d := time.Since(start); d > raceSlowdown*time.Second {
				t.Errorf("%d × %q took %v", tc.n, launcher, d)
			}
			if got != tc.want {
				t.Errorf("%d × %q before %q: %s, want %s", tc.n, launcher, tc.tail, got, tc.want)
			}
		}
	}
}
