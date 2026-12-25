// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package configbundle

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/process"
	"github.com/maxpill/swrm/internal/store"
)

// newHome points swrm's config home at a temp dir and returns its layout.
func newHome(t *testing.T) store.Layout {
	t.Helper()
	root := t.TempDir()
	t.Setenv("SWRM_HOME", root)
	t.Setenv("SWRM_OFFLINE", "1")
	l := store.Layout{Root: filepath.Join(root, "store")}
	if err := l.Init(); err != nil {
		t.Fatal(err)
	}
	return l
}

// emptyRegistry returns a registry with a single non-installed adapter
// — vendor collection finds nothing, which is what most tests want.
func emptyRegistry() adapter.Registry {
	r, _ := adapter.NewRegistry(stubAdapter{id: "stub", rulesFile: ""})
	return r
}

// adapterRegistry returns a registry constructed from the test's stub
// adapter list — the legacy global is intentionally not used because
// tests that mutate it leak state across the suite.
func adapterRegistry() adapter.Registry { return emptyRegistry() }

func write(t *testing.T, path, content string, perm os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), perm); err != nil {
		t.Fatal(err)
	}
}

func seedStore(t *testing.T, l store.Layout) {
	t.Helper()
	write(t, l.ManifestPath(), "version = 1\n", 0o644)
	write(t, l.RulesFile(), "# rules\nbe brief\n", 0o644)
	write(t, l.MCPFile(), "[servers.gh]\ncommand = \"gh-mcp\"\nenv = [\"GITHUB_TOKEN\"]\n", 0o600)
	write(t, l.HookPolicyPath(), "[[rule]]\nmatch = [\"rm -rf *\"]\ndecision = \"deny\"\n", 0o644)
	write(t, filepath.Join(l.SkillsDir(), "demo", "SKILL.md"), "---\nname: demo\n---\nbody\n", 0o644)
	write(t, filepath.Join(l.SkillsDir(), "demo", "run.sh"), "#!/bin/sh\necho hi\n", 0o755)
	write(t, filepath.Join(l.MemoryDir(), "note.md"), "remember\n", 0o644)
	write(t, l.CommandPath("review"), "Review it\n", 0o644)
	write(t, l.AgentPath("planner"), "---\nname: planner\n---\nPlan\n", 0o644)
	write(t, filepath.Join(l.PluginsDir(), "kit", "SKILL.md"), "a plugin's own file\n", 0o644)
	// Not canonical — must never be collected.
	write(t, l.LockPath(), "{}\n", 0o644)
	write(t, filepath.Join(filepath.Dir(l.Root), "cache", "sessions.json"), "{}\n", 0o644)
	write(t, filepath.Join(filepath.Dir(l.Root), "handoff", "x.md"), "handoff\n", 0o644)
	write(t, filepath.Join(filepath.Dir(l.Root), "accounts.toml"),
		"[[profile]]\ncli = \"claude\"\nname = \"work\"\n", 0o600)
	write(t, filepath.Join(filepath.Dir(l.Root), "accounts", "claude", "work", "creds.json"),
		`{"token":"sk-ant-api03-`+strings.Repeat("Z", 24)+`"}`, 0o600)
}

func paths(files []File) []string {
	out := make([]string, 0, len(files))
	for _, f := range files {
		out = append(out, f.Path)
	}
	return out
}

func TestCollectTakesCanonicalFilesOnly(t *testing.T) {
	l := newHome(t)
	seedStore(t, l)

	b, err := Collect(context.Background(), l, "test", false, false, adapterRegistry())
	if err != nil {
		t.Fatal(err)
	}
	got := paths(b.Files)

	for _, want := range []string{
		"swrm/store/manifest.toml",
		"swrm/store/rules/global.md",
		"swrm/store/mcp/servers.toml",
		"swrm/store/hooks/policy.toml",
		"swrm/store/skills/demo/SKILL.md",
		"swrm/store/skills/demo/run.sh",
		"swrm/store/commands/review.md",
		"swrm/store/agents/planner.md",
		"swrm/accounts.toml",
	} {
		if !contains(got, want) {
			t.Errorf("missing %s from bundle, got %v", want, got)
		}
	}
	for _, unwanted := range []string{
		"swrm/state/materialize.lock.json",
		"swrm/cache/sessions.json",
		"swrm/handoff/x.md",
		"swrm/accounts/claude/work/creds.json",
		"swrm/store/plugins/kit/SKILL.md",
	} {
		if contains(got, unwanted) {
			t.Errorf("derived or credential file leaked into bundle: %s", unwanted)
		}
	}
}

func TestCollectPreservesExecutableBitAndEncodesBinary(t *testing.T) {
	l := newHome(t)
	seedStore(t, l)
	if err := os.WriteFile(filepath.Join(l.SkillsDir(), "demo", "blob.bin"),
		[]byte{0x00, 0x01, 0xff, 0xfe}, 0o644); err != nil {
		t.Fatal(err)
	}

	b, err := Collect(context.Background(), l, "test", false, false, adapterRegistry())
	if err != nil {
		t.Fatal(err)
	}
	byPath := map[string]File{}
	for _, f := range b.Files {
		byPath[f.Path] = f
	}

	run := byPath["swrm/store/skills/demo/run.sh"]
	if run.Mode&0o111 == 0 {
		t.Errorf("executable bit lost: %v", run.Mode)
	}
	blob := byPath["swrm/store/skills/demo/blob.bin"]
	if blob.B64 == "" || blob.Text != "" {
		t.Errorf("binary content should be base64, got text=%q b64=%q", blob.Text, blob.B64)
	}
	data, err := blob.Bytes()
	if err != nil || string(data) != "\x00\x01\xff\xfe" {
		t.Errorf("binary round-trip failed: %q %v", data, err)
	}
}

func TestCollectRedactsOnlyWhenAsked(t *testing.T) {
	l := newHome(t)
	seedStore(t, l)
	secret := "sk-ant-api03-" + strings.Repeat("Q", 24)
	write(t, l.RulesFile(), "use "+secret+"\n", 0o644)

	verbatim, err := Collect(context.Background(), l, "test", false, false, adapterRegistry())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(fileText(t, verbatim, "swrm/store/rules/global.md"), secret) {
		t.Error("verbatim export should keep the value as-is")
	}
	if len(verbatim.Redactions) != 0 {
		t.Errorf("verbatim export reported redactions: %v", verbatim.Redactions)
	}

	clean, err := Collect(context.Background(), l, "test", true, false, adapterRegistry())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(fileText(t, clean, "swrm/store/rules/global.md"), secret) {
		t.Error("secret survived a redacted export")
	}
	if len(clean.Redactions) == 0 {
		t.Error("redacted export reported no redactions")
	}
	if !clean.Redacted {
		t.Error("Redacted flag not set")
	}
}

func TestScanReportsWithoutModifying(t *testing.T) {
	l := newHome(t)
	seedStore(t, l)
	write(t, l.RulesFile(), "ghp_"+strings.Repeat("A", 36)+"\n", 0o644)

	b, err := Collect(context.Background(), l, "test", false, false, adapterRegistry())
	if err != nil {
		t.Fatal(err)
	}
	found := Scan(b)
	if len(found) == 0 {
		t.Fatal("Scan found nothing")
	}
	if !strings.Contains(fileText(t, b, "swrm/store/rules/global.md"), "ghp_") {
		t.Error("Scan must not modify the bundle")
	}
}

func fileText(t *testing.T, b Bundle, path string) string {
	t.Helper()
	for _, f := range b.Files {
		if f.Path == path {
			return f.Text
		}
	}
	t.Fatalf("%s not in bundle", path)
	return ""
}

// stubAdapter is the minimum an adapter needs to be for vendor collection.
type stubAdapter struct {
	id        string
	rulesFile string
	mcp       adapter.MCPConfigSpec
	hooks     adapter.HooksSpec
}

func (s stubAdapter) Info() adapter.CLIInfo {
	return adapter.CLIInfo{ID: s.id, DisplayName: s.id, Binary: s.id}
}

func (s stubAdapter) Detect(context.Context) (adapter.Detection, error) {
	return adapter.Detection{Installed: true, Version: "1.0.0"}, nil
}
func (s stubAdapter) Capabilities() adapter.Capabilities { return adapter.Capabilities{} }
func (s stubAdapter) ListSessions(context.Context, adapter.ListOpts) ([]adapter.Session, error) {
	return nil, adapter.ErrNotSupported
}
func (s stubAdapter) Preview(context.Context, adapter.Session, int) (string, error) {
	return "", adapter.ErrNotSupported
}
func (s stubAdapter) Transcript(context.Context, adapter.Session) (string, error) {
	return "", adapter.ErrNotSupported
}
func (s stubAdapter) Messages(context.Context, adapter.Session) ([]adapter.Message, error) {
	return nil, adapter.ErrNotSupported
}
func (s stubAdapter) ResumeCommand(adapter.Session) (process.Spec, error) {
	return process.Spec{}, adapter.ErrNotSupported
}
func (s stubAdapter) ResumeLatestCommand(string) (process.Spec, error) {
	return process.Spec{}, adapter.ErrNotSupported
}
func (s stubAdapter) LaunchCommand(string, []string) (process.Spec, error) {
	return process.Spec{}, adapter.ErrNotSupported
}
func (s stubAdapter) InitialPromptArgs(string) ([]string, error) {
	return nil, adapter.ErrNotSupported
}
func (s stubAdapter) ConfigTargets() adapter.ConfigTargets {
	return adapter.ConfigTargets{RulesFile: s.rulesFile, MCP: s.mcp, Hooks: s.hooks}
}
func (s stubAdapter) Descriptor() adapter.Descriptor {
	return adapter.Descriptor{}
}
func (s stubAdapter) Fork(context.Context, adapter.Session, string) (adapter.Session, error) {
	return adapter.Session{}, adapter.ErrNotSupported
}
func (s stubAdapter) Delete(context.Context, adapter.Session) error { return adapter.ErrNotSupported }
func (s stubAdapter) SessionFiles(adapter.Session) []string         { return nil }

// ~/.codex/AGENTS.md is commonly a symlink to ~/.claude/CLAUDE.md. The same
// physical file must appear once, or a bundle claims two vendors have config
// that is really one file.
func TestCollectVendorDedupesSymlinkedTargets(t *testing.T) {
	l := newHome(t)
	dir := t.TempDir()
	real := filepath.Join(dir, "CLAUDE.md")
	write(t, real, "# shared rules\n", 0o644)
	link := filepath.Join(dir, "AGENTS.md")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	reg, err := adapter.NewRegistry(
		stubAdapter{id: "claude", rulesFile: real},
		stubAdapter{id: "codex", rulesFile: link},
	)
	if err != nil {
		t.Fatal(err)
	}

	b, err := Collect(context.Background(), l, "test", false, false, reg)
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Vendor) != 1 {
		t.Fatalf("want 1 vendor file, got %d: %v", len(b.Vendor), paths(b.Vendor))
	}
	if b.Vendor[0].Path != "vendor/claude/rules" {
		t.Errorf("first adapter should claim the file, got %s", b.Vendor[0].Path)
	}
}

// Claude's JSON config holds the user's whole Claude state (oauth account,
// project history, caches); only its MCP servers belong in a bundle.
func TestCollectVendorSnapshotsOnlyMCPServers(t *testing.T) {
	l := newHome(t)
	path := filepath.Join(t.TempDir(), "claude-state.json")
	write(t, path, `{"oauthAccount":{"emailAddress":"me@example.com"},"projects":{"/x":{}},"mcpServers":{"gh":{"command":"gh-mcp"}}}`, 0o600)
	reg, err := adapter.NewRegistry(stubAdapter{id: "claude", mcp: adapter.MCPConfigSpec{
		Path: path, Format: adapter.MCPClaudeCodeJSON, ServersKey: "mcpServers"}})
	if err != nil {
		t.Fatal(err)
	}
	b, err := Collect(context.Background(), l, "test", false, false, reg)
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Vendor) != 1 {
		t.Fatalf("want 1 vendor file, got %v", paths(b.Vendor))
	}
	got := b.Vendor[0].Text
	if strings.Contains(got, "oauthAccount") || strings.Contains(got, "projects") || !strings.Contains(got, "gh-mcp") {
		t.Errorf("snapshot should hold mcpServers only: %s", got)
	}
}

func TestCollectVendorSkipsMissingTargets(t *testing.T) {
	l := newHome(t)
	snapshot := adapter.All()
	t.Cleanup(func() { adapter.Reset(snapshot) })
	adapter.Reset([]adapter.Adapter{
		stubAdapter{id: "claude", rulesFile: filepath.Join(t.TempDir(), "does-not-exist.md")},
	})

	b, err := Collect(context.Background(), l, "test", false, false, adapterRegistry())
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Vendor) != 0 {
		t.Fatalf("a target that does not exist yet is not an error, got %v", paths(b.Vendor))
	}
}

func collectVendorMCP(t *testing.T, redact bool, format adapter.MCPFormat, key, body string) Bundle {
	t.Helper()
	l := newHome(t)
	path := filepath.Join(t.TempDir(), "mcp")
	write(t, path, body, 0o600)
	reg, err := adapter.NewRegistry(stubAdapter{id: "cli", mcp: adapter.MCPConfigSpec{Path: path, Format: format, ServersKey: key}})
	if err != nil {
		t.Fatal(err)
	}
	b, err := Collect(context.Background(), l, "test", redact, false, reg)
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Vendor) != 1 {
		t.Fatalf("want 1 vendor file, got %v", paths(b.Vendor))
	}
	return b
}

// Cursor and Antigravity hold literal env values under names no key pattern
// recognises; only the structure says they are values.
func TestCollectRedactsLiteralMCPEnvAndHeadersByStructure(t *testing.T) {
	b := collectVendorMCP(t, true, adapter.MCPJSONServers, "mcpServers", `{"mcpServers":{
	  "a":{"command":"x","env":{"FOO":"plainvalue1"}},
	  "b":{"command":"y","environment":{"BAR":"plainvalue2"}},
	  "c":{"url":"https://h","headers":{"X-Team":"plainvalue3","Authorization":"Bearer ${TOK}"}}}}`)
	got := b.Vendor[0].Text
	for _, leak := range []string{"plainvalue1", "plainvalue2", "plainvalue3"} {
		if strings.Contains(got, leak) {
			t.Errorf("%s leaked: %s", leak, got)
		}
	}
	for _, keep := range []string{"FOO", "BAR", "${TOK}", `"command": "x"`} {
		if !strings.Contains(got, keep) {
			t.Errorf("%s was lost: %s", keep, got)
		}
	}
	if len(b.Redactions) == 0 {
		t.Error("redactions not reported")
	}
}

func TestCollectRedactsLiteralCodexEnvByStructure(t *testing.T) {
	b := collectVendorMCP(t, true, adapter.MCPTOMLTable, "mcp_servers",
		"[mcp_servers.a]\ncommand = \"x\"\nenv_vars = [\"KEEP\"]\n\n[mcp_servers.a.env]\nFOO = \"plainvalue1\"\n")
	got := b.Vendor[0].Text
	if strings.Contains(got, "plainvalue1") {
		t.Errorf("leaked: %s", got)
	}
	if !strings.Contains(got, "KEEP") || !strings.Contains(got, "FOO") {
		t.Errorf("names lost: %s", got)
	}
}

func TestCollectKeepsMCPValuesWhenRedactionIsOff(t *testing.T) {
	b := collectVendorMCP(t, false, adapter.MCPJSONServers, "mcpServers", `{"mcpServers":{"a":{"command":"x","env":{"FOO":"plainvalue1"}}}}`)
	if !strings.Contains(b.Vendor[0].Text, "plainvalue1") {
		t.Error("value was redacted although redaction is off")
	}
}

func TestScanReportsLiteralMCPEnvValues(t *testing.T) {
	b := collectVendorMCP(t, false, adapter.MCPJSONServers, "mcpServers", `{"mcpServers":{"a":{"command":"x","env":{"FOO":"plainvalue1"}}}}`)
	if len(Scan(b)) == 0 {
		t.Error("Scan did not report the literal env value")
	}
}

func TestCollectFollowsSymlinkedDirectory(t *testing.T) {
	l := newHome(t)
	seedStore(t, l)

	// Replace MemoryDir with a symlink to an external directory
	extDir := t.TempDir()
	write(t, filepath.Join(extDir, "external.md"), "external note\n", 0o644)
	if err := os.RemoveAll(l.MemoryDir()); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(extDir, l.MemoryDir()); err != nil {
		t.Fatal(err)
	}

	b, err := Collect(context.Background(), l, "test", false, true, adapterRegistry())
	if err != nil {
		t.Fatal(err)
	}
	got := paths(b.Files)
	want := "swrm/store/memory/external.md"
	found := false
	for _, p := range got {
		if p == want {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("missing %s in collected paths: %v", want, got)
	}
}

func TestCollectLeavesMemoryOutByDefault(t *testing.T) {
	l := newHome(t)
	seedStore(t, l)
	write(t, filepath.Join(l.MemoryDir(), "MEMORY.md"), "# Memory Index\n", 0o644)
	write(t, filepath.Join(l.MemoryDir(), "project-x.md"), "private\n", 0o644)

	b, err := Collect(context.Background(), l, "test", false, false, adapterRegistry())
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range paths(b.Files) {
		if strings.HasPrefix(p, "swrm/store/memory/") {
			t.Errorf("memory file %s bundled without opting in", p)
		}
	}
}

// Claude's hooks live in settings.json beside its env and apiKeyHelper.
func TestCollectVendorSnapshotsOnlyHookEntries(t *testing.T) {
	l := newHome(t)
	path := filepath.Join(t.TempDir(), "settings.json")
	write(t, path, `{"env":{"DATABASE_URL":"postgres://u:pw@h/db"},"apiKeyHelper":"x","hooks":{"PreToolUse":[]}}`, 0o600)
	reg, err := adapter.NewRegistry(stubAdapter{id: "claude", hooks: adapter.HooksSpec{
		ConfigPath: path, Binding: adapter.HookBinding{RootKey: "hooks"}}})
	if err != nil {
		t.Fatal(err)
	}
	b, err := Collect(context.Background(), l, "test", false, false, reg)
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Vendor) != 1 {
		t.Fatalf("want 1 vendor file, got %v", paths(b.Vendor))
	}
	got := b.Vendor[0].Text
	if strings.Contains(got, "postgres") || strings.Contains(got, "apiKeyHelper") || !strings.Contains(got, "PreToolUse") {
		t.Errorf("snapshot should hold hooks only: %s", got)
	}
}

func TestCollectRedactsSecretVariantEnvValues(t *testing.T) {
	l := newHome(t)
	seedStore(t, l)
	write(t, filepath.Join(config.Home(), "variants.toml"),
		"[[variant]]\ncli = \"claude\"\nname = \"glm\"\nenv = [\"GLM_KEY=zx81-plainvalue\", \"AUTH=hunter2-literal\", \"PROXY_URL=https://u:pw@proxy.test\", \"HOOK_URL=https://h.test/x?key=abc\", "+
			"\"ANTHROPIC_BASE_URL=https://api.example.test/anthropic\", \"ANTHROPIC_MODEL=glm-4.6\", \"AWS_REGION=eu-west-1\", \"DISABLE_TELEMETRY=1\", \"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=true\", \"API_TIMEOUT_MS=3000000\", \"A=$HOME_KEY\", \"B=${OTHER}\"]\n", 0o600)

	b, err := Collect(context.Background(), l, "test", true, false, adapterRegistry())
	if err != nil {
		t.Fatal(err)
	}
	got := fileText(t, b, "swrm/variants.toml")
	for _, leaked := range []string{"zx81-plainvalue", "hunter2-literal", "u:pw@", "key=abc"} {
		if strings.Contains(got, leaked) {
			t.Errorf("secret env value %q survived a redacted export:\n%s", leaked, got)
		}
	}
	for _, kept := range []string{"ANTHROPIC_BASE_URL=https://api.example.test/anthropic", "ANTHROPIC_MODEL=glm-4.6", "AWS_REGION=eu-west-1",
		"DISABLE_TELEMETRY=1", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=true", "API_TIMEOUT_MS=3000000", "A=$HOME_KEY", "B=${OTHER}"} {
		if !strings.Contains(got, kept) {
			t.Errorf("non-secret env value %q was redacted:\n%s", kept, got)
		}
	}
	if len(Scan(Bundle{Files: []File{{Path: "swrm/variants.toml", Text: "[[variant]]\ncli = \"claude\"\nname = \"glm\"\nenv = [\"GLM_KEY=zx81-plainvalue\"]\n"}}})) == 0 {
		t.Error("Scan did not report the literal variant env value")
	}
}

func TestRedactedPresetVariantsSurviveImport(t *testing.T) {
	source := newHome(t)
	seedStore(t, source)
	text := "[[variant]]\ncli = \"claude\"\nname = \"glm\"\nenv = [\"ANTHROPIC_BASE_URL=https://api.example.test/anthropic\", \"ANTHROPIC_AUTH_TOKEN=$GLM_API_KEY\", \"ANTHROPIC_MODEL=glm-4.6\"]\n"
	write(t, filepath.Join(config.Home(), "variants.toml"), text, 0o600)
	b, err := Collect(context.Background(), source, "test", true, false, adapterRegistry())
	if err != nil {
		t.Fatal(err)
	}
	target := newHome(t)
	actions, err := Apply(target, b, ApplyOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range actions {
		if a.Path == "swrm/variants.toml" && a.Action != Written {
			t.Fatalf("variants.toml: %s (%v)", a.Action, a.Err)
		}
	}
	if got, _ := os.ReadFile(filepath.Join(config.Home(), "variants.toml")); string(got) != text {
		t.Errorf("imported variants.toml = %q, want %q", got, text)
	}
}

// variants.toml stores homes as absolute paths; a bundle must make them portable so no exporter path ships.
func TestCollectMakesVariantHomesPortable(t *testing.T) {
	l := newHome(t)
	userHome, _ := os.UserHomeDir()
	elsewhere := filepath.Join(t.TempDir(), "w")
	write(t, filepath.Join(config.Home(), "variants.toml"), "[[variant]]\n  cli = \"claude\"\n  name = \"work\"\n  home = \""+filepath.Join(userHome, "claude-work")+"\"\n\n[[variant]]\n  cli = \"codex\"\n  name = \"w\"\n  home = \""+elsewhere+"\"\n", 0o600)
	b, err := Collect(context.Background(), l, "test", false, false, adapterRegistry())
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range b.Files {
		if f.Path == prefixSwrm+"variants.toml" {
			if strings.Contains(f.Text, userHome) || !strings.Contains(f.Text, `"~/claude-work"`) || !strings.Contains(f.Text, elsewhere) {
				t.Fatalf("variants.toml in the bundle:\n%s", f.Text)
			}
			return
		}
	}
	t.Fatal("variants.toml not collected")
}

func TestCollectFollowsSymlinkedSkillDirectory(t *testing.T) {
	l := newHome(t)
	elsewhere := t.TempDir()
	write(t, filepath.Join(elsewhere, "SKILL.md"), "---\nname: linked\n---\nbody\n", 0o644)
	write(t, filepath.Join(elsewhere, "sub", "tool.sh"), "echo\n", 0o755)
	if err := os.Symlink(elsewhere, filepath.Join(l.SkillsDir(), "linked")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(l.SkillsDir(), filepath.Join(elsewhere, "loop")); err != nil {
		t.Fatal(err)
	}
	b, err := Collect(context.Background(), l, "test", false, false, adapterRegistry())
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(paths(b.Files), "\n")
	for _, want := range []string{"skills/linked/SKILL.md", "skills/linked/sub/tool.sh"} {
		if !strings.Contains(got, want) {
			t.Errorf("%s missing from bundle:\n%s", want, got)
		}
	}
}
