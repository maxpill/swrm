// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package claude

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/adapter/conformance"
)

func fixtureAdapter(t *testing.T) *Adapter {
	return &Adapter{Home: conformance.CopyTree(t, "testdata")}
}

func TestConformance(t *testing.T) {
	conformance.Run(t, fixtureAdapter(t))
}

func TestListSessions(t *testing.T) {
	sessions, err := fixtureAdapter(t).ListSessions(context.Background(), adapter.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 1 {
		t.Fatalf("got %d sessions, want 1", len(sessions))
	}
	s := sessions[0]
	if s.ID != "11111111-2222-3333-4444-555555555555" {
		t.Errorf("ID = %q", s.ID)
	}
	if s.Cwd != "/Users/test/proj" {
		t.Errorf("Cwd = %q", s.Cwd)
	}
	if s.Title != "fix the login bug in auth.py please" {
		t.Errorf("Title = %q — slash-command/caveat/tag lines must be skipped", s.Title)
	}
	if s.CreatedAt.IsZero() {
		t.Error("CreatedAt is zero")
	}
	if s.Fingerprint == "" {
		t.Error("Fingerprint is empty")
	}
}

func TestListSessionsExcludesSubagentFiles(t *testing.T) {
	home := t.TempDir()
	paths := []string{
		filepath.Join(home, "projects", "demo", "root.jsonl"),
		filepath.Join(home, "projects", "demo", "parent", "subagents", "agent-direct.jsonl"),
		filepath.Join(home, "projects", "demo", "parent", "subagents", "workflows", "wf-1", "agent-nested.jsonl"),
		filepath.Join(home, "projects", "demo", "parent", "subagents", "workflows", "wf-1", "journal.jsonl"),
	}
	for _, path := range paths {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		content := `{"type":"user","uuid":"` + filepath.Base(path) + `","cwd":"/tmp/demo","timestamp":"2026-08-01T10:00:00Z","message":{"role":"user","content":"inspect this session"}}` + "\n"
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	sessions, err := (&Adapter{Home: home}).ListSessions(context.Background(), adapter.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 1 || sessions[0].ID != "root" {
		t.Fatalf("got %#v, want only the top-level root session", sessions)
	}
}

func TestResumeCommand(t *testing.T) {
	a := fixtureAdapter(t)
	spec, err := a.ResumeCommand(adapter.Session{ID: "abc", Cwd: "/tmp"})
	if err != nil {
		t.Fatal(err)
	}
	if len(spec.Args) != 2 || spec.Args[0] != "-r" || spec.Args[1] != "abc" {
		t.Errorf("Args = %v", spec.Args)
	}
	if spec.Dir != "/tmp" {
		t.Errorf("Dir = %q", spec.Dir)
	}
}

func TestPreview(t *testing.T) {
	a := fixtureAdapter(t)
	sessions, _ := a.ListSessions(context.Background(), adapter.ListOpts{})
	p, err := a.Preview(context.Background(), sessions[0], 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"▸ You", "▸ Claude", "fix the login bug", "Looking at auth.py now."} {
		if !strings.Contains(p, want) {
			t.Errorf("preview missing %q:\n%s", want, p)
		}
	}
}

// Branch and model both change mid-session — a worktree switch rewrites
// gitBranch, /model rewrites the model — so the head of the file answers what
// the session started as rather than what it is.
func TestScanTailTakesTheLastRecordedBranchAndModel(t *testing.T) {
	a := fixtureAdapter(t)
	sessions, err := a.ListSessions(context.Background(), adapter.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	s := sessions[0]

	if s.Branch != "worktree-ui-redesign-2025" {
		t.Errorf("Branch = %q — the fixture switches worktrees part-way, so the tail wins", s.Branch)
	}
	if s.Branch == "main" {
		t.Error("Branch came from the head of the file")
	}
	if s.Model != "claude-sonnet-4-6" {
		t.Errorf("Model = %q, want claude-sonnet-4-6", s.Model)
	}
}

// "HEAD" is what a detached checkout records; it names no branch. "<synthetic>"
// is a message Claude generated itself, not a model the user chose. Reporting
// either as fact would put a wrong value in a column that is true elsewhere.
func TestScanTailIgnoresDetachedHeadAndSyntheticModel(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "s.jsonl")
	lines := []string{
		`{"type":"assistant","uuid":"a1","gitBranch":"main","message":{"role":"assistant","model":"claude-opus-5","content":[{"type":"text","text":"hi"}]}}`,
		`{"type":"assistant","uuid":"a2","gitBranch":"HEAD","message":{"role":"assistant","model":"<synthetic>","content":[{"type":"text","text":"API error"}]}}`,
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}

	branch, model, _ := scanTail(path, st.Size())
	if branch != "main" {
		t.Errorf("branch = %q, want main — HEAD is not a branch name", branch)
	}
	if model != "claude-opus-5" {
		t.Errorf("model = %q, want claude-opus-5 — <synthetic> is not a model", model)
	}
}

// The tail read seeks into the middle of the file, landing mid-line. That
// fragment is not valid JSON and must be discarded rather than parsed.
func TestScanTailSurvivesSeekingIntoTheMiddleOfALine(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "big.jsonl")

	var b strings.Builder
	pad := strings.Repeat("x", 4096)
	for i := 0; i < 80; i++ {
		b.WriteString(`{"type":"assistant","uuid":"pad","gitMeta":"` + pad + `","gitBranch":"early","message":{"role":"assistant","model":"claude-opus-5","content":[]}}` + "\n")
	}
	b.WriteString(`{"type":"assistant","uuid":"last","gitBranch":"late","message":{"role":"assistant","model":"claude-sonnet-5","content":[{"type":"text","text":"end"}]}}` + "\n")
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if st.Size() <= tailBytes {
		t.Fatalf("fixture is %d bytes, needs to exceed the %d-byte tail window", st.Size(), tailBytes)
	}

	branch, model, _ := scanTail(path, st.Size())
	if branch != "late" || model != "claude-sonnet-5" {
		t.Errorf("branch/model = %q/%q, want late/claude-sonnet-5", branch, model)
	}
}

func TestConfigTargetsMCPPathFollowsHome(t *testing.T) {
	root := t.TempDir()
	userHome, _ := os.UserHomeDir()
	if got := (&Adapter{Home: filepath.Join(userHome, ".claude")}).ConfigTargets().MCP.Path; got != filepath.Join(userHome, ".claude.json") {
		t.Errorf("default home: MCP path = %s", got)
	}
	// A CLAUDE_CONFIG_DIR that merely ends in .claude keeps .claude.json inside.
	if got := (&Adapter{Home: filepath.Join(root, ".claude")}).ConfigTargets().MCP.Path; got != filepath.Join(root, ".claude", ".claude.json") {
		t.Errorf("custom .claude home: MCP path = %s", got)
	}
	profile := filepath.Join(root, "profiles", "work")
	if got := (&Adapter{Home: profile}).ConfigTargets().MCP.Path; got != filepath.Join(profile, ".claude.json") {
		t.Errorf("CLAUDE_CONFIG_DIR home: MCP path = %s", got)
	}
}

func writeSession(t *testing.T, proj string, lines ...string) (*Adapter, string) {
	t.Helper()
	home := t.TempDir()
	path := filepath.Join(home, "projects", proj, "sess.jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return &Adapter{Home: home}, path
}

func listOne(t *testing.T, a *Adapter) adapter.Session {
	t.Helper()
	ss, err := a.ListSessions(context.Background(), adapter.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if len(ss) != 1 {
		t.Fatalf("got %d sessions, want 1: %#v", len(ss), ss)
	}
	return ss[0]
}

const userPrompt = `{"type":"user","uuid":"u1","cwd":"/a/b","timestamp":"2026-08-01T10:00:00Z","message":{"role":"user","content":"build the thing"}}`

func TestTitlePriority(t *testing.T) {
	cases := []struct {
		name  string
		extra []string
		want  string
	}{
		{"prompt only", nil, "build the thing"},
		{"agent name beats prompt", []string{`{"type":"agent-name","agentName":"named-agent"}`}, "Named agent"},
		{"latest ai-title wins", []string{
			`{"type":"agent-name","agentName":"named-agent"}`,
			`{"type":"ai-title","aiTitle":"first guess"}`,
			`{"type":"ai-title","aiTitle":"final title"}`,
		}, "final title"},
		{"custom-title beats ai-title", []string{
			`{"type":"ai-title","aiTitle":"final title"}`,
			`{"type":"custom-title","customTitle":"my rename"}`,
			`{"type":"ai-title","aiTitle":"later ai"}`,
		}, "my rename"},
		{"agent-name ai-titles do not replace a real one", []string{
			`{"type":"ai-title","aiTitle":"Zadania Acme z trackera"}`,
			`{"type":"ai-title","aiTitle":"fix-financial-line-coverage"}`,
			`{"type":"agent-name","agentName":"fix-financial-line-coverage"}`,
			`{"type":"ai-title","aiTitle":"fix-financial-line-coverage"}`,
			`{"type":"agent-name","agentName":"fix-financial-line-coverage"}`,
		}, "Zadania Acme z trackera"},
		{"agent name beats a slug ai-title", []string{
			`{"type":"ai-title","aiTitle":"some-other-slug"}`,
			`{"type":"ai-title","aiTitle":"Named Agent"}`,
			`{"type":"agent-name","agentName":"Named Agent"}`,
		}, "Named Agent"},
		{"title field accepted", []string{`{"type":"custom-title","title":"alt rename"}`}, "alt rename"},
		{"a fork's agent name is still a slug", []string{
			`{"type":"ai-title","aiTitle":"benchmark-intake-models ⑂"}`,
			`{"type":"agent-name","agentName":"benchmark-intake-models ⑂"}`,
		}, "Benchmark intake models"},
		{"a fork's slug ai-title does not replace a real one", []string{
			`{"type":"ai-title","aiTitle":"LLM do intake"}`,
			`{"type":"ai-title","aiTitle":"benchmark-intake-models ⑂"}`,
		}, "LLM do intake"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a, _ := writeSession(t, "p", append([]string{userPrompt}, c.extra...)...)
			if got := listOne(t, a).Title; got != c.want {
				t.Errorf("Title = %q, want %q", got, c.want)
			}
		})
	}
}

func TestLatestAiTitleSurvivesManyToolResultRecords(t *testing.T) {
	lines := []string{userPrompt, `{"type":"ai-title","aiTitle":"stale"}`}
	for i := 0; i < 20; i++ {
		lines = append(lines, `{"type":"user","uuid":"t`+strings.Repeat("x", i)+`","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"x"}]}}`)
	}
	lines = append(lines, `{"type":"ai-title","aiTitle":"fresh"}`)
	a, _ := writeSession(t, "p", lines...)
	if got := listOne(t, a).Title; got != "fresh" {
		t.Errorf("Title = %q, want fresh", got)
	}
}

func TestMetaOnlySessionIsDropped(t *testing.T) {
	a, _ := writeSession(t, "p",
		`{"type":"user","uuid":"m1","isMeta":true,"message":{"role":"user","content":"Caveat: local"}}`,
		`{"type":"user","uuid":"m2","message":{"role":"user","content":"<command-name>/model</command-name>"}}`,
		`{"type":"user","uuid":"m3","message":{"role":"user","content":"/login"}}`,
	)
	ss, err := a.ListSessions(context.Background(), adapter.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if len(ss) != 0 {
		t.Errorf("got %d sessions, want the prompt-less one dropped", len(ss))
	}
}

func TestMetaOnlySessionWithExplicitTitleIsKept(t *testing.T) {
	a, _ := writeSession(t, "p",
		`{"type":"user","uuid":"m3","message":{"role":"user","content":"/login"}}`,
		`{"type":"custom-title","customTitle":"kept"}`,
	)
	if got := listOne(t, a).Title; got != "kept" {
		t.Errorf("Title = %q", got)
	}
}

func TestTurnsSkipCompactToolAndSidechainRecords(t *testing.T) {
	a, _ := writeSession(t, "p",
		userPrompt,
		`{"type":"assistant","uuid":"a1","timestamp":"2026-08-01T10:00:05Z","message":{"role":"assistant","content":[{"type":"tool_use","name":"Bash"}]}}`,
		`{"type":"user","uuid":"u2","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"x"}]}}`,
		`{"type":"assistant","uuid":"a2","timestamp":"2026-08-01T10:00:09Z","message":{"role":"assistant","content":[{"type":"tool_use","name":"Read"},{"type":"text","text":"done building"}]}}`,
		`{"type":"user","uuid":"u3","isCompactSummary":true,"message":{"role":"user","content":"This session is being continued from a previous one"}}`,
		`{"type":"assistant","uuid":"a3","isSidechain":true,"message":{"role":"assistant","content":[{"type":"text","text":"subagent chatter"}]}}`,
		`{"type":"user","uuid":"u4","isMeta":true,"message":{"role":"user","content":"meta text"}}`,
		`{"type":"user","uuid":"u5","message":{"role":"user","content":"<system-reminder>x</system-reminder>"}}`,
	)
	s := listOne(t, a)
	if s.MessageCount != 2 {
		t.Errorf("MessageCount = %d, want 2", s.MessageCount)
	}
	if want := time.Date(2026, 8, 1, 10, 0, 9, 0, time.UTC); !s.LastActiveAt.Equal(want) {
		t.Errorf("LastActiveAt = %v, want last record timestamp %v", s.LastActiveAt, want)
	}

	msgs, err := a.Messages(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 2 || msgs[0].Text != "build the thing" || msgs[1].Text != "done building" {
		t.Fatalf("Messages = %#v", msgs)
	}
	if msgs[0].Anchor != "u1" || msgs[1].Anchor != "a2" {
		t.Errorf("anchors = %q, %q", msgs[0].Anchor, msgs[1].Anchor)
	}

	tr, err := a.Transcript(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	if tr != "build the thing\ndone building\n" {
		t.Errorf("Transcript = %q", tr)
	}
}

func TestCwdMatchingProjectDirWinsOverFirst(t *testing.T) {
	a, _ := writeSession(t, "-Users-test-src-demo",
		`{"type":"user","uuid":"u1","cwd":"/Users/test/src/demo/sub","message":{"role":"user","content":"hi"}}`,
		`{"type":"user","uuid":"u2","cwd":"/Users/test/src/demo","message":{"role":"user","content":"again"}}`,
		`{"type":"user","uuid":"u3","cwd":"/tmp/elsewhere","message":{"role":"user","content":"more"}}`,
	)
	if got := listOne(t, a).Cwd; got != "/Users/test/src/demo" {
		t.Errorf("Cwd = %q", got)
	}
	a, _ = writeSession(t, "unmatched", userPrompt)
	if got := listOne(t, a).Cwd; got != "/a/b" {
		t.Errorf("fallback Cwd = %q, want first", got)
	}
}

func TestForHomeDerivesTargetsFromTheNewHome(t *testing.T) {
	home := t.TempDir()
	got := New().ForHome(home).ConfigTargets()
	if got.RulesFile != filepath.Join(home, "CLAUDE.md") || got.MCP.Path != filepath.Join(home, ".claude.json") || got.Hooks.ConfigPath != filepath.Join(home, "settings.json") {
		t.Errorf("targets not rooted at %s: %+v", home, got)
	}
}

func TestSessionFilesIncludesNestedSessionDir(t *testing.T) {
	dir := t.TempDir()
	tr := filepath.Join(dir, "abc.jsonl")
	sub := filepath.Join(dir, "abc", "subagents", "agent-1.jsonl")
	res := filepath.Join(dir, "abc", "tool-results", "r.txt")
	other := filepath.Join(dir, "abcd", "x.txt")
	for _, p := range []string{tr, sub, res, other} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got := (&Adapter{}).SessionFiles(adapter.Session{ID: "abc", SourcePath: tr})
	slices.Sort(got)
	want := []string{tr, sub, res}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestScanLightAndTailReportReadErrors(t *testing.T) {
	dir := t.TempDir()
	if _, err := scanLight(dir); err == nil {
		t.Error("scanLight on an unreadable file reported no error")
	}
	if _, _, err := scanTail(dir, 10); err == nil {
		t.Error("scanTail on an unreadable file reported no error")
	}
}

// A prompt sent again, or replaced, before any reply stays in the file with
// nothing pointing back at it; it is not a turn. Unlinked files keep every prompt.
func TestAbandonedPromptIsNotATurn(t *testing.T) {
	lines := []string{
		`{"type":"system","uuid":"s0"}`,
		`{"type":"user","uuid":"u1","parentUuid":"s0","message":{"role":"user","content":"arRUA"}}`,
		`{"type":"user","uuid":"u2","parentUuid":"s0","message":{"role":"user","content":"status"}}`,
		`{"type":"assistant","uuid":"a1","parentUuid":"u2","message":{"role":"assistant","content":[{"type":"text","text":"all green"}]}}`,
		`{"type":"user","uuid":"u3","parentUuid":"a1","message":{"role":"user","content":"retry"}}`,
		`{"type":"user","uuid":"u4","parentUuid":"a1","message":{"role":"user","content":"thanks"}}`,
	}
	unlinked := make([]string, len(lines))
	for i, l := range lines {
		unlinked[i] = regexp.MustCompile(`"parentUuid":"\w+",`).ReplaceAllString(l, "")
	}
	for _, tc := range []struct {
		name  string
		lines []string
		want  string
	}{
		{"linked", lines, "status|all green|thanks"},
		{"unlinked", unlinked, "arRUA|status|all green|retry|thanks"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, _ := writeSession(t, "p", tc.lines...)
			s := listOne(t, a)
			msgs, err := a.Messages(context.Background(), s)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, m := range msgs {
				got = append(got, m.Text)
			}
			if strings.Join(got, "|") != tc.want {
				t.Errorf("Messages = %q, want %s", got, tc.want)
			}
			if s.MessageCount != len(msgs) {
				t.Errorf("MessageCount = %d, want %d", s.MessageCount, len(msgs))
			}
		})
	}
}

func TestScanTailWidensPastAHugeFinalLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.jsonl")
	head := `{"type":"assistant","gitBranch":"feat","message":{"role":"assistant","model":"claude-opus-5-5","content":[]}}` + "\n"
	huge := `{"type":"user","message":{"role":"user","content":"` + strings.Repeat("a", 3*tailBytes) + `"}}` + "\n"
	if err := os.WriteFile(path, []byte(head+huge), 0o644); err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(path)
	branch, model, err := scanTail(path, st.Size())
	if err != nil || branch != "feat" || model != "claude-opus-5-5" {
		t.Fatalf("got %q %q %v", branch, model, err)
	}
}

func TestSessionFilesIncludeFileHistoryAndSessionEnv(t *testing.T) {
	home := t.TempDir()
	tr := filepath.Join(home, "projects", "-w", "abc.jsonl")
	fh := filepath.Join(home, "file-history", "abc", "h@v1")
	env := filepath.Join(home, "session-env", "abc", "e.sh")
	other := filepath.Join(home, "file-history", "abcd", "x")
	for _, p := range []string{tr, fh, env, other} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got := (&Adapter{}).SessionFiles(adapter.Session{ID: "abc", SourcePath: tr})
	slices.Sort(got)
	want := []string{tr, fh, env}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}
