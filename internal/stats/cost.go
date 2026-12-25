// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package stats

import "github.com/maxpill/swrm/internal/pricing"

// oneHourWriteRatio is Anthropic's 1h cache write premium over the 5m rate
// (2× vs 1.25× input), used when the table carries no 1h rate.
const oneHourWriteRatio = 1.6

// pricer prices records at the current table, memoised per model because
// pricing.ForEstimate can scan the whole table on a miss.
type pricer map[string]pricedModel

type pricedModel struct {
	rates     pricing.Rates
	estimated bool
}

// priceEstimate is the record's cost, and whether the rates were a family guess.
func (pc pricer) priceEstimate(r Record) (float64, bool) {
	if r.VendorCost {
		return r.Cost, false
	}
	pm, ok := pc[r.Model]
	if !ok {
		pm.rates, pm.estimated = pricing.ForEstimate(r.Model)
		pc[r.Model] = pm
	}
	p := pm.rates
	p = p.ForPrompt(r.Input + r.CacheRead + r.CacheWrite)
	cw1h := p.CacheWrite1h
	if cw1h == 0 {
		cw1h = oneHourWriteRatio * p.CacheWrite
	}
	return float64(r.Input)*p.Input + float64(r.Output)*p.Output +
		float64(r.CacheRead)*p.CacheRead +
		float64(r.CacheWrite-r.CacheWrite1h)*p.CacheWrite + float64(r.CacheWrite1h)*cw1h, pm.estimated
}
