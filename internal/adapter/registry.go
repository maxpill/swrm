// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package adapter

// Registry holds all compiled-in adapters in display order.
// A new CLI integration registers itself here and nowhere else.
var registry []Adapter

func Register(a Adapter) {
	registry = append(registry, a)
}

// Reset restores the registry to a previous snapshot. Tests use it to
// register a fixture adapter without leaking it into other tests.
func Reset(adapters []Adapter) {
	registry = append(registry[:0:0], adapters...)
}

func All() []Adapter {
	return registry
}

func ByID(id string) (Adapter, bool) {
	for _, a := range registry {
		if a.Info().ID == id {
			return a, true
		}
	}
	return nil, false
}
