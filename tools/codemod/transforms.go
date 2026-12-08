// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codemod

import (
	"fmt"
	"go/ast"
	"path"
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
// other packages' methods of the same name are left alone.
//
// The qualifier is resolved before anything is rewritten. A file that
// imports no package under the local name Pkg (an explicit alias, or the
// import path's final element with any /vN suffix stripped) is left
// untouched, and inside a file that does, a selector is skipped wherever
// a local declaration shadows Pkg: variables, parameters, results,
// receivers, short-variable declarations, and range, type-switch, and
// select bindings all count, with Go's declaration scoping (an
// initializer is still package scope; the binding starts after it).
// Resolution is syntactic (go/ast scope walk), not type-based: an
// unaliased import whose package clause name differs from its path's
// final element is not recognized and its calls are skipped, never
// misrewritten. Callers migrating an import at the same time should pair
// this with ImportPath.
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
	if !fileImportsPkg(file, t.Pkg) {
		return false, nil
	}
	w := &renameScope{pkg: t.Pkg, old: t.Old, new: t.New}
	w.push()
	w.bindFileScopeNames(file)
	for _, decl := range file.Decls {
		w.decl(decl)
	}
	w.pop()
	return w.changed, nil
}

// fileImportsPkg reports whether file imports a package whose local name
// is pkg: the explicit alias when one is written, otherwise the import
// path's final element, stepping over a /vN module-version suffix.
// Blank and dot imports bind no qualifier and never match.
func fileImportsPkg(file *ast.File, pkg string) bool {
	for _, imp := range file.Imports {
		if imp.Name != nil {
			if imp.Name.Name == pkg {
				return true
			}
			continue
		}
		p, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			continue
		}
		base := path.Base(p)
		if isVersionSuffix(base) {
			base = path.Base(path.Dir(p))
		}
		if base == pkg {
			return true
		}
	}
	return false
}

// isVersionSuffix reports whether s is a module major-version element
// such as v2 or v10.
func isVersionSuffix(s string) bool {
	if len(s) < 2 || s[0] != 'v' {
		return false
	}
	for _, c := range s[1:] {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}
