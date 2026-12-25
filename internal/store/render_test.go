// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
	"github.com/maxpill/swrm/internal/adapter"
)

const claudeCommand = `---
description: Review the diff: find bugs
argument-hint: [path]
allowed-tools: Read Grep
model: haiku
---

Review $ARGUMENTS.
`

func TestParseMD(t *testing.T) {
	d := parseMD("---\nname: x\ndescription: \"a \\\"quoted\\\" one\"\ntools:\n  - Read\n  - Grep\nnote: >\n  folded\n  text\nsingle: 'it''s'\n---\n\nBody\n")
	want := map[string]string{"name": "x", "description": `a "quoted" one`, "tools": "", "note": "folded text", "single": "it's"}
	for k, v := range want {
		if d.fields[k] != v {
			t.Errorf("%s = %q, want %q", k, d.fields[k], v)
		}
	}
	if d.body != "\nBody\n" {
		t.Errorf("body = %q", d.body)
	}
	if got := parseMD("no frontmatter\n"); got.body != "no frontmatter\n" || len(got.keys) != 0 {
		t.Errorf("plain file parsed as %+v", got)
	}
}

func TestRenderCommand(t *testing.T) {
	cases := []struct {
		name   string
		format adapter.CommandsFormat
		src    string
		want   string
	}{
		{"claude keeps the file", adapter.CommandsClaudeMD, claudeCommand, claudeCommand},
		{"opencode keeps only its keys and no Claude model alias", adapter.CommandsOpenCodeMD, claudeCommand,
			"---\ndescription: \"Review the diff: find bugs\"\n---\n\nReview $ARGUMENTS.\n"},
		{"opencode keeps a provider/model id", adapter.CommandsOpenCodeMD,
			"---\ndescription: d\nmodel: anthropic/claude-x\nsubtask: true\n---\nGo\n",
			"---\ndescription: d\nsubtask: true\nmodel: anthropic/claude-x\n---\n\nGo\n"},
		{"opencode file without frontmatter is unchanged", adapter.CommandsOpenCodeMD, "Just do it\n", "Just do it\n"},
		{"claude drops an OpenCode model", adapter.CommandsClaudeMD,
			"---\ndescription: d\nmodel: anthropic/claude-x\nagent: build\n---\nGo\n",
			"---\ndescription: d\n---\n\nGo\n"},
		{"as a skill, user-invoked only", adapter.CommandsAsSkills, claudeCommand,
			"---\nname: review\ndescription: \"Review the diff: find bugs\"\ndisable-model-invocation: true\n---\n\nReview $ARGUMENTS.\n"},
		{"as a skill without a description", adapter.CommandsAsSkills, "Do it\n",
			"---\nname: review\ndescription: The /review command.\ndisable-model-invocation: true\n---\n\nDo it\n"},
	}
	for _, c := range cases {
		if got := renderCommand(c.format, "review", c.src); got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
}

const claudeAgent = `---
name: reviewer
description: Reviews code
tools: Read, Grep
model: sonnet
---

You review "code".
Line two.
`

func TestRenderAgent(t *testing.T) {
	if got := renderAgent(adapter.AgentsClaudeMD, "reviewer", claudeAgent); got != claudeAgent {
		t.Errorf("claude render changed the file:\n%s", got)
	}
	if got, want := renderAgent(adapter.AgentsOpenCodeMD, "reviewer", claudeAgent),
		"---\ndescription: Reviews code\nmode: subagent\n---\n\nYou review \"code\".\nLine two.\n"; got != want {
		t.Errorf("opencode:\n got %q\nwant %q", got, want)
	}
	if got, want := renderAgent(adapter.AgentsAgyDir, "reviewer", claudeAgent),
		"---\nname: reviewer\ndescription: Reviews code\nsubagent: true\n---\n\nYou review \"code\".\nLine two.\n"; got != want {
		t.Errorf("agy:\n got %q\nwant %q", got, want)
	}
	var doc struct {
		Name         string `toml:"name"`
		Description  string `toml:"description"`
		Instructions string `toml:"developer_instructions"`
		Tools        any    `toml:"tools"`
	}
	src := renderAgent(adapter.AgentsCodexTOML, "reviewer", claudeAgent)
	if _, err := toml.Decode(markTOML(src, "/x"), &doc); err != nil {
		t.Fatalf("codex render is not TOML: %v\n%s", err, src)
	}
	if doc.Name != "reviewer" || doc.Description != "Reviews code" || doc.Instructions != "You review \"code\".\nLine two.\n" || doc.Tools != nil {
		t.Errorf("codex render decoded to %+v", doc)
	}
}

func TestCanonicalAgentLosslessness(t *testing.T) {
	agy := "---\nname: plan\ndescription: Plans\ntools:\n  - view_file\nmodel: pro\n---\n\nPlan it.\n"
	canon, lossless := canonicalAgent(adapter.AgentsAgyDir, "plan", agy)
	if lossless {
		t.Error("an agy agent with a tool list must not count as lossless")
	}
	if canon != "---\nname: plan\ndescription: Plans\n---\n\nPlan it.\n" {
		t.Errorf("canonical = %q", canon)
	}
	codex := renderAgent(adapter.AgentsCodexTOML, "rev", "---\nname: rev\ndescription: R\n---\n\nDo.\n")
	if _, lossless := canonicalAgent(adapter.AgentsCodexTOML, "rev", codex); !lossless {
		t.Error("a codex agent swrm would write identically must be lossless")
	}
	if _, lossless := canonicalAgent(adapter.AgentsCodexTOML, "rev", codex+"model = \"gpt-x\"\n"); lossless {
		t.Error("a codex agent with a model must not count as lossless")
	}
}

func TestMarkers(t *testing.T) {
	for _, src := range []string{"body\n", "no newline", claudeAgent} {
		md := markMD(src, "/store/x.md")
		if !isManaged(md) || stripMarker(md) != strings.TrimSuffix(src, "\n")+"\n" {
			t.Errorf("md marker round trip of %q gave %q", src, stripMarker(md))
		}
	}
	tm := markTOML("name = \"x\"\n", "/store/x.md")
	if !isManaged(tm) || stripMarker(tm) != "name = \"x\"\n" {
		t.Errorf("toml marker round trip gave %q", stripMarker(tm))
	}
	if isManaged(claudeAgent) {
		t.Error("an ordinary file read as managed")
	}
}

// A name or description YAML would read as a bool, null or number must stay a string.
func TestYAMLStringQuotesWhatYAMLWouldNotReadAsAString(t *testing.T) {
	for in, want := range map[string]string{
		"null": `"null"`, "yes": `"yes"`, "Off": `"Off"`, "123": `"123"`, "1e3": `"1e3"`, "1_000": `"1_000"`,
		"review": "review", "v2-plan": "v2-plan",
	} {
		if got := yamlString(in); got != want {
			t.Errorf("yamlString(%q) = %s, want %s", in, got, want)
		}
	}
}
