// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package configbundle

import (
	"slices"
	"testing"
)

func TestPlanListsWhatAPolicyAllows(t *testing.T) {
	l := newHome(t)
	b := Bundle{Files: []File{{Path: prefixSwrm + "store/hooks/policy.toml",
		Text: "[[rule]]\nid=\"x\"\nmatch=[\"curl *\",\"rm *\"]\ndecision=\"allow\"\n[[rule]]\nid=\"y\"\nmatch=[\"dd *\"]\ndecision=\"deny\"\n"}}}
	acts, err := Apply(l, b, ApplyOptions{DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(acts) != 1 || !slices.Equal(acts[0].Allows, []string{"x: curl *, rm *"}) {
		t.Errorf("%+v", acts)
	}
}
