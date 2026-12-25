// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package e2e

import (
	"strings"
	"testing"
)

// `/model` in one CLI reaches the store at the next launch, and a store change its CLI.
func TestModelSyncsAcrossLaunches(t *testing.T) {
	h := newHome(t)
	h.write(".claude/settings.json", `{"model": "sonnet", "effortLevel": "high"}`)
	h.write(".codex/config.toml", "model = \"gpt-6\"\n")
	h.mustRun("sync")
	const models = ".config/swrm/store/models.toml"
	if got := readFile(t, h.path(models)); !strings.Contains(got, "sonnet") || !strings.Contains(got, "gpt-6") {
		t.Fatalf("models.toml:\n%s", got)
	}
	h.write(".codex/config.toml", strings.Replace(readFile(t, h.path(".codex/config.toml")), "gpt-6", "gpt-7", 1))
	h.mustRun("claude")
	if got := readFile(t, h.path(models)); !strings.Contains(got, "gpt-7") {
		t.Errorf("a CLI's change did not reach the store:\n%s", got)
	}
	h.mustRun("model", "set", "claude", "opus", "--effort", "xhigh")
	if got := readFile(t, h.path(".claude/settings.json")); !strings.Contains(got, `"opus"`) || !strings.Contains(got, `"xhigh"`) {
		t.Errorf("settings.json:\n%s", got)
	}
	if out := h.mustRun("model"); !strings.Contains(out, "opus") || !strings.Contains(out, "gpt-7") {
		t.Errorf("swrm model:\n%s", out)
	}
	if out := h.mustRun("sync"); !strings.Contains(out, "already in sync") {
		t.Errorf("second sync:\n%s", out)
	}
}
