// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"go/ast"
	"go/token"
	"os"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/tools/go/analysis"
)

// ClockAnalyzer bans direct time.Now() in non-test
// go/internal/reducer and go/internal/projector files (#12384).
// Those trees make lease, visibility, and backoff decisions that
// deterministic replay must be able to drive, so wall time comes
// from the injected internal/contract/clock.Clock seam instead. A dot-import
// of "time" in scope is itself a violation: it makes Now reachable
// without the time. selector the call-site scan keys on.
// Pre-existing call sites are identity-ratcheted in
// baseline_clock.txt.
var ClockAnalyzer = &analysis.Analyzer{
	Name: "eshuclock",
	Doc: "reports direct time.Now() in internal/reducer and " +
		"internal/projector; use the injected internal/contract/clock.Clock",
	Run: runClock,
}

const clockDiag = "direct time.Now() in reducer/projector code; " +
	"use the injected internal/contract/clock.Clock (clock.System() at the composition root) so replay can drive time"

func runClock(pass *analysis.Pass) (any, error) {
	for _, f := range pass.Files {
		path := pass.Fset.Position(f.Pos()).Filename
		if !clockScoped(path) {
			continue
		}
		if dot := dotTimeImport(f); dot.IsValid() {
			pass.Report(analysis.Diagnostic{Pos: dot, Message: "dot-import of \"time\" in reducer/projector code hides " +
				"time.Now() from call-site checks; import time normally and use the injected internal/contract/clock.Clock for wall time"})
		}
		src, _ := os.ReadFile(path)
		allowed := baselineClockIDs[baselineKey(path)]
		for _, h := range clockHits(pass.Fset, f, src) {
			if !allowed[h.id] {
				pass.Report(analysis.Diagnostic{Pos: h.pos, Message: clockDiag})
			}
		}
	}
	return nil, nil
}

// clockHits returns every direct time.Now occurrence in the file
// (selector form under any time alias, plus bare Now() calls when
// time is dot-imported), each keyed by enclosing function plus a
// hash of the enclosing statement's full normalized source span
// (see identity.go).
func clockHits(fset *token.FileSet, f *ast.File, src []byte) []hit {
	aliases := timeAliases(f)
	dot := dotTimeImport(f).IsValid()
	if len(aliases) == 0 && !dot {
		return nil
	}
	lines := sourceLines(src)
	ranges := funcRanges(f)
	spans := statementSpans(f)
	var out []hit
	ast.Inspect(f, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.SelectorExpr:
			if node.Sel.Name != "Now" {
				return true
			}
			if id, ok := node.X.(*ast.Ident); ok && aliases[id.Name] {
				out = append(out, hit{pos: node.Pos()})
			}
		case *ast.CallExpr:
			if dot {
				if id, ok := node.Fun.(*ast.Ident); ok && id.Name == "Now" {
					out = append(out, hit{pos: node.Pos()})
				}
			}
		}
		return true
	})
	sort.Slice(out, func(i, j int) bool { return out[i].pos < out[j].pos })
	for i := range out {
		text := enclosingSpanText(fset, src, spans, out[i].pos)
		if text == "" {
			// No statement or declaration encloses the call;
			// fall back to its carrying line.
			text = lineText(lines, fset.Position(out[i].pos).Line)
		}
		out[i].id = enclosingFunc(ranges, out[i].pos) + ":" + hashText(text)
	}
	return disambiguate(out)
}

func clockScoped(path string) bool {
	if skipCommon(path) {
		return false
	}
	return strings.Contains(path, "/internal/reducer/") ||
		strings.Contains(path, "/internal/projector/")
}

// timeAliases returns the local names under which file f imports
// the standard time package (explicit alias, or "time" itself).
// Dot and blank imports are handled by dotTimeImport.
func timeAliases(f *ast.File) map[string]bool {
	out := map[string]bool{}
	for _, imp := range f.Imports {
		p, err := strconv.Unquote(imp.Path.Value)
		if err != nil || p != "time" {
			continue
		}
		if imp.Name != nil {
			if imp.Name.Name != "." && imp.Name.Name != "_" {
				out[imp.Name.Name] = true
			}
			continue
		}
		out["time"] = true
	}
	return out
}

// dotTimeImport returns the position of a `. "time"` import, or
// token.NoPos when the file does not dot-import time.
func dotTimeImport(f *ast.File) token.Pos {
	for _, imp := range f.Imports {
		p, err := strconv.Unquote(imp.Path.Value)
		if err != nil || p != "time" {
			continue
		}
		if imp.Name != nil && imp.Name.Name == "." {
			return imp.Pos()
		}
	}
	return token.NoPos
}
