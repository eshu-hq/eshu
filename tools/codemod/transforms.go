// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codemod

import (
	"fmt"
	"go/ast"
	"strconv"
)

// ImportPath rewrites an import path Old to New, the shape a package move
// leaves behind. It matches the exact path element (import "old",
// import alias "old", import . "old") and rewrites only that element, so
// the local package name and any explicit alias survive the move.
type ImportPath struct {
	Old string
	New string
}

// Name implements Transform.
func (t ImportPath) Name() string { return "import-path:" + t.Old + ">" + t.New }

// check validates the endpoints before a rewrite runs.
func (t ImportPath) check() error {
	if t.Old == "" || t.New == "" {
		return fmt.Errorf("codemod: import-path endpoints must not be empty")
	}
	if t.Old == t.New {
		return fmt.Errorf("codemod: import-path endpoints are identical (%q)", t.Old)
	}
	return nil
}

// Apply implements Transform.
func (t ImportPath) Apply(file *ast.File) (bool, error) {
	if err := t.check(); err != nil {
		return false, err
	}
	changed := false
	for _, imp := range file.Imports {
		path, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			return false, fmt.Errorf("codemod: %s: unquote import %s: %w", t.Name(), imp.Path.Value, err)
		}
		if path != t.Old {
			continue
		}
		imp.Path.Value = strconv.Quote(t.New)
		changed = true
	}
	return changed, nil
}

// RenameCall rewrites selector calls Pkg.Old(...) to Pkg.New(...), the
// shape an API rename or signature migration leaves behind. It matches
// only selector expressions whose qualifier is the identifier Pkg, so
// other packages' methods of the same name are left alone. It matches by
// qualifier name only and does not resolve imports, so a local variable
// shadowing Pkg is rewritten too. Callers
// migrating an import at the same time should pair this with ImportPath.
type RenameCall struct {
	Pkg string
	Old string
	New string
}

// Name implements Transform.
func (t RenameCall) Name() string { return "rename-call:" + t.Pkg + "." + t.Old + ">" + t.New }

// Apply implements Transform.
func (t RenameCall) Apply(file *ast.File) (bool, error) {
	if t.Pkg == "" || t.Old == "" || t.New == "" {
		return false, fmt.Errorf("codemod: rename-call needs pkg, old and new selectors")
	}
	changed := false
	ast.Inspect(file, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != t.Old {
			return true
		}
		qual, ok := sel.X.(*ast.Ident)
		if !ok || qual.Name != t.Pkg {
			return true
		}
		sel.Sel.Name = t.New
		changed = true
		return true
	})
	return changed, nil
}
