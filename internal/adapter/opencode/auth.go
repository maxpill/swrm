// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package opencode

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/maxpill/swrm/internal/adapter"
)

// AuthStatus lists the providers OpenCode holds a credential for; it has no
// account of its own. 1.x prints that list only as decorated text.
func (a *Adapter) AuthStatus(ctx context.Context, env []string) (adapter.Auth, error) {
	bin, _ := a.binary()
	m, err := major(ctx, bin, "")
	if err != nil {
		return adapter.Auth{}, err
	}
	if m < 2 {
		return adapter.Auth{}, adapter.ErrNotSupported
	}
	out, _, code, err := adapter.StatusOutput(ctx, env, bin, "auth", "list", "--standalone", "--format", "json")
	if err != nil {
		return adapter.Auth{}, err
	}
	auth, err := parseAuthList([]byte(out))
	if code != 0 || err != nil {
		return adapter.Auth{}, fmt.Errorf("opencode auth list exited %d without a list", code)
	}
	return auth, nil
}

// parseAuthList reads [{id, name, connections:[{type: credential|env, …}]}].
// Verified against 2.5.1.
func parseAuthList(out []byte) (adapter.Auth, error) {
	var providers []struct {
		ID          string `json:"id"`
		Connections []struct {
			Type string `json:"type"`
		} `json:"connections"`
	}
	if err := json.Unmarshal(out, &providers); err != nil {
		return adapter.Auth{}, err
	}
	var names []string
	for _, p := range providers {
		if len(p.Connections) > 0 {
			names = append(names, p.ID)
		}
	}
	slices.Sort(names)
	return adapter.Auth{SignedIn: len(names) > 0, Detail: strings.Join(names, ", ")}, nil
}
