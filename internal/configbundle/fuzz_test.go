// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package configbundle

import (
	"bytes"
	"encoding/json"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/redact"
	"github.com/maxpill/swrm/internal/store"
	"github.com/maxpill/swrm/internal/variant"
)

// A bundle is untrusted: whatever it holds, a dry run plans writes only
// inside the store's allowed files and trees, and never a placeholder.
func FuzzReadApply(f *testing.F) {
	root := f.TempDir()
	f.Setenv("SWRM_HOME", root)
	f.Setenv("HOME", f.TempDir())
	l := store.Layout{Root: filepath.Join(root, "store")}
	if err := l.Init(); err != nil {
		f.Fatal(err)
	}
	for _, files := range [][]File{
		{{Path: "swrm/store/rules/global.md", Mode: 0o644, Text: "be brief\n"}},
		{{Path: "swrm/store/skills/demo/SKILL.md", Mode: 0o755, Text: "---\nname: demo\n---\n"}, {Path: "swrm/store/memory/MEMORY.md", Text: "x"}},
		{{Path: "swrm/variants.toml", Mode: 0o600, Text: "[[variant]]\ncli = \"claude\"\nname = \"w\"\nhome = \"~/p/w\"\n"}},
		{{Path: "swrm/store/mcp/servers.toml", Mode: 0o600, Text: "[servers.x]\ncommand = \"npx\"\nargs = [\"--token\", \"" + PlaceholderPrefix + "mcp-value:0]\"]\n"}},
		{{Path: "swrm/accounts.toml", B64: "W1twcm9maWxlXV0K"}, {Path: "swrm/store/plugins/kit/SKILL.md", Text: "no"}},
	} {
		var buf bytes.Buffer
		if err := Write(&buf, Bundle{SwrmBundle: SchemaVersion, Files: files}); err != nil {
			f.Fatal(err)
		}
		f.Add(buf.Bytes())
	}
	f.Add([]byte(`{"swrm_bundle":1,"files":[{"path":"swrm/store/skills/../../x","text":"a"}]}`))
	f.Add([]byte(`{"swrm_bundle":1,"files":[{"path":"swrm/store/skills/..0","text":"a"}]}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		b, err := Read(bytes.NewReader(data))
		if err != nil {
			return
		}
		actions, err := Apply(l, b, ApplyOptions{DryRun: true, Force: true, Memory: true, PruneSkills: true})
		if err != nil {
			return
		}
		singles := []string{l.ManifestPath(), l.RulesFile(), l.MCPFile(), l.HookPolicyPath(), variant.StorePath(), variant.LegacyAccountsPath()}
		trees := []string{l.SkillsDir(), l.CommandsDir(), l.AgentsDir(), l.MemoryDir()}
		for i, file := range b.Files {
			if actions[i].Action != Written {
				continue
			}
			target := filepath.Join(config.Home(), filepath.FromSlash(strings.TrimPrefix(file.Path, prefixSwrm)))
			allowed := false
			for _, p := range singles {
				allowed = allowed || target == p
			}
			for _, dir := range trees {
				rel, err := filepath.Rel(dir, target)
				allowed = allowed || err == nil && rel != "." && filepath.IsLocal(rel)
			}
			if !allowed {
				t.Fatalf("plans to write %q at %s", file.Path, target)
			}
			if content, _ := file.Bytes(); bytes.Contains(content, []byte(PlaceholderPrefix)) {
				t.Fatalf("plans to write a placeholder to %q", file.Path)
			}
		}
	})
}

// Whatever a vendor MCP snapshot holds, no literal under an env or headers
// object survives redaction, duplicates of a key included, and nothing
// Secrets finds in args or urls is left.
func FuzzRedactMCPValues(f *testing.F) {
	f.Add(`{"mcpServers":{"b":{"command":"npx","args":["--api-key","abcd1234efgh"],"env":{"BRAVE":"BSAabc123"}}}}`, true)
	f.Add(`{"mcp":{"x":{"url":"https://me:pass12345678@h/mcp?key=zz99zz99","headers":{"Authorization":"Bearer ${TOKEN}"}}}}`, true)
	f.Add("[mcp_servers.x]\ncommand = \"x\"\nenv = { K = \"v4lue\" }\nhttp_headers = { A = \"b\" }\n", true)
	f.Add("{\"mcpServers\":{}}\n{\"x\":{\"env\":{\"K\":\"v\"}}}", true)
	f.Add(`{"env":{"A":"one"},"env":{}}`, true)
	f.Add("[[mcp_servers]]\nname = \"x\"\n[[mcp_servers.env]]\nK = \"v4lue\"\n", true)
	f.Add("[servers.cli]\ncommand = \"npx\"\nargs = [\"--token=abcdef123456\"]\nurl = \"https://h/?apiKey=x1y2z3\"\n", false)
	f.Fuzz(func(t *testing.T, text string, vendor bool) {
		path := storeMCPPath
		if vendor {
			path = prefixVendor + "claude/mcp"
		}
		out, _ := redactMCPValues(File{Path: path, Text: text})
		if left := redact.Secrets(out.Text); len(left) > 0 {
			t.Fatalf("Secrets still finds %q in %q", left, out.Text)
		}
		if !vendor {
			return
		}
		lits, ok := jsonSecretLiterals(out.Text)
		if !ok {
			var doc map[string]any
			if _, err := toml.Decode(out.Text, &doc); err != nil {
				if out.Text != redact.Placeholder("mcp-value", 0)+"\n" {
					t.Fatalf("unparsable output shipped: %q", out.Text)
				}
				return
			}
			walkSecretLiterals(doc, false, &lits)
		}
		if len(lits) > 0 {
			t.Fatalf("%q survived in %q", lits, out.Text)
		}
	})
}

// jsonSecretLiterals walks text's JSON tokens, so a key given twice is seen
// both times, and returns every string under an env or headers object that is
// not a reference; ok is false unless text is exactly one JSON value.
func jsonSecretLiterals(text string) (lits []string, ok bool) {
	type frame struct {
		object, secret, wantKey bool
		key                     string
	}
	var stack []*frame
	dec := json.NewDecoder(strings.NewReader(text))
	values := 0
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			return lits, values == 1
		}
		if err != nil {
			return nil, false
		}
		var top *frame
		if len(stack) > 0 {
			top = stack[len(stack)-1]
		}
		if top != nil && top.object && top.wantKey {
			if s, isKey := tok.(string); isKey {
				top.key, top.wantKey = s, false
				continue
			}
		}
		if d, isDelim := tok.(json.Delim); isDelim && (d == '}' || d == ']') {
			stack = stack[:len(stack)-1]
			if len(stack) > 0 && stack[len(stack)-1].object {
				stack[len(stack)-1].wantKey = true
			}
			continue
		}
		secret := top != nil && (top.secret || top.object && secretObjects[strings.ToLower(top.key)])
		if top == nil {
			values++
		}
		switch v := tok.(type) {
		case json.Delim:
			stack = append(stack, &frame{object: v == '{', secret: secret, wantKey: v == '{'})
			continue
		case string:
			if secret && !redact.IsEnvRef(v) {
				lits = append(lits, v)
			}
		}
		if top != nil && top.object {
			top.wantKey = true
		}
	}
}

func walkSecretLiterals(v any, secret bool, lits *[]string) {
	switch t := v.(type) {
	case map[string]any:
		for k, e := range t {
			walkSecretLiterals(e, secret || secretObjects[strings.ToLower(k)], lits)
		}
	case []any:
		for _, e := range t {
			walkSecretLiterals(e, secret, lits)
		}
	case []map[string]any:
		for _, e := range t {
			walkSecretLiterals(e, secret, lits)
		}
	case string:
		if secret && !redact.IsEnvRef(t) {
			*lits = append(*lits, t)
		}
	}
}
