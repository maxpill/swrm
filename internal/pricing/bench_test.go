// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package pricing

import (
	"fmt"
	"strings"
	"testing"
)

// realisticTable is shaped like LiteLLM's table: ~7600 entries, ~6 MB, a
// third unpriced, one in eighteen with long-context tiers and their
// _priority/_flex variants.
func realisticTable() []byte {
	var b strings.Builder
	b.WriteString("{\n")
	for i := range 7600 {
		if i > 0 {
			b.WriteString(",\n")
		}
		fmt.Fprintf(&b, `  "provider-%d/model-%d-2026-%02d-%02d": {`, i%40, i, i%12+1, i%28+1)
		fmt.Fprintf(&b, `"litellm_provider": "provider-%d", "mode": "chat", `, i%40)
		fmt.Fprintf(&b, `"source": "https://example.com/provider-%d/pricing#model-%d", `, i%40, i)
		fmt.Fprintf(&b, `"max_input_tokens": %d, "max_output_tokens": %d, `, 128000+i, 8192+i)
		if i%3 != 0 {
			fmt.Fprintf(&b, `"input_cost_per_token": %g, "output_cost_per_token": %g, `, float64(i%50+1)*1e-7, float64(i%50+1)*5e-7)
			fmt.Fprintf(&b, `"input_cost_per_token_priority": %g, "output_cost_per_token_priority": %g, `, float64(i%50+1)*2e-7, float64(i%50+1)*1e-6)
		} else {
			b.WriteString(`"input_cost_per_token": null, "output_cost_per_image": 0.04, `)
		}
		if i%2 == 0 {
			fmt.Fprintf(&b, `"cache_read_input_token_cost": %g, `, float64(i%50+1)*1e-8)
		}
		if i%7 == 0 {
			fmt.Fprintf(&b, `"cache_creation_input_token_cost": %g, "cache_creation_input_token_cost_above_1hr": %g, `, float64(i%50+1)*1.25e-7, float64(i%50+1)*2e-7)
		}
		if i%18 == 1 {
			for _, k := range []string{"input_cost_per_token", "output_cost_per_token", "cache_read_input_token_cost", "cache_creation_input_token_cost"} {
				fmt.Fprintf(&b, `"%s_above_272k_tokens": %g, "%s_above_272k_tokens_priority": %g, "%s_above_272k_tokens_flex": %g, `, k, float64(i%50+1)*2e-7, k, float64(i%50+1)*4e-7, k, float64(i%50+1)*1e-7)
			}
		}
		if i%40 == 3 {
			b.WriteString(`"search_context_cost_per_query": {"search_context_size_high": 0.05, "search_context_size_low": 0.03, "search_context_size_medium": 0.035}, `)
		}
		b.WriteString(`"supported_endpoints": ["/v1/chat/completions", "/v1/responses", "/v1/batch"], `)
		b.WriteString(`"supported_modalities": ["text", "image"], `)
		b.WriteString(`"supports_function_calling": true, "supports_vision": true, "supports_tool_choice": true, `)
		b.WriteString(`"supports_response_schema": true, "supports_reasoning": false, "supports_prompt_caching": true, `)
		b.WriteString(`"supports_system_messages": true, "supports_pdf_input": false, "deprecation_date": "2027-06-30"}`)
	}
	b.WriteString("\n}\n")
	return []byte(b.String())
}

func BenchmarkParse(b *testing.B) {
	data := realisticTable()
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	for b.Loop() {
		if models, _ := parse(data); len(models) == 0 {
			b.Fatal("nothing parsed")
		}
	}
}
