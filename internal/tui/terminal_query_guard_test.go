// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

// lipgloss.HasDarkBackground() queries the terminal over stdin. Called anywhere
// bubbletea is already reading input, that query competes for the reply and
// deadlocks: the alt screen opens and then nothing paints, with no error. It is
// asked once in NewTheme, before the program starts.
//
// This is cheap to encode and the failure mode is expensive to diagnose, so
// the rule is a test rather than a comment. It walks the AST rather than
// grepping, so the comments that warn about the symbol can go on naming it.
func TestTerminalIsQueriedOnlyByTheTheme(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}

	var offenders []string
	fset := token.NewFileSet()
	err = filepath.WalkDir(filepath.Join(root, "internal"), func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || filepath.Base(path) == "theme.go" {
			return nil
		}
		// Comments are dropped: only real identifiers reach the AST.
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		ast.Inspect(f, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "HasDarkBackground" {
				return true
			}
			rel, _ := filepath.Rel(root, path)
			offenders = append(offenders, rel+":"+fset.Position(sel.Pos()).String())
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(offenders) > 0 {
		t.Errorf("HasDarkBackground deadlocks against bubbletea's input reader; "+
			"NewTheme asks once, before the program starts. Found at: %v", offenders)
	}
}
