// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package adapter

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"os"
)

// EachLine streams a JSONL transcript. Lines can be many MB (pasted images,
// tool output), so this never uses a bounded bufio.Scanner, which stops at the
// first long line and loses everything after it.
func EachLine(ctx context.Context, path string, fn func(n int, line []byte)) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()

	r := bufio.NewReaderSize(f, 256*1024)
	for n := 0; ; n++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		line, err := r.ReadBytes('\n')
		if len(line) > 0 {
			fn(n, bytes.TrimRight(line, "\r\n"))
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}
