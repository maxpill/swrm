// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/store/hooks"
)

// PermissionMapResult is what carrying the guard into a permission map did,
// or would do.
type PermissionMapResult struct {
	Payload string              // swrm's run, one "pattern\taction" per line
	Items   map[string]LockItem // pattern → the action swrm owns there, as Fingerprint
	Changed bool
	Diff    string
	Notes   []string
	// Shadowed: ShadowedBy is read after permission.bash and may lift the guard.
	Shadowed   bool
	ShadowedBy string
	// Blocked is why the file cannot hold the policy's rules at all.
	Blocked string
}

// SyncPermissionMap writes the policy's glob deny/ask rules into
// permission.bash as one run at its end: the map is last-match-wins, so the
// run must follow the user's broader allows to override them. Allow rules go
// first, where they override only a leading "*". A deny or ask is
// swrm's when it still holds what swrm wrote (base) or exactly what swrm
// would write; an allow only when swrm wrote it. Anything else is the user's.
func (l Layout) SyncPermissionMap(cliID string, t adapter.ConfigTargets, base map[string]LockItem, dryRun bool) (r PermissionMapResult, err error) {
	err = retryVendor(func() error {
		r, err = l.syncPermissionMapOnce(cliID, t, base, dryRun)
		return err
	})
	return r, err
}

func (l Layout) syncPermissionMapOnce(cliID string, t adapter.ConfigTargets, base map[string]LockItem, dryRun bool) (PermissionMapResult, error) {
	var r PermissionMapResult
	path := t.Hooks.ConfigPath
	policy, err := hooks.Load(l.HookPolicyPath())
	if err != nil {
		return r, err
	}
	entries, skipped := policy.PermissionEntries(cliID)
	allows, badAllows := policy.AllowEntries(cliID)
	for _, id := range skipped {
		r.Notes = append(r.Notes, fmt.Sprintf("%s guard rule %q is a regex, which permission.bash cannot express — not enforced there", cliID, id))
	}
	if len(badAllows) > 0 {
		r.Notes = append(r.Notes, fmt.Sprintf("%s allow pattern(s) not carried into permission.bash (a regex, one that matches every command, or any while a deny or ask regex is not enforced there): %s", cliID, strings.Join(badAllows, ", ")))
	}

	before, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return r, err
	}
	doc := map[string]any{}
	if err := decodeJSON(before, &doc); err != nil {
		return r, fmt.Errorf("parse %s: %w", path, err)
	}
	if len(entries) > 0 {
		if err := r.findShadows(cliID, path, before, doc, entries); err != nil {
			return r, err
		}
	}
	blocked := func(key string) {
		why := fmt.Sprintf("%s in %s is not an object — the guard is not carried there", key, path)
		r.Notes = append(r.Notes, cliID+" "+why)
		if len(entries) > 0 {
			r.Blocked = why
		}
	}
	perm, ok := doc["permission"].(map[string]any)
	switch {
	case doc["permission"] == nil && len(entries)+len(allows) == 0:
		return r, nil
	case doc["permission"] == nil:
		perm = map[string]any{}
	case !ok:
		blocked("permission")
		return r, nil
	}
	var cur orderedObject
	switch bash := perm["bash"].(type) {
	case nil:
	case string:
		cur = orderedObject{{"*", bash}}
	case map[string]any:
		keys, err := bashKeyOrder(before, bash)
		if err != nil {
			return r, fmt.Errorf("%s: %w — left unchanged", path, err)
		}
		for _, k := range keys {
			cur = append(cur, orderedField{k, bash[k]})
		}
	default:
		blocked("permission.bash")
		return r, nil
	}

	if len(allows) > 0 && shellDenied(perm, cur, base) {
		r.Notes = append(r.Notes, fmt.Sprintf("%s denies the shell in %s, so the policy's allow rules are not written there", cliID, path))
		allows = nil
	}

	r.Items = map[string]LockItem{}
	var payload strings.Builder
	own := func(pattern string, action hooks.Decision) {
		r.Items[pattern] = LockItem{Fingerprint: string(action)}
		fmt.Fprintf(&payload, "%s\t%s\n", pattern, action)
	}
	want := make(map[string]string, len(entries))
	for _, e := range entries {
		want[e.Pattern] = string(e.Action)
	}
	var out orderedObject
	for _, f := range cur {
		v, _ := f.Value.(string)
		if b, ok := base[f.Key]; ok && v == b.Fingerprint || want[f.Key] == v && v != "" {
			continue
		}
		out = append(out, f)
	}
	theirs := map[string]any{}
	for _, f := range out {
		theirs[f.Key] = f.Value
	}
	var opening orderedObject
	for _, pattern := range allows {
		if v, ok := theirs[pattern]; !ok {
			opening = append(opening, orderedField{pattern, string(hooks.Allow)})
			own(pattern, hooks.Allow)
		} else if v != string(hooks.Allow) {
			r.Notes = append(r.Notes, fmt.Sprintf("%s permission.bash %q is %v by hand, not the policy's allow — left as is", cliID, pattern, v))
		}
	}
	// After a leading "*" and before everything else, an allow lifts no deny or ask.
	first := 0
	if len(out) > 0 && out[0].Key == "*" {
		first = 1
	}
	out = slices.Insert(out, first, opening...)
	for _, e := range entries {
		if v, ok := theirs[e.Pattern]; ok {
			r.Notes = append(r.Notes, fmt.Sprintf("%s permission.bash %q is %v by hand, not the policy's %s — left as is", cliID, e.Pattern, v, e.Action))
			continue
		}
		out = append(out, orderedField{e.Pattern, string(e.Action)})
		own(e.Pattern, e.Action)
	}
	if gone := missingItems(base, r.Items, func(k string) bool {
		return slices.ContainsFunc(cur, func(f orderedField) bool { return f.Key == k })
	}); len(gone) > 0 {
		r.Notes = append(r.Notes, writtenBack(cliID, path, gone, dryRun))
	}
	r.Payload = payload.String()
	if sameFields(cur, out) {
		return r, nil
	}

	if len(out) == 0 {
		delete(perm, "bash")
	} else {
		perm["bash"] = out
	}
	if len(perm) == 0 {
		delete(doc, "permission")
	} else {
		doc["permission"] = perm
	}
	data, err := encodeJSONLike(before, doc)
	if err != nil {
		return r, err
	}
	r.Changed = true
	if dryRun {
		r.Diff = mcpDiff(path, string(before), string(data))
		return r, nil
	}
	if len(before) > 0 {
		if _, err := backup(l.BackupsDir(), path); err != nil {
			return r, err
		}
	}
	return r, writeVendorFile(path, string(before), data, 0o644)
}

// shellDenied reports whether the user's default for the shell is deny, which no allow may lift.
func shellDenied(perm map[string]any, bash orderedObject, base map[string]LockItem) bool {
	for _, f := range bash {
		if _, ours := base[f.Key]; !ours && strings.Trim(f.Key, "*") == "" {
			return f.Value == string(hooks.Deny)
		}
	}
	for k, v := range perm {
		if k != "bash" && matchesShell(k) && v == string(hooks.Deny) {
			return true
		}
	}
	return false
}

// findShadows names what beats swrm's run in permission.bash: the last match wins, opencode.jsonc after opencode.json.
func (r *PermissionMapResult) findShadows(cliID, path string, data []byte, doc map[string]any, entries []hooks.PermEntry) error {
	hasDeny := slices.ContainsFunc(entries, func(e hooks.PermEntry) bool { return e.Action == hooks.Deny })
	check := func(file string, data []byte, doc map[string]any, later bool) error {
		var by []string
		if _, v2 := doc["permissions"].([]any); v2 {
			by = append(by, "an OpenCode 2 `permissions` list")
		}
		switch perm := doc["permission"].(type) {
		case string:
			if later && weakens(perm, hasDeny) {
				by = append(by, "`permission`")
			}
		case map[string]any:
			order, err := keyOrderOf(data)
			if err != nil {
				return err
			}
			for _, k := range order.sub["permission"].keys {
				if later && matchesShell(k) && weakens(perm[k], hasDeny) {
					by = append(by, fmt.Sprintf("permission %q", k))
				}
				later = later || k == "bash" && perm["bash"] != nil
			}
		}
		if len(by) == 0 {
			return nil
		}
		what := strings.Join(by, " and ") + " in " + file
		r.Shadowed, r.ShadowedBy = true, what
		r.Notes = append(r.Notes, fmt.Sprintf("%s %s is read after permission.bash and the last match wins — the guard rules swrm writes there may not apply", cliID, what))
		return nil
	}
	if err := check(path, data, doc, false); err != nil {
		return err
	}
	jsonc := strings.TrimSuffix(path, ".json") + ".jsonc"
	raw, err := os.ReadFile(jsonc)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	plain := stripJSONC(raw)
	over := map[string]any{}
	if err := decodeJSON(plain, &over); err != nil {
		r.Notes = append(r.Notes, fmt.Sprintf("%s cannot read %s (%v) — a permission there would override the guard rules", cliID, jsonc, err))
		return nil
	}
	return check(jsonc, plain, over, true)
}

// matchesShell reports whether a permission key covers the shell tool (bash in OpenCode 1, shell in 2).
func matchesShell(key string) bool {
	for _, tool := range []string{"bash", "shell"} {
		if ok, _ := filepath.Match(key, tool); ok {
			return true
		}
	}
	return false
}

// weakens reports whether a permission value lifts a deny or an ask.
func weakens(v any, hasDeny bool) bool {
	switch v := v.(type) {
	case string:
		return v == "allow" || v == "ask" && hasDeny
	case map[string]any:
		for _, action := range v {
			if weakens(action, hasDeny) {
				return true
			}
		}
	}
	return false
}

// stripJSONC blanks comments and trailing commas outside strings.
func stripJSONC(data []byte) []byte {
	out := slices.Clone(data)
	comma := -1
	for i := 0; i < len(out); i++ {
		switch c := out[i]; {
		case c == '"':
			comma = -1
			for i++; i < len(out) && out[i] != '"'; i++ {
				if out[i] == '\\' {
					i++
				}
			}
		case c == '/' && i+1 < len(out) && (out[i+1] == '/' || out[i+1] == '*'):
			end := len(out)
			if out[i+1] == '/' {
				if n := bytes.IndexByte(out[i:], '\n'); n >= 0 {
					end = i + n
				}
			} else if n := bytes.Index(out[i+2:], []byte("*/")); n >= 0 {
				end = i + 2 + n + 2
			}
			for ; i < end; i++ {
				out[i] = ' '
			}
			i--
		case c == ',':
			comma = i
		case c == '}' || c == ']':
			if comma >= 0 {
				out[comma] = ' '
			}
			comma = -1
		case c != ' ' && c != '\t' && c != '\n' && c != '\r':
			comma = -1
		}
	}
	return out
}

// bashKeyOrder lists permission.bash's keys in document order. Without it the
// map is last-match-wins in an unknown order, so it is an error, never a sort.
func bashKeyOrder(data []byte, bash map[string]any) ([]string, error) {
	order, err := keyOrderOf(data)
	if err != nil {
		return nil, fmt.Errorf("cannot read the order of permission.bash: %w", err)
	}
	if order != nil && order.sub["permission"] != nil && order.sub["permission"].sub["bash"] != nil {
		if keys := order.sub["permission"].sub["bash"].keys; len(keys) == len(bash) {
			return keys, nil
		}
	}
	return nil, errors.New("cannot read the order of permission.bash")
}

func sameFields(a, b orderedObject) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Key != b[i].Key || !reflect.DeepEqual(a[i].Value, b[i].Value) {
			return false
		}
	}
	return true
}
