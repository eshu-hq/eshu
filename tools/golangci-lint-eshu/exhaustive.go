// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"fmt"
	"go/ast"
	"go/types"
	"sort"
	"strings"

	"golang.org/x/tools/go/analysis"
)

// ExhaustiveAnalyzer enforces strict exhaustiveness on switches over
// Eshu's closed domain enums (#12384): every declared member needs a
// case, and a default: branch does not excuse a missing one (the
// repo-wide exhaustive linter runs with
// default-signifies-exhaustive: true, which is right for open
// string switches but hides new enum members). Scoped to the typed
// enums below so the 149 path exclusions landscape is untouched.
// Non-test files only: _test.go files are exempt via skipCommon.
// Pre-existing partial switches are ratcheted in
// baseline_exhaustive.txt.
//
// queue.FailureRecord.FailureClass is an untyped string today, so
// there is no closed member set to check; the typed queue-adjacent
// enums (queue.WorkItemStatus, semanticqueue.Status/ProviderState,
// searchbench.FailureClass) carry the check instead.
var ExhaustiveAnalyzer = &analysis.Analyzer{
	Name: "eshuexhaustive",
	Doc: "reports switches in non-test files over closed Eshu domain " +
		"enums that miss a declared member, even when a default case is present",
	Run: runExhaustive,
}

var closedEnums = map[string]bool{
	"github.com/eshu-hq/eshu/go/internal/facts.FactKindTruthProfile":         true,
	"github.com/eshu-hq/eshu/go/internal/queue.WorkItemStatus":               true,
	"github.com/eshu-hq/eshu/go/internal/semanticqueue.Status":               true,
	"github.com/eshu-hq/eshu/go/internal/semanticqueue.ProviderState":        true,
	"github.com/eshu-hq/eshu/go/internal/searchbench.FailureClass":           true,
	"github.com/eshu-hq/eshu/go/internal/searchbench.Backend":                true,
	"github.com/eshu-hq/eshu/go/internal/searchbench.Mode":                   true,
	"github.com/eshu-hq/eshu/go/internal/searchbench.GateDecision":           true,
	"github.com/eshu-hq/eshu/go/internal/searchbench.RecommendationDecision": true,
}

func runExhaustive(pass *analysis.Pass) (any, error) {
	if pass.TypesInfo == nil {
		return nil, nil
	}
	for _, f := range pass.Files {
		path := pass.Fset.Position(f.Pos()).Filename
		if skipCommon(path) {
			continue
		}
		var diags []analysis.Diagnostic
		ast.Inspect(f, func(n ast.Node) bool {
			sw, ok := n.(*ast.SwitchStmt)
			if ok && sw.Tag != nil && sw.Body != nil {
				if d, bad := checkSwitch(pass, sw); bad {
					diags = append(diags, d)
				}
			}
			return true
		})
		sort.Slice(diags, func(i, j int) bool { return diags[i].Pos < diags[j].Pos })
		for _, d := range diags[excess(baselineExhaustive[baselineKey(path)], len(diags)):] {
			pass.Report(d)
		}
	}
	return nil, nil
}

func checkSwitch(pass *analysis.Pass, sw *ast.SwitchStmt) (analysis.Diagnostic, bool) {
	named := namedTagType(pass, sw.Tag)
	if named == nil || named.Obj() == nil || named.Obj().Pkg() == nil ||
		!closedEnums[named.Obj().Pkg().Path()+"."+named.Obj().Name()] {
		return analysis.Diagnostic{}, false
	}
	members := enumMembers(named)
	if len(members) == 0 {
		return analysis.Diagnostic{}, false
	}
	covered := map[string]bool{}
	for _, stmt := range sw.Body.List {
		clause, ok := stmt.(*ast.CaseClause)
		if !ok {
			continue
		}
		for _, expr := range clause.List {
			if tv, ok := pass.TypesInfo.Types[expr]; ok && tv.Value != nil {
				covered[tv.Value.String()] = true
			}
		}
	}
	var missing []string
	for value, name := range members {
		if !covered[value] {
			missing = append(missing, name)
		}
	}
	if len(missing) == 0 {
		return analysis.Diagnostic{}, false
	}
	sort.Strings(missing)
	return analysis.Diagnostic{
		Pos: sw.Pos(),
		Message: fmt.Sprintf("switch over %s.%s is missing cases: %s (a default case does not excuse a closed-enum member)",
			named.Obj().Pkg().Name(), named.Obj().Name(), strings.Join(missing, ", ")),
	}, true
}

// namedTagType resolves the switch tag's named type, unwrapping
// parentheses and conversions such as facts.FactKindTruthProfile(s).
func namedTagType(pass *analysis.Pass, tag ast.Expr) *types.Named {
	tv, ok := pass.TypesInfo.Types[tag]
	if !ok || tv.Type == nil {
		return nil
	}
	named, _ := tv.Type.(*types.Named)
	return named
}

// enumMembers maps each declared constant value of the named type to
// its constant name, read from the defining package's scope.
func enumMembers(named *types.Named) map[string]string {
	scope := named.Obj().Pkg().Scope()
	out := map[string]string{}
	for _, name := range scope.Names() {
		c, ok := scope.Lookup(name).(*types.Const)
		if !ok || c.Type() != named {
			continue
		}
		out[c.Val().String()] = name
	}
	return out
}
