// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package handoff

import (
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/maxpill/swrm/internal/adapter"
)

// Preview is what a handoff to one target will carry, worked out without
// writing anything: the delivery Run would try first, the sizes, and the text
// the model gets.
type Preview struct {
	Delivery Delivery
	Turns    int // of the source, carried verbatim
	Total    int
	Omitted  int
	Files    int
	Outputs  int
	Tokens   int // rough: characters / 4
	Last     string
	Text     string
	Dir      string // where it continues, when the recorded folder is gone
}

// PreviewOf describes req. It resolves the target's variant, so it reads
// variants.toml and may reach the keychain: call it off the UI's event loop.
func PreviewOf(req Request) (Preview, error) {
	var p Preview
	a, ok := adapter.ByID(req.Target.CLI)
	if !ok {
		return p, fmt.Errorf("no adapter for %s", req.Target.CLI)
	}
	cwd, moved, err := workdir(req)
	if err != nil {
		cwd = req.Session.Cwd
	}
	if moved {
		p.Dir = cwd
	}
	_, standard, err := resolveTarget(req.Target, cwd)
	if err != nil {
		return p, err
	}
	b := NewBundle(req.Session, req.Source, req.Msgs, req.Full)
	b.Summary, b.SummaryBy = req.Summary, req.SummaryBy
	b.DocPath = "<transcript file, written at launch>"
	p.Delivery = planIn(req.Session, a, standard, moved)
	if moved && p.Delivery.Reason == "" {
		p.Delivery.Reason = "project folder " + req.Session.Cwd + " is gone; continues in " + cwd
	}
	switch {
	case req.Mode == ModePrompt:
		p.Delivery = Delivery{Mode: ModePrompt, Reason: "prompt requested"}
	case req.Mode == ModeNative && p.Delivery.Mode == ModeFork:
		p.Delivery = Delivery{Mode: ModeNative}
	}
	p.Turns, p.Total, p.Omitted = len(b.tail()), len(b.All), b.Omitted
	p.Files, p.Outputs = len(filesTouched(b.All)), b.OutputsCarried()
	p.Last = LastRequest(b.All)
	switch p.Delivery.Mode {
	case ModeFork:
		p.Turns, p.Omitted, p.Outputs = len(b.All), 0, 0
		p.Text = fmt.Sprintf("%s continues session %s through its own fork: the whole conversation, tool calls included, as it was.", a.Info().DisplayName, req.Session.ID)
	case ModeNative:
		p.Text = RenderTurns(b.Turns())
	default:
		p.Text = PromptText(b, req.Note)
	}
	if p.Delivery.Mode != ModeFork {
		p.Tokens = utf8.RuneCountInString(p.Text) / 4
	}
	return p, nil
}

// RenderTurns shows a written session's turns for reading.
func RenderTurns(turns []adapter.SeedTurn) string {
	var w strings.Builder
	for i, t := range turns {
		if i > 0 {
			w.WriteString("\n\n")
		}
		if t.User {
			w.WriteString("── you ──\n")
		} else {
			w.WriteString("── assistant ──\n")
		}
		w.WriteString(t.Text)
	}
	return w.String()
}

// Print writes req's preview for `swrm handoff --print`.
func Print(w io.Writer, req Request) error {
	p, err := PreviewOf(req)
	if err != nil {
		return err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "mode: %s", p.Delivery.Mode)
	if p.Delivery.Reason != "" {
		fmt.Fprintf(&b, " (%s)", p.Delivery.Reason)
	}
	fmt.Fprintf(&b, "\nkeeps: %d of %d turns verbatim", p.Turns, p.Total)
	if p.Omitted > 0 {
		fmt.Fprintf(&b, ", %d accounted for in the opening message", p.Omitted)
	}
	fmt.Fprintf(&b, "\nfiles: %d · tool outputs: %d · ~%d tokens\n\n%s\n", p.Files, p.Outputs, p.Tokens, p.Text)
	_, err = io.WriteString(w, adapter.StripControls(b.String()))
	return err
}
