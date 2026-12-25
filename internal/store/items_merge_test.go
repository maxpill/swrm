// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

func mergeFormats() map[string]itemFormat {
	out := map[string]itemFormat{"skill": Layout{Root: "/s"}.renderFormat()}
	for name, format := range map[string]adapter.CommandsFormat{"claude command": adapter.CommandsClaudeMD, "opencode command": adapter.CommandsOpenCodeMD} {
		out[name], _ = commandFormat(adapter.CommandsSpec{Dir: "/d", Format: format})
	}
	for name, format := range map[string]adapter.AgentsFormat{"claude agent": adapter.AgentsClaudeMD, "opencode agent": adapter.AgentsOpenCodeMD, "codex agent": adapter.AgentsCodexTOML, "agy agent": adapter.AgentsAgyDir} {
		out[name], _ = agentFormat(adapter.AgentsSpec{Dir: "/d", Format: format})
	}
	return out
}

func TestMergeEdit(t *testing.T) {
	cases := []struct {
		name, format, store, old, repl, want string // want "" when it cannot be taken
	}{
		{"no frontmatter, body", "codex agent", "Do it.\n", "Do it.", "Do more.", "Do more.\n"},
		{"no frontmatter, description", "codex agent", "Do it.\n", "The x agent.", "Does it", "---\ndescription: Does it\n---\n\nDo it.\n"},
		{"no frontmatter, header added", "opencode command", "Do it.\n", "Do it.", "---\ndescription: d\n---\nDo it.", "---\ndescription: d\n---\nDo it.\n"},
		{"crlf", "opencode agent", "---\r\ndescription: a\r\ntools: Read\r\n---\r\nOne\r\nTwo\r\n", "Two", "Three\nFour", "---\r\ndescription: a\r\ntools: Read\r\n---\r\nOne\r\nThree\r\nFour\r\n"},
		{"crlf description", "agy agent", "---\r\ndescription: a\r\ntools: Read\r\n---\r\nOne\r\n", "description: a", "description: b", "---\r\ndescription: b\r\ntools: Read\r\n---\r\nOne\r\n"},
		{"block scalar", "opencode agent", "---\ndescription: >\n  one\n  two\n\ntools: Read\n---\nB\n", "one two", "three", "---\ndescription: three\n\ntools: Read\n---\nB\n"},
		{"list kept", "opencode agent", "---\ntools:\n  - Read\n  - Grep\ndescription: a\n---\nB\n", "description: a", "description: b", "---\ntools:\n  - Read\n  - Grep\ndescription: b\n---\nB\n"},
		{"duplicate key", "opencode agent", "---\ndescription: a\ndescription: b\n---\nB\n", "description: b", "description: c", "---\ndescription: a\ndescription: c\n---\nB\n"},
		{"key removed", "opencode command", "---\ndescription: a\nagent: build\nallowed-tools: Bash\n---\nB\n", "agent: build\n", "", "---\ndescription: a\nallowed-tools: Bash\n---\nB\n"},
		{"model added", "opencode command", "---\ndescription: a\n---\nB\n", "description: a\n", "description: a\nmodel: x/y\n", "---\ndescription: a\nmodel: x/y\n---\nB\n"},
		{"model would cost claude a setting", "opencode command", "---\ndescription: a\ndisable-model-invocation: true\n---\nB\n", "description: a\n", "description: a\nmodel: x/y\n", ""},
		{"no final newline", "codex agent", "---\ndescription: a\n---\nB", "B", "C", "---\ndescription: a\n---\nC"},
		{"empty body filled", "opencode agent", "---\ndescription: a\n---", "subagent\n---\n", "subagent\n---\n\nNew\n", "---\ndescription: a\n---\n\nNew\n"},
		{"indented first line kept", "codex agent", "---\ndescription: a\n---\n\n    code\nend\n", "end", "fin", "---\ndescription: a\n---\n\n    code\nfin\n"},
		{"indent goes with its line", "codex agent", "---\ndescription: a\n---\n\n    code\n", "code", "Intro", "---\ndescription: a\n---\n\nIntro\n"},
		{"rename inside", "codex agent", "---\ndescription: a\n---\nB\n", `name = "x"`, `name = "y"`, ""},
		{"description deleted", "codex agent", "---\ndescription: a\n---\nB\n", "description = \"a\"\n", "", ""},
		{"second marker", "opencode agent", "---\ndescription: a\n---\nB\n", "B\n", "B\n" + mdMarker + " x -->\n", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := mergeFormats()[tc.format]
			render := f.render("x", tc.store)
			if !strings.Contains(render, tc.old) {
				t.Fatalf("render has no %q:\n%s", tc.old, render)
			}
			got, ok := f.mergeEdit("x", tc.store, strings.Replace(render, tc.old, tc.repl, 1))
			if ok != (tc.want != "") || got != tc.want {
				t.Errorf("merged = %q %v\nwant     %q", got, ok, tc.want)
			}
		})
	}
}

// An unedited render is never an edit, and a body edit that is taken reads
// back from the store as it was typed, with nothing else moved.
func FuzzItemEdit(f *testing.F) {
	for _, s := range []string{quirkyAgent, quirkyCommand, "Do it.\n", "", "---\n---\n", "---\ndescription: |\n  a\n  b\n---\r\nX", "---\r\ndescription: a\r\n---\r\nX\r\n", "---\ndescription: a", "    code\n", "---\nmodel: a/b\n---\nX\n"} {
		f.Add(s, "New body.\n\n  - item\n")
		f.Add(s, "---\nname: y\n---\n")
	}
	formats := mergeFormats()
	f.Fuzz(func(t *testing.T, store, body string) {
		if isManaged(store) || strings.Contains(body, mdMarker) {
			t.Skip()
		}
		for name, f := range formats {
			render := f.render("x", store)
			if file := f.mark(render, "/s/x.md"); !f.saysStore("x", store, stripMarker(file)) {
				if _, readable := f.fields(render); readable {
					t.Errorf("%s: an unedited render reads as an edit of %q", name, store)
				}
			}
			edited := strings.TrimRight(render, "\r\n") + "\n" + body
			if f.toml {
				edited = strings.Replace(render, "\\n\"\n", "\\n"+strings.Trim(tomlString(body), `"`)+"\"\n", 1)
			}
			merged, ok := f.mergeEdit("x", store, edited)
			if !ok {
				continue
			}
			if got := f.render("x", merged); !f.sameItem(got, edited) {
				t.Errorf("%s: %q edited to %q came back as %q", name, store, edited, got)
			}
			before, after := parseMD(store), parseMD(merged)
			if name != "claude agent" && name != "claude command" && before.close > 0 && !before.sameKeys(after) {
				t.Errorf("%s: a body edit moved the frontmatter: %q → %q", name, store, merged)
			}
		}
	})
}
