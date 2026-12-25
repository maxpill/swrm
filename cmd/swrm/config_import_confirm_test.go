// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package main

import (
	"bufio"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/configbundle"
	"github.com/maxpill/swrm/internal/store"
)

func TestConfirmImportShowsThePlanAndDefaultsByOrigin(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	l := store.Default()
	b := configbundle.Bundle{SwrmBundle: configbundle.SchemaVersion, Files: []configbundle.File{{
		Path: "swrm/store/mcp/servers.toml", Mode: 0o600,
		Text: "[servers.a]\ncommand = \"npx\"\nargs = [\"-y\", \"pkg\"]\n",
	}}}
	for _, c := range []struct {
		gist, want bool
		prompt     string
	}{{false, true, "[Y/n]"}, {true, false, "[y/N]"}} {
		configStdin = bufio.NewScanner(strings.NewReader("\n"))
		r, w, _ := os.Pipe()
		stdout := os.Stdout
		os.Stdout = w
		got, err := confirmImport(l, b, configImportOptions{}, c.gist)
		os.Stdout = stdout
		_ = w.Close()
		out, _ := io.ReadAll(r)
		if err != nil || got != c.want {
			t.Errorf("gist=%v: got %v, %v", c.gist, got, err)
		}
		if !strings.Contains(string(out), "runs  a: npx -y pkg") || !strings.Contains(string(out), c.prompt) {
			t.Errorf("gist=%v: output lacks the command line or %s:\n%s", c.gist, c.prompt, out)
		}
	}
	configStdin = bufio.NewScanner(os.Stdin)
}
