// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/loop"
	"github.com/maxpill/swrm/internal/session"
)

func fixtureLoopForm() loopFormMsg {
	return loopFormMsg{loopOffer: loopOffer{
		awake: true,
		targets: []loopTarget{
			{cli: "claude", profile: "standard", label: "claude", note: "week 12% · resets Sat 11:00"},
			{cli: "claude", profile: "work", label: "claude@work", note: "week 64% · resets Sat 11:00"},
			{cli: "claude", profile: "spare", label: "claude@spare", note: "signed out", off: true},
			{cli: "codex", profile: "standard", label: "codex"},
		},
		projects: []loopProject{
			{dir: "/Users/test/acme/api", splits: true}, {dir: "/Users/test/docs"},
			{dir: "/Users/test", warning: "the agents may change everything in /Users/test; choose a project to keep them to it"},
		},
		risks: []loop.Warning{
			{CLI: "codex", Text: "Codex skips swrm's guard until you approve it there with /hooks, so nothing would stop a dangerous command"},
			{Text: "the Mac runs on battery; plug it in for the night"},
		},
	}}
}

// changeForm is what a change or a resume of a loop on screen loads.
func changeForm(s *loopScreen, i int, resume bool) loopFormMsg {
	msg := fixtureLoopForm()
	v := s.loops[i]
	msg.of, msg.resume, msg.projects = &v, resume, nil
	return msg
}

func openLoopForm(t *testing.T) *loopScreen {
	t.Helper()
	s := fixtureLoopScreen(t, wideWidth)
	s.loops = nil
	s.Update(fixtureLoopForm())
	return s
}

func TestALoopStartsFromTheForm(t *testing.T) {
	var got []loop.Options
	fakeLoops(t, func(o loop.Options) error {
		got = append(got, o)
		if len(got) == 1 {
			return errors.New("the folder is busy")
		}
		return nil
	})
	s := openLoopForm(t)
	loopSettle(s, loopType(s, "First line", "enter", "n quits nothing", "ctrl+s"))
	if s.form == nil || !strings.Contains(s.form.err, "at least one agent") {
		t.Fatal("a loop without agents left the form")
	}
	// The second folder, two of claude, one of claude@work, past the one that is
	// signed out, an end, and the folder shared.
	loopSettle(s, loopType(s, "down", "right", "down", "2", "down", "right", "down", "down", "8h", "down", " ", "down", "right", "right", "ctrl+s"))
	if s.form == nil || s.form.err != "the folder is busy" || s.form.Value(s.form.at("claude")) != "2" {
		t.Fatal("a failed start did not come back to the form with the reason")
	}
	loopSettle(s, loopType(s, "ctrl+s"))
	want := loop.Options{
		Prompt: "First line\nn quits nothing", Dir: "/Users/test/docs", Place: loop.Here, Awake: true, Until: fixtureTime.Add(8 * time.Hour),
		Agents: []loop.Want{{CLI: "claude", Profile: "standard", Count: 2, Loose: true}, {CLI: "claude", Profile: "work", Count: 1, Loose: true}},
	}
	if len(got) != 2 || !reflect.DeepEqual(got[1], want) {
		t.Errorf("started\n%+v\nwant\n%+v", got, want)
	}
	if v, _ := s.selected(); v.ID != "new-one" || s.form != nil || !strings.Contains(s.note, "uncommitted changes") {
		t.Errorf("after the start: %q selected, note %q", v.ID, s.note)
	}
}

func TestACancelledLoopKeepsItsPrompt(t *testing.T) {
	s := openLoopForm(t)
	loopType(s, "A long prompt", "esc")
	if s.form != nil {
		t.Fatal("esc left the form open")
	}
	s.Update(fixtureLoopForm())
	if got := s.form.Value(0); got != "A long prompt" {
		t.Errorf("the prompt came back as %q", got)
	}
}

func TestANewLoopStartsFromTheLastOne(t *testing.T) {
	s := fixtureLoopScreen(t, wideWidth)
	s.loops[0].SameChat = true
	s.Update(fixtureLoopForm())
	f := s.form
	if f.Value(0) != "" || f.Value(f.at("claude@work")) != "2" || f.Value(f.at("codex")) != "1" || f.Value(f.at("each round")) != loopSameChat || f.Value(f.at("until")) != "07:00" {
		t.Errorf("a new form holds %v", f.Values())
	}
	// ↑ goes through the earlier loops and back to what was typed.
	loopType(s, "mine", "up")
	if f.Value(0) != fixtureLoops()[0].Prompt {
		t.Fatalf("↑ brought %q", f.Value(0))
	}
	loopType(s, "up")
	if f.Value(0) != "Read the docs" || f.Value(f.at("claude@work")) != "0" || f.Value(f.at("where")) != "~/docs" || f.Value(f.at("until")) != "" {
		t.Errorf("the second ↑ brought %v", f.Values())
	}
	if loopType(s, "up", "up"); f.Value(0) != "mine" {
		t.Errorf("the typed prompt came back as %q", f.Value(0))
	}
	if loopType(s, "up", "down", "down"); f.focus != 0 {
		t.Error("↓ left a long prompt from its first line")
	}
}

func TestTheFormSaysWhatWillStart(t *testing.T) {
	s := openLoopForm(t)
	f := s.form
	see := func(when string, want ...string) {
		t.Helper()
		says := f.preview + "\n" + strings.Join(f.warns, "\n") + "\n" + f.fields[f.at("more")].says + "\n" + f.fields[f.at("until")].note
		for _, w := range want {
			if absent, ok := strings.CutPrefix(w, "no "); ok == strings.Contains(says, absent) && (ok || !strings.Contains(says, w)) {
				t.Errorf("%s: want %q in\n%s", when, w, says)
			}
		}
	}
	see("empty", "nobody works yet", "no battery", "until you stop it")
	loopType(s, "Go", "down", "down", "1")
	see("one agent", "1 agent: claude, in ~/acme/api, until you stop it", "battery", "no Codex skips", "in the folder itself")
	loopType(s, "down", "2", "down", "1")
	see("four agents", "4 agents: claude, 2 claude@work, codex, a worktree each", "Codex skips", "no share one folder")
	loopType(s, "down", "8h")
	see("an end", "until Fri 20:00", "in 8h")
	f.focusField(f.at("where"))
	loopType(s, "right")
	see("no repository", "in ~/docs", "share one folder")
	loopType(s, "right")
	see("the home folder", "everything in /Users/test")
	f.focusField(f.at("more"))
	loopType(s, " ", "down", "right")
	see("worktrees where there can be none", "need a git repository")
}

func TestALoopChangesWhileItRuns(t *testing.T) {
	did := fakeLoops(t, nil)
	s := fixtureLoopScreen(t, wideWidth)
	s.Update(changeForm(s, 0, false))
	f := s.form
	if !strings.Contains(f.preview, "nothing is changed") {
		t.Errorf("an untouched form says %q", f.preview)
	}
	f.focusField(f.at("claude@work"))
	if loopType(s, "left", "backspace"); f.Value(f.focus) != "2" {
		t.Errorf("the form takes agents away: %s", f.Value(f.focus))
	}
	loopType(s, "3")
	if f.Value(f.focus) != "3" {
		t.Fatalf("%s agents", f.Value(f.focus))
	}
	f.fields[0].area.SetValue("Another prompt")
	f.refresh()
	if f.preview != "the next rounds get the new prompt, claude@work joins" {
		t.Errorf("the form says %q", f.preview)
	}
	loopSettle(s, loopType(s, "ctrl+s"))
	wantDid(t, did, `change find-one-slow-test to "Another prompt" until Sat 07:00, same chat false, add [{claude work 1 true}]`)
	if s.form != nil || !strings.Contains(s.note, "from the next round") {
		t.Errorf("note %q", s.note)
	}
}

func TestAnEndedLoopResumesFromTheForm(t *testing.T) {
	did := fakeLoops(t, nil)
	s := fixtureLoopScreen(t, wideWidth)
	s.cursor = 1
	s.Update(changeForm(s, 1, true))
	s.form.focusField(s.form.at("until"))
	loopSettle(s, loopType(s, "14:30", "ctrl+s"))
	wantDid(t, did,
		`change read-the-docs to "Read the docs" until 14:30, same chat false, add []`,
		"resume read-the-docs until 14:30 with [codex]")
}

func TestLoopTargetsLeaveOutTheSignedOut(t *testing.T) {
	var got []string
	for _, tg := range loopTargets(allAdapters(t), fixtureCLIs()[:2], fixtureTime) {
		says := tg.label + "=" + tg.profile
		if tg.off {
			says += " off"
		}
		got = append(got, says)
	}
	want := []string{"claude=standard", "claude@work=work", "claude@spare=spare off", "claude@qwen=qwen", "claude@glm=glm", "codex=standard", "codex@second=second"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}
}

func TestLoopFoldersAreTheLatestProjects(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv(config.UserHomeEnv, "")
	t.Setenv("SWRM_HOME", filepath.Join(home, ".swrm"))
	dir := func(name string) string {
		p := filepath.Join(home, name)
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	api, docs, old, race := dir("api"), dir("docs"), dir("old"), dir(".swrm/race/fix/codex")
	var sessions []adapter.Session
	for i, cwd := range []string{docs, race, home, filepath.Join(home, "gone"), api, docs} {
		sessions = append(sessions, adapter.Session{CLI: "codex", ID: string(rune('a' + i)), Cwd: cwd, LastActiveAt: fixtureTime.Add(-time.Duration(i) * time.Hour)})
	}
	cache := &session.Cache{Version: session.CacheVersion, Sessions: sessions}
	if err := cache.Save(config.SessionCachePath()); err != nil {
		t.Fatal(err)
	}
	folders := func(workDir string) (out []string) {
		for _, p := range loopFolders(t.Context(), workDir, []string{old, docs}) {
			out = append(out, strings.TrimPrefix(p.dir, home))
		}
		return out
	}
	if got, want := folders(api), []string{"/api", "/docs", "/old"}; !reflect.DeepEqual(got, want) {
		t.Errorf("in a project: %v, want %v", got, want)
	}
	if got, want := folders(home), []string{"/docs", "/api", "/old", ""}; !reflect.DeepEqual(got, want) {
		t.Errorf("in the home folder: %v, want %v", got, want)
	}
}

func TestTheLoopFormFitsAShortTerminal(t *testing.T) {
	s := fixtureLoopScreen(t, narrowWidth)
	s.Update(fixtureLoopForm())
	s.form.err = "something is wrong"
	s.form.focusField(s.form.at("more"))
	loopType(s, " ")
	s.form.focusField(0)
	const height = 20
	for {
		s.form.err = "something is wrong"
		view := ansi.Strip(s.View(Frame{Width: narrowWidth, Height: height, T: s.t}))
		label := s.form.fields[s.form.focus].label
		if n := strings.Count(view, "\n") + 1; n > height {
			t.Fatalf("%s: %d rows in %d", label, n, height)
		}
		if !strings.Contains(view, "❯ "+label) || !strings.Contains(view, "something is wrong") {
			t.Errorf("%s or the error is out of view:\n%s", label, view)
		}
		if !s.form.step(1) {
			break
		}
	}
	if label := s.form.fields[s.form.focus].label; label != "keep awake" {
		t.Errorf("↓ ends at %s", label)
	}
}

func TestCountFieldTakesDigitsAndSteps(t *testing.T) {
	fld := countField("x", "", 0, 20)
	for _, step := range []struct {
		key  string
		want int
	}{{"1", 1}, {"2", 12}, {"9", 9}, {"right", 10}, {"left", 9}, {"backspace", 0}, {"left", 0}, {"2", 2}, {"0", 20}, {"right", 20}, {"z", 20}, {"15", 15}} {
		if fld.countKey(step.key, []rune(step.key)); fld.n != step.want {
			t.Errorf("after %q: %d, want %d", step.key, fld.n, step.want)
		}
	}
}

func TestALongPromptStaysInView(t *testing.T) {
	s := openLoopForm(t)
	text := strings.Repeat("Fix the oldest file first and write it down ", 6) + "THE-END"
	see := func(when string, want ...string) {
		t.Helper()
		view := strings.Join(strings.Fields(ansi.Strip(s.View(frameOf(wideWidth)))), " ")
		for _, w := range want {
			if !strings.Contains(view, w) {
				t.Errorf("%s: no %q in\n%s", when, w, ansi.Strip(s.View(frameOf(wideWidth))))
			}
		}
	}
	for word := range strings.FieldsSeq(text) {
		s.updateKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(word)}) // as a terminal sends fast typing
		s.updateKey(tea.KeyMsg{Type: tea.KeySpace, Runes: []rune(" ")})
	}
	see("typed", "Fix the oldest", "THE-END")
	if s.form.focus != 0 || s.form.Value(0) != text {
		t.Fatalf("field %d holds %q", s.form.focus, s.form.Value(0))
	}
	loopType(s, "down")
	see("left", "Fix the oldest", "THE-END")
	s.form.focusField(0)
	loopType(s, strings.Repeat("\nmore", 20), "enter", "LAST")
	see("longer than the area", "LAST")
	s.Update(tea.WindowSizeMsg{Width: narrowWidth, Height: testHeight})
	see("narrowed", "LAST")
}
