// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package account

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/variant"
)

// Status is one profile and what is known about the login behind it.
type Status struct {
	variant.Variant
	Login Login
	// Unknown is why the CLI did not say who is signed in, blank when it did
	// or has not been asked yet.
	Unknown string
	Usage   Usage
	// Broken is why a launch would be refused, such as an unset $VAR.
	Broken string
	// Bound lists the folders that use the profile; Here is set when the
	// current folder does.
	Bound []string
	Here  bool
	// Twins are the CLI's other profiles on the same account: they share one
	// plan limit.
	Twins []string
}

// CLIStatus is one CLI and its profiles, standard first.
type CLIStatus struct {
	ID        string
	Detection adapter.Detection
	Profiles  []Status
}

// Inventory lists every CLI with its profiles, from the caches alone apart
// from a version check for a binary that changed. Refresh asks the CLIs.
func Inventory(ctx context.Context, adapters []adapter.Adapter, cwd string) ([]CLIStatus, error) {
	vs, err := variant.Load()
	if err != nil {
		return nil, err
	}
	return Profiles(vs, adapters, adapter.DetectAll(ctx, adapters), cwd), nil
}

// Profiles is Inventory for a store and detections already at hand.
func Profiles(vs *variant.Store, adapters []adapter.Adapter, dets map[string]adapter.Detection, cwd string) []CLIStatus {
	logins, usage := authFile.load(), usageFile.load()
	out := make([]CLIStatus, 0, len(adapters))
	for _, a := range adapters {
		id := a.Info().ID
		c := CLIStatus{ID: id, Detection: dets[id]}
		here := vs.Bound(id, cwd)
		for _, v := range vs.ForCLI(id) {
			s := Status{Variant: v, Bound: vs.BoundDirs(id, v.Name), Here: v.Name == here}
			if v.IsPreset() {
				if _, err := EnvErr(&v); err != nil {
					s.Broken = strings.TrimPrefix(err.Error(), "profile "+v.Target()+": ")
				}
			} else {
				s.Login, s.Usage = logins[cacheKey(&v)], usage[cacheKey(&v)]
			}
			c.Profiles = append(c.Profiles, s)
		}
		out = append(out, c)
	}
	MarkTwins(out)
	return out
}

// MarkTwins fills in Twins from the logins known so far.
func MarkTwins(clis []CLIStatus) {
	for i := range clis {
		vs := make([]variant.Variant, len(clis[i].Profiles))
		logins := map[string]Login{}
		for j, p := range clis[i].Profiles {
			vs[j], logins[p.Target()] = p.Variant, p.Login
		}
		twins := Twins(vs, logins)
		for j := range clis[i].Profiles {
			clis[i].Profiles[j].Twins = twins[clis[i].Profiles[j].Target()]
		}
	}
}

// SetLogin records one answer from LoginFor.
func (s *Status) SetLogin(l Login, err error) {
	s.Login, s.Unknown = l, ""
	switch {
	case err == nil || errors.Is(err, ErrProvider):
	case errors.Is(err, adapter.ErrNotSupported):
		s.Unknown = s.CLI + " does not say who is signed in"
	case errors.Is(err, context.DeadlineExceeded):
		s.Unknown = s.CLI + " did not answer in time"
	default:
		s.Unknown = err.Error()
	}
}

// Refresh asks every installed CLI about each of its profiles at once: who is
// signed in, always fresh, and with plans the plan usage, unless it was just read.
func Refresh(ctx context.Context, adapters []adapter.Adapter, clis []CLIStatus, plans bool) {
	var wg sync.WaitGroup
	for i := range clis {
		at := slices.IndexFunc(adapters, func(a adapter.Adapter) bool { return a.Info().ID == clis[i].ID })
		if at < 0 || !clis[i].Detection.Installed {
			continue
		}
		for j := range clis[i].Profiles {
			p := &clis[i].Profiles[j]
			if p.IsPreset() {
				continue
			}
			v := p.Variant
			wg.Go(func() { p.SetLogin(LoginFor(ctx, adapters[at], &v, true)) })
			if plans && ReportsPlan(v.CLI) {
				wg.Go(func() { p.Usage = UsageFor(ctx, &v, false) })
			}
		}
	}
	wg.Wait()
	MarkTwins(clis)
}

// Who is the account behind the profile in a few words.
func (s Status) Who() string {
	switch {
	case s.IsPreset():
		if host := providerHost(s.Env); host != "" {
			return "provider · " + host
		}
		return "provider"
	case s.Login.SignedOut():
		return "signed out"
	case !s.Login.Known():
		return ""
	case s.Login.Account != "":
		return s.Login.Account
	case s.Login.Detail != "":
		return s.Login.Detail
	}
	return "signed in"
}

// providerHost is where a preset's *_BASE_URL points.
func providerHost(env []string) string {
	for _, kv := range env {
		name, val, _ := strings.Cut(kv, "=")
		if u, err := url.Parse(val); strings.HasSuffix(name, "BASE_URL") && err == nil && u.Host != "" {
			return u.Host
		}
	}
	return ""
}

// Limit is the plan window closest to its limit, with how old the reading is
// once that matters; for a provider, whether its keys are there.
func (s Status) Limit(now time.Time) string {
	if s.IsPreset() {
		return s.keys()
	}
	w, ok := s.Usage.Tightest(now)
	if !ok {
		return ""
	}
	if age := s.Usage.Age(now); age != "" {
		return w.Text(now) + " · " + age
	}
	return w.Text(now)
}

// keys says whether the shell variables a provider's env refers to are set.
func (s Status) keys() string {
	if s.Broken != "" {
		return "key missing"
	}
	var refs []string
	for _, kv := range s.Env {
		if _, val, _ := strings.Cut(kv, "="); strings.HasPrefix(val, "$") && !slices.Contains(refs, val) {
			refs = append(refs, val)
		}
	}
	if len(refs) == 0 {
		return ""
	}
	return strings.Join(refs, ", ") + " set"
}

// Text is the window on one line: "week 64% · resets Sat 11:00".
func (w Window) Text(now time.Time) string {
	out := fmt.Sprintf("%s %d%%", w.Name, w.Used(now))
	if at := w.Resets(now); at != "" {
		out += " · resets " + at
	}
	return out
}

// Age is how old the reading is, blank while it is recent.
func (u Usage) Age(now time.Time) string {
	at := u.AsOf
	if at.IsZero() {
		at = u.CheckedAt
	}
	if now.Sub(at) < time.Hour {
		return ""
	}
	return "read " + Ago(now.Sub(at))
}

// Lines is every window and note of the reading, one per line.
func (u Usage) Lines(now time.Time) []string {
	var out []string
	for _, w := range u.Windows {
		out = append(out, w.Text(now))
	}
	if age := u.Age(now); len(out) > 0 && age != "" {
		out[len(out)-1] += " · " + age
	}
	return append(out, u.Notes()...)
}

// Notes is what else the probe learned, one per line.
func (u Usage) Notes() []string {
	var out []string
	for _, l := range strings.Split(u.Note, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

// Ago is how old something is, in its largest whole unit.
func Ago(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	}
}

// Warnings are the things about the profile the user would want to fix.
func (s Status) Warnings() []string {
	var out []string
	if s.Broken != "" {
		out = append(out, s.Broken)
	}
	if s.Login.SignedOut() && !s.IsStandard {
		out = append(out, "signed out")
	}
	if len(s.Twins) > 0 {
		out = append(out, "same account as @"+strings.Join(s.Twins, ", @")+": one plan limit between them")
	}
	if s.IsNoOp() {
		out = append(out, "no home, env or token: it launches exactly like standard")
	}
	return out
}

// LoginCmd is the CLI's own login flow in v's environment, so the credentials
// land in its home. It refuses a profile whose login would land in another's.
func LoginCmd(a adapter.Adapter, v *variant.Variant) (*exec.Cmd, error) {
	switch {
	case v.IsPreset():
		return nil, fmt.Errorf("%s is a provider: it signs in with the variables in its env, not with a login", v.Target())
	case !v.IsStandard && variant.DefaultHome(v.CLI, v.Name) == "":
		return nil, fmt.Errorf("%s has no config-home variable, so a login would land in its global config — store a token instead: swrm profile token %s", v.CLI, v.Target())
	case !v.IsStandard && v.Home == "":
		return nil, fmt.Errorf("%s has no home of its own, so a login would replace the standard one's — give it one: swrm profile edit %s --home %s",
			v.Target(), v.Target(), variant.DefaultHome(v.CLI, v.Name))
	}
	args := a.Descriptor().LoginArgs
	if len(args) == 0 {
		return nil, fmt.Errorf("%s has no login command — it asks on first run", v.CLI)
	}
	dir, err := config.UserHome()
	if err != nil {
		return nil, err
	}
	spec, err := a.LaunchCommand(dir, args)
	if err != nil {
		return nil, err
	}
	env, err := EnvErr(v)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(spec.Cmd, spec.Args...)
	cmd.Env, cmd.Dir = env, spec.Dir
	return cmd, nil
}
