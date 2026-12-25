// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// fakeLogin answers the status and login commands in the words of the real
// CLIs. The login is a file in the home the CLI was started with, so what swrm
// shows proves which home it asked about.
func fakeLogin(cli string, args []string) bool {
	var dir string
	switch cli {
	case "claude":
		dir = envOr("CLAUDE_CONFIG_DIR", ".claude")
	case "codex":
		dir = envOr("CODEX_HOME", ".codex")
	case "agy":
		dir = envOr("", ".gemini")
	default:
		return false
	}
	file := filepath.Join(dir, "fake-login")
	who, _ := os.ReadFile(file)
	status := func(out *os.File, in, notIn string) {
		if len(who) == 0 {
			_, _ = fmt.Fprintln(out, notIn)
			os.Exit(1)
		}
		_, _ = fmt.Fprintln(out, strings.ReplaceAll(in, "WHO", string(who)))
	}
	switch cli + " " + strings.Join(args, " ") {
	case "claude auth status --json":
		status(os.Stdout, `{"loggedIn":true,"authMethod":"claude.ai","email":"WHO","orgId":"WHO","subscriptionType":"max"}`, `{"loggedIn":false}`)
	case "codex login status":
		status(os.Stderr, "Logged in using ChatGPT", "Not logged in")
	case "agy login --status":
		status(os.Stderr, "Signed in as WHO (Google OAuth).", "Error: not signed in; run 'agy login' to sign in")
	case "claude auth login", "codex login", "agy login":
		_ = os.MkdirAll(dir, 0o700)
		if err := os.WriteFile(file, []byte(strings.TrimPrefix(filepath.Base(dir), ".")+"@example.com"), 0o600); err != nil {
			_, _ = fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println("Login successful.")
	default:
		return false
	}
	return true
}

func envOr(name, underHome string) string {
	if v := os.Getenv(name); name != "" && v != "" {
		return v
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, underHome)
}
