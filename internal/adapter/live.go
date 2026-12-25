// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package adapter

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// LiveState is what a running session is doing now.
type LiveState string

const (
	LiveWorking LiveState = "working"
	LiveWaiting LiveState = "waiting" // on the user: an approval or a question
	LiveIdle    LiveState = "idle"
	LiveFailed  LiveState = "failed"
	LiveUnknown LiveState = "unknown" // running, in a state the CLI names and swrm does not know
)

// LiveSession is a session some process has open. PID and TTY are blank when
// the CLI does not say which process that is.
type LiveSession struct {
	CLI     string    `json:"cli"`
	ID      string    `json:"id"`
	Cwd     string    `json:"cwd,omitempty"`
	Account string    `json:"account,omitempty"`
	State   LiveState `json:"state"`
	// Reason is the CLI's own word for what it waits on.
	Reason string    `json:"reason,omitempty"`
	Since  time.Time `json:"since,omitzero"`
	PID    int       `json:"pid,omitempty"`
	TTY    string    `json:"tty,omitempty"`
}

// LiveProber reports a CLI's running sessions from what the CLI records itself.
// procs is the process table: a record whose process is gone, or whose pid now
// belongs to another process, is not a session.
type LiveProber interface {
	Live(ctx context.Context, procs []Process) ([]LiveSession, error)
}

// Process is one row of the process table. TTY is a device path, blank for a
// process without a terminal.
type Process struct {
	PID     int
	TTY     string
	Start   time.Time
	Command string
}

const lstartLayout = "Mon Jan 2 15:04:05 2006"

// ParseStart reads a process start time as `ps -o lstart` prints it in UTC.
func ParseStart(s string) (time.Time, error) {
	return time.Parse(lstartLayout, strings.Join(strings.Fields(s), " "))
}

// Processes reads the process table with one ps call.
func Processes(ctx context.Context) ([]Process, error) {
	cmd := exec.CommandContext(ctx, "ps", "-axwwo", "pid=,tty=,lstart=,command=")
	cmd.Env = append(cmd.Environ(), "TZ=UTC", "LC_ALL=C")
	out, err := Output(cmd)
	if err != nil {
		return nil, fmt.Errorf("ps: %w", err)
	}
	return parseProcesses(string(out)), nil
}

func parseProcesses(out string) []Process {
	var procs []Process
	for _, l := range strings.Split(out, "\n") {
		f := strings.Fields(l)
		if len(f) < 8 {
			continue
		}
		pid, err := strconv.Atoi(f[0])
		start, errStart := ParseStart(strings.Join(f[2:7], " "))
		if err != nil || errStart != nil {
			continue
		}
		p := Process{PID: pid, Start: start, Command: strings.Join(f[7:], " ")}
		if !strings.HasPrefix(f[1], "?") && f[1] != "-" {
			p.TTY = filepath.Join("/dev", f[1])
		}
		procs = append(procs, p)
	}
	return procs
}
