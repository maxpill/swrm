// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
	"github.com/maxpill/swrm/internal/adapter"
)

func wantDiff(t *testing.T, diff string, keep ...string) {
	t.Helper()
	if diff == "" || strings.Contains(diff, "LEAK") {
		t.Errorf("diff is empty or prints a secret:\n%s", diff)
	}
	for _, s := range keep {
		if !strings.Contains(diff, s) {
			t.Errorf("diff lost %q:\n%s", s, diff)
		}
	}
}

// Fake credentials only; each holds LEAK.
const secretServers = `{
  "mcpServers": {
    "one": {"command": "node", "args": ["--mode", "production"], "env": {"pin": "LEAK1", "Mode": "production", "quoted": "a\"LEAK2\\x", "ref": "${REF}"}},
    "two": {"command": ["srv", "--api-key", "LEAK-3", "--token=LEAK-4", "--port", "80"], "environment": {"p": "LEAK5"}},
    "three": {"url": "https://u:LEAK-6-long@h.example/mcp?token=LEAK7&q=1", "headers": {"X-Any": "LEAK8", "Authorization": "Bearer LEAK9"}}
  },
  "permission": {"read": {"*.key": "deny"}, "bash": {"rm *": "deny"}}
}
`

func TestEveryDryRunDiffHidesSecretsInContext(t *testing.T) {
	keep := []string{`"command": "node"`, `"--mode"`, `"production"]`, `${REF}`, `"--port"`, `"80"`, `h.example/mcp?token=`, `&q=1`, `"*.key": "deny"`}

	t.Run("mcp", func(t *testing.T) {
		l, spec := keepEnvSpec(t)
		saveDef(t, l, MCPDef{Command: "fresh"})
		writeFile(t, spec.MCP.Path, secretServers)
		_, _, diff, err := l.SyncMCP("cursor", spec, &Manifest{}, true)
		if err != nil {
			t.Fatal(err)
		}
		wantDiff(t, diff, append(keep[2:], "fresh")...)
	})
	t.Run("permission map", func(t *testing.T) {
		l := testLayout(t)
		tg := permTarget(t, l, permPolicy, secretServers)
		r, err := l.SyncPermissionMap("opencode", tg, nil, true)
		if err != nil {
			t.Fatal(err)
		}
		wantDiff(t, r.Diff, "git push *", `"*.key": "deny"`)
	})
	t.Run("hooks", func(t *testing.T) {
		l := testLayout(t)
		tg := permTarget(t, l, permPolicy, `{"env": {"tok": "LEAK1", "N": "LEAK\"2"}, "providers": {"acme": {"credential": {"value": "LEAK3"}}, "b": "LEAK4"}, "model": "opus"}`)
		tg.Hooks.Contract = adapter.HooksExitCode
		_, _, diff, err := l.SyncHooks("claude", tg, "/opt/swrm", true)
		if err != nil {
			t.Fatal(err)
		}
		wantDiff(t, diff, "hook exec --cli", `"model": "opus"`, `"credential"`)
	})
	t.Run("plugin hooks", func(t *testing.T) {
		l := testLayout(t)
		path := filepath.Join(t.TempDir(), "hooks.json")
		writeFile(t, path, `{"env": {"tok": "LEAK1"}}`)
		_, diff, err := l.syncPluginHooks(path, []pluginHook{{Event: "SessionStart", Command: "run"}}, true)
		if err != nil {
			t.Fatal(err)
		}
		wantDiff(t, diff, "SessionStart")
	})
	t.Run("codex toml", func(t *testing.T) {
		l := testLayout(t)
		saveDef(t, l, MCPDef{Command: "fresh"})
		path := filepath.Join(t.TempDir(), "config.toml")
		writeFile(t, path, `[mcp_servers.one]
command = "node"
args = ["--mode", "production", "--api-key", 'LEAK-1']
env = { pin = "LEAK2", "q" = "a\"LEAK3" }
http_headers = { X-Any = "LEAK4" }
[mcp_servers.one.env2]
mode = "production"
[mcp_servers.two.env]
pin = '''
LEAK5'''
`)
		_, _, diff, err := l.SyncMCP("codex", adapter.ConfigTargets{MCP: adapter.MCPConfigSpec{Path: path, Format: adapter.MCPTOMLTable, ServersKey: "mcp_servers"}}, &Manifest{}, true)
		if err != nil {
			t.Fatal(err)
		}
		wantDiff(t, diff, "fresh", `mode = "production"`)
	})
	t.Run("store", func(t *testing.T) {
		before := "[servers.a]\ncommand = \"x\"\nargs = [\"--token\", \"LEAK-1\"]\nenv = [\"A_TOKEN\"]\n"
		wantDiff(t, mcpDiff("servers.toml", before, before+"\n[servers.b]\ncommand = \"y\"\n"), `env = ["A_TOKEN"]`, `+command = "y"`)
	})
}

func TestProfileSettingsDryRunDiffHidesProviders(t *testing.T) {
	syncEnv(t)
	l := testLayout(t)
	dir := t.TempDir()
	home := func(name, body string) adapter.ConfigTargets {
		path := filepath.Join(dir, name, "settings.json")
		writeFile(t, path, body)
		return adapter.ConfigTargets{Hooks: adapter.HooksSpec{ConfigPath: path}}
	}
	main := fakeSyncAdapter{id: "claude", installed: true, targets: home("main", `{"statusLine": "s"}`)}
	work := profileAdapter{Adapter: fakeSyncAdapter{id: "claude", installed: true, targets: home("work",
		`{"env": {"tok": "LEAK1"}, "providers": {"acme": {"key": "LEAK2", "odd": "LEAK3"}}, "apiKeyHelper": "echo LEAK4", "theme": "dark"}`)}, label: "claude@work"}
	var rep SyncReport
	l.syncClaudeProfileSettings([]adapter.Installed{{Adapter: main}, {Adapter: work}}, work, &Lock{}, false, func(string, map[string]any) {}, true, &rep)
	if len(rep.Errs) > 0 || len(rep.Diffs) != 1 {
		t.Fatalf("%+v", rep)
	}
	wantDiff(t, rep.Diffs[0].Text, `"statusLine": "s"`, `"theme": "dark"`)
}

// Some editors begin a file with a byte order mark.
func TestMCPDiffHidesSecretsAfterAByteOrderMark(t *testing.T) {
	before := "\ufeff[mcp_servers.a]\ncommand = \"x\"\nargs = [\"--token\", \"LEAK-1\"]\n"
	wantDiff(t, mcpDiff("config.toml", before, before+"\n[mcp_servers.b]\ncommand = \"y\"\n"), `"--token", "REDACTED"`, `+command = "y"`)
}

// Two secrets that differ must still show as a change.
func TestMCPDiffShowsThatASecretChanged(t *testing.T) {
	diff := mcpDiff("f", `{"env": {"K": "LEAK-old"}}`+"\n", `{"env": {"K": "LEAK-new"}}`+"\n")
	wantDiff(t, diff, "-", "+")
	if n := strings.Count(diff, "REDACTED"); n != 2 {
		t.Errorf("want a removed and an added line:\n%s", diff)
	}
}

// The literals found are the document's, and hiding none leaves the text as it was.
func FuzzParseLiterals(f *testing.F) {
	f.Add(secretServers)
	for _, in := range codexFuzzSeeds {
		f.Add(in)
	}
	f.Add("a = \"\"\"x\"y\"\"\"\"\nb.'c d' = [ '1', # n\n {k='''z''', d=1979-05-27 07:32:00Z}]\n[[t.\"u\"]]\nv = 1_0\n")
	f.Fuzz(func(t *testing.T, in string) {
		lits, ok := parseLiterals(in)
		if got := spliceLiterals(in, lits); got != in {
			t.Fatalf("text changed: %q", got)
		}
		_ = mcpDiff("f", in, in+"\n")
		var doc map[string]any
		if json.Unmarshal([]byte(in), &doc) != nil {
			doc = nil
			if toml.Unmarshal([]byte(in), &doc) != nil {
				return
			}
		}
		if !ok {
			t.Fatalf("a valid document was not read")
		}
		want, got := map[string]bool{}, map[string]bool{}
		collectStrings(doc, want)
		for _, l := range lits {
			got[l.value] = true
		}
		for s := range want {
			if !got[s] {
				t.Fatalf("missed %q", s)
			}
		}
	})
}

func collectStrings(v any, into map[string]bool) {
	switch v := v.(type) {
	case string:
		into[v] = true
	case map[string]any:
		for _, e := range v {
			collectStrings(e, into)
		}
	case []any:
		for _, e := range v {
			collectStrings(e, into)
		}
	case []map[string]any:
		for _, e := range v {
			collectStrings(e, into)
		}
	}
}

func TestMCPDiffHidesAHeaderArgAndCopies(t *testing.T) {
	before := `{"a": {"command": "npx", "args": ["mcp-remote", "--header", "Authorization: Bearer LEAK1"], "env": {"K": "LEAK-22-xyz", "MODE": "production"}}, "b": {"args": ["--p=LEAK-22-xyz", "production", "note: plain"]}}`
	wantDiff(t, mcpDiff("f", before, "{}"), "Authorization: Bearer REDACTED", `"production", "note: plain"`, "--p=REDACTED")
}

func TestRedactMCPDiffMasksForeignSecrets(t *testing.T) {
	leaks := []string{
		` GITHUB_TOKEN = "ghp_SECRET"`,
		`+GITHUB_TOKEN = 'ghp_SECRET'`,
		` db_password = "hunter2"`,
		` api_key = "SECRET"`,
		` env = { GITHUB_TOKEN = "ghp_SECRET", OTHER = "SECRET" }`,
		`   "X-Api-Key": "SECRET",`,
		`   "x-api-key": "SECRET"`,
		`   "apiKey": "SECRET"`,
		`   "Authorization": "Basic SECRET"`,
		`   "Authorization": "Bearer SECRET",`,
		` bearer_token_env_var = "not a name SECRET"`,
		` password = "$ecretSECRET1"`,
	}
	for _, line := range leaks {
		if got := redactMCPDiff(line); strings.Contains(got, "SECRET") || strings.Contains(got, "hunter2") || !strings.Contains(got, "REDACTED") {
			t.Errorf("%q leaked: %q", line, got)
		}
	}
	keep := []string{
		` GITHUB_TOKEN = "${GITHUB_TOKEN}"`,
		` GITHUB_TOKEN = "{env:GITHUB_TOKEN}"`,
		` GITHUB_TOKEN = "$GITHUB_TOKEN"`,
		` bearer_token_env_var = "GITHUB_TOKEN"`,
		` env = { A = "${A}" }`,
		`   "Authorization": "Bearer ${TOKEN}"`,
		` command = "npx"`,
		`   "type": "stdio",`,
		` url = "https://example.com/mcp"`,
	}
	for _, line := range keep {
		if got := redactMCPDiff(line); got != line {
			t.Errorf("%q changed to %q", line, got)
		}
	}
}

func TestSyncMCPDryRunDiffHidesInlinedSecrets(t *testing.T) {
	l := testLayout(t)
	writeMCPDefs(t, l)
	t.Setenv("TAVILY_API_KEY", "sk-very-secret-value")
	target := filepath.Join(t.TempDir(), "mcp.json")
	m, _ := LoadManifest(l.ManifestPath())
	spec := adapter.ConfigTargets{MCP: adapter.MCPConfigSpec{Path: target, Format: adapter.MCPJSONServers, ServersKey: "mcpServers"}}
	_, changed, diff, err := l.SyncMCP("cursor", spec, m, true)
	if err != nil || !changed {
		t.Fatalf("SyncMCP = %v, %v", changed, err)
	}
	if strings.Contains(diff, "sk-very-secret-value") {
		t.Fatalf("dry-run diff prints the secret:\n%s", diff)
	}
}
