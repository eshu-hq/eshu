// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"fmt"
	"go/ast"
	"go/token"
	"strings"
)

// finding is one exported declaration whose doc comment is a placeholder.
type finding struct {
	File   string
	Line   int
	Name   string
	Reason string
}

// String formats the finding as "file:line: message" for the operator.
func (f finding) String() string {
	return fmt.Sprintf("%s:%d: exported %s has a filler doc comment: %s", f.File, f.Line, f.Name, f.Reason)
}

// checkFile returns a finding for every exported declaration in file whose doc
// comment is a placeholder and whose doc comment or name line satisfies
// touched. A declaration with no doc comment is not reported here; revive's
// exported rule owns that case. A method counts only when its receiver type is
// exported, the same scope revive uses.
func checkFile(fset *token.FileSet, file *ast.File, touched func(line int) bool) []finding {
	var out []finding
	add := func(doc *ast.CommentGroup, name *ast.Ident, group bool) {
		if doc == nil {
			return
		}
		start, end := fset.Position(doc.Pos()).Line, fset.Position(name.Pos()).Line
		if !anyLine(start, end, touched) {
			return
		}
		var raw []string
		for _, c := range doc.List {
			raw = append(raw, c.Text)
		}
		text, ident := strings.Join(raw, "\n"), name.Name
		if words := commentWords(text); group && len(words) > 0 {
			// A group comment names the group, not one member.
			ident = strings.TrimRight(words[0], ".,:;")
		}
		if reason := placeholderReason(ident, text); reason != "" {
			out = append(out, finding{File: fset.Position(name.Pos()).Filename, Line: end, Name: name.Name, Reason: reason})
		}
	}
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if d.Name.IsExported() && receiverExported(d) {
				add(d.Doc, d.Name, false)
			}
		case *ast.GenDecl:
			checkGenDecl(d, add)
		}
	}
	return out
}

// checkGenDecl applies add to the type, const, and var specs of d. A spec's
// own doc comment wins; otherwise the group doc comment is checked once,
// against the first exported name in the group.
func checkGenDecl(d *ast.GenDecl, add func(*ast.CommentGroup, *ast.Ident, bool)) {
	if d.Tok != token.TYPE && d.Tok != token.CONST && d.Tok != token.VAR {
		return
	}
	groupChecked := false
	for _, spec := range d.Specs {
		name, doc := specName(spec)
		if name == nil {
			continue
		}
		if doc != nil {
			add(doc, name, false)
		} else if d.Doc != nil && !groupChecked {
			groupChecked = true
			add(d.Doc, name, len(d.Specs) > 1)
		}
	}
}

// specName returns the first exported name of a type, const, or var spec and
// the spec's own doc comment.
func specName(spec ast.Spec) (*ast.Ident, *ast.CommentGroup) {
	switch s := spec.(type) {
	case *ast.TypeSpec:
		if s.Name.IsExported() {
			return s.Name, s.Doc
		}
	case *ast.ValueSpec:
		for _, n := range s.Names {
			if n.IsExported() {
				return n, s.Doc
			}
		}
	}
	return nil, nil
}

// receiverExported reports whether d is a plain function or a method on an
// exported type.
func receiverExported(d *ast.FuncDecl) bool {
	if d.Recv == nil || len(d.Recv.List) == 0 {
		return true
	}
	t := d.Recv.List[0].Type
	for {
		switch x := t.(type) {
		case *ast.StarExpr:
			t = x.X
		case *ast.IndexExpr:
			t = x.X
		case *ast.IndexListExpr:
			t = x.X
		case *ast.Ident:
			return x.IsExported()
		default:
			return false
		}
	}
}

// anyLine reports whether touched holds for any line in [start, end].
func anyLine(start, end int, touched func(int) bool) bool {
	for l := start; l <= end; l++ {
		if touched(l) {
			return true
		}
	}
	return false
}
