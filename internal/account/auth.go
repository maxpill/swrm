// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package account

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/variant"
)

// Login is who a variant was signed in as when it was last asked.
type Login struct {
	adapter.Auth
	CheckedAt time.Time `json:"checkedAt"`
}

func (l Login) checkedAt() time.Time { return l.CheckedAt }

// Known reports whether the CLI ever answered.
func (l Login) Known() bool { return !l.CheckedAt.IsZero() }

// SignedOut reports a CLI that said nobody is signed in, not one that said nothing.
func (l Login) SignedOut() bool { return l.Known() && !l.SignedIn }

var authFile = cacheFile[Login]{"auth.json"}

const (
	authTTL = 10 * time.Minute
	// authProbeLimit bounds one CLI's own status command.
	authProbeLimit = 10 * time.Second
)

// ErrProvider is the reason a provider preset has no login to ask about.
var ErrProvider = errors.New("a provider preset has no account of its own")

// LoginFor asks a's CLI who is signed in under v; fresh skips a recent answer.
// An error means nobody could tell, never that nobody is signed in: it comes
// with the last known answer and is not cached.
func LoginFor(ctx context.Context, a adapter.Adapter, v *variant.Variant, fresh bool) (Login, error) {
	if v.IsPreset() {
		return Login{}, ErrProvider
	}
	last, ok := authFile.load()[cacheKey(v)]
	if ok && !fresh && time.Since(last.CheckedAt) < authTTL {
		return last, nil
	}
	prober, ok := a.(adapter.AuthProber)
	if !ok {
		return last, adapter.ErrNotSupported
	}
	env, err := EnvErr(v)
	if err != nil {
		return last, err
	}
	ctx, cancel := context.WithTimeout(ctx, authProbeLimit)
	defer cancel()
	auth, err := prober.AuthStatus(ctx, env)
	if err != nil {
		return last, err
	}
	l := Login{Auth: auth, CheckedAt: time.Now()}
	authFile.edit(func(m map[string]Login) { m[cacheKey(v)] = l })
	return l, nil
}

// SameAccount reports two logins that are one account in one organization, so
// neither adds quota to the other. CLIs that name no account never match.
func SameAccount(a, b Login) bool {
	return a.SignedIn && b.SignedIn && a.Account != "" && a.Account == b.Account && a.OrgID == b.OrgID
}

// Twins maps each variant's name to the others of its CLI signed in to the
// same account. A variant with an env of its own is a deliberate second way
// to launch an account, and one with nothing of its own is standard by another
// name; both are left out.
func Twins(vs []variant.Variant, logins map[string]Login) map[string][]string {
	out := map[string][]string{}
	vs = slices.DeleteFunc(slices.Clone(vs), func(v variant.Variant) bool { return len(v.Env) > 0 || v.IsNoOp() })
	for _, a := range vs {
		for _, b := range vs {
			if a.Name == b.Name || a.CLI != b.CLI {
				continue
			}
			if SameAccount(logins[a.Target()], logins[b.Target()]) {
				out[a.Target()] = append(out[a.Target()], b.Name)
			}
		}
		slices.Sort(out[a.Target()])
	}
	return out
}
