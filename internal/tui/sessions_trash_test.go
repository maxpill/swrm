// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"os"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/trash"
)

func TestTrashConfirmAbortsWhenSessionIsGone(t *testing.T) {
	s := newTestSessions(t)
	s.cursor = 0
	s.moveCursor(1)
	s.skipHeading(1)
	cur, ok := s.selected()
	if !ok {
		t.Fatal("no selection")
	}
	s.Update(keyMsg("x"))
	if !s.confirmTrash {
		t.Fatal("no confirm prompt")
	}
	s.dropSession(cur.CLI, cur.ID)
	if cmd := s.updateConfirmTrash(keyMsg("y")); cmd != nil {
		t.Error("trash ran for a session that no longer exists")
	}
	if !strings.Contains(s.note, "no longer") {
		t.Errorf("note = %q", s.note)
	}
}

func TestTrashConfirmActsOnThePromptedSessionNotTheCursor(t *testing.T) {
	s := newTestSessions(t)
	s.cursor = 0
	s.moveCursor(1)
	s.skipHeading(1)
	first, _ := s.selected()
	s.Update(keyMsg("x"))
	s.moveCursor(1)
	s.skipHeading(1)
	if cur, _ := s.selected(); cur.ID == first.ID && cur.CLI == first.CLI {
		t.Fatal("cursor did not move")
	}
	if s.trashTarget.ID != first.ID || s.trashTarget.CLI != first.CLI {
		t.Errorf("prompt target = %s/%s, want %s/%s", s.trashTarget.CLI, s.trashTarget.ID, first.CLI, first.ID)
	}
}

func TestTagAppliesToSessionThePromptOpenedOn(t *testing.T) {
	s := newTestSessions(t)
	s.moveCursor(1)
	opened, _ := s.selected()
	s.updateList(keyMsg("t"))
	s.moveCursor(1)
	s.tag.SetValue("zzz")
	s.updateTag(keyMsg("enter"))
	if !contains(s.meta(opened).Tags, "zzz") {
		t.Error("tag did not land on the session the prompt opened on")
	}
}

func TestTrashPromptNamesTrashTarget(t *testing.T) {
	s := newTestSessions(t)
	s.moveCursor(1)
	cur, _ := s.selected()
	s.updateList(keyMsg("x"))
	s.moveCursor(1)
	if !s.confirmTrash || s.trashTarget.ID != cur.ID {
		t.Fatalf("trash prompt not open on %s", cur.ID)
	}
	if v := s.View(frameOf(120)); !strings.Contains(v, clip(cur.Title, 40)) {
		t.Errorf("prompt does not name %q:\n%s", cur.Title, v)
	}
}

// A trash landing after the user opened a second prompt must not close it.
func TestLateTrashResultKeepsANewerPrompt(t *testing.T) {
	s := newTestSessions(t)
	s.cursor = firstSessionRow(s)
	s.confirmTrash = true
	s.Update(trashedMsg{entry: trash.Entry{CLI: "codex", SessionID: "bbb"}})
	if !s.confirmTrash {
		t.Error("an earlier trash's result closed the prompt now open")
	}
}

func TestQuitAndScreenKeysAreSwallowedByTrashConfirm(t *testing.T) {
	r, s := exportReadyRoot(t)
	press(t, r, "x")
	if !s.confirmTrash {
		t.Fatal("x did not open the trash confirm")
	}
	if _, ok := press(t, r, "q").(tea.QuitMsg); ok {
		t.Error("q quit swrm from inside the trash confirm")
	}
	press(t, r, "4")
	if r.active != ScreenSessions {
		t.Errorf("4 left the sessions screen mid-confirm: %v", r.active)
	}
}

func TestPinSavesOffUpdate(t *testing.T) {
	r, _ := exportReadyRoot(t)
	path := config.SessionCachePath()
	_ = os.Remove(path)
	_, cmd := r.Update(keyMsg("p"))
	if _, err := os.Stat(path); err == nil {
		t.Fatal("pin wrote the cache inside Update")
	}
	drain(cmd)
	if _, err := os.Stat(path); err != nil {
		t.Errorf("save command did not write the cache: %v", err)
	}
}

func TestDoubleYDoesNotTrashTwice(t *testing.T) {
	s := newTestSessions(t)
	s.cursor = 0
	s.moveCursor(1)
	s.skipHeading(1)
	s.Update(keyMsg("x"))
	if cmd := s.updateConfirmTrash(keyMsg("y")); cmd == nil {
		t.Fatal("y did not trash")
	}
	if s.confirmTrash {
		t.Error("confirm stayed open, so a second y trashes again")
	}
}
