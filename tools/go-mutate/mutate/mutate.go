// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutate

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"strconv"
	"strings"
)

// Operator classes reported by Sites. Each maps to one syntactic flip:
// cond swaps a comparison, logic swaps &&/||, bool flips a literal,
// arith swaps an arithmetic operator, errwrap downgrades a %w verb to %v.
const (
	OpCond    = "cond"
	OpLogic   = "logic"
	OpBool    = "bool"
	OpArith   = "arith"
	OpErrWrap = "errwrap"
)

// Site is one mutation opportunity. Line and Col are 1-based source
// positions; ID renders as line:col:OP, the stable address Apply takes.
type Site struct {
	File string
	Line int
	Col  int
	Op   string
	Desc string
}

// ID returns the stable address of the site.
func (s Site) ID() string {
	return fmt.Sprintf("%d:%d:%s", s.Line, s.Col, s.Op)
}

// String renders the site the way the verifier and baseline record it.
func (s Site) String() string {
	return fmt.Sprintf("%s:%s: %s", s.File, s.ID(), s.Desc)
}

// condFlip maps each comparison to its negation.
var condFlip = map[token.Token]token.Token{
	token.EQL: token.NEQ,
	token.NEQ: token.EQL,
	token.LSS: token.GEQ,
	token.GEQ: token.LSS,
	token.GTR: token.LEQ,
	token.LEQ: token.GTR,
}

// logicFlip swaps conjunction and disjunction.
var logicFlip = map[token.Token]token.Token{
	token.LAND: token.LOR,
	token.LOR:  token.LAND,
}

// arithFlip swaps each arithmetic operator with its most likely to be
// distinguished partner.
var arithFlip = map[token.Token]token.Token{
	token.ADD: token.SUB,
	token.SUB: token.ADD,
	token.MUL: token.QUO,
	token.QUO: token.MUL,
	token.REM: token.QUO,
}

// Sites parses src (a single .go file) and returns every mutation site
// whose line is in changed, in source order. A nil changed map disables
// line filtering and returns every site.
func Sites(filename string, src []byte, changed map[int]bool) ([]Site, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, filename, src, parser.ParseComments)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", filename, err)
	}
	var sites []Site
	take := func(pos token.Pos) (int, int, bool) {
		p := fset.Position(pos)
		if changed != nil && !changed[p.Line] {
			return 0, 0, false
		}
		return p.Line, p.Column, true
	}
	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.BinaryExpr:
			op := ""
			if _, ok := condFlip[n.Op]; ok {
				op = OpCond
			} else if _, ok := logicFlip[n.Op]; ok {
				op = OpLogic
			} else if _, ok := arithFlip[n.Op]; ok {
				op = OpArith
			}
			if op == OpArith && n.Op == token.ADD && (isStringish(n.X) || isStringish(n.Y)) {
				// + is the only arithmetic operator valid on strings, and
				// its SUB flip never type-checks there, so the mutant
				// cannot build and would only report INVALID. Skip the
				// site instead of emitting an unkillable mutant.
				return true
			}
			if op == "" {
				return true
			}
			line, col, ok := take(n.OpPos)
			if !ok {
				return true
			}
			sites = append(sites, Site{
				File: filename, Line: line, Col: col, Op: op,
				Desc: fmt.Sprintf("%s -> %s", n.Op, flipName(n.Op, op)),
			})
		case *ast.Ident:
			if n.Name != "true" && n.Name != "false" {
				return true
			}
			line, col, ok := take(n.Pos())
			if !ok {
				return true
			}
			other := "false"
			if n.Name == "false" {
				other = "true"
			}
			sites = append(sites, Site{
				File: filename, Line: line, Col: col, Op: OpBool,
				Desc: fmt.Sprintf("%s -> %s", n.Name, other),
			})
		case *ast.CallExpr:
			sel, ok := n.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "Errorf" {
				return true
			}
			if len(n.Args) == 0 {
				return true
			}
			lit, ok := n.Args[0].(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			val, err := strconv.Unquote(lit.Value)
			if err != nil || !strings.Contains(val, "%w") {
				return true
			}
			line, col, ok := take(lit.Pos())
			if !ok {
				return true
			}
			sites = append(sites, Site{
				File: filename, Line: line, Col: col, Op: OpErrWrap,
				Desc: "%w -> %v (drop error chain)",
			})
		}
		return true
	})
	return sites, nil
}

// isStringish reports whether expr is syntactically a string expression:
// a string literal, a parenthesized stringish expression, or a +
// concatenation tree containing one. It is deliberately conservative —
// identifiers and calls are not assumed strings — so numeric additions
// still mutate; only literal-anchored concatenations skip.
func isStringish(expr ast.Expr) bool {
	switch e := expr.(type) {
	case *ast.BasicLit:
		return e.Kind == token.STRING
	case *ast.ParenExpr:
		return isStringish(e.X)
	case *ast.BinaryExpr:
		return e.Op == token.ADD && (isStringish(e.X) || isStringish(e.Y))
	default:
		return false
	}
}

// flipName names the operator a site rewrites to, for human-readable Desc.
func flipName(op token.Token, class string) string {
	switch class {
	case OpCond:
		return condFlip[op].String()
	case OpLogic:
		return logicFlip[op].String()
	case OpArith:
		return arithFlip[op].String()
	}
	return "?"
}

// Apply parses src, rewrites exactly the site addressed by id
// (line:col:OP as rendered by Site.ID), and returns the gofmt-formatted
// file. Comments are parsed and printed with the file, so //go:build
// constraints and //go:embed directives survive the rewrite. An unknown
// id or unparseable source is an error, never a no-op.
func Apply(filename string, src []byte, id string) ([]byte, error) {
	parts := strings.Split(id, ":")
	if len(parts) != 3 {
		return nil, fmt.Errorf("malformed site id %q: want line:col:OP", id)
	}
	line, err := strconv.Atoi(parts[0])
	if err != nil {
		return nil, fmt.Errorf("malformed site id %q: %w", id, err)
	}
	col, err := strconv.Atoi(parts[1])
	if err != nil {
		return nil, fmt.Errorf("malformed site id %q: %w", id, err)
	}
	op := parts[2]
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, filename, src, parser.ParseComments)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", filename, err)
	}
	applied := false
	ast.Inspect(f, func(n ast.Node) bool {
		if applied {
			return false
		}
		switch n := n.(type) {
		case *ast.BinaryExpr:
			if !matchOp(n.Op, op) {
				return true
			}
			if at(fset, n.OpPos, line, col) {
				n.Op = flipped(n.Op, op)
				applied = true
				return false
			}
		case *ast.Ident:
			if op != OpBool || (n.Name != "true" && n.Name != "false") {
				return true
			}
			if at(fset, n.Pos(), line, col) {
				if n.Name == "true" {
					n.Name = "false"
				} else {
					n.Name = "true"
				}
				applied = true
				return false
			}
		case *ast.CallExpr:
			if op != OpErrWrap {
				return true
			}
			sel, ok := n.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "Errorf" || len(n.Args) == 0 {
				return true
			}
			lit, ok := n.Args[0].(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			if at(fset, lit.Pos(), line, col) {
				val, err := strconv.Unquote(lit.Value)
				if err != nil || !strings.Contains(val, "%w") {
					return true
				}
				lit.Value = strconv.Quote(strings.ReplaceAll(val, "%w", "%v"))
				applied = true
				return false
			}
		}
		return true
	})
	if !applied {
		return nil, fmt.Errorf("site %q not found in %s", id, filename)
	}
	var buf bytes.Buffer
	if err := format.Node(&buf, fset, f); err != nil {
		return nil, fmt.Errorf("format %s: %w", filename, err)
	}
	return buf.Bytes(), nil
}

// matchOp reports whether token op belongs to operator class class.
func matchOp(op token.Token, class string) bool {
	switch class {
	case OpCond:
		_, ok := condFlip[op]
		return ok
	case OpLogic:
		_, ok := logicFlip[op]
		return ok
	case OpArith:
		_, ok := arithFlip[op]
		return ok
	}
	return false
}

// flipped returns the mutated operator for class.
func flipped(op token.Token, class string) token.Token {
	switch class {
	case OpCond:
		return condFlip[op]
	case OpLogic:
		return logicFlip[op]
	case OpArith:
		return arithFlip[op]
	}
	return op
}

// at reports whether pos renders as 1-based line:col.
func at(fset *token.FileSet, pos token.Pos, line, col int) bool {
	p := fset.Position(pos)
	return p.Line == line && p.Column == col
}
