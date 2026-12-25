// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

// Package pricing resolves per-token USD rates from the community LiteLLM
// pricing table (the same source tokscale used), cached locally, with an
// embedded fallback so cost display works offline.
package pricing

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/maxpill/swrm/internal/config"
)

var sourceURL = "https://raw.githubusercontent.com/BerriAI/litellm/main/model_prices_and_context_window.json"

type Rates struct {
	Input      float64 `json:"input_cost_per_token"`
	Output     float64 `json:"output_cost_per_token"`
	CacheRead  float64 `json:"cache_read_input_token_cost"`
	CacheWrite float64 `json:"cache_creation_input_token_cost"`
	// CacheWrite1h is the 1-hour-TTL cache write rate; zero when the table has none.
	CacheWrite1h float64 `json:"cache_creation_input_token_cost_above_1hr"`
	// Tiers are the long-context rates, smallest threshold first.
	Tiers []Tier `json:"-"`

	entry json.RawMessage // the table entry ForEstimate reads Tiers from, when it has any
}

// Tier is the rates of a response whose prompt is longer than Above tokens.
type Tier struct {
	Above int64
	Rates Rates
}

// ForPrompt is the rates every token of a response bills at when its prompt
// (input, cache reads and cache writes) is tokens long.
func (r Rates) ForPrompt(tokens int64) Rates {
	out := r
	for _, t := range r.Tiers {
		if tokens > t.Above {
			out = t.Rates
		}
	}
	return out
}

// tierKey matches a long-context rate at the standard service tier; the
// _batches, _flex and _priority ones carry a suffix.
var tierKey = regexp.MustCompile(`^(\w+?)_above_(\d+)k_tokens$`)

// tiers reads entry's _above_Nk_tokens rates; one a tier lacks keeps its base rate.
func tiers(entry json.RawMessage, base Rates) []Tier {
	var fields map[string]any
	if json.Unmarshal(entry, &fields) != nil {
		return nil
	}
	byLimit := map[int64]*Rates{}
	for key, v := range fields {
		m := tierKey.FindStringSubmatch(key)
		rate, ok := v.(float64)
		if m == nil || !ok {
			continue
		}
		k, err := strconv.ParseInt(m[2], 10, 64)
		if err != nil || k > math.MaxInt64/1000 {
			continue // would wrap negative and bill every prompt at it
		}
		r := byLimit[k*1000]
		if r == nil {
			long := base
			r = &long
		}
		switch m[1] {
		case "input_cost_per_token":
			r.Input = rate
		case "output_cost_per_token":
			r.Output = rate
		case "cache_read_input_token_cost":
			r.CacheRead = rate
		case "cache_creation_input_token_cost":
			r.CacheWrite = rate
		case "cache_creation_input_token_cost_above_1hr":
			r.CacheWrite1h = rate
		default:
			continue
		}
		byLimit[k*1000] = r
	}
	out := make([]Tier, 0, len(byLimit))
	for limit, r := range byLimit {
		out = append(out, Tier{Above: limit, Rates: *r})
	}
	slices.SortFunc(out, func(a, b Tier) int { return cmp.Compare(a.Above, b.Above) })
	return out
}

// fallback covers the common families when the table is unreachable; the
// Claude families carry their current model's rates (claude-*-5-5, claude-fable-5-2).
var fallback = map[string]Rates{
	"claude-opus":   {Input: 4e-6, Output: 20e-6, CacheRead: 0.2e-6, CacheWrite: 5e-6},
	"claude-sonnet": {Input: 2e-6, Output: 10e-6, CacheRead: 0.1e-6, CacheWrite: 2.5e-6},
	"claude-haiku":  {Input: 0.1e-6, Output: 0.5e-6, CacheRead: 0.01e-6, CacheWrite: 0.125e-6},
	"claude-fable":  {Input: 8e-6, Output: 40e-6, CacheRead: 0.2e-6, CacheWrite: 10e-6},
	"claude":        {Input: 3e-6, Output: 15e-6, CacheRead: 0.3e-6, CacheWrite: 3.75e-6},
	"gpt-5":         {Input: 2e-6, Output: 10e-6, CacheRead: 0.25e-6},
	"gpt-4":         {Input: 2.5e-6, Output: 10e-6, CacheRead: 1.25e-6},
	"gpt":           {Input: 2e-6, Output: 12e-6, CacheRead: 0.2e-6, CacheWrite: 2.5e-6},
	"o1":            {Input: 15e-6, Output: 60e-6, CacheRead: 7.5e-6},
	"o3":            {Input: 10e-6, Output: 40e-6, CacheRead: 2.5e-6},
	"gemini":        {Input: 1.25e-6, Output: 10e-6, CacheRead: 0.31e-6},
	"deepseek":      {Input: 0.14e-6, Output: 0.28e-6, CacheRead: 0.014e-6},
	"qwen":          {Input: 0.4e-6, Output: 1.2e-6, CacheRead: 0.1e-6},
	"minimax":       {Input: 0.3e-6, Output: 1.2e-6, CacheRead: 0.03e-6},
	"mimo":          {Input: 1.0e-6, Output: 3.0e-6, CacheRead: 0.2e-6},
	"glm":           {Input: 0.6e-6, Output: 2.2e-6, CacheRead: 0.1e-6},
	"mistral":       {Input: 2e-6, Output: 6e-6},
	"llama":         {Input: 0.6e-6, Output: 1.8e-6},
}

type table struct {
	mu     sync.RWMutex
	models map[string]Rates
	keys   []string
	loaded bool
}

var tbl table

func cachePath() string { return filepath.Join(config.CacheDir(), "litellm-prices.json") }

// triedPath's mtime is the last failed download.
func triedPath() string { return filepath.Join(config.CacheDir(), "litellm-prices.tried") }

// recent reports whether path was modified less than a day ago.
func recent(path string) bool {
	st, err := os.Stat(path)
	return err == nil && time.Since(st.ModTime()) < 24*time.Hour
}

// providerPrefixes is longest first so a specific prefix wins over its parent
// ("openrouter/xiaomi/" over "openrouter/").
var providerPrefixes = func() []string {
	p := []string{
		"anthropic.", "global.anthropic.", "us.anthropic.", "eu.anthropic.",
		"anthropic/", "openai/", "google/", "gemini/", "azure/", "azure_ai/",
		"openrouter/", "openrouter/xiaomi/", "openrouter/z-ai/",
		"fireworks_ai/", "fireworks_ai/accounts/fireworks/models/",
		"dashscope/", "cerebras/", "baseten/", "baseten/zai-org/",
		"vertex_ai/", "bedrock/", "models/",
	}
	slices.SortStableFunc(p, func(a, b string) int { return len(b) - len(a) })
	return p
}()

// Normalize lowercases a model name and strips provider prefixes.
func Normalize(m string) string {
	m = strings.ToLower(strings.TrimSpace(m))
	for changed := true; changed; {
		changed = false
		for _, p := range providerPrefixes {
			if rest, ok := strings.CutPrefix(m, p); ok {
				m, changed = rest, true
				break
			}
		}
	}
	return strings.TrimPrefix(m, "fw-")
}

// ForEstimate returns rates for a model: exact match, then provider-prefix-stripped,
// then longest-prefix, then family fallback; and whether they are that last guess.
func ForEstimate(model string) (Rates, bool) {
	r, estimated := find(model)
	entry := r.entry
	r.entry = nil
	if entry != nil {
		r.Tiers = tiers(entry, r)
	}
	return r, estimated
}

func find(model string) (Rates, bool) {
	ensureLoaded()
	tbl.mu.RLock()
	defer tbl.mu.RUnlock()

	norm := Normalize(model)

	if model != "" && tbl.models != nil {
		if r, ok := tbl.models[model]; ok {
			return r, false
		}
		if r, ok := tbl.models[strings.ToLower(model)]; ok {
			return r, false
		}
		// LiteLLM keys often carry provider prefixes ("anthropic/claude-…", "anthropic.claude-…").
		for _, prefix := range []string{
			"anthropic/", "anthropic.", "global.anthropic.", "us.anthropic.",
			"openai/", "gemini/", "vertex_ai/", "dashscope/", "openrouter/",
		} {
			if r, ok := tbl.models[prefix+model]; ok {
				return r, false
			}
			if r, ok := tbl.models[prefix+strings.ToLower(model)]; ok {
				return r, false
			}
		}
		if i := strings.LastIndex(model, "/"); i >= 0 {
			if r, ok := tbl.models[model[i+1:]]; ok {
				return r, false
			}
			if r, ok := tbl.models[strings.ToLower(model[i+1:])]; ok {
				return r, false
			}
		}
		// Match against normalized table entries (deterministic sorted order).
		for _, k := range tbl.keys {
			nk := Normalize(k)
			if nk == norm || nk == strings.ToLower(model) {
				return tbl.models[k], false
			}
		}
		// Stem suffix / substring match (e.g. "azure_ai/FW-MiniMax-M3" vs "minimax-m3").
		for _, k := range tbl.keys {
			nk := Normalize(k)
			if strings.HasSuffix(nk, "/"+norm) || strings.HasSuffix(nk, "-"+norm) {
				return tbl.models[k], false
			}
		}
		// Longest matching table key that is a prefix of the model name
		// (handles date-stamped variants).
		best, bestLen := Rates{}, 0
		for _, k := range tbl.keys {
			nk := Normalize(k)
			if len(nk) > bestLen && (strings.HasPrefix(norm, nk) || strings.HasPrefix(model, k)) {
				best, bestLen = tbl.models[k], len(nk)
			}
		}
		if bestLen > 0 {
			return best, false
		}
	}
	// Longest matching family prefix.
	fallbackFamilies := []string{
		"claude-opus", "claude-sonnet", "claude-haiku", "claude-fable", "claude",
		"gpt-5", "gpt-4", "gpt", "o1", "o3", "gemini",
		"deepseek", "qwen", "minimax", "mimo", "glm", "mistral", "llama",
	}
	best, bestLen := fallback["claude"], 0
	if strings.HasPrefix(norm, "codex") {
		best = fallback["gpt-5"]
	}
	for _, k := range fallbackFamilies {
		r := fallback[k]
		if len(k) > bestLen && (strings.HasPrefix(norm, k) || strings.HasPrefix(model, k)) {
			best, bestLen = r, len(k)
		}
	}
	return best, true
}

// Offline reports whether swrm may fetch the pricing table. Set
// SWRM_OFFLINE=1 to keep swrm from making any network call — cost then comes
// from a cached table if there is one, and the embedded family rates
// otherwise. Tests set it so they stay hermetic.
func Offline() bool { return os.Getenv("SWRM_OFFLINE") != "" }

func ensureLoaded() {
	tbl.mu.Lock()
	defer tbl.mu.Unlock()
	if tbl.loaded {
		return
	}
	tbl.loaded = true
	if recent(cachePath()) && load() {
		return
	}
	if !Offline() && !recent(triedPath()) && refresh() {
		return
	}
	load() // stale cache beats no cache
}

// load parses the cached table (caller holds the lock).
func load() bool {
	data, err := os.ReadFile(cachePath())
	if err != nil {
		return false
	}
	models, keys := parse(data)
	if len(models) == 0 {
		return false
	}
	tbl.models = models
	tbl.keys = keys
	return true
}

// parse reads a price table into its usable entries, keys sorted, with one
// decoder walking the table straight into Rates.
func parse(data []byte) (map[string]Rates, []string) {
	dec := json.NewDecoder(bytes.NewReader(data))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil, nil
	}
	// An entry counts as usable if it prices anything at all. Deliberately
	// not "both input and output must be > 0": 131 entries in the real table
	// are embedding models with input-only pricing, and zero really is their
	// output cost. Don't "fix" a zero rate here by falling back to a family
	// average — that invents charges for models that genuinely have none.
	models := map[string]Rates{}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, nil
		}
		key, _ := tok.(string)
		start := dec.InputOffset()
		var r Rates
		err = dec.Decode(&r)
		if typeErr := (*json.UnmarshalTypeError)(nil); err != nil && !errors.As(err, &typeErr) {
			return nil, nil
		}
		if err != nil || !(r.Input > 0 || r.Output > 0) {
			delete(models, key) // a later duplicate wins, as it did in a map
			continue
		}
		if v := bytes.TrimLeft(data[start:dec.InputOffset()], " \t\r\n:"); bytes.Contains(v, []byte(`k_tokens"`)) {
			r.entry = bytes.Clone(v)
		}
		models[key] = r
	}
	if _, err := dec.Token(); err != nil {
		return nil, nil
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, nil
	}
	return models, slices.Sorted(maps.Keys(models))
}

// refresh downloads the table (caller holds the lock).
func refresh() (ok bool) {
	defer func() {
		if !ok {
			// Retry in 24h, not on every run, with a stale, missing or unloadable cache alike.
			_ = os.MkdirAll(config.CacheDir(), 0o755)
			_ = os.WriteFile(triedPath(), nil, 0o644)
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, sourceURL, nil)
	req.Header.Set("User-Agent", "swrm")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	data := make([]byte, 0, 4<<20)
	buf := make([]byte, 64<<10)
	for {
		n, err := resp.Body.Read(buf)
		data = append(data, buf[:n]...)
		if err != nil || len(data) > 32<<20 {
			break
		}
	}
	// Valid JSON that prices nothing (`{}`, a restructured file) must not replace the cache.
	models, keys := parse(data)
	if len(models) == 0 {
		return false
	}
	_ = os.MkdirAll(config.CacheDir(), 0o755)
	if config.WriteFileAtomic(cachePath(), data, 0o644) != nil {
		return false
	}
	tbl.models = models
	tbl.keys = keys
	return true
}

// SeedForTest replaces the table; nil leaves only the family fallback.
func SeedForTest(models map[string]Rates) {
	tbl.mu.Lock()
	defer tbl.mu.Unlock()
	keys := make([]string, 0, len(models))
	for k := range models {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	tbl.models, tbl.keys, tbl.loaded = models, keys, true
}

// RefreshNow forces a re-download (used by `swrm stats --refresh-prices`).
// Explicit, so it ignores SWRM_OFFLINE.
func RefreshNow() bool {
	tbl.mu.Lock()
	defer tbl.mu.Unlock()
	tbl.loaded = true
	if refresh() {
		return true
	}
	load() // keep the cached table when the download fails
	return false
}
