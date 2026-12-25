package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const testBinary = "#!/bin/sh\necho \"swrm $*\"\n"

func release(t *testing.T, version string) string {
	t.Helper()
	dist := t.TempDir()
	var sums strings.Builder
	for _, p := range platforms {
		var buf bytes.Buffer
		gz := gzip.NewWriter(&buf)
		w := tar.NewWriter(gz)
		for _, f := range []file{{"LICENSE", []byte("MIT"), false}, {"README.md", []byte("skip me"), false}, {"licenses/a/LICENSE", []byte("BSD"), false}, {"swrm", []byte(testBinary), true}} {
			if err := w.WriteHeader(&tar.Header{Name: f.name, Mode: int64(f.mode()), Size: int64(len(f.data)), Typeflag: tar.TypeReg}); err != nil {
				t.Fatal(err)
			}
			if _, err := w.Write(f.data); err != nil {
				t.Fatal(err)
			}
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		if err := gz.Close(); err != nil {
			t.Fatal(err)
		}
		name := fmt.Sprintf("swrm_%s_%s_%s.tar.gz", version, p.goos, p.goarch)
		if err := os.WriteFile(filepath.Join(dist, name), buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&sums, "%x  %s\n", sha256.Sum256(buf.Bytes()), name)
	}
	if err := os.WriteFile(filepath.Join(dist, "SHA256SUMS"), []byte(sums.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	return dist
}

func TestNpmPackages(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out")
	if err := run(release(t, "0.3.0-rc1"), out); err != nil {
		t.Fatal(err)
	}
	read := func(dir string) manifest {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(out, "npm", dir, "package.json"))
		if err != nil {
			t.Fatal(err)
		}
		var m manifest
		if err := json.Unmarshal(data, &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	top := read("swrm")
	if len(top.Dependencies) != len(platforms) || top.Version != "0.3.0-rc1" {
		t.Errorf("swrm = %+v", top)
	}
	for _, p := range platforms {
		m := read(strings.TrimPrefix(p.npmName(), "@maxpill/"))
		if m.Name != p.npmName() || top.Dependencies[m.Name] != m.Version || m.OS[0] != p.os || m.CPU[0] != p.cpu || m.Bin != nil {
			t.Errorf("%s = %+v", p.npmName(), m)
		}
	}

	// The layouts of npm install -g, of npx and bun, and of pnpm, each started through a link.
	for name, platformDir := range map[string]string{
		"nested":  "lib/swrm/node_modules/@maxpill/swrm-linux-x64",
		"hoisted": "lib/@maxpill/swrm-linux-x64",
	} {
		root := t.TempDir()
		for from, to := range map[string]string{"swrm": "lib/swrm", "swrm-linux-x64": platformDir} {
			if err := os.CopyFS(filepath.Join(root, to), os.DirFS(filepath.Join(out, "npm", from))); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Mkdir(filepath.Join(root, "bin"), 0o755); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(root, "bin", "swrm")
		if err := os.Symlink("../lib/swrm/bin/swrm", link); err != nil {
			t.Fatal(err)
		}
		if got, err := exec.Command(link, "a b", "c").CombinedOutput(); err != nil || string(got) != "swrm a b c\n" {
			t.Errorf("%s: %q, %v", name, got, err)
		}
		if err := os.RemoveAll(filepath.Join(root, filepath.FromSlash(platformDir))); err != nil {
			t.Fatal(err)
		}
		if got, err := exec.Command(link).CombinedOutput(); err == nil || !strings.Contains(string(got), "optional dependencies") {
			t.Errorf("%s without its binary: %q, %v", name, got, err)
		}
	}
}

func TestWheels(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out")
	if err := run(release(t, "0.3.0-rc1"), out); err != nil {
		t.Fatal(err)
	}
	wheels, _ := filepath.Glob(filepath.Join(out, "pypi", "swrm_cli-0.3.0rc1-py3-none-*.whl"))
	if len(wheels) != len(platforms) {
		t.Fatalf("wheels = %v", wheels)
	}
	for _, name := range wheels {
		z, err := zip.OpenReader(name)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = z.Close() }()
		contents, record := map[string][]byte{}, ""
		for _, f := range z.File {
			r, err := f.Open()
			if err != nil {
				t.Fatal(err)
			}
			data, err := io.ReadAll(r)
			if err != nil {
				t.Fatal(err)
			}
			contents[f.Name] = data
			if f.Flags&0x8 != 0 {
				t.Errorf("%s has a data descriptor, which PyPI rejects", f.Name)
			}
			if strings.HasSuffix(f.Name, "/RECORD") {
				record = string(data)
			}
			if script := strings.Contains(f.Name, ".data/scripts/"); script != (f.Mode()&0o111 != 0) {
				t.Errorf("%s has mode %v", f.Name, f.Mode())
			}
		}
		if string(contents["swrm_cli-0.3.0rc1.data/scripts/swrm"]) != testBinary {
			t.Errorf("%s holds another binary", name)
		}
		for path, data := range contents {
			sum := sha256.Sum256(data)
			line := fmt.Sprintf("%s,sha256=%s,%d\n", path, base64.RawURLEncoding.EncodeToString(sum[:]), len(data))
			if strings.HasSuffix(path, "/RECORD") {
				line = path + ",,\n"
			}
			if !strings.Contains(record, line) {
				t.Errorf("RECORD lacks %q", line)
			}
		}
	}
}

func TestPackagingRefuses(t *testing.T) {
	dist := release(t, "0.3.0")
	bad := filepath.Join(dist, "swrm_0.3.0_linux_amd64.tar.gz")
	if err := os.WriteFile(bad, []byte("changed"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := run(dist, filepath.Join(t.TempDir(), "out")); err == nil || !strings.Contains(err.Error(), "SHA256SUMS") {
		t.Errorf("a changed archive was packaged: %v", err)
	}
	if err := run(release(t, "0.3.0-SNAPSHOT-abc"), filepath.Join(t.TempDir(), "out")); err == nil {
		t.Error("a version PyPI cannot hold was packaged")
	}
}
