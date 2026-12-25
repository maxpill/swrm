// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/maxpill/swrm/internal/adapter"
)

// claudeSettingsLocal are the settings.json keys that stay with their home:
// credentials and provider endpoints, the env a variant launches with, the
// hooks and plugins swrm manages per target, the switch that turns every hook
// (the guard) off, and auto-mode trust.
var claudeSettingsLocal = map[string]bool{
	"env": true, "hooks": true, "disableAllHooks": true, "enabledPlugins": true, "autoMode": true,
	"providers": true, "advisorModel": true, "apiKeyHelper": true,
	"awsAuthRefresh": true, "gcpAuthRefresh": true, "awsCredentialExport": true, "otelHeadersHelper": true, "proxyAuthHelper": true,
	"forceLoginMethod": true, "forceLoginOrgUUID": true, "forceLoginOrgUUIDList": true, "forceLoginGatewayUrl": true,
	"gatewayInternalNetworks": true, "inferenceIdpOidc": true, "allowNestedModelAccessUnderForceLogin": true,
}

// claudeSettingsMerge fills dst with every shareable top-level key of src that
// dst lacks; dst's own values always win. A missing src is no change. The
// permission rules swrm wrote (owned) neither travel nor count as dst's own.
// planned adds what this pass would already have written to a file.
func claudeSettingsMerge(src, dst string, srcOwned, dstOwned map[string]LockItem, planned func(path string, doc map[string]any)) (before string, doc map[string]any, added []string, err error) {
	srcData, err := os.ReadFile(src)
	if err != nil && !os.IsNotExist(err) {
		return "", nil, nil, err
	}
	from := map[string]any{}
	if err := decodeJSON(srcData, &from); err != nil {
		return "", nil, nil, fmt.Errorf("parse %s: %w", src, err)
	}
	planned(src, from)
	if len(from) == 0 {
		return "", nil, nil, nil
	}
	doc = map[string]any{}
	if data, err := os.ReadFile(dst); err == nil {
		before = string(data)
		if err := decodeJSON(data, &doc); err != nil {
			return "", nil, nil, fmt.Errorf("parse %s: %w", dst, err)
		}
	} else if !os.IsNotExist(err) {
		return "", nil, nil, err
	}
	planned(dst, doc)
	var keys []string
	if order, _ := keyOrderOf(srcData); order != nil {
		keys = order.keys
	}
	for _, k := range slices.Sorted(maps.Keys(from)) {
		if !slices.Contains(keys, k) {
			keys = append(keys, k)
		}
	}
	dropOwnedPermissions(from, srcOwned)
	if onlyOwnedPermissions(from, nil) {
		delete(from, "permissions")
	}
	if _, have := from["permissions"]; have && onlyOwnedPermissions(doc, dstOwned) {
		delete(doc, "permissions")
	}
	for _, k := range keys {
		v, ok := from[k]
		if _, have := doc[k]; have || !ok || claudeSettingsLocal[k] {
			continue
		}
		doc[k] = v
		added = append(added, k)
	}
	return before, doc, added, nil
}

// ClaudeSettingsParity writes the keys a Claude profile's settings.json (dst)
// lacks from the primary one (src) and returns their names.
func ClaudeSettingsParity(src, dst string) (added []string, err error) {
	lock, err := LoadLock(Default().LockPath())
	if err != nil {
		return nil, err
	}
	err = retryVendor(func() error {
		added, err = claudeSettingsParityOnce(src, dst, lock.Baseline("claude", permissionsKind, src))
		return err
	})
	return added, err
}

func claudeSettingsParityOnce(src, dst string, srcOwned map[string]LockItem) ([]string, error) {
	before, doc, added, err := claudeSettingsMerge(src, dst, srcOwned, nil, func(string, map[string]any) {})
	if err != nil || len(added) == 0 {
		return nil, err
	}
	data, err := encodeJSONLike([]byte(before), doc)
	if err != nil {
		return nil, err
	}
	return added, writeVendorFile(dst, before, data, 0o600)
}

// syncClaudeProfileSettings keeps a Claude profile home's settings.json at
// parity with the default home's, so a profile never silently runs without
// the statusline, permissions or skill overrides the user set once. It returns
// the settings it added and, in a dry run, the file it would leave, which the
// permissions step builds on.
func (l Layout) syncClaudeProfileSettings(installed []adapter.Installed, a adapter.Adapter, lock *Lock, policyHeld bool, planned func(string, map[string]any), dryRun bool, rep *SyncReport) (got map[string]any, would *string) {
	if a.Info().ID != "claude" || !isProfile(a) {
		return nil, nil
	}
	src := ""
	for _, in := range installed {
		if in.Adapter.Info().ID == "claude" && !isProfile(in.Adapter) {
			src = in.Adapter.ConfigTargets().Hooks.ConfigPath
		}
	}
	dst := a.ConfigTargets().Hooks.ConfigPath
	if src == "" || dst == "" || src == dst {
		return nil, nil
	}
	label := targetLabel(a)
	var dstOwned map[string]LockItem
	if !policyHeld { // else the rules taken out here would not be written anew
		dstOwned = lock.Baseline("claude", permissionsKind, dst)
	}
	for attempt := 0; ; attempt++ {
		before, doc, added, err := claudeSettingsMerge(src, dst, lock.Baseline("claude", permissionsKind, src), dstOwned, planned)
		if err != nil {
			rep.Errs = append(rep.Errs, fmt.Errorf("%s settings: %w", label, err))
			return nil, nil
		}
		if len(added) == 0 {
			return nil, nil
		}
		line := fmt.Sprintf("%-12s settings    → %s (+%s)", label, dst, strings.Join(added, ", "))
		data, err := encodeJSONLike([]byte(before), doc)
		if err != nil {
			rep.Errs = append(rep.Errs, fmt.Errorf("%s settings: %w", label, err))
			return nil, nil
		}
		// The user's permissions came in, and with them the rules swrm had there: those are written anew.
		settled := func() {
			if slices.Contains(added, "permissions") {
				lock.SetBaseline("claude", permissionsKind, dst, nil)
			}
		}
		if dryRun {
			rep.Lines = append(rep.Lines, line)
			rep.addDiff(label, "settings", mcpDiff(dst, before, string(data)))
			settled()
			after := string(data)
			return pick(doc, added), &after
		}
		if before != "" {
			if _, err := backup(l.BackupsDir(), dst); err != nil {
				rep.Errs = append(rep.Errs, fmt.Errorf("%s settings: %w", label, err))
				return nil, nil
			}
		}
		err = writeVendorFile(dst, before, data, 0o600)
		switch {
		case err == nil:
			settled()
			rep.Lines = append(rep.Lines, line)
			return pick(doc, added), nil
		case errors.Is(err, ErrFileChanged) && attempt == 0:
			continue
		case errors.Is(err, ErrFileChanged):
			rep.Notes = append(rep.Notes, fmt.Sprintf("%-12s settings %s changed while swrm wrote it — left for the next sync", label, dst))
		default:
			rep.Errs = append(rep.Errs, fmt.Errorf("%s settings: %w", label, err))
		}
		return nil, nil
	}
}

func pick(doc map[string]any, keys []string) map[string]any {
	out := map[string]any{}
	for _, k := range keys {
		out[k] = doc[k]
	}
	return out
}
