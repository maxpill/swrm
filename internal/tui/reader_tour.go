// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/session"
)

// readerTour is a row of conversations another screen opened the reader on: J
// and K step along it, and esc goes back to that screen.
type readerTour struct {
	keys []string
	at   int
	back ScreenID
}

// openChatMsg opens the reader on the conversation the tour is at.
type openChatMsg struct {
	readerTour
	sess adapter.Session
	err  error
}

// findChat looks the conversation up in the session list, and has its CLI scanned
// when it is too new for that.
func findChat(tour readerTour) tea.Cmd {
	return func() tea.Msg {
		sess, err := sessionByKey(tour.keys[tour.at])
		return openChatMsg{readerTour: tour, sess: sess, err: err}
	}
}

func sessionByKey(key string) (adapter.Session, error) {
	cache, _ := session.Load(config.SessionCachePath())
	if sess := cache.ByKey(key); sess != nil {
		return *sess, nil
	}
	cli, _, _ := strings.Cut(key, "/")
	a, ok := adapter.ByID(cli)
	if !ok {
		return adapter.Session{}, fmt.Errorf("no adapter for %s", cli)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var failed error
	for res := range cache.Scan(ctx, []adapter.Adapter{a}) {
		if i := slices.IndexFunc(res.Sessions, func(s adapter.Session) bool { return session.Key(s) == key }); i >= 0 {
			return res.Sessions[i], nil
		}
		failed = res.Err
	}
	if failed != nil {
		return adapter.Session{}, failed
	}
	return adapter.Session{}, fmt.Errorf("%s has not written this conversation down yet", a.Info().DisplayName)
}

// tourKeys names the step along the tour where the reader offers to resume.
func tourKeys(keys []key.Binding) []key.Binding {
	step := readerBindings.PrevSession
	step.SetHelp("J/K", "other rounds")
	out := slices.Clone(keys)
	for i, k := range out {
		if k.Help() == readerBindings.Open.Help() {
			out[i] = step
		}
	}
	return out
}

// openTour opens what findChat found.
func (s *sessionsScreen) openTour(msg openChatMsg) tea.Cmd {
	if msg.err != nil {
		if s.reader != nil && s.tour != nil {
			s.reader.note = msg.err.Error()
		}
		return nil
	}
	cmd := s.openReader(msg.sess)
	s.tour = &msg.readerTour
	return cmd
}
