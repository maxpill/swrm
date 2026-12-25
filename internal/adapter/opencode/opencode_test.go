// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package opencode

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/adapter/conformance"
)

func fixtureAdapter(t *testing.T) *Adapter {
	data := conformance.CopyTree(t, "testdata")
	// Fork and Delete shell out. They are pointed at a stand-in that implements
	// export/import/session-delete over this fixture's storage, so the suite
	// never asks the developer's real opencode about a session it has never
	// heard of.
	bin := filepath.Join(data, "fake-opencode")
	t.Setenv("SWRM_FAKE_OPENCODE_DATA", data)
	return &Adapter{DataDir: data, Bin: bin}
}

func TestConformance(t *testing.T) {
	conformance.Run(t, fixtureAdapter(t))
}

func TestListSessions(t *testing.T) {
	sessions, err := fixtureAdapter(t).ListSessions(context.Background(), adapter.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 1 {
		t.Fatalf("got %d sessions, want 1", len(sessions))
	}
	s := sessions[0]
	if s.ID != "ses_test123" {
		t.Errorf("ID = %q", s.ID)
	}
	if s.Title != "Quick test" {
		t.Errorf("Title = %q", s.Title)
	}
	if s.Cwd != "/Users/test/proj" {
		t.Errorf("Cwd = %q", s.Cwd)
	}
	if s.LastActiveAt.UnixMilli() != 1769699616011 {
		t.Errorf("LastActiveAt = %v", s.LastActiveAt)
	}
}

func TestResumeCommand(t *testing.T) {
	spec, err := fixtureAdapter(t).ResumeCommand(adapter.Session{ID: "ses_x", Cwd: "/tmp"})
	if err != nil {
		t.Fatal(err)
	}
	if len(spec.Args) != 2 || spec.Args[0] != "--session" {
		t.Errorf("Args = %v", spec.Args)
	}
}

// A legacy assistant message records modelID at the top level.
func TestSessionReportsTheModelAndMessageCount(t *testing.T) {
	a := fixtureAdapter(t)
	sessions, err := a.ListSessions(context.Background(), adapter.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	s := sessions[0]

	if s.Model != "gpt-4o" {
		t.Errorf("Model = %q, want gpt-4o from top-level modelID", s.Model)
	}
	if s.MessageCount != 2 {
		t.Errorf("MessageCount = %d, want 2", s.MessageCount)
	}
	// OpenCode records no git information anywhere, so this stays blank rather
	// than being inferred from the working directory.
	if s.Branch != "" {
		t.Errorf("Branch = %q, want blank — OpenCode records no git data", s.Branch)
	}
}

func TestMessagesAttributeTheAssistantTurnToItsModel(t *testing.T) {
	a := fixtureAdapter(t)
	sessions, _ := a.ListSessions(context.Background(), adapter.ListOpts{})
	msgs, err := a.Messages(context.Background(), sessions[0])
	if err != nil {
		t.Fatal(err)
	}
	var speakers []string
	for _, m := range msgs {
		speakers = append(speakers, m.Speaker)
	}
	if !slices.Contains(speakers, "gpt-4o") {
		t.Errorf("speakers = %v, want the assistant turn attributed to gpt-4o", speakers)
	}
}

// OpenCode loads its global AGENTS.md natively. Pointing instructions[] at the
// store's copy as well handed it the same rules twice.
func TestConfigTargetsRulesAreTheNativeAgentsFile(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	tg := (&Adapter{}).ConfigTargets()
	if want := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "opencode", "AGENTS.md"); tg.RulesFile != want {
		t.Errorf("RulesFile = %s, want %s", tg.RulesFile, want)
	}
	if tg.RulesStrategy != adapter.ManagedBlock {
		t.Errorf("RulesStrategy = %v, want ManagedBlock", tg.RulesStrategy)
	}
}

// plan and build are built-in primaries; a subagent file of either name demotes it.
func TestConfigTargetsReserveBuiltinPrimaryAgents(t *testing.T) {
	spec := (&Adapter{}).ConfigTargets().Agents
	for _, n := range []string{"build", "plan"} {
		if !spec.Reserves(n) {
			t.Errorf("%s not reserved", n)
		}
	}
	for _, n := range []string{"explore", "general"} {
		if spec.Reserves(n) {
			t.Errorf("%s is a built-in subagent; overriding it is fine", n)
		}
	}
}

func TestLegacyChildArchivedAndDefaultTitle(t *testing.T) {
	a := fixtureAdapter(t)
	dir := filepath.Join(a.DataDir, "storage", "session", "global")
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("ses_child.json", `{"id":"ses_child","parentID":"ses_test123","title":"Sub","time":{"created":1,"updated":2}}`)
	write("ses_arch.json", `{"id":"ses_arch","title":"Old","time":{"created":1,"updated":2,"archived":3}}`)
	write("ses_named.json", `{"id":"ses_named","slug":"calm-sky","title":"New session - 2026-08-12T10:00:00.000Z","time":{"created":1,"updated":2}}`)
	msgDir := filepath.Join(a.DataDir, "storage", "message", "ses_named")
	partDir := filepath.Join(a.DataDir, "storage", "part", "msg_named")
	for _, d := range []string{msgDir, partDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(msgDir, "msg_named.json"), []byte(`{"id":"msg_named","role":"user","time":{"created":5}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(partDir, "prt_1.json"), []byte(`{"type":"text","text":"port the importer"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	sessions, err := a.ListSessions(context.Background(), adapter.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	titles := map[string]string{}
	for _, s := range sessions {
		titles[s.ID] = s.Title
	}
	if len(titles) != 2 || titles["ses_named"] != "port the importer" {
		t.Errorf("titles = %v, want ses_test123 and ses_named (titled from its prompt)", titles)
	}
}

// A tool-heavy message puts its answer in its last part; all of them are read.
func TestPartsRichReadsEveryPart(t *testing.T) {
	dataDir := t.TempDir()
	partDir := filepath.Join(dataDir, "storage", "part", "msg_long")
	if err := os.MkdirAll(partDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := range 30 {
		body := `{"type":"tool","tool":"bash","state":{"input":{"command":"ls"}}}`
		if i == 29 {
			body = `{"type":"text","text":"the answer"}`
		}
		if err := os.WriteFile(filepath.Join(partDir, fmt.Sprintf("prt_%02d.json", i)), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	text, tools := (&Adapter{}).partsRich(dataDir, "msg_long")
	if text != "the answer" || len(tools) != 29 {
		t.Errorf("text = %q, %d tools", text, len(tools))
	}
}

// opencode-ai on npm is OpenCode 1 (1.19.x); OpenCode 2 ships as @opencode/cli
// and upgrades itself.
func TestInstallRecipeIsOpenCode2(t *testing.T) {
	in := (&Adapter{}).Descriptor().Install
	if in.InstallCmd != "npm install -g @opencode/cli" || in.UpdateCmd != "opencode upgrade" {
		t.Fatalf("install = %q, update = %q", in.InstallCmd, in.UpdateCmd)
	}
}
