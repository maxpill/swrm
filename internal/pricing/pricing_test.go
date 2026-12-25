// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package pricing

import (
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/maxpill/swrm/internal/config"
)

func seed(models map[string]Rates) { SeedForTest(models) }

func TestMatching(t *testing.T) {
	seed(map[string]Rates{
		"claude-fable-5":          {Input: 1e-5, Output: 5e-5},
		"anthropic.claude-opus-5": {Input: 5e-6, Output: 2.5e-5},
		"anthropic/claude-x-9":    {Input: 7e-6, Output: 9e-6},
		"gpt-5.6-terra":           {Input: 2e-6, Output: 1.2e-5},
		"gemini-3-pro":            {Input: 1e-6, Output: 8e-6},
		"azure_ai/FW-MiniMax-M3":  {Input: 3e-7, Output: 1.2e-6},
		"dashscope/qwen3.8-max":   {Input: 2e-6, Output: 6e-6},
	})
	cases := []struct {
		model string
		want  float64 // input rate
	}{
		{"claude-fable-5", 1e-5},           // exact
		{"claude-opus-5", 5e-6},            // anthropic. dot-prefix in table
		{"claude-x-9", 7e-6},               // provider-prefix in table
		{"gpt-5.6-terra-2026-01-01", 2e-6}, // longest-prefix (dated variant)
		{"anthropic/claude-fable-5", 1e-5}, // provider-prefix in query
		{"MiniMax-M3", 3e-7},               // casing + FW- prefix normalization
		{"qwen3.8-max", 2e-6},              // dashscope/ prefix in table
		{"claude-opus-99-unknown", 4e-6},   // family fallback
		{"deepseek-r1-unknown", 0.14e-6},   // family fallback deepseek
		{"totally-unknown-model", 3e-6},    // ultimate fallback
	}
	for _, c := range cases {
		if got := For(c.model).Input; got != c.want {
			t.Errorf("For(%q).Input = %v, want %v", c.model, got, c.want)
		}
	}
}

func TestEmptyTableUsesFallback(t *testing.T) {
	seed(nil)
	if got := For("claude-sonnet-5").Input; got != 2e-6 {
		t.Errorf("fallback sonnet input = %v", got)
	}
}

// Map iteration order is random, so a longest-prefix bug shows up only intermittently; the loop below runs the lookup 200 times.
func TestPrefixMatchIsStableAcrossRuns(t *testing.T) {
	seed(map[string]Rates{
		"gpt-5":       {Input: 1e-6},
		"gpt-5-codex": {Input: 2e-6},
	})
	for range 200 {
		if got := For("gpt-5-codex-2026-01-15").Input; got != 2e-6 {
			t.Fatalf("unstable prefix match: got %v, want the longer key's 2e-6", got)
		}
	}
}

// Offline, an unknown Claude model of a family prices at that family's
// current model (claude-*-5-5, claude-fable-5-2), not a retired one.
func TestClaudeFamilyFallbacksAreCurrentRates(t *testing.T) {
	seed(nil)
	for model, want := range map[string]Rates{
		"claude-opus-9":   {Input: 4e-6, Output: 20e-6, CacheRead: 0.2e-6, CacheWrite: 5e-6},
		"claude-sonnet-9": {Input: 2e-6, Output: 10e-6, CacheRead: 0.1e-6, CacheWrite: 2.5e-6},
		"claude-haiku-9":  {Input: 0.1e-6, Output: 0.5e-6, CacheRead: 0.01e-6, CacheWrite: 0.125e-6},
		"claude-fable-9":  {Input: 8e-6, Output: 40e-6, CacheRead: 0.2e-6, CacheWrite: 10e-6},
	} {
		if got := For(model); !reflect.DeepEqual(got, want) {
			t.Errorf("For(%q) = %+v, want %+v", model, got, want)
		}
	}
}

func TestFamilyFallbackPrefersLongestPrefix(t *testing.T) {
	seed(nil)
	for range 200 {
		if got := For("claude-opus-4-8").Input; got != fallback["claude-opus"].Input {
			t.Fatalf("opus fell back to %v, want %v", got, fallback["claude-opus"].Input)
		}
	}
}

// An unknown model must never price at zero — that would silently report a
// whole session as free rather than as an estimate.
func TestUnknownModelIsNeverFree(t *testing.T) {
	seed(map[string]Rates{"known": {Input: 1e-6, Output: 1e-6}})
	for _, model := range []string{"totally-unknown", "", "weird/thing:v2", "x"} {
		got := For(model)
		if got.Input == 0 && got.Output == 0 {
			t.Errorf("For(%q) priced at zero — cost would read $0.00", model)
		}
	}
}

// Rates come straight out of the table, so a units slip (per-million vs
// per-token) would be invisible. Pin the arithmetic end to end.
func TestRatesComposeIntoExpectedCost(t *testing.T) {
	seed(map[string]Rates{
		"m": {Input: 3e-6, Output: 15e-6, CacheRead: 0.3e-6, CacheWrite: 3.75e-6},
	})
	r := For("m")
	// 1M input + 100k output + 500k cache reads + 50k cache writes.
	got := 1_000_000*r.Input + 100_000*r.Output + 500_000*r.CacheRead + 50_000*r.CacheWrite
	want := 3.0 + 1.5 + 0.15 + 0.1875
	if diff := got - want; diff > 1e-9 || diff < -1e-9 {
		t.Errorf("cost = %v, want %v", got, want)
	}
}

func TestNormalizeStripsLongestPrefixFirst(t *testing.T) {
	for in, want := range map[string]string{
		"openrouter/xiaomi/mimo-v2":                      "mimo-v2",
		"openrouter/z-ai/glm-5":                          "glm-5",
		"fireworks_ai/accounts/fireworks/models/kimi-k3": "kimi-k3",
		"baseten/zai-org/GLM-5":                          "glm-5",
		"openrouter/anthropic/claude-x":                  "claude-x",
		"Global.Anthropic.claude-opus-5":                 "claude-opus-5",
		"claude-opus-5":                                  "claude-opus-5",
	} {
		if got := Normalize(in); got != want {
			t.Errorf("Normalize(%q) = %q, want %q", in, got, want)
		}
	}
}

func failingSource(t *testing.T) { serveSource(t, http.StatusInternalServerError, "boom") }

// serveSource points the download at a server answering status and body, and
// returns how many times it was asked.
func serveSource(t *testing.T, status int, body string) *atomic.Int32 {
	t.Helper()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	old := sourceURL
	sourceURL = srv.URL
	t.Cleanup(func() { sourceURL = old; srv.Close(); SeedForTest(nil) })
	return &hits
}

func seedCacheFile(t *testing.T, age time.Duration) {
	t.Helper()
	t.Setenv("SWRM_HOME", t.TempDir())
	if err := os.MkdirAll(config.CacheDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cachePath(), []byte(`{"cache-only-model":{"input_cost_per_token":7e-6,"output_cost_per_token":9e-6}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-age)
	if err := os.Chtimes(cachePath(), old, old); err != nil {
		t.Fatal(err)
	}
}

func TestRefreshNowFailureKeepsCachedTable(t *testing.T) {
	seedCacheFile(t, time.Hour)
	failingSource(t)
	SeedForTest(nil)
	if RefreshNow() {
		t.Fatal("refresh should fail")
	}
	if got := For("cache-only-model").Input; got != 7e-6 {
		t.Errorf("Input = %v, want 7e-6 from the cache", got)
	}
}

// A 200 that is JSON but not the price table is a failed download: the cached
// table stays, and the attempt is recorded so the next run does not fetch again.
func TestRefreshKeepsTheCacheOverAnUnpricedTable(t *testing.T) {
	for _, body := range []string{`{}`, `null`, `[]`, `{"data":{"models":[]}}`, `{"m":{"price":1}}`} {
		t.Run(body, func(t *testing.T) {
			seedCacheFile(t, time.Hour)
			serveSource(t, http.StatusOK, body)
			SeedForTest(nil)
			if RefreshNow() {
				t.Fatal("refresh accepted a table that prices nothing")
			}
			tbl.mu.Lock()
			ok := load()
			tbl.mu.Unlock()
			if !ok {
				t.Fatal("the cached table no longer loads")
			}
			if got := For("cache-only-model").Input; got != 7e-6 {
				t.Errorf("Input = %v, want 7e-6 from the cache", got)
			}
			if !recent(triedPath()) {
				t.Error("the failed refresh was not recorded")
			}
		})
	}
}

func TestFailedRefreshOfStaleCacheDefersNextAttempt(t *testing.T) {
	seedCacheFile(t, 48*time.Hour)
	hits := serveSource(t, http.StatusInternalServerError, "boom")
	t.Setenv("SWRM_OFFLINE", "")
	for range 2 {
		tbl.mu.Lock()
		tbl.loaded = false
		tbl.mu.Unlock()
		if got := For("cache-only-model").Input; got != 7e-6 {
			t.Errorf("stale cache not used: %v", got)
		}
	}
	if n := hits.Load(); n != 1 {
		t.Errorf("downloaded %d times, want once a day", n)
	}
}

// With no cached table a failed download is remembered, so the next process
// prices from the family fallbacks instead of waiting on the network again.
func TestFailedFirstDownloadWaitsADay(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	t.Setenv("SWRM_OFFLINE", "")
	hits := serveSource(t, http.StatusInternalServerError, "boom")
	newProcess := func() Rates {
		tbl.mu.Lock()
		tbl.models, tbl.keys, tbl.loaded = nil, nil, false
		tbl.mu.Unlock()
		return For("claude-opus-9")
	}
	for range 2 {
		if got := newProcess(); !reflect.DeepEqual(got, fallback["claude-opus"]) {
			t.Fatalf("got %+v, want the opus fallback", got)
		}
	}
	if n := hits.Load(); n != 1 {
		t.Fatalf("downloaded %d times, want once a day", n)
	}
	old := time.Now().Add(-25 * time.Hour)
	if err := os.Chtimes(triedPath(), old, old); err != nil {
		t.Fatal(err)
	}
	newProcess()
	if n := hits.Load(); n != 2 {
		t.Errorf("a day later downloaded %d times in all, want a retry", n)
	}
}

func TestCodexModelsFallBackToGPT5Rates(t *testing.T) {
	SeedForTest(nil)
	if got := For("codex-auto-review"); !reflect.DeepEqual(got, fallback["gpt-5"]) {
		t.Errorf("got %+v, want gpt-5 fallback", got)
	}
}

// Above its threshold a response bills every token at the long-context rate;
// the _batches, _flex and _priority rates are other products.
func TestLongContextRatesComeFromTheTable(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	if err := os.MkdirAll(config.CacheDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cachePath(), []byte(`{
"long": {"input_cost_per_token": 1e-7, "output_cost_per_token": 5e-7, "cache_read_input_token_cost": 1e-8,
  "cache_creation_input_token_cost": 1.25e-7, "cache_creation_input_token_cost_above_1hr": 2e-7,
  "input_cost_per_token_above_100k_tokens": 5e-7, "input_cost_per_token_above_100k_tokens_batches": 9,
  "input_cost_per_token_above_100k_tokens_priority": 9, "output_cost_per_token_above_100k_tokens": 2.5e-6,
  "output_cost_per_token_above_100k_tokens_flex": 9, "cache_creation_input_token_cost_above_100k_tokens": 6.25e-7,
  "cache_creation_input_token_cost_above_1hr_above_100k_tokens": 1e-6},
"two": {"input_cost_per_token": 1e-6, "output_cost_per_token": 1e-6,
  "input_cost_per_token_above_256k_tokens": 4e-6, "input_cost_per_token_above_32k_tokens": 2e-6},
"flat": {"input_cost_per_token": 3e-6, "output_cost_per_token": 3e-6, "input_cost_per_image_above_128k_tokens": 1}
}`), 0o644); err != nil {
		t.Fatal(err)
	}
	tbl.mu.Lock()
	ok := load()
	tbl.loaded = true
	tbl.mu.Unlock()
	t.Cleanup(func() { SeedForTest(nil) })
	if !ok {
		t.Fatal("table did not load")
	}
	base := Rates{Input: 1e-7, Output: 5e-7, CacheRead: 1e-8, CacheWrite: 1.25e-7, CacheWrite1h: 2e-7}
	// No long cache read rate in the table: it keeps the base one.
	long := Rates{Input: 5e-7, Output: 2.5e-6, CacheRead: 1e-8, CacheWrite: 6.25e-7, CacheWrite1h: 1e-6}
	for _, c := range []struct {
		model  string
		tokens int64
		want   Rates
	}{
		{"long", 100_000, base},
		{"long", 100_001, long},
		{"two", 32_000, Rates{Input: 1e-6, Output: 1e-6}},
		{"two", 200_000, Rates{Input: 2e-6, Output: 1e-6}},
		{"two", 300_000, Rates{Input: 4e-6, Output: 1e-6}},
		{"flat", 900_000, Rates{Input: 3e-6, Output: 3e-6}},
	} {
		got := For(c.model).ForPrompt(c.tokens)
		got.Tiers = nil
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s at %d tokens = %+v, want %+v", c.model, c.tokens, got, c.want)
		}
	}
}

func TestForEstimateSaysWhenTheRatesAreAFamilyGuess(t *testing.T) {
	seed(map[string]Rates{"gpt-5.6-terra": {Input: 2e-6, Output: 1.2e-5}})
	if _, est := ForEstimate("gpt-5.6-terra"); est {
		t.Error("a table entry was called an estimate")
	}
	if _, est := ForEstimate("codex-auto-review"); !est {
		t.Error("a model missing from the table was not called an estimate")
	}
}

// Whatever the table holds, a model's tiers start at a non-negative prompt
// length, ascend, and ForPrompt moves to each one just past its threshold.
func FuzzParse(f *testing.F) {
	f.Add(`{"m": {"input_cost_per_token": 1e-6, "input_cost_per_token_above_200k_tokens": 2e-6, "output_cost_per_token_above_32k_tokens": 3e-6}}`)
	f.Add(`{"m": {"output_cost_per_token": 1, "cache_read_input_token_cost_above_0k_tokens": 2, "input_cost_per_token_above_1k_tokens_flex": 9}}`)
	f.Add(`{"m": {"input_cost_per_token": 1, "input_cost_per_token_above_9223372036854776k_tokens": 2}}`)
	f.Add(`{"m": {"input_cost_per_token": 1}, "m": null} `)
	f.Add(`[]`)
	f.Fuzz(func(t *testing.T, table string) {
		models, keys := parse([]byte(table))
		if len(keys) != len(models) {
			t.Fatalf("%d keys for %d models", len(keys), len(models))
		}
		plain := func(r Rates) Rates { r.Tiers, r.entry = nil, nil; return r }
		for _, k := range keys {
			r := models[k]
			if entry := r.entry; entry != nil {
				r.entry = nil
				r.Tiers = tiers(entry, r)
			}
			prev := plain(r)
			for i, tier := range r.Tiers {
				if tier.Above < 0 || i > 0 && tier.Above <= r.Tiers[i-1].Above {
					t.Fatalf("%s: tiers %+v", k, r.Tiers)
				}
				if got := plain(r.ForPrompt(tier.Above)); !reflect.DeepEqual(got, prev) {
					t.Fatalf("%s at %d tokens = %+v, want %+v", k, tier.Above, got, prev)
				}
				if got := plain(r.ForPrompt(tier.Above + 1)); !reflect.DeepEqual(got, plain(tier.Rates)) {
					t.Fatalf("%s past %d tokens = %+v, want %+v", k, tier.Above, got, tier.Rates)
				}
				prev = plain(tier.Rates)
			}
		}
	})
}

// For returns rates for a model: exact match, then provider-prefix-stripped,
// then longest-prefix, then family fallback.
func For(model string) Rates {
	r, _ := ForEstimate(model)
	return r
}
