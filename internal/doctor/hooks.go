// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package doctor

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/store"
	"github.com/maxpill/swrm/internal/store/hooks"
)

// claudeManagedSettings is the file-based managed settings path Claude Code
// reads on this OS.
func claudeManagedSettings() string {
	switch runtime.GOOS {
	case "darwin":
		return "/Library/Application Support/ClaudeCode/managed-settings.json"
	case "windows":
		return `C:\Program Files\ClaudeCode\managed-settings.json`
	}
	return "/etc/claude-code/managed-settings.json"
}

// hooksDisabledChecks warns where Claude Code skips swrm's guard hook while
// the hook entry itself looks fine: disableAllHooks in a home's settings, or
// managed settings that turn hooks off or allow only managed ones
// (allowManagedHooksOnly is read from managed settings alone).
func hooksDisabledChecks(l store.Layout, homes []string, managed string) []Check {
	if policy, err := hooks.Load(l.HookPolicyPath()); err != nil || len(policy.Rules) == 0 {
		return nil
	}
	type switches struct {
		DisableAllHooks       bool `json:"disableAllHooks"`
		AllowManagedHooksOnly bool `json:"allowManagedHooksOnly"`
	}
	read := func(path string) (s switches) {
		if data, err := os.ReadFile(path); err == nil {
			_ = json.Unmarshal(data, &s)
		}
		return s
	}
	var out []Check
	for _, h := range homes {
		path := filepath.Join(h, "settings.json")
		if read(path).DisableAllHooks {
			out = append(out, Check{CLI: "claude", Name: "hooks", Status: Warn,
				Detail: "\"disableAllHooks\": true in " + path + " — Claude Code skips swrm's guard there"})
		}
	}
	switch s := read(managed); {
	case s.DisableAllHooks:
		out = append(out, Check{CLI: "claude", Name: "hooks", Status: Warn,
			Detail: "\"disableAllHooks\": true in " + managed + " — Claude Code skips swrm's guard"})
	case s.AllowManagedHooksOnly:
		out = append(out, Check{CLI: "claude", Name: "hooks", Status: Warn,
			Detail: "\"allowManagedHooksOnly\": true in " + managed + " — Claude Code skips swrm's guard"})
	}
	return out
}

// swrmBinary is the path generated hook entries invoke. It has to match what
// sync writes, or every hooks check would report drift against itself.
func swrmBinary() string {
	return config.SwrmBinary()
}

// permissionMapCheck reports whether the guard's run in a permission map is
// what `swrm sync` would leave there.
func permissionMapCheck(l store.Layout, lock *store.Lock, cliID string, t adapter.ConfigTargets) Check {
	path := t.Hooks.ConfigPath
	r, err := l.SyncPermissionMap(cliID, t, lock.Baseline(cliID, "hooks", path), true)
	_, synced := lock.Find(cliID, "hooks", path)
	switch {
	case err != nil:
		return Check{CLI: cliID, Name: "hooks", Status: Fail, Detail: err.Error()}
	case r.Blocked != "":
		return Check{CLI: cliID, Name: "hooks", Status: Warn, Detail: r.Blocked}
	case r.Changed && !synced:
		return Check{CLI: cliID, Name: "hooks", Status: Warn, Detail: "never synced — run `swrm sync`", Treatment: TreatmentSync}
	case r.Changed:
		return Check{CLI: cliID, Name: "hooks", Status: Warn, Detail: "permission.bash differs from the policy — run `swrm sync`", Treatment: TreatmentSync}
	case len(r.Items) == 0:
		return Check{CLI: cliID, Name: "hooks", Status: Skip, Detail: "no glob deny/ask rule to carry into permission.bash"}
	case r.Shadowed:
		return Check{CLI: cliID, Name: "hooks", Status: Warn, Detail: r.ShadowedBy + " is read after permission.bash and wins over it — the guard may not apply"}
	}
	return Check{CLI: cliID, Name: "hooks", Status: OK, Detail: fmt.Sprintf("in sync (%d patterns in permission.bash)", len(r.Items))}
}

// hooksCheck reports drift in a CLI's generated hook entries.
// Drift must be reported: a guard that silently stops running lets commands run unguarded.
func hooksCheck(l store.Layout, lock *store.Lock, cliID string, t adapter.ConfigTargets, swrmBin string) Check {
	if t.Hooks.ConfigPath == "" || t.Hooks.Contract == adapter.HooksNone {
		return Check{CLI: cliID, Name: "hooks", Status: Skip, Detail: "no pre-command hook to enforce a policy with"}
	}
	policy, err := hooks.Load(l.HookPolicyPath())
	if err != nil {
		return Check{CLI: cliID, Name: "hooks", Status: Fail, Detail: err.Error()}
	}
	if len(policy.Rules) == 0 {
		return Check{CLI: cliID, Name: "hooks", Status: Skip, Detail: "nothing canonical"}
	}
	if t.Hooks.Contract == adapter.HooksPermissionMap {
		return permissionMapCheck(l, lock, cliID, t)
	}
	if _, synced := lock.Find(cliID, "hooks", t.Hooks.ConfigPath); !synced {
		return Check{CLI: cliID, Name: "hooks", Status: Warn,
			Detail:    "never synced — run `swrm sync`",
			Treatment: TreatmentSync}
	}
	desired, changed, _, err := l.SyncHooks(cliID, t, swrmBin, true)
	if errors.Is(err, store.ErrHookBinaryNotAbsolute) {
		return Check{CLI: cliID, Name: "hooks", Status: Warn,
			Detail: "swrm binary " + strconv.Quote(swrmBin) + " is not an installed one, so hooks are not written — install swrm first, or set SWRM_BIN to its full path"}
	}
	if err != nil {
		return Check{CLI: cliID, Name: "hooks", Status: Fail, Detail: err.Error()}
	}
	current := store.CurrentHookCommand(cliID, t)
	drift := driftCheck(lock, cliID, "hooks", t.Hooks.ConfigPath, current, desired, true)
	if drift.Status != OK {
		return drift
	}
	// The command can match while the entry around it does not: a matcher
	// left at "Bash" lets the Monitor tool run unguarded.
	if changed {
		return Check{CLI: cliID, Name: "hooks", Status: Warn,
			Detail:    "hook entry differs from what swrm writes (matcher, grouping, timeout or another setting) — run `swrm sync`",
			Treatment: TreatmentSync}
	}
	for _, cmd := range strings.Split(current, "\n") {
		bin := store.PinnedHookBinary(cmd)
		if info, err := os.Stat(bin); err != nil || info.IsDir() || info.Mode()&0o111 == 0 {
			return Check{CLI: cliID, Name: "hooks", Status: Warn,
				Detail:    "hook runs " + bin + ", which is missing or not executable, so the guard cannot run — `swrm sync` repins it",
				Treatment: TreatmentSync}
		}
	}
	events, err := l.UntrustedHooks(t.Hooks)
	if err != nil {
		return Check{CLI: cliID, Name: "hooks", Status: Warn,
			Detail: "cannot tell whether " + cliID + " trusts swrm's hooks: " + err.Error()}
	}
	if len(events) > 0 {
		return Check{CLI: cliID, Name: "hooks", Status: Warn,
			Detail: fmt.Sprintf("%s skips swrm's %s hook(s) until you approve them in %s (/hooks)", cliID, strings.Join(events, ", "), cliID)}
	}
	return drift
}
