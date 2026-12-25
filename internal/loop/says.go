// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package loop

import (
	"fmt"
	"time"
)

// Says is a loop's state in the user's words.
func Says(v View) string {
	switch {
	case v.Interrupted():
		return "cut off"
	case !v.Running:
		return "ended"
	case v.Status.Finishing:
		return "ending"
	}
	return "running"
}

// Tally is how many rounds are done and failed.
func Tally(v View) string {
	ok, failed := v.Counts()
	says := RoundCount(ok)
	if failed > 0 {
		says += fmt.Sprintf(", %d failed", failed)
	}
	return says
}

// RoundCount is "1 round" or "2 rounds".
func RoundCount(n int) string {
	if n == 1 {
		return "1 round"
	}
	return fmt.Sprintf("%d rounds", n)
}

// Span is a duration in its two largest units: 2h 10m, 3m 12s, 38s.
func Span(d time.Duration) string {
	d = max(0, d).Round(time.Second)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm %ds", int(d.Minutes()), int(d.Seconds())%60)
	}
	d = d.Round(time.Minute)
	if d%time.Hour == 0 {
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dh %dm", int(d.Hours()), int(d.Minutes())%60)
}

// waitCounts is the longest wait that is told as time left, not as a clock.
const waitCounts = 10 * time.Minute

// Now is the state of an agent in a few words: its round, until when it waits,
// or that it is over.
func Now(v View, s AgentStatus, now time.Time) string {
	switch {
	case v.Interrupted():
		return "cut off"
	case s.State == Working:
		return fmt.Sprintf("round %d · %s", s.Round+1, Span(now.Sub(s.Since)))
	case s.State == Waiting && !s.Until.IsZero() && s.Until.Sub(now) < waitCounts:
		return "next round in " + Span(s.Until.Sub(now))
	case s.State == Waiting && !s.Until.IsZero():
		return "waits until " + clock(s.Until, now)
	case s.State == Waiting:
		return fmt.Sprintf("starting round %d", s.Round+1)
	}
	return "ended"
}

// Doing is Now with the tool it runs, what it waits for or why it ended.
func Doing(v View, s AgentStatus, now time.Time) string {
	says := Now(v, s, now)
	switch {
	case v.Interrupted() || s.Note == "":
	case s.State == Ended:
		return s.Note
	default:
		says += " · " + s.Note
	}
	return says
}

// clock names the day only when it is another one.
func clock(at, now time.Time) string {
	at = at.In(now.Location())
	if at.YearDay() == now.YearDay() && at.Year() == now.Year() {
		return at.Format("15:04")
	}
	return at.Format("Mon 15:04")
}
