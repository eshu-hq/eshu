// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"go/ast"
	"go/token"
	"strconv"
	"strings"
)

// hit is one violation occurrence with its call-site identity.
type hit struct {
	pos token.Pos
	id  string
}

// Call-site identity (#12384 B1): a baseline entry names WHICH
// violation it excuses, not how many a file may hold. The identity
// is the enclosing function plus a hash of the normalized source
// line carrying the violation (nolint: the directive's linters plus
// a hash of the code line it suppresses). Line numbers never enter
// the identity, so unrelated edits that shift lines keep an entry
// valid, while a brand-new violation — different function,
// different line text, or one more copy of an identical line —
// carries an identity no baseline entry matches and reports even
// when the file's violation count is unchanged.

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

// hashLine normalizes whitespace and returns a short stable hash of
// a source line.
func hashLine(s string) string {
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

// funcRanges enumerates every function body in the file with a
// stable display name: "Recv.Method", "Func", or an enclosing name
// plus "/func()" for literals.
func funcRanges(f *ast.File) []rangeName {
	var out []rangeName
	ast.Inspect(f, func(n ast.Node) bool {
		switch fn := n.(type) {
		case *ast.FuncDecl:
			out = append(out, rangeName{fn.Pos(), fn.End(), funcDeclName(fn)})
		case *ast.FuncLit:
			out = append(out, rangeName{fn.Pos(), fn.End(), ""})
		}
		return true
	})
	// Name literals after their innermost enclosing declaration.
	for i := range out {
		if out[i].name != "" {
			continue
		}
		best := "<file>"
		bestSpan := token.Pos(1<<62 - 1)
		for _, r := range out {
			if r.name == "" || r.lo >= out[i].lo || r.hi <= out[i].lo {
				continue
			}
			if span := r.hi - r.lo; span < bestSpan {
				best, bestSpan = r.name, span
			}
		}
		out[i].name = best + "/func()"
	}
	return out
}

type rangeName struct {
	lo, hi token.Pos
	name   string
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
