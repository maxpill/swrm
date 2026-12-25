// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package e2e

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// seedConfig fills the fixture's store with the kinds of file a real one has,
// including a value that must never leave the machine.
func (h *Home) seedConfig(secret string) {
	h.t.Helper()
	h.write(".config/swrm/store/manifest.toml", "version = 1\n")
	h.write(".config/swrm/store/rules/global.md", "# rules\nbe brief\n")
	h.write(".config/swrm/store/skills/demo/SKILL.md", "---\nname: demo\n---\nbody\n")
	h.write(".config/swrm/accounts.toml",
		"[[profile]]\ncli = \"claude\"\nname = \"work\"\ntoken = \""+secret+"\"\n")
}

func TestConfigExportRedactsByDefault(t *testing.T) {
	h := newHome(t)
	secret := "sk-ant-api03-" + strings.Repeat("Z", 24)
	h.seedConfig(secret)

	out := h.mustRun("config", "export", "-o", "-", "--yes")
	if strings.Contains(out, secret) {
		t.Fatal("a default export leaked a real credential")
	}
	if !strings.Contains(out, "REDACTED[") {
		t.Fatalf("no redaction placeholder in the bundle:\n%s", out)
	}

	var bundle struct {
		SwrmBundle int  `json:"swrm_bundle"`
		Redacted   bool `json:"redacted"`
		Files      []struct {
			Path string `json:"path"`
		} `json:"files"`
	}
	if err := json.Unmarshal([]byte(out), &bundle); err != nil {
		t.Fatalf("export is not valid JSON: %v", err)
	}
	if bundle.SwrmBundle != 1 || !bundle.Redacted {
		t.Errorf("bundle metadata wrong: %+v", bundle)
	}
	var got []string
	for _, f := range bundle.Files {
		got = append(got, f.Path)
	}
	for _, want := range []string{
		"swrm/store/manifest.toml",
		"swrm/store/rules/global.md",
		"swrm/store/skills/demo/SKILL.md",
		"swrm/accounts.toml",
	} {
		if !strings.Contains(strings.Join(got, "\n"), want) {
			t.Errorf("missing %s, got %v", want, got)
		}
	}
}

func TestConfigExportWithSecretsKeepsThem(t *testing.T) {
	h := newHome(t)
	secret := "sk-ant-api03-" + strings.Repeat("Y", 24)
	h.seedConfig(secret)

	out := h.mustRun("config", "export", "-o", "-", "--with-secrets", "--yes")
	if !strings.Contains(out, secret) {
		t.Fatal("--with-secrets should produce a verbatim bundle")
	}
}

func TestConfigRoundTripsThroughStdin(t *testing.T) {
	source := newHome(t)
	source.seedConfig("placeholder-token")
	bundle := source.mustRun("config", "export", "-o", "-", "--with-secrets", "--yes")

	target := newHome(t)
	out, errOut, code := target.runStdin(bundle, "config", "import", "-", "--yes")
	if code != 0 {
		t.Fatalf("import exited %d\n%s\n%s", code, out, errOut)
	}
	for _, rel := range []string{
		".config/swrm/store/manifest.toml",
		".config/swrm/store/rules/global.md",
		".config/swrm/store/skills/demo/SKILL.md",
		".config/swrm/accounts.toml",
	} {
		if _, err := os.Stat(target.path(rel)); err != nil {
			t.Errorf("%s was not imported: %v", rel, err)
		}
	}
	got, err := os.ReadFile(target.path(".config/swrm/store/rules/global.md"))
	if err != nil || string(got) != "# rules\nbe brief\n" {
		t.Errorf("content not reproduced: %q %v", got, err)
	}
}

func TestConfigImportDryRunWritesNothing(t *testing.T) {
	source := newHome(t)
	source.seedConfig("placeholder-token")
	bundle := source.mustRun("config", "export", "-o", "-", "--with-secrets", "--yes")

	target := newHome(t)
	out, errOut, code := target.runStdin(bundle, "config", "import", "-", "--dry-run", "--yes")
	if code != 0 {
		t.Fatalf("exited %d\n%s\n%s", code, out, errOut)
	}
	if !strings.Contains(out, "would import") {
		t.Errorf("dry run should say what it would do:\n%s", out)
	}
	if _, err := os.Stat(target.path(".config/swrm/store/manifest.toml")); !os.IsNotExist(err) {
		t.Error("dry run wrote to the store")
	}
}

func TestConfigImportSkipsRedactedValues(t *testing.T) {
	source := newHome(t)
	secret := "sk-ant-api03-" + strings.Repeat("X", 24)
	source.seedConfig(secret)
	bundle := source.mustRun("config", "export", "-o", "-", "--yes") // redacted

	target := newHome(t)
	target.write(".config/swrm/accounts.toml",
		"[[profile]]\ncli = \"claude\"\nname = \"work\"\ntoken = \"my-real-token-8f7e\"\n")

	out, errOut, code := target.runStdin(bundle, "config", "import", "-", "--force", "--yes")
	if code != 0 {
		t.Fatalf("exited %d\n%s\n%s", code, out, errOut)
	}
	if !strings.Contains(out, "skipped-redacted") {
		t.Errorf("expected a skipped-redacted report:\n%s", out)
	}
	got, _ := os.ReadFile(target.path(".config/swrm/accounts.toml"))
	if !strings.Contains(string(got), "my-real-token-8f7e") {
		t.Fatalf("a placeholder overwrote a working credential: %q", got)
	}
}

func TestConfigExportUploadsToGistViaGh(t *testing.T) {
	h := newHome(t)
	h.seedConfig("placeholder-token")
	log := filepath.Join(t.TempDir(), "gh.jsonl")

	out, errOut, code := h.runEnv([]string{"SWRM_FAKE_GH_LOG=" + log}, "",
		"config", "export", "-o", h.path("b.json"), "--gist", "--yes")
	if code != 0 {
		t.Fatalf("exited %d\n%s\n%s", code, out, errOut)
	}
	if !strings.Contains(out, "https://gist.github.com/fake/") {
		t.Errorf("gist URL not printed:\n%s", out)
	}

	calls := readGhLog(t, log)
	if len(calls) != 1 {
		t.Fatalf("want one gh call, got %d: %v", len(calls), calls)
	}
	args := strings.Join(calls[0].Args, " ")
	if !strings.Contains(args, "gist create -") || !strings.Contains(args, "-f b.json") {
		t.Errorf("unexpected argv: %v", calls[0].Args)
	}
	if strings.Contains(args, "--public") {
		t.Error("a gist must be secret unless --public was asked for")
	}
	// The body must travel on stdin: argv is world-readable via ps.
	if !strings.Contains(calls[0].Stdin, `"swrm_bundle"`) {
		t.Errorf("bundle did not arrive on stdin: %q", calls[0].Stdin)
	}
	for _, a := range calls[0].Args {
		if strings.Contains(a, "swrm_bundle") {
			t.Error("bundle body leaked into argv")
		}
	}
}

func TestConfigExportPutsToRepoViaGh(t *testing.T) {
	h := newHome(t)
	h.seedConfig("placeholder-token")
	log := filepath.Join(t.TempDir(), "gh.jsonl")

	out, errOut, code := h.runEnv([]string{"SWRM_FAKE_GH_LOG=" + log}, "",
		"config", "export", "-o", h.path("b.json"),
		"--repo", "maxpill/dotfiles", "--path", "swrm/config.json", "--yes")
	if code != 0 {
		t.Fatalf("exited %d\n%s\n%s", code, out, errOut)
	}
	if !strings.Contains(out, "https://github.com/fake/repo/blob") {
		t.Errorf("repo URL not printed:\n%s", out)
	}

	calls := readGhLog(t, log)
	if len(calls) != 2 {
		t.Fatalf("want a GET for the sha then a PUT, got %d: %v", len(calls), calls)
	}
	get := strings.Join(calls[0].Args, " ")
	if !strings.Contains(get, "/repos/maxpill/dotfiles/contents/swrm/config.json") {
		t.Errorf("wrong contents endpoint: %v", calls[0].Args)
	}
	put := strings.Join(calls[1].Args, " ")
	if !strings.Contains(put, "--method PUT") || !strings.Contains(put, "--input -") {
		t.Errorf("PUT should send its body on stdin: %v", calls[1].Args)
	}
	if !strings.Contains(calls[1].Stdin, `"content"`) {
		t.Errorf("PUT body missing: %q", calls[1].Stdin)
	}
}

// `gist view --raw` alone prepends the gist description, so a bundle fetched
// that way does not parse. Naming the file is what makes it byte-exact.
func TestConfigImportFromGist(t *testing.T) {
	source := newHome(t)
	source.seedConfig("placeholder-token")
	bundlePath := filepath.Join(t.TempDir(), "bundle.json")
	source.mustRun("config", "export", "-o", bundlePath, "--with-secrets", "--yes")

	target := newHome(t)
	id := strings.Repeat("a", 32)
	out, errOut, code := target.runEnv(
		[]string{"SWRM_FAKE_GIST_FILE=" + bundlePath}, "",
		"config", "import", "https://gist.github.com/maxpill/"+id, "--yes")
	if code != 0 {
		t.Fatalf("exited %d\n%s\n%s", code, out, errOut)
	}
	if _, err := os.Stat(target.path(".config/swrm/store/manifest.toml")); err != nil {
		t.Fatalf("gist import wrote nothing: %v", err)
	}
}

// Publishing a verbatim bundle publishes credentials, and must never be the
// result of two flags that each look harmless.
func TestConfigExportRefusesToPublishSecrets(t *testing.T) {
	h := newHome(t)
	h.seedConfig("placeholder-token")
	_, errOut, code := h.run("config", "export", "--with-secrets", "--gist", "--public", "--yes")
	if code == 0 {
		t.Fatal("publishing secrets was allowed without --force-public-secrets")
	}
	if !strings.Contains(errOut, "--force-public-secrets") {
		t.Errorf("the error should say how to override it: %s", errOut)
	}
}

func TestConfigImportRejectsGarbage(t *testing.T) {
	h := newHome(t)
	_, errOut, code := h.runStdin("not a bundle", "config", "import", "-", "--yes")
	if code == 0 {
		t.Fatal("garbage was accepted as a bundle")
	}
	if !strings.Contains(errOut, "bundle") {
		t.Errorf("unhelpful error: %s", errOut)
	}
}

type ghCall struct {
	Args  []string `json:"args"`
	Stdin string   `json:"stdin"`
}

func readGhLog(t *testing.T, path string) []ghCall {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("gh was never invoked: %v", err)
	}
	var out []ghCall
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var c ghCall
		if err := json.Unmarshal([]byte(line), &c); err != nil {
			t.Fatalf("bad gh log line %q: %v", line, err)
		}
		out = append(out, c)
	}
	return out
}
