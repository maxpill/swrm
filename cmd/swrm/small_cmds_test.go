// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/store"
)

func TestMemoryCheckJSONIsAlwaysAnArray(t *testing.T) {
	setupTestMemoryEnv(t)
	l := store.Default()
	if err := os.WriteFile(filepath.Join(l.MemoryDir(), "reference-new.md"),
		[]byte("---\nname: reference-new\ndescription: \"New\"\nmetadata:\n  type: reference\n---\n\n# New\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, errOut, err := capture(t, func() error { return runMemoryCheck([]string{"--fix", "--json"}) })
	if err != nil || out != "[]\n" || !strings.Contains(errOut, "indexed reference-new.md") {
		t.Errorf("check --fix --json: err %v\nstdout %q\nstderr %q", err, out, errOut)
	}
}

func TestEditPrintsThePathWithoutAnEditor(t *testing.T) {
	setupTestMemoryEnv(t)
	t.Setenv("VISUAL", "")
	t.Setenv("EDITOR", "")
	l := store.Default()
	skill, err := l.CreateSkill("deploy", "Deploy the site")
	if err != nil {
		t.Fatal(err)
	}
	for want, run := range map[string]func() error{
		skill: func() error { return runSkillEdit([]string{"deploy"}) },
		filepath.Join(l.MemoryDir(), "project-gadget.md"): func() error { return runMemoryEdit([]string{"gadget"}) },
	} {
		if out, _, err := capture(t, run); err != nil || !strings.Contains(out, want+"\n") {
			t.Errorf("printed %q (err %v), want %q", out, err, want)
		}
	}
}

func TestInstallRunsEveryNamedCLI(t *testing.T) {
	dir := t.TempDir()
	ran := func(name string) bool {
		_, err := os.Stat(filepath.Join(dir, name))
		return err == nil
	}
	useAdapters(t,
		recipeAdapter{id: "a", cmd: "touch '" + dir + "/a'"},
		recipeAdapter{id: "broken", cmd: "exit 3"},
		recipeAdapter{id: "b", cmd: "touch '" + dir + "/b'"})
	t.Cleanup(func() { stdinReader = nil })

	stdinReader = bufio.NewReader(strings.NewReader("y\ny\ny\n"))
	_, errOut, err := capture(t, func() error { return runInstall(true, []string{"a", "broken", "nope", "b"}) })
	if err == nil || err.Error() != "2 of 4 failed" {
		t.Errorf("err = %v, want 2 of 4 failed", err)
	}
	if !ran("a") || !ran("b") {
		t.Errorf("a ran: %v, b ran: %v", ran("a"), ran("b"))
	}
	if !strings.Contains(errOut, "swrm: broken: ") || !strings.Contains(errOut, `swrm: nope: no recipe for "nope"`) {
		t.Errorf("stderr:\n%s", errOut)
	}

	stdinReader = bufio.NewReader(strings.NewReader("y\ny\n"))
	if _, _, err := capture(t, func() error { return runInstall(false, []string{"a", "b"}) }); err != nil {
		t.Errorf("two that work: %v", err)
	}
	if _, _, err := capture(t, func() error { return runInstall(true, []string{"nope"}) }); err == nil || !strings.Contains(err.Error(), "no recipe") {
		t.Errorf("a single unknown CLI: %v", err)
	}
}

type offlineTransport struct{}

func (offlineTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("offline")
}

func TestStatsJSONAndAFailedPriceDownload(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	before := http.DefaultClient.Transport
	http.DefaultClient.Transport = offlineTransport{}
	t.Cleanup(func() { http.DefaultClient.Transport = before })

	out, errOut, err := capture(t, func() error { return runStats([]string{"--json", "--week", "--refresh-prices"}) })
	if err != nil || !strings.Contains(errOut, "could not be downloaded") {
		t.Errorf("err %v, stderr %q", err, errOut)
	}
	var report struct {
		Entries []struct{} `json:"entries"`
		Range   string     `json:"range"`
	}
	if err := json.Unmarshal([]byte(out), &report); err != nil || report.Entries == nil || report.Range != "week" {
		t.Errorf("stdout is not the report alone (%v):\n%s", err, out)
	}
	if _, errOut, err := capture(t, func() error { return runStats([]string{"--json"}) }); err != nil || errOut != "" {
		t.Errorf("err %v, stderr %q", err, errOut)
	}
}

func TestUpdateAllUpdatesWhatIsInstalledAndSaysTheVersions(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	t.Setenv("SWRM_NO_DETECT_CACHE", "1")
	dir := t.TempDir()
	at := func(name string) string { return filepath.Join(dir, name) }
	for name, v := range map[string]string{"a": "1.0.0", "b": "v2.0.0"} {
		if err := os.WriteFile(at(name), []byte(v), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	useAdapters(t,
		recipeAdapter{id: "a", cmd: "echo 1.1.0 > '" + at("a") + "'", version: at("a")},
		recipeAdapter{id: "b", cmd: "true", version: at("b")},
		recipeAdapter{id: "gone", cmd: "touch '" + at("gone") + "'", version: at("gone")})
	out, _, err := capture(t, func() error { return runInstall(true, []string{"--all", "--yes"}) })
	if err != nil || !strings.Contains(out, "1.0.0 → 1.1.0") || !strings.Contains(out, "2.0.0 (already the newest") {
		t.Errorf("update --all (err %v):\n%s", err, out)
	}
	if _, err := os.Stat(at("gone")); err == nil || strings.Contains(out, "gone") {
		t.Errorf("update --all installed a CLI that was not there:\n%s", out)
	}
	for _, args := range [][]string{{"--all", "a"}, {"--nope"}} {
		if _, _, err := capture(t, func() error { return runInstall(true, args) }); err == nil {
			t.Errorf("swrm update %v accepted", args)
		}
	}
	if _, _, err := capture(t, func() error { return runInstall(false, []string{"--all"}) }); err == nil {
		t.Error("swrm install --all accepted")
	}
}
