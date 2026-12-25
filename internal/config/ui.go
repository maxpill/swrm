// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package config

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/maxpill/swrm/internal/filelock"
)

// UIState is the handful of choices swrm should remember between runs. It is
// deliberately not part of the session cache: that file is derived data and
// gets discarded on a version bump, and these are the user's decisions.
type UIState struct {
	// NewChatBackend is what the session browser's "new chat" row is set to:
	// a CLI id to launch, or "swrm" for swrm's own chat screen.
	NewChatBackend string `json:"newChatBackend,omitempty"`
	// MonthlyBudgetUSD caps spend across every CLI, calendar month, local
	// time. Zero means no budget, which is the default — swrm does not
	// invent a limit for someone who never asked for one.
	MonthlyBudgetUSD float64 `json:"monthlyBudgetUsd,omitempty"`
	// SessionGrouping is how the session browser is grouped: flat, by cli or
	// by project.
	SessionGrouping int `json:"sessionGrouping,omitempty"`
	// LastHandoffTarget is the handoff picker entry used last, preselected
	// next time.
	LastHandoffTarget string `json:"lastHandoffTarget,omitempty"`
	// NotifyOff stops the notification for a running session that needs the user.
	NotifyOff bool `json:"notifyOff,omitempty"`
}

func UIStatePath() string { return filepath.Join(Home(), "ui.json") }

// LoadUIState never fails: a missing or unreadable file means defaults. Use
// ReadUIState where an unreadable file matters.
func LoadUIState() UIState {
	s, _ := ReadUIState()
	return s
}

// ReadUIState reads ui.json. A file that cannot be read stays where it is, so
// every launch says so until it is fixed; a missing one is the defaults.
func ReadUIState() (UIState, error) {
	data, err := os.ReadFile(UIStatePath())
	if os.IsNotExist(err) {
		return UIState{}, nil
	}
	if err != nil {
		return UIState{}, err
	}
	var s UIState
	if err := json.Unmarshal(data, &s); err != nil {
		return UIState{}, fmt.Errorf("%s does not parse: %w", UIStatePath(), err)
	}
	return s, nil
}

// UpdateUIState is a load-change-save under a cross-process lock. It never
// saves over a file it could not read.
func UpdateUIState(change func(*UIState)) error {
	if err := os.MkdirAll(Home(), 0o755); err != nil {
		return err
	}
	release, err := filelock.Acquire(context.Background(), UIStatePath()+".lock")
	if err != nil {
		return err
	}
	defer release()
	s, err := ReadUIState()
	if err != nil {
		return err
	}
	change(&s)
	return s.Save()
}

func (s UIState) Save() error {
	if err := os.MkdirAll(Home(), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	// Written via a temp file: a truncated ui.json on a crash would silently
	// reset the user's choices.
	return WriteFileAtomic(UIStatePath(), append(data, '\n'), 0o644)
}
