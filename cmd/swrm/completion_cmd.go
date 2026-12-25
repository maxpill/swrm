// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package main

import (
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
)

var completionShells = []string{"zsh", "bash", "fish"}

func runCompletion(args []string) error {
	if len(args) != 1 || !slices.Contains(completionShells, args[0]) {
		return fmt.Errorf("usage: swrm completion %s", strings.Join(completionShells, "|"))
	}
	return writeCompletion(os.Stdout, args[0])
}

// completionTree is every top-level word and, per command, its subcommands and sync flags.
func completionTree() (top []string, subs map[string][]string) {
	subs = map[string][]string{}
	for _, sec := range helpSections {
		for _, c := range sec.cmds {
			for _, n := range c.names {
				if n == "-" {
					continue
				}
				top = append(top, n)
				words := c.subs
				if c.syncs {
					words = slices.Concat(words, syncFlags)
				}
				if len(words) > 0 {
					subs[n] = words
				}
			}
		}
	}
	for _, a := range appRegistry.All() {
		top = append(top, a.Info().ID)
	}
	return append(top, "help"), subs
}

func writeCompletion(w io.Writer, shell string) error {
	top, subs := completionTree()
	words := strings.Join(top, " ")
	var b strings.Builder
	switch shell {
	case "zsh":
		b.WriteString("#compdef swrm\n\n_swrm() {\n  if (( CURRENT == 2 )); then\n    compadd -- " + words + "\n    return\n  fi\n  case $words[2] in\n")
		for _, n := range top {
			if s, ok := subs[n]; ok {
				b.WriteString("    " + n + ") compadd -- " + strings.Join(s, " ") + " ;;\n")
			}
		}
		// Autoloaded from fpath the file is _swrm's body: complete; sourced, register.
		b.WriteString("  esac\n}\n\nif [ \"$funcstack[1]\" = _swrm ]; then\n  _swrm \"$@\"\nelse\n  compdef _swrm swrm\nfi\n")
	case "bash":
		b.WriteString("_swrm() {\n  local cur=${COMP_WORDS[COMP_CWORD]}\n  if [ \"$COMP_CWORD\" -eq 1 ]; then\n    COMPREPLY=($(compgen -W \"" + words + "\" -- \"$cur\"))\n    return\n  fi\n  case ${COMP_WORDS[1]} in\n")
		for _, n := range top {
			if s, ok := subs[n]; ok {
				b.WriteString("    " + n + ") COMPREPLY=($(compgen -W \"" + strings.Join(s, " ") + "\" -- \"$cur\")) ;;\n")
			}
		}
		b.WriteString("  esac\n}\ncomplete -F _swrm swrm\n")
	case "fish":
		b.WriteString("complete -c swrm -f\ncomplete -c swrm -n __fish_use_subcommand -a '" + words + "'\n")
		for _, n := range top {
			if s, ok := subs[n]; ok {
				b.WriteString("complete -c swrm -n '__fish_seen_subcommand_from " + n + "' -a '" + strings.Join(s, " ") + "'\n")
			}
		}
	}
	_, err := io.WriteString(w, b.String())
	return err
}
