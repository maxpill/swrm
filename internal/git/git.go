// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

// Package git runs the git binary, an optional external tool like gh.
package git

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
)

const timeout = 2 * time.Minute

// Run runs git in dir and returns its stdout. Git's own message is the error.
func Run(ctx context.Context, dir string, args ...string) (string, error) {
	return run(ctx, dir, nil, args...)
}

func run(ctx context.Context, dir string, env []string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(Env(), env...)
	out, err := adapter.Output(cmd)
	if err == nil {
		return string(out), nil
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		if said := strings.TrimSpace(string(exit.Stderr)); said != "" {
			return string(out), fmt.Errorf("git %s: %s", args[0], said)
		}
	}
	return string(out), fmt.Errorf("git %s: %w", args[0], err)
}

// Env is swrm's environment without what a git hook sets: those variables point
// every git at the hook's own repository.
func Env() []string {
	return slices.DeleteFunc(os.Environ(), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return name == "GIT_DIR" || name == "GIT_INDEX_FILE" || name == "GIT_WORK_TREE" || name == "GIT_PREFIX"
	})
}

// Snapshot is the tree of everything in dir's checkout, uncommitted and new
// files included and ignored ones not. The checkout and its index stay as they are.
func Snapshot(ctx context.Context, dir string) (string, error) {
	root, err := Root(ctx, dir)
	if err != nil {
		return "", err
	}
	index, err := Line(ctx, root, "rev-parse", "--path-format=absolute", "--git-path", "index")
	if err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp("", "swrm-index-")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	data, err := os.ReadFile(index)
	if err != nil && !os.IsNotExist(err) {
		return "", err
	}
	env := []string{"GIT_INDEX_FILE=" + filepath.Join(tmp, "index")}
	if err == nil {
		if err := os.WriteFile(filepath.Join(tmp, "index"), data, 0o600); err != nil {
			return "", err
		}
	}
	if _, err := run(ctx, root, env, "add", "-A"); err != nil {
		return "", err
	}
	tree, err := run(ctx, root, env, "write-tree")
	return strings.TrimSpace(tree), err
}

// Line is Run for a command that prints one line.
func Line(ctx context.Context, dir string, args ...string) (string, error) {
	out, err := Run(ctx, dir, args...)
	return strings.TrimSpace(out), err
}

// Root is the top of the checkout dir is in.
func Root(ctx context.Context, dir string) (string, error) {
	return Line(ctx, dir, "rev-parse", "--show-toplevel")
}

// Worktrees lists every checkout of dir's repository, the main one first.
func Worktrees(ctx context.Context, dir string) ([]string, error) {
	out, err := Run(ctx, dir, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return nil, err
	}
	var roots []string
	for _, l := range strings.Split(out, "\x00") {
		if p, ok := strings.CutPrefix(l, "worktree "); ok {
			roots = append(roots, filepath.Clean(p))
		}
	}
	return roots, nil
}
