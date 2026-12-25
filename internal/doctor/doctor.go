// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

// Package doctor health-checks every integration: CLIs installed, store
// materialization intact, drift since last sync, supporting tools present.
package doctor

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/store"
	"github.com/maxpill/swrm/internal/variant"
)

// detectTimeout bounds the CLIs' version checks: a CLI whose check never returns must not hang doctor.
var detectTimeout = 10 * time.Second

// Run executes all checks. Read-only — doctor never fixes silently.
func Run(ctx context.Context, l store.Layout) []Check {
	var checks []Check
	checks = append(checks, toolChecks()...)
	checks = append(checks, aliasCheck())

	m, err := store.LoadManifest(l.ManifestPath())
	if err != nil {
		checks = append(checks, Check{Name: "store manifest", Status: Fail, Detail: err.Error()})
		m = &store.Manifest{}
	}
	checks = append(checks, storeMemoryCheck(l))
	lock, err := store.LoadLock(l.LockPath())
	if err != nil {
		checks = append(checks, Check{Name: "materialize lock", Status: Warn, Detail: "unreadable, drift checks are blind: " + err.Error()})
		lock = &store.Lock{}
	}
	for _, p := range l.SourceProblems(lock) {
		checks = append(checks, Check{Name: "store " + p.Kind, Status: Fail, Detail: p.Error()})
	}
	// Before the first sync every materialization row reads "run swrm sync",
	// and --fix would run that first two-way sync unasked.
	setUp := l.Synced() || l.AutoSync(m)
	if !setUp {
		checks = append(checks, Check{Name: "sync", Status: Skip,
			Detail: "not set up — `swrm sync --dry-run` shows what it would write, then `swrm sync` sets it up"})
	}

	// Doctor applies the same primary rule as the sync engine, so it does not report files sync leaves alone.
	// Only Fail affects the exit code: a warning is advice, not an error.
	primary := m.Rules.PrimaryCLI()
	primaryRules := ""
	var ids []string
	for _, a := range adapter.All() {
		ids = append(ids, a.Info().ID)
		if a.Info().ID == primary {
			primaryRules = a.ConfigTargets().RulesFile
		}
	}
	if err := m.Rules.Validate(ids); err != nil {
		checks = append(checks, Check{Name: "rules primary", Status: Fail, Detail: err.Error()})
		primary = "" // sync pushes no rules, so no rules file can drift
	}

	plugins := l.Plugins(adapter.All())
	dctx, cancel := context.WithTimeout(ctx, detectTimeout)
	dets := adapter.DetectAll(dctx, adapter.All())
	cancel()
	var installed []adapter.Adapter
	for _, a := range adapter.All() {
		if dets[a.Info().ID].Installed {
			installed = append(installed, a)
		}
	}
	if setUp {
		checks = append(checks, pluginsCheck(l, plugins, m, installed))
	}

	vStore, vErr := variant.Load()
	var profiles map[string][]Check
	if vErr != nil {
		checks = append(checks, Check{Name: "profiles", Status: Warn, Detail: vErr.Error()})
	} else {
		profiles = profileChecks(ctx, vStore, dets)
	}

	for _, a := range adapter.All() {
		id := a.Info().ID
		det, ok := dets[id]
		if !ok {
			checks = append(checks, undetectedCheck(a.Info(), vStore))
			continue
		}
		if !det.Installed {
			checks = append(checks, notInstalledCheck(id, vStore))
			continue
		}
		checks = append(checks, installedCheck(id, det))
		checks = append(checks, profiles[id]...)

		t := a.ConfigTargets()
		if setUp {
			checks = append(checks, skillLinkCheck(l, id, t, m))
			checks = append(checks, memoryCheck(l, id, t))
			checks = append(checks, rulesCheck(l, lock, id, t, primary, primaryRules))
			checks = append(checks, itemsCheck(l, lock, "command", id, t, m))
			checks = append(checks, itemsCheck(l, lock, "agent", id, t, m))
			checks = append(checks, modelCheck(l, lock, id, t.Models, "", m))
			checks = append(checks, mcpCheck(l, lock, a, plugins, m))
			checks = append(checks, mcpCollisionCheck(l, id, t))
			checks = append(checks, hooksCheck(l, lock, id, t, swrmBinary()))
			checks = append(checks, permissionsCheck(l, lock, id, t)...)
			if len(installed) > 1 { // one CLI has nobody to share with
				if c := adoptCheck(l, id, t); c != nil {
					checks = append(checks, *c)
				}
			}
		}
		if c := projectScopeCheck(id, t); c != nil {
			checks = append(checks, *c)
		}
		if id == "claude" {
			checks = append(checks, retentionChecks(det.ConfigHome, vStore)...)
			if setUp {
				checks = append(checks, hooksDisabledChecks(l, claudeHomes(det.ConfigHome, vStore), claudeManagedSettings())...)
			}
		}
		if setUp && vStore != nil && (id == "claude" || id == "codex") {
			checks = append(checks, variantProfileChecks(l, lock, a, id, det.ConfigHome, vStore.ForCLI(id), plugins, m, primary, primaryRules)...)
		}
		if setUp && vStore != nil && id == "antigravity" {
			checks = append(checks, agyProfileGuardChecks(l, id, t, vStore.ForCLI(id))...)
		}
	}
	return checks
}

// modelCheck compares a target's default model with the store's. sharedPath is
// the default home's file: a profile that links to it has no model of its own.
func modelCheck(l store.Layout, lock *store.Lock, target string, spec adapter.ModelSpec, sharedPath string, m *store.Manifest) Check {
	c := Check{CLI: target, Name: "model", Status: Skip}
	if spec.Path == "" {
		c.Detail = "unsupported"
		return c
	}
	if store.SameFile(spec.Path, sharedPath) {
		c.Detail = "uses the default home's settings file"
		return c
	}
	if slices.ContainsFunc(l.SourceProblems(lock), func(p store.SourceProblem) bool { return p.Kind == "models" }) {
		c.Detail = "the store's models.toml is gone"
		return c
	}
	models, err := l.LoadModels(adapter.All())
	if err != nil {
		c.Status, c.Detail = Fail, err.Error()
		return c
	}
	row := store.ModelRowFor(target, spec, models)
	cli := row.CLI
	if m.Sync.OneWay {
		// Only what the store names is swrm's there.
		if row.Store.Model == "" {
			cli.Model = ""
		}
		if row.Store.Effort == "" {
			cli.Effort = ""
		}
	}
	switch {
	case errors.Is(row.Err, store.ErrModelShape):
		c.Detail = row.Err.Error()
	case row.Err != nil:
		c.Status, c.Detail = Warn, row.Err.Error()
	case row.Store == cli && cli == (store.ModelDef{}):
		c.Detail = "not set in the store"
	case row.Store == cli:
		c.Status, c.Detail = OK, cli.String()
	default:
		c.Status, c.Treatment = Warn, TreatmentSync
		c.Detail = fmt.Sprintf("%s in %s, %s in the store — run `swrm sync`", cli, spec.Path, row.Store)
	}
	return c
}

func driftCheck(lock *store.Lock, cliID, kind, path, current, desired string, applicable bool) Check {
	if !applicable {
		return Check{CLI: cliID, Name: kind, Status: Skip, Detail: "nothing canonical"}
	}
	entry, synced := lock.Find(cliID, kind, path)
	switch {
	case current == desired && current != "":
		return Check{CLI: cliID, Name: kind, Status: OK, Detail: "in sync"}
	case current == "":
		return Check{CLI: cliID, Name: kind, Status: Warn,
			Detail:    "not written yet — run `swrm sync`",
			Treatment: TreatmentSync}
	case synced && store.HashPayload(current) != entry.Hash:
		return Check{CLI: cliID, Name: kind, Status: Warn,
			Detail:    "managed region edited outside swrm — `swrm sync` will overwrite it",
			Treatment: TreatmentSync}
	default:
		return Check{CLI: cliID, Name: kind, Status: Warn,
			Detail:    "stale — run `swrm sync`",
			Treatment: TreatmentSync}
	}
}
