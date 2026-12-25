// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package install

import (
	"context"
	"os/exec"
)

// ShellCmd runs a vendor recipe under bash with pipefail, so a failed
// `curl … | bash` is not reported as success.
func ShellCmd(ctx context.Context, recipe string) *exec.Cmd {
	return exec.CommandContext(ctx, "bash", "-o", "pipefail", "-c", recipe)
}
