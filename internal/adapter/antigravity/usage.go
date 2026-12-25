// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package antigravity

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ResponseUsage is one model response of a conversation, from its gen_metadata
// row. Output includes the thinking tokens.
type ResponseUsage struct {
	ID                                   string
	Model                                string
	Input, Output, CacheRead, CacheWrite int64
	At                                   time.Time
}

// ReadResponseUsage reads the per-response token usage of one conversation; an
// older database without gen_metadata has none. A response's time is its
// step's, else the newest earlier or the earliest later step's, else created
// (the conversation's, zero when unknown), and only then the file mtime, which
// every checkpoint moves.
func ReadResponseUsage(ctx context.Context, dbPath string, created time.Time) ([]ResponseUsage, error) {
	db, err := openConversation(dbPath)
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()

	var tables int
	if err := db.QueryRowContext(ctx,
		"select count(*) from sqlite_master where type = 'table' and name = 'gen_metadata'").Scan(&tables); err != nil || tables == 0 {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, "select data from gen_metadata order by idx")
	if err != nil {
		return nil, fmt.Errorf("read gen_metadata: %w", err)
	}
	var out []ResponseUsage
	var steps []int
	for rows.Next() {
		var row []byte
		if err := rows.Scan(&row); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if r, step, ok := responseUsage(row); ok {
			out = append(out, r)
			steps = append(steps, step)
		}
	}
	err = rows.Err()
	_ = rows.Close()
	if err != nil || len(out) == 0 {
		return nil, err
	}
	if err := stampTimes(ctx, db, dbPath, created, out, steps); err != nil {
		return nil, err
	}
	return out, nil
}

// stepAt is a step that recorded when it ran.
type stepAt struct {
	idx int
	at  time.Time
}

// timedSteps reads, in index order, the steps matching where that recorded a time.
func timedSteps(ctx context.Context, db *sql.DB, where string, args ...any) ([]stepAt, error) {
	rows, err := db.QueryContext(ctx, "select idx, step_payload from steps "+where+" order by idx", args...)
	if err != nil {
		return nil, fmt.Errorf("read steps: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []stepAt
	for rows.Next() {
		var idx int
		var payload []byte
		if err := rows.Scan(&idx, &payload); err != nil {
			return nil, err
		}
		if t := stepTime(payload); !t.IsZero() {
			out = append(out, stepAt{idx, t})
		}
	}
	return out, rows.Err()
}

// stampTimes times each response from the step it ended on (steps[i]). Only
// those steps are read, and every step only when one of them has no time.
func stampTimes(ctx context.Context, db *sql.DB, dbPath string, created time.Time, out []ResponseUsage, steps []int) error {
	ids, err := json.Marshal(steps)
	if err != nil {
		return err
	}
	exact, err := timedSteps(ctx, db, "where idx in (select value from json_each(?))", string(ids))
	if err != nil {
		return err
	}
	at := make(map[int]time.Time, len(exact))
	for _, s := range exact {
		at[s.idx] = s.at
	}
	var all []stepAt
	var mtime time.Time
	read := false
	for i := range out {
		if t, ok := at[steps[i]]; ok {
			out[i].At = t
			continue
		}
		if !read {
			read = true
			if all, err = timedSteps(ctx, db, ""); err != nil {
				return err
			}
			if st, err := os.Stat(dbPath); err == nil {
				mtime = st.ModTime()
			}
		}
		switch j := sort.Search(len(all), func(j int) bool { return all[j].idx > steps[i] }); {
		case j > 0:
			out[i].At = all[j-1].at
		case j < len(all):
			out[i].At = all[j].at
		case !created.IsZero():
			out[i].At = created
		default:
			out[i].At = mtime
		}
	}
	return nil
}

// responseUsage decodes one gen_metadata row and the index of the step it
// ended on (-1 when unrecorded); a row without the usage message at (1,4) is
// not a billed response.
func responseUsage(row []byte) (ResponseUsage, int, bool) {
	msg, ok := lenField(row, 1)
	if !ok {
		return ResponseUsage{}, 0, false
	}
	usage, ok := lenField(msg, 4)
	if !ok {
		return ResponseUsage{}, 0, false
	}
	var r ResponseUsage
	eachField(usage, func(num, v uint64, b []byte) {
		switch num {
		case 2:
			r.Input = int64(v)
		case 3:
			r.Output = int64(v)
		case 4:
			r.CacheWrite = int64(v)
		case 5:
			r.CacheRead = int64(v)
		case 7:
			r.ID = string(b)
		}
	})
	if r.ID == "" {
		return ResponseUsage{}, 0, false
	}
	if r.Model = modelOf(row); r.Model == "" {
		if m, ok := lenField(msg, 19); ok {
			r.Model = strings.TrimSpace(string(m))
		}
	}
	step := -1
	eachField(msg, func(num, _ uint64, b []byte) {
		if num != 20 {
			return
		}
		var key, val string
		eachField(b, func(n, _ uint64, kv []byte) {
			switch n {
			case 1:
				key = string(kv)
			case 2:
				val = string(kv)
			}
		})
		if key == "last_step_index" {
			if i, err := strconv.Atoi(val); err == nil {
				step = i
			}
		}
	})
	return r, step, true
}

// Conversation is what an agy home's summaries database says about one
// conversation's usage.
type Conversation struct {
	Parent  string    // the conversation that spawned this sub-agent's, "" for a root
	Created time.Time // zero when the summary does not record it
}

// Conversations maps each conversation of an agy home to its parent and
// creation time; nil when the home has no summaries database.
func Conversations(ctx context.Context, home string) (map[string]Conversation, error) {
	sums, err := readSummaries(ctx, home)
	if err != nil {
		return nil, err
	}
	out := make(map[string]Conversation, len(sums))
	for id, s := range sums {
		out[id] = Conversation{Parent: s.parent, Created: s.created}
	}
	return out, nil
}
