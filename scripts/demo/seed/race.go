// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

const slugBase = `// Package slug turns titles into URL slugs.
package slug

import "strings"

// Make returns the slug of a title.
func Make(title string) string {
	return strings.Join(strings.Fields(strings.ToLower(title)), "-")
}
`

const slugTest = `package slug

import "testing"

func TestMake(t *testing.T) {
	for title, want := range map[string]string{
		"Hello  World": "hello-world",
		"Crème Brûlée": "creme-brulee",
		"Żółta Łódź":   "zolta-lodz",
	} {
		if got := Make(title); got != want {
			t.Errorf("Make(%q) = %q, want %q", title, got, want)
		}
	}
}
`

const (
	oldReturn = "\treturn strings.Join(strings.Fields(strings.ToLower(title)), \"-\")\n}\n"
	newReturn = "\treturn strings.Join(strings.Fields(plain.Replace(strings.ToLower(title))), \"-\")\n}\n"
)

// racers is what each agent does with the task. Claude's table lacks the
// Polish letters, so the test fails there.
var racers = map[string]struct {
	after   string
	tokens  int
	minutes float64
	reply   string
}{
	"claude": {newReturn + `
// plain maps accented letters to plain ones.
var plain = strings.NewReplacer(
	"à", "a", "â", "a", "ä", "a", "ç", "c",
	"é", "e", "è", "e", "ê", "e", "ë", "e",
	"î", "i", "ï", "i", "ô", "o", "ö", "o",
	"ù", "u", "û", "u", "ü", "u",
)
`, 90_000, 3.2, "Slugs now drop French and German accents."},
	"codex": {newReturn + `
// plain maps accented letters to plain ones.
var plain = strings.NewReplacer(
	"à", "a", "â", "a", "ä", "a", "ą", "a",
	"ç", "c", "ć", "c", "é", "e", "è", "e",
	"ê", "e", "ë", "e", "ę", "e", "î", "i",
	"ï", "i", "ł", "l", "ń", "n", "ô", "o",
	"ö", "o", "ó", "o", "ś", "s", "ù", "u",
	"û", "u", "ü", "u", "ź", "z", "ż", "z",
)
`, 150_000, 4.6, "All cases pass, the Polish letters included."},
	"opencode": {`	var b strings.Builder
	for _, r := range strings.ToLower(title) {
		if p, ok := plain[r]; ok {
			r = p
		}
		b.WriteRune(r)
	}
	return strings.Join(strings.Fields(b.String()), "-")
}

// plain maps accented letters to plain ones.
var plain = map[rune]rune{}

func init() {
	for to, from := range map[rune]string{
		'a': "àáâãäåą", 'c': "çćč", 'e': "èéêëęě", 'i': "ìíîï",
		'l': "ł", 'n': "ñńň", 'o': "òóôõöø", 's': "śš",
		'u': "ùúûüů", 'y': "ýÿ", 'z': "źżž",
	} {
		for _, r := range from {
			plain[r] = to
		}
	}
}
`, 260_000, 7.4, "Slugs handle the accents of most European languages."},
}

func writeSlugRepo(dir string) {
	writeText(filepath.Join(dir, "go.mod"), "module example.com/slug\n\ngo 1.26\n")
	writeText(filepath.Join(dir, "slug.go"), slugBase)
	writeText(filepath.Join(dir, "slug_test.go"), slugTest)
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "."}, {"commit", "-q", "-m", "Slugs"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null",
			"GIT_AUTHOR_NAME=Sam", "GIT_AUTHOR_EMAIL=sam@example.com", "GIT_COMMITTER_NAME=Sam", "GIT_COMMITTER_EMAIL=sam@example.com")
		out, err := cmd.CombinedOutput()
		if err != nil {
			panic(string(out))
		}
	}
}

// runAgent changes the worktree it was started in and leaves a transcript.
func runAgent(home, cli string) {
	r, ok := racers[cli]
	if !ok {
		return
	}
	dir, err := os.Getwd()
	must(err)
	path := filepath.Join(dir, "slug.go")
	writeText(path, slugBase[:len(slugBase)-len(oldReturn)]+r.after)
	model := map[string]string{"claude": opus, "codex": sol, "opencode": glm}[cli]
	id := map[string]string{"claude": "77777777", "codex": "88888888", "opencode": "99999999"}[cli] + "-aaaa-4bbb-8ccc-dddddddddddd"
	c := chat{cli: cli, project: "slug", branch: "main", model: model, tokens: r.tokens, id: id, cwd: dir}
	c.steps = []step{
		{user: raceTask},
		{edit: "slug.go", before: oldReturn, after: r.after},
		{agent: r.reply},
	}
	c.start = time.Now().Add(-raceAge + time.Duration(r.minutes*float64(time.Minute)))
	c.write(home)
}

const (
	raceTask = "make slugs work with accents"
	raceAge  = 9 * time.Minute
)

func settle(home string) {
	files, err := filepath.Glob(filepath.Join(home, ".config/swrm/state/race/*.json"))
	must(err)
	if len(files) != 1 {
		panic(fmt.Sprintf("%d races, want 1", len(files)))
	}
	data, err := os.ReadFile(files[0])
	must(err)
	var race object
	must(json.Unmarshal(data, &race))
	race["started"] = time.Now().Add(-raceAge)
	writeJSON(files[0], race)
}
