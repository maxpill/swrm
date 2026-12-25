// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package loop

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/store"
)

// CanKeepAwake reports whether Awake does anything here.
func CanKeepAwake() bool { return runtime.GOOS == "darwin" }

// keepAwake holds off idle sleep until this process is gone, however it ends.
// It returns what went wrong, "" for nothing.
func keepAwake() string {
	if !CanKeepAwake() {
		return "keeping the computer awake needs macOS"
	}
	cmd := exec.Command("/usr/bin/caffeinate", "-i", "-s", "-w", strconv.Itoa(os.Getpid()))
	if err := cmd.Start(); err != nil {
		return "the Mac may fall asleep: " + err.Error()
	}
	go func() { _ = cmd.Wait() }()
	return ""
}

// Preflight is what may spoil a night with these CLIs in dir, for the user to
// read before they leave.
func Preflight(ctx context.Context, dir string, clis []string) []string {
	var out []string
	if home, err := config.UserHome(); err == nil && holds(dir, home) {
		out = append(out, "the agents may change everything in "+dir+"; start swrm in a project to keep them to it")
	}
	for _, a := range adapter.All() {
		if !slices.Contains(clis, a.Info().ID) {
			continue
		}
		events, err := store.Default().UntrustedHooks(a.ConfigTargets().Hooks)
		if err == nil && len(events) > 0 {
			out = append(out, a.Info().DisplayName+" skips swrm's guard until you approve it there with /hooks, so nothing would stop a dangerous command")
		}
	}
	if CanKeepAwake() && onBattery(ctx) {
		out = append(out, "the Mac runs on battery; plug it in for the night")
	}
	return out
}

// holds reports whether dir is home or a folder above it.
func holds(dir, home string) bool {
	rel, err := filepath.Rel(config.RealPathKey(dir), config.RealPathKey(home))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, "../")
}

func onBattery(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/bin/pmset", "-g", "batt").Output()
	return err == nil && strings.Contains(string(out), "'Battery Power'")
}
