// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

// Package gh shells out to the GitHub CLI. swrm never installs it and never
// depends on it at build time — it is an optional external tool.
//
// Every payload travels on stdin, never in argv: a config bundle can be large
// and can hold real credentials, and argv is visible to every process on the
// machine.
package gh

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os/exec"
	"regexp"
	"strings"
)

// Binary is the tool this package drives.
const Binary = "gh"

// LookPath reports where gh is, with a message that says what to do when it
// isn't there. Callers check this before doing expensive work.
func LookPath() (string, error) {
	p, err := exec.LookPath(Binary)
	if err != nil {
		return "", fmt.Errorf(
			"gh not found on PATH — install it (https://cli.github.com) or drop --gist/--repo")
	}
	return p, nil
}

type runError struct {
	err    error
	args   []string
	stderr string
}

func (e *runError) Error() string {
	return fmt.Sprintf("gh %s: %v\n%s", strings.Join(e.args, " "), e.err, e.stderr)
}

func (e *runError) Unwrap() error { return e.err }

// run executes gh with stdin as the request body and returns stdout verbatim.
func run(ctx context.Context, stdin []byte, args ...string) (string, error) {
	if _, err := LookPath(); err != nil {
		return "", err
	}
	cmd := exec.CommandContext(ctx, Binary, args...)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	if err := cmd.Run(); err != nil {
		return out.String(), &runError{err: err, args: args, stderr: strings.TrimSpace(errb.String())}
	}
	return out.String(), nil
}

// GistCreate uploads body as a single-file gist and returns its URL. Gists are
// secret unless public is set — and a secret gist is unlisted, not private.
func GistCreate(ctx context.Context, body []byte, public bool, desc, filename string) (string, error) {
	args := []string{"gist", "create", "-", "-f", filename}
	if desc != "" {
		args = append(args, "-d", desc)
	}
	if public {
		args = append(args, "--public")
	}
	out, err := run(ctx, body, args...)
	if err != nil {
		return "", err
	}
	// gh prints the URL last; anything before it is progress chatter.
	out = strings.TrimSpace(out)
	lines := strings.Split(out, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if l := strings.TrimSpace(lines[i]); strings.HasPrefix(l, "http") {
			return l, nil
		}
	}
	return "", fmt.Errorf("gh gist create printed no URL:\n%s", out)
}

// GistFetch returns the content of a gist's first file, accepting a full URL
// or a bare id.
//
// The filename is looked up first because `gist view --raw` alone prepends the
// gist's description to the output — verified against gh 2.96.0, and the exact
// reason a bundle fetched that way fails to parse. Naming the file is what
// makes the output byte-exact.
func GistFetch(ctx context.Context, idOrURL string) ([]byte, error) {
	id := GistID(idOrURL)
	listed, err := run(ctx, nil, "gist", "view", "--files", "--", id)
	if err != nil {
		return nil, err
	}
	listed = strings.TrimSpace(listed)
	name := ""
	for _, line := range strings.Split(listed, "\n") {
		if l := strings.TrimSpace(line); l != "" {
			name = l
			break
		}
	}
	if name == "" {
		return nil, fmt.Errorf("gist %s has no files", id)
	}
	out, err := run(ctx, nil, "gist", "view", "--filename", name, "--raw", "--", id)
	if err != nil {
		return nil, err
	}
	return []byte(out), nil
}

// GistID extracts the id from a gist URL, or returns the argument unchanged.
// A URL is <host>/<user>/<id>, optionally followed by /raw/…, a #file-…
// anchor or a query, as gist pages and raw links are copied.
func GistID(idOrURL string) string {
	s, _, _ := strings.Cut(idOrURL, "#")
	s, _, _ = strings.Cut(s, "?")
	s = strings.Trim(s, "/")
	if _, rest, ok := strings.Cut(s, "://"); ok {
		parts := strings.Split(rest, "/")[1:] // drop the host
		switch {
		case len(parts) >= 2:
			return parts[1]
		case len(parts) == 1:
			return parts[0]
		}
	}
	if i := strings.LastIndex(s, "/"); i >= 0 {
		s = s[i+1:]
	}
	return s
}

// notFound matches gh's HTTP 404 line, "gh: Not Found (HTTP 404)" or "gh: HTTP 404: Not Found".
var notFound = regexp.MustCompile(`HTTP 404`)

// ContentsGet returns the blob SHA of a file in a repo. A 404 means the file
// isn't there yet and is reported as exists=false; any other failure is a real
// error, so a permissions problem is never mistaken for "create it".
func ContentsGet(ctx context.Context, repo, path string) (string, bool, error) {
	out, err := run(ctx, nil, "api", contentsEndpoint(repo, path), "--jq", ".sha")
	if err != nil {
		var re *runError
		if errors.As(err, &re) && notFound.MatchString(re.stderr) {
			return "", false, nil
		}
		return "", false, err
	}
	sha := strings.TrimSpace(out)
	if sha == "" {
		return "", false, nil
	}
	return sha, true, nil
}

// ContentsPut creates or updates a file in a repo and returns its HTML URL.
// sha is empty when creating.
func ContentsPut(ctx context.Context, repo, path string, content []byte, message, sha string) (string, error) {
	payload := map[string]string{
		"message": message,
		"content": base64.StdEncoding.EncodeToString(content),
	}
	if sha != "" {
		payload["sha"] = sha
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	out, err := run(ctx, body,
		"api", "--method", "PUT", contentsEndpoint(repo, path), "--input", "-",
		"--jq", ".content.html_url")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

func contentsEndpoint(repo, path string) string {
	return "/repos/" + escapeSegments(strings.Trim(repo, "/")) + "/contents/" + escapeSegments(strings.TrimPrefix(path, "/"))
}

func escapeSegments(p string) string {
	parts := strings.Split(p, "/")
	for i, s := range parts {
		parts[i] = url.PathEscape(s)
	}
	return strings.Join(parts, "/")
}
