// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package blame

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/race"
	"github.com/maxpill/swrm/internal/testenv"
)

func TestMain(m *testing.M) { os.Exit(testenv.Run(m)) }

type fake struct {
	adapter.Adapter
	msgs, subs map[string][]adapter.Message
	reads      *atomic.Int32
}

func (f fake) Info() adapter.CLIInfo { return adapter.CLIInfo{ID: "fake"} }
func (f fake) Capabilities() adapter.Capabilities {
	return adapter.Capabilities{StructuredTranscript: true}
}
func (f fake) Messages(_ context.Context, s adapter.Session) ([]adapter.Message, error) {
	f.reads.Add(1)
	if s.ID == "broken" {
		return nil, errors.New("unreadable")
	}
	return f.msgs[s.ID], nil
}
func (f fake) SubagentFiles(adapter.Session) []string { return nil }
func (f fake) SubagentEdits(_ context.Context, s adapter.Session) ([]adapter.Message, error) {
	return f.subs[s.ID], nil
}

func you(at time.Time, text string) adapter.Message {
	return adapter.Message{Speaker: "You", Text: text, At: at}
}

func wrote(at time.Time, path string, lines ...string) adapter.Message {
	tc := adapter.ToolCall{Name: "Edit", Files: []string{path}}
	tc.SetDiff("+" + strings.Join(lines, "\n+"))
	return adapter.Message{Speaker: "Claude", At: at, Tools: []adapter.ToolCall{tc}}
}

func ran(at time.Time, cmd string) adapter.Message {
	return adapter.Message{Speaker: "Claude", At: at, Tools: []adapter.ToolCall{{Name: "Bash", Command: cmd}}}
}

type repo struct {
	t    *testing.T
	root string
}

func newRepo(t *testing.T) repo {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r := repo{t, root}
	r.git(time.Now(), "init", "-q", "-b", "main")
	return r
}

func (r repo) git(at time.Time, args ...string) {
	r.t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Dir = r.root
	date := at.Format(time.RFC3339)
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_DATE="+date, "GIT_COMMITTER_DATE="+date, "GIT_CONFIG_GLOBAL=/dev/null")
	if out, err := cmd.CombinedOutput(); err != nil {
		r.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func (r repo) write(name string, lines ...string) string {
	r.t.Helper()
	p := filepath.Join(r.root, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		r.t.Fatal(err)
	}
	return p
}

// sessionsIn gives each id a transcript file that names the repo's files.
func (r repo) sessionsIn(ids ...string) []adapter.Session {
	r.t.Helper()
	dir := r.t.TempDir()
	var out []adapter.Session
	for _, id := range ids {
		p := filepath.Join(dir, id+".jsonl")
		if err := os.WriteFile(p, []byte("a.go b.go"), 0o600); err != nil {
			r.t.Fatal(err)
		}
		out = append(out, adapter.Session{CLI: "fake", ID: id, Cwd: r.root, SourcePath: p, Title: id})
	}
	return out
}

func register(t *testing.T, f fake) *atomic.Int32 {
	t.Helper()
	t.Setenv("SWRM_HOME", t.TempDir())
	f.reads = new(atomic.Int32)
	adapter.Reset([]adapter.Adapter{f})
	t.Cleanup(func() { adapter.Reset(nil) })
	return f.reads
}

func show(rs []Range) string {
	var b strings.Builder
	for _, r := range rs {
		_, _ = fmt.Fprintf(&b, "%d-%d %s %s %s|", r.Start, r.End, strings.TrimPrefix(r.Session, "fake/"), r.Match, r.Prompt)
	}
	return b.String()
}

func TestFileTracesEachLine(t *testing.T) {
	r := newRepo(t)
	t0 := time.Now().Add(-10 * time.Hour).Truncate(time.Second)
	p := r.write("pkg/a.go", "package pkg", "func One() {", "	first()", "}", "by hand", "func Two() {", "	spaced( 1 )", "}")
	r.git(t0.Add(time.Hour), "add", ".")
	r.git(t0.Add(time.Hour), "commit", "-qm", "first")
	reads := register(t, fake{
		msgs: map[string][]adapter.Message{
			"one": {you(t0, "write one"), wrote(t0, p, "package pkg", "func One() {", "	first()", "}")},
			// Two came from an agent's worktree that is gone now.
			"two": {you(t0, "write two"), wrote(t0, filepath.Join(r.root, ".claude/worktrees/x/pkg/a.go"), "func Two() {", "  spaced(1)", "}")},
			// Wrote the same line after the commit, so it cannot be its origin.
			"late":  {you(t0, "later"), wrote(t0.Add(3*time.Hour), p, "func One() {", "by hand")},
			"other": {you(t0, "elsewhere"), wrote(t0, "/w/pkg/a.go", "by hand"), wrote(t0, filepath.Join(r.root, "b/pkg/a.go"), "by hand")},
		},
	})
	ss := r.sessionsIn("one", "two", "late", "other", "broken")
	got, err := File(t.Context(), p, 0, 0, ss)
	if err == nil || !strings.Contains(err.Error(), "fake/broken") {
		t.Errorf("the unreadable session went unreported: %v", err)
	}
	if s := show(got); s != "1-4 one exact write one|5-5   |6-8 two likely write two|" {
		t.Errorf("got %s", s)
	}
	if got[1].Summary != "first" || got[1].Commit == "" {
		t.Errorf("an unknown line must name its commit: %+v", got[1])
	}
	reads.Store(0)
	if _, err := File(t.Context(), p, 2, 3, ss); err == nil || reads.Load() != 1 {
		t.Errorf("a second run read %d transcripts, want the broken one only", reads.Load())
	}
}

func TestFileFollowsASymlinkedFolder(t *testing.T) {
	r := newRepo(t)
	t0 := time.Now().Add(-time.Hour).Truncate(time.Second)
	p := r.write("pkg/a.go", "by full path", "by short path", "in a removed worktree")
	r.git(t0.Add(time.Minute), "add", ".")
	r.git(t0.Add(time.Minute), "commit", "-qm", "first")
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(r.root, link); err != nil {
		t.Fatal(err)
	}
	register(t, fake{msgs: map[string][]adapter.Message{
		"full":  {you(t0, "a"), wrote(t0, filepath.Join(link, "pkg/a.go"), "by full path")},
		"short": {you(t0, "b"), wrote(t0, "a.go", "by short path")},
		"gone":  {you(t0, "c"), wrote(t0, filepath.Join(link, ".claude/worktrees/x/pkg/a.go"), "in a removed worktree")},
	}})
	ss := r.sessionsIn("full", "short", "gone")
	for i := range ss {
		ss[i].Cwd = filepath.Join(link, "pkg")
	}
	got, err := File(t.Context(), p, 0, 0, ss)
	if err != nil {
		t.Fatal(err)
	}
	if s := show(got); s != "1-1 full exact a|2-2 short exact b|3-3 gone exact c|" {
		t.Errorf("got %s", s)
	}
}

func TestUncommittedShellAndSubagentLines(t *testing.T) {
	r := newRepo(t)
	t0 := time.Now().Add(-time.Hour)
	p := r.write("pkg/a.go", "old line here")
	r.git(t0, "add", ".")
	r.git(t0, "commit", "-qm", "first")
	r.write("pkg/a.go", "old line here", "from a script", "last of it", "from a helper", "read only")
	at := t0.Add(10 * time.Minute)
	register(t, fake{
		msgs: map[string][]adapter.Message{
			"sh":   {you(at, "script it"), ran(at, "cd pkg && python3 - <<'E'\np='a.go'\ns=s.replace('x','''from a script\nlast of it''')\nE")},
			"grep": {you(at, "look"), ran(at, "grep 'read only' pkg/a.go")},
			"main": {you(at, "delegate"), you(at.Add(20*time.Minute), "next")},
		},
		subs: map[string][]adapter.Message{"main": {wrote(at.Add(5*time.Minute), p, "from a helper")}},
	})
	got, err := File(t.Context(), p, 0, 0, r.sessionsIn("sh", "grep", "main"))
	if err != nil {
		t.Fatal(err)
	}
	if s := show(got); s != "1-1   |2-3 sh likely script it|4-4 main exact delegate|5-5   |" {
		t.Errorf("got %s", s)
	}
}

func TestSharedLineGoesWithItsNeighbours(t *testing.T) {
	now := time.Now()
	mk := func(session string, at time.Duration, lines ...string) edit {
		e := edit{Session: session, At: now.Add(at), Exact: map[uint64]bool{}, Loose: map[uint64]bool{}}
		for _, l := range lines {
			x, y := hashes(l)
			e.Exact[x], e.Loose[y] = true, true
		}
		return e
	}
	edits := []edit{mk("a", -2*time.Hour, "alpha()", "return nil"), mk("b", -time.Hour, "beta()", "return nil")}
	var lines []line
	for i, s := range []string{"alpha()", "return nil", "}", "beta()", "return nil"} {
		lines = append(lines, line{n: i + 1, text: s, commit: "c", at: now})
	}
	if s := show(join(attribute(lines, edits))); s != "1-3 a exact |4-5 b exact |" {
		t.Errorf("got %s", s)
	}
}

func TestContainsAcrossReads(t *testing.T) {
	p := filepath.Join(t.TempDir(), "f")
	data := strings.Repeat("x", 1<<20-3) + "needle" + strings.Repeat("y", 100)
	if err := os.WriteFile(p, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	for needle, want := range map[string]bool{"needle": true, "needles": false} {
		if got, err := contains(t.Context(), p, []byte(needle)); got != want || err != nil {
			t.Errorf("contains(%s) = %v, %v", needle, got, err)
		}
	}
}

func TestOutsideARepository(t *testing.T) {
	if _, err := File(t.Context(), filepath.Join(t.TempDir(), "x"), 0, 0, nil); err == nil {
		t.Error("no error outside a repository")
	}
}

// A cleaned race's record is all that still ties its worktree to the repository.
func TestARaceSessionIsTraced(t *testing.T) {
	r := newRepo(t)
	t0 := time.Now().Add(-time.Hour)
	p := r.write("pkg/a.go", "from the race")
	r.git(t0.Add(30*time.Minute), "add", ".")
	r.git(t0.Add(30*time.Minute), "commit", "-qm", "first")
	register(t, fake{msgs: map[string][]adapter.Message{}})
	run, err := race.Start(t.Context(), r.root, "try it", "", "", []race.Agent{{Name: "fake", CLI: "fake"}})
	if err != nil {
		t.Fatal(err)
	}
	tree := run.Agents[0].Worktree
	if err := race.Clean(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	adapter.Reset([]adapter.Adapter{fake{reads: new(atomic.Int32), msgs: map[string][]adapter.Message{
		"racer": {you(t0, "try it"), wrote(t0, filepath.Join(tree, "pkg/a.go"), "from the race")},
	}}})
	ss := r.sessionsIn("racer")
	ss[0].Cwd = tree
	got, err := File(t.Context(), p, 0, 0, ss)
	if s := show(got); err != nil || s != "1-1 racer exact try it|" {
		t.Errorf("got %s, %v", s, err)
	}
}

func TestAFolderTypedInAnotherCase(t *testing.T) {
	if !config.CaseInsensitiveFS {
		t.Skip("case-sensitive file system")
	}
	r := newRepo(t)
	r.write("Pkg/a.go", "some line")
	r.git(time.Now(), "add", ".")
	r.git(time.Now(), "commit", "-qm", "first")
	register(t, fake{})
	got, err := File(t.Context(), filepath.Join(strings.ToUpper(r.root), "Pkg", "a.go"), 0, 0, nil)
	if err != nil || len(got) != 1 || got[0].Summary != "first" {
		t.Errorf("%+v, %v", got, err)
	}
}
