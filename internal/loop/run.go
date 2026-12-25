// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package loop

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/maxpill/swrm/internal/account"
	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/delegate"
	"github.com/maxpill/swrm/internal/filelock"
	"github.com/maxpill/swrm/internal/live"
	"github.com/maxpill/swrm/internal/variant"
)

const (
	// DoneWord on a line of its own ends the rounds of the agent that wrote it.
	DoneWord = "SWRM_LOOP_DONE"
	// planStop is the plan use at which an agent waits for the reset. A round
	// begun closer to the limit would finish on paid credits.
	planStop = 95
	// quickRound is a round too short to have done much. Like a failed one it
	// lengthens the pause, from pauseFirst up to pauseMost.
	quickRound = 30 * time.Second
	pauseFirst = 5 * time.Second
	pauseMost  = 15 * time.Minute
	// tick bounds one sleep: Go's timers stand still while the Mac sleeps, so
	// the clock on the wall is asked again and again.
	tick = 15 * time.Second
	// newChatAfter is how many failures in a row give up on a conversation.
	newChatAfter = 2
	// StoppedRound is the Error of a round that Stop cut off; it is no failure.
	StoppedRound = "stopped"
	answerRunes  = 4000
	noteRunes    = 300
)

// runner is one loop in its own process. The functions are the outside world;
// tests replace them.
type runner struct {
	loop   Loop
	finish <-chan struct{} // closed when no further round may start
	now    func() time.Time
	sleep  func(context.Context, time.Duration)
	run    func(context.Context, delegate.Task, func(string), func(adapter.ToolCall)) (delegate.Result, error)
	usage  func(context.Context, *variant.Variant, bool) account.Usage

	mu     sync.Mutex
	status Status
	saved  time.Time
	chats  []delegate.Result
}

// Run is the loop's process: it returns once every agent has ended. Cancelling
// ctx ends the running rounds too, closing finish lets them end.
func Run(ctx context.Context, id string, finish <-chan struct{}) error {
	lctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	release, err := filelock.Acquire(lctx, lockPath(id))
	cancel()
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("loop %s is running already", id)
	}
	if err != nil {
		return err
	}
	defer release()
	v, err := Load(id)
	if err != nil {
		return err
	}
	if v.Race == "" {
		unlock, err := delegate.LockDir(v.Dir)
		if err != nil {
			return err
		}
		defer unlock()
	}
	rounds, err := RoundsOf(id)
	if err != nil {
		return err
	}
	r := newRunner(v.Loop, rounds, finish)
	if v.Awake {
		r.status.Problem = keepAwake()
	}
	if err := saveStatus(id, r.status); err != nil {
		return err
	}
	r.serve(ctx)
	if ctx.Err() == nil && !config.LoadUIState().NotifyOff {
		ok, failed := View{Status: r.status}.Counts()
		if err := live.Notify(ctx, "loop "+id+" ended", fmt.Sprintf("%d rounds done, %d failed", ok, failed)); err != nil {
			logf("%v", err)
		}
	}
	return nil
}

func newRunner(l Loop, rounds []Round, finish <-chan struct{}) *runner {
	r := &runner{
		loop: l, finish: finish, run: delegate.Run, usage: account.UsageFor,
		now:   func() time.Time { return time.Now().Round(0) },
		chats: make([]delegate.Result, len(l.Agents)),
	}
	r.sleep = func(ctx context.Context, d time.Duration) {
		select {
		case <-ctx.Done():
		case <-finish:
		case <-time.After(d):
		}
	}
	r.status = Status{PID: os.Getpid(), Agents: make([]AgentStatus, len(l.Agents))}
	for i, a := range l.Agents {
		s := &r.status.Agents[i]
		s.State, s.Profile, s.Since = Waiting, a.Profile, r.now()
		for _, done := range rounds {
			if done.Agent == a.Name {
				s.count(done)
				if _, session, ok := strings.Cut(done.Session, "/"); ok {
					r.chats[i] = delegate.Result{CLI: a.CLI, Variant: done.Profile, SessionID: session}
				}
			}
		}
	}
	return r
}

func (s *AgentStatus) count(r Round) {
	s.Round = r.N
	switch r.Error {
	case "":
		s.OK++
	case StoppedRound:
	default:
		s.Failed++
	}
}

// serve runs every agent to its end.
func (r *runner) serve(ctx context.Context) {
	stop := context.AfterFunc(ctx, func() { logf("stopping") })
	defer stop()
	served := make(chan struct{})
	defer close(served)
	go func() {
		select {
		case <-r.finish:
			r.mu.Lock()
			defer r.mu.Unlock()
			r.status.Finishing = true
			r.save()
		case <-served:
		}
	}()
	var wg sync.WaitGroup
	for i := range r.loop.Agents {
		wg.Go(func() { r.agent(ctx, i) })
	}
	wg.Wait()
	r.mu.Lock()
	defer r.mu.Unlock()
	r.status.Ended = r.now()
	r.save()
}

// agent repeats the prompt until something ends it.
func (r *runner) agent(ctx context.Context, i int) {
	a := r.loop.Agents[i]
	var done, idle, strikes int
	fresh := false
	for {
		if why := r.over(ctx, done); why != "" {
			r.set(i, func(s *AgentStatus) { s.State, s.Since, s.Until, s.Note = Ended, r.now(), time.Time{}, why })
			return
		}
		profile, until, why := r.pick(ctx, a, fresh)
		if !until.IsZero() {
			fresh = true
			r.wait(ctx, i, done, until, why)
			continue
		}
		started, n := r.now(), 0
		r.set(i, func(s *AgentStatus) {
			n = s.Round + 1
			s.State, s.Since, s.Until, s.Note, s.Profile = Working, started, time.Time{}, "", profile
		})
		res, err := r.round(ctx, i, n, profile)
		took := r.now().Sub(started)
		end := Round{Agent: a.Name, N: n, Profile: profile, Started: started, Took: took, Answer: clip(res.Text, answerRunes)}
		if res.SessionID != "" {
			done++
			end.Session = a.CLI + "/" + res.SessionID
		}
		// One that failed before its conversation began counts as failed, not as done.
		if end.Session != "" || ctx.Err() == nil {
			r.record(ctx, i, end, err)
		}
		switch {
		case ctx.Err() != nil:
			continue
		case err != nil:
			logf("%s: %v", a.Name, err)
			strikes++
		default:
			strikes = 0
			if r.loop.UntilDone && saysDone(res.Text) {
				r.set(i, func(s *AgentStatus) { s.State, s.Since, s.Note = Ended, r.now(), "says it is done" })
				return
			}
		}
		if res.SessionID != "" {
			r.chats[i] = res
		}
		if strikes >= newChatAfter {
			r.chats[i] = delegate.Result{}
		}
		fresh = err != nil
		if err == nil && took >= quickRound {
			idle = 0
			continue
		}
		idle++
		says := "the last round took only " + took.Round(time.Second).String()
		if err != nil {
			says = clip(oneLine(err.Error()), noteRunes)
		}
		r.wait(ctx, i, done, r.now().Add(pause(idle)), says)
	}
}

// round is one turn. A CLI's output that breaks its parser fails the round and
// not the night.
func (r *runner) round(ctx context.Context, i, n int, profile string) (res delegate.Result, err error) {
	a := r.loop.Agents[i]
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("%s: %v", a.Name, p)
		}
	}()
	t := delegate.Task{CLI: a.CLI, Variant: profile, Dir: a.Dir, Prompt: r.prompt(i, n), Access: adapter.Full, Timeout: r.loop.RoundLimit}
	if last := r.chats[i]; r.loop.SameChat && last.Variant == profile {
		t.SessionID = last.SessionID
	}
	return r.run(ctx, t, func(s string) { logf("%s: %s", a.Name, s) }, func(tc adapter.ToolCall) {
		r.note(i, clip(oneLine(tc.Name+" "+tc.Summary), noteRunes))
	})
}

func (r *runner) record(ctx context.Context, i int, done Round, err error) {
	switch {
	case err != nil && ctx.Err() != nil:
		done.Error = StoppedRound
	case err != nil:
		done.Error = clip(err.Error(), answerRunes)
	}
	if err := addRound(r.loop.ID, done); err != nil {
		logf("%v", err)
	}
	r.set(i, func(s *AgentStatus) { s.count(done) })
}

// over is why an agent that did so many rounds starts no other, "" when it may.
func (r *runner) over(ctx context.Context, done int) string {
	select {
	case <-ctx.Done():
		return "stopped"
	case <-r.finish:
		return "stopped after its round"
	default:
	}
	if r.loop.Rounds > 0 && done >= r.loop.Rounds {
		return "did its " + RoundCount(r.loop.Rounds)
	}
	if !r.loop.Until.IsZero() && !r.now().Before(r.loop.Until) {
		return "reached " + r.loop.Until.Local().Format("15:04")
	}
	return ""
}

// wait leaves early when the loop is over.
func (r *runner) wait(ctx context.Context, i, done int, until time.Time, why string) {
	r.set(i, func(s *AgentStatus) { s.State, s.Since, s.Until, s.Note = Waiting, r.now(), until, why })
	for r.over(ctx, done) == "" {
		left := until.Sub(r.now())
		if left <= 0 {
			return
		}
		r.sleep(ctx, min(left, tick))
	}
}

func pause(idle int) time.Duration {
	d := pauseFirst
	for range idle - 1 {
		if d *= 2; d >= pauseMost {
			return pauseMost
		}
	}
	return d
}

// pick chooses the account of the next round: the agent's own, or one it falls
// back to. With none left it says when the first has plan again, and why.
func (r *runner) pick(ctx context.Context, a Agent, fresh bool) (profile string, until time.Time, why string) {
	vs, err := variant.Load()
	if err != nil || !account.ReportsPlan(a.CLI) {
		return a.Profile, time.Time{}, "" // the round reports what is wrong
	}
	own, ok := vs.Find(a.CLI, a.Profile)
	if !ok {
		return a.Profile, time.Time{}, ""
	}
	accounts := []*variant.Variant{own}
	if !a.Pinned {
		for _, name := range own.Failover {
			if v, ok := vs.Find(a.CLI, name); ok && !v.IsStandard {
				accounts = append(accounts, v)
			}
		}
	}
	unread := ""
	for i, v := range accounts {
		u := r.usage(ctx, v, fresh)
		if !u.Known() {
			if i == 0 {
				return v.Name, time.Time{}, ""
			}
			if unread == "" {
				unread = v.Name
			}
			continue
		}
		back, limit := backAt(u, r.now())
		if back.IsZero() {
			return v.Name, time.Time{}, ""
		}
		if until.IsZero() || back.Before(until) {
			until, why = back, a.CLI+"@"+v.Name+": "+limit
		}
	}
	if unread != "" {
		return unread, time.Time{}, ""
	}
	return "", until, why
}

// backAt is when a plan at its limit can be used again, zero when it can now.
func backAt(u account.Usage, now time.Time) (at time.Time, limit string) {
	for _, w := range u.Windows {
		if w.Used(now) < planStop {
			continue
		}
		reset := w.ResetsAt.Add(time.Minute)
		if w.ResetsAt.IsZero() {
			reset = now.Add(pauseMost)
		}
		if reset.After(at) {
			at, limit = reset, fmt.Sprintf("%s at %d%% of the plan", w.Name, w.Pct)
		}
	}
	return at, limit
}

// prompt is the user's text first, so it names the session, then what an agent
// that nobody watches has to know.
func (r *runner) prompt(i, n int) string {
	var b strings.Builder
	b.WriteString(strings.TrimSpace(r.loop.Prompt))
	fmt.Fprintf(&b, "\n\n---\nThis prompt runs in a loop, unattended. This is round %d", n)
	if total := len(r.loop.Agents); total > 1 {
		fmt.Fprintf(&b, " of agent %d of %d", i+1, total)
	}
	b.WriteString(".")
	if n > 1 && !r.loop.SameChat {
		b.WriteString(" Each round is a new conversation: look first at what earlier rounds left in this folder.")
	}
	if len(r.loop.Agents) > 1 && r.loop.Race == "" {
		b.WriteString(" The other agents work in this same folder right now, so expect files to change and keep out of their work.")
	}
	b.WriteString(" Nobody can answer: do not ask questions or wait for a confirmation, decide yourself and carry on.")
	if r.loop.UntilDone {
		b.WriteString(" Only when nothing is left to do, end your answer with a line that holds just " + DoneWord + ".")
	}
	return b.String()
}

func saysDone(answer string) bool {
	for l := range strings.Lines(answer) {
		if strings.Trim(l, " \t\r\n`*_.") == DoneWord {
			return true
		}
	}
	return false
}

func (r *runner) set(i int, change func(*AgentStatus)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	change(&r.status.Agents[i])
	r.save()
}

// note shows what an agent does, written at most once a second.
func (r *runner) note(i int, says string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.status.Agents[i].Note = says
	if time.Since(r.saved) >= time.Second {
		r.save()
	}
}

func (r *runner) save() {
	if err := saveStatus(r.loop.ID, r.status); err != nil {
		logf("%v", err)
	}
	r.saved = time.Now()
}

// logf writes to the loop's log, which is this process's stderr.
func logf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "%s %s\n", time.Now().Format("2006-01-02 15:04:05"), adapter.StripControls(fmt.Sprintf(format, args...)))
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func clip(s string, runes int) string {
	return adapter.Truncate(adapter.StripControls(strings.TrimSpace(s)), runes)
}
