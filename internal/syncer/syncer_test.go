// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package syncer

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/adapter/claude"
	"github.com/maxpill/swrm/internal/adapter/codex"
	"github.com/maxpill/swrm/internal/filelock"
	"github.com/maxpill/swrm/internal/store"
	"github.com/maxpill/swrm/internal/testenv"
	"github.com/maxpill/swrm/internal/variant"
)

func TestMain(m *testing.M) { os.Exit(testenv.Run(m)) }

type fixture struct {
	t    *testing.T
	home string
	bin  string
	l    store.Layout
	reg  adapter.Registry
}

func newFixture(t *testing.T, manifest string) fixture {
	t.Helper()
	f := fixture{t: t, home: t.TempDir(), bin: t.TempDir()}
	for k, v := range map[string]string{
		"HOME": f.home, "SWRM_HOME": filepath.Join(f.home, ".config", "swrm"), "CLAUDE_CONFIG_DIR": "", "CODEX_HOME": "",
		"PATH": f.bin + ":/usr/bin:/bin", "SWRM_BIN": "/opt/swrm", "SWRM_NO_DETECT_CACHE": "1",
	} {
		t.Setenv(k, v)
	}
	f.version("claude", "echo 1.0")
	f.version("codex", "echo 1.0")
	f.l = store.Default()
	if manifest != "" {
		f.write(f.l.ManifestPath(), manifest)
	}
	f.reg = adapter.MustNewRegistry(claude.New(), codex.New())
	return f
}

func (f fixture) version(cli, script string) {
	f.write(filepath.Join(f.bin, cli), "#!/bin/sh\n"+script+"\n")
}

func (f fixture) write(path, body string) {
	f.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		f.t.Fatal(err)
	}
}

func (f fixture) skill(name string) {
	f.write(f.l.SkillPath(name), "---\nname: "+name+"\ndescription: d\n---\nbody\n")
}

func (f fixture) linked(name string) bool {
	_, err := os.Stat(filepath.Join(f.home, ".claude", "skills", name))
	return err == nil
}

func (f fixture) launch(ctx context.Context) []string {
	var notes []string
	BeforeLaunch(ctx, f.l, f.reg, func(s string) { notes = append(notes, s) })
	return notes
}

const autoOn = "[sync]\nauto = true\n"

func TestAutoRunsOnlyAfterTheOptIn(t *testing.T) {
	for manifest, want := range map[string]bool{"": false, "[sync]\nauto = false\n": false, autoOn: true} {
		f := newFixture(t, manifest)
		f.skill("deploy")
		res, err := Run(t.Context(), f.l, f.reg, Request{Trigger: Auto})
		if err != nil || res.Ran != want || f.linked("deploy") != want {
			t.Errorf("manifest %q: ran %v, linked %v, err %v; want %v", manifest, res.Ran, f.linked("deploy"), err, want)
		}
	}
	f := newFixture(t, "[sync]\nauto = false\n")
	f.skill("deploy")
	if res, err := Run(t.Context(), f.l, f.reg, Request{}); err != nil || !res.Ran || !f.linked("deploy") {
		t.Errorf("an explicit sync did not run: %+v, %v", res, err)
	}
}

func TestRunNamesABrokenManifest(t *testing.T) {
	f := newFixture(t, "[sync]\none_wya = true\n")
	res, err := Run(t.Context(), f.l, f.reg, Request{Trigger: Auto})
	if !errors.Is(err, ErrManifest) || !strings.Contains(err.Error(), "one_wya") || res.Ran {
		t.Errorf("res %+v, err %v", res, err)
	}
}

func TestRunReachesProfileHomes(t *testing.T) {
	f := newFixture(t, autoOn)
	f.skill("deploy")
	vs, err := variant.Load()
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(f.home, "work")
	if _, err := vs.Add(variant.Variant{CLI: "claude", Name: "work", Home: home}); err != nil {
		t.Fatal(err)
	}
	if _, err := Run(t.Context(), f.l, f.reg, Request{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, "skills", "deploy")); err != nil {
		t.Error(err)
	}
}

// one_way saved while the sync asked the CLIs for their versions must count.
func TestRunTakesOneWayFromTheManifestUnderTheLock(t *testing.T) {
	f := newFixture(t, autoOn)
	f.version("claude", "printf '[sync]\\nauto = true\\none_way = true\\n' > '"+f.l.ManifestPath()+"'; echo 1.0")
	f.write(filepath.Join(f.home, ".claude", "skills", "local", "SKILL.md"), "---\nname: local\ndescription: d\n---\nx\n")
	res, err := Run(t.Context(), f.l, f.reg, Request{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Adopted) != 0 || len(res.Pending) != 1 {
		t.Errorf("adopted %v, pending %v: the setting read before the lock was used", res.Adopted, res.Pending)
	}
	if res, err = Run(t.Context(), f.l, f.reg, Request{Adopt: true}); err != nil || len(res.Adopted) != 1 {
		t.Errorf("an explicit adopt over one_way: %v, %v", res.Adopted, err)
	}
}

func TestBeforeLaunchSaysOnlyWhatChanged(t *testing.T) {
	f := newFixture(t, autoOn)
	f.skill("deploy")
	if notes := f.launch(t.Context()); len(notes) != 1 || !strings.Contains(notes[0], "config synced") || !f.linked("deploy") {
		t.Errorf("first launch: %q, linked %v", notes, f.linked("deploy"))
	}
	old := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(f.l.LockPath(), old, old); err != nil {
		t.Fatal(err)
	}
	if notes := f.launch(t.Context()); len(notes) != 0 {
		t.Errorf("a launch with nothing to sync said %q", notes)
	}
	if st, err := os.Stat(f.l.LockPath()); err != nil || !st.ModTime().Equal(old) {
		t.Errorf("a launch with nothing to sync wrote the lock: %v", err)
	}
	f.skill("review")
	if notes := f.launch(t.Context()); len(notes) != 1 || !f.linked("review") {
		t.Errorf("after an edit: %q, linked %v", notes, f.linked("review"))
	}
}

func TestBeforeLaunchDoesNothingWithoutTheOptIn(t *testing.T) {
	f := newFixture(t, "[sync]\nauto = false\n")
	f.skill("deploy")
	if notes := f.launch(t.Context()); len(notes) != 0 || f.linked("deploy") {
		t.Errorf("notes %q, linked %v", notes, f.linked("deploy"))
	}
}

func TestBeforeLaunchReportsAFailureInOneLine(t *testing.T) {
	for name, breakIt := range map[string]func(f fixture){
		"manifest":     func(f fixture) { f.write(f.l.ManifestPath(), "[sync]\nauto = true\nbogus = 1\n") },
		"servers":      func(f fixture) { f.write(f.l.MCPFile(), "[servers.x]\nbogus = 1\n") },
		"claude file":  func(f fixture) { f.write(filepath.Join(f.home, ".claude.json"), "{broken") },
		"held by lock": func(f fixture) {},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, autoOn)
			f.skill("deploy")
			f.write(f.l.MCPFile(), "[servers.x]\ncommand = \"x\"\n")
			if name == "held by lock" {
				release, err := filelock.Acquire(t.Context(), filepath.Join(f.l.Root, ".sync.lock"))
				if err != nil {
					t.Fatal(err)
				}
				defer release()
			}
			breakIt(f)
			start := time.Now()
			notes := f.launch(t.Context())
			if len(notes) != 1 || strings.Contains(notes[0], "\n") || !strings.Contains(notes[0], "starting anyway") {
				t.Errorf("notes = %q", notes)
			}
			if d := time.Since(start); d > launchLimit+2*time.Second {
				t.Errorf("held the launch for %s", d)
			}
		})
	}
}

// A CLI whose --version hangs is inside the limit, not on top of it.
func TestBeforeLaunchBoundsTheVersionChecks(t *testing.T) {
	f := newFixture(t, autoOn)
	f.version("claude", "exec sleep 30")
	start := time.Now()
	notes := f.launch(t.Context())
	if d := time.Since(start); d > launchLimit+2*time.Second {
		t.Errorf("held the launch for %s", d)
	}
	if len(notes) != 1 || !strings.Contains(notes[0], "did not finish") {
		t.Errorf("notes = %q", notes)
	}
}

func TestBeforeLaunchIsQuietWhenInterrupted(t *testing.T) {
	f := newFixture(t, autoOn)
	f.skill("deploy")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if notes := f.launch(ctx); len(notes) != 0 || f.linked("deploy") {
		t.Errorf("notes %q, linked %v", notes, f.linked("deploy"))
	}
}

// A pass with nothing to report can still move a baseline: without it the deletion reads as a conflict.
func TestBeforeLaunchRecordsAStoreEditOfALinkedSkill(t *testing.T) {
	f := newFixture(t, autoOn)
	f.skill("demo")
	f.skill("other") // or the deletion reads as a reset
	f.launch(t.Context())
	f.write(f.l.SkillPath("demo"), "---\nname: demo\ndescription: d\n---\nedited\n")
	f.launch(t.Context())
	if err := os.Remove(filepath.Join(f.home, ".claude", "skills", "demo")); err != nil {
		t.Fatal(err)
	}
	f.launch(t.Context())
	if _, err := os.Stat(f.l.SkillPath("demo")); !os.IsNotExist(err) {
		t.Errorf("the deletion was undone: %v", err)
	}
}
