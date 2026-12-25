// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package loop

import (
	"bytes"
	"context"
	"encoding/json"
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
	"github.com/maxpill/swrm/internal/race"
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
	// changeEvery is how soon a running loop takes what the user changed.
	changeEvery = time.Second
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
	finish  <-chan struct{} // closed when no further round may start
	now     func() time.Time
	sleep   func(ctx context.Context, d time.Duration, wake <-chan struct{})
	run     func(context.Context, delegate.Task, func(string), func(adapter.TaskEvent)) (delegate.Result, error)
	usage   func(context.Context, *variant.Variant, bool) account.Usage
	changes func(ctx context.Context, raceID, agent string) (race.Changes, error)

	mu sync.Mutex
	// loop is what the user wants, raw the file it was read from. Neither is
	// changed in place: a reader may keep its copy.
	loop   Loop
	raw    []byte
	status Status
	saved  time.Time
	// workers stand in step with loop.Agents, which only ever grows.
	workers []*worker
	// wake is closed, and replaced, when loop changes.
	wake chan struct{}
	// letSleep ends the hold on the computer's sleep, nil when there is none.
	letSleep func()

	ended  chan struct{} // gets one for each worker that ends
	active int           // workers that run; only serve touches it
}

// worker is the part of an agent that lives in this process.
type worker struct {
	chat   delegate.Result
	starts int                // the Agent.Starts it has acted on
	cancel context.CancelFunc // nil while it does not run
	done   int                // rounds since it was started
	// capped marks one that ended at the loop's limits: it goes on when the user
	// moves them.
	capped bool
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
	unlock := func() {}
	if v.Race == "" {
		if unlock, err = delegate.LockDir(v.Dir); err != nil {
			return err
		}
	}
	defer unlock()
	rounds, err := RoundsOf(id)
	if err != nil {
		return err
	}
	r := newRunner(v.Loop, rounds, finish)
	for i := range min(len(r.status.Agents), len(v.Status.Agents)) {
		r.status.Agents[i].Session, r.status.Agents[i].Changes = v.Status.Agents[i].Session, v.Status.Agents[i].Changes
	}
	r.keepAwake(v.Awake)
	if err := saveStatus(id, r.status); err != nil {
		return err
	}
	r.serve(ctx)
	// Free before the notification, which can take a while.
	unlock()
	release()
	if ctx.Err() == nil && !config.LoadUIState().NotifyOff {
		ok, failed := View{Status: r.status}.Counts()
		if err := live.Notify(ctx, "loop "+id+" ended", fmt.Sprintf("%s done, %d failed", RoundCount(ok), failed)); err != nil {
			logf("%v", err)
		}
	}
	return nil
}

func newRunner(l Loop, rounds []Round, finish <-chan struct{}) *runner {
	r := &runner{
		loop: l, finish: finish, run: delegate.Run, usage: account.UsageFor, changes: changesOf,
		now: func() time.Time { return time.Now().Round(0) }, status: Status{PID: os.Getpid()},
		wake: make(chan struct{}), ended: make(chan struct{}),
	}
	r.sleep = func(ctx context.Context, d time.Duration, wake <-chan struct{}) {
		select {
		case <-ctx.Done():
		case <-finish:
		case <-wake:
		case <-time.After(d):
		}
	}
	r.grow()
	for i, a := range l.Agents {
		for _, done := range rounds {
			if done.Agent == a.Name {
				r.status.Agents[i].count(done)
				if _, session, ok := strings.Cut(done.Session, "/"); ok {
					r.workers[i].chat = delegate.Result{CLI: a.CLI, Variant: done.Profile, SessionID: session}
				}
			}
		}
	}
	return r
}

// grow makes room for the agents that loop has and the runner does not.
func (r *runner) grow() {
	for _, a := range r.loop.Agents[len(r.workers):] {
		r.workers = append(r.workers, &worker{starts: -1})
		r.status.Agents = append(r.status.Agents, AgentStatus{State: Waiting, Profile: a.Profile, Since: r.now()})
	}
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

// serve runs every agent to its end, and those the user adds or starts again.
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
	look := time.NewTicker(changeEvery)
	defer look.Stop()
	for {
		r.refresh()
		r.launch(ctx)
		if r.active == 0 {
			if r.end(ctx) {
				return
			}
			continue
		}
		select {
		case <-r.ended:
			r.active--
		case <-look.C:
		}
	}
}

// end records that the loop is over. It holds the lock of whoever changes the
// loop, so a change comes either before the end and counts, or after it.
func (r *runner) end(ctx context.Context) bool {
	lctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), editLimit)
	defer cancel()
	release, err := lockEdits(lctx, r.wants().ID)
	if err != nil {
		logf("%v", err)
	} else {
		defer release()
	}
	r.refresh()
	if r.launch(ctx); r.active > 0 {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.status.Ended = r.now()
	r.save()
	return true
}

// refresh takes what the user changed since the last look.
func (r *runner) refresh() {
	data, err := os.ReadFile(loopPath(r.wants().ID))
	if err != nil {
		logf("%v", err)
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if bytes.Equal(data, r.raw) {
		return
	}
	var l Loop
	if err := json.Unmarshal(data, &l); err != nil {
		logf("%v", err)
		return
	}
	first := r.raw == nil
	r.loop, r.raw = l, data
	r.grow()
	for i, a := range l.Agents {
		if w := r.workers[i]; a.Stop == StopNow && w.cancel != nil {
			w.cancel()
		}
	}
	if !first {
		r.keepAwake(l.Awake)
		r.save()
	}
	close(r.wake)
	r.wake = make(chan struct{})
}

// keepAwake holds off the computer's sleep, or no longer does.
func (r *runner) keepAwake(on bool) {
	switch {
	case on && r.letSleep == nil:
		r.letSleep, r.status.Problem = keepAwake()
	case !on && r.letSleep != nil:
		r.letSleep()
		r.letSleep = nil
	}
	if !on {
		r.status.Problem = ""
	}
}

// launch starts the agents that are wanted and do not run.
func (r *runner) launch(ctx context.Context) {
	over := ctx.Err() != nil
	select {
	case <-r.finish:
		over = true
	default:
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for i, a := range r.loop.Agents {
		w := r.workers[i]
		switch {
		case w.cancel != nil:
		case over || a.Stop != "":
			if s := &r.status.Agents[i]; s.State != Ended {
				s.State, s.Since, s.Until, s.Note = Ended, r.now(), time.Time{}, "stopped"
				r.save()
			}
		case a.Starts > w.starts || w.capped && limit(r.loop, w.done, r.now()) == "":
			if a.Starts > w.starts {
				w.done = 0
			}
			actx, cancel := context.WithCancel(ctx)
			w.cancel, w.starts, w.capped = cancel, a.Starts, false
			r.active++
			go func() {
				r.agent(actx, i)
				cancel()
				r.mu.Lock()
				w.cancel = nil
				r.mu.Unlock()
				r.ended <- struct{}{}
			}()
		}
	}
}

// worker is the one of the agent at that place.
func (r *runner) worker(i int) *worker {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.workers[i]
}

// wants is what the user wants now.
func (r *runner) wants() Loop {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.loop
}

// agent repeats the prompt until something ends it.
func (r *runner) agent(ctx context.Context, i int) {
	w := r.worker(i)
	var idle, strikes int
	fresh := false
	for {
		if why := r.over(ctx, i); why != "" {
			w.capped = limit(r.wants(), w.done, r.now()) == why
			r.set(i, func(s *AgentStatus) { s.State, s.Since, s.Until, s.Note = Ended, r.now(), time.Time{}, why })
			return
		}
		l := r.wants()
		a := l.Agents[i]
		// A CLI can take half a minute to say how much of the plan is left.
		if account.ReportsPlan(a.CLI) {
			r.set(i, func(s *AgentStatus) {
				s.State, s.Since, s.Until, s.Note = Waiting, r.now(), time.Time{}, "asks how much of the plan is left"
			})
		}
		profile, until, why := r.pick(ctx, a, fresh)
		if r.over(ctx, i) != "" {
			continue
		}
		if !until.IsZero() {
			fresh = true
			r.wait(ctx, i, until, why)
			continue
		}
		started, n := r.now(), 0
		r.set(i, func(s *AgentStatus) {
			n = s.Round + 1
			s.State, s.Since, s.Until, s.Note, s.Profile, s.Session = Working, started, time.Time{}, "", profile, ""
		})
		res, err := r.round(ctx, l, i, n, profile)
		took := r.now().Sub(started)
		end := Round{Agent: a.Name, N: n, Profile: profile, Started: started, Took: took, Answer: clip(res.Text, answerRunes)}
		if res.SessionID != "" {
			w.done++
			end.Session = a.CLI + "/" + res.SessionID
		}
		// One that failed before its conversation began counts as failed, not as done.
		if end.Session != "" || ctx.Err() == nil {
			r.record(ctx, l, i, end, err)
		}
		switch {
		case ctx.Err() != nil:
			continue
		case err != nil:
			logf("%s: %v", a.Name, err)
			strikes++
		default:
			strikes = 0
			if l.UntilDone && saysDone(res.Text) {
				r.set(i, func(s *AgentStatus) { s.State, s.Since, s.Note = Ended, r.now(), "says it is done" })
				return
			}
		}
		if res.SessionID != "" {
			w.chat = res
		}
		if strikes >= newChatAfter {
			w.chat = delegate.Result{}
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
		r.wait(ctx, i, r.now().Add(pause(idle)), says)
	}
}

// round is one turn. A CLI's output that breaks its parser fails the round and
// not the night.
func (r *runner) round(ctx context.Context, l Loop, i, n int, profile string) (res delegate.Result, err error) {
	a := l.Agents[i]
	says := newLiveLog(l.ID, i)
	defer says.close()
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("%s: %v", a.Name, p)
		}
	}()
	t := delegate.Task{CLI: a.CLI, Variant: profile, Dir: a.Dir, Prompt: prompt(l, i, n), Access: adapter.Full, Timeout: l.RoundLimit}
	if last := r.worker(i).chat; l.SameChat && last.Variant == profile {
		t.SessionID = last.SessionID
	}
	return r.run(ctx, t, func(s string) { logf("%s: %s", a.Name, s) }, func(ev adapter.TaskEvent) {
		says.add(r.now(), ev)
		if ev.SessionID != "" {
			r.session(i, a.CLI+"/"+ev.SessionID)
		}
		if ev.Tool != nil {
			r.note(i, clip(oneLine(ev.Tool.Name+" "+ev.Tool.Summary), noteRunes))
		}
	})
}

func (r *runner) record(ctx context.Context, l Loop, i int, done Round, err error) {
	switch {
	case err != nil && ctx.Err() != nil:
		done.Error = StoppedRound
	case err != nil:
		done.Error = clip(err.Error(), answerRunes)
	}
	if err := addRound(l.ID, done); err != nil {
		logf("%v", err)
	}
	r.set(i, func(s *AgentStatus) { s.count(done) })
	if l.Race == "" || ctx.Err() != nil {
		return
	}
	c, err := r.changes(ctx, l.Race, done.Agent)
	if err != nil {
		logf("%s: %v", done.Agent, err)
		return
	}
	r.set(i, func(s *AgentStatus) { s.Changes = &c })
}

func changesOf(ctx context.Context, raceID, agent string) (race.Changes, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	r, err := race.Load(raceID)
	if err != nil {
		return race.Changes{}, err
	}
	a, err := r.Agent(agent)
	if err != nil {
		return race.Changes{}, err
	}
	return race.ChangesOf(ctx, r, a)
}

// over is why an agent starts no other round, "" when it may.
func (r *runner) over(ctx context.Context, i int) string {
	r.refresh()
	l := r.wants()
	select {
	case <-ctx.Done():
		return "stopped"
	case <-r.finish:
		return "stopped after its round"
	default:
	}
	if l.Agents[i].Stop != "" {
		return "stopped after its round"
	}
	return limit(l, r.worker(i).done, r.now())
}

// limit is which end of the loop an agent that did so many rounds has reached,
// "" for none.
func limit(l Loop, done int, now time.Time) string {
	switch {
	case l.Rounds > 0 && done >= l.Rounds:
		return "did its " + RoundCount(l.Rounds)
	case !l.Until.IsZero() && !now.Before(l.Until):
		return "reached " + l.Until.Local().Format("15:04")
	}
	return ""
}

// wait leaves early when the agent is over or the user starts it again.
func (r *runner) wait(ctx context.Context, i int, until time.Time, why string) {
	r.set(i, func(s *AgentStatus) { s.State, s.Since, s.Until, s.Note = Waiting, r.now(), until, why })
	for {
		wake := r.waker() // before the look, or a change right after it is slept through
		left := until.Sub(r.now())
		if r.over(ctx, i) != "" || r.hurried(i) || left <= 0 {
			return
		}
		r.sleep(ctx, min(left, tick), wake)
	}
}

func (r *runner) waker() <-chan struct{} {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.wake
}

// hurried reports, once, that the user started an agent that waits.
func (r *runner) hurried(i int) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	starts, w := r.loop.Agents[i].Starts, r.workers[i]
	was := w.starts
	w.starts = starts
	return starts > was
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
func prompt(l Loop, i, n int) string {
	var b strings.Builder
	b.WriteString(strings.TrimSpace(l.Prompt))
	fmt.Fprintf(&b, "\n\n---\nThis prompt runs in a loop, unattended. This is round %d", n)
	if total := len(l.Agents); total > 1 {
		fmt.Fprintf(&b, " of agent %d of %d", i+1, total)
	}
	b.WriteString(".")
	if n > 1 && !l.SameChat {
		b.WriteString(" Each round is a new conversation: look first at what earlier rounds left in this folder.")
	}
	if len(l.Agents) > 1 && l.Race == "" {
		b.WriteString(" The other agents work in this same folder right now, so expect files to change and keep out of their work.")
	}
	b.WriteString(" Nobody can answer: do not ask questions or wait for a confirmation, decide yourself and carry on.")
	if l.UntilDone {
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

// session names the conversation of the running round as soon as it has one.
func (r *runner) session(i int, key string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if s := &r.status.Agents[i]; s.Session != key {
		s.Session = key
		r.save()
	}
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
