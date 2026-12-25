// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
	"github.com/maxpill/swrm/internal/adapter"
)

func writeMCPDefs(t *testing.T, l Layout) {
	t.Helper()
	defs := &MCPDefs{Servers: map[string]MCPDef{
		"tavily":   {Command: "tavily-mcp", Args: []string{"--stdio"}, Env: []string{"TAVILY_API_KEY"}},
		"context7": {URL: "https://mcp.context7.com/mcp"},
	}}
	if err := defs.Save(l); err != nil {
		t.Fatal(err)
	}
}

func TestSyncMCPJSON(t *testing.T) {
	l := testLayout(t)
	writeMCPDefs(t, l)
	t.Setenv("TAVILY_API_KEY", "secret123")
	target := filepath.Join(t.TempDir(), "mcp.json")
	_ = os.WriteFile(target, []byte(`{"mcpServers":{"mine":{"command":"my-server"}}}`), 0o644)

	spec := adapter.ConfigTargets{MCP: adapter.MCPConfigSpec{
		Path: target, Format: adapter.MCPJSONServers, ServersKey: "mcpServers",
	}}
	_, changed, _, err := l.SyncMCP("claude", spec, &Manifest{}, false)
	if err != nil {
		t.Fatal(err)
	}
	if !changed {
		t.Fatal("expected change")
	}
	var doc struct {
		Servers map[string]map[string]any `json:"mcpServers"`
	}
	data, _ := os.ReadFile(target)
	_ = json.Unmarshal(data, &doc)
	if doc.Servers["mine"] == nil || doc.Servers["mine"]["_swrm_managed"] != nil {
		t.Error("foreign entry lost or claimed")
	}
	tv := doc.Servers["tavily"]
	if tv == nil || tv["_swrm_managed"] != true {
		t.Fatalf("managed entry missing: %v", doc.Servers)
	}
	env := tv["env"].(map[string]any)
	if env["TAVILY_API_KEY"] != "secret123" {
		t.Error("env value not injected from shell")
	}
	if st, _ := os.Stat(target); st.Mode().Perm() != 0o600 {
		t.Errorf("file with secrets must be 0600, got %v", st.Mode().Perm())
	}

	_, changed, _, _ = l.SyncMCP("claude", spec, &Manifest{}, false)
	if changed {
		t.Error("second sync must be a no-op")
	}

	// Disabling removes only the managed entry.
	m := &Manifest{}
	m.MCP.Disabled = []string{"tavily"}
	_, changed, _, _ = l.SyncMCP("claude", spec, m, false)
	if !changed {
		t.Fatal("disable not applied")
	}
	data, _ = os.ReadFile(target)
	doc.Servers = nil // Unmarshal merges into non-nil maps — reset first
	_ = json.Unmarshal(data, &doc)
	if doc.Servers["tavily"] != nil {
		t.Error("disabled managed entry not removed")
	}
	if doc.Servers["mine"] == nil {
		t.Error("foreign entry removed")
	}
}

func TestSyncMCPCodexTOMLPreservesFileAndSkipsCollisions(t *testing.T) {
	l := testLayout(t)
	writeMCPDefs(t, l)
	target := filepath.Join(t.TempDir(), "config.toml")
	hand := "# my comment\nmodel = \"gpt-5.6-terra\"\n\n[mcp_servers.tavily]\ncommand = \"hand-rolled\"\n"
	_ = os.WriteFile(target, []byte(hand), 0o644)

	spec := adapter.ConfigTargets{MCP: adapter.MCPConfigSpec{
		Path: target, Format: adapter.MCPTOMLTable, EnvVarSupport: true, ServersKey: "mcp_servers",
	}}
	_, changed, _, err := l.SyncMCP("codex", spec, &Manifest{}, false)
	if err != nil {
		t.Fatal(err)
	}
	if !changed {
		t.Fatal("expected change")
	}
	data, _ := os.ReadFile(target)
	content := string(data)
	if !strings.Contains(content, "# my comment") || !strings.Contains(content, `command = "hand-rolled"`) {
		t.Error("hand-written content not preserved byte-for-byte")
	}
	// tavily exists by hand outside the block — must NOT be duplicated.
	if strings.Count(content, "[mcp_servers.") != 2 { // hand tavily + managed context7
		t.Errorf("unexpected table count:\n%s", content)
	}
	if !strings.Contains(content, `[mcp_servers."context7"]`) {
		t.Error("managed context7 table missing")
	}
	if strings.Contains(content, "secret") {
		t.Error("secret value leaked into TOML")
	}
	// The whole file must still parse as valid TOML.
	var doc map[string]any
	if err := toml.Unmarshal(data, &doc); err != nil {
		t.Fatalf("generated config.toml is invalid TOML: %v\n%s", err, content)
	}

	_, changed, _, _ = l.SyncMCP("codex", spec, &Manifest{}, false)
	if changed {
		t.Error("second sync must be a no-op")
	}
}

func TestSyncMCPCodexTOMLStreamableHTTPWithEnv(t *testing.T) {
	l := testLayout(t)
	defs := &MCPDefs{Servers: map[string]MCPDef{
		"gadget-search": {URL: "https://gadget.example.com/mcp", Env: []string{"GADGET_MCP_TOKEN"}},
		"brave":         {Command: "brave-search", Env: []string{"BRAVE_API_KEY"}},
	}}
	if err := defs.Save(l); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "config.toml")
	spec := adapter.ConfigTargets{MCP: adapter.MCPConfigSpec{
		Path: target, Format: adapter.MCPTOMLTable, EnvVarSupport: true, ServersKey: "mcp_servers",
	}}
	_, changed, _, err := l.SyncMCP("codex", spec, &Manifest{}, false)
	if err != nil {
		t.Fatal(err)
	}
	if !changed {
		t.Fatal("expected change")
	}
	data, _ := os.ReadFile(target)
	content := string(data)
	if !strings.Contains(content, `bearer_token_env_var = "GADGET_MCP_TOKEN"`) {
		t.Errorf("expected bearer_token_env_var for streamable HTTP server, got:\n%s", content)
	}
	if strings.Contains(content, `env_vars = ["GADGET_MCP_TOKEN"]`) {
		t.Errorf("streamable HTTP server must not have env_vars, got:\n%s", content)
	}
	if !strings.Contains(content, `env_vars = ["BRAVE_API_KEY"]`) {
		t.Errorf("stdio server must have env_vars, got:\n%s", content)
	}
}

func TestSyncMCPJSONAdoptsIdenticalForeignEntry(t *testing.T) {
	l := testLayout(t)
	writeMCPDefs(t, l)
	target := filepath.Join(t.TempDir(), "mcp.json")
	// context7 defined by hand with same URL
	_ = os.WriteFile(target, []byte(`{"mcpServers":{"context7":{"url":"https://mcp.context7.com/mcp"}}}`), 0o644)

	spec := adapter.ConfigTargets{MCP: adapter.MCPConfigSpec{
		Path: target, Format: adapter.MCPJSONServers, ServersKey: "mcpServers",
	}}
	_, changed, _, err := l.SyncMCP("cursor", spec, &Manifest{}, false)
	if err != nil {
		t.Fatal(err)
	}
	if !changed {
		t.Fatal("expected change to adopt identical server")
	}
	var doc struct {
		Servers map[string]map[string]any `json:"mcpServers"`
	}
	data, _ := os.ReadFile(target)
	_ = json.Unmarshal(data, &doc)
	if doc.Servers["context7"] == nil || doc.Servers["context7"]["_swrm_managed"] != true {
		t.Errorf("context7 was not adopted into managed server: %v", doc.Servers["context7"])
	}
}

func TestSyncMCPJSONReconcile(t *testing.T) {
	l := testLayout(t)
	writeMCPDefs(t, l)
	target := filepath.Join(t.TempDir(), "mcp.json")
	// tavily defined by hand with DIFFERENT command
	_ = os.WriteFile(target, []byte(`{"mcpServers":{"tavily":{"command":"different-tavily"}}}`), 0o644)

	spec := adapter.ConfigTargets{MCP: adapter.MCPConfigSpec{
		Path: target, Format: adapter.MCPJSONServers, ServersKey: "mcpServers",
	}}
	// Normal sync: foreign entry wins
	_, _, _, err := l.SyncMCP("cursor", spec, &Manifest{}, false, false)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Servers map[string]map[string]any `json:"mcpServers"`
	}
	data, _ := os.ReadFile(target)
	_ = json.Unmarshal(data, &doc)
	if doc.Servers["tavily"]["_swrm_managed"] == true {
		t.Error("without reconcile, differing foreign entry was overwritten")
	}

	// Reconcile sync: adopts store version, creates backup
	_, changed, _, err := l.SyncMCP("cursor", spec, &Manifest{}, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if !changed {
		t.Fatal("expected reconcile to change file")
	}
	data, _ = os.ReadFile(target)
	doc.Servers = nil
	_ = json.Unmarshal(data, &doc)
	if doc.Servers["tavily"]["_swrm_managed"] != true || doc.Servers["tavily"]["command"] != "tavily-mcp" {
		t.Errorf("reconcile did not adopt store version: %v", doc.Servers["tavily"])
	}
}

func TestSyncMCPCodexTOMLAdoptsIdenticalForeignTable(t *testing.T) {
	l := testLayout(t)
	writeMCPDefs(t, l)
	target := filepath.Join(t.TempDir(), "config.toml")
	// context7 defined by hand outside with same URL
	hand := "# custom\n[mcp_servers.context7]\nurl = \"https://mcp.context7.com/mcp\"\n"
	_ = os.WriteFile(target, []byte(hand), 0o644)

	spec := adapter.ConfigTargets{MCP: adapter.MCPConfigSpec{
		Path: target, Format: adapter.MCPTOMLTable, EnvVarSupport: true, ServersKey: "mcp_servers",
	}}
	_, changed, _, err := l.SyncMCP("codex", spec, &Manifest{}, false)
	if err != nil {
		t.Fatal(err)
	}
	if !changed {
		t.Fatal("expected adoption of identical TOML table")
	}
	data, _ := os.ReadFile(target)
	content := string(data)
	// Must be cleaned from outside and moved inside managed section
	outside := stripBlock(content, TOMLMarkers)
	if strings.Contains(outside, "[mcp_servers.context7]") {
		t.Errorf("identical foreign table not removed from outside block:\n%s", outside)
	}
	payload, ok := ExtractBlock(content, TOMLMarkers)
	if !ok || !strings.Contains(payload, `[mcp_servers."context7"]`) {
		t.Errorf("identical foreign table not adopted into managed block:\n%s", content)
	}
}

func TestSyncMCPClaudeCodeJSONFormat(t *testing.T) {
	l := testLayout(t)
	writeMCPDefs(t, l)
	target := filepath.Join(t.TempDir(), "claude.json")
	spec := adapter.ConfigTargets{MCP: adapter.MCPConfigSpec{
		Path: target, Format: adapter.MCPClaudeCodeJSON, EnvVarSupport: true, ServersKey: "mcpServers",
	}}
	_, changed, _, err := l.SyncMCP("claude", spec, &Manifest{}, false)
	if err != nil {
		t.Fatal(err)
	}
	if !changed {
		t.Fatal("expected change")
	}
	var doc struct {
		Servers map[string]map[string]any `json:"mcpServers"`
	}
	data, _ := os.ReadFile(target)
	_ = json.Unmarshal(data, &doc)

	tv := doc.Servers["tavily"]
	if tv == nil {
		t.Fatal("tavily missing")
	}
	if tv["type"] != "stdio" {
		t.Errorf("type = %v, want stdio", tv["type"])
	}
	env := tv["env"].(map[string]any)
	if env["TAVILY_API_KEY"] != "${TAVILY_API_KEY}" {
		t.Errorf("env var should be ${TAVILY_API_KEY}, got %v", env["TAVILY_API_KEY"])
	}

	c7 := doc.Servers["context7"]
	if c7 == nil {
		t.Fatal("context7 missing")
	}
	if c7["type"] != "http" {
		t.Errorf("context7 type = %v, want http", c7["type"])
	}
}

func TestCurrentMCPPayload(t *testing.T) {
	l := testLayout(t)
	writeMCPDefs(t, l)
	target := filepath.Join(t.TempDir(), "mcp.json")
	spec := adapter.ConfigTargets{MCP: adapter.MCPConfigSpec{
		Path: target, Format: adapter.MCPJSONServers, ServersKey: "mcpServers",
	}}
	syncPayload, _, _, err := l.SyncMCP("cursor", spec, &Manifest{}, false)
	if err != nil {
		t.Fatal(err)
	}

	current := CurrentMCPPayload(spec.MCP)
	if current != syncPayload {
		t.Errorf("CurrentMCPPayload = %q, want %q", current, syncPayload)
	}
}

func TestSyncMCPJSONKeepsForeignEntryWithExtraKeys(t *testing.T) {
	l := testLayout(t)
	writeMCPDefs(t, l)
	t.Setenv("TAVILY_API_KEY", "from-shell")
	target := filepath.Join(t.TempDir(), "claude.json")
	hand := `{"mcpServers":{
		"context7":{"type":"http","url":"https://mcp.context7.com/mcp","headers":{"Authorization":"Bearer SECRET"}},
		"tavily":{"type":"stdio","command":"tavily-mcp","args":["--stdio"],"env":{"TAVILY_API_KEY":"tvly-literal"}}}}`
	_ = os.WriteFile(target, []byte(hand), 0o600)

	spec := adapter.ConfigTargets{MCP: adapter.MCPConfigSpec{
		Path: target, Format: adapter.MCPClaudeCodeJSON, EnvVarSupport: true, ServersKey: "mcpServers",
	}}
	if _, _, _, err := l.SyncMCP("claude", spec, &Manifest{}, false); err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Servers map[string]map[string]any `json:"mcpServers"`
	}
	data, _ := os.ReadFile(target)
	_ = json.Unmarshal(data, &doc)
	if doc.Servers["context7"]["headers"] == nil || doc.Servers["context7"]["_swrm_managed"] != nil {
		t.Errorf("foreign entry with headers was taken over: %v", doc.Servers["context7"])
	}
	if env, _ := doc.Servers["tavily"]["env"].(map[string]any); env["TAVILY_API_KEY"] != "tvly-literal" {
		t.Errorf("foreign literal secret was replaced: %v", doc.Servers["tavily"])
	}
}

func TestSyncMCPCodexTOMLHeaderWithCommentStaysValid(t *testing.T) {
	l := testLayout(t)
	writeMCPDefs(t, l)
	target := filepath.Join(t.TempDir(), "config.toml")
	for _, header := range []string{
		`[mcp_servers.context7] # my note`,
		`[ mcp_servers . context7 ]`,
		`[mcp_servers.'context7']`,
	} {
		hand := "model = \"x\"\n" + header + "\nurl = \"https://mcp.context7.com/mcp\"\n"
		_ = os.WriteFile(target, []byte(hand), 0o644)
		spec := adapter.ConfigTargets{MCP: adapter.MCPConfigSpec{
			Path: target, Format: adapter.MCPTOMLTable, EnvVarSupport: true, ServersKey: "mcp_servers",
		}}
		if _, _, _, err := l.SyncMCP("codex", spec, &Manifest{}, false); err != nil {
			t.Fatal(err)
		}
		data, _ := os.ReadFile(target)
		var doc map[string]any
		if err := toml.Unmarshal(data, &doc); err != nil {
			t.Fatalf("%s: sync produced invalid TOML: %v\n%s", header, err, data)
		}
	}
}

func TestSyncMCPCodexTOMLKeepsForeignTableWithExtraKeys(t *testing.T) {
	l := testLayout(t)
	writeMCPDefs(t, l)
	target := filepath.Join(t.TempDir(), "config.toml")
	hand := "[mcp_servers.context7]\nurl = \"https://mcp.context7.com/mcp\"\nhttp_headers = { X = \"y\" }\n"
	_ = os.WriteFile(target, []byte(hand), 0o644)
	spec := adapter.ConfigTargets{MCP: adapter.MCPConfigSpec{
		Path: target, Format: adapter.MCPTOMLTable, EnvVarSupport: true, ServersKey: "mcp_servers",
	}}
	if _, _, _, err := l.SyncMCP("codex", spec, &Manifest{}, false); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(target)
	if !strings.Contains(stripBlock(string(data), TOMLMarkers), "http_headers") {
		t.Errorf("foreign table with extra keys was taken over:\n%s", data)
	}
}

func TestForeignMCPNamesClaudeCodeJSON(t *testing.T) {
	target := filepath.Join(t.TempDir(), "claude.json")
	_ = os.WriteFile(target, []byte(`{"mcpServers":{"mine":{"command":"x"},"ours":{"_swrm_managed":true}}}`), 0o600)
	names, err := testLayout(t).ForeignMCPNames(adapter.MCPConfigSpec{Path: target, Format: adapter.MCPClaudeCodeJSON, ServersKey: "mcpServers"})
	if err != nil {
		t.Fatal(err)
	}
	if !names["mine"] || names["ours"] {
		t.Errorf("ForeignMCPNames = %v, want only mine", names)
	}
}

func TestSyncMCPJSONKeepsManagedValueWhenShellLacksIt(t *testing.T) {
	l := testLayout(t)
	writeMCPDefs(t, l)
	target := filepath.Join(t.TempDir(), "mcp.json")
	spec := adapter.ConfigTargets{MCP: adapter.MCPConfigSpec{
		Path: target, Format: adapter.MCPJSONServers, ServersKey: "mcpServers",
	}}
	t.Setenv("TAVILY_API_KEY", "secret123")
	if _, _, _, err := l.SyncMCP("cursor", spec, &Manifest{}, false); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TAVILY_API_KEY", "")
	_, changed, _, err := l.SyncMCP("cursor", spec, &Manifest{}, false)
	if err != nil {
		t.Fatal(err)
	}
	if changed {
		t.Error("a sync from a shell without the key rewrote the file")
	}
	data, _ := os.ReadFile(target)
	if !strings.Contains(string(data), "secret123") {
		t.Errorf("value written earlier was stripped:\n%s", data)
	}
}

func TestSyncMCPRemoteServerSendsBearerTokenEverywhere(t *testing.T) {
	l := testLayout(t)
	defs := &MCPDefs{Servers: map[string]MCPDef{
		"gadget": {URL: "https://mcp.example.com/mcp", Env: []string{"GADGET_TOKEN"}},
	}}
	if err := defs.Save(l); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GADGET_TOKEN", "tok123")
	cases := []struct {
		format adapter.MCPFormat
		key    string
		want   string
	}{
		{adapter.MCPClaudeCodeJSON, "mcpServers", "Bearer ${GADGET_TOKEN}"},
		{adapter.MCPOpenCodeJSON, "mcp", "Bearer {env:GADGET_TOKEN}"},
		{adapter.MCPJSONServers, "mcpServers", "Bearer tok123"},
	}
	for _, c := range cases {
		target := filepath.Join(t.TempDir(), "mcp.json")
		spec := adapter.ConfigTargets{MCP: adapter.MCPConfigSpec{Path: target, Format: c.format, ServersKey: c.key}}
		if _, _, _, err := l.SyncMCP("x", spec, &Manifest{}, false); err != nil {
			t.Fatal(err)
		}
		var doc map[string]map[string]map[string]any
		data, _ := os.ReadFile(target)
		_ = json.Unmarshal(data, &doc)
		entry := doc[c.key]["gadget"]
		headers, _ := entry["headers"].(map[string]any)
		if headers["Authorization"] != c.want {
			t.Errorf("format %d: Authorization = %v, want %q", c.format, headers["Authorization"], c.want)
		}
		if _, ok := entry["env"]; ok {
			t.Errorf("format %d: remote server must not carry env: %v", c.format, entry)
		}
		// A hand-written entry that is exactly this is taken over, not skipped.
		delete(entry, "_swrm_managed")
		if !foreignMatchesStore(entry, defs.Servers["gadget"]) {
			t.Errorf("format %d: own output not recognised as matching the store: %v", c.format, entry)
		}
		// A literal token has no name to discover; only references round-trip.
		if got := mcpDefFromJSON(entry); c.format != adapter.MCPJSONServers && !sameDef(got, defs.Servers["gadget"]) {
			t.Errorf("format %d: discovered %+v, want %+v", c.format, got, defs.Servers["gadget"])
		}
	}
}

func TestForeignEntryWithOtherHeadersStaysForeign(t *testing.T) {
	def := MCPDef{URL: "https://x/mcp", Env: []string{"TOK"}}
	entry := map[string]any{"url": "https://x/mcp", "headers": map[string]any{"Authorization": "Bearer ${TOK}", "X-Extra": "1"}}
	if foreignMatchesStore(entry, def) {
		t.Error("an extra header the store cannot reproduce must keep the entry foreign")
	}
	entry = map[string]any{"url": "https://x/mcp", "headers": map[string]any{"Authorization": "Bearer literal-secret"}}
	if foreignMatchesStore(entry, def) {
		t.Error("a literal token must keep the entry foreign")
	}
}

func TestSyncMCPJSONKeepsManagedBearerWhenShellLacksIt(t *testing.T) {
	l := testLayout(t)
	defs := &MCPDefs{Servers: map[string]MCPDef{"gadget": {URL: "https://x/mcp", Env: []string{"GADGET_TOKEN"}}}}
	if err := defs.Save(l); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "mcp.json")
	spec := adapter.ConfigTargets{MCP: adapter.MCPConfigSpec{Path: target, Format: adapter.MCPJSONServers, ServersKey: "mcpServers"}}
	t.Setenv("GADGET_TOKEN", "tok123")
	if _, _, _, err := l.SyncMCP("x", spec, &Manifest{}, false); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GADGET_TOKEN", "")
	_, changed, _, err := l.SyncMCP("x", spec, &Manifest{}, false)
	if err != nil {
		t.Fatal(err)
	}
	if changed {
		data, _ := os.ReadFile(target)
		t.Errorf("a sync without the token in the shell stripped it: %s", data)
	}
}
