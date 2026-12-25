// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package install

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/config"
)

// releasesURL is a var so tests can stand in an httptest.Server.
var releasesURL = "https://api.github.com/repos/maxpill/swrm/releases/latest"

var httpClient = &http.Client{Timeout: 120 * time.Second}

// executable is a var so tests can update a scratch file instead of the
// running test binary.
var executable = os.Executable

type release struct {
	TagName string `json:"tag_name"`
	Assets  []struct {
		Name string `json:"name"`
		// URL is the API asset endpoint, not browser_download_url — the API
		// endpoint serves bytes directly with Accept: octet-stream.
		URL string `json:"url"`
	} `json:"assets"`
}

// githubToken finds credentials: env first, then the gh CLI's stored auth.
// Empty means anonymous, which is fine for a public repo.
var githubToken = sync.OnceValue(func() string {
	for _, name := range []string{"GITHUB_TOKEN", "GH_TOKEN"} {
		if t := os.Getenv(name); t != "" {
			return t
		}
	}
	out, err := exec.Command("gh", "auth", "token").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
})

func authorize(req *http.Request) {
	req.Header.Set("User-Agent", "swrm")
	if t := githubToken(); t != "" {
		req.Header.Set("Authorization", "Bearer "+t)
	}
}

// managedBy names the package manager that owns the binary at path and how it updates swrm.
func managedBy(path string) (manager, update string) {
	has := func(parts ...string) bool {
		return slices.ContainsFunc(parts, func(p string) bool { return strings.Contains(path, p) })
	}
	switch {
	case has("/Cellar/", "/Caskroom/"):
		return "Homebrew", "run `brew upgrade swrm`"
	case config.InNodeModules(path) && has("/pnpm/", "/.pnpm/"):
		return "pnpm", "run `pnpm add -g swrm@latest`"
	case config.InNodeModules(path) && has("/.bun/"):
		return "Bun", "run `bun add -g swrm@latest`"
	case config.InNodeModules(path):
		return "npm", "run `npm install -g swrm@latest`"
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(filepath.Dir(path)), "pyvenv.cfg")); err != nil {
		return "", ""
	}
	switch {
	case has("/uv/tools/"):
		return "uv", "run `uv tool upgrade swrm-cli`"
	case has("/pipx/"):
		return "pipx", "run `pipx upgrade swrm-cli`"
	}
	return "Python", "upgrade swrm-cli in the Python environment it is installed in"
}

// SelfUpdate replaces the running binary with the latest GitHub release,
// verified against the release's SHA256SUMS.
func SelfUpdate(ctx context.Context, currentVersion string) error {
	if os.Getenv("SWRM_OFFLINE") != "" {
		return fmt.Errorf("SWRM_OFFLINE is set — self-update needs the network")
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, releasesURL, nil)
	authorize(req)
	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("release lookup: %s", resp.Status)
	}
	var rel release
	if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil {
		return err
	}
	latest := strings.TrimPrefix(rel.TagName, "v")
	if latest == "" {
		return fmt.Errorf("no releases published yet")
	}
	if !newerVersion(latest, currentVersion) {
		fmt.Printf("already up to date (%s)\n", currentVersion)
		return nil
	}

	self, err := executable()
	if err != nil {
		return err
	}
	// Replace the file the link points at: renaming over the link itself
	// would swap a symlinked install for a stray regular file.
	if self, err = filepath.EvalSymlinks(self); err != nil {
		return err
	}
	if manager, update := managedBy(self); manager != "" {
		return fmt.Errorf("%s is managed by %s — %s", self, manager, update)
	}

	assetName := fmt.Sprintf("swrm_%s_%s_%s.tar.gz", latest, runtime.GOOS, runtime.GOARCH)
	var assetURL, sumsURL string
	for _, a := range rel.Assets {
		switch a.Name {
		case assetName:
			assetURL = a.URL
		case "SHA256SUMS":
			sumsURL = a.URL
		}
	}
	if assetURL == "" || sumsURL == "" {
		return fmt.Errorf("release %s has no asset %s", rel.TagName, assetName)
	}

	archive, err := download(ctx, assetURL)
	if err != nil {
		return err
	}
	sums, err := download(ctx, sumsURL)
	if err != nil {
		return err
	}
	if err := verifySHA256(archive, assetName, string(sums)); err != nil {
		return err
	}
	binData, err := extractBinary(archive, "swrm")
	if err != nil {
		return err
	}

	tmp, err := os.CreateTemp(filepath.Dir(self), ".swrm-update-*")
	if errors.Is(err, fs.ErrPermission) {
		return fmt.Errorf("swrm is installed in %s, which you cannot write to — run `sudo swrm self-update`, "+
			"or reinstall it into a directory you own: curl -fsSL https://raw.githubusercontent.com/maxpill/swrm/main/install.sh | sh "+
			"(SWRM_INSTALL_DIR picks the directory, ~/.local/bin by default)", filepath.Dir(self))
	}
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(binData); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o755); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := checkNewBinary(ctx, tmp.Name(), latest); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), self); err != nil {
		return err
	}
	fmt.Printf("updated %s → %s\n", currentVersion, rel.TagName)
	return nil
}

// checkNewBinary runs the downloaded binary before it replaces the working
// one: it must start and report the release it was published as.
func checkNewBinary(ctx context.Context, path, want string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, path, "--version").Output()
	if err != nil {
		return fmt.Errorf("the downloaded binary does not run: %w", err)
	}
	if adapter.VersionToken(string(out)) != strings.TrimPrefix(want, "v") {
		return fmt.Errorf("the downloaded binary reports %q, not %s", strings.TrimSpace(string(out)), want)
	}
	return nil
}

func download(ctx context.Context, url string) ([]byte, error) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	authorize(req)
	req.Header.Set("Accept", "application/octet-stream")
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: %s", url, resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 200<<20))
}

func verifySHA256(data []byte, name, sums string) error {
	sum := sha256.Sum256(data)
	got := hex.EncodeToString(sum[:])
	for _, line := range strings.Split(sums, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && strings.TrimPrefix(fields[1], "*") == name {
			if fields[0] == got {
				return nil
			}
			return fmt.Errorf("checksum mismatch for %s", name)
		}
	}
	return fmt.Errorf("%s not present in SHA256SUMS", name)
}

func extractBinary(archive []byte, name string) ([]byte, error) {
	gz, err := gzip.NewReader(strings.NewReader(string(archive)))
	if err != nil {
		return nil, err
	}
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		if filepath.Base(hdr.Name) == name && hdr.Typeflag == tar.TypeReg {
			return io.ReadAll(io.LimitReader(tr, 200<<20))
		}
	}
	return nil, fmt.Errorf("binary %q not found in archive", name)
}

// newerVersion reports whether latest is a newer release than current. A
// current that is not a version ("dev") is always older, so it updates.
func newerVersion(latest, current string) bool {
	l, lok := parseVersion(latest)
	c, cok := parseVersion(current)
	if !lok || !cok {
		return true
	}
	for i := range l {
		if l[i] != c[i] {
			return l[i] > c[i]
		}
	}
	return false
}

func parseVersion(v string) ([3]int, bool) {
	var out [3]int
	v = strings.TrimPrefix(v, "v")
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		v = v[:i]
	}
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return out, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return out, false
		}
		out[i] = n
	}
	return out, true
}
