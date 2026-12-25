// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package doctor

import (
	"fmt"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/store"
)

// permissionsCheck reports whether a CLI's own permission rules hold the guard
// policy, and which rules only the hook enforces. A CLI without them has no row.
func permissionsCheck(l store.Layout, lock *store.Lock, cliID string, t adapter.ConfigTargets) []Check {
	spec := t.Permissions
	if spec.Path == "" {
		return nil
	}
	c := Check{CLI: cliID, Name: "permissions", Status: OK}
	r, err := l.SyncPermissions(cliID, spec, lock.Baseline(cliID, "permissions", spec.Path), nil, nil, true)
	hookOnly := store.HookOnlySummary(r.Native)
	switch {
	case err != nil:
		c.Status, c.Detail = Fail, err.Error()
	case r.Foreign:
		c.Status, c.Detail = Warn, spec.Path+" is not swrm's, so only the hook enforces the policy"
	case r.Changed:
		c.Status, c.Treatment = Warn, TreatmentSync
		c.Detail = "guard rules in " + spec.Path + " are missing or differ from the policy — run `swrm sync`"
	case len(r.Native.Entries) == 0 && hookOnly == "":
		c.Status, c.Detail = Skip, "nothing canonical"
	default:
		c.Detail = fmt.Sprintf("%d native rules in place", len(r.Native.Entries))
		if hookOnly != "" {
			c.Detail += "; only the hook enforces — " + hookOnly
		}
	}
	return []Check{c}
}
