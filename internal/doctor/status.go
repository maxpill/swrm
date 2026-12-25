// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package doctor

type Status int

const (
	OK Status = iota
	Warn
	Fail
	Skip
)

func (s Status) Symbol() string {
	switch s {
	case OK:
		return "✓"
	case Warn:
		return "⚠"
	case Fail:
		return "✗"
	}
	return "-"
}

func (s Status) String() string {
	switch s {
	case OK:
		return "ok"
	case Warn:
		return "warn"
	case Fail:
		return "fail"
	}
	return "skip"
}

func (s Status) MarshalText() ([]byte, error) { return []byte(s.String()), nil }

// Treatment is the action that fixes a failing check. The CLI uses it to
// decide whether `--fix` can repair the issue silently, instead of
// pattern-matching human-readable strings.
type Treatment int

const (
	// TreatmentNone reports the issue but offers no automated remedy.
	TreatmentNone Treatment = iota
	// TreatmentSync means `swrm sync` will resolve the issue.
	TreatmentSync
	// TreatmentInstall means `swrm install <cli>` is the path forward —
	// doctor never runs it itself because installing runs vendor scripts.
	TreatmentInstall
)

// String makes Treatment readable in test failures.
func (t Treatment) MarshalText() ([]byte, error) { return []byte(t.String()), nil }

func (t Treatment) String() string {
	switch t {
	case TreatmentSync:
		return "sync"
	case TreatmentInstall:
		return "install"
	}
	return ""
}

type Check struct {
	CLI    string `json:"cli,omitempty"`
	Name   string `json:"name"`
	Status Status `json:"status"`
	Detail string `json:"detail"`
	// Treatment names the command that would fix this check when Status
	// is Warn or Fail. Empty when no automated fix exists or the fix is
	// not safe to run automatically.
	Treatment Treatment `json:"fix,omitempty"`
}
