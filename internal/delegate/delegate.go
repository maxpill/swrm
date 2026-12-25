// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

// Package delegate runs one task in another CLI, headless, and returns its
// answer. `swrm ask`, the A2A server and `swrm loop` are its callers.
package delegate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/maxpill/swrm/internal/account"
	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/filelock"
	"github.com/maxpill/swrm/internal/guard"
	"github.com/maxpill/swrm/internal/launch"
	"github.com/maxpill/swrm/internal/process"
	"github.com/maxpill/swrm/internal/variant"
)

// DepthEnv counts how many tasks deep a session runs, so agents that ask each
// other stop.
const DepthEnv = "SWRM_ASK_DEPTH"

const maxDepth = 2

// stopGrace is how long a cancelled task has to end before its processes are killed.
const stopGrace = 3 * time.Second

// Task is one turn. Session continues a conversation from the history, in its
// folder and on its account, and overrides CLI, Variant and Dir. SessionID
// continues one Run started, on the Variant its Result named.
type Task struct {
	CLI       string
	Variant   string
	Dir       string
	SessionID string
	Session   *adapter.Session
	Prompt    string
	Access    adapter.Access
	Timeout   time.Duration
}

// Result is what a finished task left: its answer and the session to continue.
type Result struct {
	CLI       string
	Variant   string
	SessionID string
	Text      string
}

// AccessFor is the access of a task that may write, or may only read.
func AccessFor(write bool) adapter.Access {
	if write {
		return adapter.Write
	}
	return adapter.ReadOnly
}

// CanTake is an error for a CLI that takes no tasks with this access.
func CanTake(a adapter.Adapter, access adapter.Access) error {
	err := adapter.ErrNotSupported
	if runner, ok := a.(adapter.TaskRunner); ok {
		_, err = runner.TaskCommand(adapter.TaskOptions{Access: access, Env: os.Environ()})
	}
	if errors.Is(err, adapter.ErrNotSupported) {
		return cannotTake(a, err)
	}
	return nil
}

func cannotTake(a adapter.Adapter, err error) error {
	return fmt.Errorf("%s cannot take a task like this: %w", a.Info().DisplayName, err)
}

// Run runs t and calls note for warnings and tool for each tool call as it
// ends. The Result names the session even when the task failed after it began.
func Run(ctx context.Context, t Task, note func(string), tool func(adapter.ToolCall)) (Result, error) {
	if strings.TrimSpace(t.Prompt) == "" {
		return Result{}, errors.New("the task is empty")
	}
	depth, err := Depth()
	if err != nil {
		return Result{}, err
	}
	if t.Session != nil {
		t.CLI, t.Dir, t.SessionID = t.Session.CLI, t.Session.Cwd, t.Session.ID
	}
	a, ok := adapter.ByID(t.CLI)
	if !ok {
		return Result{}, fmt.Errorf("no adapter for %q", t.CLI)
	}
	runner, ok := a.(adapter.TaskRunner)
	if !ok {
		return Result{}, cannotTake(a, adapter.ErrNotSupported)
	}
	dir, err := filepath.Abs(t.Dir)
	if err != nil {
		return Result{}, err
	}
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return Result{}, fmt.Errorf("%s is not a folder", dir)
	}

	if t.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, t.Timeout)
		defer cancel()
	}
	env, name, err := taskEnv(ctx, t, dir, note)
	if err != nil {
		return Result{}, err
	}
	switch r := guard.CheckAll(ctx, t.CLI, env); r.Level {
	case guard.Warn:
		note(r.Message)
	case guard.Block:
		return Result{}, errors.New(r.Message)
	}
	env = process.MergeEnv(env, []string{DepthEnv + "=" + strconv.Itoa(depth+1)})

	res := Result{CLI: t.CLI, Variant: name, SessionID: t.SessionID}
	spec, err := runner.TaskCommand(adapter.TaskOptions{Dir: dir, SessionID: t.SessionID, Access: t.Access, Env: env})
	if errors.Is(err, adapter.ErrNotSupported) {
		return Result{}, cannotTake(a, err)
	}
	if err != nil {
		return Result{}, err
	}
	// A loop holds its folders itself: its agents may share one.
	if t.Access == adapter.Write {
		release, err := LockDir(dir)
		if err != nil {
			return Result{}, err
		}
		defer release()
	}
	err = run(ctx, a, runner, spec, env, t, &res, tool)
	if errors.Is(err, context.DeadlineExceeded) {
		err = fmt.Errorf("%s did not finish within %s", a.Info().DisplayName, t.Timeout)
	}
	return res, err
}

// Depth is how many tasks deep this process runs, an error once it is too deep
// to start another.
func Depth() (int, error) {
	depth, _ := strconv.Atoi(os.Getenv(DepthEnv))
	if depth >= maxDepth {
		return depth, fmt.Errorf("this session is already %d tasks deep; do the work here instead of asking another agent", depth)
	}
	return depth, nil
}

func taskEnv(ctx context.Context, t Task, dir string, note func(string)) (env []string, name string, err error) {
	if t.Session != nil {
		env, err = account.SessionEnv(*t.Session)
		return env, t.Session.Account, err
	}
	vs, err := variant.Load()
	if err != nil {
		return nil, "", err
	}
	v, env, err := launch.Prepare(vs, t.CLI, t.Variant, dir, nil, func(v *variant.Variant, explicit bool) *variant.Variant {
		picked, why := account.Failover(ctx, vs, v, explicit)
		if why != "" {
			note(why)
		}
		return picked
	})
	if err != nil {
		return nil, "", err
	}
	return env, v.Name, nil
}

// LockDir lets one writing task, or one loop, at a time into a folder.
func LockDir(dir string) (func(), error) {
	sum := sha256.Sum256([]byte(config.RealPathKey(dir)))
	now, cancel := context.WithCancel(context.Background())
	cancel()
	release, err := filelock.Acquire(now, filepath.Join(config.Home(), "state", "ask", hex.EncodeToString(sum[:8])+".lock"))
	if errors.Is(err, context.Canceled) {
		return nil, fmt.Errorf("another writing task or loop is running in %s; wait for it or use another worktree", dir)
	}
	return release, err
}

func run(ctx context.Context, a adapter.Adapter, runner adapter.TaskRunner, spec process.Spec, env []string, t Task, res *Result, tool func(adapter.ToolCall)) error {
	cmd := exec.CommandContext(ctx, spec.Cmd, spec.Args...)
	cmd.Dir, cmd.Env = spec.Dir, env
	cmd.Stdin = strings.NewReader(t.Prompt)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
	cmd.WaitDelay = stopGrace

	var done bool
	var failed, lastText string
	stdout := &lines{fn: func(line []byte) {
		ev := runner.ParseTaskEvent(line)
		if ev.SessionID != "" {
			res.SessionID = ev.SessionID
		}
		if ev.Text != "" {
			lastText = ev.Text
		}
		if ev.Tool != nil {
			tool(*ev.Tool)
		}
		if ev.Done {
			done, failed, res.Text = true, ev.Err, ev.Result
		}
	}}
	stderr := &tail{max: 4096}
	cmd.Stdout, cmd.Stderr = stdout, stderr

	err := cmd.Run()
	if ctx.Err() != nil {
		if cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
		return ctx.Err()
	}
	stdout.flush()
	// Servers and watchers a round leaves behind would pile up over a night.
	if t.Access == adapter.Full && cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	// The CLI exited 0 and only a grandchild still held its output.
	if errors.Is(err, exec.ErrWaitDelay) {
		err = nil
	}
	if res.Text == "" {
		res.Text = lastText
	}
	res.Text = strings.TrimSpace(res.Text)
	name := a.Info().DisplayName
	switch {
	case failed != "":
		return fmt.Errorf("%s: %s", name, strings.TrimSpace(failed))
	case err != nil:
		return fmt.Errorf("%s: %w: %s", name, err, strings.TrimSpace(stderr.String()))
	case !done:
		return fmt.Errorf("%s stopped before it finished: %s", name, strings.TrimSpace(stderr.String()))
	case res.Text == "":
		return fmt.Errorf("%s finished without an answer", name)
	}
	return nil
}

// lines calls fn for each full line written to it, however long.
type lines struct {
	buf bytes.Buffer
	fn  func([]byte)
}

func (l *lines) Write(p []byte) (int, error) {
	n := len(p)
	for {
		i := bytes.IndexByte(p, '\n')
		if i < 0 {
			l.buf.Write(p)
			return n, nil
		}
		l.buf.Write(p[:i])
		l.flush()
		p = p[i+1:]
	}
}

func (l *lines) flush() {
	if l.buf.Len() > 0 {
		l.fn(l.buf.Bytes())
		l.buf.Reset()
	}
}

// tail keeps the last max bytes written to it.
type tail struct {
	max int
	buf []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.buf = append(t.buf, p...)
	if over := len(t.buf) - t.max; over > 0 {
		t.buf = append([]byte(nil), t.buf[over:]...)
	}
	return len(p), nil
}

func (t *tail) String() string { return strings.ToValidUTF8(string(t.buf), "") }
