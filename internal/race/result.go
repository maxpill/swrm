// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package race

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/git"
)

// Changes is what an agent's files are now against the race's base.
type Changes struct {
	Tree    string `json:"tree"`
	Files   int    `json:"files"`
	Added   int    `json:"added"`
	Removed int    `json:"removed"`
}

// ChangesOf reads an agent's worktree, uncommitted and new files included.
func ChangesOf(ctx context.Context, r Race, a Agent) (Changes, error) {
	tree, err := git.Snapshot(ctx, a.Worktree)
	if err != nil {
		return Changes{}, err
	}
	out, err := git.Run(ctx, a.Worktree, "diff", "--numstat", "--no-ext-diff", r.Base, tree)
	if err != nil {
		return Changes{}, err
	}
	c := Changes{Tree: tree}
	for l := range strings.Lines(out) {
		f := strings.Fields(l)
		if len(f) < 3 {
			continue
		}
		added, _ := strconv.Atoi(f[0]) // "-" for a binary file
		removed, _ := strconv.Atoi(f[1])
		c.Files, c.Added, c.Removed = c.Files+1, c.Added+added, c.Removed+removed
	}
	return c, nil
}

// RunTest runs the race's test command in the agent's folder and records how it
// went. The output is the command's.
func RunTest(ctx context.Context, r Race, a Agent) (TestRun, string, error) {
	if r.Test == "" {
		return TestRun{}, "", fmt.Errorf("race %s has no test command — give one with --test=CMD", r.ID)
	}
	tree, err := git.Snapshot(ctx, a.Worktree)
	if err != nil {
		return TestRun{}, "", err
	}
	cmd := exec.CommandContext(ctx, "sh", "-c", r.Test)
	cmd.Dir, cmd.Env = a.Dir, git.Env()
	start := time.Now()
	out, err := adapter.CombinedOutput(cmd)
	if ctx.Err() != nil {
		return TestRun{}, "", ctx.Err()
	}
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		return TestRun{}, string(out), err
	}
	run := TestRun{OK: err == nil, At: time.Now(), Took: time.Since(start), Tree: tree}
	return run, string(out), update(ctx, r.ID, func(r *Race) {
		for i := range r.Agents {
			if r.Agents[i].Name == a.Name {
				r.Agents[i].Tested = &run
			}
		}
	})
}

// SetTest replaces the race's test command and forgets the runs of the old one.
func SetTest(ctx context.Context, id, test string) error {
	return update(ctx, id, func(r *Race) {
		if r.Test == test {
			return
		}
		r.Test = test
		for i := range r.Agents {
			r.Agents[i].Tested = nil
		}
	})
}

// Merge brings an agent's work into the checkout dir is in, staged and not
// committed. What the agent left uncommitted is committed on its branch first.
// A merge that would conflict changes nothing.
func Merge(ctx context.Context, r Race, a Agent, dir string) error {
	root, err := git.Root(ctx, dir)
	if err != nil {
		return err
	}
	roots, err := git.Worktrees(ctx, root)
	if err != nil {
		return err
	}
	if config.RealPathKey(roots[0]) != config.RealPathKey(r.Repo) {
		return fmt.Errorf("race %s ran in %s — run this from there", r.ID, r.Repo)
	}
	if IDIn(config.RealPathKey(Dir()), config.RealPathKey(root)) != "" {
		return fmt.Errorf("this is a race's worktree — run this from your own checkout")
	}
	dirty, err := git.Line(ctx, root, "status", "--porcelain", "--untracked-files=no")
	if err != nil {
		return err
	}
	if dirty != "" {
		return fmt.Errorf("%s has uncommitted changes — commit or put them away first", root)
	}
	left, err := git.Line(ctx, a.Worktree, "status", "--porcelain")
	if err != nil {
		return err
	}
	if left != "" {
		if _, err := git.Run(ctx, a.Worktree, "add", "-A"); err != nil {
			return err
		}
		// A snapshot on a side branch: the user's hooks and signing key are for the commit they make.
		if _, err := git.Run(ctx, a.Worktree, "-c", "commit.gpgsign=false", "commit", "--quiet", "--no-verify", "-m", "race "+r.ID+": "+a.Name); err != nil {
			return err
		}
	}
	head, err := git.Line(ctx, a.Worktree, "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	tree, err := git.Line(ctx, a.Worktree, "rev-parse", head+"^{tree}")
	if err != nil {
		return err
	}
	if base, err := git.Line(ctx, root, "rev-parse", r.Base+"^{tree}"); err != nil || base == tree {
		return errors.Join(err, fmt.Errorf("%s changed nothing", a.Name))
	}
	out, err := git.Run(ctx, root, "merge-tree", "--write-tree", "--name-only", "--no-messages", "HEAD", head)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		_, files, _ := strings.Cut(strings.TrimSpace(out), "\n")
		return fmt.Errorf("%s conflicts with this checkout in %s — nothing was changed; its work is commit %s on %s",
			a.Name, strings.ReplaceAll(files, "\n", ", "), head[:8], a.Branch)
	}
	if err != nil {
		return err
	}
	if _, err := git.Run(ctx, root, "merge", "--ff", "--squash", "--quiet", head); err != nil {
		return err
	}
	return update(context.WithoutCancel(ctx), r.ID, func(r *Race) { r.Picked = &Pick{Agent: a.Name, Tree: tree} })
}

// Unmerged names the agents whose work a clean would lose.
func Unmerged(ctx context.Context, r Race) ([]string, error) {
	base, err := git.Line(ctx, r.Repo, "rev-parse", r.Base+"^{tree}")
	if err != nil {
		return nil, err
	}
	var out []string
	for _, a := range r.Agents {
		tree := ""
		if _, serr := os.Stat(a.Worktree); serr == nil {
			tree, err = git.Snapshot(ctx, a.Worktree)
		} else if has, herr := hasBranch(ctx, r.Repo, a.Branch); herr != nil || has {
			if err = herr; err == nil {
				tree, err = git.Line(ctx, r.Repo, "rev-parse", "refs/heads/"+a.Branch+"^{tree}")
			}
		}
		if err != nil {
			return nil, err
		}
		merged := r.Picked != nil && r.Picked.Agent == a.Name && r.Picked.Tree == tree
		if tree != "" && tree != base && !merged {
			out = append(out, a.Name)
		}
	}
	return out, nil
}

// Clean removes the race's worktrees and branches. Its conversations stay.
func Clean(ctx context.Context, r Race) error {
	release, err := lock(ctx)
	if err != nil {
		return err
	}
	defer release()
	if err := remove(ctx, r); err != nil {
		return err
	}
	r.Cleaned = time.Now()
	return save(r)
}

func remove(ctx context.Context, r Race) error {
	var errs []error
	for _, a := range r.Agents {
		if _, err := os.Lstat(a.Worktree); err == nil {
			if _, err := git.Run(ctx, r.Repo, "worktree", "remove", "--force", a.Worktree); err != nil {
				errs = append(errs, err)
				continue
			}
		}
		if _, err := git.Run(ctx, r.Repo, "worktree", "prune"); err != nil {
			errs = append(errs, err)
			continue
		}
		has, err := hasBranch(ctx, r.Repo, a.Branch)
		if err == nil && has {
			_, err = git.Run(ctx, r.Repo, "branch", "--quiet", "-D", a.Branch)
		}
		errs = append(errs, err)
	}
	if len(r.Agents) > 0 {
		_ = os.Remove(filepath.Dir(r.Agents[0].Worktree)) // only when empty
	}
	return errors.Join(errs...)
}

func hasBranch(ctx context.Context, repo, branch string) (bool, error) {
	out, err := git.Line(ctx, repo, "for-each-ref", "refs/heads/"+branch)
	return out != "", err
}
