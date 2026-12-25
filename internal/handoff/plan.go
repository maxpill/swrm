// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package handoff

import (
	"github.com/maxpill/swrm/internal/adapter"
)

// Mode is how a conversation reaches its target.
type Mode string

const (
	// ModeFork continues the session through the CLI's own fork: same CLI,
	// same account, same provider, so its native records carry over whole.
	ModeFork Mode = "fork"
	// ModeNative writes the bundle as a session of the target CLI and resumes
	// it, so the model reads the turns as its own history.
	ModeNative Mode = "native"
	// ModePrompt sends the bundle as the first message, for a CLI whose
	// sessions swrm cannot write — and as every other mode's fallback.
	ModePrompt Mode = "prompt"
)

// Delivery is the chosen mode and, when it is not the best one, why.
type Delivery struct {
	Mode   Mode
	Reason string
}

// Plan picks the delivery for continuing src in tgt. standard is whether the
// target resolved to the CLI's standard variant: a preset or a profile is
// another provider or account, whose model cannot verify the source's
// thinking signatures, so it gets a written copy rather than a fork.
func Plan(src adapter.Session, tgt adapter.Adapter, standard bool) Delivery {
	return planIn(src, tgt, standard, false)
}

// planIn is Plan for a session continued outside its recorded folder
// (moved): a fork resumes in that folder, so it is never chosen.
func planIn(src adapter.Session, tgt adapter.Adapter, standard, moved bool) Delivery {
	if !moved && tgt.Info().ID == src.CLI && standard {
		if f, ok := tgt.(adapter.Forker); ok {
			if _, err := f.ForkCommand(src); err == nil {
				return Delivery{Mode: ModeFork}
			}
		}
	}
	if _, ok := tgt.(adapter.Seeder); ok {
		return Delivery{Mode: ModeNative}
	}
	return Delivery{Mode: ModePrompt, Reason: tgt.Info().DisplayName + " sessions cannot be written by swrm"}
}
