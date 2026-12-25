// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/alecthomas/chroma/v2"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	lexers "github.com/maxpill/swrm/internal/chromalexers"
	"github.com/muesli/termenv"

	"github.com/maxpill/swrm/internal/adapter"
)

func TestRenderMarkdown(t *testing.T) {
	long := strings.Repeat("word ", 11) + "wrapped" // an editor's line
	for name, tc := range map[string]struct {
		in    string
		width int
		want  string
	}{
		"emphasis":         {"**bold**, *soft* and `code`", 40, "bold, soft and code"},
		"heading":          {"## Why\ntext", 40, "Why\n\ntext"},
		"meant break":      {"first\nsecond", 40, "first\nsecond"},
		"editor's wrap":    {long + "\nhere", 80, long + " here"},
		"approximations":   {"~5 to ~10", 40, "~5 to ~10"},
		"escapes":          {`1\. a &lt;b&gt; \*c\*`, 40, "1. a <b> *c*"},
		"html stays":       {"a <kbd>x</kbd> b", 40, "a <kbd>x</kbd> b"},
		"list after lead":  {"Two things:\n- one\n- two", 40, "Two things:\n• one\n• two"},
		"hang":             {"- one two three four", 12, "• one two\n  three four"},
		"nested":           {"1. a\n   - b\n   - c\n2. d", 40, "1. a\n   • b\n   • c\n2. d"},
		"numbers line up":  {"9. a\n10. b", 40, " 9. a\n10. b"},
		"spaced items":     {"- a\n\n- b", 40, "• a\n\n• b"},
		"one loose item":   {"- a\n- b\n\n  more\n- c", 40, "• a\n• b\n\n  more\n• c"},
		"tasks":            {"- [x] done\n- [ ] not", 40, "• [x] done\n• [ ] not"},
		"quote":            {"> one two three four", 12, "│ one two\n│ three four"},
		"code":             {"```go\nfunc a() {\n\treturn\n}\n```", 40, "│ func a() {\n│     return\n│ }"},
		"code, no name":    {"```\nplain <text>\n```", 40, "│ plain <text>"},
		"code wraps":       {"```\none two three four\n```", 12, "│ one two\n│ three four"},
		"link":             {"see [docs](https://a.dev/b)", 40, "see docs (https://a.dev/b)"},
		"bare link":        {"[https://a.dev](https://a.dev)", 40, "https://a.dev"},
		"file link":        {"in [a.go](file:///Users/x/a.go#L4)", 40, "in a.go"},
		"not a link":       {"Checks:\n\n[Result]: passed\n[Lint]: clean\nAll good.\n\nNext", 40, "Checks:\n\n[Result]: passed\n[Lint]: clean\nAll good.\n\nNext"},
		"definitions":      {"see [docs][1] and [it]\n\n[1]: https://a.dev/b\n[IT]: <c> \"why\"\n[2]: https://d.dev\n  'two\n  lines'", 40, "see docs (https://a.dev/b) and it (c)\n\n[2]: https://d.dev\n  'two\n  lines'"},
		"defined twice":    {"[a] b\n\n[a]: one\n[a]: two", 40, "a (one) b\n\n[a]: two"},
		"quoted label":     {"> [Result]: passed\n> now", 40, "│ [Result]: passed\n│ now"},
		"insight":          {"`★ Insight ─────────────────`\n- why\n`─────────────────────────`\nafter", 40, "★ Insight\n\n• why\n\nafter"},
		"table":            {"| a | n |\n|---|--:|\n| x | 1 |\n| yy | 22 |", 40, "a  │  n\n───┼───\nx  │  1\nyy │ 22"},
		"table, wrapped":   {"| a | b |\n|---|---|\n| one | two three four five six seven |\n| x | y |", 28, "a   │ b\n────┼───────────────────────\none │ two three four five\n    │ six seven\n\nx   │ y"},
		"pipe in a cell":   {"| Cmd | Meaning |\n|---|---|\n| `a | b` | pipes a into b |\n| c | d |  |\n| e |", 40, "Cmd │ Meaning\n────┼────────────────────\n`a  │ b` | pipes a into b\nc   │ d\ne   │"},
		"header only":      {"| Name | What it does | Why it matters here |\n|---|---|---|", 20, "Name · What it\ndoes · Why it\nmatters here"},
		"table as records": {"| Name | What it does | Why |\n|---|---|---|\n| alpha | reads every file it is given | it was slow before |\n| beta | | `x` |", 30, "Name: alpha\n  What it does: reads every\n    file it is given\n  Why: it was slow before\n\nName: beta\n  Why: x"},
	} {
		got := ansi.Strip(renderMarkdown(NewTheme(), tc.in, tc.width))
		lines := strings.Split(got, "\n")
		for i := range lines {
			lines[i] = strings.TrimRight(lines[i], " ")
		}
		if got = strings.Join(lines, "\n"); got != tc.want {
			t.Errorf("%s:\n%s\nwant\n%s", name, got, tc.want)
		}
	}
}

// No line may run past the column, whatever the nesting.
func FuzzRenderMarkdown(f *testing.F) {
	for _, s := range []string{
		"# a\n- b\n  1. c\n\n> d\n\n```go\nx := 1\n```\n| a | b |\n|---|---|\n| 1 | 2 |",
		"**b *i* `c`** [l](u) ![i](p) <b>x</b> a\\\nb", "- [x] t\n\n\n- 漢字漢字漢字漢字", "|a|\n|-|\n|" + strings.Repeat("x", 90) + "|",
		"`★ Insight ─────`\nx\n`──────────────`", "- **" + strings.Repeat("\u0903", 120) + "**\n\n| a |\n|-|\n| \u0915\u0903\u0903 | b | c |",
		"[a]: b\n[c]: d\ntext [c]\n> [e]: f\n> g",
	} {
		f.Add(s, 30)
		f.Add(strings.Repeat("> - ", 9)+s, 24)
	}
	f.Add(strings.Repeat(" * >", 7)+" *", 24)
	th := NewTheme()
	f.Fuzz(func(t *testing.T, s string, width int) {
		if width < 10 || width > 200 || len(s) > 4<<10 {
			t.Skip()
		}
		for _, l := range strings.Split(renderMarkdown(th, strings.ToValidUTF8(s, "?"), width), "\n") {
			if w := ansi.StringWidth(l); w > width {
				t.Errorf("line %q is %d wide, want at most %d", l, w, width)
			}
		}
	})
}

func TestMarkdownColoursOnlyWhatMeansSomething(t *testing.T) {
	old := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.ANSI256)
	t.Cleanup(func() { lipgloss.SetColorProfile(old) })
	th := NewTheme()
	if plain, code := renderMarkdown(th, "just words", 40), renderMarkdown(th, "`x`", 40); strings.Contains(plain, ";") || !strings.Contains(code, "\x1b[") {
		t.Errorf("prose %q, code %q", plain, code)
	}
	if got := renderMarkdown(th, "**one two three**", 10); strings.Count(got, "\x1b[1") < 2 {
		t.Errorf("a bold run lost its weight on the next line: %q", got)
	}
}

// One message the renderer cannot take must not cost the others, or the terminal.
func TestAPanickingReplyIsShownPlain(t *testing.T) {
	lexers.Register(panicLexer{lexers.Get("go")})
	msgs := []adapter.Message{
		{Speaker: "Claude", Text: "some **bold** words", Anchor: "a"},
		{Speaker: "Claude", Text: "more **bold** words\n```panics\nx\n```", Anchor: "b"},
	}
	for range 2 * bodiesPerWorker {
		msgs = append(msgs, msgs[0])
	}
	bodies := renderBodies(NewTheme(), msgs, nil, 60, false)
	if got := ansi.Strip(bodies[1]); got != msgs[1].Text {
		t.Errorf("the reply that panicked reads %q, want its source", got)
	}
	for i, b := range bodies {
		if got := ansi.Strip(b); i != 1 && got != "some bold words" {
			t.Errorf("reply %d reads %q", i, got)
		}
	}
}

type panicLexer struct{ chroma.Lexer }

func (panicLexer) Config() *chroma.Config { return &chroma.Config{Name: "panics"} }

func (panicLexer) Tokenise(*chroma.TokeniseOptions, string) (chroma.Iterator, error) {
	panic("lexer")
}

func TestPastesAreMarkedNotTagged(t *testing.T) {
	doc := renderTranscript(NewTheme(), []adapter.Message{
		{Speaker: "You", Text: "fix this\n<pasted_content id=\"1dcf\">\nerror: boom\n</pasted_content id=\"1dcf\">\nplease", Anchor: "u"},
	}, transcriptOpts{cli: "claude", width: 60}, nil)
	got := ansi.Strip(strings.Join(doc.lines, "\n"))
	want := "  ❯ fix this\n  │ [pasted]\n  │ error: boom\n  │ please"
	if got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	if strings.Contains(doc.exchanges[0].prompt, "pasted") {
		t.Errorf("the rail shows the tag: %q", doc.exchanges[0].prompt)
	}
}

// Upstream's Jungle lexer loops forever on ordinary text.
func TestAJungleCodeBlockRenders(t *testing.T) {
	done := make(chan string, 1)
	go func() { done <- renderReply(NewTheme(), "```jungle\n# c\nx = 1;\n```", 60, false) }()
	select {
	case out := <-done:
		if !strings.Contains(out, "x = 1;") {
			t.Errorf("code missing:\n%s", out)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("rendering never finished")
	}
}
