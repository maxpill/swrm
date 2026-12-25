// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

// Package a2a offers one CLI in one folder as an A2A agent, and asks such agents.
package a2a

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/maxpill/swrm/internal/config"
)

// TokenEnv holds the bearer token in place of the token file.
const TokenEnv = "SWRM_A2A_TOKEN"

func TokenPath() string { return filepath.Join(config.Home(), "state", "a2a-token") }

func readToken() (string, error) {
	data, err := os.ReadFile(TokenPath())
	return strings.TrimSpace(string(data)), err
}

// ServerToken is the token a server asks for, made on first use. It leaves the
// environment, so the agents the server starts never hold it.
func ServerToken() (string, error) {
	if t := os.Getenv(TokenEnv); t != "" {
		return t, os.Unsetenv(TokenEnv)
	}
	t, err := readToken()
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	if t != "" {
		return t, nil
	}
	t = rand.Text()
	if err := os.MkdirAll(filepath.Dir(TokenPath()), 0o700); err != nil {
		return "", err
	}
	return t, config.WriteFileAtomic(TokenPath(), []byte(t+"\n"), 0o600)
}

// clientToken is the token for u. The file holds this machine's own token, so
// it goes to a loopback address only.
func clientToken(u *url.URL) (string, error) {
	if t := os.Getenv(TokenEnv); t != "" {
		return t, nil
	}
	if !loopback(u.Hostname()) {
		return "", nil
	}
	t, err := readToken()
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	return t, err
}

func loopback(host string) bool {
	ip := net.ParseIP(host)
	return host == "localhost" || ip != nil && ip.IsLoopback()
}

// parseEndpoint accepts https anywhere and http on this machine only.
func parseEndpoint(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("%q is not a url", raw)
	}
	if u.Scheme != "https" && (u.Scheme != "http" || !loopback(u.Hostname())) {
		return nil, fmt.Errorf("%s would send the task unencrypted; use https, or an ssh tunnel to 127.0.0.1", u.Host)
	}
	return u, nil
}
