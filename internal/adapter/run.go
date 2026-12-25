// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package adapter

import (
	"errors"
	"os/exec"
	"time"
)

// waitDelay bounds Wait once a vendor CLI has exited or its context ended: a
// grandchild holding its pipe (OpenCode's background server) would block it indefinitely.
const waitDelay = time.Second

// Output is cmd.Output for a vendor CLI swrm waits on.
func Output(cmd *exec.Cmd) ([]byte, error) {
	cmd.WaitDelay = waitDelay
	out, err := cmd.Output()
	return out, waited(err)
}

// CombinedOutput is cmd.CombinedOutput for a vendor CLI swrm waits on.
func CombinedOutput(cmd *exec.Cmd) ([]byte, error) {
	cmd.WaitDelay = waitDelay
	out, err := cmd.CombinedOutput()
	return out, waited(err)
}

// waited drops exec.ErrWaitDelay: the CLI exited 0 and only a grandchild still
// held the pipe.
func waited(err error) error {
	if errors.Is(err, exec.ErrWaitDelay) {
		return nil
	}
	return err
}
