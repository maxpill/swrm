// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/maxpill/swrm/internal/adapter"
)

// claudeServerEntry formats an MCP server for Claude Code (~/.claude.json).
// Command-based servers use "type": "stdio", URL-based use "type": "http",
// and env vars use Claude Code's native "${VAR}" substitution.
func claudeServerEntry(def MCPDef) map[string]any {
	e := map[string]any{"_swrm_managed": true}
	if def.URL != "" {
		e["type"] = "http"
		e["url"] = def.URL
		if h := bearerHeader(def, func(n string) string { return "${" + n + "}" }); h != nil {
			e["headers"] = h
		}
		return e
	}
	e["type"] = "stdio"
	e["command"] = def.Command
	if len(def.Args) > 0 {
		e["args"] = def.Args
	} else {
		e["args"] = []string{}
	}
	if len(def.Env) > 0 {
		env := map[string]string{}
		for _, name := range def.Env {
			env[name] = "${" + name + "}"
		}
		e["env"] = env
	}
	return e
}

// openCodeServerEntry is OpenCode's shape. command is one argv array, env
// vars are referenced by name through OpenCode's own "{env:VAR}"
// interpolation — so no secret is written — and an entry without type and
// enabled is ignored at load.
func openCodeServerEntry(def MCPDef) map[string]any {
	e := map[string]any{"_swrm_managed": true, "enabled": true}
	if def.URL != "" {
		e["type"], e["url"] = "remote", def.URL
		if h := bearerHeader(def, func(n string) string { return "{env:" + n + "}" }); h != nil {
			e["headers"] = h
		}
		return e
	}
	e["type"] = "local"
	e["command"] = append([]string{def.Command}, def.Args...)
	if len(def.Env) > 0 {
		env := map[string]string{}
		for _, name := range def.Env {
			env[name] = "{env:" + name + "}"
		}
		e["environment"] = env
	}
	return e
}

// jsonServerEntry is the mcpServers shape shared by Antigravity and Cursor:
// env as literal key→value (no ${VAR} interpolation guaranteed).
func jsonServerEntry(def MCPDef) map[string]any {
	e := map[string]any{"_swrm_managed": true}
	if def.URL != "" {
		e["url"] = def.URL
		if h := bearerHeader(def, os.Getenv); h != nil {
			e["headers"] = h
		}
		return e
	}
	if def.Command != "" {
		e["command"] = def.Command
	}
	if len(def.Args) > 0 {
		e["args"] = def.Args
	}
	if len(def.Env) > 0 {
		env := map[string]string{}
		for _, name := range def.Env {
			// An empty value is worse than no key: it overrides whatever the
			// CLI would otherwise inherit from the shell with "".
			if v := os.Getenv(name); v != "" {
				env[name] = v
			}
		}
		if len(env) > 0 {
			e["env"] = env
		}
	}
	return e
}

// bearerHeader is a remote server's auth: its first env name holds the bearer
// token, the same convention Codex's bearer_token_env_var encodes. ref turns
// the name into what the CLI resolves ("" = not available, header omitted).
func bearerHeader(def MCPDef, ref func(string) string) map[string]string {
	if def.URL == "" || len(def.Env) == 0 {
		return nil
	}
	v := ref(def.Env[0])
	if v == "" {
		return nil
	}
	return map[string]string{"Authorization": "Bearer " + v}
}

func (l Layout) syncMCPJSON(spec adapter.MCPConfigSpec, enabled map[string]MCPDef, base map[string]LockItem, dryRun bool, entry func(MCPDef) map[string]any, reconcile ...bool) (payload string, changed bool, diff string, err error) {
	err = retryVendor(func() error {
		payload, changed, diff, err = l.syncMCPJSONOnce(spec, enabled, base, dryRun, entry, reconcile...)
		return err
	})
	return payload, changed, diff, err
}

func (l Layout) syncMCPJSONOnce(spec adapter.MCPConfigSpec, enabled map[string]MCPDef, base map[string]LockItem, dryRun bool, entry func(MCPDef) map[string]any, reconcile ...bool) (string, bool, string, error) {
	doReconcile := len(reconcile) > 0 && reconcile[0]
	beforeFile := ""
	doc := map[string]any{}
	if data, err := os.ReadFile(spec.Path); err == nil {
		beforeFile = string(data)
		if err := decodeJSON(data, &doc); err != nil {
			if spec.Format == adapter.MCPOpenCodeJSON {
				return "", false, "", fmt.Errorf("%s has comments or trailing commas; swrm won't rewrite it — remove them or move the servers into the store (%v)", spec.Path, err)
			}
			return "", false, "", fmt.Errorf("parse %s: %w", spec.Path, err)
		}
	} else if !os.IsNotExist(err) {
		return "", false, "", err
	}

	servers, _ := doc[spec.ServersKey].(map[string]any)
	if servers == nil {
		servers = map[string]any{}
	}
	next := map[string]any{}
	prevOwned := map[string]map[string]any{}
	handEdited := map[string]bool{}
	for name, v := range servers {
		prev, _ := v.(map[string]any)
		if prev != nil && prev["_swrm_managed"] == true {
			// Enabled or not: a hand-edited entry is the user's, even once the store drops it.
			if jsonHandEdited(prev, entry) {
				handEdited[name] = true
				next[name] = v // carries settings swrm cannot write back — left as the user made it
				continue
			}
			prevOwned[name] = prev
			continue // owned — regenerated below or removed if disabled
		}
		next[name] = v // foreign — untouched
	}
	for name, def := range enabled {
		if handEdited[name] {
			continue
		}
		if foreignVal, exists := next[name]; exists {
			if doReconcile || foreignMatchesStore(foreignVal, def) {
				foreign, _ := foreignVal.(map[string]any)
				next[name] = keepUnsetEnv(entry(def), def, foreign, nil)
				continue
			}
			continue // foreign entry wins; doctor reports the collision
		}
		next[name] = keepUnsetEnv(entry(def), def, prevOwned[name], base[name].Def)
	}

	payload := ""
	if owned := mapValue(next, true); len(owned) > 0 {
		payloadBytes, _ := json.Marshal(owned)
		payload = string(payloadBytes)
	}

	before, _ := json.Marshal(servers)
	after, _ := json.Marshal(next)
	if string(before) == string(after) {
		return payload, false, "", nil
	}
	doc[spec.ServersKey] = next
	data, err := encodeJSONLike([]byte(beforeFile), doc)
	if err != nil {
		return "", false, "", err
	}
	if dryRun {
		var env []string
		for _, def := range enabled {
			env = append(env, def.Env...)
		}
		return payload, true, mcpDiff(spec.Path, beforeFile, string(data), env...), nil
	}
	if _, err := os.Stat(spec.Path); err == nil {
		if _, err := backup(l.BackupsDir(), spec.Path); err != nil {
			return "", false, "", err
		}
	}
	// Secrets are inlined literally — keep the file private.
	return payload, true, "", writeVendorFile(spec.Path, beforeFile, data, 0o600)
}

// jsonHandEdited reports whether a swrm-owned entry holds something swrm would
// not have written: a key outside the generated shape, a changed type or
// enabled flag, an extra header, or — for CLIs that take references — a
// literal env value or token. Regenerating such an entry would silently revert
// the user's edit, so it stops being owned.
func jsonHandEdited(prev map[string]any, entry func(MCPDef) map[string]any) bool {
	gen := entry(mcpDefFromJSON(prev))
	probe := entry(MCPDef{Command: "c", URL: "", Env: []string{"SWRM_PROBE"}})
	refs := false
	for _, key := range []string{"env", "environment"} {
		if env, ok := probe[key].(map[string]string); ok {
			refs = isRefValue(env["SWRM_PROBE"])
		}
	}
	for k, v := range prev {
		g, has := gen[k]
		switch k {
		case "_swrm_managed":
		case "type", "enabled":
			if !has || v != g {
				return true
			}
		case "args":
			if a, _ := v.([]any); !has && len(a) > 0 {
				return true
			}
		case "headers":
			h, _ := v.(map[string]any)
			for hk, hv := range h {
				if hk != "Authorization" {
					return true
				}
				if auth, _ := hv.(string); refs {
					if token, ok := strings.CutPrefix(auth, "Bearer "); !ok || envRefName(token) == "" {
						return true
					}
				}
			}
		case "env", "environment":
			env, ok := v.(map[string]any)
			if !ok {
				return true
			}
			if !refs {
				continue
			}
			for name, val := range env {
				if s, _ := val.(string); !isEnvRef(name, s) {
					return true
				}
			}
		default:
			if !has {
				return true
			}
		}
	}
	return false
}

func jsonEntryFor(f adapter.MCPFormat) func(MCPDef) map[string]any {
	switch f {
	case adapter.MCPClaudeCodeJSON:
		return claudeServerEntry
	case adapter.MCPOpenCodeJSON:
		return openCodeServerEntry
	}
	return jsonServerEntry
}

// keepUnsetEnv carries a literal env value over from the previous entry when
// the shell running this sync does not have the variable: a sync from a TUI
// started without the keys must not strip what an earlier one wrote. A value
// goes only where it was written for: the same url, and (when the last sync's
// definition is known) the same variable name.
func keepUnsetEnv(e map[string]any, def MCPDef, prev map[string]any, prevDef *MCPDef) map[string]any {
	if before, _ := prev["url"].(string); before != def.URL {
		return e
	}
	sameVar := func(name string) bool {
		return prevDef == nil || slices.Contains(prevDef.Env, name)
	}
	if prevH, _ := prev["headers"].(map[string]any); def.URL != "" && e["headers"] == nil && len(def.Env) > 0 && os.Getenv(def.Env[0]) == "" && (prevDef == nil || (len(prevDef.Env) > 0 && prevDef.Env[0] == def.Env[0])) {
		if s, _ := prevH["Authorization"].(string); s != "" {
			e["headers"] = map[string]string{"Authorization": s}
		}
	}
	prevEnv, _ := prev["env"].(map[string]any)
	if len(prevEnv) == 0 {
		return e
	}
	env, _ := e["env"].(map[string]string)
	for name, v := range prevEnv {
		if _, ok := env[name]; ok || os.Getenv(name) != "" || !slices.Contains(def.Env, name) || !sameVar(name) {
			continue
		}
		if s, _ := v.(string); s != "" {
			if env == nil {
				env = map[string]string{}
				e["env"] = env
			}
			env[name] = s
		}
	}
	return e
}

// foreignMatchesStore reports whether a hand-written entry is what swrm would
// write anyway, so taking it over loses nothing. Any key swrm does not model
// (cwd, timeout, a header other than the bearer token…) or a literal value
// that is not the shell's own means the entry carries something the store
// cannot reproduce.
func foreignMatchesStore(foreignVal any, def MCPDef) bool {
	m, ok := foreignVal.(map[string]any)
	if !ok {
		return false
	}
	for k := range m {
		switch k {
		case "type", "command", "args", "url", "env", "environment", "enabled", "headers":
		default:
			return false
		}
	}
	// A type other than the one swrm writes for this shape, or a server the
	// user switched off, is a choice the store cannot reproduce.
	if typ, ok := m["type"].(string); ok {
		want := map[bool][]string{true: {"http", "remote"}, false: {"stdio", "local"}}[def.URL != ""]
		if !slices.Contains(want, typ) {
			return false
		}
	}
	if en, ok := m["enabled"]; ok && en != true {
		return false
	}
	for _, key := range []string{"env", "environment"} {
		env, _ := m[key].(map[string]any)
		for name, v := range env {
			s, _ := v.(string)
			if !isEnvRef(name, s) {
				return false
			}
		}
	}
	got := mcpDefFromJSON(m)
	if h, ok := m["headers"]; ok {
		headers, _ := h.(map[string]any)
		auth, _ := headers["Authorization"].(string)
		token, isBearer := strings.CutPrefix(auth, "Bearer ")
		if len(headers) != 1 || !isBearer || def.URL == "" || len(def.Env) == 0 || !isEnvRef(def.Env[0], token) {
			return false
		}
		if !slices.Contains(got.Env, def.Env[0]) {
			got.Env = append(got.Env, def.Env[0])
		}
	}
	return sameDef(got, def)
}

// isEnvRef reports whether s is how some CLI spells "the value of name", or
// is that value itself.
func isEnvRef(name, s string) bool {
	return s == "${"+name+"}" || s == "{env:"+name+"}" || s == "${env:"+name+"}" || (s != "" && s == os.Getenv(name))
}

// mapValue filters to swrm-owned entries when owned is true (stable payload
// for drift hashing).
func mapValue(servers map[string]any, owned bool) map[string]any {
	out := map[string]any{}
	for name, v := range servers {
		entry, _ := v.(map[string]any)
		isOwned := entry != nil && entry["_swrm_managed"] == true
		if isOwned == owned {
			out[name] = v
		}
	}
	return out
}
