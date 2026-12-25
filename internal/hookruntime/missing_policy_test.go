// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package hookruntime

import (
	"strings"
	"testing"
)

// The policy is read once, with no stat before it; a missing file still
// denies with the reason and the remedy.
func TestEvalMissingPolicySaysUnreadableAndNamesSync(t *testing.T) {
	r := evalWith(t, "", bashPayload)
	if !strings.Contains(r.Verdict.Message, "unreadable") || !strings.Contains(r.Verdict.Message, "swrm sync") {
		t.Errorf("message = %q", r.Verdict.Message)
	}
	r = evalWith(t, "[[rules]]\n", bashPayload)
	if r.Failure == nil || !strings.Contains(r.Verdict.Message, "policy load: ") || !strings.Contains(r.Verdict.Message, "unknown key") {
		t.Errorf("a policy Parse refuses must deny with its reason: %+v", r)
	}
}
