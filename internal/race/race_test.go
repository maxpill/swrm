// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package race

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/git"
	"github.com/maxpill/swrm/internal/testenv"
)

func TestMain(m *testing.M) { os.Exit(testenv.Run(m)) }

func run(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := git.Line(t.Context(), dir, args...)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func write(t *testing.T, dir, name, body string) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, dir, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func newRepo(t *testing.T) string {
	t.Helper()
	t.Setenv("SWRM_HOME", t.TempDir())
	for _, who := range []string{"AUTHOR", "COMMITTER"} {
		t.Setenv("GIT_"+who+"_NAME", "t")
		t.Setenv("GIT_"+who+"_EMAIL", "t@example.com")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	run(t, dir, "init", "-q", "-b", "main")
	write(t, dir, "a.txt", "one\ntwo\nthree\n")
	write(t, dir, "sub/b.txt", "b\n")
	write(t, dir, ".gitignore", "*.log\n")
	run(t, dir, "add", ".")
	run(t, dir, "commit", "-qm", "first")
	return dir
}

func start(t *testing.T, dir string) Race {
	t.Helper()
	r, err := Start(t.Context(), dir, "Napraw błąd logowania teraz", "", "", []Agent{
		{Name: "claude", CLI: "claude"}, {Name: "codex@work", CLI: "codex", Profile: "work"}, {Name: "claude", CLI: "claude"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestStartGivesEachAgentACheckout(t *testing.T) {
	repo := newRepo(t)
	write(t, repo, "a.txt", "not committed\n")
	r := start(t, filepath.Join(repo, "sub"))
	if r.ID != "napraw-blad-logowania" || r.Repo != repo {
		t.Errorf("race = %+v", r)
	}
	for i, name := range []string{"claude", "codex@work", "claude-2"} {
		a := r.Agents[i]
		if a.Name != name || a.Dir != filepath.Join(a.Worktree, "sub") {
			t.Errorf("agent %d = %+v", i, a)
		}
		if got := read(t, a.Worktree, "a.txt"); got != "one\ntwo\nthree\n" {
			t.Errorf("%s starts from %q", name, got)
		}
		if b := run(t, a.Worktree, "branch", "--show-current"); b != "race/"+r.ID+"/"+name {
			t.Errorf("branch %q", b)
		}
		if !a.Has(a.Dir) || a.Has(a.Worktree+"x") || a.Has("") {
			t.Errorf("%s does not know its folder", name)
		}
	}
	if again := start(t, repo); again.ID != r.ID+"-2" {
		t.Errorf("second id %q", again.ID)
	}
	if fi, err := os.Stat(statePath(r.ID)); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("state file: %v %v", fi, err)
	}
	rs, err := List()
	if err != nil || len(rs) != 2 || rs[0].ID != r.ID+"-2" {
		t.Errorf("list = %+v, %v", rs, err)
	}
	if got, _ := Worktrees(repo); len(got) != 6 {
		t.Errorf("worktrees = %v", got)
	}
	if got, _ := Worktrees("/elsewhere"); got != nil {
		t.Errorf("another repository's = %v", got)
	}
}

func TestAStartThatFailsLeavesNothing(t *testing.T) {
	repo := newRepo(t)
	if _, err := Start(t.Context(), repo, "x", "", "nope", []Agent{{Name: "a"}}); err == nil {
		t.Error("an unknown base was accepted")
	}
	// git refuses a branch name ending in .lock, after the first worktree is made.
	if _, err := Start(t.Context(), repo, "x", "", "", []Agent{{Name: "a"}, {Name: "b.lock"}}); err == nil {
		t.Fatal("no error")
	}
	if w, _ := git.Worktrees(t.Context(), repo); len(w) != 1 {
		t.Errorf("worktrees left: %v", w)
	}
	if out := run(t, repo, "for-each-ref", "refs/heads/race"); out != "" {
		t.Errorf("branches left: %s", out)
	}
	if rs, _ := List(); len(rs) != 0 {
		t.Errorf("records left: %+v", rs)
	}
	if _, err := os.Stat(filepath.Join(Dir(), "x")); !os.IsNotExist(err) {
		t.Error("folder left")
	}
}

func TestChangesCountNewAndUncommittedFiles(t *testing.T) {
	repo := newRepo(t)
	r := start(t, repo)
	a := r.Agents[0]
	if c, err := ChangesOf(t.Context(), r, a); err != nil || c.Files != 0 {
		t.Fatalf("%+v, %v", c, err)
	}
	write(t, a.Worktree, "a.txt", "one\n2\nthree\n")
	run(t, a.Worktree, "commit", "-qam", "agent's own")
	write(t, a.Worktree, "new.txt", "x\ny\n")
	write(t, a.Worktree, "debug.log", "ignored\n")
	before := run(t, a.Worktree, "status", "--porcelain")
	c, err := ChangesOf(t.Context(), r, a)
	if err != nil || c.Files != 2 || c.Added != 3 || c.Removed != 1 {
		t.Errorf("%+v, %v", c, err)
	}
	if after := run(t, a.Worktree, "status", "--porcelain"); after != before {
		t.Errorf("counting changed the index: %q → %q", before, after)
	}
}

func TestMergeStagesTheWorkAndCommitsNothing(t *testing.T) {
	repo := newRepo(t)
	r := start(t, repo)
	a := r.Agents[0]
	if err := Merge(t.Context(), r, r.Agents[1], repo); err == nil || !strings.Contains(err.Error(), "changed nothing") {
		t.Errorf("an idle agent was merged: %v", err)
	}
	write(t, a.Worktree, "a.txt", "one\n2\nthree\n")
	write(t, a.Worktree, "new.txt", "x\n")
	run(t, repo, "config", "merge.ff", "false")
	run(t, repo, "config", "commit.gpgsign", "true")
	run(t, repo, "config", "gpg.program", "/usr/bin/false")
	write(t, repo, "a.txt", "mine\n")
	if err := Merge(t.Context(), r, a, repo); err == nil || !strings.Contains(err.Error(), "uncommitted") {
		t.Errorf("a dirty checkout was merged into: %v", err)
	}
	if got := read(t, repo, "a.txt"); got != "mine\n" {
		t.Errorf("the user's edit is gone: %q", got)
	}
	run(t, repo, "checkout", "-q", "--", "a.txt")
	head := run(t, repo, "rev-parse", "HEAD")
	for name, dir := range map[string]string{"another repository": newOther(t), "a race's worktree": r.Agents[1].Worktree} {
		if err := Merge(t.Context(), r, a, dir); err == nil {
			t.Errorf("merged into %s", name)
		}
	}
	if err := Merge(t.Context(), r, a, filepath.Join(repo, "sub")); err != nil {
		t.Fatal(err)
	}
	if got := run(t, repo, "diff", "--cached", "--name-only"); got != "a.txt\nnew.txt" {
		t.Errorf("staged %q", got)
	}
	if run(t, repo, "rev-parse", "HEAD") != head {
		t.Error("the merge committed")
	}
	if got, _ := Load(r.ID); got.Picked == nil || got.Picked.Agent != "claude" {
		t.Errorf("pick not recorded: %+v", got.Picked)
	}
}

func newOther(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run(t, dir, "init", "-q")
	return dir
}

func TestAConflictTouchesNothing(t *testing.T) {
	repo := newRepo(t)
	r := start(t, repo)
	a := r.Agents[0]
	write(t, a.Worktree, "a.txt", "agent\ntwo\nthree\n")
	write(t, repo, "a.txt", "user\ntwo\nthree\n")
	run(t, repo, "commit", "-qam", "moved on")
	err := Merge(t.Context(), r, a, repo)
	if err == nil || !strings.Contains(err.Error(), "conflicts with this checkout in a.txt") || !strings.Contains(err.Error(), a.Branch) {
		t.Fatalf("err = %v", err)
	}
	if s := run(t, repo, "status", "--porcelain"); s != "" || read(t, repo, "a.txt") != "user\ntwo\nthree\n" {
		t.Errorf("the checkout moved: %q", s)
	}
	if got, _ := Load(r.ID); got.Picked != nil {
		t.Error("a failed merge counts as picked")
	}
}

func TestCleanRemovesTheRaceAndKeepsTheRecord(t *testing.T) {
	repo := newRepo(t)
	r := start(t, repo)
	write(t, r.Agents[0].Worktree, "new.txt", "x\n")
	write(t, r.Agents[1].Worktree, "a.txt", "loser\n")
	write(t, r.Agents[2].Worktree, "debug.log", "ignored\n")
	if lost, err := Unmerged(t.Context(), r); err != nil || strings.Join(lost, " ") != "claude codex@work" {
		t.Errorf("unmerged = %v, %v", lost, err)
	}
	if err := Merge(t.Context(), r, r.Agents[0], repo); err != nil {
		t.Fatal(err)
	}
	r, _ = Load(r.ID)
	if lost, _ := Unmerged(t.Context(), r); strings.Join(lost, " ") != "codex@work" {
		t.Errorf("after the merge = %v", lost)
	}
	write(t, r.Agents[0].Worktree, "more.txt", "later\n")
	if lost, _ := Unmerged(t.Context(), r); strings.Join(lost, " ") != "claude codex@work" {
		t.Errorf("work after the merge went unseen: %v", lost)
	}
	// One worktree was removed by hand; its branch is still there.
	if err := os.RemoveAll(r.Agents[2].Worktree); err != nil {
		t.Fatal(err)
	}
	if err := Clean(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	if w, _ := git.Worktrees(t.Context(), repo); len(w) != 1 {
		t.Errorf("worktrees left: %v", w)
	}
	if out := run(t, repo, "for-each-ref", "refs/heads/race"); out != "" {
		t.Errorf("branches left: %s", out)
	}
	if read(t, repo, "new.txt") != "x\n" {
		t.Error("the merged work went too")
	}
	if got, err := Load(r.ID); err != nil || got.Cleaned.IsZero() {
		t.Errorf("record = %+v, %v", got, err)
	}
	if again := start(t, repo); again.ID == r.ID {
		t.Error("the id of a cleaned race was reused")
	}
}

func TestRunTestRecordsTheResult(t *testing.T) {
	repo := newRepo(t)
	r := start(t, repo)
	if _, _, err := RunTest(t.Context(), r, r.Agents[0]); err == nil {
		t.Error("ran without a command")
	}
	if err := SetTest(t.Context(), r.ID, "echo said; test -f new.txt"); err != nil {
		t.Fatal(err)
	}
	write(t, r.Agents[1].Worktree, "new.txt", "")
	r, _ = Load(r.ID)
	for i, want := range []bool{false, true} {
		got, out, err := RunTest(t.Context(), r, r.Agents[i])
		if err != nil || got.OK != want || out != "said\n" {
			t.Errorf("%s: %+v %q %v", r.Agents[i].Name, got, out, err)
		}
	}
	r, _ = Load(r.ID)
	if r.Agents[0].Tested == nil || r.Agents[0].Tested.OK || !r.Agents[1].Tested.OK || r.Agents[2].Tested != nil {
		t.Errorf("recorded %+v", r.Agents)
	}
}

func TestIDIn(t *testing.T) {
	for cwd, want := range map[string]string{
		"/c/race/fix/claude": "fix", "/c/race/fix/claude/sub": "fix",
		"/c/race/fix": "", "/c/race": "", "/c/racer/fix/claude": "", "/c": "", "": "",
	} {
		if got := IDIn("/c/race", cwd); got != want {
			t.Errorf("IDIn(%q) = %q, want %q", cwd, got, want)
		}
	}
	for _, id := range []string{"", ".", "..", "../x", "a/b", ".lock"} {
		if _, err := Load(id); err == nil {
			t.Errorf("Load(%q) worked", id)
		}
	}
}
