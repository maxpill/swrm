// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/maxpill/swrm/internal/adapter"
)

// mdDoc is a markdown file split into its YAML frontmatter and body. Only
// top-level scalars are parsed; a key holding a list or map is recorded with
// an empty value, which is all the renders need to know about it.
type mdDoc struct {
	keys   []string
	fields map[string]string
	body   string
	spans  map[string][2]int // key → its lines in the source, last one excluded
	raw    map[string]string // key → those lines as written
	close  int               // line of the closing ---, 0 without frontmatter
}

func parseMD(src string) mdDoc {
	d := mdDoc{fields: map[string]string{}, body: src, spans: map[string][2]int{}, raw: map[string]string{}}
	text := strings.ReplaceAll(src, "\r\n", "\n")
	if !strings.HasPrefix(text, "---\n") {
		return d
	}
	rest := text[4:]
	end := -1
	if strings.HasPrefix(rest, "---\n") || rest == "---" {
		end = 0
	} else if i := strings.Index(rest, "\n---\n"); i >= 0 {
		end = i + 1
	} else if strings.HasSuffix(rest, "\n---") {
		end = len(rest) - 3
	}
	if end < 0 {
		return d
	}
	lines := strings.Split(strings.TrimSuffix(rest[:end], "\n"), "\n")
	d.body = strings.TrimPrefix(rest[end+3:], "\n")
	d.close = 1 + strings.Count(rest[:end], "\n")
	for i := 0; i < len(lines); i++ {
		line, start := lines[i], i
		if line == "" || line[0] == ' ' || line[0] == '\t' || line[0] == '#' {
			continue
		}
		key, val, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		val = strings.TrimSpace(val)
		var block []string
		for i+1 < len(lines) && (lines[i+1] == "" || lines[i+1][0] == ' ' || lines[i+1][0] == '\t') {
			i++
			block = append(block, strings.TrimSpace(lines[i]))
		}
		switch {
		case strings.HasPrefix(val, "|"):
			val = strings.TrimSpace(strings.Join(block, "\n"))
		case strings.HasPrefix(val, ">"):
			val = strings.TrimSpace(strings.Join(block, " "))
		case val == "":
		default:
			val = yamlUnquote(strings.Join(append([]string{val}, slices.DeleteFunc(block, func(b string) bool { return b == "" })...), " "))
		}
		if _, dup := d.fields[key]; !dup {
			d.keys = append(d.keys, key)
		}
		d.fields[key] = val
		last := i
		for lines[last] == "" {
			last--
		}
		d.spans[key] = [2]int{start + 1, last + 2}
		d.raw[key] = strings.Join(lines[start:last+1], "\n")
	}
	return d
}

func yamlUnquote(v string) string {
	switch {
	case len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"':
		if s, err := strconv.Unquote(v); err == nil {
			return s
		}
		return v[1 : len(v)-1]
	case len(v) >= 2 && v[0] == '\'' && v[len(v)-1] == '\'':
		return strings.ReplaceAll(v[1:len(v)-1], "''", "'")
	}
	if i := strings.Index(v, " #"); i >= 0 {
		v = strings.TrimSpace(v[:i])
	}
	return v
}

// frontmatter writes key/value pairs as a YAML block; empty values are left out.
func frontmatter(pairs ...[2]string) string {
	var b strings.Builder
	b.WriteString("---\n")
	for _, p := range pairs {
		switch {
		case p[1] == "":
		case p[0] == "name" || p[0] == "description":
			b.WriteString(p[0] + ": " + yamlString(p[1]) + "\n")
		default:
			b.WriteString(p[0] + ": " + yamlScalar(p[1]) + "\n")
		}
	}
	b.WriteString("---\n")
	return b.String()
}

func withBody(fm, body string) string {
	body = strings.TrimLeft(body, "\n")
	if body == "" {
		return fm
	}
	return fm + "\n" + body
}

func descriptionOr(d mdDoc, kind, name string) string {
	if desc := d.fields["description"]; desc != "" {
		return desc
	}
	if kind == "command" {
		return "The /" + name + " command."
	}
	return "The " + name + " agent."
}

// Marker comments make a file swrm wrote recognisable, so sync replaces or
// removes only its own files and discovery never adopts them back.
const (
	mdMarker   = "<!-- swrm-managed:"
	tomlMarker = "# swrm-managed:"
)

func isManaged(content string) bool {
	return strings.Contains(content, mdMarker) || strings.HasPrefix(content, tomlMarker)
}

// stripMarker returns content without the marker swrm appended, so a managed
// file compares equal to the render it came from.
func stripMarker(content string) string {
	rest, _ := cutMarker(content)
	return rest
}

// cutMarker is stripMarker plus the marker line. Text added after the marker stays.
func cutMarker(content string) (rest, marker string) {
	if strings.HasPrefix(content, tomlMarker) {
		marker, rest, _ = strings.Cut(content, "\n")
		return rest, marker
	}
	if i := strings.LastIndex(content, "\n"+mdMarker); i >= 0 {
		marker, after, _ := strings.Cut(content[i+1:], "\n")
		rest = content[:i]
		if after != "" && !strings.HasSuffix(rest, "\n") {
			rest += "\n"
		}
		return rest + after, marker
	}
	return content, ""
}

// markedOrigin names the store or plugin item a managed file was rendered
// from, "" when the marker does not say. A file under another name is the
// user's rename or copy; swrm never writes one.
func markedOrigin(content string) string {
	path := markedSource(content)
	if path == "" {
		return ""
	}
	return strings.TrimSuffix(filepath.Base(path), ".md")
}

// markedSource is the path the marker tells the user to edit.
func markedSource(content string) string {
	_, marker := cutMarker(content)
	_, path, _ := strings.Cut(marker, " edit ")
	path, _, ok := strings.Cut(path, ", then run swrm sync")
	if !ok {
		return ""
	}
	return path
}

// renameMD changes a frontmatter name from one item name to another; a name
// the user set to anything else stays.
func renameMD(src, from, to string) string {
	if parseMD(src).fields["name"] != from {
		return src
	}
	lines := strings.Split(src, "\n")
	for i, line := range lines {
		if strings.HasPrefix(line, "name:") {
			lines[i] = "name: " + yamlString(to)
			if strings.HasSuffix(line, "\r") {
				lines[i] += "\r"
			}
			break
		}
	}
	return strings.Join(lines, "\n")
}

// sameText compares two files ignoring final newlines, which markMD adds.
func sameText(a, b string) bool {
	return strings.TrimRight(a, "\n") == strings.TrimRight(b, "\n")
}

func markMD(content, source string) string {
	if !strings.HasSuffix(content, "\n") {
		content += "\n"
	}
	return content + "\n" + mdMarker + " edit " + source + ", then run swrm sync -->\n"
}

func markTOML(content, source string) string {
	return tomlMarker + " edit " + source + ", then run swrm sync\n" + content
}

// renderCommand converts a canonical (Claude markdown) command for a CLI's
// own command files. Each CLI keeps only the frontmatter it reads: Claude
// takes the file as is; OpenCode's model is a provider/model id, so a Claude
// alias is dropped rather than passed as an unknown model.
func renderCommand(format adapter.CommandsFormat, name, canonical string) string {
	switch format {
	case adapter.CommandsOpenCodeMD:
		d := parseMD(canonical)
		if len(d.keys) == 0 {
			return canonical
		}
		model := d.fields["model"]
		if !strings.Contains(model, "/") {
			model = ""
		}
		return withBody(frontmatter(
			[2]string{"description", d.fields["description"]},
			[2]string{"agent", d.fields["agent"]},
			[2]string{"subtask", d.fields["subtask"]},
			[2]string{"model", model},
		), d.body)
	case adapter.CommandsClaudeMD:
		// An OpenCode-only command carries keys Claude would misread: its
		// model is a provider/model id, not a Claude model.
		d := parseMD(canonical)
		if !strings.Contains(d.fields["model"], "/") {
			return canonical
		}
		return withBody(frontmatter(
			[2]string{"description", d.fields["description"]},
			[2]string{"argument-hint", d.fields["argument-hint"]},
			[2]string{"allowed-tools", d.fields["allowed-tools"]},
		), d.body)
	case adapter.CommandsAsSkills:
		d := parseMD(canonical)
		// A command runs when the user asks for it, never because the model
		// decided its description matched.
		return withBody(frontmatter(
			[2]string{"name", name},
			[2]string{"description", descriptionOr(d, "command", name)},
			[2]string{"disable-model-invocation", "true"},
		), d.body)
	default:
		return canonical
	}
}

// renderAgent converts a canonical (Claude markdown) agent. Claude's tools and
// model are dropped everywhere else: tool names and model ids are per vendor,
// and a tool list the CLI does not recognise leaves the agent with no tools,
// where an absent one inherits the session's.
func renderAgent(format adapter.AgentsFormat, name, canonical string) string {
	d := parseMD(canonical)
	switch format {
	case adapter.AgentsOpenCodeMD:
		return withBody(frontmatter(
			[2]string{"description", descriptionOr(d, "agent", name)},
			[2]string{"mode", "subagent"},
		), d.body)
	case adapter.AgentsCodexTOML:
		return "name = " + tomlString(name) + "\n" +
			"description = " + tomlString(descriptionOr(d, "agent", name)) + "\n" +
			"developer_instructions = " + tomlString(strings.TrimSpace(d.body)+"\n") + "\n"
	case adapter.AgentsAgyDir:
		return withBody(frontmatter(
			[2]string{"name", name},
			[2]string{"description", descriptionOr(d, "agent", name)},
			[2]string{"subagent", "true"},
		), d.body)
	default:
		return canonical
	}
}

// canonicalAgent turns an agent in a CLI's own format into the store's form.
// lossless is false when the source carries settings the store cannot
// reproduce (a tool list in another vendor's names, a model, permissions):
// such an agent is shared with the other CLIs but its original stays as is.
func canonicalAgent(format adapter.AgentsFormat, name, src string) (canonical string, lossless bool) {
	switch format {
	case adapter.AgentsClaudeMD:
		return src, true
	case adapter.AgentsCodexTOML:
		var doc struct {
			Description  string `toml:"description"`
			Instructions string `toml:"developer_instructions"`
		}
		if toml.Unmarshal([]byte(src), &doc) != nil {
			return "", false
		}
		canonical = withBody(frontmatter([2]string{"name", name}, [2]string{"description", doc.Description}), doc.Instructions)
	default:
		d := parseMD(src)
		canonical = withBody(frontmatter([2]string{"name", name}, [2]string{"description", d.fields["description"]}), d.body)
	}
	return canonical, sameText(renderAgent(format, name, canonical), src)
}

// canonicalCommand is the store form of a command file: both markdown formats
// are kept verbatim, since each render keeps only the keys its CLI reads.
func canonicalCommand(format adapter.CommandsFormat, name, src string) (canonical string, lossless bool) {
	return src, sameText(renderCommand(format, name, src), src)
}
