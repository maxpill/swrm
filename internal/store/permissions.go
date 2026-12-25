// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/store/hooks"
)

const permissionsKind = "permissions"

// PermissionsResult is what carrying the policy into a CLI's own permission
// rules did, or would do.
type PermissionsResult struct {
	Native hooks.Native
	// Items are the entries swrm owns: entry → the decision it is written under.
	Items   map[string]LockItem
	Payload string
	Changed bool
	Diff    string
	Notes   []string
	Foreign bool // the rules file is the user's own
}

func (r *PermissionsResult) own(entry string, d hooks.Decision) {
	r.Items[entry] = LockItem{Fingerprint: string(d)}
	r.Payload += string(d) + "\t" + entry + "\n"
}

// SyncPermissions writes the policy into a CLI's own permission format, the
// second layer behind the hook. An entry is swrm's only when base says swrm
// wrote it. would replaces the file's content in a dry run; intend, called
// right before a write, records what is about to be swrm's.
func (l Layout) SyncPermissions(cliID string, spec adapter.PermissionsSpec, base map[string]LockItem, would *string, intend func(map[string]LockItem) error, dryRun bool) (r PermissionsResult, err error) {
	if spec.Path == "" || spec.Format == adapter.PermissionsNone {
		return r, nil
	}
	policy, err := hooks.Load(l.HookPolicyPath())
	if err != nil {
		return r, err
	}
	native := policy.Native(cliID, spec.Format)
	err = retryVendor(func() error {
		r = PermissionsResult{Native: native, Items: map[string]LockItem{}}
		before, exists, err := readOrEmpty(spec.Path)
		if err != nil {
			return err
		}
		if would != nil {
			before = *would
		}
		var after string
		if spec.Format == adapter.PermissionsCodex {
			after, err = r.codexRules(cliID, spec.Path, before, exists, base, dryRun)
		} else {
			after, err = r.permissionLists(cliID, spec.Path, before, base, dryRun)
		}
		if err != nil || after == before {
			return err
		}
		r.Changed = true
		if dryRun {
			r.Diff = mcpDiff(spec.Path, before, after)
			return nil
		}
		if exists {
			if _, err := backup(l.BackupsDir(), spec.Path); err != nil {
				return err
			}
		}
		if intend != nil {
			if err := intend(r.Items); err != nil {
				return err
			}
		}
		if after == "" {
			return os.Remove(spec.Path)
		}
		return writeVendorFile(spec.Path, before, []byte(after), 0o644)
	})
	return r, err
}

func readOrEmpty(path string) (content string, exists bool, err error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	return string(data), err == nil, err
}

var permissionTiers = []hooks.Decision{hooks.Deny, hooks.Ask, hooks.Allow}

// permissionLists puts the entries into permissions.deny|ask|allow. The CLI
// lets the stricter list win, so a user's entry never has to move.
func (r *PermissionsResult) permissionLists(cliID, path, before string, base map[string]LockItem, dryRun bool) (string, error) {
	doc := map[string]any{}
	if err := decodeJSON([]byte(before), &doc); err != nil {
		return "", fmt.Errorf("parse %s: %w", path, err)
	}
	lists, err := permissionListsOf(doc)
	if err != nil {
		if len(r.Native.Entries)+len(base) == 0 {
			return before, nil
		}
		return "", fmt.Errorf("%s: %w — left unchanged", path, err)
	}
	present := func(entry string) bool {
		return slices.ContainsFunc(permissionTiers, func(d hooks.Decision) bool { return slices.Contains(lists[d], any(entry)) })
	}
	had := map[string]bool{}
	for entry := range base {
		had[entry] = present(entry)
	}
	want := map[string]hooks.Decision{}
	for _, e := range r.Native.Entries {
		want[e.Text] = e.Decision
	}
	changed := removeOwned(lists, base, want)
	for _, e := range r.Native.Entries {
		if slices.Contains(lists[e.Decision], any(e.Text)) {
			if base[e.Text].Fingerprint == string(e.Decision) {
				r.own(e.Text, e.Decision)
			}
			continue
		}
		lists[e.Decision] = append(lists[e.Decision], e.Text)
		changed = true
		r.own(e.Text, e.Decision)
	}
	if gone := missingItems(base, r.Items, func(k string) bool { return had[k] }); len(gone) > 0 {
		r.Notes = append(r.Notes, writtenBack(cliID, path, gone, dryRun))
	}
	if !changed {
		return before, nil
	}
	setPermissionLists(doc, lists)
	data, err := encodeJSONLike([]byte(before), doc)
	return string(data), err
}

// permissionListsOf reads the three lists; one that is not a list is an error.
func permissionListsOf(doc map[string]any) (map[hooks.Decision][]any, error) {
	lists := map[hooks.Decision][]any{}
	if doc["permissions"] == nil {
		return lists, nil
	}
	perm, ok := doc["permissions"].(map[string]any)
	if !ok {
		return nil, errors.New("permissions is not an object")
	}
	for _, d := range permissionTiers {
		v, ok := perm[string(d)].([]any)
		if !ok && perm[string(d)] != nil {
			return nil, fmt.Errorf("permissions.%s is not a list", d)
		}
		if ok {
			lists[d] = v
		}
	}
	return lists, nil
}

// removeOwned takes out what swrm wrote and no longer wants there, one copy each.
func removeOwned(lists map[hooks.Decision][]any, owned map[string]LockItem, want map[string]hooks.Decision) (changed bool) {
	for entry, it := range owned {
		d := hooks.Decision(it.Fingerprint)
		if want[entry] == d {
			continue
		}
		if i := slices.Index(lists[d], any(entry)); i >= 0 {
			lists[d] = slices.Delete(slices.Clone(lists[d]), i, i+1)
			changed = true
		}
	}
	return changed
}

func setPermissionLists(doc map[string]any, lists map[hooks.Decision][]any) {
	perm, _ := doc["permissions"].(map[string]any)
	if perm == nil {
		perm = map[string]any{}
	}
	for d, list := range lists {
		if len(list) > 0 {
			perm[string(d)] = list
		} else if old, _ := perm[string(d)].([]any); len(old) > 0 {
			delete(perm, string(d))
		}
	}
	if len(perm) == 0 {
		delete(doc, "permissions")
	} else {
		doc["permissions"] = perm
	}
}

// dropOwnedPermissions leaves only the user's own rules in doc.
func dropOwnedPermissions(doc map[string]any, owned map[string]LockItem) {
	lists, err := permissionListsOf(doc)
	if err == nil && removeOwned(lists, owned, nil) {
		setPermissionLists(doc, lists)
	}
}

// onlyOwnedPermissions reports whether doc's permissions hold nothing but swrm's rules.
func onlyOwnedPermissions(doc map[string]any, owned map[string]LockItem) bool {
	perm, ok := doc["permissions"].(map[string]any)
	if !ok {
		return false
	}
	rest := map[string]any{"permissions": maps.Clone(perm)}
	dropOwnedPermissions(rest, owned)
	left, _ := rest["permissions"].(map[string]any)
	return len(left) == 0
}

const codexRulesMarker = "# swrm-managed:"

const codexRulesHeader = codexRulesMarker + " written by `swrm sync` from the guard policy; edits are overwritten, put your own rules in another file."

// codexRules renders swrm's own .rules file, or leaves a user's file of that name alone.
func (r *PermissionsResult) codexRules(cliID, path, before string, exists bool, base map[string]LockItem, dryRun bool) (string, error) {
	st, err := os.Lstat(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	if exists && !strings.HasPrefix(before, codexRulesMarker) || err == nil && !st.Mode().IsRegular() {
		if len(r.Native.Entries) > 0 {
			r.Foreign = true
			r.Notes = append(r.Notes, fmt.Sprintf("%s %s is not swrm's — left alone, so the guard rules are not written there", cliID, path))
		}
		return before, nil
	}
	var b strings.Builder
	for _, e := range r.Native.Entries {
		decision := "forbidden"
		if e.Decision == hooks.Ask {
			decision = "prompt"
		}
		words := make([]string, len(e.Words))
		for i, w := range e.Words {
			words[i] = starlarkString(w)
		}
		fmt.Fprintf(&b, "prefix_rule(pattern=[%s], decision=%q, justification=%s)\n", strings.Join(words, ", "), decision, starlarkString(e.Message))
		r.own(e.Text, e.Decision)
	}
	after := ""
	if b.Len() > 0 {
		after = codexRulesHeader + "\n" + b.String()
	}
	if gone := missingItems(base, r.Items, func(k string) bool {
		return strings.Contains(before, codexPattern(k))
	}); len(gone) > 0 {
		r.Notes = append(r.Notes, writtenBack(cliID, path, gone, dryRun))
	}
	return after, nil
}

func codexPattern(entry string) string {
	return `prefix_rule(pattern=["` + strings.ReplaceAll(entry, " ", `", "`) + `"],`
}

func starlarkString(s string) string {
	s = strings.Join(strings.Fields(adapter.StripControls(s)), " ")
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

// missingItems are the entries of base still wanted that the file no longer holds.
func missingItems(base, want map[string]LockItem, present func(string) bool) []string {
	var gone []string
	for k, it := range want {
		if b, ok := base[k]; ok && b.Fingerprint == it.Fingerprint && !present(k) {
			gone = append(gone, k)
		}
	}
	slices.Sort(gone)
	return gone
}

func writtenBack(cliID, path string, gone []string, dryRun bool) string {
	verb := "were written back"
	if dryRun {
		verb = "would be written back"
	}
	return fmt.Sprintf("%s guard rules removed from %s %s: %s — a rule leaves every CLI with `swrm policy remove`", cliID, path, verb, shortList(gone, 5))
}

func shortList(items []string, n int) string {
	if len(items) <= n {
		return strings.Join(items, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(items[:n], ", "), len(items)-n)
}

// HookOnlySummary says in one line which rules only the hook enforces and why, or "".
func HookOnlySummary(n hooks.Native) string {
	var whys []string
	patterns, rules := map[string][]string{}, map[string][]string{}
	for _, h := range n.HookOnly {
		if patterns[h.Why] == nil {
			whys = append(whys, h.Why)
		}
		patterns[h.Why] = append(patterns[h.Why], strconv.Quote(h.Pattern))
		if !slices.Contains(rules[h.Why], h.RuleID) {
			rules[h.Why] = append(rules[h.Why], h.RuleID)
		}
	}
	parts := make([]string, len(whys))
	for i, why := range whys {
		names := shortList(rules[why], 5)
		if n := len(patterns[why]); why != hooks.WhyRegex && n <= 2 {
			names = strings.Join(patterns[why], ", ")
		} else if why != hooks.WhyRegex {
			names = fmt.Sprintf("%d patterns of %s", n, names)
		}
		parts[i] = why + ": " + names
	}
	return strings.Join(parts, "; ")
}

// syncTargetPermissions is the native-permissions step of one target.
func (l Layout) syncTargetPermissions(lock *Lock, a adapter.Adapter, would *string, dryRun bool, rep *SyncReport) {
	id, label, spec := a.Info().ID, targetLabel(a), a.ConfigTargets().Permissions
	if spec.Path == "" {
		return
	}
	base := lock.Baseline(id, permissionsKind, spec.Path)
	intend := func(items map[string]LockItem) error {
		// A sync killed after the write must still know these entries as swrm's.
		both := map[string]LockItem{}
		for k, it := range base {
			both[k] = it
		}
		for k, it := range items {
			both[k] = it
		}
		lock.SetBaseline(id, permissionsKind, spec.Path, both)
		return lock.Save(l.LockPath())
	}
	r, err := l.SyncPermissions(id, spec, base, would, intend, dryRun)
	if err != nil {
		if !dryRun {
			lock.SetBaseline(id, permissionsKind, spec.Path, base)
		}
		rep.fail(fmt.Errorf("%s permissions: %w", label, err))
		return
	}
	for _, n := range r.Notes {
		rep.Notes = append(rep.Notes, strings.Replace(n, id, label, 1))
	}
	if only := HookOnlySummary(r.Native); only != "" && !isProfile(a) {
		rep.Notes = append(rep.Notes, fmt.Sprintf("%s: only the hook enforces — %s", id, only))
	}
	if len(r.Native.Wider) > 0 && !isProfile(a) {
		rep.Notes = append(rep.Notes, fmt.Sprintf("%s matches by prefix, so its native rule for %s also covers longer commands", id, shortList(r.Native.Wider, 5)))
	}
	if r.Changed {
		rep.Lines = append(rep.Lines, fmt.Sprintf("%-12s permissions → %s", label, spec.Path))
		rep.addDiff(label, permissionsKind, r.Diff)
	}
	if !dryRun {
		lock.Set(id, permissionsKind, spec.Path, r.Payload)
		lock.SetBaseline(id, permissionsKind, spec.Path, r.Items)
	}
}
