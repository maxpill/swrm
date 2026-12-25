// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package opencode

import (
	"crypto/rand"
	"math/big"
	"sync"
	"time"
)

const base62 = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

var (
	idClock = time.Now
	idMu    sync.Mutex
	idLast  uint64
)

// newID mints an OpenCode id: prefix_, 12 hex of a 48-bit time-and-counter
// value (bitwise NOT for descending session ids), then 14 random base62.
func newID(prefix string, desc bool) string {
	idMu.Lock()
	v := uint64(idClock().UnixMilli()) * 0x1000
	if v <= idLast {
		v = idLast + 1
	}
	idLast = v
	idMu.Unlock()

	v &= 1<<48 - 1
	if desc {
		v = ^v & (1<<48 - 1)
	}
	const hex = "0123456789abcdef"
	out := make([]byte, 0, len(prefix)+27)
	out = append(out, prefix...)
	out = append(out, '_')
	for shift := 44; shift >= 0; shift -= 4 {
		out = append(out, hex[v>>uint(shift)&0xf])
	}
	for range 14 {
		n, _ := rand.Int(rand.Reader, big.NewInt(int64(len(base62))))
		out = append(out, base62[n.Int64()])
	}
	return string(out)
}
