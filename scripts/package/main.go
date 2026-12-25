// Command package turns the archives of a release into npm packages and Python wheels.
// Usage: go run ./scripts/package <folder with the archives and SHA256SUMS> <new output folder>
package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/flate"
	"compress/gzip"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"log"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

const (
	repo    = "https://github.com/maxpill/swrm"
	summary = "One terminal app for all your coding agents"
)

var keywords = []string{"cli", "tui", "ai", "coding-agent", "claude-code", "codex", "opencode"}

//go:embed README.md
var readme string

//go:embed npm-launcher.sh
var npmLauncher []byte

// uvx runs the command named like its package.
const pyLauncher = "#!/bin/sh\nexec \"${0%/*}/swrm\" \"$@\"\n"

type platform struct {
	goos, goarch string
	os, cpu      string // as Node names them
	wheel        string // platform tags; Go 1.26 needs macOS 12, and the Linux binary is static
}

var platforms = []platform{
	{"darwin", "arm64", "darwin", "arm64", "macosx_12_0_arm64"},
	{"darwin", "amd64", "darwin", "x64", "macosx_12_0_x86_64"},
	{"linux", "arm64", "linux", "arm64", "manylinux_2_17_aarch64.manylinux2014_aarch64.musllinux_1_1_aarch64"},
	{"linux", "amd64", "linux", "x64", "manylinux_2_17_x86_64.manylinux2014_x86_64.musllinux_1_1_x86_64"},
}

func (p platform) npmName() string { return "@maxpill/swrm-" + p.os + "-" + p.cpu }

type file struct {
	name string
	data []byte
	exec bool
}

func (f file) mode() os.FileMode {
	if f.exec {
		return 0o755
	}
	return 0o644
}

func main() {
	log.SetFlags(0)
	if len(os.Args) != 3 {
		log.Fatal("usage: package <folder with the archives and SHA256SUMS> <new output folder>")
	}
	if err := run(os.Args[1], os.Args[2]); err != nil {
		log.Fatal(err)
	}
}

func run(dist, out string) error {
	sums, version, err := readSums(filepath.Join(dist, "SHA256SUMS"))
	if err != nil {
		return err
	}
	pyVersion, err := pep440(version)
	if err != nil {
		return err
	}
	if err := os.Mkdir(out, 0o755); err != nil {
		return err
	}
	for _, p := range platforms {
		name := fmt.Sprintf("swrm_%s_%s_%s.tar.gz", version, p.goos, p.goarch)
		files, err := readArchive(filepath.Join(dist, name), sums[name])
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		if err := writeFiles(filepath.Join(out, "npm", "swrm-"+p.os+"-"+p.cpu), npmPlatform(p, version, files)); err != nil {
			return err
		}
		if err := writeWheel(filepath.Join(out, "pypi"), pyVersion, p.wheel, files); err != nil {
			return err
		}
		if p == platforms[0] {
			if err := writeFiles(filepath.Join(out, "npm", "swrm"), npmMain(version, files)); err != nil {
				return err
			}
		}
	}
	return nil
}

var archiveName = regexp.MustCompile(`^swrm_(.+)_(darwin|linux)_(arm64|amd64)\.tar\.gz$`)

// readSums returns the checksum of each archive and the one version they all carry.
func readSums(name string) (map[string]string, string, error) {
	data, err := os.ReadFile(name)
	if err != nil {
		return nil, "", err
	}
	sums, version := map[string]string{}, ""
	for line := range strings.Lines(string(data)) {
		f := strings.Fields(line)
		if len(f) != 2 {
			return nil, "", fmt.Errorf("%s: unexpected line %q", name, line)
		}
		m := archiveName.FindStringSubmatch(f[1])
		if m == nil {
			continue
		}
		if version != "" && version != m[1] {
			return nil, "", fmt.Errorf("%s lists versions %s and %s", name, version, m[1])
		}
		sums[f[1]], version = f[0], m[1]
	}
	if version == "" {
		return nil, "", fmt.Errorf("%s lists no swrm archive", name)
	}
	return sums, version, nil
}

// readArchive returns the binary and the licences of a release archive whose checksum is sum.
func readArchive(name, sum string) ([]file, error) {
	data, err := os.ReadFile(name)
	if err != nil {
		return nil, err
	}
	if got := sha256.Sum256(data); hex.EncodeToString(got[:]) != sum {
		return nil, fmt.Errorf("SHA-256 is %x, SHA256SUMS says %q", got, sum)
	}
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	var files []file
	found := map[string]bool{}
	for r := tar.NewReader(gz); ; {
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		if h.Typeflag != tar.TypeReg || h.Name != "swrm" && h.Name != "LICENSE" && !strings.HasPrefix(h.Name, "licenses/") {
			continue
		}
		if !filepath.IsLocal(h.Name) {
			return nil, fmt.Errorf("unsafe path %q", h.Name)
		}
		body, err := io.ReadAll(r)
		if err != nil {
			return nil, err
		}
		found[h.Name] = true
		files = append(files, file{h.Name, body, h.Name == "swrm"})
	}
	if !found["swrm"] || !found["LICENSE"] {
		return nil, errors.New("holds no swrm binary or no LICENSE")
	}
	return files, nil
}

func describe(install, try string) []byte {
	return []byte(strings.NewReplacer("{{install}}", install, "{{try}}", try).Replace(readme))
}

type repository struct {
	Type string `json:"type"`
	URL  string `json:"url"`
}

type manifest struct {
	Name         string            `json:"name"`
	Version      string            `json:"version"`
	Description  string            `json:"description"`
	Keywords     []string          `json:"keywords,omitempty"`
	Homepage     string            `json:"homepage"`
	License      string            `json:"license"`
	Repository   repository        `json:"repository"`
	Bin          map[string]string `json:"bin,omitempty"`
	OS           []string          `json:"os"`
	CPU          []string          `json:"cpu"`
	Dependencies map[string]string `json:"optionalDependencies,omitempty"`
}

func (m manifest) file() file {
	m.Homepage, m.License, m.Repository = repo, "MIT", repository{"git", "git+" + repo + ".git"}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		panic(err)
	}
	return file{name: "package.json", data: append(data, '\n')}
}

func npmPlatform(p platform, version string, files []file) []file {
	out := []file{
		manifest{Name: p.npmName(), Version: version, Description: "The swrm binary for " + p.os + " on " + p.cpu,
			OS: []string{p.os}, CPU: []string{p.cpu}}.file(),
		{name: "README.md", data: []byte("The " + p.os + " " + p.cpu + " binary of [swrm](https://www.npmjs.com/package/swrm). Install `swrm` instead; npm then picks this package by itself.\n")},
	}
	for _, f := range files {
		if f.exec {
			f.name = "bin/" + f.name
		}
		out = append(out, f)
	}
	return out
}

func npmMain(version string, files []file) []file {
	m := manifest{Name: "swrm", Version: version, Description: summary, Keywords: keywords,
		Bin: map[string]string{"swrm": "bin/swrm"}, Dependencies: map[string]string{}}
	for _, p := range platforms {
		m.Dependencies[p.npmName()] = version
		if !slices.Contains(m.OS, p.os) {
			m.OS = append(m.OS, p.os)
		}
		if !slices.Contains(m.CPU, p.cpu) {
			m.CPU = append(m.CPU, p.cpu)
		}
	}
	out := []file{m.file(), {name: "README.md", data: describe("npm install -g swrm", "npx swrm")}, {"bin/swrm", npmLauncher, true}}
	for _, f := range files {
		if f.name == "LICENSE" {
			out = append(out, f)
		}
	}
	return out
}

func writeFiles(dir string, files []file) error {
	for _, f := range files {
		name := filepath.Join(dir, filepath.FromSlash(f.name))
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(name, f.data, f.mode()); err != nil {
			return err
		}
	}
	return nil
}

var semver = regexp.MustCompile(`^(\d+\.\d+\.\d+)(?:-rc\.?(\d+))?$`)

// pep440 spells a release version the way Python does: 0.3.0-rc1 is 0.3.0rc1.
func pep440(version string) (string, error) {
	m := semver.FindStringSubmatch(version)
	if m == nil {
		return "", fmt.Errorf("version %q is neither x.y.z nor x.y.z-rcN", version)
	}
	if m[2] == "" {
		return m[1], nil
	}
	return m[1] + "rc" + m[2], nil
}

func writeWheel(dir, version, tags string, files []file) error {
	base := "swrm_cli-" + version
	info, scripts := base+".dist-info/", base+".data/scripts/"

	var meta, wheel strings.Builder
	fmt.Fprintf(&meta, "Metadata-Version: 2.4\nName: swrm-cli\nVersion: %s\nSummary: %s\nKeywords: %s\nLicense-Expression: MIT\n", version, summary, strings.Join(keywords, ","))
	fmt.Fprint(&wheel, "Wheel-Version: 1.0\nGenerator: swrm-package\nRoot-Is-Purelib: false\n")
	for tag := range strings.SplitSeq(tags, ".") {
		fmt.Fprintf(&wheel, "Tag: py3-none-%s\n", tag)
	}
	contents := []file{{scripts + "swrm-cli", []byte(pyLauncher), true}}
	for _, f := range files {
		if f.exec {
			f.name = scripts + f.name
		} else {
			fmt.Fprintf(&meta, "License-File: %s\n", f.name)
			f.name = info + "licenses/" + f.name
		}
		contents = append(contents, f)
	}
	for _, c := range []string{"Environment :: Console", "Operating System :: MacOS", "Operating System :: POSIX :: Linux", "Topic :: Software Development"} {
		fmt.Fprintf(&meta, "Classifier: %s\n", c)
	}
	links := map[string]string{"Repository": repo, "Issues": repo + "/issues", "Changelog": repo + "/blob/main/CHANGELOG.md"}
	for _, name := range slices.Sorted(maps.Keys(links)) {
		fmt.Fprintf(&meta, "Project-URL: %s, %s\n", name, links[name])
	}
	fmt.Fprintf(&meta, "Requires-Python: >=3.8\nDescription-Content-Type: text/markdown\n\n%s",
		describe("uv tool install swrm-cli    # or: pipx install swrm-cli", "uvx swrm-cli"))
	contents = append(contents, file{name: info + "METADATA", data: []byte(meta.String())}, file{name: info + "WHEEL", data: []byte(wheel.String())})

	var record strings.Builder
	for _, f := range contents {
		sum := sha256.Sum256(f.data)
		fmt.Fprintf(&record, "%s,sha256=%s,%d\n", f.name, base64.RawURLEncoding.EncodeToString(sum[:]), len(f.data))
	}
	fmt.Fprintf(&record, "%sRECORD,,\n", info)
	contents = append(contents, file{name: info + "RECORD", data: []byte(record.String())})

	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for _, f := range contents {
		var packed bytes.Buffer
		c, err := flate.NewWriter(&packed, flate.DefaultCompression)
		if err != nil {
			return err
		}
		if _, err := c.Write(f.data); err != nil {
			return err
		}
		if err := c.Close(); err != nil {
			return err
		}
		h := &zip.FileHeader{
			Name: path.Clean(f.name), Method: zip.Deflate, CreatorVersion: 20, ReaderVersion: 20,
			CRC32: crc32.ChecksumIEEE(f.data), CompressedSize64: uint64(packed.Len()), UncompressedSize64: uint64(len(f.data)),
			ModifiedDate: 1<<5 | 1, //nolint:staticcheck // 1980-01-01; CreateRaw ignores Modified
		}
		h.SetMode(f.mode())
		// CreateHeader would put the sizes in a data descriptor, which PyPI rejects.
		w, err := z.CreateRaw(h)
		if err != nil {
			return err
		}
		if _, err := w.Write(packed.Bytes()); err != nil {
			return err
		}
	}
	if err := z.Close(); err != nil {
		return err
	}
	return writeFiles(dir, []file{{name: base + "-py3-none-" + tags + ".whl", data: buf.Bytes()}})
}
