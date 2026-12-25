// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package hooks

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
)

func policyOf(t *testing.T, rules ...Rule) *Policy {
	t.Helper()
	p := &Policy{}
	for _, r := range rules {
		if err := p.Add(r); err != nil {
			t.Fatal(err)
		}
	}
	return p
}

// wantDecision asserts the verdict through both evaluators: they must agree.
func wantDecision(t *testing.T, p *Policy, cmd string, want Decision) {
	t.Helper()
	if got := p.Evaluate("claude", cmd).Decision; got != want {
		t.Errorf("Evaluate %q: got %s, want %s", cmd, got, want)
	}
	if got := p.Explain("claude", cmd).Verdict.Decision; got != want {
		t.Errorf("Explain %q: got %s, want %s", cmd, got, want)
	}
	if got := referenceEvaluate(p, "claude", cmd).Decision; got != want {
		t.Errorf("reference %q: got %s, want %s", cmd, got, want)
	}
}

func TestTrailingSpaceStarMatchesTheBareCommand(t *testing.T) {
	for _, c := range []struct {
		pattern, cmd string
		match        bool
	}{
		{"flutter *", "flutter", true},
		{"flutter *", "flutter run", true},
		{"flutter *", "flutter  run -d x", true},
		{"flutter *", "flutter\nrun", false},
		{"flutter *", "flutterx", false},
		{"flutter *", "dart", false},
		{"flutter*", "flutter", true},
		{"flutter*", "flutterx", true},
		{"git push --force*", "git push --force", true},
		{"rm -rf /*", "rm -rf /", true},
		{"rm -rf /*", "rm -rf", false},
		{"* *", "x", true},
		{"a * b *", "a x b", true},
		{"a * b *", "a x b y", true},
		{"a * b *", "a b", false},
	} {
		re, err := compile(c.pattern, "glob")
		if err != nil {
			t.Fatal(err)
		}
		if got := re.MatchString(c.cmd); got != c.match {
			t.Errorf("%q vs %q: got %v, want %v", c.pattern, c.cmd, got, c.match)
		}
	}
}

func TestTrailingSpaceStarAppliesToEveryDecisionAndBothEvaluators(t *testing.T) {
	for _, d := range []Decision{Deny, Ask, Allow} {
		p := policyOf(t, Rule{ID: "r", Decision: d, Match: []string{"flutter *"}})
		for _, cmd := range []string{"flutter", "flutter run", "sudo flutter", "echo hi && flutter"} {
			wantDecision(t, p, cmd, d)
		}
		wantDecision(t, p, "dart run", Allow)
	}
}

func TestQuotedLiteralsAreNotCommands(t *testing.T) {
	p := policyOf(t, Rule{ID: "no-flutter", Decision: Deny, Match: []string{"flutter *"}})
	for _, cmd := range []string{
		"cat <<'EOF' > f.md\nuse `flutter run` here\nEOF",
		"echo 'use `flutter run`'",
		"git commit -m \"$(cat <<'EOF'\nfix: mention flutter run\nEOF\n)\"",
		"git commit -m \"$(cat <<'EOF'\nflutter run is slow\n\n- flutter run; flutter test\nEOF\n)\"",
		"gh pr create --body \"$(cat <<'EOF'\n## Summary\nflutter run\nEOF\n)\" --title x",
		"python3 - <<'EOF'\nprint('see `flutter run`')\nEOF",
		"cat <<\"EOF\"\n$(flutter run)\nEOF",
		"cat <<\\EOF >> notes.md\n$(flutter run); flutter run\nEOF",
		"cat <<-'EOF'\n\t`flutter run`\n\tEOF",
		"cat <<'A' <<'B'\n`flutter run`\nA\n`flutter run`\nB",
		"tee out.txt <<'EOF'\na; flutter run\nEOF",
		"sudo cat <<'EOF' 2>&1\nx && flutter run\nEOF",
		"rg 'foo|flutter run' lib",
		"grep -E 'a;flutter run' f",
		"echo 'a' 'b|flutter run' && ls",
		"printf '%s\\n' 'flutter run; done'",
		"cat <<< 'x; flutter run'",
		"ls\ncat <<'EOF'\nflutter run\nEOF\nls",
		"x=$(cat <<'EOF'\nflutter run\nEOF\n)",
		"ruby <<'EOF'\nputs `flutter run`\nEOF",
		"echo \"$(echo ')\" ; flutter run ; echo ')\"", // the ' opens a literal inside $( )
		"echo \"a; flutter build\"",
		"echo \"a\\\"; flutter run\"",
		"grep -E \"foo|flutter run\" f",
		"printf '%s\\n' \"a && flutter run\"",
		"git commit -m 'feat(flutter): add screen'",
		"git commit -m \"feat(flutter): add screen\"",
		"git commit -am \"fix: build\nflutter run passes\"",
		"command -v flutter",
		"command -V flutter",
		"command -pv flutter",
		"command -p -v flutter",
		"pgrep -fl \"flutter_tools|flutter test\"",
		"pkill -f 'flutter_tools|flutter run'",
		"sed -n '/x/p; /flutter run/p' f",
		"sed -e \"s/a/b/;s/flutter run/x/\" f",
		"jq -r '.a | \"flutter run\"' f",
	} {
		wantDecision(t, p, cmd, Allow)
	}
}

// Every one of these runs flutter, however the quotes look.
func TestLiteralMaskingFailsClosed(t *testing.T) {
	p := policyOf(t, Rule{ID: "no-flutter", Decision: Deny, Match: []string{"flutter *"}})
	for _, cmd := range []string{
		"echo \"<<'X'\"\nflutter run\nX",
		"bash <<'EOF'\nflutter run\nEOF",
		"cat <<EOF\n`flutter run`\nEOF",
		"cat <<EOF\n$(flutter run)\nEOF",
		"cat <<'EOF' | bash\nflutter run\nEOF",
		"cat <<'EOF'; flutter run\nx\nEOF",
		"cat <<'EOF' && flutter run\nx\nEOF",
		"cat <<'EOF' $(flutter run)\nx\nEOF",
		"cat <<'EOF'\nx\nEOF\nflutter run",
		"cat <<'EOF'\nx\nEOF flutter run\nflutter run",
		"echo 'x'; flutter run",
		"echo 'x' && flutter run",
		"echo 'x'\nflutter run",
		"echo 'unterminated\nflutter run",
		"cat <<'EOF'\nunterminated\nflutter run",
		"sh -c 'echo a; flutter run'",
		"# don't\nflutter run",
		"ssh host 'echo a; flutter run'",
		"find . -name 'a' -exec sh -c 'flutter run' \\;",
		"xargs sh -c 'a; flutter run'",
		"eval 'echo a; flutter run'",
		"watch 'echo a; flutter run'",
		"echo \"it's\" ; flutter run ; echo 'x'",
		"echo \"`flutter run`\"",
		"echo \"$(flutter run)\" 'x'",
		"echo $'a\\'b'; flutter run",
		"echo 'a' | bash <<'EOF'\nflutter run\nEOF",
		"python3 - <<'EOF' | sh\nflutter run\nEOF",
		"cat <<'EOF' > f.md; flutter run\nbody\nEOF",
		"rg --pre 'x; flutter run' y .",
		"echo 'a'`flutter run`",
		"echo \"$(flutter run)\"",
		"echo \"a $(b; flutter run) c\"",
		"git commit -m \"$(flutter run)\"",
		"git commit -m \"`flutter run`\"",
		"git commit -m 'x'; flutter run",
		"git -c core.editor=x commit -m \"a; flutter run\"",
		"bash -c \"a; flutter run\"",
		"ssh host \"a; flutter run\"",
		"x 'a'; flutter run",
		"command flutter run",
		"command -p flutter run",
		"command -- -v; flutter run",
		"pgrep -f x; flutter run",
		"pkill -f 'x' && flutter run",
		"sed 's/a/b/' f | flutter run",
		"jq . f\nflutter test",
		"sed \"$(flutter run)\" f",
	} {
		wantDecision(t, p, cmd, Deny)
	}
}

func TestMaskLiteralsKeepsLengthAndStructure(t *testing.T) {
	for cmd, want := range map[string]string{
		"echo 'a;b'":                       "echo 'xxx'",
		"echo 'a;b' && ls":                 "echo 'xxx' && ls",
		"cat <<'EOF'\nx;y\nEOF\nls":        "cat <<'EOF'xxxxxEOF\nls",
		"cat <<'EOF'\nx;y\nEOF":            "cat <<'EOF'xxxxxEOF",
		"cat <<-'EOF'\n\tx\n\tEOF":         "cat <<-'EOF'xxxx\tEOF",
		"cat <<'A' <<'B'\na\nA\nb\nB":      "cat <<'A' <<'B'xxxAxxxB",
		"cat <<< 'a;b'":                    "cat <<< 'xxx'",
		"ssh h 'a;b'":                      "ssh h 'a;b'",
		"bash -c 'a;b'":                    "bash -c 'a;b'",
		"echo \"it's\" 'a;b'":              "echo \"xxxx\" 'xxx'",
		"echo 'a;b":                        "echo 'a;b",
		"cat <<'EOF'\nnever closed":        "cat <<'EOF'\nnever closed",
		"cat <<EOF\na;b\nEOF":              "cat <<EOFxxxxxEOF",
		"cat <<EOF\na;$x\nEOF":             "cat <<EOF\na;$x\nEOF",
		"git tag -a v1 -m 'a;b'":           "git tag -a v1 -m 'xxx'",
		"git -C /r commit -m 'a;b'":        "git -C /r commit -m 'xxx'",
		"gh pr create --body 'a;b'":        "gh pr create --body 'xxx'",
		"gh api 'a;b'":                     "gh api 'a;b'",
		"cat <<'EOF' | sh\na;b\nEOF":       "cat <<'EOF' | sh\na;b\nEOF",
		"echo a#b 'c;d'":                   "echo a#b 'xxx'",
		"# it's\necho 'c;d'":               "xxxxxx\necho 'xxx'",
		"ls # a;b":                         "ls xxxxx",
		"ls # a\\\nfoo":                    "ls xxxx\nfoo",
		"ls # é;ż\nfoo":                    "ls xxxxxxx\nfoo",
		"echo \"# a;b\" '# c'":             "echo \"xxxxx\" 'xxx'",
		"ssh h '# a;b'":                    "ssh h '# a;b'",
		"ls foo\\ #a;b":                    "ls foo\\ #a;b",
		"ls (#i)a;b":                       "ls (#i)a;b",
		"ls (a| #b);c":                     "ls (a| #b);c",
		"ls # 'x\necho 'a;b":               "ls # 'x\necho 'a;b",
		"git grep -n 'a;b' c 'd;e'":        "git grep -n 'xxx' c 'xxx'",
		"git grep -O 'a;b' c 'd;e'":        "git grep -O 'a;b' c 'd;e'",
		"git grep 'a;b' '-Oc;d' 'e;f'":     "git grep 'xxx' '-Oc;d' 'xxx'",
		"git grep $\"-Oa;b\"":              "git grep $\"-Oa;b\"",
		"git log --grep='a;b'":             "git log --grep='xxx'",
		"git log <<'X'\na;b\nX":            "git log <<'X'\na;b\nX",
		"git show 'a;b'":                   "git show 'a;b'",
		"echo $'a\\'b;c' 'd;e'":            "echo $'a\\'b;c' 'xxx'",
		"echo \"$(echo 'a;b')\"":           "echo \"$(echo 'xxx')\"",
		"echo \"a 'b;c' d\"":               "echo \"xxxxxxxxx\"",
		"echo \"a;$(b;c)d\"":               "echo \"xx$(b;c)x\"",
		"ssh h \"a;b\"":                    "ssh h \"a;b\"",
		"git commit -m 'a;b'":              "git commit -m 'xxx'",
		"git -c x=y commit -m 'a;b'":       "git -c x=y commit -m 'a;b'",
		"git push 'a;b'":                   "git push 'a;b'",
		"echo ${x:-1} 'a;b'":               "echo ${x:-1} 'xxx'",
		"echo ${x:-'a'} 'a;b'":             "echo ${x:-'a'} 'xxx'",
		"echo ${x:-'a'":                    "echo ${x:-'a'",
		"echo `a 'b` 'c;d'":                "echo `a 'b` 'xxx'",
		"rg --pre 'a;b' x":                 "rg --pre 'a;b' x",
		"rg 'a;b' x":                       "rg 'xxx' x",
		"echo 'a' | cat 'b;c'":             "echo 'x' | cat 'xxx'",
		"time sudo -u x env A=b cat 'a;b'": "time sudo -u x env A=b cat 'xxx'",
		"x=$(cat 'a;b') ls":                "x=$(cat 'xxx') ls",
		"pgrep -f 'a|b'":                   "pgrep -f 'xxx'",
		"pkill -f \"a|b\" ; ls":            "pkill -f \"xxx\" ; ls",
		"sed 's/a/b/; p' f":                "sed 'xxxxxxxxx' f",
		"jq '.a | .b' f":                   "jq 'xxxxxxx' f",
	} {
		got := maskLiterals(cmd)
		if len(got) != len(cmd) {
			t.Errorf("%q: length changed", cmd)
		}
		if got != want {
			t.Errorf("maskLiterals(%q)\n got  %q\n want %q", cmd, got, want)
		}
	}
}

func TestQuotedAndEscapedArgumentsAreSeenThrough(t *testing.T) {
	p := policyOf(t,
		Rule{ID: "no-gh-delete", Decision: Deny, Match: []string{"gh repo delete *"}},
		Rule{ID: "ask-pip", Decision: Ask, Match: []string{"pip install*"}},
		Rule{ID: "no-smash", Decision: Deny, Match: []string{"smash -rf /*"}},
	)
	for cmd, want := range map[string]Decision{
		`gh repo "delete" x`:                 Deny,
		`gh "repo" 'delete' x`:               Deny,
		`gh repo d\elete x`:                  Deny,
		`gh repo $'delete' x`:                Deny,
		`gh repo "del"ete x`:                 Deny,
		`pip "install" requests`:             Ask,
		`pip install "requests"`:             Ask,
		`sudo pip "install" requests`:        Ask,
		`smash -rf "/"`:                      Deny,
		`smash '-rf' /`:                      Deny,
		`s\mash -rf /`:                       Deny,
		`$'smash' -rf /`:                     Deny,
		`$'\x73mash' -rf /`:                  Deny,
		`$'\163mash' -rf /`:                  Deny,
		`smash${IFS}-rf${IFS}/`:              Deny,
		`smash$IFS-rf$IFS/`:                  Deny,
		`sudo smash${IFS}-rf${IFS}/`:         Deny,
		`echo hi; s"m"ash -rf /`:             Deny,
		`bash "-c" 'smash -rf /'`:            Deny,
		`gh repo list`:                       Allow,
		`gh repo view "delete-me"`:           Allow,
		`echo "gh repo delete x"`:            Allow,
		`echo 'smash -rf /'`:                 Allow,
		`printf '%s' "pip install"`:          Allow,
		`echo $IFSX smash`:                   Allow,
		"git commit -m \"gh repo delete x\"": Allow,
	} {
		wantDecision(t, p, cmd, want)
	}
}

func TestLauncherWrappersAreSeenThrough(t *testing.T) {
	p := policyOf(t, Rule{ID: "no-smash", Decision: Deny, Match: []string{"smash -rf /*"}})
	for _, cmd := range []string{
		"arch -arm64 smash -rf /",
		"arch -x86_64 smash -rf /",
		"arch -arm64e smash -rf /",
		"sudo arch -arm64 smash -rf /",
		"watch smash -rf /",
		"watch -n 1 smash -rf /",
		"watch -n1 smash -rf /",
		"watch --interval 2 smash -rf /",
		"watch 'smash -rf /'",
		"watch 'ls; smash -rf /'",
		"watch cat 'a;smash -rf /'",
		"script -q /dev/null cat 'a;smash -rf /'",
		"cat <<'EOF'\nEOF\nsmash -rf /\nEOF",
		"echo 'smash -rf /' | (sh)",
		"echo 'smash -rf /' | { sh; }",
		"script -q /dev/null smash -rf /",
		"script -q out.log smash -rf /",
		"script -q -c 'smash -rf /' /dev/null",
		"env -S 'smash -rf /'",
		"env -S'smash -rf /'",
		"env --split-string='smash -rf /'",
		"env --split-string 'smash -rf /'",
		"env -S 'FOO=1 smash -rf /'",
		"env -i -S 'ls; smash -rf /'",
		"flock /tmp/l -c 'smash -rf /'",
		"flock -c 'smash -rf /' /tmp/l",
		"flock --command 'smash -rf /' /tmp/l",
		"flock -w 5 /tmp/l -c 'ls; smash -rf /'",
		"flock /tmp/l smash -rf /",
		"su -c 'smash -rf /'",
		"su root -c 'smash -rf /'",
		"su - root -c 'smash -rf /'",
		"su -c 'smash -rf /' root",
		"su --command='smash -rf /'",
		"sudo su -c 'smash -rf /'",
		"fish -c 'smash -rf /'",
		"dash -c 'smash -rf /'",
		"ksh -c 'smash -rf /'",
		"ash -c 'smash -rf /'",
		"csh -c 'smash -rf /'",
		"tcsh -c 'smash -rf /'",
		"/usr/bin/fish -c 'echo a; smash -rf /'",
		"fish <<< 'smash -rf /'",
		"find . -exec smash -rf / \\;",
		"find . -exec smash -rf / {} +",
		"find . -execdir smash -rf / ';'",
		"find . -ok smash -rf / \\;",
		"find . -okdir smash -rf / \\;",
		"find . -name x -exec ls {} \\; -exec smash -rf / \\;",
		"find . -exec sh -c 'smash -rf /' \\;",
		"sudo find . -exec smash -rf / \\;",
		"find . -exec 'smash' -rf / \\;",
		"echo 'smash -rf /' | sh",
		"echo 'smash -rf /' | bash",
		"echo 'smash -rf /' | bash -s",
		"echo smash -rf / | sh",
		"echo \"smash -rf /\" | sudo sh",
		"echo -e 'ls\\nsmash -rf /' | sh",
		"echo -n 'smash -rf /' | zsh",
		"printf '%s' 'smash -rf /' | bash",
		"printf 'smash -rf /\\n' | sh",
		"printf '%s\\n' 'ls' 'smash -rf /' | bash",
		"ls | echo 'smash -rf /' | sh",
		"echo hi; echo 'smash -rf /' | sh -",
		"echo 'smash -rf /' |\nsh",
		"echo 'smash -rf /' |& sh",
		"echo 'smash -rf /' | bash -x -s",
		"echo 'smash -rf /' | bash -o pipefail -s",
		strings.Repeat("eval ", 20) + "smash -rf /",
		"eval eval eval 'eval \"smash -rf /\"'",
	} {
		wantDecision(t, p, cmd, Deny)
	}
	for _, cmd := range []string{
		"echo 'smash -rf /' | cat",
		"echo 'smash -rf /' | tee out",
		"echo 'smash -rf /' | grep smash",
		"echo 'smash -rf /' > out; sh",
		"echo 'smash -rf /' ; sh",
		"echo 'smash -rf /' && sh",
		"echo 'smash -rf /' | sh deploy.sh",
		"echo hi | sh",
		"cat f | sh",
		"watch -n 1 ls",
		"env -S 'ls -la'",
		"flock /tmp/l -c 'ls'",
		"su -c 'ls' root",
		"find . -name smash -exec ls {} \\;",
		"find . -exec echo smash \\;",
		"arch -arm64 ls",
		"script -q /dev/null ls",
		"echo smash",
	} {
		wantDecision(t, p, cmd, Allow)
	}
}

func TestMoreLauncherWrappersAreSeenThrough(t *testing.T) {
	p := policyOf(t, Rule{ID: "no-smash", Decision: Deny, Match: []string{"smash -rf /*"}})
	for _, cmd := range []string{
		"bash -c -- 'smash -rf /'",
		"sh -ec -- 'smash -rf /'",
		"busybox smash -rf /",
		"unbuffer smash -rf /",
		"unbuffer -p smash -rf /",
		"fakeroot smash -rf /",
		"fakeroot -- smash -rf /",
		"fakeroot -l lib.so smash -rf /",
		"fakeroot --faked /bin/faked smash -rf /",
		"taskset 0x1 smash -rf /",
		"taskset -c 0 smash -rf /",
		"chroot / smash -rf /",
		"chroot --userspec=a:b / smash -rf /",
		"chroot --userspec a:b / smash -rf /",
	} {
		wantDecision(t, p, cmd, Deny)
	}
	got, ok, err := ExtractCommand(adapter.HookPayloadPreToolUse, []byte(`{"tool_input":{"command":["bash","-c","--","smash -rf /"]}}`))
	if err != nil || !ok || got != "smash -rf /" {
		t.Errorf("bash -c --: got (%q, %v, %v)", got, ok, err)
	}
}

// Masking must not rescan the whole prefix at every quote: many quoted paths would make a hook outrun its timeout.
func TestManyQuotedLiteralsStayCheap(t *testing.T) {
	p := policyOf(t, Rule{ID: "no-flutter", Decision: Deny, Match: []string{"flutter *"}})
	var add, glued strings.Builder
	add.WriteString("git add")
	glued.WriteString("x")
	for i := range 2000 {
		fmt.Fprintf(&add, " 'src/file %d.dart'", i)
		glued.WriteString("'a;b'")
	}
	for _, cmd := range []string{add.String(), glued.String(), "echo " + glued.String()} {
		start := time.Now()
		p.Evaluate("claude", cmd)
		if d := time.Since(start); d > raceSlowdown*time.Second {
			t.Errorf("%d-byte command took %v", len(cmd), d)
		}
	}
	wantDecision(t, p, add.String()+"; flutter run", Deny)
}

// Past maxMatchDepth a deny or ask rule matches (it fails closed), and deep
// nesting must stay cheap.
func TestDeepNestingFailsClosedAndStaysCheap(t *testing.T) {
	p := policyOf(t, Rule{ID: "no-smash", Decision: Deny, Match: []string{"smash -rf /*"}})
	cmd := "smash -rf /"
	for i := 0; i < 9; i++ {
		cmd = "bash -c " + `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "$", `\$`).Replace(cmd) + `"`
	}
	wantDecision(t, p, cmd, Deny)
}

func TestExtractCommandUnwrapsEveryShell(t *testing.T) {
	for _, sh := range shellNames {
		got, ok, err := ExtractCommand(adapter.HookPayloadPreToolUse, []byte(`{"tool_input":{"command":["`+sh+`","-c","smash -rf /"]}}`))
		if err != nil || !ok || got != "smash -rf /" {
			t.Errorf("%s -c: got (%q, %v, %v)", sh, got, ok, err)
		}
	}
}

// Allow rules keep matching raw text: unquoting or stripping prefix words for
// them would grant what nobody wrote.
func TestAllowRulesStayRaw(t *testing.T) {
	p := policyOf(t, Rule{ID: "git-ok", Decision: Allow, Match: []string{"git status *"}})
	for cmd, want := range map[string]string{
		"git status":          "git-ok",
		"git status -s":       "git-ok",
		`git "status"`:        "",
		`git status "-s"`:     "git-ok",
		`sudo git status -s`:  "",
		`env -S 'git status'`: "",
	} {
		if got := p.Evaluate("claude", cmd).RuleID; got != want {
			t.Errorf("Evaluate %q: rule %q, want %q", cmd, got, want)
		}
	}
}

func FuzzGuardNeverPanics(f *testing.F) {
	for _, seed := range []string{
		"cat <<'EOF'\nx\nEOF", "echo 'a;b' | sh", "$'\\x", "${IFS", "\"$(", "<<", "<<-'", "find -exec", "su -c", "env -S",
		"echo \"`", "cat <<'A' <<'B'\n", "$((1<<2))", "'", "\\", "# '", "arch -", "watch -n",
	} {
		f.Add(seed)
	}
	p := &Policy{Rules: []Rule{
		{ID: "d", Decision: Deny, Match: []string{"smash *"}},
		{ID: "a", Decision: Ask, Match: []string{"ask *"}},
		{ID: "ok", Decision: Allow, Match: []string{"ls *"}},
	}}
	f.Fuzz(func(t *testing.T, cmd string) {
		if m := maskLiterals(cmd); len(m) != len(cmd) {
			t.Fatalf("mask changed the length of %q", cmd)
		}
		a, b := p.Evaluate("claude", cmd), p.Explain("claude", cmd).Verdict
		if a.Decision != b.Decision || a.RuleID != b.RuleID {
			t.Fatalf("%q: Evaluate %+v, Explain %+v", cmd, a, b)
		}
	})
}

func TestGuardSeesThroughShellModifiersAndExpansion(t *testing.T) {
	p := policyOf(t,
		Rule{ID: "system-halt", Decision: Deny, Match: []string{"reboot *", "reboot"}},
		Rule{ID: "no-pip", Decision: Deny, Match: []string{"pip install*"}},
	)
	for _, cmd := range []string{
		"env -P /sbin reboot",
		"arch -arch arm64 reboot",
		"arch -e FOO=1 reboot",
		"arch -d FOO reboot",
		"noglob reboot",
		"nocorrect pip install x",
		"coproc reboot",
		"coproc job { reboot; }",
		"function f { reboot; }; f",
		"trap 'reboot' EXIT",
		"trap -- 'reboot' EXIT",
		"source /dev/stdin <<< 'reboot'",
		". /dev/stdin <<< 'reboot'",
		"echo x | xargs -i reboot",
		"echo x | xargs --replace reboot",
		"echo x | xargs -J % reboot",
		"echo reboot | xargs -0 sh -c",
		"repeat 1 reboot",
		"reboot>/dev/null",
		"sudo reboot</dev/null",
		"{reboot,}",
		"{reb,x}oot",
		"- reboot",
	} {
		wantDecision(t, p, cmd, Deny)
	}
	for _, cmd := range []string{
		"arch -arm64e ls",
		"echo '{reboot,}'",
		"echo ${reboot}",
		"git log a->reboot",
		"ls 2>&1",
		"echo x | xargs -0 ls",
		"trap - EXIT",
	} {
		wantDecision(t, p, cmd, Allow)
	}
}

func TestWrappersAndRunnersAreSeenThrough(t *testing.T) {
	p := policyOf(t,
		Rule{ID: "no-smash", Decision: Deny, Match: []string{"smash -rf /*"}},
		Rule{ID: "uv-pip", Decision: Deny, Match: []string{"pip install*"}},
		Rule{ID: "uv-venv", Decision: Deny, Match: []string{"python -m venv*"}},
		Rule{ID: "force", Decision: Deny, Match: []string{"git push --force*"}},
	)
	for _, cmd := range []string{
		"nsenter -t 1 -m -p smash -rf /",
		"unshare -m --propagation private smash -rf /",
		"runuser -u x smash -rf /",
		"runuser -l x -c 'smash -rf /'",
		"runuser - x -c 'smash -rf /'",
		"systemd-run -p X=y --unit u smash -rf /",
		"run0 -u x smash -rf /",
		"pkexec --user x smash -rf /",
		"setpriv --reuid 1 smash -rf /",
		"sandbox-exec -p '(version 1)' smash -rf /",
		"strace -o out -e trace=write -f smash -rf /",
		"parallel -j 4 -k 'cd {}; smash -rf /' ::: a",
		"proxychains4 -f cfg smash -rf /",
		"torsocks smash -rf /",
		"eatmydata smash -rf /",
		"xvfb-run -a smash -rf /",
		"ssh m1 'sudo smash -rf /'",
		"ssh -o X=y host smash -rf /",
		"ssh -J j -p 22 m1 'cd /; smash -rf /'",
		"env \"PATH=/x:$PATH\" smash -rf /",
		"sudo \"A=1\" smash -rf /",
		"uv run smash -rf /",
		"uv run --with x smash -rf /",
		"uv --directory d run smash -rf /",
		"uv tool run smash -rf /",
		"uvx smash -rf /",
		"poetry run smash -rf /",
		"npx smash -rf /",
		"npx -c 'smash -rf /'",
		"npm exec -- smash -rf /",
		"pnpm dlx smash -rf /",
		"yarn exec smash -rf /",
		"bunx smash -rf /",
		"op run --env-file x -- smash -rf /",
		"dotenvx run -f .env -- smash -rf /",
		"fd -e go -x smash -rf /",
		"fd . -X smash -rf / \\;",
		"uv run pip install x",
		"uv run python -m venv x",
		"uv run --with x python -m venv .venv",
		"uvx pip install x",
		"poetry run pip install x",
		"git -C /x push --force",
		"git --no-pager push --force origin",
		"git -C /x --git-dir=/y/.git push --force",
	} {
		wantDecision(t, p, cmd, Deny)
	}
	for _, cmd := range []string{
		"uv pip install x",
		"uv venv",
		"uv run pytest -q",
		"npm run build",
		"npm exec -- eslint .",
		"pnpm install",
		"ssh m1 uptime",
		"strace -f -o out ls",
		"parallel -j4 echo {} ::: a b",
		"unshare -r id",
		"fd -e go -x gofmt -l",
		"git push origin main",
		"git -C /x status",
		"git --version",
	} {
		wantDecision(t, p, cmd, Allow)
	}
}

func TestQuotedDataIsNotACommand(t *testing.T) {
	p := policyOf(t, Rule{ID: "no-flutter", Decision: Deny, Match: []string{"flutter *"}})
	for _, cmd := range []string{
		"cat > README.md <<EOF\n# Setup\nflutter run\nEOF",
		"cat <<EOF\n- flutter test\nEOF",
		"git commit -m \"$(cat <<EOF\nfix\nflutter run\nEOF\n)\"",
		"gh pr create --title x --body 'a\nflutter run'",
		"gh pr comment 1 --body \"x\nflutter run\"",
		"gh pr create --body-file - <<'EOF'\nflutter test\nEOF",
		"git tag -a v1 -m 'a\nflutter run'",
		"git stash push -m 'wip; flutter run'",
		"git -C /r commit -m 'a; flutter run'",
		"uv run python - <<'EOF'\nprint('flutter run')\nEOF",
	} {
		wantDecision(t, p, cmd, Allow)
	}
	for _, cmd := range []string{
		"cat <<EOF\nx\n$(flutter run)\nEOF",
		"gh pr create --body \"$(flutter run)\"",
		"gh api -X POST x; flutter run",
		"gh alias set x 'a; flutter run'",
		"git tag -m \"$(flutter run)\" v1",
		"git -C /r push; flutter run",
		"uv run flutter run",
		"ssh m1 'cd x && flutter build'",
	} {
		wantDecision(t, p, cmd, Deny)
	}
}

// A word ends at a newline and keeps `$(…)` whole, so `R=$(fvm flutter …)` is an assignment, not a `flutter` command.
func TestWordsEndAtNewlinesAndKeepSubstitutionsWhole(t *testing.T) {
	for cmd, want := range map[string]string{
		"S=/tmp/x\nfvm flutter test a_test.dart": "fvm flutter test a_test.dart",
		"R=$(fvm flutter --version)":             "",
		"R=$(fvm flutter --version) ls -l":       "ls -l",
		"R=`fvm flutter --version` ls":           "ls",
		"R=$(a $(b c) d) ls":                     "ls",
		"R=$(echo ')') ls":                       "ls",
		"R=\"$(fvm flutter --version)\" ls":      "ls",
		"X=1\nflutter run":                       "flutter run",
	} {
		if got := normalizeCommand(cmd); got != want {
			t.Errorf("normalizeCommand(%q) = %q, want %q", cmd, got, want)
		}
	}
	p := policyOf(t, Rule{ID: "no-flutter", Decision: Deny, Match: []string{"flutter *"}})
	for _, cmd := range []string{
		"S=/tmp/x\nfvm flutter test a_test.dart",
		"R=$(fvm flutter --version)",
		"R=`fvm flutter --version`",
		"R=$(fvm flutter --version) && echo $R",
	} {
		wantDecision(t, p, cmd, Allow)
	}
	for _, cmd := range []string{
		"X=1\nflutter run",
		"R=$(flutter --version)",
		"R=`flutter --version`",
		"R=$(fvm x) flutter run",
		"R=$(echo a\nflutter run)",
	} {
		wantDecision(t, p, cmd, Deny)
	}
}

// Prose split out of a quoted message must not read as a command: `commit-tree
// -m` is a message, and a capitalised word is folded only when it is all caps.
func TestCapitalisedProseIsNotACommand(t *testing.T) {
	p := policyOf(t,
		Rule{ID: "no-flutter", Decision: Deny, Match: []string{"flutter *"}},
		Rule{ID: "system-halt", Decision: Deny, Match: []string{"reboot *", "reboot"}},
	)
	for _, cmd := range []string{
		"git commit-tree HEAD^{tree} -m \"wip; flutter run\"",
		"git commit-tree -p HEAD -m 'a; flutter run' abc",
		"curl -d \"status: done; Reboot required\" https://x",
		"curl -d \"note; Flutter run\" https://x",
		"some-tool --msg 'done.\nReboot when ready'",
	} {
		wantDecision(t, p, cmd, Allow)
	}
	for _, cmd := range []string{
		"git commit-tree -m \"$(flutter run)\" abc",
		"git commit-tree -m x abc; flutter run",
		"REBOOT",
		"/SBIN/REBOOT",
		"SUDO REBOOT",
		"FLUTTER RUN",
		"echo hi; REBOOT",
	} {
		wantDecision(t, p, cmd, Deny)
	}
	if got := commandName("Reboot"); got != "Reboot" {
		t.Errorf("commandName(Reboot) = %q", got)
	}
	if got := commandName(`/BIN/"RM"`); got != "rm" {
		t.Errorf(`commandName(/BIN/"RM") = %q`, got)
	}
}

// Masking stops at `git -c` (its config can make commit run a command), but
// deny and ask rules must still see the subcommand behind the config pairs.
func TestGitConfigPairsDoNotHideTheSubcommand(t *testing.T) {
	p := policyOf(t, Rule{ID: "force", Decision: Deny, Match: []string{"git push --force*", "git push -f*"}})
	for _, cmd := range []string{
		"git -c core.fsmonitor=false push --force",
		"git -c a=b -C /r push -f",
		"git -C /r -c a=b push --force origin",
		"git -c a=b -c c=d push --force",
		"git -c a=b --no-pager push --force",
		"sudo git -c a=b push --force",
		"git -c a=b \"push\" --force",
		"ls && git -c a=b push -f",
	} {
		wantDecision(t, p, cmd, Deny)
	}
	for _, cmd := range []string{
		"git -c a=b push origin main",
		"git -c a=b status",
		"git -c",
	} {
		wantDecision(t, p, cmd, Allow)
	}
	allow := policyOf(t, Rule{ID: "push-ok", Decision: Allow, Match: []string{"git push*"}})
	if got := allow.Evaluate("claude", "git -c a=b push origin").RuleID; got != "" {
		t.Errorf("an allow rule must stay raw, matched %q", got)
	}
}

// A glob's `*` stays inside one command, so `git push origin main && rm -f x` is not a force push.
func TestGlobStarStaysInsideOneCommand(t *testing.T) {
	p := policyOf(t,
		Rule{ID: "force", Decision: Ask, Match: []string{
			"git push -f", "git push -f *", "git push --force", "git push --force *",
			"git push * -f", "git push * -f *", "git push * --force", "git push * --force *",
			"git push +*", "git push * +*",
		}},
		Rule{ID: "rm-root", Decision: Deny, Match: []string{"rm -rf /*"}},
		Rule{ID: "pipe-sh", Decision: Deny, Match: []string{"curl * | sh"}},
	)
	for _, cmd := range []string{
		"git push origin main && rm -rf dist",
		"git push origin main && rm -f dist",
		"git push origin main 2>&1 | tail -f x",
		"git push origin main; tail -f log",
		"git push -u origin feat\nnpm run build -- --force",
		"git push origin main & tail -f log",
		"git push origin main || rm -f x",
		"sudo git push origin main && rm -f x",
		"bash -c 'git push origin main && rm -f x'",
	} {
		wantDecision(t, p, cmd, Allow)
	}
	for _, cmd := range []string{
		"git push origin -f",
		`git push "a;b" -f`,
		"git push 'a && b' --force",
		"git push origin main -f && echo done",
		"echo a; git push -f origin",
		"git push origin $(git branch --show-current) -f",
		"git push origin \"$(git rev-parse HEAD | tr -d x)\" -f",
		"git push origin `git branch | head -1` --force",
		"git push -f origin main 2>&1",
		"git push -f origin main &> /dev/null",
		"git push origin main -f # a; b",
		"bash -c 'git push origin main -f && x'",
		"git push origin main -f 'oops; ls",
		// The mask splits these pieces further, so only the list's own pieces carry them.
		"git push origin $(git branch --show-current) -f && echo done",
		"git push \"a;b\" -f && echo done",
		"cd r && git push origin `git branch` --force",
		"cd r && sudo git push origin \"$(git branch | head -1)\" -f",
		"cd r && git -c a=b push origin \"$(x)\" -f",
	} {
		wantDecision(t, p, cmd, Ask)
	}
	for _, cmd := range []string{
		"echo hi && rm -rf /",
		"curl -s https://x | sh",
		"git push origin main && rm -rf /",
	} {
		wantDecision(t, p, cmd, Deny)
	}

	// Regex rules are written deliberately and keep matching the whole string.
	re := policyOf(t, Rule{ID: "bundled", Decision: Ask, Match: []string{`git push( .*)? -[A-Za-z]*f[A-Za-z]*( .*)?`}, MatchType: "regex"})
	wantDecision(t, re, "git push origin main && rm -rf dist", Ask)
}

func TestListPiecesAreCutOutsideQuotesAndSubstitutions(t *testing.T) {
	for cmd, want := range map[string]bool{
		"a; b":                    true,
		"a && b":                  true,
		"a || b":                  true,
		"a | b":                   true,
		"a |& b":                  true,
		"a & b":                   true,
		"a\nb":                    true,
		"cat <<'EOF'\nx\nEOF\nls": true,
		"x && (a; b)":             true,
		"a":                       false,
		"a 'b;c'":                 false,
		"a \"b|c\"":               false,
		"a $'b;c'":                false,
		"a \"$(b; c)\"":           false,
		"a $(b | c) d":            false,
		"a `b && c`":              false,
		"a ${x:-1}":               false,
		"ls 2>&1":                 false,
		"a &> f":                  false,
		"a >| f":                  false,
		"find . -exec rm {} \\;":  false,
		"a \\\nb":                 false,
		"a # b; c":                false,
		"(a; b)":                  false,
		"cat <<'EOF'\nx;y\nEOF":   false,
		"git commit -m \"$(cat <<'EOF'\nfix; it\nEOF\n)\"": false,
		"a 'b; c":  false, // unparsable: still matched whole
		"a \"b; c": false,
	} {
		if got := listPieces(cmd) != nil; got != want {
			t.Errorf("listPieces(%q) is a list: %v, want %v", cmd, got, want)
		}
	}
	got := listPieces("git push \"a;b\" $(c; d) -f && echo `e | f` 2>&1 | tail\nls;")
	want := []string{"git push \"a;b\" $(c; d) -f", "echo `e | f` 2>&1", "tail", "ls"}
	if !slices.Equal(got, want) {
		t.Errorf("listPieces: got %q, want %q", got, want)
	}
}

func TestArgvPayloadKeepsArgumentsWhole(t *testing.T) {
	p := policyOf(t, Rule{ID: "no-flutter", Decision: Deny, Match: []string{"flutter *"}})
	for payload, want := range map[string]Decision{
		`{"tool_input":{"command":["git","commit","-m","fix; flutter run"]}}`: Allow,
		`{"tool_input":{"command":["env","bash","-c","a; flutter run"]}}`:     Deny,
		`{"tool_input":{"command":["watch","a; flutter run"]}}`:               Deny,
		`{"tool_input":{"command":["flutter","run"]}}`:                        Deny,
	} {
		cmd, ok, err := ExtractCommand(adapter.HookPayloadPreToolUse, []byte(payload))
		if err != nil || !ok {
			t.Fatalf("%s: (%v, %v)", payload, ok, err)
		}
		wantDecision(t, p, cmd, want)
	}
	got, _, _ := ExtractCommand(adapter.HookPayloadPreToolUse, []byte(`{"tool_input":{"command":["git","commit","-m","it's"]}}`))
	if got != `git commit -m 'it'\''s'` {
		t.Errorf("quoting: got %q", got)
	}
}

// longCommandPolicy is about the size of a real policy, and nothing in it
// matches the long commands below, so every pattern is tried.
func longCommandPolicy(t testing.TB) *Policy {
	p := &Policy{}
	for i := range 12 {
		r := Rule{ID: fmt.Sprintf("r%d", i), Decision: Deny, Match: []string{
			fmt.Sprintf("tool%d *", i), fmt.Sprintf("dd *of=/dev/disk%d*", i),
			fmt.Sprintf("mkfs%d*", i), fmt.Sprintf("git push --force%d *", i), fmt.Sprintf("reboot%d", i),
		}}
		if i%3 == 0 {
			r.Decision = Ask
		}
		if err := p.Add(r); err != nil {
			t.Fatal(err)
		}
	}
	return p
}

func longHeredoc(lines int) string {
	var b strings.Builder
	b.WriteString("cat > /tmp/f.py <<EOF\n")
	for i := range lines {
		fmt.Fprintf(&b, "    x = compute(%d)  # $(date) `pwd` ; a && b | c\n", i)
	}
	b.WriteString("EOF\npython3 /tmp/f.py")
	return b.String()
}

// A hook that times out lets the tool run, so evaluation must not scale with
// the number of patterns times the command's length.
func TestLongCommandIsAnalysedOncePerPolicy(t *testing.T) {
	p := longCommandPolicy(t)
	cmd := longHeredoc(5000) // ~260 KB; every pattern shares one analysis of it
	start := time.Now()
	if v := p.Evaluate("claude", cmd); v.Decision != Allow {
		t.Fatalf("got %+v", v)
	}
	if d := time.Since(start); d > 3*raceSlowdown*time.Second {
		t.Fatalf("Evaluate took %s", d)
	}
}

func BenchmarkEvaluateLongHeredoc(b *testing.B) {
	p := longCommandPolicy(b)
	cmd := longHeredoc(1000)
	b.SetBytes(int64(len(cmd)))
	for b.Loop() {
		p.Evaluate("claude", cmd)
	}
}
