// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package doctor

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/maxpill/swrm/internal/account"
	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/store"
	"github.com/maxpill/swrm/internal/store/hooks"
	"github.com/maxpill/swrm/internal/variant"
)

// profileChecks asks each CLI who its profiles are signed in as and has one row
// per profile, by CLI: the account, or what about it needs fixing.
func profileChecks(ctx context.Context, vStore *variant.Store, dets map[string]adapter.Detection) map[string][]Check {
	clis := slices.DeleteFunc(account.Profiles(vStore, adapter.All(), dets, ""), func(c account.CLIStatus) bool {
		return !c.Detection.Installed || len(c.Profiles) == 1 // standard alone
	})
	account.Refresh(ctx, adapter.All(), clis, false)
	out := map[string][]Check{}
	for _, c := range clis {
		for _, p := range c.Profiles {
			if p.IsStandard {
				continue
			}
			row := Check{CLI: c.ID, Name: "@" + p.Name, Status: OK, Detail: p.Who()}
			if warnings := p.Warnings(); len(warnings) > 0 {
				row.Status, row.Detail = Warn, strings.Join(warnings, "; ")
				if p.Login.SignedOut() && p.Home != "" {
					row.Detail += " — `swrm profile login " + p.Target() + "`"
				}
			} else if p.Unknown != "" {
				row.Status, row.Detail = Skip, p.Unknown
			}
			out[c.ID] = append(out[c.ID], row)
		}
	}
	return out
}

// agyProfileGuardChecks warns for an Antigravity profile whose hooks.json has
// no swrm entry: the profile is its own HOME, so the guard reaches it only
// through the link a launch makes, or not at all if it keeps its own file.
func agyProfileGuardChecks(l store.Layout, id string, t adapter.ConfigTargets, variants []variant.Variant) []Check {
	policy, err := hooks.Load(l.HookPolicyPath())
	if err != nil || len(policy.Rules) == 0 || t.Hooks.ConfigPath == "" {
		return nil
	}
	home, err := config.UserHome()
	if err != nil {
		return nil
	}
	rel, err := filepath.Rel(home, t.Hooks.ConfigPath)
	if err != nil || !filepath.IsLocal(rel) {
		return nil
	}
	var out []Check
	for _, v := range variants {
		if v.Home == "" {
			continue
		}
		pt := t
		pt.Hooks.ConfigPath = filepath.Join(v.Home, rel)
		if store.CurrentHookCommand(id, pt) != "" {
			continue
		}
		detail := "guard not active: " + pt.Hooks.ConfigPath + " has no swrm entry — remove it and launch `swrm " + id + "@" + v.Name + "` to link the shared one"
		if _, err := os.Lstat(pt.Hooks.ConfigPath); os.IsNotExist(err) {
			detail = "guard not active until the first `swrm " + id + "@" + v.Name + "` launch links the shared hooks.json"
		}
		out = append(out, Check{CLI: id + "@" + v.Name, Name: "hooks", Status: Warn, Detail: detail})
	}
	return out
}

// variantProfileChecks checks each profile home once per rules file, the way
// sync's withProfileHomes picks them, so variants sharing a home add one row set.
func variantProfileChecks(l store.Layout, lock *store.Lock, a adapter.Adapter, id, configHome string, variants []variant.Variant, plugins store.PluginContents, m *store.Manifest, primary, primaryRules string) []Check {
	hs, ok := a.(adapter.HomeScoped)
	if !ok {
		return nil
	}
	var out []Check
	seen := map[string]bool{a.ConfigTargets().RulesFile: true}
	for _, v := range variants {
		if v.Home == "" || filepath.Clean(v.Home) == filepath.Clean(configHome) {
			continue
		}
		scoped := hs.ForHome(v.Home)
		rf := scoped.ConfigTargets().RulesFile
		if seen[rf] {
			continue
		}
		seen[rf] = true
		out = append(out, profileSyncChecks(l, lock, scoped, id, id+"@"+v.Name, plugins, m, primary, primaryRules)...)
		out = append(out, modelCheck(l, lock, id+"@"+v.Name, scoped.ConfigTargets().Models, a.ConfigTargets().Models.Path, m))
	}
	return out
}

func profileSyncChecks(l store.Layout, lock *store.Lock, scoped adapter.Adapter, cliID, label string, plugins store.PluginContents, m *store.Manifest, primary, primaryRules string) []Check {
	t := scoped.ConfigTargets()
	out := []Check{
		skillLinkCheck(l, cliID, t, m),
		rulesCheckWithMode(l, lock, cliID, t, primary, primaryRules, true),
		itemsCheck(l, lock, "command", cliID, t, m),
		itemsCheck(l, lock, "agent", cliID, t, m),
		mcpCheck(l, lock, scoped, plugins, m),
		hooksCheck(l, lock, cliID, t, swrmBinary()),
	}
	out = append(out, permissionsCheck(l, lock, cliID, t)...)
	for i := range out {
		out[i].CLI = label
	}
	return out
}

// claudeHomes is the default Claude home and every profile home.
func claudeHomes(home string, vStore *variant.Store) []string {
	homes := []string{home}
	if vStore != nil {
		for _, v := range vStore.ForCLI("claude") {
			if v.Home != "" {
				homes = append(homes, v.Home)
			}
		}
	}
	return homes
}
