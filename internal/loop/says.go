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

// Doing is what an agent does now: its round and tool, what it waits for, or
// why it ended.
func Doing(v View, s AgentStatus, now time.Time) string {
	if v.Interrupted() {
		return "cut off"
	}
	says := ""
	switch s.State {
	case Working:
		says = fmt.Sprintf("round %d, %s", s.Round+1, now.Sub(s.Since).Round(time.Second))
	case Waiting:
		if !s.Until.IsZero() {
			says = "goes on " + clock(s.Until, now)
		}
	}
	if s.Note != "" {
		if says != "" {
			says += " · "
		}
		says += s.Note
	}
	return says
}

// clock names the day only when it is another one.
func clock(at, now time.Time) string {
	at = at.In(now.Location())
	if at.YearDay() == now.YearDay() && at.Year() == now.Year() {
		return "at " + at.Format("15:04")
	}
	return at.Format("Mon 15:04")
}
