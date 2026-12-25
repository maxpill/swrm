// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package gh

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeGH installs a gh shell script that prints stdout/stderr and exits with code.
func fakeGH(t *testing.T, stdout, stderr string, code int) {
	t.Helper()
	dir := t.TempDir()
	script := "#!/bin/sh\nprintf '%s' \"$GH_OUT\"\nprintf '%s' \"$GH_ERR\" >&2\nexit $GH_CODE\n"
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GH_OUT", stdout)
	t.Setenv("GH_ERR", stderr)
	t.Setenv("GH_CODE", map[bool]string{true: "0", false: "1"}[code == 0])
}

func TestContentsGetNotFound(t *testing.T) {
	for _, stderr := range []string{"gh: Not Found (HTTP 404)", "gh: HTTP 404: Not Found"} {
		fakeGH(t, "", stderr, 1)
		_, ok, err := ContentsGet(context.Background(), "o/r", "a.json")
		if err != nil || ok {
			t.Errorf("%q: ok=%v err=%v, want absent without error", stderr, ok, err)
		}
	}
}

func TestContentsGetPathWith404IsNotNotFound(t *testing.T) {
	fakeGH(t, "", "gh: Forbidden (HTTP 403)", 1)
	_, ok, err := ContentsGet(context.Background(), "o/r404", "Not Found/404.json")
	if err == nil || ok {
		t.Fatalf("ok=%v err=%v, want a real error", ok, err)
	}
}

func TestContentsGetSha(t *testing.T) {
	fakeGH(t, "abc123\n", "", 0)
	sha, ok, err := ContentsGet(context.Background(), "o/r", "a.json")
	if err != nil || !ok || sha != "abc123" {
		t.Fatalf("sha=%q ok=%v err=%v", sha, ok, err)
	}
}

func TestGistFetchIsByteExact(t *testing.T) {
	fakeGH(t, "  {\"a\":1}\n\n", "", 0)
	got, err := GistFetch(context.Background(), "https://gist.github.com/u/abc")
	if err != nil {
		t.Fatal(err)
	}
	// the fake prints the same text for --files and --raw; only the raw call is compared
	if string(got) != "  {\"a\":1}\n\n" {
		t.Errorf("got %q, want bytes untouched", got)
	}
}

func TestGistID(t *testing.T) {
	if got := GistID("https://gist.github.com/u/abc/"); got != "abc" {
		t.Errorf("got %q", got)
	}
	if got := GistID("abc"); got != "abc" {
		t.Errorf("got %q", got)
	}
	for _, in := range []string{
		"https://gist.github.com/u/abc#file-swrm-json",
		"https://gist.github.com/u/abc?permalink_comment_id=1",
		"https://gist.githubusercontent.com/u/abc/raw/0123/swrm.json",
		"https://gist.github.com/abc",
	} {
		if got := GistID(in); got != "abc" {
			t.Errorf("GistID(%q) = %q", in, got)
		}
	}
}

func TestGistCreateURL(t *testing.T) {
	fakeGH(t, "Creating gist...\nhttps://gist.github.com/u/abc\n", "", 0)
	u, err := GistCreate(context.Background(), []byte("x"), false, "", "f.json")
	if err != nil || u != "https://gist.github.com/u/abc" {
		t.Fatalf("u=%q err=%v", u, err)
	}
}

func TestContentsEndpointEscapesSegments(t *testing.T) {
	got := contentsEndpoint("o w/r?x", "/dir one/a#b%.json")
	want := "/repos/o%20w/r%3Fx/contents/dir%20one/a%23b%25.json"
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestGistViewPutsTheIDAfterDoubleDash(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "argv")
	script := "#!/bin/sh\necho \"$*\" >> " + log + "\necho f.json\n"
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	if _, err := GistFetch(context.Background(), "-evil"); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(log)
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 2 {
		t.Fatalf("argv log = %q", data)
	}
	for _, l := range lines {
		if !strings.HasSuffix(l, " -- -evil") {
			t.Errorf("id not guarded by --: %q", l)
		}
	}
}
