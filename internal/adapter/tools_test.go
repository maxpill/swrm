// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package adapter

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestNewToolCall(t *testing.T) {
	cases := []struct {
		name, in, summary string
		files             []string
	}{
		{"Bash", `{"command":"set -eu\n# run\ngo test ./...\nmore","description":"x"}`, "go test ./...; more", nil},
		{"Edit", `{"file_path":"/a/b.go","old_string":"x"}`, "/a/b.go", []string{"/a/b.go"}},
		{"NotebookEdit", `{"notebook_path":"/n.ipynb"}`, "", []string{"/n.ipynb"}},
		{"Read", `{"file_path":"/a/b.go"}`, "/a/b.go", nil},
		{"shell", `{"command":["bash","-lc","ls   -la"]}`, "ls -la", nil},
		{"exec", `{"command":["git","status"]}`, "git status", nil},
		{"write", `{"filePath":"/w.go"}`, "/w.go", []string{"/w.go"}},
		{"Weird", `"nope"`, "", nil},
		{"run_command", `{"CommandLine":"git status","Cwd":"/p","toolSummary":"check git"}`, "git status", nil},
		{"read_file", `{"Path":"/p/a.go","StartLine":1}`, "/p/a.go", nil},
		{"view_file", `{"AbsolutePath":"/p/a.go"}`, "/p/a.go", nil},
		{"edit_file", `{"Path":"/p/a.go","Target":"x","Replacement":"y"}`, "/p/a.go", []string{"/p/a.go"}},
		{"write_file", `{"Path":"/p/b.go","Content":"x"}`, "/p/b.go", []string{"/p/b.go"}},
		{"replace_file_content", `{"Description":"fix","TargetFile":"/p/c.go"}`, "/p/c.go", []string{"/p/c.go"}},
		{"write_to_file", `{"TargetFile":"/p/d.go","CodeContent":"x"}`, "/p/d.go", []string{"/p/d.go"}},
		{"grep_search", `{"Query":"TODO","SearchPath":"/p"}`, "TODO", nil},
		{"find_by_name", `{"Pattern":"*.go","SearchDirectory":"/p"}`, "*.go", nil},
		{"list_dir", `{"DirectoryPath":"/p"}`, "/p", nil},
		{"read_url_content", `{"Url":"https://example.com"}`, "https://example.com", nil},
		{"edit", `{"path":"/p/e.go","oldString":"a"}`, "/p/e.go", []string{"/p/e.go"}},
	}
	for _, c := range cases {
		got := NewToolCall(c.name, json.RawMessage(c.in))
		if got.Name != c.name || got.Summary != c.summary || !slices.Equal(got.Files, c.files) {
			t.Errorf("%s: got %#v", c.name, got)
		}
	}
}

func TestNewToolCallNamesWhatItWasFor(t *testing.T) {
	cases := []struct{ name, in, summary, label string }{
		{"js", `{"title":"Read the schema","code":"await x()"}`, "", "Read the schema"},
		{"call_mcp_tool", `{"ServerName":"github","ToolName":"search_code","Arguments":"{}"}`, "github/search_code", ""},
		{"manage_task", `{"Action":"update","TaskId":"t-12","Notes":"` + strings.Repeat("long ", 30) + `"}`, "Action=update TaskId=t-12", ""},
		{"ListAgents", `{}`, "", ""},
		{"fetch", `{"api_key":"sk-secret","depth":2,"verbose":true}`, "depth=2 verbose=true", ""},
	}
	for _, c := range cases {
		got := NewToolCall(c.name, json.RawMessage(c.in))
		if got.Summary != c.summary || got.Label != c.label {
			t.Errorf("%s: got summary %q label %q", c.name, got.Summary, got.Label)
		}
	}
}

func TestPatchFiles(t *testing.T) {
	p := "*** Begin Patch\n*** Add File: a.go\n+x\n*** Update File: b.go\n*** Move to: c.go\n*** Delete File: d.go\n*** End Patch"
	if got := PatchFiles(p); !slices.Equal(got, []string{"a.go", "b.go", "c.go", "d.go"}) {
		t.Errorf("got %v", got)
	}
}

func TestToolFolder(t *testing.T) {
	var f ToolFolder
	f.Add(ToolCall{Name: "a"})
	f.Push(Message{Anchor: "1"}, ToolCall{Name: "b"})
	f.Add(ToolCall{Name: "c"})
	f.Push(Message{Anchor: "2"})
	f.Add(ToolCall{Name: "d"})
	m := f.Messages()
	if len(m) != 2 || len(m[0].Tools) != 3 || len(m[1].Tools) != 1 || m[0].Tools[0].Name != "a" || m[1].Tools[0].Name != "d" ||
		m[0].Before != 1 || m[1].Before != 0 {
		t.Errorf("got %#v", m)
	}
}

func TestToolFolderKeepsToolsOffUserTurns(t *testing.T) {
	var f ToolFolder
	f.Push(Message{Speaker: "You", Anchor: "1"})
	f.Add(ToolCall{Name: "read"})
	f.Push(Message{Speaker: "Assistant", Anchor: "2"}, ToolCall{Name: "edit"})
	f.Push(Message{Speaker: "You", Anchor: "3"})
	f.Add(ToolCall{Name: "orphan"})
	f.Push(Message{Speaker: "You", Anchor: "4"})
	f.Add(ToolCall{Name: "tail"})
	m := f.Messages()
	names := func(i int) []string {
		var out []string
		for _, tc := range m[i].Tools {
			out = append(out, tc.Name)
		}
		return out
	}
	if len(m[0].Tools) != 0 || !slices.Equal(names(1), []string{"read", "edit"}) {
		t.Errorf("reply tools: got %v / %v", names(0), names(1))
	}
	// No reply to take them: they stay with the turn before the next prompt.
	if !slices.Equal(names(2), []string{"orphan"}) || !slices.Equal(names(3), []string{"tail"}) {
		t.Errorf("unreplied tools: got %v / %v", names(2), names(3))
	}
}

func TestNewToolCallPlansAndQuestions(t *testing.T) {
	plan := NewToolCall("ExitPlanMode", json.RawMessage(`{"plan":"# Fix\n\nRead runes.","planFilePath":"/p.md"}`))
	if plan.Plan != "# Fix\n\nRead runes." || plan.Summary != "" {
		t.Errorf("plan: %#v", plan)
	}
	for in, want := range map[string][]Question{
		`{"questions":[{"question":"Both?","header":"Scope"},{"question":"Now?"}]}`: {{Text: "Both?"}, {Text: "Now?"}},
		`{"questions":[{"title":"Which one?"},{"title":" "}]}`:                      {{Text: "Which one?"}},
		`{"questions":"none"}`: nil,
	} {
		if got := NewToolCall("ask", json.RawMessage(in)).Questions; !slices.Equal(got, want) {
			t.Errorf("%s: %#v", in, got)
		}
	}
	if got := NewToolCall("Skill", json.RawMessage(`{"skill":"learn","args":"x"}`)).Label; got != "learn" {
		t.Errorf("skill label = %q", got)
	}
	if got := NewToolCall("SendMessage", json.RawMessage(`{"to":"a","summary":"Say hi","message":"hi"}`)).Label; got != "Say hi" {
		t.Errorf("message label = %q", got)
	}
}

func TestClipOutputKeepsMoreThanAHandoff(t *testing.T) {
	long := "HEAD" + strings.Repeat("ż", 10000) + "END"
	if ClipOutput(long) != long {
		t.Error("an output the reader has room for was cut")
	}
	got := ClipOutput(long + long)
	if n := len([]rune(got)); n != readerHeadRunes+readerTailRunes+3 || !strings.HasSuffix(got, "END") {
		t.Errorf("clipped to %d runes", n)
	}
}

func TestTruncateOutputKeepsHeadAndTail(t *testing.T) {
	if got := TruncateOutput("  short\n"); got != "short" {
		t.Fatalf("short output = %q", got)
	}
	long := "HEAD" + strings.Repeat("x", 5000) + "FAIL: TestThing"
	got := TruncateOutput(long)
	if !strings.HasPrefix(got, "HEAD") || !strings.HasSuffix(got, "FAIL: TestThing") || !strings.Contains(got, "\n…\n") {
		t.Fatalf("truncated output lost its ends: %q…%q", got[:10], got[len(got)-20:])
	}
	if n := len([]rune(got)); n > outputHeadRunes+outputTailRunes+3 {
		t.Fatalf("truncated to %d runes", n)
	}
}

func TestUpdateCmdFollowsTheBinaryPath(t *testing.T) {
	root := t.TempDir()
	real := filepath.Join(root, "Caskroom", "x", "1", "bin")
	plain := filepath.Join(root, "npm", "bin")
	link := filepath.Join(root, "brewbin")
	for _, d := range []string{real, plain, link} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{filepath.Join(real, "brewed"), filepath.Join(plain, "npmed")} {
		if err := os.WriteFile(f, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(real, "brewed"), filepath.Join(link, "brewed")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", link+string(os.PathListSeparator)+plain)
	s := InstallSpec{UpdateCmd: "npm update", BrewUpdateCmd: "brew upgrade"}
	if got := s.UpdateCmdFor("brewed"); got != "brew upgrade" {
		t.Errorf("brewed = %q", got)
	}
	if got := s.UpdateCmdFor("npmed"); got != "npm update" {
		t.Errorf("npmed = %q", got)
	}
	if got := s.UpdateCmdFor("missing"); got != "npm update" {
		t.Errorf("missing = %q", got)
	}
	if got := (InstallSpec{UpdateCmd: "u"}).UpdateCmdFor("brewed"); got != "u" {
		t.Errorf("no brew recipe = %q", got)
	}
}
