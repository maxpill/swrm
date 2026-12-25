// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package doctor

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/install"
	"github.com/maxpill/swrm/internal/variant"
)

// undetectedCheck covers an adapter DetectAll returned nothing for: a binary
// that resolves but failed detection is not "not installed".
func undetectedCheck(info adapter.CLIInfo, vStore *variant.Store) Check {
	if _, err := exec.LookPath(info.Binary); err != nil {
		return notInstalledCheck(info.ID, vStore)
	}
	return Check{CLI: info.ID, Name: "installed", Status: Warn,
		Detail: "detect failed — `" + info.Binary + "` is on PATH but its version check errored or timed out"}
}

// installedCheck warns when the CLI is there but would not say its version: an
// adapter reports that as an empty one, and it usually means a broken install.
func installedCheck(id string, det adapter.Detection) Check {
	if det.Version == "" {
		return Check{CLI: id, Name: "installed", Status: Warn,
			Detail: "`" + det.BinaryPath + " --version` failed or printed nothing — the install may be broken"}
	}
	return Check{CLI: id, Name: "installed", Status: OK, Detail: det.Version}
}

// notInstalledCheck is a skip for a CLI nothing uses — one removed on purpose
// is not a problem — and a warning when a profile or project binding names it.
func notInstalledCheck(id string, vStore *variant.Store) Check {
	c := Check{CLI: id, Name: "installed", Status: Skip, Detail: "not installed", Treatment: TreatmentInstall}
	if vStore == nil {
		return c
	}
	used := false
	for _, v := range vStore.Variants {
		used = used || v.CLI == id
	}
	for _, b := range vStore.Projects {
		used = used || b[id] != ""
	}
	if used {
		c.Status, c.Detail = Warn, "not found, but a profile or project binding uses it — `swrm install "+id+"`"
	}
	return c
}

// retentionChecks warns for every Claude home that leaves cleanupPeriodDays
// at its default: Claude Code deletes transcripts older than 30 days at
// startup, and a conversation that is gone from disk is gone from swrm too.
func retentionChecks(home string, vStore *variant.Store) []Check {
	var out []Check
	for _, h := range claudeHomes(home, vStore) {
		path := filepath.Join(h, "settings.json")
		var settings struct {
			CleanupPeriodDays *int `json:"cleanupPeriodDays"`
		}
		data, err := os.ReadFile(path)
		if err == nil {
			err = json.Unmarshal(data, &settings)
		}
		switch {
		case err != nil && !errors.Is(err, fs.ErrNotExist):
			out = append(out, Check{CLI: "claude", Name: "history", Status: Warn, Detail: path + ": " + err.Error()})
		case settings.CleanupPeriodDays == nil:
			out = append(out, Check{CLI: "claude", Name: "history", Status: Warn,
				Detail: "transcripts older than 30 days are deleted — set \"cleanupPeriodDays\" in " + path})
		case *settings.CleanupPeriodDays < 1:
			out = append(out, Check{CLI: "claude", Name: "history", Status: Warn,
				Detail: fmt.Sprintf("\"cleanupPeriodDays\": %d is invalid (minimum 1) — Claude Code rejects %s whole, hooks included", *settings.CleanupPeriodDays, path)})
		default:
			out = append(out, Check{CLI: "claude", Name: "history", Status: OK,
				Detail: fmt.Sprintf("kept %d days (%s)", *settings.CleanupPeriodDays, path)})
		}
	}
	return out
}

func toolChecks() []Check {
	var out []Check
	for _, tool := range []struct{ name, why string }{
		{"gh", "config export --gist/--repo needs it"},
	} {
		if _, err := exec.LookPath(tool.name); err != nil {
			out = append(out, Check{Name: tool.name, Status: Skip, Detail: "not on PATH — " + tool.why})
		} else {
			out = append(out, Check{Name: tool.name, Status: OK, Detail: "on PATH"})
		}
	}
	return out
}

// aliasCheck reports the short shell alias. Not having one is a preference,
// never a failure, so it stays a Skip — only a managed block that no longer
// says what swrm would write is worth a warning.
func aliasCheck() Check {
	st, err := install.AliasStatus(install.DefaultAliasName)
	if err != nil {
		return Check{Name: "alias", Status: Skip, Detail: err.Error()}
	}
	switch {
	case st.Installed:
		return Check{Name: "alias", Status: OK, Detail: st.Name + " → swrm (" + st.Shell.RC + ")"}
	case st.Stale:
		return Check{Name: "alias", Status: Warn, Detail: "managed alias differs — run `swrm alias`"}
	}
	return Check{Name: "alias", Status: Skip,
		Detail: "none — `swrm alias` adds `" + install.DefaultAliasName + "`"}
}
