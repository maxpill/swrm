// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package install

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestShellCmdFailsWhenAPipeStageFails(t *testing.T) {
	if err := ShellCmd(context.Background(), "false | cat").Run(); err == nil {
		t.Error("a failing first stage of a pipe was reported as success")
	}
	if err := ShellCmd(context.Background(), "true | cat").Run(); err != nil {
		t.Errorf("a clean pipe failed: %v", err)
	}
}

// Tags are v-prefixed, so SWRM_VERSION=0.2.4 must fetch releases/download/v0.2.4.
func TestInstallScriptAcceptsAVersionWithoutV(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "curl"), []byte("#!/bin/sh\nexit 22\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"0.2.4", "v0.2.4"} {
		cmd := exec.Command("sh", filepath.Join("..", "..", "install.sh"))
		cmd.Env = []string{"PATH=" + bin + ":/usr/bin:/bin", "HOME=" + t.TempDir(), "SWRM_INSTALL_DIR=" + t.TempDir(), "SWRM_VERSION=" + v}
		out, _ := cmd.CombinedOutput()
		if !strings.Contains(string(out), "/releases/download/v0.2.4/swrm_0.2.4_") {
			t.Errorf("SWRM_VERSION=%s fetched the wrong URL:\n%s", v, out)
		}
	}
}
