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

// keepAwake holds off idle sleep until stop or until this process is gone,
// however it ends. problem is what went wrong, "" for nothing.
func keepAwake() (stop func(), problem string) {
	if !CanKeepAwake() {
		return nil, "keeping the computer awake needs macOS"
	}
	cmd := exec.Command("/usr/bin/caffeinate", "-i", "-s", "-w", strconv.Itoa(os.Getpid()))
	if err := cmd.Start(); err != nil {
		return nil, "the Mac may fall asleep: " + err.Error()
	}
	go func() { _ = cmd.Wait() }()
	return func() { _ = cmd.Process.Kill() }, ""
}

// Warning is what may spoil a night: with one CLI, or with any when CLI is "".
type Warning struct{ CLI, Text string }

// DirWarning is what may go wrong with agents let loose in dir, "" for nothing.
func DirWarning(dir string) string {
	if home, err := config.UserHome(); err != nil || !holds(dir, home) {
		return ""
	}
	return "the agents may change everything in " + dir + "; choose a project to keep them to it"
}

// Preflight is what may spoil a night with these CLIs, for the user to read
// before they leave.
func Preflight(ctx context.Context, clis []string) []Warning {
	var out []Warning
	for _, a := range adapter.All() {
		if !slices.Contains(clis, a.Info().ID) {
			continue
		}
		events, err := store.Default().UntrustedHooks(a.ConfigTargets().Hooks)
		if err == nil && len(events) > 0 {
			out = append(out, Warning{CLI: a.Info().ID, Text: a.Info().DisplayName + " skips swrm's guard until you approve it there with /hooks, so nothing would stop a dangerous command"})
		}
	}
	if CanKeepAwake() && onBattery(ctx) {
		out = append(out, Warning{Text: "the Mac runs on battery; plug it in for the night"})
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
