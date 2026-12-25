// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package codex

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/maxpill/swrm/internal/adapter"
	_ "modernc.org/sqlite"
)

// stateDB is Codex's thread metadata database (0.13x+): one row per thread,
// including the names Codex Desktop gives threads.
const stateDB = "state_5.sqlite"

// openDB opens a Codex database read-only. An immutable connection takes no
// lock and needs no -shm, but ignores the WAL, so it is used only while the
// -wal holds nothing; a probe that fails on it falls back to a plain open.
func openDB(path, probe string) (*sql.DB, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	if st, err := os.Stat(path + "-wal"); err != nil || st.Size() == 0 {
		if db, err := dialDB(path, "&immutable=1"); err == nil {
			if _, err := db.Exec(probe); err == nil {
				return db, nil
			}
			_ = db.Close()
		}
	}
	db, err := dialDB(path, "")
	if err != nil {
		return nil, err
	}
	if _, err := db.Exec(probe); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

var dialDB = func(path, extra string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", "file:"+url.PathEscape(path)+"?_pragma=query_only(1)&_pragma=busy_timeout(5000)&mode=ro"+extra)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

// storedName is a thread name Codex recorded, "" for its import placeholder.
func storedName(raw string) string {
	if strings.EqualFold(strings.TrimSpace(raw), "Imported session") {
		return ""
	}
	return adapter.ExplicitTitle(raw)
}

// stateDBs opens each home's state database at most once per scan; nil with no
// error when a home has none.
type stateDBs map[string]*stateConn

type stateConn struct {
	db  *sql.DB
	err error
}

func (s stateDBs) get(home string) (*sql.DB, error) {
	if c, ok := s[home]; ok {
		return c.db, c.err
	}
	c := &stateConn{}
	path := filepath.Join(home, stateDB)
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		c.db, c.err = openDB(path, "select id from threads limit 0")
	}
	s[home] = c
	return c.db, c.err
}

func (s stateDBs) close() {
	for _, c := range s {
		if c.db != nil {
			_ = c.db.Close()
		}
	}
}

// stateNames reads the thread names in a home's state database. A missing or
// older database (no name column) has none.
func stateNames(ctx context.Context, db *sql.DB, names map[string]string) {
	if db == nil {
		return
	}
	if _, err := db.ExecContext(ctx, "select id, name from threads limit 0"); err != nil {
		return
	}
	rows, err := db.QueryContext(ctx, "select id, name from threads where name is not null and name <> ''")
	if err != nil {
		return
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id, name string
		if rows.Scan(&id, &name) != nil {
			return
		}
		if t := storedName(name); t != "" {
			names[id] = t
		}
	}
}
