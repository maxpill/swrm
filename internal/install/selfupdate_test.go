// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package install

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// tarGz builds a release archive holding one file, the way release.yml does.
func tarGz(t *testing.T, name string, content []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(content)), Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// fakeRelease wires a fake GitHub releases API plus its asset downloads.
// sums == "" means the SHA256SUMS asset is omitted entirely.
type fakeRelease struct {
	tag     string
	archive []byte
	sums    string
}

func (f fakeRelease) assetName(version string) string {
	return fmt.Sprintf("swrm_%s_%s_%s.tar.gz", version, runtime.GOOS, runtime.GOARCH)
}

// serve stands the fake release up and points the package at it for the
// duration of the test. It returns the number of asset downloads made, for
// asserting that no bytes move when none should.
func (f fakeRelease) serve(t *testing.T) *int {
	t.Helper()
	downloads := 0
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	name := f.assetName(strings.TrimPrefix(f.tag, "v"))
	assets := ""
	if f.archive != nil {
		assets = fmt.Sprintf(`{"name":%q,"url":%q}`, name, srv.URL+"/asset")
	}
	if f.sums != "" {
		if assets != "" {
			assets += ","
		}
		assets += fmt.Sprintf(`{"name":"SHA256SUMS","url":%q}`, srv.URL+"/sums")
	}
	mux.HandleFunc("/latest", func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, `{"tag_name":%q,"assets":[%s]}`, f.tag, assets)
	})
	mux.HandleFunc("/asset", func(w http.ResponseWriter, r *http.Request) {
		downloads++
		_, _ = w.Write(f.archive)
	})
	mux.HandleFunc("/sums", func(w http.ResponseWriter, r *http.Request) {
		downloads++
		_, _ = w.Write([]byte(f.sums))
	})

	oldURL := releasesURL
	releasesURL = srv.URL + "/latest"
	t.Cleanup(func() { releasesURL = oldURL })
	t.Setenv("SWRM_OFFLINE", "") // the fake release is local, not the network
	return &downloads
}

func TestSelfUpdateRefusesOffline(t *testing.T) {
	t.Setenv("SWRM_OFFLINE", "1")
	err := SelfUpdate(context.Background(), "v0.1.0")
	if err == nil || !strings.Contains(err.Error(), "SWRM_OFFLINE") {
		t.Fatalf("err = %v, want the offline refusal", err)
	}
}

// scratchBinary redirects the "replace the running binary" step at a scratch
// file so tests never touch the real test executable.
func scratchBinary(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "swrm")
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
	old := executable
	executable = func() (string, error) { return path, nil }
	t.Cleanup(func() { executable = old })
	return path
}

func TestSelfUpdateReplacesTheBinary(t *testing.T) {
	newBin := []byte("#!/bin/sh\necho swrm 0.2.0\n")
	rel := fakeRelease{tag: "v0.2.0"}
	rel.archive = tarGz(t, "swrm", newBin)
	rel.sums = sha256Hex(rel.archive) + "  " + rel.assetName("0.2.0") + "\n"
	rel.serve(t)
	target := scratchBinary(t, "old binary")

	if err := SelfUpdate(context.Background(), "v0.1.0"); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, newBin) {
		t.Errorf("binary = %q, want the released one", got)
	}
	info, _ := os.Stat(target)
	if info.Mode().Perm()&0o111 == 0 {
		t.Errorf("replaced binary is not executable: %v", info.Mode())
	}
}

func TestSelfUpdateRefusesBrewOwnedBinary(t *testing.T) {
	rel := fakeRelease{tag: "v0.2.0"}
	rel.archive = tarGz(t, "swrm", []byte("new"))
	rel.sums = sha256Hex(rel.archive) + "  " + rel.assetName("0.2.0") + "\n"
	downloads := rel.serve(t)
	for _, dir := range []string{"Cellar", "Caskroom"} {
		path := filepath.Join(t.TempDir(), dir, "swrm", "0.1.0", "swrm")
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("old"), 0o755); err != nil {
			t.Fatal(err)
		}
		old := executable
		executable = func() (string, error) { return path, nil }
		err := SelfUpdate(context.Background(), "v0.1.0")
		executable = old
		if err == nil || !strings.Contains(err.Error(), "brew upgrade swrm") {
			t.Fatalf("%s: err = %v, want the brew refusal", dir, err)
		}
		if got, _ := os.ReadFile(path); string(got) != "old" {
			t.Errorf("%s: brew-owned binary was replaced", dir)
		}
	}
	if *downloads != 0 {
		t.Errorf("downloads = %d, want 0", *downloads)
	}
}

func TestSelfUpdateNamesTheManagerThatOwnsTheBinary(t *testing.T) {
	rel := fakeRelease{tag: "v0.2.0"}
	rel.archive = tarGz(t, "swrm", []byte("new"))
	rel.sums = sha256Hex(rel.archive) + "  " + rel.assetName("0.2.0") + "\n"
	downloads := rel.serve(t)
	old := executable
	t.Cleanup(func() { executable = old })
	for _, c := range []struct{ path, want string }{
		{"lib/node_modules/swrm/node_modules/@maxpill/swrm-linux-x64/bin/swrm", "npm install -g swrm@latest"},
		{"pnpm/global/5/.pnpm/swrm/node_modules/@maxpill/swrm-linux-x64/bin/swrm", "pnpm add -g swrm@latest"},
		{".bun/install/global/node_modules/@maxpill/swrm-linux-x64/bin/swrm", "bun add -g swrm@latest"},
		{"uv/tools/swrm-cli/bin/swrm", "uv tool upgrade swrm-cli"},
		{"pipx/venvs/swrm-cli/bin/swrm", "pipx upgrade swrm-cli"},
		{"project/.venv/bin/swrm", "swrm-cli in the Python environment"},
	} {
		path := filepath.Join(t.TempDir(), filepath.FromSlash(c.path))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(c.path, "node_modules") {
			if err := os.WriteFile(filepath.Join(filepath.Dir(path), "..", "pyvenv.cfg"), nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(path, []byte("old"), 0o755); err != nil {
			t.Fatal(err)
		}
		executable = func() (string, error) { return path, nil }
		if err := SelfUpdate(context.Background(), "v0.1.0"); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want %q", c.path, err, c.want)
		}
		if got, _ := os.ReadFile(path); string(got) != "old" {
			t.Errorf("%s: a managed binary was replaced", c.path)
		}
	}
	if *downloads != 0 {
		t.Errorf("downloads = %d, want 0", *downloads)
	}
}

// Version strings compare with or without the v prefix — a release tagged
// v0.1.0 must not "update" a binary reporting 0.1.0.
func TestSelfUpdateAlreadyCurrentDownloadsNothing(t *testing.T) {
	rel := fakeRelease{tag: "v0.1.0", archive: []byte("x"), sums: "irrelevant"}
	downloads := rel.serve(t)
	target := scratchBinary(t, "current binary")

	for _, current := range []string{"v0.1.0", "0.1.0"} {
		if err := SelfUpdate(context.Background(), current); err != nil {
			t.Fatalf("current=%s: %v", current, err)
		}
	}
	if *downloads != 0 {
		t.Errorf("%d asset downloads for an up-to-date binary, want 0", *downloads)
	}
	if got, _ := os.ReadFile(target); string(got) != "current binary" {
		t.Errorf("binary was touched: %q", got)
	}
}

func TestNewerVersion(t *testing.T) {
	cases := []struct {
		latest, current string
		want            bool
	}{
		{"0.2.0", "0.1.0", true},
		{"0.2.0", "v0.2.0", false},
		{"0.2.0", "0.3.0", false},
		{"0.10.0", "0.9.0", true},
		{"0.2.0", "dev", true},
		{"0.2.0", "0.3.0-dirty", false},
	}
	for _, c := range cases {
		if got := newerVersion(c.latest, c.current); got != c.want {
			t.Errorf("newerVersion(%q, %q) = %v, want %v", c.latest, c.current, got, c.want)
		}
	}
}

// A tampered or corrupt archive must never reach the disk swap.
func TestSelfUpdateRefusesChecksumMismatch(t *testing.T) {
	rel := fakeRelease{tag: "v0.2.0"}
	rel.archive = tarGz(t, "swrm", []byte("evil"))
	rel.sums = strings.Repeat("0", 64) + "  " + rel.assetName("0.2.0") + "\n"
	rel.serve(t)
	target := scratchBinary(t, "old binary")

	err := SelfUpdate(context.Background(), "v0.1.0")
	if err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("err = %v, want checksum mismatch", err)
	}
	if got, _ := os.ReadFile(target); string(got) != "old binary" {
		t.Errorf("binary replaced despite bad checksum: %q", got)
	}
}

func TestSelfUpdateMissingPlatformAsset(t *testing.T) {
	rel := fakeRelease{tag: "v0.2.0", sums: "cafe  SHA256SUMS-only\n"}
	rel.serve(t)
	scratchBinary(t, "old binary")

	err := SelfUpdate(context.Background(), "v0.1.0")
	if err == nil || !strings.Contains(err.Error(), "has no asset") {
		t.Fatalf("err = %v, want missing-asset error naming the platform tarball", err)
	}
}

func TestSelfUpdateNoReleasesYet(t *testing.T) {
	rel := fakeRelease{tag: ""}
	rel.serve(t)
	err := SelfUpdate(context.Background(), "dev")
	if err == nil || !strings.Contains(err.Error(), "no releases published yet") {
		t.Fatalf("err = %v, want the no-releases message", err)
	}
}

func TestSelfUpdateLookupFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "nope", http.StatusForbidden)
	}))
	t.Cleanup(srv.Close)
	oldURL := releasesURL
	releasesURL = srv.URL
	t.Cleanup(func() { releasesURL = oldURL })
	t.Setenv("SWRM_OFFLINE", "")

	err := SelfUpdate(context.Background(), "v0.1.0")
	if err == nil || !strings.Contains(err.Error(), "release lookup") {
		t.Fatalf("err = %v, want a release lookup error", err)
	}
}

func TestVerifySHA256(t *testing.T) {
	data := []byte("payload")
	good := sha256Hex(data)
	for _, tc := range []struct {
		name    string
		sums    string
		wantErr string
	}{
		{"match", good + "  swrm.tar.gz\n", ""},
		{"star prefix", good + " *swrm.tar.gz\n", ""}, // sha256sum --binary format
		{"other lines ignored", "beef  other.tar.gz\n" + good + "  swrm.tar.gz\n", ""},
		{"mismatch", strings.Repeat("0", 64) + "  swrm.tar.gz\n", "checksum mismatch"},
		{"absent", "beef  other.tar.gz\n", "not present"},
		{"empty", "", "not present"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := verifySHA256(data, "swrm.tar.gz", tc.sums)
			if tc.wantErr == "" && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
				t.Fatalf("err = %v, want %q", err, tc.wantErr)
			}
		})
	}
}

func TestExtractBinary(t *testing.T) {
	archive := tarGz(t, "dist/swrm", []byte("the binary"))
	got, err := extractBinary(archive, "swrm")
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "the binary" {
		t.Errorf("extracted %q", got)
	}
	if _, err := extractBinary(archive, "other"); err == nil {
		t.Error("missing entry should error")
	}
	if _, err := extractBinary([]byte("not gzip"), "swrm"); err == nil {
		t.Error("garbage archive should error")
	}
}

func TestSelfUpdateIgnoresLeftoverTempFile(t *testing.T) {
	newBin := []byte("#!/bin/sh\necho swrm 0.2.0\n")
	rel := fakeRelease{tag: "v0.2.0"}
	rel.archive = tarGz(t, "swrm", newBin)
	rel.sums = sha256Hex(rel.archive) + "  " + rel.assetName("0.2.0") + "\n"
	rel.serve(t)
	target := scratchBinary(t, "old binary")
	leftover := filepath.Join(filepath.Dir(target), ".swrm-update")
	if err := os.WriteFile(leftover, []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SelfUpdate(context.Background(), "v0.1.0"); err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(target)
	if info.Mode().Perm() != 0o755 {
		t.Errorf("replaced binary mode = %v, want 0755", info.Mode().Perm())
	}
}

func TestSelfUpdateKeepsTheOldBinaryWhenTheNewOneIsBad(t *testing.T) {
	for name, script := range map[string]string{
		"does not run":   "not a program",
		"wrong version":  "#!/bin/sh\necho swrm 0.9.9\n",
		"contains it":    "#!/bin/sh\necho swrm 10.2.0\n",
		"exits non-zero": "#!/bin/sh\nexit 3\n",
	} {
		rel := fakeRelease{tag: "v0.2.0"}
		rel.archive = tarGz(t, "swrm", []byte(script))
		rel.sums = sha256Hex(rel.archive) + "  " + rel.assetName("0.2.0") + "\n"
		rel.serve(t)
		target := scratchBinary(t, "old binary")
		if err := SelfUpdate(context.Background(), "v0.1.0"); err == nil {
			t.Errorf("%s: update succeeded", name)
		}
		if got, _ := os.ReadFile(target); string(got) != "old binary" {
			t.Errorf("%s: the working binary was replaced: %q", name, got)
		}
		if left, _ := filepath.Glob(filepath.Join(filepath.Dir(target), ".swrm-update-*")); len(left) != 0 {
			t.Errorf("%s: temp file left behind: %v", name, left)
		}
	}
}

func TestCheckNewBinaryAcceptsAVPrefixedVersion(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "swrm")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho swrm v0.2.0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := checkNewBinary(context.Background(), bin, "0.2.0"); err != nil {
		t.Fatal(err)
	}
}

// Self-update into a directory swrm cannot write must say where and how to fix it.
func TestSelfUpdateIntoAReadOnlyDirSaysWhereAndHow(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes anywhere")
	}
	rel := fakeRelease{tag: "v0.2.0"}
	rel.archive = tarGz(t, "swrm", []byte("#!/bin/sh\necho swrm 0.2.0\n"))
	rel.sums = sha256Hex(rel.archive) + "  " + rel.assetName("0.2.0") + "\n"
	rel.serve(t)
	target := scratchBinary(t, "old binary")
	dir := filepath.Dir(target)
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })

	err := SelfUpdate(context.Background(), "v0.1.0")
	if err == nil {
		t.Fatal("self-update into a read-only dir succeeded")
	}
	for _, want := range []string{dir, "sudo", "install.sh"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error does not mention %q: %v", want, err)
		}
	}
}

func TestSelfUpdateReplacesSymlinkTargetNotTheLink(t *testing.T) {
	newBin := []byte("#!/bin/sh\necho swrm 0.2.0\n")
	rel := fakeRelease{tag: "v0.2.0"}
	rel.archive = tarGz(t, "swrm", newBin)
	rel.sums = sha256Hex(rel.archive) + "  " + rel.assetName("0.2.0") + "\n"
	rel.serve(t)
	real := scratchBinary(t, "old binary")
	link := filepath.Join(t.TempDir(), "swrm-link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	executable = func() (string, error) { return link, nil }

	if err := SelfUpdate(context.Background(), "v0.1.0"); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the symlink was replaced by a regular file: %v, %v", fi, err)
	}
	got, _ := os.ReadFile(real)
	if !bytes.Equal(got, newBin) {
		t.Errorf("target = %q, want the released binary", got)
	}
}
