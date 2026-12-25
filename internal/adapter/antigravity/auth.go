// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package antigravity

import (
	"context"
	"fmt"
	"strings"

	"github.com/maxpill/swrm/internal/adapter"
)

func (a *Adapter) AuthStatus(ctx context.Context, env []string) (adapter.Auth, error) {
	bin, _ := a.binary()
	out, errOut, code, err := adapter.StatusOutput(ctx, env, bin, "login", "--status")
	if err != nil {
		return adapter.Auth{}, err
	}
	return parseLoginStatus(out+"\n"+errOut, code)
}

// parseLoginStatus reads "Signed in as a@b.c (Google OAuth)." (exit 0) or
// "Error: not signed in; run 'agy login' to sign in" (exit 1). Verified against 1.6.
func parseLoginStatus(text string, code int) (adapter.Auth, error) {
	for _, l := range strings.Split(text, "\n") {
		l = strings.TrimPrefix(strings.TrimSpace(l), "Error: ")
		if strings.HasPrefix(l, "not signed in") {
			return adapter.Auth{}, nil
		}
		if who, ok := strings.CutPrefix(l, "Signed in as "); ok {
			who, _, _ = strings.Cut(who, " (")
			return adapter.Auth{SignedIn: true, Account: strings.TrimSuffix(who, ".")}, nil
		}
	}
	return adapter.Auth{}, fmt.Errorf("agy login --status exited %d without saying", code)
}
