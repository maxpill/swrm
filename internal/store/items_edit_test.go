// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

const (
	quirkyAgent   = "---\n# mine\nname:   reader\ntools: Read, Grep\ndescription: 'Reads things'\nmodel: opus\n---\n\n\nRead it.\n\n"
	quirkyCommand = "---\nargument-hint:  [file]\ndescription: \"Runs things\"\nmodel: opus\n---\nRun it.\n"
)

// editFixture is the items fixture synced with one agent and one command
// whose store files are formatted the way a person would.
func editFixture(t *testing.T) *itemsFixture {
	t.Helper()
	f := newItemsFixture(t)
	writeFile(t, f.l.AgentPath("reader"), quirkyAgent)
	writeFile(t, f.l.CommandPath("run"), quirkyCommand)
	f.sync(SyncOptions{})
	return f
}

func (f *itemsFixture) agentFiles(name string) map[string]string {
	return map[string]string{
		"claude":      filepath.Join(f.claude, "agents", name+".md"),
		"codex":       filepath.Join(f.codex, "agents", name+".toml"),
		"opencode":    filepath.Join(f.oc, "agents", name+".md"),
		"antigravity": filepath.Join(f.ag, "agents", name, "agent.md"),
	}
}

func (f *itemsFixture) commandFiles(name string) map[string]string {
	return map[string]string{
		"claude":      filepath.Join(f.claude, "commands", name+".md"),
		"codex":       filepath.Join(f.agentsHome, name, "SKILL.md"),
		"opencode":    filepath.Join(f.oc, "commands", name+".md"),
		"antigravity": filepath.Join(f.ag, "skills", name, "SKILL.md"),
	}
}

func replaceIn(t *testing.T, path, old, repl string) string {
	t.Helper()
	data := read(t, path)
	if !strings.Contains(data, old) {
		t.Fatalf("%s has no %q:\n%s", path, old, data)
	}
	out := strings.Replace(data, old, repl, 1)
	writeFile(t, path, out)
	return out
}

func notesWith(rep SyncReport, name string) []string {
	return slices.DeleteFunc(slices.Clone(rep.Notes), func(n string) bool { return !strings.Contains(n, " "+name+" ") })
}

func TestItemEditReachesTheStoreAndEveryCLI(t *testing.T) {
	const both = "codex, antigravity" // one rendered skill serves both
	cases := []struct {
		name, kind, cli, old, repl string
		from                       string // cli unless set
		want                       string // the whole store file
		others                     string // what the other CLIs then hold
	}{
		{"claude body", "agent", "claude", "Read it.", "Read all of it.", "", strings.Replace(quirkyAgent, "Read it.", "Read all of it.", 1), "Read all of it."},
		{"claude tools", "agent", "claude", "Read, Grep", "Read", "", strings.Replace(quirkyAgent, "Read, Grep", "Read", 1), "Read it."},
		{"codex body", "agent", "codex", "Read it.", "Read all of it.\\n\\nThen stop.", "", strings.Replace(quirkyAgent, "Read it.", "Read all of it.\n\nThen stop.", 1), "Then stop."},
		{"codex description", "agent", "codex", "Reads things", "Reads more", "", strings.Replace(quirkyAgent, "'Reads things'", "Reads more", 1), "Reads more"},
		{"opencode description", "agent", "opencode", "Reads things", "'yes'", "", strings.Replace(quirkyAgent, "'Reads things'", `"yes"`, 1), "yes"},
		{"opencode body", "agent", "opencode", "Read it.", "Read all of it.", "", strings.Replace(quirkyAgent, "Read it.", "Read all of it.", 1), "Read all of it."},
		{"agy both", "agent", "antigravity", "Reads things\nsubagent: true\n---\n\nRead it.", "Reads more\nsubagent: true\n---\n\nRead all of it.", "",
			strings.NewReplacer("'Reads things'", "Reads more", "Read it.", "Read all of it.").Replace(quirkyAgent), "Reads more"},
		{"text after the marker", "agent", "opencode", "sync -->\n", "sync -->\nOne more line.\n", "", strings.Replace(quirkyAgent, "Read it.", "Read it.\n\nOne more line.", 1), "One more line."},
		{"claude command", "command", "claude", "[file]", "[path]", "", strings.Replace(quirkyCommand, "[file]", "[path]", 1), "Run it."},
		{"opencode command body", "command", "opencode", "Run it.", "Run it twice.", "", strings.Replace(quirkyCommand, "Run it.", "Run it twice.", 1), "Run it twice."},
		{"opencode command agent", "command", "opencode", "Runs things\n", "Runs things\nagent: build\n", "", strings.Replace(quirkyCommand, "opus\n", "opus\nagent: build\n", 1), "Run it."},
		{"codex command skill", "command", "codex", "Run it.", "Run it twice.", both, strings.Replace(quirkyCommand, "Run it.", "Run it twice.", 1), "Run it twice."},
		{"agy command skill", "command", "antigravity", "Runs things", "Runs more", both, strings.Replace(quirkyCommand, `"Runs things"`, "Runs more", 1), "Runs more"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := editFixture(t)
			files, store, name := f.agentFiles("reader"), f.l.AgentPath("reader"), "reader"
			if tc.kind == "command" {
				files, store, name = f.commandFiles("run"), f.l.CommandPath("run"), "run"
			}
			replaceIn(t, files[tc.cli], tc.old, tc.repl)
			from := tc.from
			if from == "" {
				from = tc.cli
			}
			dry := f.sync(SyncOptions{DryRun: true})
			if !slices.ContainsFunc(dry.Diffs, func(d SyncDiff) bool { return d.CLI == "store" && d.Kind == tc.kind && strings.Contains(d.Text, "\n+") }) {
				t.Errorf("no store diff in the dry run: %+v", dry.Diffs)
			}
			rep := f.dryThenReal()
			if !hasLine(rep.Lines, "store", tc.kind, name, "edited ← "+from) {
				t.Errorf("no edit line:\n%s", strings.Join(rep.Lines, "\n"))
			}
			if got := read(t, store); got != tc.want {
				t.Errorf("store = %q\nwant    %q", got, tc.want)
			}
			for cli, path := range files {
				if got := read(t, path); !strings.Contains(got, strings.ReplaceAll(tc.others, "\n", "\\n")) || !isManaged(got) {
					t.Errorf("%s did not get %q:\n%s", cli, tc.others, got)
				}
			}
			if !backedUp(t, f.l, filepath.Base(store)) {
				t.Error("the store file was not backed up")
			}
			if hasNote(rep, "edited by hand") {
				t.Errorf("notes:\n%s", strings.Join(rep.Notes, "\n"))
			}
		})
	}
}

func TestItemEditTheStoreCannotHoldStaysWhole(t *testing.T) {
	cases := map[string]struct{ kind, cli, old, repl string }{
		"codex model":              {"agent", "codex", "Read it.\\n\"\n", "Changed.\\n\"\nmodel = \"gpt-x\"\n"},
		"codex sandbox":            {"agent", "codex", "Read it.\\n\"\n", "Read it.\\n\"\nsandbox_mode = \"read-only\"\n"},
		"opencode permission":      {"agent", "opencode", "mode: subagent\n", "mode: subagent\npermission:\n  edit: deny\n"},
		"opencode mode":            {"agent", "opencode", "mode: subagent\n", "mode: primary\n"},
		"agy tools":                {"agent", "antigravity", "subagent: true\n", "subagent: true\ntools:\n  - view_file\n"},
		"broken toml":              {"agent", "codex", "description = \"", "description = "},
		"claude broken header":     {"agent", "claude", "model: opus\n---\n", "model: opus\n"},
		"emptied body":             {"agent", "opencode", "Read it.\n", ""},
		"opencode hides the alias": {"command", "opencode", "Runs things\n", "Runs things\nmodel: openai/gpt-x\n"},
		"skill runs by itself":     {"command", "codex", "disable-model-invocation: true\n", ""},
		"opencode temperature":     {"command", "opencode", "Runs things\n", "Runs more\ntemperature: 0.1\n"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := editFixture(t)
			files, store, item := f.agentFiles("reader"), f.l.AgentPath("reader"), "reader"
			if tc.kind == "command" {
				files, store, item = f.commandFiles("run"), f.l.CommandPath("run"), "run"
			}
			before := read(t, store)
			edited := replaceIn(t, files[tc.cli], tc.old, tc.repl)
			for range 2 {
				rep := f.sync(SyncOptions{})
				if len(rep.Lines) != 0 || read(t, store) != before || read(t, files[tc.cli]) != edited {
					t.Fatalf("pulled in part:\n%s\n%s\n%s", strings.Join(rep.Lines, "\n"), read(t, store), read(t, files[tc.cli]))
				}
				if got := notesWith(rep, item); len(got) != 1 || !strings.Contains(got[0], "edited by hand") {
					t.Errorf("notes = %q", got)
				}
			}
		})
	}
}

func TestItemEditConflictsKeepTheStoreAndTheFiles(t *testing.T) {
	t.Run("store moved", func(t *testing.T) {
		f := editFixture(t)
		files := f.agentFiles("reader")
		edited := replaceIn(t, files["codex"], "Read it.", "Codex text.")
		replaceIn(t, f.l.AgentPath("reader"), "Read it.", "Store text.")
		rep := f.dryThenReal()
		if got := notesWith(rep, "reader"); len(got) != 1 || !strings.Contains(got[0], "changed in the store and in codex") {
			t.Errorf("notes = %q", got)
		}
		if read(t, files["codex"]) != edited || !strings.Contains(read(t, files["claude"]), "Store text.") || !strings.Contains(read(t, f.l.AgentPath("reader")), "Store text.") {
			t.Error("the store did not win, or the edited file was touched")
		}
		f.sync(SyncOptions{Reconcile: true})
		if !strings.Contains(read(t, files["codex"]), "Store text.") || !backedUp(t, f.l, "reader.toml") {
			t.Error("--reconcile did not hand the file back")
		}
	})
	t.Run("two different", func(t *testing.T) {
		f := editFixture(t)
		files, store := f.commandFiles("run"), read(t, f.l.CommandPath("run"))
		a := replaceIn(t, files["opencode"], "Run it.", "OpenCode text.")
		b := replaceIn(t, files["codex"], "Run it.", "Codex text.")
		for range 2 {
			rep := f.dryThenReal()
			if got := notesWith(rep, "run"); len(got) != 1 || !strings.Contains(got[0], "edited differently in codex, antigravity, opencode") {
				t.Errorf("notes = %q", got)
			}
			if read(t, files["opencode"]) != a || read(t, files["codex"]) != b || read(t, f.l.CommandPath("run")) != store || len(rep.Lines) != 0 {
				t.Errorf("something moved:\n%s", strings.Join(rep.Lines, "\n"))
			}
		}
	})
	t.Run("two alike", func(t *testing.T) {
		f := editFixture(t)
		files := f.agentFiles("reader")
		replaceIn(t, files["claude"], "'Reads things'", "'Reads more'")
		replaceIn(t, files["codex"], "Reads things", "Reads more")
		rep := f.dryThenReal()
		if !hasLine(rep.Lines, "reader", "edited ← claude, codex") || len(notesWith(rep, "reader")) != 0 {
			t.Errorf("lines\n%s\nnotes\n%s", strings.Join(rep.Lines, "\n"), strings.Join(rep.Notes, "\n"))
		}
	})
	t.Run("same edit in the store", func(t *testing.T) {
		f := editFixture(t)
		files := f.agentFiles("reader")
		replaceIn(t, files["codex"], "Read it.", "Same text.")
		replaceIn(t, f.l.AgentPath("reader"), "Read it.", "Same text.")
		if rep := f.dryThenReal(); len(notesWith(rep, "reader")) != 0 {
			t.Errorf("notes:\n%s", strings.Join(rep.Notes, "\n"))
		}
	})
}

func TestItemEditBeatsADeletion(t *testing.T) {
	for _, edit := range []string{"Run it twice.", "temperature"} {
		f := editFixture(t)
		files := f.commandFiles("run")
		if edit == "temperature" {
			replaceIn(t, files["opencode"], "Runs things\n", "Runs things\ntemperature: 0.1\n")
		} else {
			replaceIn(t, files["opencode"], "Run it.", edit)
		}
		if err := os.Remove(files["claude"]); err != nil {
			t.Fatal(err)
		}
		rep := f.dryThenReal()
		if !hasNote(rep, "deleted in claude but edited in opencode — kept the edit") {
			t.Errorf("notes:\n%s", strings.Join(rep.Notes, "\n"))
		}
		if !exists(f.l.CommandPath("run")) || !exists(files["claude"]) {
			t.Error("the deletion won")
		}
		if edit != "temperature" && !strings.Contains(read(t, files["claude"]), edit) {
			t.Errorf("claude = %q", read(t, files["claude"]))
		}
	}
}

func TestEditedCommandSkillLosesToTheStoreWithABackup(t *testing.T) {
	for _, oneWay := range []bool{false, true} {
		f := editFixture(t)
		files := f.commandFiles("run")
		replaceIn(t, files["codex"], "Run it.", "Codex text.")
		replaceIn(t, f.l.CommandPath("run"), "Run it.", "Store text.")
		rep := f.sync(SyncOptions{OneWay: oneWay})
		if got := notesWith(rep, "run"); len(got) != 1 || !strings.Contains(got[0], "backup") {
			t.Errorf("notes = %q", got)
		}
		if got := read(t, files["antigravity"]); !strings.Contains(got, "Store text.") {
			t.Errorf("render = %q", got)
		}
		backups, _ := filepath.Glob(filepath.Join(f.l.BackupsDir(), "*", "run", "SKILL.md"))
		if !slices.ContainsFunc(backups, func(p string) bool { return strings.Contains(read(t, p), "Codex text.") }) {
			t.Errorf("the edit was not backed up: %v", backups)
		}
		if rep := f.sync(SyncOptions{OneWay: oneWay}); rep.Changed() || len(notesWith(rep, "run")) != 0 {
			t.Errorf("not settled: %q %q", rep.Lines, rep.Notes)
		}
	}
}

func TestRemovedCommandBacksUpItsEditedSkill(t *testing.T) {
	f := editFixture(t)
	replaceIn(t, f.commandFiles("run")["codex"], "Run it.", "Codex text.")
	if err := os.Remove(f.l.CommandPath("run")); err != nil {
		t.Fatal(err)
	}
	f.sync(SyncOptions{})
	backups, _ := filepath.Glob(filepath.Join(f.l.BackupsDir(), "*", "run", "SKILL.md"))
	if len(backups) != 1 || !strings.Contains(read(t, backups[0]), "Codex text.") {
		t.Errorf("the edit was not backed up: %v", backups)
	}
}

func TestItemEditsThatAreNeverPulled(t *testing.T) {
	t.Run("one way", func(t *testing.T) {
		f := editFixture(t)
		files := f.agentFiles("reader")
		edited := replaceIn(t, files["codex"], "Read it.", "Codex text.")
		f.sync(SyncOptions{OneWay: true})
		if read(t, f.l.AgentPath("reader")) != quirkyAgent || read(t, files["codex"]) != edited {
			t.Error("a one-way sync pulled an edit or lost it")
		}
	})
	t.Run("disabled there", func(t *testing.T) {
		f := editFixture(t)
		replaceIn(t, f.agentFiles("reader")["codex"], "Read it.", "Codex text.")
		setDisabled(t, f.l, func(m *Manifest) { m.Agents.Disabled = []string{"codex:reader"} })
		f.sync(SyncOptions{})
		if read(t, f.l.AgentPath("reader")) != quirkyAgent {
			t.Error("pulled from a CLI where the agent is switched off")
		}
	})
	t.Run("plugin", func(t *testing.T) {
		f := editFixture(t)
		agent := replaceIn(t, f.agentFiles("pagent")["codex"], "Agent body", "Mine")
		skill := replaceIn(t, f.commandFiles("pcmd")["codex"], "Run ", "Skip ")
		for range 2 {
			rep := f.sync(SyncOptions{})
			for _, n := range []string{"pagent", "pcmd"} {
				if got := notesWith(rep, n); len(got) != 1 || !strings.Contains(got[0], "edited by hand") {
					t.Errorf("%s notes = %q", n, got)
				}
			}
		}
		if read(t, f.agentFiles("pagent")["codex"]) != agent || read(t, f.commandFiles("pcmd")["codex"]) != skill || exists(f.l.AgentPath("pagent")) || exists(f.l.CommandPath("pcmd")) {
			t.Error("a plugin item was pulled or overwritten")
		}
	})
	t.Run("marker deleted", func(t *testing.T) {
		f := editFixture(t)
		path := f.agentFiles("reader")["opencode"]
		mine := strings.Replace(stripMarker(read(t, path)), "Read it.", "Mine now.", 1)
		writeFile(t, path, mine)
		for range 2 {
			f.sync(SyncOptions{})
		}
		if read(t, path) != mine || read(t, f.l.AgentPath("reader")) != quirkyAgent {
			t.Error("a file the user took over was pulled or overwritten")
		}
	})
	t.Run("render format changed", func(t *testing.T) {
		f := editFixture(t)
		path := f.agentFiles("reader")["opencode"]
		old := strings.Replace(read(t, path), "mode: subagent\n", "mode: subagent\nhidden: false\n", 1)
		writeFile(t, path, old)
		setFingerprint(t, f.l, "opencode", "agents", filepath.Dir(path), "reader", old)
		rep := f.dryThenReal()
		if !hasLine(rep.Lines, "opencode", "reader", "updated") || hasLine(rep.Lines, "edited") || read(t, f.l.AgentPath("reader")) != quirkyAgent {
			t.Errorf("an untouched file of an older swrm read as an edit:\n%s", strings.Join(rep.Lines, "\n"))
		}
	})
}

func setFingerprint(t *testing.T, l Layout, cli, kind, dir, name, content string) {
	t.Helper()
	lock, err := LoadLock(l.LockPath())
	if err != nil {
		t.Fatal(err)
	}
	base := lock.Baseline(cli, kind, dir)
	it := base[name]
	it.Fingerprint = HashPayload(content)
	base[name] = it
	if err := lock.Save(l.LockPath()); err != nil {
		t.Fatal(err)
	}
}

func TestKilledSyncKeepsTheItemEdit(t *testing.T) {
	for _, tc := range []struct{ kind, victim string }{{"agent", "claude"}, {"agent", "codex"}, {"agent", "opencode"}, {"command", "codex"}, {"command", "opencode"}} {
		f := editFixture(t)
		files, store := f.agentFiles("reader"), f.l.AgentPath("reader")
		if tc.kind == "command" {
			files, store = f.commandFiles("run"), f.l.CommandPath("run")
		}
		replaceIn(t, files["codex"], " it.", " it twice.")
		victim := files[tc.victim]
		if tc.kind == "command" && tc.victim == "codex" {
			victim = filepath.Join(f.l.commandSkillDir("run"), "SKILL.md")
		}
		func() {
			afterItemWrite = func(path string) {
				if path == victim {
					panic("killed")
				}
			}
			defer func() { afterItemWrite = nil; _ = recover() }()
			_, _ = f.l.Sync(context.Background(), SyncOptions{Registry: f.reg})
		}()
		rep := f.dryThenReal()
		if len(notesWith(rep, "reader"))+len(notesWith(rep, "run")) != 0 {
			t.Errorf("%v notes:\n%s", tc, strings.Join(rep.Notes, "\n"))
		}
		if !strings.Contains(read(t, store), " it twice.") {
			t.Errorf("%v: the edit is gone from the store", tc)
		}
		for cli, path := range files {
			if !strings.Contains(read(t, path), " it twice.") {
				t.Errorf("%v: %s = %q", tc, cli, read(t, path))
			}
		}
	}
}

func TestItemEditSurvivesAStoreThatCannotBeWritten(t *testing.T) {
	f := editFixture(t)
	files := f.agentFiles("reader")
	edited := replaceIn(t, files["codex"], "Read it.", "Codex text.")
	if err := os.Chmod(f.l.AgentsDir(), 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(f.l.AgentsDir(), 0o755) })
	rep, err := f.l.Sync(context.Background(), SyncOptions{Registry: f.reg})
	if err != nil || len(rep.Errs) == 0 || hasLine(rep.Lines, "edited") {
		t.Fatalf("want an error and no edit line: %v\n%s", err, strings.Join(rep.Lines, "\n"))
	}
	if read(t, files["codex"]) != edited {
		t.Fatal("the edit was overwritten")
	}
	if err := os.Chmod(f.l.AgentsDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if rep := f.dryThenReal(); !hasLine(rep.Lines, "reader", "edited ← codex") {
		t.Errorf("not pulled later:\n%s", strings.Join(rep.Lines, "\n"))
	}
}

func TestItemEditReachesTheCLIsThatCanBeWritten(t *testing.T) {
	f := editFixture(t)
	files := f.agentFiles("reader")
	replaceIn(t, files["codex"], "Read it.", "Codex text.")
	if err := os.Chmod(filepath.Dir(files["opencode"]), 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Dir(files["opencode"]), 0o755) })
	rep, err := f.l.Sync(context.Background(), SyncOptions{Registry: f.reg})
	if err != nil || len(rep.Errs) == 0 || !strings.Contains(read(t, files["claude"]), "Codex text.") {
		t.Fatalf("%v %v", err, rep.Errs)
	}
	if err := os.Chmod(filepath.Dir(files["opencode"]), 0o755); err != nil {
		t.Fatal(err)
	}
	f.dryThenReal()
	if !strings.Contains(read(t, files["opencode"]), "Codex text.") {
		t.Error("the blocked CLI never got the edit")
	}
}

func TestItemEditInASharedDir(t *testing.T) {
	f := newItemsFixture(t)
	symlink(t, filepath.Join(f.claude, "agents"), filepath.Join(f.oc, "agents"))
	writeFile(t, f.l.AgentPath("reader"), quirkyAgent)
	f.sync(SyncOptions{})
	replaceIn(t, f.agentFiles("reader")["opencode"], "Read it.", "Shared text.")
	rep := f.dryThenReal()
	if !hasLine(rep.Lines, "reader", "edited ← claude, opencode") || !strings.Contains(read(t, f.agentFiles("reader")["codex"]), "Shared text.") {
		t.Errorf("lines:\n%s", strings.Join(rep.Lines, "\n"))
	}
}

type agentHomeStub struct{ syncStub }

func (h agentHomeStub) ForHome(home string) adapter.Adapter {
	return syncStub{id: h.id, t: agentHome(home)}
}

func agentHome(home string) adapter.ConfigTargets {
	return adapter.ConfigTargets{RulesFile: filepath.Join(home, "CLAUDE.md"), Agents: adapter.AgentsSpec{Dir: filepath.Join(home, "agents"), Format: adapter.AgentsClaudeMD}}
}

func TestItemEditInAProfileHome(t *testing.T) {
	syncEnv(t)
	l, root := testLayout(t), t.TempDir()
	reg := syncRegistry(t, agentHomeStub{syncStub{id: "claude", t: agentHome(filepath.Join(root, "main"))}})
	opts := SyncOptions{Homes: func() ([]ProfileHome, error) {
		return []ProfileHome{{CLI: "claude", Name: "work", Home: filepath.Join(root, "work")}}, nil
	}}
	writeFile(t, l.AgentPath("reader"), quirkyAgent)
	if err := os.MkdirAll(filepath.Join(root, "work"), 0o755); err != nil {
		t.Fatal(err)
	}
	syncWith(t, l, reg, opts)
	mainFile, work := filepath.Join(root, "main", "agents", "reader.md"), filepath.Join(root, "work", "agents", "reader.md")
	replaceIn(t, work, "Read it.", "Work text.")
	rep := syncWith(t, l, reg, opts)
	if !hasLine(rep.Lines, "reader", "edited ← claude@work") || !strings.Contains(read(t, mainFile), "Work text.") {
		t.Errorf("lines:\n%s", strings.Join(rep.Lines, "\n"))
	}
	if rep := syncWith(t, l, reg, opts); rep.Changed() {
		t.Errorf("second sync changed:\n%s", strings.Join(rep.Lines, "\n"))
	}

	a, b := replaceIn(t, mainFile, "Read, Grep", "Read"), replaceIn(t, work, "Read, Grep", "Grep")
	rep = syncWith(t, l, reg, opts)
	if !hasNote(rep, "edited differently in claude, claude@work") || read(t, mainFile) != a || read(t, work) != b {
		t.Errorf("notes:\n%s", strings.Join(rep.Notes, "\n"))
	}
}

// A CLI that only runs commands as skills still shows a store edit as a change.
func TestStoreEditOfACommandSkillIsReported(t *testing.T) {
	syncEnv(t)
	l, root := testLayout(t), t.TempDir()
	reg := syncRegistry(t, syncStub{id: "codex", t: adapter.ConfigTargets{SkillsDir: filepath.Join(root, "skills"), Commands: adapter.CommandsSpec{Format: adapter.CommandsAsSkills}}})
	writeFile(t, l.CommandPath("run"), quirkyCommand)
	syncWith(t, l, reg, SyncOptions{})
	replaceIn(t, l.CommandPath("run"), "Run it.", "Store text.")
	for _, dry := range []bool{true, false} {
		if rep := syncWith(t, l, reg, SyncOptions{DryRun: dry}); !hasLine(rep.Lines, "codex", "run", "updated") {
			t.Errorf("dry=%v lines:\n%s", dry, strings.Join(rep.Lines, "\n"))
		}
	}
	if rep := syncWith(t, l, reg, SyncOptions{}); rep.Changed() {
		t.Errorf("second sync changed:\n%s", strings.Join(rep.Lines, "\n"))
	}
}

func TestCommentEditedInClaudeReachesTheStore(t *testing.T) {
	f := editFixture(t)
	replaceIn(t, f.agentFiles("reader")["claude"], "# mine", "# ours")
	if rep := f.dryThenReal(); !hasLine(rep.Lines, "reader", "edited ← claude") || !strings.Contains(read(t, f.l.AgentPath("reader")), "# ours") {
		t.Errorf("lines:\n%s", strings.Join(rep.Lines, "\n"))
	}
}

func TestReformattedItemIsRewrittenWithABackup(t *testing.T) {
	f := editFixture(t)
	path := f.agentFiles("reader")["opencode"]
	replaceIn(t, path, "mode: subagent\n", "# my comment\nmode: subagent\n")
	rep := f.dryThenReal()
	if hasLine(rep.Lines, "edited") || !hasLine(rep.Lines, "opencode", "reader", "updated") || !backedUp(t, f.l, "reader.md") {
		t.Errorf("lines:\n%s", strings.Join(rep.Lines, "\n"))
	}
}
