// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"go/ast"
	"go/token"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/tools/go/analysis"
)

// ClockAnalyzer bans direct time.Now() in non-test
// go/internal/reducer and go/internal/projector files (#12384).
// Those trees make lease, visibility, and backoff decisions that
// deterministic replay must be able to drive, so wall time comes
// from the injected internal/clock.Clock seam instead. Pre-existing
// call sites are ratcheted in baseline_clock.txt.
var ClockAnalyzer = &analysis.Analyzer{
	Name: "eshuclock",
	Doc: "reports direct time.Now() in internal/reducer and " +
		"internal/projector; use the injected internal/clock.Clock",
	Run: runClock,
}

func runClock(pass *analysis.Pass) (any, error) {
	for _, f := range pass.Files {
		path := pass.Fset.Position(f.Pos()).Filename
		if !clockScoped(path) {
			continue
		}
		aliases := timeAliases(f)
		if len(aliases) == 0 {
			continue
		}
		var hits []token.Pos
		ast.Inspect(f, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "Now" {
				return true
			}
			if id, ok := sel.X.(*ast.Ident); ok && aliases[id.Name] {
				hits = append(hits, sel.Pos())
			}
			return true
		})
		sort.Slice(hits, func(i, j int) bool { return hits[i] < hits[j] })
		for _, pos := range hits[excess(baselineClock[baselineKey(path)], len(hits)):] {
			pass.Report(analysis.Diagnostic{Pos: pos, Message: "direct time.Now() in reducer/projector code; " +
				"use the injected internal/clock.Clock (clock.System() at the composition root) so replay can drive time"})
		}
	}
	return nil, nil
}

func clockScoped(path string) bool {
	if skipCommon(path) {
		return false
	}
	return strings.Contains(path, "/internal/reducer/") ||
		strings.Contains(path, "/internal/projector/")
}

// timeAliases returns the local names under which file f imports the
// standard time package (explicit alias, or "time" itself).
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
