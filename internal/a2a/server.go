// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package a2a

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"iter"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"
	"github.com/a2aproject/a2a-go/v2/a2asrv/limiter"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/delegate"
)

const (
	maxRequest = 4 << 20
	maxTasks   = 2
)

// Config is what the server offers. A request never changes the CLI, the
// folder or whether it may write.
type Config struct {
	CLI     string
	Variant string
	Dir     string
	Write   bool
	Timeout time.Duration
	Token   string
	Version string
	Log     func(string)
}

// newHandler serves the agent card and the JSON-RPC endpoint. Tasks end with
// ctx; wait returns once their CLIs are gone.
func newHandler(ctx context.Context, cfg Config) (h http.Handler, wait func()) {
	e := &executor{cfg: cfg, stop: ctx, contexts: map[string]*conversation{}}
	rpc := a2asrv.NewJSONRPCHandler(a2asrv.NewHandler(
		e,
		a2asrv.WithConcurrencyConfig(limiter.ConcurrencyConfig{MaxExecutions: maxTasks}),
		a2asrv.WithLogger(slog.New(slog.DiscardHandler)),
	), a2asrv.WithTransportKeepAlive(15*time.Second))
	want := sha256.Sum256([]byte("Bearer " + cfg.Token))

	mux := http.NewServeMux()
	mux.HandleFunc("GET "+a2asrv.WellKnownAgentCardPath, func(w http.ResponseWriter, r *http.Request) {
		a2asrv.NewStaticAgentCardHandler(card(cfg, "http://"+r.Host)).ServeHTTP(w, r)
	})
	mux.HandleFunc("POST /{$}", func(w http.ResponseWriter, r *http.Request) {
		got := sha256.Sum256([]byte(r.Header.Get("Authorization")))
		if subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "missing or wrong token", http.StatusUnauthorized)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxRequest)
		rpc.ServeHTTP(w, r)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// A web page can reach loopback, by its own origin or by a rebound DNS name.
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil {
			host = strings.Trim(r.Host, "[]")
		}
		if !loopback(host) || r.Header.Get("Origin") != "" {
			http.Error(w, "only local, non-browser clients", http.StatusForbidden)
			return
		}
		mux.ServeHTTP(w, r)
	}), e.running.Wait
}

// card is public, so it names neither the folder nor the account.
func card(cfg Config, url string) *a2a.AgentCard {
	name := cfg.CLI
	if a, ok := adapter.ByID(cfg.CLI); ok {
		name = a.Info().DisplayName
	}
	can := "reads a project folder and answers; it cannot change files"
	if cfg.Write {
		can = "works in a project folder and can change its files"
	}
	const scheme a2a.SecuritySchemeName = "bearer"
	return &a2a.AgentCard{
		Name:                 name + " (swrm)",
		Description:          name + " " + can + ".",
		Version:              cfg.Version,
		SupportedInterfaces:  []*a2a.AgentInterface{{URL: url + "/", ProtocolBinding: a2a.TransportProtocolJSONRPC, ProtocolVersion: a2a.Version}},
		Capabilities:         a2a.AgentCapabilities{Streaming: true},
		DefaultInputModes:    []string{"text/plain"},
		DefaultOutputModes:   []string{"text/plain"},
		SecuritySchemes:      a2a.NamedSecuritySchemes{scheme: a2a.HTTPAuthSecurityScheme{Scheme: "Bearer"}},
		SecurityRequirements: a2a.SecurityRequirementsOptions{{scheme: a2a.SecuritySchemeScopes{}}},
		Skills: []a2a.AgentSkill{{
			ID: "code", Name: "Coding task", Tags: []string{"code", "review"},
			Description: "One coding task or question, in plain text. Send the next turn with the same contextId.",
		}},
	}
}

type conversation struct {
	busy      bool
	variant   string
	sessionID string
}

type executor struct {
	cfg      Config
	stop     context.Context
	running  sync.WaitGroup
	mu       sync.Mutex
	contexts map[string]*conversation
}

// begin claims the conversation of a request. An id this server never gave out
// is refused: starting over in silence would answer without the history.
func (e *executor) begin(ec *a2asrv.ExecutorContext) (*conversation, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	c := e.contexts[ec.ContextID]
	if c == nil {
		if ec.Message.ContextID != "" {
			return nil, fmt.Errorf("%w: unknown contextId %q; this server started after that conversation — leave it out to begin a new one", a2a.ErrInvalidParams, ec.Message.ContextID)
		}
		c = &conversation{variant: e.cfg.Variant}
		e.contexts[ec.ContextID] = c
	}
	if c.busy {
		return nil, fmt.Errorf("%w: this conversation is still working on its last turn", a2a.ErrInvalidRequest)
	}
	if e.stop.Err() != nil {
		return nil, fmt.Errorf("%w: the server is stopping", a2a.ErrServerError)
	}
	c.busy = true
	e.running.Add(1)
	return c, nil
}

func (e *executor) end(c *conversation, res delegate.Result) {
	e.mu.Lock()
	defer e.mu.Unlock()
	c.busy = false
	if res.SessionID != "" {
		c.variant, c.sessionID = res.Variant, res.SessionID
	}
}

func (e *executor) Execute(ctx context.Context, ec *a2asrv.ExecutorContext) iter.Seq2[a2a.Event, error] {
	return func(yield func(a2a.Event, error) bool) {
		prompt, err := messageText(ec.Message)
		if err != nil {
			yield(nil, err)
			return
		}
		c, err := e.begin(ec)
		if err != nil {
			yield(nil, err)
			return
		}
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		defer context.AfterFunc(e.stop, cancel)()

		var res delegate.Result
		var runErr error
		calls := make(chan string)
		go func() {
			defer e.running.Done()
			defer close(calls)
			res, runErr = delegate.Run(ctx, delegate.Task{
				CLI: e.cfg.CLI, Variant: c.variant, Dir: e.cfg.Dir, SessionID: c.sessionID,
				Prompt: prompt, Access: delegate.AccessFor(e.cfg.Write), Timeout: e.cfg.Timeout,
			}, e.cfg.Log, func(ev adapter.TaskEvent) {
				if ev.Tool == nil {
					return
				}
				select {
				case calls <- strings.TrimSpace(ev.Tool.Name + " " + ev.Tool.Summary):
				case <-ctx.Done():
				}
			})
			e.end(c, res)
		}()
		// The conversation is free again only once its CLI is gone.
		defer func() {
			cancel()
			for range calls {
			}
		}()

		if ec.StoredTask == nil && !yield(a2a.NewSubmittedTask(ec, ec.Message), nil) {
			return
		}
		e.cfg.Log("task " + string(ec.TaskID) + " started")
		if !yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateWorking, nil), nil) {
			return
		}
		for call := range calls {
			if !yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateWorking, a2a.NewMessageForTask(a2a.MessageRoleAgent, ec, a2a.NewTextPart(call))), nil) {
				return
			}
		}
		switch {
		case errors.Is(runErr, context.Canceled):
			e.cfg.Log("task " + string(ec.TaskID) + " cancelled")
			yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateCanceled, nil), nil)
		case runErr != nil:
			e.cfg.Log("task " + string(ec.TaskID) + " failed: " + runErr.Error())
			yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateFailed, a2a.NewMessageForTask(a2a.MessageRoleAgent, ec, a2a.NewTextPart(runErr.Error()))), nil)
		default:
			e.cfg.Log("task " + string(ec.TaskID) + " done")
			if yield(a2a.NewArtifactEvent(ec, a2a.NewTextPart(res.Text)), nil) {
				yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateCompleted, nil), nil)
			}
		}
	}
}

func (e *executor) Cancel(_ context.Context, ec *a2asrv.ExecutorContext) iter.Seq2[a2a.Event, error] {
	return func(yield func(a2a.Event, error) bool) {
		yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateCanceled, nil), nil)
	}
}

func messageText(m *a2a.Message) (string, error) {
	var parts []string
	for _, p := range m.Parts {
		t := p.Text()
		if t == "" {
			return "", fmt.Errorf("%w: only text parts are read", a2a.ErrUnsupportedContentType)
		}
		parts = append(parts, t)
	}
	if len(parts) == 0 {
		return "", fmt.Errorf("%w: the message is empty", a2a.ErrInvalidParams)
	}
	return strings.Join(parts, "\n\n"), nil
}

// Serve listens on loopback until ctx ends, then stops the tasks it runs.
func Serve(ctx context.Context, port int, cfg Config, ready func(url string)) error {
	l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return err
	}
	h, wait := newHandler(ctx, cfg)
	srv := &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
	}
	failed := make(chan error, 1)
	go func() { failed <- srv.Serve(l) }()
	ready("http://" + l.Addr().String())
	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
		err := srv.Close()
		wait()
		return err
	}
}
