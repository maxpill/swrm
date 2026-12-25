// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package hooks

import (
	"strings"
	"testing"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
)

func nestingPolicy(t *testing.T) *Policy {
	return policyOf(t,
		Rule{ID: "dd", Decision: Deny, MatchType: "glob", Match: []string{"dd *of=/dev/*"}},
		Rule{ID: "halt", Decision: Deny, MatchType: "glob", Match: []string{"reboot", "reboot *", "shutdown *"}},
		Rule{ID: "dart", Decision: Deny, MatchType: "glob", Match: []string{"flutter *", "dart *"}},
		Rule{ID: "force", Decision: Ask, MatchType: "regex", Match: []string{`git push( .*)? (-[A-Za-z]*f[A-Za-z]*|--force)( .*)?`}},
	)
}

func TestListPiecesWithSubstitutionsAreWalkedAsCommands(t *testing.T) {
	p := nestingPolicy(t)
	for _, c := range []struct {
		cmd  string
		want Decision
	}{
		{`cd repo && git push origin "$(git branch --show-current)" --force`, Ask},
		{`cd repo && git push origin "$(git branch --show-current)" -f`, Ask},
		{`git add -A && git commit -m x && git push origin "$(git branch --show-current)" --force`, Ask},
		{`cd x && bash -c 'sudo dd if="$(ls *.img)" of=/dev/disk4 bs=1m'`, Deny},
		{`cd x && ssh m1 'sudo dd if="$(ls *.img | head -1)" of=/dev/sda bs=1M'`, Deny},
		{"cd x && bash -c 'ls | head; reboot'", Deny},
		{`cd repo && git push origin "$(git branch --show-current)"`, Allow},
	} {
		wantDecision(t, p, c.cmd, c.want)
	}
}

func TestListDoesNotLoseQuotingAfterAWrapper(t *testing.T) {
	p := nestingPolicy(t)
	for _, cmd := range []string{
		`ssh m1 'journalctl -b -1' | grep -E 'shutdown|reboot'`,
		`ssh m1 'docker logs web' 2>&1 | grep -E 'dart|flutter'`,
		`ssh m1 uptime; git commit -m 'docs: fvm only; flutter run is blocked'`,
		`eval "$(brew shellenv)"; grep -E 'dart|flutter' f`,
		`bash scripts/check.sh 2>&1 | grep -cE 'error|reboot'`,
	} {
		wantDecision(t, p, cmd, Allow)
	}
	for _, cmd := range []string{
		`ssh m1 'sudo reboot' | grep x`,
		`ssh m1 uptime; ssh m1 'reboot'`,
		`bash -c 'reboot' | cat`,
		`ls; eval "reboot"`,
	} {
		wantDecision(t, p, cmd, Deny)
	}
}

func TestQuotedRemoteScriptKeepsItsHeredocBodyVisible(t *testing.T) {
	p := nestingPolicy(t)
	wantDecision(t, p, "ssh m1 'cat > x.sh && bash x.sh' <<'EOF'\nreboot\nEOF", Deny)
	wantDecision(t, p, "ssh m1 'cat | sudo bash' <<'EOF'\nsudo reboot\nEOF", Deny)
	wantDecision(t, p, "cat <<'EOF'\nreboot\nEOF", Allow)
}

func TestNestedBracesDoNotMakeACommandUnreadable(t *testing.T) {
	p := nestingPolicy(t)
	wantDecision(t, p, `cd x && sudo dd if="${IMG:-$(ls *.img)}" of=/dev/disk4 bs=1m`, Deny)
	wantDecision(t, p, `cd x && sudo dd if="${A:-${B}}" of=/dev/disk4`, Deny)
	wantDecision(t, p, `cd x && sudo dd if=$((1<<20)) of=/dev/disk4`, Deny)
	wantDecision(t, p, `pip -V || V=${V:-$(x)} ls`, Allow)
	wantDecision(t, p, `echo ${A:-'}'} ; echo "${B:-"}"}"`, Allow)
	for _, s := range []string{`echo ${A`, `echo ${A:-$(x}`, `echo "${A:-'}"`} {
		if _, ok := scanLiterals(s, make([]byte, len(s))); ok {
			t.Errorf("%q should be unterminated", s)
		}
	}
}

func TestUnterminatedNestingStaysCheap(t *testing.T) {
	p := nestingPolicy(t)
	for _, unit := range []string{"$((", "${a:-$(", `"${a:-`, "$(( (a) ; "} {
		cmd := strings.Repeat(unit, 20000)
		start := time.Now()
		p.Evaluate("claude", cmd)
		if d := time.Since(start); d > 3*raceSlowdown*time.Second {
			t.Errorf("%q x20000 took %s", unit, d)
		}
	}
}

func TestLongListOfSubstitutionsStaysCheap(t *testing.T) {
	p := nestingPolicy(t)
	cmd := strings.Repeat(`echo "$(date | head -1)" && bash -c 'ls | wc' && `, 3000) + "true"
	start := time.Now()
	if got := p.Evaluate("claude", cmd).Decision; got != Allow {
		t.Fatalf("got %s", got)
	}
	if d := time.Since(start); d > 3*raceSlowdown*time.Second {
		t.Errorf("took %s", d)
	}
}

func TestExplainForReportsWhatTheCLIWouldDo(t *testing.T) {
	p := policyOf(t,
		Rule{ID: "apfs", Decision: Deny, MatchType: "regex", Match: []string{`diskutil apfs delete.*`}},
		Rule{ID: "dd", Decision: Deny, MatchType: "glob", Match: []string{"dd *of=/dev/*"}},
		Rule{ID: "ask", Decision: Ask, MatchType: "glob", Match: []string{"git push *"}},
		Rule{ID: "ok", Decision: Allow, MatchType: "glob", Match: []string{"git push *"}},
	)
	for _, c := range []struct {
		cli      string
		contract adapter.HooksContract
		cmd      string
		want     Decision
		note     bool
	}{
		{"claude", adapter.HooksExitCode, "diskutil apfs deleteContainer disk4", Deny, false},
		{"opencode", adapter.HooksPermissionMap, "diskutil apfs deleteContainer disk4", Allow, true},
		{"opencode", adapter.HooksPermissionMap, "dd if=a of=/dev/disk4", Deny, false},
		{"opencode", adapter.HooksPermissionMap, "git push origin x", Ask, false},
		{"cursor", adapter.HooksNone, "dd if=a of=/dev/disk4", Allow, true},
	} {
		tr := p.ExplainFor(c.cli, c.contract, c.cmd)
		if tr.Verdict.Decision != c.want || (tr.Note != "") != c.note {
			t.Errorf("%s %q: got %s note %q, want %s note=%v", c.cli, c.cmd, tr.Verdict.Decision, tr.Note, c.want, c.note)
		}
	}
}
