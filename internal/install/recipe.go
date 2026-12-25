// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package install

import (
	"fmt"

	"github.com/maxpill/swrm/internal/adapter"
)

// Recipe is the vendor's own shell line that installs or updates a's CLI. It
// looks the binary up on disk: a Homebrew one has an update line of its own.
func Recipe(a adapter.Adapter, update bool) (cmd, docs string, err error) {
	id, spec := a.Info().ID, a.Descriptor().Install
	if spec == nil {
		return "", "", fmt.Errorf("%s has no install recipe", id)
	}
	cmd, verb := spec.InstallCmd, "install"
	if update {
		cmd, verb = spec.UpdateCmdFor(a.Info().Binary), "update"
	}
	if cmd == "" {
		return "", "", fmt.Errorf("%s has no scripted %s — follow %s", id, verb, spec.DocsURL)
	}
	return cmd, spec.DocsURL, nil
}

// VersionChange is what an install or update did to the version on PATH.
func VersionChange(before, after adapter.Detection) string {
	was, is := adapter.VersionToken(before.Version), adapter.VersionToken(after.Version)
	switch {
	case !after.Installed:
		return "finished, but it is not on PATH yet — open a new shell"
	case is == "":
		return "finished, but --version says nothing"
	case was == "":
		return "installed " + is
	case was == is:
		return is + " (already the newest its channel has)"
	}
	return was + " → " + is
}
