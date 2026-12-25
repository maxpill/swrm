// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/maxpill/swrm/internal/trash"
)

// runTrash handles `swrm trash list|restore|purge`. Trashed sessions are
// moved, never deleted, so purge is the only destructive verb and it always
// says what it removed.
func runTrash(args []string) error {
	action, err := parseTrashArgs(args)
	if err != nil {
		return err
	}
	switch action.Verb {
	case "restore":
		_, stop := interruptible()
		e, err := trash.Restore(action.CLI, action.ID)
		stop()
		if err != nil {
			return err
		}
		fmt.Printf("restored %s → %s\n", e.Key(), e.OriginalPath)
		return nil
	case "purge":
		return trashPurge(action.Days)
	}
	return trashList()
}

func trashList() error {
	all, err := trash.List()
	if err != nil {
		return err
	}
	if len(all) == 0 {
		fmt.Println("trash is empty")
		return nil
	}
	var total int64
	for _, e := range all {
		total += e.Bytes
		fmt.Printf("%-28s %8s  %s  %s\n",
			e.Key(), humanBytes(e.Bytes), e.TrashedAt.Format("2006-01-02 15:04"), e.Title)
	}
	fmt.Printf("\n%d sessions · %s · `swrm trash restore <cli>/<id>` to undo\n",
		len(all), humanBytes(total))
	return nil
}

func trashPurge(days int) error {
	all, err := trash.List()
	if err != nil {
		return err
	}
	older := time.Duration(days) * 24 * time.Hour
	var doomed []trash.Entry
	var bytes int64
	for _, e := range all {
		if days > 0 && time.Since(e.TrashedAt) < older {
			continue
		}
		doomed = append(doomed, e)
		bytes += e.Bytes
	}
	if len(doomed) == 0 {
		fmt.Printf("nothing to purge (trash holds %d sessions)\n", len(all))
		return nil
	}

	scope := fmt.Sprintf("trashed more than %d days ago", days)
	if days == 0 {
		scope = "everything in the trash"
	}
	fmt.Printf("permanently delete %d sessions (%s), %s?\n", len(doomed), scope, humanBytes(bytes))
	for _, e := range doomed {
		fmt.Printf("  %-28s %8s  %s\n", e.Key(), humanBytes(e.Bytes), e.Title)
	}
	if !confirm("this cannot be undone — proceed? [y/N] ") {
		fmt.Println("cancelled")
		return nil
	}

	ctx, stop := interruptible()
	defer stop()
	removed, err := purgeEntries(ctx, doomed)
	var reclaimed int64
	for _, e := range removed {
		reclaimed += e.Bytes
	}
	if err != nil {
		return fmt.Errorf("purged %d sessions, %s reclaimed, then: %w", len(removed), humanBytes(reclaimed), err)
	}
	fmt.Printf("purged %d sessions, %s reclaimed\n", len(removed), humanBytes(reclaimed))
	return nil
}

// purgeEntries deletes one session at a time and stops between two once ctx
// is cancelled, so an interrupt never leaves a session half-deleted.
func purgeEntries(ctx context.Context, doomed []trash.Entry) ([]trash.Entry, error) {
	var removed []trash.Entry
	for _, e := range doomed {
		if ctx.Err() != nil {
			return removed, errors.New("interrupted")
		}
		r, err := trash.Purge([]trash.Entry{e})
		removed = append(removed, r...)
		if err != nil {
			return removed, err
		}
	}
	return removed, nil
}

func humanBytes(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1fGB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1fMB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.0fKB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%dB", n)
}
