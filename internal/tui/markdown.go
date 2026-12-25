// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"bytes"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/alecthomas/chroma/v2"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	lexers "github.com/maxpill/swrm/internal/chromalexers"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	east "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/parser"
	gtext "github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

const (
	// wrappedSource is how long a source line is when its newline came from an
	// editor's wrap. After a shorter one the break was meant.
	wrappedSource = 60
	// tableMinCol is the narrowest a wrapped table column may get before the
	// table is written out row by row.
	tableMinCol = 18
	tableSep    = " │ "
)

// markdownParser leaves out strikethrough, which would strike the text between
// two approximations ("~5 to ~10").
var markdownParser = sync.OnceValue(func() parser.Parser {
	return goldmark.New(goldmark.WithExtensions(extension.Table, extension.TaskList)).Parser()
})

// Claude Code's explanatory style frames a remark in rules written as code.
var (
	insightOpen  = regexp.MustCompile("(?m)^`★ ([^`─]+?) *─+`$")
	insightClose = regexp.MustCompile("(?m)^`─{10,}`$\n?")
)

// renderMarkdown sets model prose in the terminal's own text style: structure
// from indent and weight, colour only where it says something.
func renderMarkdown(t *Theme, text string, width int) string {
	text = insightClose.ReplaceAllString(insightOpen.ReplaceAllString(text, "**★ $1**\n"), "\n")
	m := &mdRender{t: t, src: []byte(text), linked: map[string]string{}}
	doc := markdownParser().Parse(gtext.NewReader(m.src))
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if l, ok := n.(*ast.Link); ok && entering && l.Reference != nil {
			m.linked[util.ToLinkReference(l.Reference.Value)] = string(l.Destination)
		}
		return ast.WalkContinue, nil
	})
	out := strings.Join(m.blocks(doc, t.Text, width, false), "\n")
	if m.narrow {
		return flow(out, width)
	}
	return out
}

type mdRender struct {
	t   *Theme
	src []byte
	// linked is where the link definitions in use point, by label.
	linked map[string]string
	// narrow is set once nesting leaves less than flow's minimum width, which
	// puts lines past the edge.
	narrow bool
}

func (m *mdRender) flow(text string, width int) []string {
	m.narrow = m.narrow || width < flowMin
	return strings.Split(flow(text, width), "\n")
}

// blocks draws a node's children, a blank line between them unless they belong
// to a tight list.
func (m *mdRender) blocks(parent ast.Node, style lipgloss.Style, width int, tight bool) []string {
	var out []string
	var above ast.Node
	for n := parent.FirstChild(); n != nil; n = n.NextSibling() {
		lines := m.block(n, style, width)
		if len(lines) == 0 {
			continue
		}
		listAfterLead := n.Kind() == ast.KindList && !n.HasBlankPreviousLines()
		if len(out) > 0 && !tight && !listAfterLead && !m.nextLine(above, n) {
			out = append(out, "")
		}
		out, above = append(out, lines...), n
	}
	return out
}

// nextLine reports that n stands right under a link definition in the source.
func (m *mdRender) nextLine(above, n ast.Node) bool {
	def, ok := above.(*ast.LinkReferenceDefinition)
	if !ok {
		return false
	}
	end := def.Lines().At(def.Lines().Len() - 1).Stop
	return n.Pos() >= end && bytes.Count(m.src[end:n.Pos()], []byte("\n")) == 1
}

func (m *mdRender) block(n ast.Node, style lipgloss.Style, width int) []string {
	switch n := n.(type) {
	case *ast.Heading:
		style = style.Bold(true).Foreground(colAccent).Underline(n.Level == 1)
		return m.prose(n, style, width)
	case *ast.Paragraph, *ast.TextBlock:
		return m.prose(n, style, width)
	case *ast.List:
		return m.list(n, style, width)
	case *ast.Blockquote:
		return prefixed(m.blocks(n, style.Foreground(colDim), width-2, false), m.t.Rule.Render("│")+" ")
	case *ast.FencedCodeBlock:
		return m.code(n, string(n.Language(m.src)), width)
	case *ast.CodeBlock:
		return m.code(n, "", width)
	case *ast.LinkReferenceDefinition:
		// "[Result]: passed" is one too, so only a link that uses it hides it.
		if dest, ok := m.linked[util.ToLinkReference(n.Label)]; ok && dest == string(n.Destination) {
			return nil
		}
		return m.flow(paint(style, m.raw(n)), width)
	case *ast.ThematicBreak:
		return m.flow(m.t.Rule.Render("────────"), width)
	case *east.Table:
		return m.table(n, style, width)
	case *ast.HTMLBlock:
		text := m.raw(n)
		if n.HasClosure() {
			text += string(n.ClosureLine.Value(m.src))
		}
		return m.flow(paint(m.t.Dim, strings.TrimRight(text, "\n")), width)
	}
	return m.blocks(n, style, width, false)
}

func (m *mdRender) prose(n ast.Node, style lipgloss.Style, width int) []string {
	text := strings.TrimRight(m.inline(n, style), "\n ")
	if text == "" {
		return nil
	}
	return m.flow(text, width)
}

func (m *mdRender) raw(n ast.Node) string {
	return string(n.Lines().Value(m.src))
}

// prefixed puts a bar down the side of a block.
func prefixed(lines []string, bar string) []string {
	for i := range lines {
		lines[i] = bar + lines[i]
	}
	return lines
}

func (m *mdRender) list(l *ast.List, style lipgloss.Style, width int) []string {
	digits := len(fmt.Sprint(l.Start + l.ChildCount() - 1))
	var out []string
	number := l.Start
	for item := l.FirstChild(); item != nil; item = item.NextSibling() {
		mark := "• "
		if l.IsOrdered() {
			mark = fmt.Sprintf("%*d. ", digits, number)
			number++
		}
		indent := ansi.StringWidth(mark)
		// One item with two paragraphs makes a list loose, all of its items with it.
		if len(out) > 0 && item.HasBlankPreviousLines() {
			out = append(out, "")
		}
		lines := m.blocks(item, style, width-indent, l.IsTight)
		if len(lines) == 0 {
			lines = m.flow("", width-indent)
		}
		for i, line := range lines {
			switch {
			case i == 0:
				out = append(out, style.Render(mark)+line)
			case line == "":
				out = append(out, "")
			default:
				out = append(out, strings.Repeat(" ", indent)+line)
			}
		}
	}
	return out
}

func (m *mdRender) inline(parent ast.Node, style lipgloss.Style) string {
	var b strings.Builder
	for n := parent.FirstChild(); n != nil; n = n.NextSibling() {
		switch n := n.(type) {
		case *ast.Text:
			b.WriteString(paint(style, m.literal(n)))
			switch {
			case n.HardLineBreak(), n.SoftLineBreak() && !m.wrapped(n):
				b.WriteByte('\n')
			case n.SoftLineBreak():
				b.WriteByte(' ')
			}
		case *ast.String:
			b.WriteString(paint(style, string(n.Value)))
		case *ast.CodeSpan:
			b.WriteString(paint(style.Foreground(colGood), m.plainText(n)))
		case *ast.Emphasis:
			if n.Level > 1 {
				b.WriteString(m.inline(n, style.Bold(true)))
			} else {
				b.WriteString(m.inline(n, style.Italic(true)))
			}
		case *ast.Link:
			b.WriteString(m.inline(n, style.Foreground(colAccent)))
			// An agent links every file it names; the name is what there is to read.
			if dest := string(n.Destination); dest != m.plainText(n) && !strings.HasPrefix(dest, "file://") {
				b.WriteString(paint(m.t.Faint, " ("+dest+")"))
			}
		case *ast.Image:
			b.WriteString(paint(m.t.Faint, "[image "+strings.TrimSpace(m.plainText(n)+" "+string(n.Destination))+"]"))
		case *ast.AutoLink:
			b.WriteString(paint(style.Foreground(colAccent), string(n.Label(m.src))))
		case *ast.RawHTML:
			b.WriteString(paint(style, string(n.Segments.Value(m.src))))
		case *east.TaskCheckBox:
			if n.IsChecked {
				b.WriteString(paint(style, "[x] "))
			} else {
				b.WriteString(paint(style, "[ ] "))
			}
		default:
			b.WriteString(m.inline(n, style))
		}
	}
	return b.String()
}

// literal is a text node with its escapes and entities resolved.
func (m *mdRender) literal(n *ast.Text) string {
	v := n.Segment.Value(m.src)
	if !n.IsRaw() && bytes.ContainsAny(v, `\&`) {
		v = util.ResolveEntityNames(util.ResolveNumericReferences(util.UnescapePunctuations(v)))
	}
	return string(v)
}

// plainText is the text under a node without any style, on one line.
func (m *mdRender) plainText(parent ast.Node) string {
	var b strings.Builder
	for n := parent.FirstChild(); n != nil; n = n.NextSibling() {
		if s, ok := n.(*ast.Text); ok {
			b.Write(bytes.ReplaceAll(s.Segment.Value(m.src), []byte("\n"), []byte(" ")))
			if s.SoftLineBreak() {
				b.WriteByte(' ')
			}
			continue
		}
		b.WriteString(m.plainText(n))
	}
	return b.String()
}

// wrapped reports that the source line a text node ends was as long as one an
// editor wrapped.
func (m *mdRender) wrapped(n *ast.Text) bool {
	line := m.src[:n.Segment.Stop]
	return utf8.RuneCount(line[bytes.LastIndexByte(line, '\n')+1:]) >= wrappedSource
}

// paint renders text line by line: lipgloss pads a block with a newline in it
// to a rectangle.
func paint(style lipgloss.Style, text string) string {
	if !strings.Contains(text, "\n") {
		return style.Render(text)
	}
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		if l != "" {
			lines[i] = style.Render(l)
		}
	}
	return strings.Join(lines, "\n")
}

func (m *mdRender) code(n ast.Node, lang string, width int) []string {
	text := strings.TrimRight(expandTabs(m.raw(n)), "\n ")
	return prefixed(m.flow(highlight(m.t, text, lang), width-2), m.t.Rule.Render("│")+" ")
}

// highlight colours code with the theme's few colours. A block that names no
// language stays plain: guessing it tries every lexer there is.
func highlight(t *Theme, code, lang string) string {
	var lexer chroma.Lexer
	if lang != "" {
		lexer = lexers.Get(lang)
	}
	if lexer == nil {
		return code
	}
	tokens, err := chroma.Coalesce(lexer).Tokenise(nil, code)
	if err != nil {
		return code
	}
	var b strings.Builder
	for tok := tokens(); tok != chroma.EOF; tok = tokens() {
		b.WriteString(paint(tokenStyle(t, tok.Type), tok.Value))
	}
	return strings.TrimRight(b.String(), "\n")
}

func tokenStyle(t *Theme, k chroma.TokenType) lipgloss.Style {
	switch {
	case k.InCategory(chroma.Comment):
		return t.Faint
	case k.InCategory(chroma.Keyword), k == chroma.GenericHeading, k == chroma.GenericSubheading, k == chroma.NameTag:
		return t.Text.Foreground(colAccent)
	case k.InSubCategory(chroma.LiteralString), k == chroma.GenericInserted:
		return t.Good
	case k.InSubCategory(chroma.LiteralNumber):
		return t.Warn
	case k == chroma.GenericDeleted:
		return t.Err
	}
	return t.Text
}

func (m *mdRender) table(n *east.Table, style lipgloss.Style, width int) []string {
	var rows [][]string
	natural := make([]int, len(n.Alignments))
	for r := n.FirstChild(); r != nil; r = r.NextSibling() {
		cellStyle := style
		if r.Kind() == east.KindTableHeader {
			cellStyle = style.Bold(true)
		}
		row := make([]string, len(natural))
		i := 0
		for c := r.FirstChild(); c != nil && i < len(row); c = c.NextSibling() {
			row[i] = strings.TrimSpace(m.inline(c, cellStyle))
			if i == len(row)-1 {
				row[i] = strings.TrimSpace(row[i] + paint(cellStyle, m.extraCells(c)))
			}
			natural[i] = max(natural[i], ansi.StringWidth(row[i]))
			i++
		}
		rows = append(rows, row)
	}
	cols, ok := fitColumns(natural, width-len([]rune(tableSep))*(len(natural)-1))
	if !ok {
		return m.records(rows, width)
	}

	sep := m.t.Rule.Render(tableSep)
	var body []string
	loose := false
	for r, row := range rows {
		cells, height := make([][]string, len(row)), 1
		for i, cell := range row {
			cells[i] = strings.Split(flow(cell, cols[i]), "\n")
			height = max(height, len(cells[i]))
		}
		loose = loose || height > 1 && r > 0
		for y := range height {
			parts := make([]string, len(row))
			for i := range row {
				cell := ""
				if y < len(cells[i]) {
					cell = cells[i][y]
				}
				parts[i] = pad(cell, cols[i])
				if n.Alignments[i] == east.AlignRight {
					parts[i] = strings.Repeat(" ", max(0, cols[i]-ansi.StringWidth(cell))) + cell
				}
			}
			body = append(body, strings.Join(parts, sep))
		}
		if r == 0 {
			rules := make([]string, len(cols))
			for i, w := range cols {
				rules[i] = strings.Repeat("─", w)
			}
			body = append(body, m.t.Rule.Render(strings.Join(rules, "─┼─")))
		}
		body = append(body, "\x00") // where a row ends, until it is known whether any wrapped
	}
	var out []string
	for i, l := range body {
		switch {
		case l != "\x00":
			out = append(out, l)
		case loose && i < len(body)-1 && i > 0 && len(out) > 2:
			out = append(out, "")
		}
	}
	return out
}

// extraCells is what a row holds past its last column, which the parser drops:
// a "|" inside backticks starts a cell too.
func (m *mdRender) extraCells(last ast.Node) string {
	if last.Lines().Len() == 0 {
		return ""
	}
	line, _, _ := bytes.Cut(m.src[last.Lines().At(0).Stop:], []byte("\n"))
	rest := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(string(line)), "|"))
	if strings.Trim(rest, "| ") == "" {
		return ""
	}
	return " " + rest
}

// fitColumns narrows the widest columns until the table fits, and reports false
// when that leaves one too narrow to read.
func fitColumns(natural []int, room int) ([]int, bool) {
	cols := append([]int(nil), natural...)
	open := map[int]bool{}
	for i := range cols {
		cols[i] = max(1, cols[i])
		room -= cols[i]
		open[i] = true
	}
	if room >= 0 {
		return cols, true
	}
	for i := range cols {
		room += cols[i]
	}
	// Columns narrower than an even share keep their width; the rest split
	// what is left.
	for {
		share, settled := room/max(1, len(open)), false
		for i := range cols {
			if open[i] && cols[i] <= share {
				room -= cols[i]
				delete(open, i)
				settled = true
			}
		}
		if settled {
			continue
		}
		for i := range cols {
			if open[i] {
				cols[i] = share
			}
		}
		return cols, share >= tableMinCol
	}
}

// records writes a table too wide for the page row by row: every cell beside its
// column's name, the first one in bold.
func (m *mdRender) records(rows [][]string, width int) []string {
	var out []string
	if len(rows) == 1 {
		return m.flow(strings.Join(rows[0], " · "), width-4)
	}
	for _, row := range rows[1:] {
		if len(out) > 0 {
			out = append(out, "")
		}
		for i, text := range row {
			if text == "" {
				continue
			}
			indent := 2
			if i == 0 {
				indent, text = 0, paint(m.t.Title, ansi.Strip(text))
			}
			if head := ansi.Strip(rows[0][i]); head != "" {
				text = m.t.Faint.Render(head+":") + " " + text
			}
			for _, l := range m.flow(text, width-4) {
				out = append(out, strings.Repeat(" ", indent)+l)
				indent = 4
			}
		}
	}
	return out
}
