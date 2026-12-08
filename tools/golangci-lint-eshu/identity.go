// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"go/ast"
	"go/token"
	"sort"
	"strconv"
	"strings"
)

// hit is one violation occurrence with its call-site identity.
type hit struct {
	pos token.Pos
	id  string
}

// Call-site identity (#12384): the ratchet guarantees non-growth
// of the excused identity multiset, nothing more. A baseline entry
// names WHICH violation it excuses, not how many a file may hold.
// The identity is the enclosing function plus a hash of the full
// normalized source span of the enclosing statement:
//
//	clock:  <func>:<hash(enclosing statement)>
//	nolint: <func>:<linters>:<hash(suppressed statement)>
//
// The enclosing statement is the innermost non-block statement
// containing the violation (for a clock call in an if/for
// condition that is the whole if/for statement; an init clause is
// its own statement). When no statement encloses the position — a
// package-level initializer, or a //nolint on a declaration — the
// span is the enclosing declaration header or spec instead, and
// failing that, the carrying (suppressed) line.
//
// Function literals are suffixed with their ordinal within the
// enclosing declaration (Outer/func#1, Outer/func#2, ... in source
// order), so closures never share a name. An identity-ratcheted
// violation reports if and only if its identity — enclosing
// function (function literals suffixed with their ordinal within
// the enclosing declaration; <file> at package scope), plus a
// hash of the innermost enclosing statement's full normalized
// source span (for eshunolint, also the directive's linter list),
// plus a repeat ordinal for exact repeats in one file — is absent
// from that file's baseline. Existing code stays green, a new file
// starts empty, and any net addition, any violation in a different
// function or, while the surrounding literals are unchanged, a
// different closure, and any violation whose innermost statement
// text differs from every baselined one in that function reports —
// even at net-zero total count. Line numbers never enter an
// identity, so unrelated edits that shift lines keep entries
// valid. A hash of the single carrying line was NOT enough:
// Handle in workload_materialization_handler.go carries ten
// byte-identical `time.Now().UTC(),` argument lines in ten
// different statements, and a line hash let a new one inherit a
// deleted twin's entry.
//
// By construction, an edit that preserves a file's identity
// multiset passes, including: deleting a baselined violation and
// adding a new one in the same function whose innermost statement
// is textually identical to the deleted one's, at any placement
// the identity does not capture (elsewhere in straight-line code,
// inside a branch or loop body, or, for a clock call, as the
// identical init clause of a new if/for); and a violation in a
// function literal that is deleted and recreated at the same
// literal ordinal carrying a textually identical innermost
// statement. (For a clock call in an if/for CONDITION, the
// innermost statement is the whole compound statement, so that
// placement changes the identity.) No position-free content
// identity can distinguish such a recreated violation from one
// that stayed; the ratchet bounds the excused debt's size and
// statement-level shape per function, and PR review — which sees
// both the diff and any baseline change — is the control for
// deliberate churn.

// sourceLines splits file bytes into lines (1-indexed via the
// fileset's line numbers).
func sourceLines(src []byte) []string {
	return strings.Split(string(src), "\n")
}

// lineText returns the 1-based source line, or "" when out of range.
func lineText(lines []string, line int) string {
	if line < 1 || line > len(lines) {
		return ""
	}
	return lines[line-1]
}

// hashText normalizes every whitespace run to one space and
// returns a short stable hash of the text (a statement span or a
// single line). Normalization makes the hash indifferent to line
// shifts, re-indentation, and line wrapping.
func hashText(s string) string {
	norm := strings.Join(strings.Fields(s), " ")
	sum := sha256.Sum256([]byte(norm))
	return hex.EncodeToString(sum[:])[:12]
}

// disambiguate suffixes repeated base identities within one file
// with their 1-based occurrence ordinal (#2, #3, ...), so two
// textually identical violations never share one baseline entry.
// Hits must be in source order.
func disambiguate(hits []hit) []hit {
	seen := map[string]int{}
	for i := range hits {
		seen[hits[i].id]++
		if n := seen[hits[i].id]; n > 1 {
			hits[i].id += "#" + strconv.Itoa(n)
		}
	}
	return hits
}

type rangeName struct {
	lo, hi token.Pos
	name   string
}

// funcRanges enumerates every function body in the file with a
// stable display name: "Recv.Method", "Func", or — for literals —
// the enclosing declaration's name plus "/func#N", where N is the
// literal's 1-based ordinal among the literals of that declaration
// in source order (file scope counts as one declaration). Two
// sibling closures therefore never share a name.
func funcRanges(f *ast.File) []rangeName {
	var decls []rangeName
	var lits []rangeName
	ast.Inspect(f, func(n ast.Node) bool {
		switch fn := n.(type) {
		case *ast.FuncDecl:
			decls = append(decls, rangeName{fn.Pos(), fn.End(), funcDeclName(fn)})
		case *ast.FuncLit:
			lits = append(lits, rangeName{fn.Pos(), fn.End(), ""})
		}
		return true
	})
	sort.Slice(lits, func(i, j int) bool { return lits[i].lo < lits[j].lo })
	count := map[token.Pos]int{} // enclosing decl Pos (0 = file) -> literals so far
	for i := range lits {
		decl := rangeName{0, 0, "<file>"}
		bestSpan := token.Pos(1<<62 - 1)
		for _, d := range decls {
			if lits[i].lo < d.lo || lits[i].lo >= d.hi {
				continue
			}
			if span := d.hi - d.lo; span < bestSpan {
				decl, bestSpan = d, span
			}
		}
		count[decl.lo]++
		lits[i].name = decl.name + "/func#" + strconv.Itoa(count[decl.lo])
	}
	return append(decls, lits...)
}

// enclosingFunc returns the display name of the innermost function
// containing pos, or "<file>" for package-scope initializers.
func enclosingFunc(ranges []rangeName, pos token.Pos) string {
	name := "<file>"
	span := token.Pos(1<<62 - 1)
	for _, r := range ranges {
		if pos < r.lo || pos >= r.hi {
			continue
		}
		if s := r.hi - r.lo; s < span {
			name, span = r.name, s
		}
	}
	return name
}

// spanRange is one candidate identity span (a statement, or a
// declaration header/spec standing in for one).
type spanRange struct {
	lo, hi token.Pos
}

// statementSpans enumerates the identity-span candidates of a
// file: every non-block statement, plus declaration headers and
// specs for positions no statement encloses. A FuncDecl candidate
// ends at its signature: a directive on the declaration line
// suppresses the header, and hashing the body would re-baseline it
// on any body edit (positions inside the body match a statement
// first anyway, being strictly smaller).
func statementSpans(f *ast.File) []spanRange {
	var out []spanRange
	ast.Inspect(f, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.BlockStmt:
			// A block is never the innermost statement of a
			// violation inside it; excluding it keeps brace-only
			// anchors falling through to the enclosing statement.
		case ast.Stmt:
			out = append(out, spanRange{node.Pos(), node.End()})
		case *ast.FuncDecl:
			hi := node.End()
			if node.Body != nil {
				hi = node.Type.End()
			}
			out = append(out, spanRange{node.Pos(), hi})
		case *ast.GenDecl:
			out = append(out, spanRange{node.Pos(), node.End()})
		case *ast.ValueSpec:
			out = append(out, spanRange{node.Pos(), node.End()})
		case *ast.TypeSpec:
			out = append(out, spanRange{node.Pos(), node.End()})
		case *ast.ImportSpec:
			out = append(out, spanRange{node.Pos(), node.End()})
		}
		return true
	})
	return out
}

// enclosingSpanText returns the source text of the smallest
// candidate span containing pos, or "" when none contains it.
func enclosingSpanText(fset *token.FileSet, src []byte, spans []spanRange, pos token.Pos) string {
	best := spanRange{}
	bestSize := token.Pos(1<<62 - 1)
	for _, s := range spans {
		if pos < s.lo || pos >= s.hi {
			continue
		}
		if size := s.hi - s.lo; size < bestSize {
			best, bestSize = s, size
		}
	}
	if bestSize == token.Pos(1<<62-1) {
		return ""
	}
	lo := fset.PositionFor(best.lo, false).Offset
	hi := fset.PositionFor(best.hi, false).Offset
	if lo < 0 || hi < lo || hi > len(src) {
		return ""
	}
	return string(src[lo:hi])
}

func funcDeclName(fn *ast.FuncDecl) string {
	if fn.Recv == nil || len(fn.Recv.List) == 0 {
		return fn.Name.Name
	}
	return recvTypeName(fn.Recv.List[0].Type) + "." + fn.Name.Name
}

func recvTypeName(expr ast.Expr) string {
	switch t := expr.(type) {
	case *ast.StarExpr:
		return recvTypeName(t.X)
	case *ast.Ident:
		return t.Name
	case *ast.IndexExpr:
		return recvTypeName(t.X)
	case *ast.IndexListExpr:
		return recvTypeName(t.X)
	default:
		return "<recv>"
	}
}
