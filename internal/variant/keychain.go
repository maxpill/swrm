// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package variant

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/process"
)

// KeychainService is the keychain item name for a variant's token.
func KeychainService(cli, name string) string {
	return fmt.Sprintf("swrm:%s:%s", cli, name)
}

// keychainTimeout bounds the `security` call: a locked login keychain makes
// it wait on a GUI unlock prompt, which in a terminal looks like a hang.
var keychainTimeout = 10 * time.Second

// SecurityCommand runs macOS `security` against the user's own keychains:
// inside an agy profile session HOME is the profile's, whose default keychain
// is its own.
func SecurityCommand(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "security", args...)
	if real, err := config.UserHome(); err == nil && real != "" {
		cmd.Env = process.MergeEnv(os.Environ(), []string{"HOME=" + real})
	}
	return cmd
}

// ResolveToken reads a variant's credential: the login keychain on macOS,
// elsewhere a file in its home. An unresolvable declared token is an error —
// launching anyway would run on whichever account the CLI defaults to.
func ResolveToken(cli, name, tokenRef, home string) (string, error) {
	if tokenRef == "" {
		return "", nil
	}
	if runtime.GOOS == "darwin" {
		ctx, cancel := context.WithTimeout(context.Background(), keychainTimeout)
		defer cancel()

		out, err := SecurityCommand(ctx, "find-generic-password",
			"-s", KeychainService(cli, name), "-a", os.Getenv("USER"), "-w").Output()
		if ctx.Err() != nil {
			return "", fmt.Errorf("keychain did not answer within %s for %s@%s — "+
				"is the login keychain locked?", keychainTimeout, cli, name)
		}
		if err != nil {
			return "", fmt.Errorf("no keychain token for %s@%s — run `swrm profile token %s@%s`", cli, name, cli, name)
		}
		return strings.TrimSpace(string(out)), nil
	}
	return fileToken(cli, name, home)
}

func fileToken(cli, name, home string) (string, error) {
	if home == "" {
		return "", fmt.Errorf("%s@%s has a token but no home to hold it — run `swrm profile token %s@%s`", cli, name, cli, name)
	}
	data, err := os.ReadFile(filepath.Join(home, ".swrm-token"))
	if err != nil {
		return "", fmt.Errorf("no token file for %s@%s — run `swrm profile token %s@%s`", cli, name, cli, name)
	}
	return strings.TrimSpace(string(data)), nil
}
