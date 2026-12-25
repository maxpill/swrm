// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"

	"github.com/maxpill/swrm/internal/adapter"
)

type modelStub struct{ syncStub }

func modelStubAt(id, home string) syncStub {
	settings := filepath.Join(home, "settings.json")
	t := adapter.ConfigTargets{Models: adapter.ModelSpec{Path: settings, ModelKey: "model"}}
	switch id {
	case "claude":
		t.RulesFile = filepath.Join(home, "CLAUDE.md")
		t.Hooks = adapter.HooksSpec{ConfigPath: settings, Contract: adapter.HooksExitCode, Binding: adapter.HookBinding{RootKey: "hooks", Event: "PreToolUse", Matcher: "Bash"}}
		t.Models.EffortKey, t.Models.PerModelKey = "effortLevel", "modelSettings"
	case "codex":
		path := filepath.Join(home, "config.toml")
		t.RulesFile = filepath.Join(home, "AGENTS.md")
		t.MCP = adapter.MCPConfigSpec{Path: path, Format: adapter.MCPTOMLTable, ServersKey: "mcp_servers", EnvVarSupport: true}
		t.Models = adapter.ModelSpec{Path: path, Format: adapter.ModelTOML, ModelKey: "model", EffortKey: "model_reasoning_effort"}
	}
	return syncStub{id: id, t: t}
}

func (m modelStub) ForHome(home string) adapter.Adapter { return modelStubAt(m.id, home) }

type modelsFixture struct {
	t     *testing.T
	l     Layout
	root  string
	reg   adapter.Registry
	homes []ProfileHome
}

const (
	claudeJSON = "{\n  \"zeta\": 1,\n  \"model\": \"sonnet\",\n  \"effortLevel\": \"high\",\n  \"env\": {\n    \"KEY\": \"s3cret-value\"\n  }\n}\n"
	codexTOML  = "# mine\nmodel = \"gpt-6\" # keep\nmodel_reasoning_effort = 'low'\n\n[hooks.state.\"x\"]\ntrusted_hash = \"sha256:1\"\n"
	ocJSON     = "{\n  \"model\": \"mm/M4\"\n}\n"
	agyJSON    = "{\n  \"model\": \"Gemini 4 (High)\"\n}\n"
)

func newModels(t *testing.T) *modelsFixture {
	t.Helper()
	f := &modelsFixture{t: t, l: testLayout(t), root: t.TempDir()}
	f.reg = syncRegistry(t, modelStub{modelStubAt("claude", f.dir("claude"))}, modelStub{modelStubAt("codex", f.dir("codex"))},
		modelStubAt("opencode", f.dir("opencode")), modelStubAt("antigravity", f.dir("agy")))
	f.write("claude/settings.json", claudeJSON)
	f.write("codex/config.toml", codexTOML)
	f.write("opencode/settings.json", ocJSON)
	f.write("agy/settings.json", agyJSON)
	return f
}

func (f *modelsFixture) dir(rel string) string { return filepath.Join(f.root, rel) }

func (f *modelsFixture) write(rel, body string) { writeFile(f.t, f.dir(rel), body) }

func (f *modelsFixture) read(rel string) string {
	f.t.Helper()
	data, err := os.ReadFile(f.dir(rel))
	if err != nil {
		f.t.Fatal(err)
	}
	return string(data)
}

func (f *modelsFixture) edit(rel, old, repl string) {
	f.t.Helper()
	body := f.read(rel)
	if !strings.Contains(body, old) {
		f.t.Fatalf("%s has no %q:\n%s", rel, old, body)
	}
	f.write(rel, strings.Replace(body, old, repl, 1))
}

func (f *modelsFixture) pass(opts SyncOptions) SyncReport {
	f.t.Helper()
	opts.Registry, opts.SwrmBinary = f.reg, "/usr/local/bin/swrm"
	opts.Homes = func() ([]ProfileHome, error) { return f.homes, nil }
	if err := f.l.Init(); err != nil {
		f.t.Fatal(err)
	}
	rep, err := f.l.Sync(context.Background(), opts)
	if err != nil {
		f.t.Fatal(err)
	}
	return rep
}

// sync checks every pass the same way: a dry run writes nothing and reports
// what the real run does, and a second real run changes nothing.
func (f *modelsFixture) sync(opts SyncOptions) SyncReport {
	f.t.Helper()
	before := []map[string]string{snapshotTree(f.t, f.root), snapshotTree(f.t, f.l.Root), snapshotTree(f.t, f.l.StateDir())}
	opts.DryRun = true
	dry := f.pass(opts)
	for i, dir := range []string{f.root, f.l.Root, f.l.StateDir()} {
		if after := snapshotTree(f.t, dir); !equalTrees(before[i], after) {
			f.t.Errorf("the dry run wrote:\n%s", diffTrees(before[i], after))
		}
	}
	for _, d := range dry.Diffs {
		if strings.Contains(d.Text, "s3cret-value") {
			f.t.Errorf("secret in the %s %s diff:\n%s", d.CLI, d.Kind, d.Text)
		}
	}
	opts.DryRun = false
	rep := f.pass(opts)
	if len(rep.Errs) > 0 {
		f.t.Fatalf("errs: %v", rep.Errs)
	}
	if !slices.Equal(dry.Lines, rep.Lines) || !slices.Equal(dry.Notes, rep.Notes) {
		f.t.Errorf("dry run differs:\n%s\nreal:\n%s", text(dry), text(rep))
	}
	settled := snapshotTree(f.t, f.root)
	if again := f.pass(opts); again.Changed() || !equalTrees(settled, snapshotTree(f.t, f.root)) {
		f.t.Errorf("second sync changed things:\n%s", text(again))
	}
	return rep
}

func text(rep SyncReport) string {
	return strings.Join(slices.Concat(rep.Lines, []string{"--"}, rep.Notes), "\n")
}

func (f *modelsFixture) store() Models {
	f.t.Helper()
	m, err := f.l.LoadModels(f.reg.All())
	if err != nil {
		f.t.Fatal(err)
	}
	return m
}

func (f *modelsFixture) set(target string, def ModelDef) {
	f.t.Helper()
	if err := f.l.EditModels(context.Background(), f.reg.All(), func(m Models) error { m.set(target, def); return nil }); err != nil {
		f.t.Fatal(err)
	}
}

func (f *modelsFixture) want(want Models) {
	f.t.Helper()
	if got := f.store(); !reflect.DeepEqual(got, want) {
		f.t.Errorf("models.toml = %v, want %v", got, want)
	}
}

func firstModels() Models {
	return Models{
		"claude":      {"sonnet", "high"},
		"codex":       {"gpt-6", "low"},
		"opencode":    {"mm/M4", ""},
		"antigravity": {"Gemini 4 (High)", ""},
	}
}

func TestFirstSyncRecordsModelsAndWritesNoCLI(t *testing.T) {
	f := newModels(t)
	f.homes = []ProfileHome{{CLI: "claude", Name: "work", Home: f.dir("work")}}
	f.write("work/settings.json", "{\n  \"model\": \"opus\",\n  \"effortLevel\": \"low\",\n  \"zeta\": 1\n}\n")
	before := snapshotTree(t, f.root)
	f.sync(SyncOptions{})
	want := firstModels()
	want["claude@work"] = ModelDef{"opus", "low"}
	f.want(want)
	if after := snapshotTree(t, f.root); !equalTrees(before, after) {
		t.Errorf("CLI files changed:\n%s", diffTrees(before, after))
	}
}

func TestStoreModelReachesATargetWithoutABaseline(t *testing.T) {
	f := newModels(t)
	writeFile(t, f.l.ModelsFile(), "[codex]\nmodel = \"gpt-7\"\n")
	f.sync(SyncOptions{})
	want := firstModels()
	want["codex"] = ModelDef{"gpt-7", "low"}
	f.want(want)
	if got := f.read("codex/config.toml"); got != strings.Replace(codexTOML, "gpt-6", "gpt-7", 1) {
		t.Errorf("config.toml:\n%s", got)
	}
}

func TestModelTravelsBothWays(t *testing.T) {
	f := newModels(t)
	f.sync(SyncOptions{})

	f.edit("claude/settings.json", "sonnet", "opus")
	f.edit("codex/config.toml", "'low'", "'max'")
	f.sync(SyncOptions{})
	want := firstModels()
	want["claude"], want["codex"] = ModelDef{"opus", "high"}, ModelDef{"gpt-6", "max"}
	f.want(want)

	f.set("claude", ModelDef{"haiku", "low"})
	f.set("opencode", ModelDef{Model: "x/Y"})
	f.sync(SyncOptions{})
	if got := f.read("claude/settings.json"); got != strings.NewReplacer("sonnet", "haiku", "high", "low").Replace(claudeJSON) {
		t.Errorf("settings.json:\n%s", got)
	}
	if got := f.read("opencode/settings.json"); !strings.Contains(got, "x/Y") {
		t.Errorf("opencode:\n%s", got)
	}

	// Different fields on the two sides merge.
	f.edit("claude/settings.json", "haiku", "opus")
	f.set("claude", ModelDef{"haiku", "max"})
	f.sync(SyncOptions{})
	if got := f.store()["claude"]; got != (ModelDef{"opus", "max"}) {
		t.Errorf("merged = %v", got)
	}
}

func TestModelChangedOnBothSidesKeepsTheStores(t *testing.T) {
	f := newModels(t)
	f.sync(SyncOptions{})
	f.edit("claude/settings.json", "sonnet", "opus")
	f.set("claude", ModelDef{"haiku", "high"})
	rep := f.sync(SyncOptions{})
	if !strings.Contains(strings.Join(rep.Notes, "\n"), "the store's is kept") {
		t.Errorf("no note: %v", rep.Notes)
	}
	if !strings.Contains(f.read("claude/settings.json"), "haiku") || f.store()["claude"].Model != "haiku" {
		t.Error("the store's model did not win")
	}
}

func TestModelRemoval(t *testing.T) {
	f := newModels(t)
	f.sync(SyncOptions{})
	f.edit("codex/config.toml", "model_reasoning_effort = 'low'\n", "")
	f.edit("claude/settings.json", "  \"model\": \"sonnet\",\n", "")
	f.sync(SyncOptions{})
	if got := f.store(); got["codex"] != (ModelDef{Model: "gpt-6"}) || got["claude"] != (ModelDef{Effort: "high"}) {
		t.Errorf("a removed key stayed: %v", got)
	}
	f.set("codex", ModelDef{})
	f.sync(SyncOptions{})
	if got := f.read("codex/config.toml"); strings.Contains(got, "gpt-6") || !strings.Contains(got, "trusted_hash") {
		t.Errorf("config.toml:\n%s", got)
	}
}

func TestResetFileGetsItsModelBack(t *testing.T) {
	for _, reset := range []string{"gone", "", " \n"} {
		t.Run(fmt.Sprintf("%q", reset), func(t *testing.T) {
			f := newModels(t)
			f.sync(SyncOptions{})
			for _, rel := range []string{"claude/settings.json", "codex/config.toml"} {
				f.write(rel, reset)
				if reset == "gone" {
					_ = os.Remove(f.dir(rel))
				}
			}
			f.sync(SyncOptions{})
			f.want(firstModels())
			if !strings.Contains(f.read("claude/settings.json"), "sonnet") || !strings.Contains(f.read("codex/config.toml"), "gpt-6") {
				t.Error("model not restored")
			}
		})
	}
}

func TestUnreadableModelFileIsUnknown(t *testing.T) {
	f := newModels(t)
	f.sync(SyncOptions{})
	f.write("claude/settings.json", "{ broken")
	f.write("agy/settings.json", `{"model": {"id": 1}}`)
	f.set("claude", ModelDef{"haiku", ""})
	rep := f.pass(SyncOptions{})
	if len(rep.Errs) == 0 || !strings.Contains(text(rep), "left as yours") {
		t.Errorf("errs %v\n%s", rep.Errs, text(rep))
	}
	if f.read("claude/settings.json") != "{ broken" || f.read("agy/settings.json") != `{"model": {"id": 1}}` {
		t.Error("an unreadable file was written")
	}
	want := firstModels()
	want["claude"] = ModelDef{Model: "haiku"}
	f.want(want)
}

func TestOneWayPullsNoModel(t *testing.T) {
	f := newModels(t)
	f.sync(SyncOptions{OneWay: true})
	f.want(Models{})
	f.set("claude", ModelDef{Model: "opus"})
	f.sync(SyncOptions{OneWay: true})
	f.edit("claude/settings.json", "opus", "haiku")
	f.edit("codex/config.toml", "gpt-6", "gpt-5")
	f.sync(SyncOptions{OneWay: true})
	f.want(Models{"claude": {Model: "opus"}})
	if got := f.read("claude/settings.json"); !strings.Contains(got, "opus") || !strings.Contains(got, "effortLevel") {
		t.Errorf("settings.json:\n%s", got)
	}
	if !strings.Contains(f.read("codex/config.toml"), "gpt-5") {
		t.Error("a model the store does not name was written")
	}
	f.set("claude", ModelDef{})
	f.sync(SyncOptions{OneWay: true})
	if strings.Contains(f.read("claude/settings.json"), "opus") {
		t.Error("a model removed from the store stayed")
	}
}

func TestProfileModelAgreesWithSettingsParity(t *testing.T) {
	f := newModels(t)
	f.homes = []ProfileHome{{CLI: "claude", Name: "work", Home: f.dir("work")}, {CLI: "codex", Name: "work", Home: f.dir("cwork")}}
	f.sync(SyncOptions{})
	if got := f.store()["claude@work"]; got != (ModelDef{"sonnet", "high"}) {
		t.Errorf("a new profile = %v, want the default home's", got)
	}
	f.set("claude@work", ModelDef{"opus", "low"})
	f.set("codex@work", ModelDef{"gpt-7", ""})
	f.sync(SyncOptions{})
	if !strings.Contains(f.read("work/settings.json"), "opus") || !strings.Contains(f.read("cwork/config.toml"), "gpt-7") ||
		!strings.Contains(f.read("claude/settings.json"), "sonnet") {
		t.Error("the profile's model went to the wrong home")
	}
	// Unset falls back to the default home's, also when that changes in the same pass.
	f.set("claude@work", ModelDef{})
	f.set("claude", ModelDef{"haiku", "high"})
	f.sync(SyncOptions{})
	if got := f.store()["claude@work"]; got != (ModelDef{"haiku", "high"}) {
		t.Errorf("an unset profile = %v, want the default home's", got)
	}
}

func TestDefaultHomeWithoutSettingsStillSeedsAProfile(t *testing.T) {
	f := newModels(t)
	f.homes = []ProfileHome{{CLI: "claude", Name: "work", Home: f.dir("work")}}
	_ = os.Remove(f.dir("claude/settings.json"))
	f.set("claude", ModelDef{"opus", ""})
	f.sync(SyncOptions{})
	if got := f.store()["claude@work"].Model; got != "opus" {
		t.Errorf("profile = %q", got)
	}
}

func TestRenamedProfileKeepsItsModel(t *testing.T) {
	f := newModels(t)
	f.homes = []ProfileHome{{CLI: "claude", Name: "work", Home: f.dir("work")}}
	f.write("work/settings.json", `{"model": "opus"}`)
	f.sync(SyncOptions{})
	f.set("claude@work", ModelDef{"haiku", "high"})
	f.homes[0].Name = "job"
	f.sync(SyncOptions{})
	want := firstModels()
	want["claude@job"] = ModelDef{"haiku", "high"}
	f.want(want)
	if !strings.Contains(f.read("work/settings.json"), "haiku") {
		t.Error("the pending change was lost")
	}
}

func TestProfileSharingASettingsFileFollowsIt(t *testing.T) {
	f := newModels(t)
	f.homes = []ProfileHome{{CLI: "claude", Name: "work", Home: f.dir("work")}}
	_ = os.MkdirAll(f.dir("work"), 0o755)
	if err := os.Symlink(f.dir("claude/settings.json"), f.dir("work/settings.json")); err != nil {
		t.Fatal(err)
	}
	f.sync(SyncOptions{})
	f.set("claude@work", ModelDef{Model: "opus"})
	f.sync(SyncOptions{})
	if !strings.Contains(f.read("claude/settings.json"), "sonnet") {
		t.Error("two entries fought over one file")
	}
}

func TestMissingModelsFileIsUnknown(t *testing.T) {
	f := newModels(t)
	f.sync(SyncOptions{})
	if err := os.Remove(f.l.ModelsFile()); err != nil {
		t.Fatal(err)
	}
	before := snapshotTree(t, f.root)
	rep := f.pass(SyncOptions{})
	if len(rep.Errs) != 1 || !strings.Contains(rep.Errs[0].Error(), "models.toml") {
		t.Errorf("errs = %v", rep.Errs)
	}
	if after := snapshotTree(t, f.root); !equalTrees(before, after) {
		t.Errorf("CLI files changed:\n%s", diffTrees(before, after))
	}
	if _, err := os.Stat(f.l.ModelsFile()); err == nil {
		t.Error("a missing source was recreated")
	}
	var gone SourceProblem
	if err := f.l.EditModels(context.Background(), f.reg.All(), func(Models) error { return nil }); !errors.As(err, &gone) {
		t.Errorf("edit of a missing source: %v", err)
	}
}

func TestBrokenModelsFileStopsOnlyModels(t *testing.T) {
	f := newModels(t)
	f.sync(SyncOptions{})
	writeFile(t, f.l.ModelsFile(), "[claude]\nmodle = \"x\"\n")
	writeHookPolicy(t, f.l, "[[rule]]\nmatch=[\"dd if=*\"]\ndecision=\"deny\"\nmessage=\"no\"\n")
	rep := f.pass(SyncOptions{})
	if len(rep.Errs) != 1 || !strings.Contains(rep.Errs[0].Error(), "modle") {
		t.Errorf("errs = %v", rep.Errs)
	}
	if got := f.read("claude/settings.json"); !strings.Contains(got, "hook exec") || !strings.Contains(got, "sonnet") {
		t.Errorf("the guard did not reach the CLI, or its model went:\n%s", got)
	}
}

func TestPerModelEffortIsNoted(t *testing.T) {
	f := newModels(t)
	f.edit("claude/settings.json", "{\n", "{\n  \"modelSettings\": {\"claude-sonnet-5-5\": {\"effortLevel\": \"xhigh\"}, \"claude-opus-5-5\": {\"effortLevel\": \"max\"}},\n")
	rep := f.sync(SyncOptions{})
	var got []string
	for _, n := range rep.Notes {
		if strings.Contains(n, "modelSettings") {
			got = append(got, n)
		}
	}
	if len(got) != 1 || !strings.Contains(got[0], "xhigh") || strings.Contains(got[0], "opus") {
		t.Errorf("notes = %v", got)
	}
}

// The CLI changing its own file while swrm writes it must not lose that change.
func TestModelWriteLeavesAConcurrentChange(t *testing.T) {
	f := newModels(t)
	f.sync(SyncOptions{})
	f.set("claude", ModelDef{"opus", "high"})
	done := false
	beforeVendorWrite = func(path string) {
		if !done && path == f.dir("claude/settings.json") {
			done = true
			f.edit("claude/settings.json", "sonnet", "haiku")
		}
	}
	defer func() { beforeVendorWrite = nil }()
	rep := f.pass(SyncOptions{})
	if !strings.Contains(f.read("claude/settings.json"), "haiku") || !strings.Contains(strings.Join(rep.Notes, "\n"), "next sync") {
		t.Errorf("the CLI's change was overwritten: %v", rep.Notes)
	}
}

func TestModelWriteBacksUpAndKeepsTheMode(t *testing.T) {
	f := newModels(t)
	f.sync(SyncOptions{})
	path := f.dir("codex/config.toml")
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	f.set("codex", ModelDef{"gpt-7", "low"})
	f.sync(SyncOptions{})
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v", st.Mode().Perm())
	}
	saved, _ := filepath.Glob(filepath.Join(f.l.BackupsDir(), "*", "config.toml"))
	if len(saved) != 1 {
		t.Fatalf("backups = %v", saved)
	}
	if data, _ := os.ReadFile(saved[0]); string(data) != codexTOML {
		t.Errorf("backup:\n%s", data)
	}
}

func TestParseModelsRefusesWhatItCannotCarry(t *testing.T) {
	f := newModels(t)
	for _, bad := range []string{
		"[claude]\nmodle = \"x\"\n",
		"model = \"x\"\n",
		"[nope]\nmodel = \"x\"\n",
		"[\"claude@\"]\nmodel = \"x\"\n",
		"[\"claude@standard\"]\nmodel = \"x\"\n",
		"[\"@work\"]\nmodel = \"x\"\n",
		"[\"opencode@work\"]\nmodel = \"x\"\n",
		"[opencode]\neffort = \"high\"\n",
		"[antigravity]\nmodel = \"x\"\neffort = \"high\"\n",
		"[claude]\nmodel = \"\"\n",
		"[claude]\nmodel = \"a\\nb\"\n",
		"[claude]\nmodel = 5\n",
		"[claude.sub]\nmodel = \"x\"\n",
	} {
		if m, err := ParseModels([]byte(bad), f.reg.All()); err == nil {
			t.Errorf("accepted %q as %v", bad, m)
		}
	}
	good := Models{"claude": {"opus", "high"}, "claude@work": {Model: "sonnet"}}
	data, err := good.encode()
	if err != nil {
		t.Fatal(err)
	}
	if got, err := ParseModels([]byte(data), f.reg.All()); err != nil || !reflect.DeepEqual(got, good) {
		t.Errorf("round trip = %v, %v", got, err)
	}
}

func TestSetTopLevelTOML(t *testing.T) {
	tests := []struct{ name, in, value, want string }{
		{"replace keeps the comment", "model = \"a\"   # why\n[t]\nmodel = \"b\"\n", "c", "model = \"c\"   # why\n[t]\nmodel = \"b\"\n"},
		{"literal", "x = 1\nmodel='a'\n", "c", "x = 1\nmodel=\"c\"\n"},
		{"quoted key", "\"model\" = \"a\"\n", "c", "\"model\" = \"c\"\n"},
		{"hash and quote in the value", `model = "a # \" b"` + "\n", "c", "model = \"c\"\n"},
		{"crlf", "a = 1\r\nmodel = \"a\" # x\r\n[t]\r\n", "c", "a = 1\r\nmodel = \"c\" # x\r\n[t]\r\n"},
		{"crlf add", "a = 1\r\n[t]\r\n", "c", "a = 1\r\nmodel = \"c\"\r\n[t]\r\n"},
		{"multi-line array above", "n = [\n  \"x\", # ]\n  \"model = 'z'\",\n]\nmodel = \"a\"\n", "c", "n = [\n  \"x\", # ]\n  \"model = 'z'\",\n]\nmodel = \"c\"\n"},
		{"multi-line strings above", "n = \"\"\"\nmodel = \"z\"\n[t]\n\"\"\"\"\nm = '''\n[u]'''\n[t]\n", "c", "n = \"\"\"\nmodel = \"z\"\n[t]\n\"\"\"\"\nm = '''\n[u]'''\nmodel = \"c\"\n[t]\n"},
		{"multi-line value", "model = \"\"\"a\"\"\"\nx = 1\n", "c", "model = \"c\"\nx = 1\n"},
		{"add to an empty file", "", "c", "model = \"c\"\n"},
		{"add before the first table", "[t]\nx = 1\n", "c", "model = \"c\"\n[t]\nx = 1\n"},
		{"add before a managed block", TOMLMarkers.Start + "\n[mcp_servers.a]\ncommand = \"x\"\n" + TOMLMarkers.End + "\n", "c", "model = \"c\"\n" + TOMLMarkers.Start + "\n[mcp_servers.a]\ncommand = \"x\"\n" + TOMLMarkers.End + "\n"},
		{"add without a final newline", "x = 1", "c", "x = 1\nmodel = \"c\"\n"},
		{"dotted keys are not it", "a.model = \"z\"\n", "c", "a.model = \"z\"\nmodel = \"c\"\n"},
		{"remove", "x = 1\nmodel = \"a\" # y\n[t]\n", "", "x = 1\n[t]\n"},
		{"remove what is not there", "x = 1\n", "", "x = 1\n"},
		{"unchanged", "model = 'a'\n", "a", "model = 'a'\n"},
		{"escaped", "", `a"\b`, "model = \"a\\\"\\\\b\"\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := setTopLevelTOML(tt.in, "model", tt.value)
			if err != nil || got != tt.want {
				t.Errorf("got %q, %v\nwant %q", got, err, tt.want)
			}
		})
	}
	for _, bad := range []string{"model = \"a\"\nmodel = \"b\"\n", "[t", "[model]\nx = 1\n"} {
		if got, err := setTopLevelTOML(bad, "model", "c"); err == nil {
			t.Errorf("%q was rewritten as %q", bad, got)
		}
	}
}

func FuzzSetTopLevelTOML(f *testing.F) {
	for _, s := range []string{codexTOML, "", "a = [\n1, # ]\n]\r\n[t]\n", "m = '''\n[x]'''''\n", "\"mod\\u0065l\" = 'x'\n", "x = {a = \"}\", b = [1]}\nmodel = \"\"\"\\\"\"\"\"\n", "\ufeffmodel=1979-05-27 07:32:00Z\n"} {
		f.Add(s, "gpt")
	}
	f.Fuzz(func(t *testing.T, text, value string) {
		if !plainValue(value) {
			return
		}
		out, err := setTopLevelTOML(text, "model", value)
		if err != nil {
			return
		}
		var before, after map[string]any
		if err := toml.Unmarshal([]byte(text), &before); err != nil {
			t.Fatalf("edited a file that does not parse: %q", text)
		}
		if err := toml.Unmarshal([]byte(out), &after); err != nil {
			t.Fatalf("%q became %q: %v", text, out, err)
		}
		if got, _ := after["model"].(string); got != value {
			t.Fatalf("model = %q, want %q in %q", got, value, out)
		}
		if again, err := setTopLevelTOML(out, "model", value); err != nil || again != out {
			t.Fatalf("not stable: %q → %q, %v", out, again, err)
		}
		if lines, _ := topLevelTOML(text); len(lines) > 0 && !strings.HasSuffix(out, text[lines[len(lines)-1].end:]) {
			t.Fatalf("the tables changed: %q → %q", text, out)
		}
	})
}
