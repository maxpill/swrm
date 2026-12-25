// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// seedRules puts a hand-written CLAUDE.md in the fixture home. That file is
// the rules primary: sync reads it into the store and pushes it to the other
// CLIs, so it is both the input and the thing that must come out unchanged.
func (h *Home) seedRules(primary string) {
	h.t.Helper()
	h.write(filepath.Join(".claude", "CLAUDE.md"), primary)
}

// codexRules is where a non-primary CLI's managed block lands.
func (h *Home) codexRules() string { return h.path(".codex", "AGENTS.md") }

const handWritten = `# My own instructions

- Never use bare pip.
- Always run the tests.
`

const codexOwn = "# Codex-only notes\n\n- this file is mine\n"

// Sync writes into files the user owns, so the backup must exist before the first byte is written.
func TestSyncBacksUpBeforeTouchingAnything(t *testing.T) {
	h := newHome(t)
	h.seedRules(handWritten)
	h.write(filepath.Join(".codex", "AGENTS.md"), codexOwn)

	h.mustRun("sync")

	backups := findFiles(t, h.path(".config", "swrm", "state", "backups"), "AGENTS.md")
	if len(backups) != 1 {
		t.Fatalf("got %d backups of AGENTS.md, want 1", len(backups))
	}
	if got := readFile(t, backups[0]); got != codexOwn {
		t.Errorf("backup is not the original file:\n%q", got)
	}
}

// The primary's file is the source of the rules, so sync must read it and
// leave it alone. Writing a managed block back into it would nest a copy of
// the rules inside the file they came from, once per sync.
func TestSyncTakesRulesFromThePrimaryAndDoesNotWriteToIt(t *testing.T) {
	h := newHome(t)
	h.seedRules(handWritten)

	h.mustRun("sync")

	primary := readFile(t, h.path(".claude", "CLAUDE.md"))
	if primary != handWritten {
		t.Errorf("the rules primary was modified:\n%s", primary)
	}
	canonical := readFile(t, h.path(".config", "swrm", "store", "rules", "global.md"))
	if !strings.Contains(canonical, "Never use bare pip") {
		t.Errorf("the primary's rules did not reach the store:\n%s", canonical)
	}
	if strings.Contains(canonical, "swrm:managed") {
		t.Errorf("a managed block was pulled into the store:\n%s", canonical)
	}
}

func TestSyncPushesRulesToTheOtherCLIs(t *testing.T) {
	h := newHome(t)
	h.seedRules(handWritten)
	h.write(filepath.Join(".codex", "AGENTS.md"), codexOwn)

	h.mustRun("sync")

	after := readFile(t, h.codexRules())
	if !strings.HasPrefix(after, codexOwn) {
		t.Errorf("hand-written content no longer leads the file:\n%s", after)
	}
	if !strings.Contains(after, "Never use bare pip") {
		t.Errorf("canonical rules not materialized:\n%s", after)
	}
	if !strings.Contains(after, "swrm:managed:start") {
		t.Errorf("no managed markers — swrm could not find its own block next time:\n%s", after)
	}
}

// A rules file that is a symlink to the primary is skipped: a managed block written through it would land in the primary.
func TestSyncSkipsRulesFilesThatAreThePrimary(t *testing.T) {
	h := newHome(t)
	h.seedRules(handWritten)
	if err := os.MkdirAll(h.path(".codex"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(h.path(".claude", "CLAUDE.md"), h.codexRules()); err != nil {
		t.Fatal(err)
	}

	h.mustRun("sync")
	h.mustRun("sync") // a second pass is where duplication would show

	after := readFile(t, h.path(".claude", "CLAUDE.md"))
	if after != handWritten {
		t.Errorf("writing through the symlink modified the primary:\n%s", after)
	}
	if strings.Contains(after, "swrm:managed") {
		t.Error("a managed block was written into the file it came from")
	}
}

// Running sync twice must change nothing. Without this, every run would
// churn the user's files and pile up backups.
func TestSyncIsIdempotent(t *testing.T) {
	h := newHome(t)
	h.seedRules(handWritten)
	h.write(filepath.Join(".codex", "AGENTS.md"), codexOwn)

	h.mustRun("sync")
	first := readFile(t, h.codexRules())
	backupsAfterFirst := len(findFiles(t, h.path(".config", "swrm", "state", "backups"), "AGENTS.md"))

	h.mustRun("sync")
	second := readFile(t, h.codexRules())
	backupsAfterSecond := len(findFiles(t, h.path(".config", "swrm", "state", "backups"), "AGENTS.md"))

	if first != second {
		t.Error("a second sync changed the file")
	}
	if backupsAfterSecond != backupsAfterFirst {
		t.Errorf("second sync took another backup (%d → %d)", backupsAfterFirst, backupsAfterSecond)
	}
}

// Editing the primary's rules must replace only the managed block downstream.
func TestSyncUpdatesOnlyTheManagedBlock(t *testing.T) {
	h := newHome(t)
	h.seedRules(handWritten)
	h.write(filepath.Join(".codex", "AGENTS.md"), codexOwn)
	h.mustRun("sync")

	h.seedRules(handWritten + "\n- Also use ruff.\n")
	h.mustRun("sync")

	after := readFile(t, h.codexRules())
	if !strings.HasPrefix(after, codexOwn) {
		t.Error("hand-written content damaged by the update")
	}
	if !strings.Contains(after, "ruff") {
		t.Errorf("managed block not updated:\n%s", after)
	}
	if strings.Count(after, "swrm:managed:start") != 1 {
		t.Errorf("managed block duplicated:\n%s", after)
	}
}

// A skill the user made by hand must never be replaced by a swrm symlink.
func TestSyncLeavesForeignSkillsAlone(t *testing.T) {
	h := newHome(t)
	h.seedSkill("shared-skill")
	h.seedSkill("swrm-only")
	// The user already has their own directory of the same name.
	h.write(filepath.Join(".claude", "skills", "shared-skill", "SKILL.md"), "# mine, hand written\n")

	out := h.mustRun("sync")
	if !strings.Contains(out, "skipped-foreign") {
		t.Errorf("sync did not report leaving the user's skill alone:\n%s", out)
	}

	mine := h.path(".claude", "skills", "shared-skill", "SKILL.md")
	if body := readFile(t, mine); !strings.Contains(body, "hand written") {
		t.Errorf("the user's own skill was overwritten: %q", body)
	}
	if isSymlink(t, h.path(".claude", "skills", "shared-skill")) {
		t.Error("the user's directory was replaced with a symlink")
	}
	// The one swrm owns is linked.
	if !isSymlink(t, h.path(".claude", "skills", "swrm-only")) {
		t.Error("swrm's own skill was not linked")
	}
}

// Two-way sync: what one CLI has and the store doesn't is adopted and
// reaches every other CLI in the same pass.
func TestSyncAdoptsForeignItemsIntoEveryCLI(t *testing.T) {
	h := newHome(t)
	h.write(filepath.Join(".claude", "skills", "their-skill", "SKILL.md"), "# theirs\nbody\n")
	h.write(filepath.Join(".cursor", "mcp.json"),
		`{"mcpServers":{"tavily":{"command":"npx","args":["-y","tavily-mcp"]}}}`)

	out := h.mustRun("sync")
	if !strings.Contains(out, "adopted") {
		t.Errorf("sync reported no adoption:\n%s", out)
	}
	storeSkill := h.path(".config", "swrm", "store", "skills", "their-skill")
	if body := readFile(t, filepath.Join(storeSkill, "SKILL.md")); !strings.Contains(body, "theirs") {
		t.Errorf("the skill was not copied into the store: %q", body)
	}
	if !isSymlink(t, h.path(".agents", "skills", "their-skill")) {
		t.Error("an adopted skill did not reach the other CLIs")
	}
	if body := readFile(t, h.path(".codex", "config.toml")); !strings.Contains(body, "tavily-mcp") {
		t.Errorf("an adopted server did not reach codex:\n%s", body)
	}
	if out := h.mustRun("sync"); !strings.Contains(out, "already in sync") {
		t.Errorf("second sync was not a no-op:\n%s", out)
	}
}

// With sync.one_way set, found items are reported and only --adopt takes them.
func TestOneWaySyncReportsForeignItemsAndAdoptsOnRequest(t *testing.T) {
	h := newHome(t)
	h.write(filepath.Join(".config", "swrm", "store", "manifest.toml"), "[sync]\none_way = true\n")
	h.write(filepath.Join(".claude", "skills", "their-skill", "SKILL.md"), "# theirs\nbody\n")

	out := h.mustRun("sync")
	for _, want := range []string{"their-skill", "--adopt"} {
		if !strings.Contains(out, want) {
			t.Errorf("sync did not report %q as adoptable:\n%s", want, out)
		}
	}
	storeSkill := h.path(".config", "swrm", "store", "skills", "their-skill")
	if fileExists(storeSkill) {
		t.Error("one-way sync adopted without being asked")
	}
	if out := h.mustRun("sync", "--adopt"); !strings.Contains(out, "adopted") {
		t.Errorf("--adopt reported nothing:\n%s", out)
	}
	if !fileExists(filepath.Join(storeSkill, "SKILL.md")) {
		t.Error("--adopt did not copy the skill into the store")
	}
}

// An MCP server edited in one CLI's own config file is pulled into the store
// and pushed to the rest, instead of being overwritten on the next sync.
func TestSyncPullsAnEditMadeInsideACLI(t *testing.T) {
	h := newHome(t)
	h.write(filepath.Join(".config", "swrm", "store", "mcp", "servers.toml"),
		"[servers.probe]\ncommand = \"probe\"\nargs = [\"one\"]\n")
	h.mustRun("sync")

	claude := h.path(".claude.json")
	body := readFile(t, claude)
	if !strings.Contains(body, `"one"`) {
		t.Fatalf("server not materialized into claude:\n%s", body)
	}
	h.write(".claude.json", strings.Replace(body, `"one"`, `"two"`, 1))

	out := h.mustRun("sync")
	if !strings.Contains(out, "edited ← claude") {
		t.Errorf("sync did not report the pull:\n%s", out)
	}
	if got := readFile(t, h.path(".codex", "config.toml")); !strings.Contains(got, `args = ["two"]`) {
		t.Errorf("codex did not get the edit:\n%s", got)
	}
	if got := readFile(t, claude); !strings.Contains(got, `"two"`) {
		t.Errorf("the edit was overwritten in claude:\n%s", got)
	}
}

// Codex moved user skills to ~/.agents/skills. swrm's old links in
// ~/.codex/skills must go, or Codex loads every skill twice; the user's own
// skill there is adopted, so it moves to the new dir with a backup kept.
func TestSyncMovesCodexSkillsOutOfTheLegacyDir(t *testing.T) {
	h := newHome(t)
	h.seedSkill("moved")
	h.mustRun("sync")
	legacy := h.path(".codex", "skills")
	if err := os.MkdirAll(legacy, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(h.path(".config", "swrm", "store", "skills", "moved"), filepath.Join(legacy, "moved")); err != nil {
		t.Fatal(err)
	}
	h.write(filepath.Join(".codex", "skills", "mine", "SKILL.md"), "# mine\n")

	h.mustRun("sync")
	if !isSymlink(t, h.path(".agents", "skills", "moved")) {
		t.Error("store skill not linked into ~/.agents/skills")
	}
	if _, err := os.Lstat(filepath.Join(legacy, "moved")); !os.IsNotExist(err) {
		t.Error("swrm's legacy link in ~/.codex/skills was left behind")
	}
	if !isSymlink(t, h.path(".agents", "skills", "mine")) {
		t.Error("the user's own legacy skill was not adopted into ~/.agents/skills")
	}
	if len(findFiles(t, h.path(".config", "swrm", "state", "backups"), "SKILL.md")) == 0 {
		t.Error("the user's own legacy skill was not backed up")
	}
}

// The on-launch switch is persisted, so the TUI and the CLI agree about it.
func TestSyncAutoTogglePersists(t *testing.T) {
	h := newHome(t)
	if out := h.mustRun("sync", "--auto=off"); !strings.Contains(out, "off") {
		t.Errorf("--auto=off said %q", out)
	}
	manifest := readFile(t, h.path(".config", "swrm", "store", "manifest.toml"))
	if !strings.Contains(manifest, "auto = false") {
		t.Errorf("manifest does not record the switch:\n%s", manifest)
	}
	if out := h.mustRun("sync", "--auto=on"); !strings.Contains(out, "on") {
		t.Errorf("--auto=on said %q", out)
	}
	_, errOut, code := h.run("sync", "--auto=maybe")
	if code == 0 {
		t.Error("--auto=maybe was accepted")
	}
	if !strings.Contains(errOut, "--auto=on") {
		t.Errorf("unhelpful error: %s", errOut)
	}
}

// --dry-run must not write anything at all.
func TestSyncDryRunWritesNothing(t *testing.T) {
	h := newHome(t)
	h.seedRules(handWritten)
	h.write(filepath.Join(".codex", "AGENTS.md"), codexOwn)
	h.seedSkill("some-skill")

	h.mustRun("sync", "--dry-run")

	if after := readFile(t, h.codexRules()); after != codexOwn {
		t.Errorf("--dry-run modified AGENTS.md:\n%s", after)
	}
	if fileExists(h.path(".config", "swrm", "store", "rules", "global.md")) {
		t.Error("--dry-run wrote canonical rules")
	}
	if fileExists(h.path(".claude", "skills", "some-skill")) {
		t.Error("--dry-run created a skill link")
	}
	// The store layout (including an empty backups dir) is created on init;
	// what matters is that no backup file was written, because that only
	// happens immediately before a real modification.
	if got := findFiles(t, h.path(".config", "swrm", "state", "backups"), "AGENTS.md"); len(got) != 0 {
		t.Errorf("--dry-run took a backup: %v", got)
	}
}

// Doctor's report must match what sync actually did.
func TestDoctorAgreesWithSync(t *testing.T) {
	h := newHome(t)
	h.seedSkill("linked-one")
	h.write(filepath.Join(".claude", "skills", "mine"), "")
	h.seedSkill("mine") // same name in the store, so it's a foreign collision

	h.mustRun("sync")
	out, _, _ := h.run("doctor")

	if !strings.Contains(out, "1 linked") {
		t.Errorf("doctor should report exactly one swrm-owned link:\n%s", out)
	}
	if !strings.Contains(out, "yours (left alone)") {
		t.Errorf("doctor should distinguish the user's own entries:\n%s", out)
	}
}

func findFiles(t *testing.T, root, name string) []string {
	t.Helper()
	var out []string
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if !d.IsDir() && d.Name() == name {
			out = append(out, p)
		}
		return nil
	})
	return out
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(data)
}

func isSymlink(t *testing.T, path string) bool {
	t.Helper()
	st, err := os.Lstat(path)
	if err != nil {
		return false
	}
	return st.Mode()&os.ModeSymlink != 0
}

// doctor --fix applies the sync it would otherwise tell you to run, and the
// re-run shows the repair. A missing CLI is reported but never installed.
func TestDoctorFixRepairsWhatSyncCanFix(t *testing.T) {
	h := newHome(t)
	// Before the first sync doctor offers it, and --fix does not run it.
	h.seedSkill("first-skill")
	out, _, _ := h.run("doctor", "--fix")
	if !strings.Contains(out, "not set up") || fileExists(h.path(".claude", "skills", "first-skill")) {
		t.Fatalf("--fix on a never-synced home:\n%s", out)
	}
	h.mustRun("sync")
	h.seedSkill("fixture-skill")
	// The skill exists in the store but was never linked — doctor warns and
	// names `swrm sync`.
	out, _, _ = h.run("doctor")
	if !strings.Contains(out, "not linked — run `swrm sync`") {
		t.Fatalf("expected an unlinked-skill warning:\n%s", out)
	}

	out, errOut, code := h.run("doctor", "--fix")
	if code != 0 {
		t.Fatalf("doctor --fix exited %d:\n%s\n%s", code, out, errOut)
	}
	if !strings.Contains(out, "fixed") {
		t.Errorf("--fix did not report what it repaired:\n%s", out)
	}
	if !fileExists(h.path(".claude", "skills", "fixture-skill")) {
		t.Error("--fix did not actually link the skill")
	}

	// And now everything it can fix is fixed.
	out, _, _ = h.run("doctor")
	if strings.Contains(out, "not linked") {
		t.Errorf("a second doctor still warns:\n%s", out)
	}
}

func TestDoctorFixWithNothingToFix(t *testing.T) {
	h := newHome(t)
	out, _, code := h.run("doctor", "--fix")
	if code != 0 {
		t.Fatalf("doctor --fix on a healthy home exited %d:\n%s", code, out)
	}
	if strings.Contains(out, "fixed") {
		t.Errorf("--fix claimed repairs on a healthy home:\n%s", out)
	}
}

// A store item another CLI has its own copy of comes back with the next sync,
// so removing it says where else it has to go.
func TestRemoveNamesTheCLIThatStillHoldsACopy(t *testing.T) {
	h := newHome(t)
	h.write(filepath.Join(".config", "swrm", "store", "agents", "rev.md"), "---\nname: rev\ndescription: r\n---\nstore\n")
	h.write(filepath.Join(".config", "swrm", "store", "agents", "solo.md"), "---\nname: solo\ndescription: s\n---\nstore\n")
	h.write(filepath.Join(".claude", "agents", "rev.md"), "---\nname: rev\ndescription: r\n---\nmine\n")

	if out := h.mustRun("agent", "remove", "rev", "-y"); !strings.Contains(out, "claude still holds its own copy of rev") {
		t.Errorf("no note about claude's copy:\n%s", out)
	}
	if out := h.mustRun("agent", "remove", "solo", "-y"); strings.Contains(out, "still holds") {
		t.Errorf("a note without a copy:\n%s", out)
	}
}

// The store's skills dir vanishing (an unmounted volume, a broken link) must
// not read as "the user deleted everything".
func TestAMissingStoreDirTakesNothingFromTheCLIs(t *testing.T) {
	h := newHome(t)
	h.write(filepath.Join(".config", "swrm", "store", "commands", "deploy.md"), "---\ndescription: d\n---\ngo\n")
	h.mustRun("sync")
	synced := h.path(".claude", "commands", "deploy.md")
	if !fileExists(synced) {
		t.Fatal("the command never reached claude")
	}
	dir := h.path(".config", "swrm", "store", "commands")
	if err := os.Rename(dir, dir+".away"); err != nil {
		t.Fatal(err)
	}
	_, stderr, code := h.run("sync")
	if code == 0 || !strings.Contains(stderr, "commands") {
		t.Errorf("sync without its source: exit %d, stderr %q", code, stderr)
	}
	if !fileExists(synced) {
		t.Error("claude lost the command")
	}
	if fileExists(dir) {
		t.Error("the missing dir was recreated empty")
	}
	if err := os.Rename(dir+".away", dir); err != nil {
		t.Fatal(err)
	}
	h.mustRun("sync")
}
