// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package claude

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
)

func (a *Adapter) AuthStatus(ctx context.Context, env []string) (adapter.Auth, error) {
	bin, _ := a.binary()
	out, _, code, err := adapter.StatusOutput(ctx, env, bin, "auth", "status", "--json")
	if err != nil {
		return adapter.Auth{}, err
	}
	auth, err := parseAuthStatus([]byte(out))
	if err != nil {
		return adapter.Auth{}, fmt.Errorf("claude auth status exited %d without a status it could be read from", code)
	}
	return auth, nil
}

// parseAuthStatus reads the JSON printed signed in (exit 0) and signed out
// (exit 1) alike. Verified against 2.1.x.
func parseAuthStatus(out []byte) (adapter.Auth, error) {
	var s struct {
		LoggedIn         *bool  `json:"loggedIn"`
		AuthMethod       string `json:"authMethod"`
		Email            string `json:"email"`
		OrgID            string `json:"orgId"`
		OrgName          string `json:"orgName"`
		SubscriptionType string `json:"subscriptionType"`
		PlanTier         string `json:"planTier"`
		LoginExpiresAt   any    `json:"loginExpiresAt"`
	}
	if err := json.Unmarshal(out, &s); err != nil {
		return adapter.Auth{}, err
	}
	if s.LoggedIn == nil {
		return adapter.Auth{}, fmt.Errorf("no loggedIn field")
	}
	if !*s.LoggedIn {
		return adapter.Auth{}, nil
	}
	auth := adapter.Auth{SignedIn: true, Account: s.Email, Org: s.OrgName, OrgID: s.OrgID, Plan: s.SubscriptionType}
	if s.Email == "" {
		auth.Detail = s.AuthMethod
	}
	// planTier "max_5x" says more than "max"; "other" says nothing.
	if s.SubscriptionType != "" && strings.HasPrefix(s.PlanTier, s.SubscriptionType) {
		auth.Plan = strings.ReplaceAll(s.PlanTier, "_", " ")
	}
	switch at := s.LoginExpiresAt.(type) {
	case string:
		auth.Expires, _ = time.Parse(time.RFC3339, at)
	case float64:
		auth.Expires = time.UnixMilli(int64(at))
	}
	return auth, nil
}
