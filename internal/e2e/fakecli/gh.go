// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
)

// fakeGH stands in for the GitHub CLI. It appends one JSON record per
// invocation to $SWRM_FAKE_GH_LOG — argv plus whatever arrived on stdin — so a
// test can assert both the exact command shape and that a bundle body travelled
// on stdin rather than in argv, where every process on the machine could read
// it.
func fakeGH(args []string) {
	stdin := ""
	if fi, err := os.Stdin.Stat(); err == nil && fi.Mode()&os.ModeCharDevice == 0 {
		if data, err := io.ReadAll(os.Stdin); err == nil {
			stdin = string(data)
		}
	}
	record(map[string]any{"args": args, "stdin": stdin})

	switch {
	case len(args) >= 2 && args[0] == "gist" && args[1] == "create":
		fmt.Println("https://gist.github.com/fake/0123456789abcdef0123456789abcdef")
	case len(args) >= 2 && args[0] == "gist" && args[1] == "view" && contains(args, "--files"):
		fmt.Println("bundle.json")
	case len(args) >= 2 && args[0] == "gist" && args[1] == "view":
		// The real `gist view --raw` prepends the gist description unless a file is named, so the fake refuses
		// calls without --filename.
		if !contains(args, "--filename") {
			fmt.Fprintln(os.Stderr, "fake gh: gist view --raw without --filename returns the description too")
			os.Exit(1)
		}
		body := os.Getenv("SWRM_FAKE_GIST_BODY")
		if path := os.Getenv("SWRM_FAKE_GIST_FILE"); path != "" {
			data, err := os.ReadFile(path)
			if err != nil {
				fmt.Fprintf(os.Stderr, "fake gh: %v\n", err)
				os.Exit(1)
			}
			body = string(data)
		}
		fmt.Print(body)
	case len(args) >= 1 && args[0] == "api":
		if contains(args, "PUT") {
			fmt.Println("https://github.com/fake/repo/blob/main/swrm/config.json")
			return
		}
		// A GET for the existing blob SHA. Absent by default: the file is new.
		if sha := os.Getenv("SWRM_FAKE_GH_SHA"); sha != "" {
			fmt.Println(sha)
			return
		}
		fmt.Fprintln(os.Stderr, "gh: HTTP 404: Not Found")
		os.Exit(1)
	default:
		fmt.Fprintf(os.Stderr, "fake gh: unhandled %v\n", args)
		os.Exit(1)
	}
}

func record(entry map[string]any) {
	path := os.Getenv("SWRM_FAKE_GH_LOG")
	if path == "" {
		return
	}
	line, err := json.Marshal(entry)
	if err != nil {
		return
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer func() { _ = f.Close() }()
	_, _ = f.Write(append(line, '\n'))
}

func contains(hay []string, needle string) bool {
	for _, h := range hay {
		if strings.EqualFold(h, needle) {
			return true
		}
	}
	return false
}
