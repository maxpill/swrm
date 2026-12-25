// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package account

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/variant"
)

// Window is one limit of a plan, such as the week's.
type Window struct {
	Name string `json:"name"`
	Pct  int    `json:"pct"`
	// ResetsAt is zero when the CLI gave no time swrm can read; Reset is then
	// what it wrote.
	ResetsAt time.Time `json:"resetsAt,omitzero"`
	Reset    string    `json:"reset,omitempty"`
}

// Used is the window's utilization at now: nothing once it has reset.
func (w Window) Used(now time.Time) int {
	if !w.ResetsAt.IsZero() && !now.Before(w.ResetsAt) {
		return 0
	}
	return w.Pct
}

// Resets is when the window starts over, short: the clock today, a weekday
// within a week, else the date. Blank once it has, or when unknown.
func (w Window) Resets(now time.Time) string {
	if w.ResetsAt.IsZero() {
		return w.Reset
	}
	at := w.ResetsAt.In(now.Location())
	y, m, d := now.Date()
	switch midnight := time.Date(y, m, d, 0, 0, 0, 0, now.Location()); {
	case !now.Before(at):
		return ""
	case at.Before(midnight.AddDate(0, 0, 1)):
		return at.Format("15:04")
	case at.Before(midnight.AddDate(0, 0, 7)):
		return at.Format("Mon 15:04")
	default:
		return at.Format("Jan 2")
	}
}

// Usage is how much of an account's plan is used, cached because reading it
// can cost a subprocess (though no tokens — /usage is a local command).
type Usage struct {
	// Windows is empty when the plan could not be read.
	Windows []Window `json:"windows,omitempty"`
	// Note is what else the probe learned: activity for a CLI that reports no
	// plan, or /usage text swrm does not recognise.
	Note string `json:"note,omitempty"`
	// AsOf is when the CLI itself learned the numbers; older than CheckedAt
	// when they come from its last session.
	AsOf      time.Time `json:"asOf,omitzero"`
	CheckedAt time.Time `json:"checkedAt"`
	// failed marks a probe that could not ask, as opposed to one that read
	// "no plan"; such a result is never cached.
	failed bool
}

func (u Usage) checkedAt() time.Time { return u.CheckedAt }

// Known reports whether the plan could be read.
func (u Usage) Known() bool { return len(u.Windows) > 0 }

// Tightest is the window closest to its limit at now.
func (u Usage) Tightest(now time.Time) (Window, bool) {
	if len(u.Windows) == 0 {
		return Window{}, false
	}
	return slices.MaxFunc(u.Windows, func(a, b Window) int { return a.Used(now) - b.Used(now) }), true
}

const usageTTL = 5 * time.Minute

var usageFile = cacheFile[Usage]{"account-usage.json"}

// ReportsPlan reports whether cli's plan limits can be read at all, which is
// what failover needs.
func ReportsPlan(cli string) bool { return cli == "claude" || cli == "codex" }

// UsageForDefault is the plan usage of the account a plain launch of cli uses.
func UsageForDefault(ctx context.Context, cli string) Usage {
	std := variant.StandardBlueprint(cli)
	vs, err := variant.Load()
	if err != nil {
		return UsageFor(ctx, &std, false)
	}
	v, err := vs.Resolve(cli, "", "")
	if err != nil {
		v = &std
	}
	return UsageFor(ctx, v, false)
}

// UsageFor is the plan usage of v's account; fresh skips a recent reading. A
// provider preset has none: another provider's plan is not the CLI's to report.
func UsageFor(ctx context.Context, v *variant.Variant, fresh bool) Usage {
	if v.IsPreset() {
		return Usage{}
	}
	k := cacheKey(v)
	if u, ok := usageFile.load()[k]; ok && !fresh && time.Since(u.CheckedAt) < usageTTL {
		return u
	}
	last, hadLast := usageFile.load()[k]
	var u Usage
	switch v.CLI {
	case "claude":
		u = probeClaudeUsage(ctx, v)
	case "antigravity":
		u = probeAntigravityUsage(v)
	case "codex":
		u = probeCodexUsage(ctx, v)
	case "opencode":
		u = probeOpenCodeUsage(ctx, v)
	}
	u.CheckedAt = time.Now()
	if u.failed || ctx.Err() != nil {
		if hadLast {
			return last // a probe that could not ask says nothing about the account
		}
		return u
	}
	usageFile.edit(func(m map[string]Usage) { m[k] = u })
	return u
}

var (
	windowRe = regexp.MustCompile(`(?m)^\s*(?:Current )?([^:\n]+):\s*(\d{1,3})%\s*used(?:\s*·\s*resets\s*([^\n\r]+))?`)
	pctRe    = regexp.MustCompile(`(\d{1,3})%`)
	zoneRe   = regexp.MustCompile(`^(.*?)\s*\(([^)]+)\)$`)
)

func probeClaudeUsage(ctx context.Context, v *variant.Variant) Usage {
	bin, _ := adapter.FindBinary("claude")
	pctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	// --no-session-persistence is required: without it every probe writes a transcript into the user's session history.
	// The subprocess is the only route to the plan utilization number.
	cmd := exec.CommandContext(pctx, bin, "-p", "--no-session-persistence", "/usage")
	env, err := EnvErr(v)
	if err != nil {
		return Usage{failed: true}
	}
	cmd.Env = env
	out, err := probeOutput(cmd)
	if err != nil {
		return Usage{failed: true}
	}
	return parseClaudeUsage(string(out), time.Now())
}

// probeOutput is cmd.Output that does not wait for a child still holding the
// pipe after the CLI exits or its context ends, as adapter.VersionOutput does.
func probeOutput(cmd *exec.Cmd) ([]byte, error) {
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if errors.Is(err, exec.ErrWaitDelay) {
		err = nil
	}
	return out, err
}

// parseClaudeUsage reads every "<window>: N% used · resets …" line. Tips below
// "What's contributing" hold percentages of session habits, not of the plan.
func parseClaudeUsage(text string, now time.Time) Usage {
	summary, _, _ := strings.Cut(text, "What's contributing")
	var u Usage
	for _, m := range windowRe.FindAllStringSubmatch(summary, -1) {
		pct, _ := strconv.Atoi(m[2])
		w := Window{Name: strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(m[1]), "(all models)")), Pct: pct}
		if w.ResetsAt = parseReset(strings.TrimSpace(m[3]), now); w.ResetsAt.IsZero() {
			w.Reset = strings.TrimSpace(m[3])
		}
		u.Windows = append(u.Windows, w)
	}
	if len(u.Windows) > 0 {
		return u
	}
	// New wording: the highest percentage still says whether the plan is spent.
	for _, m := range pctRe.FindAllStringSubmatch(summary, -1) {
		pct, _ := strconv.Atoi(m[1])
		if len(u.Windows) == 0 || pct > u.Windows[0].Pct {
			u.Windows = []Window{{Name: "plan", Pct: pct}}
		}
	}
	u.Note = strings.TrimSpace(text)
	return u
}

// parseReset reads Claude's "Aug 10 at 2am (Europe/Warsaw)" or "1:40pm (…)",
// which name no year, as the nearest such time that is not long past.
func parseReset(s string, now time.Time) time.Time {
	loc := now.Location()
	if m := zoneRe.FindStringSubmatch(s); m != nil {
		if l, err := time.LoadLocation(m[2]); err == nil {
			loc = l
		}
		s = m[1]
	}
	local := now.In(loc)
	for _, layout := range []string{"Jan 2 at 3:04pm", "Jan 2 at 3pm", "Jan 2, 3:04pm", "Jan 2, 3pm"} {
		if t, err := time.ParseInLocation(layout, s, loc); err == nil {
			t = t.AddDate(local.Year()-t.Year(), 0, 0)
			if t.Before(now.AddDate(0, -6, 0)) {
				t = t.AddDate(1, 0, 0)
			}
			return t
		}
	}
	for _, layout := range []string{"3:04pm", "3pm"} {
		if t, err := time.ParseInLocation(layout, s, loc); err == nil {
			y, m, d := local.Date()
			t = time.Date(y, m, d, t.Hour(), t.Minute(), 0, 0, loc)
			if t.Before(now) {
				t = t.AddDate(0, 0, 1)
			}
			return t
		}
	}
	return time.Time{}
}

// probeAntigravityUsage reports activity: agy reports no plan.
func probeAntigravityUsage(v *variant.Variant) Usage {
	home, _ := config.UserHome()
	if v.Home != "" {
		home = v.Home
	}
	model := "default"
	settingsPath := filepath.Join(home, ".gemini", "antigravity-cli", "settings.json")
	if data, err := os.ReadFile(settingsPath); err == nil {
		var s struct {
			Model string `json:"model"`
		}
		if json.Unmarshal(data, &s) == nil && s.Model != "" {
			model = s.Model
		}
	}
	dbs, _ := adapter.GlobIn(home, ".gemini", "antigravity-cli", "conversations", "*.db")
	return Usage{Note: fmt.Sprintf("Model: %s · %d conversations", model, len(dbs))}
}

func probeCodexUsage(ctx context.Context, v *variant.Variant) Usage {
	h := v.Home
	if h == "" {
		// The launch env knows whether CODEX_HOME is the user's or a profile's.
		env, err := EnvErr(v)
		if err != nil {
			return Usage{failed: true}
		}
		home, _ := config.UserHome()
		if h, _ = adapter.EnvValue(env, "CODEX_HOME"); h == "" {
			h = filepath.Join(home, ".codex")
		}
	}
	model := "default"
	configPath := filepath.Join(h, "config.toml")
	if data, err := os.ReadFile(configPath); err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, "model =") {
				_, val, ok := strings.Cut(line, "=")
				if ok {
					model = strings.Trim(strings.TrimSpace(val), "\"'")
				}
				break
			}
		}
	}
	dbPath := filepath.Join(h, "state_5.sqlite")
	var threadsCount int
	var totalTokens int64
	if _, err := os.Stat(dbPath); err == nil {
		if db, err := sql.Open("sqlite", "file:"+dbPath+"?mode=ro"); err == nil {
			defer func() { _ = db.Close() }()
			row := db.QueryRowContext(ctx, "SELECT COUNT(*), COALESCE(SUM(tokens_used), 0) FROM threads")
			_ = row.Scan(&threadsCount, &totalTokens)
		}
	}
	files, _ := adapter.GlobIn(h, "sessions", "*", "*", "*", "rollout-*.jsonl")
	if threadsCount == 0 {
		threadsCount = len(files)
	}
	u := codexLimits(ctx, files)
	u.Note = fmt.Sprintf("Model: %s · %s tokens · %d threads", model, formatTokens(totalTokens), threadsCount)
	return u
}

// limitsTail is how much of a rollout's end is searched for its last
// rate_limits; the furthest one in 60 real rollouts was 11 KB from the end.
const limitsTail = 256 * 1024

// longestWindow is Codex's longest limit window, 10080 minutes.
const longestWindow = 7 * 24 * time.Hour

// codexLimits is the newest rate_limits any of the rollouts holds. Codex
// writes one with every response and keeps no copy elsewhere, so the reading
// is as old as the last session.
func codexLimits(ctx context.Context, rollouts []string) Usage {
	type rollout struct {
		path string
		mod  time.Time
	}
	files := make([]rollout, 0, len(rollouts))
	for _, p := range rollouts {
		if st, err := os.Stat(p); err == nil {
			files = append(files, rollout{p, st.ModTime()})
		}
	}
	slices.SortFunc(files, func(a, b rollout) int { return b.mod.Compare(a.mod) })
	var best Usage
	now := time.Now()
	for _, f := range files {
		old := now.Sub(f.mod) > longestWindow
		// A file last written before the best reading cannot hold a newer one,
		// and past the longest window a reading only says 0 %.
		if ctx.Err() != nil || (best.Known() && (old || f.mod.Before(best.AsOf))) {
			break
		}
		if u := lastRateLimits(f.path); u.Known() && u.AsOf.After(best.AsOf) {
			best = u
		}
		// The first old file still tells an idle account (0 %) from one that
		// holds no limits at all.
		if old {
			break
		}
	}
	return best
}

func lastRateLimits(path string) Usage {
	f, err := os.Open(path)
	if err != nil {
		return Usage{}
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return Usage{}
	}
	size := min(st.Size(), limitsTail)
	buf := make([]byte, size)
	if _, err := f.ReadAt(buf, st.Size()-size); err != nil && !errors.Is(err, io.EOF) {
		return Usage{}
	}
	lines := bytes.Split(buf, []byte("\n"))
	for i := len(lines) - 1; i >= 0; i-- {
		if bytes.Contains(lines[i], []byte(`"rate_limits"`)) {
			if u := parseRateLimits(lines[i]); u.Known() {
				return u
			}
		}
	}
	return Usage{}
}

func parseRateLimits(line []byte) Usage {
	type window struct {
		UsedPercent   float64 `json:"used_percent"`
		WindowMinutes int     `json:"window_minutes"`
		ResetsAt      int64   `json:"resets_at"`
	}
	var rec struct {
		Timestamp time.Time `json:"timestamp"`
		Payload   struct {
			RateLimits struct {
				LimitID   string  `json:"limit_id"`
				Primary   *window `json:"primary"`
				Secondary *window `json:"secondary"`
			} `json:"rate_limits"`
		} `json:"payload"`
	}
	if json.Unmarshal(line, &rec) != nil {
		return Usage{}
	}
	r := rec.Payload.RateLimits
	if r.LimitID != "" && r.LimitID != "codex" {
		return Usage{} // a limit of one model, not the plan's
	}
	u := Usage{AsOf: rec.Timestamp}
	for _, w := range []*window{r.Primary, r.Secondary} {
		if w == nil {
			continue
		}
		out := Window{Name: windowName(w.WindowMinutes), Pct: int(math.Round(w.UsedPercent))}
		if w.ResetsAt > 0 {
			out.ResetsAt = time.Unix(w.ResetsAt, 0)
		}
		u.Windows = append(u.Windows, out)
	}
	return u
}

func windowName(minutes int) string {
	switch {
	case minutes == 7*24*60:
		return "week"
	case minutes >= 24*60 && minutes%(24*60) == 0:
		return fmt.Sprintf("%dd", minutes/(24*60))
	case minutes >= 60 && minutes%60 == 0:
		return fmt.Sprintf("%dh", minutes/60)
	default:
		return "plan"
	}
}

func formatTokens(n int64) string {
	if n >= 1_000_000_000 {
		return fmt.Sprintf("%.1fB", float64(n)/1_000_000_000)
	}
	if n >= 1_000_000 {
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
	}
	if n >= 1_000 {
		return fmt.Sprintf("%.1fK", float64(n)/1_000)
	}
	return fmt.Sprintf("%d", n)
}

func probeOpenCodeUsage(ctx context.Context, v *variant.Variant) Usage {
	bin, found := adapter.FindBinary("opencode")
	env, envErr := EnvErr(v)
	if found && envErr == nil {
		pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(pctx, bin, "stats")
		cmd.Env = env
		if out, err := probeOutput(cmd); err == nil {
			last := map[string]string{}
			for _, line := range strings.Split(string(out), "\n") {
				for _, label := range []string{"Total Cost", "Sessions", "Messages"} {
					if line = strings.TrimSpace(line); strings.HasPrefix(line, label) {
						f := strings.Fields(line)
						last[label] = f[len(f)-1]
					}
				}
			}
			if last["Total Cost"] != "" || last["Sessions"] != "" {
				return Usage{Note: fmt.Sprintf("Cost: %s · %s sessions · %s msgs", last["Total Cost"], last["Sessions"], last["Messages"])}
			}
		}
	}
	data := v.Home
	if data == "" {
		if data, _ = adapter.EnvValue(env, "XDG_DATA_HOME"); data == "" {
			home, _ := config.UserHome()
			data = filepath.Join(home, ".local", "share")
		}
	}
	files, _ := adapter.GlobIn(data, "opencode", "storage", "session", "*", "ses_*.json")
	return Usage{Note: fmt.Sprintf("Model: default · %d sessions", len(files))}
}

// failoverProbeLimit bounds each usage probe a launch waits for.
const failoverProbeLimit = 10 * time.Second

// Failover swaps an implicitly chosen variant that is out of plan allocation
// for the first one in its failover list that is not; note says so. An
// explicit choice is never second-guessed, and a variant without a failover
// list is never probed: switching accounts is opt-in.
func Failover(ctx context.Context, vs *variant.Store, v *variant.Variant, explicit bool) (picked *variant.Variant, note string) {
	if explicit || v == nil || len(v.Failover) == 0 {
		return v, ""
	}
	pct, known := planUsed(ctx, v)
	if !known || pct < 100 {
		return v, ""
	}
	// Accounts known to have plan left come before ones that could not be read.
	var unread *variant.Variant
	for _, name := range v.Failover {
		next, ok := vs.Find(v.CLI, name)
		if !ok || next.IsStandard {
			continue
		}
		p, k := planUsed(ctx, next)
		if k && p < 100 {
			return next, fmt.Sprintf("%s@%s is at %d%% — switching to @%s", v.CLI, v.Name, pct, next.Name)
		}
		if !k && unread == nil {
			unread = next
		}
	}
	if unread != nil {
		return unread, fmt.Sprintf("%s@%s is at %d%% — switching to @%s", v.CLI, v.Name, pct, unread.Name)
	}
	return v, ""
}

// planUsed is v's plan utilization in percent and whether it could be read.
func planUsed(ctx context.Context, v *variant.Variant) (int, bool) {
	if !ReportsPlan(v.CLI) {
		return 0, false
	}
	ctx, cancel := context.WithTimeout(ctx, failoverProbeLimit)
	defer cancel()
	now := time.Now()
	w, ok := UsageFor(ctx, v, false).Tightest(now)
	return w.Used(now), ok
}
