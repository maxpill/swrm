// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"github.com/maxpill/swrm/internal/config"
)

// writeFileAtomic is config.WriteFileAtomic that also creates the parent.
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return config.WriteFileAtomic(path, data, perm)
}

// ErrFileChanged means a vendor file changed between swrm's read and its write.
var ErrFileChanged = errors.New("changed while swrm was working on it")

// beforeVendorWrite is a test seam: a CLI writing between swrm's read and write.
var beforeVendorWrite func(path string)

// writeVendorFile is writeFileAtomic for a file a running CLI may also write:
// it takes the content first read ("" when the file was absent) and refuses to
// replace the file once it holds anything else, looking right before the rename.
func writeVendorFile(path, before string, data []byte, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return config.WriteFileAtomicIf(path, data, perm, func() error {
		if beforeVendorWrite != nil {
			beforeVendorWrite(path)
		}
		cur, err := os.ReadFile(path)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if string(cur) != before {
			return fmt.Errorf("%s %w", path, ErrFileChanged)
		}
		return nil
	})
}

// retryVendor runs a read-modify-write twice at most. A file that changed
// again is left for the next sync.
func retryVendor(run func() error) error {
	err := run()
	if errors.Is(err, ErrFileChanged) {
		err = run()
	}
	if errors.Is(err, ErrFileChanged) {
		return fmt.Errorf("%w; left for the next sync", err)
	}
	return err
}

// backup copies path into backupsDir/<timestamp>/, preserving the basename.
// A dangling symlink is recorded as <name>.symlink holding its target.
// Missing sources are not an error (nothing to back up).
func backup(backupsDir, path string) (string, error) {
	return backupAs(backupsDir, path, filepath.Base(path), false)
}

// backupAs is backup to rel inside the timestamp dir, taking the next free
// <timestamp>-n when that is used. move renames path there instead of copying
// it (copying only across filesystems), for a removal.
func backupAs(backupsDir, path, rel string, move bool) (string, error) {
	st, err := os.Stat(path)
	var linkTarget string
	if os.IsNotExist(err) {
		if linkTarget, err = os.Readlink(path); err != nil {
			return "", nil
		}
	} else if err != nil {
		return "", err
	}
	stamp := filepath.Join(backupsDir, time.Now().Format("20060102-150405"))
	for n := 0; ; n++ {
		dir := stamp
		if n > 0 {
			dir = fmt.Sprintf("%s-%d", stamp, n)
		}
		dst := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return "", err
		}
		if err := os.Chmod(backupsDir, 0o700); err != nil {
			return "", err
		}
		if err := os.Chmod(dir, 0o700); err != nil {
			return "", err
		}
		if move {
			if _, err := os.Lstat(dst); err == nil {
				continue
			}
			if err := moveTree(path, dst); err != nil {
				return "", err
			}
			return dst, nil
		}
		if st == nil {
			dst += ".symlink"
			out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
			if os.IsExist(err) {
				continue
			}
			if err != nil {
				return "", err
			}
			_, err = out.WriteString(linkTarget + "\n")
			if cerr := out.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				return "", err
			}
			return dst, nil
		}
		if st.IsDir() {
			if _, err := os.Lstat(dst); err == nil {
				continue
			}
			if err := copyTree(path, dst, true); err != nil {
				return "", err
			}
			return dst, nil
		}
		src, err := os.Open(path)
		if err != nil {
			return "", err
		}
		out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, st.Mode().Perm()&0o600)
		if os.IsExist(err) {
			_ = src.Close()
			continue
		}
		if err != nil {
			_ = src.Close()
			return "", err
		}
		_, err = io.Copy(out, src)
		_ = src.Close()
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return "", err
		}
		return dst, nil
	}
}

// WriteFileAtomic writes via tmp+fsync+rename in the target directory.
func WriteFileAtomic(path string, data []byte, perm os.FileMode) error {
	return writeFileAtomic(path, data, perm)
}

// Backup copies path into backupsDir/<timestamp>/. "Back up before the first
// touch" is a house rule, so it has exactly one implementation and callers
// outside this package share it rather than growing a second one.
func Backup(backupsDir, path string) (string, error) { return backup(backupsDir, path) }

// moveTree renames src to dst; only across filesystems does it copy (private,
// as a backup) and then remove src.
func moveTree(src, dst string) error {
	err := os.Rename(src, dst)
	if !errors.Is(err, syscall.EXDEV) {
		return err
	}
	if err := copyTree(src, dst, true); err != nil {
		return err
	}
	return os.RemoveAll(src)
}

// copyDir copies a directory tree: dirs, regular files, and the links inside
// it as links.
func copyDir(src, dst string) error { return copyTree(src, dst, false) }

// copyTree is copyDir; private makes dirs 0700 and files 0600. Otherwise an
// executable keeps its exec bit (a skill's scripts must still run). A link
// inside the tree is never followed — lib -> ~/dotfiles/lib would copy all of
// it — and one pointing out of the tree by a relative path is made absolute.
func copyTree(src, dst string, private bool) error {
	if real, err := filepath.EvalSymlinks(src); err == nil {
		src = real // a root that is itself a link would otherwise be walked as one entry
	}
	return filepath.Walk(src, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			if private {
				return os.MkdirAll(target, 0o700)
			}
			return os.MkdirAll(target, 0o755)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			link, err := os.Readlink(p)
			if err != nil {
				return err
			}
			if !filepath.IsAbs(link) && !filepath.IsLocal(filepath.Join(filepath.Dir(rel), link)) {
				link = filepath.Join(filepath.Dir(p), link)
			}
			_ = os.Remove(target)
			return os.Symlink(link, target)
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("%s is not a file, directory or link", p)
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if private {
			return writeFileAtomic(target, data, 0o600)
		}
		return writeFileAtomic(target, data, info.Mode().Perm()&0o755)
	})
}

// decodeJSON reads a vendor file swrm will write back: numbers stay
// json.Number so a large integer it doesn't own survives the round trip. An
// empty file is an empty document.
func decodeJSON(data []byte, v any) error {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(v); err != nil {
		return err
	}
	// A comment after the closing brace would be dropped by the rewrite.
	if _, err := dec.Token(); err != io.EOF {
		return fmt.Errorf("unexpected content after the JSON document")
	}
	if m, ok := v.(*map[string]any); ok && *m == nil {
		*m = map[string]any{}
	}
	return nil
}

// readJSON is the read-only counterpart of decodeJSON: an empty vendor file
// is an empty document, not a parse error.
func readJSON(data []byte, v any) error {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil
	}
	return json.Unmarshal(data, v)
}

// encodeJSON is MarshalIndent without HTML escaping, newline-terminated, so
// "a && b" in a foreign entry is written back as the user wrote it.
func encodeJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// encodeJSONLike is encodeJSON for a vendor document decoded from orig: every
// object keeps orig's key order, and keys orig lacked follow in sorted order.
// Order can be meaning — OpenCode's permission rules are last-match-wins — and
// a Go map would sort it away.
func encodeJSONLike(orig []byte, v any) ([]byte, error) {
	var order *keyOrder
	if len(bytes.TrimSpace(orig)) > 0 {
		var err error
		if order, err = keyOrderOf(orig); err != nil {
			return nil, fmt.Errorf("cannot read the key order, so it is not rewritten: %w", err)
		}
	}
	var compact bytes.Buffer
	if err := writeOrdered(&compact, v, order); err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := json.Indent(&out, compact.Bytes(), "", "  "); err != nil {
		return nil, err
	}
	out.WriteByte('\n')
	return out.Bytes(), nil
}

// keyOrder is the shape of a parsed JSON value: an object's keys in document
// order with their members, or an array's elements.
type keyOrder struct {
	keys  []string
	sub   map[string]*keyOrder
	elems []*keyOrder
}

// keyOrderOf reads data's shape with numbers kept as decodeJSON keeps them: a
// float64 decode fails on 1e400, which decodeJSON accepts.
func keyOrderOf(data []byte) (*keyOrder, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	return readKeyOrder(dec)
}

func readKeyOrder(dec *json.Decoder) (*keyOrder, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch tok {
	case json.Delim('{'):
		o := &keyOrder{sub: map[string]*keyOrder{}}
		for dec.More() {
			kt, err := dec.Token()
			if err != nil {
				return nil, err
			}
			k, _ := kt.(string)
			child, err := readKeyOrder(dec)
			if err != nil {
				return nil, err
			}
			if _, dup := o.sub[k]; !dup {
				o.keys = append(o.keys, k)
			}
			o.sub[k] = child
		}
		_, err := dec.Token()
		return o, err
	case json.Delim('['):
		o := &keyOrder{}
		for dec.More() {
			child, err := readKeyOrder(dec)
			if err != nil {
				return nil, err
			}
			o.elems = append(o.elems, child)
		}
		_, err := dec.Token()
		return o, err
	}
	return nil, nil
}

func writeOrdered(b *bytes.Buffer, v any, order *keyOrder) error {
	switch x := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(x))
		seen := make(map[string]bool, len(x))
		if order != nil {
			for _, k := range order.keys {
				if _, ok := x[k]; ok {
					keys = append(keys, k)
					seen[k] = true
				}
			}
		}
		rest := make([]string, 0, len(x)-len(keys))
		for k := range x {
			if !seen[k] {
				rest = append(rest, k)
			}
		}
		slices.Sort(rest)
		b.WriteByte('{')
		for i, k := range append(keys, rest...) {
			if i > 0 {
				b.WriteByte(',')
			}
			if err := writeScalar(b, k); err != nil {
				return err
			}
			b.WriteByte(':')
			var child *keyOrder
			if order != nil {
				child = order.sub[k]
			}
			if err := writeOrdered(b, x[k], child); err != nil {
				return err
			}
		}
		b.WriteByte('}')
		return nil
	case []any:
		b.WriteByte('[')
		for i, e := range x {
			if i > 0 {
				b.WriteByte(',')
			}
			var child *keyOrder
			if order != nil && i < len(order.elems) {
				child = order.elems[i]
			}
			if err := writeOrdered(b, e, child); err != nil {
				return err
			}
		}
		b.WriteByte(']')
		return nil
	}
	return writeScalar(b, v)
}

func writeScalar(b *bytes.Buffer, v any) error {
	enc := json.NewEncoder(b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return err
	}
	b.Truncate(b.Len() - 1) // Encode's newline
	return nil
}

// orderedObject is a JSON object written in exactly this order, for a writer
// whose entries' position carries meaning.
type orderedObject []orderedField

type orderedField struct {
	Key   string
	Value any
}

func (o orderedObject) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, f := range o {
		if i > 0 {
			b.WriteByte(',')
		}
		if err := writeScalar(&b, f.Key); err != nil {
			return nil, err
		}
		b.WriteByte(':')
		if err := writeOrdered(&b, f.Value, nil); err != nil {
			return nil, err
		}
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}
