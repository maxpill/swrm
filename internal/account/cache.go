// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package account

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/filelock"
	"github.com/maxpill/swrm/internal/launch"
	"github.com/maxpill/swrm/internal/variant"
)

// cacheKeep is how long a reading nobody refreshed stays on disk.
const cacheKeep = 30 * 24 * time.Hour

// reading is one cached answer about an account.
type reading interface{ checkedAt() time.Time }

// cacheFile is a small JSON map of readings that several swrm processes share.
type cacheFile[T reading] struct{ name string }

func (c cacheFile[T]) path() string { return filepath.Join(config.CacheDir(), c.name) }

func (c cacheFile[T]) load() map[string]T {
	m := map[string]T{}
	if data, err := os.ReadFile(c.path()); err == nil {
		_ = json.Unmarshal(data, &m)
	}
	return m
}

// edit changes the map over a fresh locked read, so concurrent probes keep
// theirs: one takes up to 45 s, and saving the map read before it erased them.
func (c cacheFile[T]) edit(fn func(map[string]T)) {
	_ = os.MkdirAll(config.CacheDir(), 0o755)
	release, err := filelock.Acquire(context.Background(), c.path()+".lock")
	if err != nil {
		return
	}
	defer release()
	m := c.load()
	for k, r := range m {
		if time.Since(r.checkedAt()) > cacheKeep {
			delete(m, k)
		}
	}
	fn(m)
	if data, err := json.Marshal(m); err == nil {
		_ = config.WriteFileAtomic(c.path(), data, 0o600)
	}
}

// cacheKey names the login v runs on rather than v itself; a changed home,
// token (a rename rewrites TokenRef) or env drops the readings. The env goes
// in hashed: it may hold a literal key.
func cacheKey(v *variant.Variant) string {
	parts := append([]string{v.Home, v.TokenRef}, v.Env...)
	if v.Home == "" {
		home := ""
		if name := homeVars[v.CLI]; name != "" {
			// The home the probe's env keeps (an inherited profile's is dropped); no variant, so no keychain call.
			env, _ := launch.Env(os.Environ(), nil, nil)
			home, _ = adapter.EnvValue(env, name)
		}
		parts = append(parts, home)
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return v.CLI + "/" + hex.EncodeToString(sum[:8])
}

// Forget drops what is cached about v's login, after it was replaced.
func Forget(v *variant.Variant) {
	k := cacheKey(v)
	usageFile.edit(func(m map[string]Usage) { delete(m, k) })
	authFile.edit(func(m map[string]Login) { delete(m, k) })
}
