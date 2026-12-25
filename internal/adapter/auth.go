// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package adapter

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"time"
)

// StatusOutput runs a CLI's own status command outside any project. A non-zero
// exit is not an error: the CLIs use it to say "signed out".
func StatusOutput(ctx context.Context, env []string, bin string, args ...string) (stdout, stderr string, code int, err error) {
	var out, errOut bytes.Buffer
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env, cmd.Dir = env, os.TempDir()
	cmd.Stdout, cmd.Stderr = &out, &errOut
	cmd.WaitDelay = time.Second
	err = cmd.Run()
	var exit *exec.ExitError
	switch {
	case ctx.Err() != nil:
		err = ctx.Err()
	case errors.Is(err, exec.ErrWaitDelay):
		err = nil // exited 0; only the pipe was still held open
	case errors.As(err, &exit) && exit.Exited():
		code, err = exit.ExitCode(), nil
	}
	return out.String(), errOut.String(), code, err
}
