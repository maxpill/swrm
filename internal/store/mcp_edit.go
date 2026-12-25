// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"fmt"
	"regexp"
	"strings"
)

var (
	mcpNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)
	envNameRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

// ValidMCPName reports whether a name is safe as a config key and a filename
// fragment. Lowercase because every CLI's own config uses that convention, and
// no separators because a name reaches paths.
func ValidMCPName(name string) bool {
	return name != ".." && mcpNameRe.MatchString(name)
}

// ValidEnvName reports whether s is a shell variable name.
func ValidEnvName(s string) bool { return envNameRe.MatchString(s) }

// ParseEnvNames reads a comma or space separated list of variable names.
//
// A NAME=value pair is refused with the reason spelled out. The store keeps
// variable names and reads their values from the shell at sync time; accepting
// a value here would persist a secret into a file that gets exported, shared
// and committed. One validator serves the CLI parser and the TUI form, so the
// two cannot drift apart on the rule that matters most.
func ParseEnvNames(list string) ([]string, error) {
	var out []string
	for _, field := range strings.FieldsFunc(list, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t'
	}) {
		if name, _, found := strings.Cut(field, "="); found {
			return nil, fmt.Errorf(
				"swrm stores variable names, not values — set %s in your shell and swrm will read it at sync time",
				name)
		}
		if !ValidEnvName(field) {
			return nil, fmt.Errorf("%q is not a shell variable name", field)
		}
		out = append(out, field)
	}
	return out, nil
}

// SplitArgs splits a command line on whitespace, honouring double quotes, for
// the single-field argument input a form has room for.
func SplitArgs(s string) ([]string, error) {
	var out []string
	var cur strings.Builder
	inQuote, any := false, false
	for _, r := range s {
		switch {
		case r == '"':
			inQuote = !inQuote
			any = true
		case (r == ' ' || r == '\t') && !inQuote:
			if any || cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
				any = false
			}
		default:
			cur.WriteRune(r)
		}
	}
	if inQuote {
		return nil, fmt.Errorf("unbalanced quote in %q", s)
	}
	if any || cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out, nil
}

// JoinArgs is SplitArgs' inverse for an edit form: a blank or empty argument is quoted.
func JoinArgs(args []string) string {
	out := make([]string, len(args))
	for i, a := range args {
		if a == "" || strings.ContainsAny(a, " \t") {
			a = `"` + a + `"`
		}
		out[i] = a
	}
	return strings.Join(out, " ")
}

// ValidateMCPDef checks a definition before it reaches the store.
func ValidateMCPDef(name string, def MCPDef) error {
	if !ValidMCPName(name) {
		return fmt.Errorf("%q is not a usable server name (lowercase letters, digits, . _ -)", name)
	}
	switch {
	case def.Command == "" && def.URL == "":
		return fmt.Errorf("server %q needs either a command or a url", name)
	case def.Command != "" && def.URL != "":
		return fmt.Errorf("server %q has both a command and a url; pick one", name)
	}
	for _, e := range def.Env {
		if !ValidEnvName(e) {
			return fmt.Errorf("server %q lists %q, which is not a shell variable name", name, e)
		}
		if strings.Contains(e, "=") {
			return fmt.Errorf("server %q would store a value for %q; swrm keeps names only", name, e)
		}
	}
	return nil
}

// Set adds or replaces a server definition.
func (d *MCPDefs) Set(name string, def MCPDef) error {
	if err := ValidateMCPDef(name, def); err != nil {
		return err
	}
	if d.Servers == nil {
		d.Servers = map[string]MCPDef{}
	}
	d.Servers[name] = def
	return nil
}

// Remove drops a server, reporting whether it was there.
func (d *MCPDefs) Remove(name string) bool {
	if _, ok := d.Servers[name]; !ok {
		return false
	}
	delete(d.Servers, name)
	return true
}

// Get returns a server definition.
func (d *MCPDefs) Get(name string) (MCPDef, bool) {
	def, ok := d.Servers[name]
	return def, ok
}

// Names lists the defined servers in a stable order.
func (d *MCPDefs) Names() []string { return d.names() }

// Describe renders a definition for a list row or a confirmation.
func (def MCPDef) Describe() string {
	var b strings.Builder
	if def.URL != "" {
		b.WriteString(def.URL)
	} else {
		b.WriteString(strings.Join(append([]string{def.Command}, def.Args...), " "))
	}
	if len(def.Env) > 0 {
		fmt.Fprintf(&b, "  · env %s", strings.Join(def.Env, ","))
	}
	return b.String()
}
