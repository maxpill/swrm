// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package a2a

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"
	"github.com/a2aproject/a2a-go/v2/a2aclient/agentcard"
)

type bearer struct{ token string }

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	if b.token != "" {
		r = r.Clone(r.Context())
		r.Header.Set("Authorization", "Bearer "+b.token)
	}
	return http.DefaultTransport.RoundTrip(r)
}

// Ask sends one turn to the agent at endpoint and waits for its answer.
// contextID continues a conversation; the one to continue next is returned
// even when the turn failed. note gets what the agent reports meanwhile.
func Ask(ctx context.Context, endpoint, contextID, prompt string, note func(string)) (text, nextContext string, err error) {
	base, err := parseEndpoint(endpoint)
	if err != nil {
		return "", "", err
	}
	token, err := clientToken(base)
	if err != nil {
		return "", "", err
	}
	noRedirect := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	card, err := agentcard.NewResolver(&http.Client{CheckRedirect: noRedirect}).Resolve(ctx, base.String())
	if err != nil {
		return "", "", fmt.Errorf("no A2A agent answers at %s: %w", base.Host, err)
	}
	at, err := sameOrigin(card, base)
	if err != nil {
		return "", "", err
	}
	client, err := a2aclient.NewFromEndpoints(ctx, []*a2a.AgentInterface{at}, a2aclient.WithDefaultsDisabled(),
		a2aclient.WithJSONRPCTransport(&http.Client{CheckRedirect: noRedirect, Transport: bearer{token}}))
	if err != nil {
		return "", "", err
	}
	defer func() { _ = client.Destroy() }()

	msg := a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart(prompt))
	msg.ContextID = contextID
	req := &a2a.SendMessageRequest{Message: msg}
	r := reply{context: contextID, note: note}
	if card.Capabilities.Streaming {
		for ev, streamErr := range client.SendStreamingMessage(ctx, req) {
			if streamErr != nil {
				err = streamErr
				break
			}
			r.add(ev)
		}
	} else {
		var ev a2a.SendMessageResult
		if ev, err = client.SendMessage(ctx, req); err == nil {
			r.add(ev)
		}
	}
	if ctx.Err() != nil {
		if r.task != "" && !r.state.Terminal() {
			stop, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			if _, cancelErr := client.CancelTask(stop, &a2a.CancelTaskRequest{ID: r.task}); cancelErr != nil {
				note("the agent may still be working: " + cancelErr.Error())
			}
		}
		return "", r.context, ctx.Err()
	}
	if errors.Is(err, a2a.ErrUnauthenticated) {
		return "", r.context, fmt.Errorf("%s refused the token; set %s to the server's", base.Host, TokenEnv)
	}
	if err != nil {
		return "", r.context, err
	}
	text, err = r.answer()
	return text, r.context, err
}

// sameOrigin picks the card's JSON-RPC address, which must be on the server the
// user named: the token goes there.
func sameOrigin(card *a2a.AgentCard, base *url.URL) (*a2a.AgentInterface, error) {
	for _, i := range card.SupportedInterfaces {
		if i.ProtocolBinding != a2a.TransportProtocolJSONRPC {
			continue
		}
		u, err := url.Parse(i.URL)
		if err != nil || u.Scheme != base.Scheme || !strings.EqualFold(u.Host, base.Host) {
			return nil, fmt.Errorf("the agent at %s names another address, %s; ask that one directly if you trust it", base.Host, i.URL)
		}
		return i, nil
	}
	return nil, fmt.Errorf("the agent at %s offers no JSON-RPC endpoint", base.Host)
}

// reply gathers a turn from its events.
type reply struct {
	task      a2a.TaskID
	context   string
	state     a2a.TaskState
	status    string
	message   string
	order     []a2a.ArtifactID
	artifacts map[a2a.ArtifactID]string
	note      func(string)
}

func (r *reply) add(ev a2a.Event) {
	info := ev.TaskInfo()
	if info.ContextID != "" {
		r.context = info.ContextID
	}
	if info.TaskID != "" {
		r.task = info.TaskID
	}
	switch ev := ev.(type) {
	case *a2a.Message:
		r.message = partsText(ev.Parts)
	case *a2a.Task:
		r.setStatus(ev.Status)
		for _, art := range ev.Artifacts {
			r.artifact(art, false)
		}
	case *a2a.TaskStatusUpdateEvent:
		r.setStatus(ev.Status)
	case *a2a.TaskArtifactUpdateEvent:
		r.artifact(ev.Artifact, ev.Append)
	}
}

func (r *reply) setStatus(s a2a.TaskStatus) {
	r.state, r.status = s.State, ""
	if s.Message != nil {
		r.status = partsText(s.Message.Parts)
	}
	if s.State == a2a.TaskStateWorking && r.status != "" {
		r.note(r.status)
	}
}

func (r *reply) artifact(art *a2a.Artifact, more bool) {
	if art == nil {
		return
	}
	if r.artifacts == nil {
		r.artifacts = map[a2a.ArtifactID]string{}
	}
	old, known := r.artifacts[art.ID]
	if !known {
		r.order = append(r.order, art.ID)
	}
	if !more {
		old = ""
	}
	r.artifacts[art.ID] = old + partsText(art.Parts)
}

func (r *reply) answer() (string, error) {
	if r.task == "" && r.message != "" {
		return r.message, nil
	}
	var out []string
	for _, id := range r.order {
		out = append(out, r.artifacts[id])
	}
	text := strings.TrimSpace(strings.Join(out, "\n\n"))
	if text == "" {
		text = r.status
	}
	switch r.state {
	case a2a.TaskStateCompleted:
		if text == "" {
			return "", errors.New("the agent finished without a text answer")
		}
		return text, nil
	case a2a.TaskStateFailed, a2a.TaskStateRejected, a2a.TaskStateCanceled, a2a.TaskStateInputRequired, a2a.TaskStateAuthRequired:
		state := strings.ToLower(strings.TrimPrefix(string(r.state), "TASK_STATE_"))
		return "", errors.New(strings.TrimSuffix("the task ended as "+state+": "+r.status, ": "))
	default:
		return "", errors.New("the agent stopped answering before the task ended")
	}
}

func partsText(parts a2a.ContentParts) string {
	var b strings.Builder
	for _, p := range parts {
		b.WriteString(p.Text())
	}
	return b.String()
}
