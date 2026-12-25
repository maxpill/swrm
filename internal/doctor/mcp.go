// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package doctor

import (
	"os"
	"strings"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/store"
)

// mcpCheck verifies swrm-managed MCP entries exist where the lock says they
// were materialized.
func mcpCheck(l store.Layout, lock *store.Lock, a adapter.Adapter, plugins store.PluginContents, m *store.Manifest) Check {
	cliID, t := a.Info().ID, a.ConfigTargets()
	defs, err := l.LoadMCPDefs()
	if err != nil {
		return Check{CLI: cliID, Name: "mcp", Status: Fail, Detail: err.Error()}
	}
	damaged := false
	if t.MCP.Format == adapter.MCPTOMLTable {
		data, _ := os.ReadFile(t.MCP.Path)
		damaged = store.BrokenBlock(string(data), store.TOMLMarkers)
	}
	if t.MCP.Path == "" || len(defs.Servers)+len(plugins.MCP) == 0 && !damaged {
		return Check{CLI: cliID, Name: "mcp", Status: Skip, Detail: "nothing canonical"}
	}
	desired, _, _, err := l.SyncMCPFor(a, plugins, m, true)
	if err != nil {
		return Check{CLI: cliID, Name: "mcp", Status: Fail, Detail: err.Error()}
	}
	if damaged {
		return Check{CLI: cliID, Name: "mcp", Status: Warn,
			Detail:    "swrm's block in " + t.MCP.Path + " has damaged markers (`codex mcp add|remove` deletes one) — run `swrm sync`",
			Treatment: TreatmentSync}
	}
	if desired == "" {
		return Check{CLI: cliID, Name: "mcp", Status: Skip, Detail: "none enabled"}
	}
	if _, synced := lock.Find(cliID, "mcp", t.MCP.Path); !synced {
		return Check{CLI: cliID, Name: "mcp", Status: Warn,
			Detail:    "never synced — run `swrm sync`",
			Treatment: TreatmentSync}
	}
	if _, err := os.Stat(t.MCP.Path); err != nil {
		return Check{CLI: cliID, Name: "mcp", Status: Fail,
			Detail:    "target config missing — run `swrm sync`",
			Treatment: TreatmentSync}
	}
	current := store.CurrentMCPPayload(t.MCP)
	c := driftCheck(lock, cliID, "mcp", t.MCP.Path, current, desired, true)
	if frozen := l.HandEditedMCP(t.MCP); c.Status == OK && len(frozen) > 0 {
		// Sync leaves these as the user made them, so a store change never reaches them.
		return Check{CLI: cliID, Name: "mcp", Status: Warn,
			Detail: strings.Join(frozen, ", ") + " hold settings swrm can't model — left as yours, so store changes to them do not reach " + cliID}
	}
	return c
}

// mcpCollisionCheck reports names a CLI defines by hand that the store also defines.
// The foreign entry always wins, so a collision is reported rather than silent.
func mcpCollisionCheck(l store.Layout, cliID string, t adapter.ConfigTargets) Check {
	if t.MCP.Path == "" {
		return Check{CLI: cliID, Name: "mcp names", Status: Skip}
	}
	defs, err := l.LoadMCPDefs()
	if err != nil {
		return Check{CLI: cliID, Name: "mcp names", Status: Fail, Detail: err.Error()}
	}
	if len(defs.Servers) == 0 {
		return Check{CLI: cliID, Name: "mcp names", Status: Skip}
	}
	foreign, err := l.ForeignMCPNames(t.MCP)
	if err != nil {
		return Check{CLI: cliID, Name: "mcp names", Status: Skip, Detail: err.Error()}
	}
	var clashes []string
	for _, name := range defs.Names() {
		if foreign[name] {
			clashes = append(clashes, name)
		}
	}
	if len(clashes) == 0 {
		return Check{CLI: cliID, Name: "mcp names", Status: OK, Detail: "no name clashes"}
	}
	return Check{CLI: cliID, Name: "mcp names", Status: Warn,
		Detail:    strings.Join(clashes, ", ") + " defined by hand too — run `swrm sync --reconcile`",
		Treatment: TreatmentSync}
}
