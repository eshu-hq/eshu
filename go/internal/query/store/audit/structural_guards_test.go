// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// The guards that hold structuralAnswers and mutationWrites to the matrix and
// the probes (the #10880 arbiter ruling on operator.repository_catalog.lookup).
// Each rule is a pure function so structural_guards_seeded_test.go can plant
// one failure of each.

// probedRun is what every store and handler probe recorded, once per test
// binary: the unpromoted union per capability and every recorded statement.
// The handler probes come from registeredProbeRuns, so the set is not driven
// again here.
type probedRun struct {
	used       map[string]audit.Used
	statements []canaryStatement
}

var probedOnce = sync.OnceValue(func() probedRun {
	run := probedRun{used: map[string]audit.Used{}}
	keep := func(capability, variant string, used audit.Used, statements []audit.Statement) {
		run.used[capability] = audit.Union(run.used[capability], used)
		for _, statement := range statements {
			run.statements = append(run.statements, canaryStatement{capability + " / " + variant, statement.SQL, statement.Args})
		}
	}
	for _, p := range probes() {
		recorder := &audit.Recorder{}
		p.run(context.Background(), recorder)
		keep(p.capability, p.variant, classifyStatements(recorder.Statements()...), recorder.Statements())
	}
	for _, r := range registeredProbeRuns() {
		keep(r.probe.capability, r.probe.variant, r.used, r.statements)
	}
	return run
})

// noAnswerProblems is G1: a probed capability fails when the union of all its
// store and handler probes, after its structural answers are promoted, names
// no store. Such a probe proves nothing about the stores the capability
// declares. readsAStoreProblem holds the per-capability rule, including the
// exemption for a no-store-probed [status_fixed] or [delegated] capability.
func noAnswerProblems(declared map[string][]string, noStore map[string]bool, entries []audit.StructuralAnswer, used map[string]audit.Used) []string {
	var problems []string
	for _, capability := range sortedKeys(used) {
		promoted := func() audit.Used { return audit.PromoteStructuralWith(entries, capability, used[capability]) }
		if problem := readsAStoreProblem(capability, declared[capability], noStore[capability], promoted); problem != "" {
			problems = append(problems, fmt.Sprintf("%s (structural reads: %v)", problem, sortedKeys(used[capability].Structural)))
		}
	}
	return problems
}

// structuralAnswerProblems is G2 and G3. G2 fails an entry with no reason,
// whose capability is not in the matrix, is waived, or is unprobed, whose table
// is not structural, or whose table no probe of the capability reads. G3 fails
// a probed capability that declares read_table:<T> for a structural T without
// an entry for T, and an entry whose capability does not declare the token.
func structuralAnswerProblems(entries []audit.StructuralAnswer, declared map[string][]string, waived map[string]bool, used map[string]audit.Used) []string {
	var problems []string
	has := map[[2]string]bool{}
	for _, entry := range entries {
		capability, table := entry.Capability(), entry.Table()
		has[[2]string{capability, table}] = true
		label := fmt.Sprintf("structural answer (%s, %s)", capability, table)
		stores, inMatrix := declared[capability]
		probed, isProbed := used[capability]
		switch {
		case strings.TrimSpace(entry.Reason()) == "":
			problems = append(problems, label+" has no reason")
		case !inMatrix:
			problems = append(problems, label+": the capability is not in the matrix")
		case waived[capability]:
			problems = append(problems, label+": the capability is waived; an entry needs a probe that reads the table")
		case !isProbed:
			problems = append(problems, label+": no probe drives the capability")
		case !audit.IsStructuralTable(table):
			problems = append(problems, label+": the table is not structural; a non-structural read already has its token")
		case probed.Structural[table] == "":
			problems = append(problems, label+": no probe of the capability reads the table; delete the entry")
		case !slices.Contains(stores, audit.ReadTablePrefix+table):
			problems = append(problems, label+": the capability does not declare "+audit.ReadTablePrefix+table)
		}
	}
	for _, capability := range sortedKeys(used) {
		if waived[capability] {
			continue
		}
		for _, store := range declared[capability] {
			table, ok := strings.CutPrefix(store, audit.ReadTablePrefix)
			if ok && audit.IsStructuralTable(table) && !has[[2]string{capability, table}] {
				problems = append(problems, fmt.Sprintf("%s declares %s, a structural table, with no structuralAnswers entry: "+
					"add one with a reason, or drop the token", capability, store))
			}
		}
	}
	return problems
}

// mutationPinProblems fails a pin with no reason and a pin no recorded
// statement exercises. AppliedTo reads only the SQL text, so each distinct
// text is checked once: the probes record the same few hundred texts
// thousands of times.
func mutationPinProblems(statements []canaryStatement, pins []audit.MutationWrite) []string {
	var texts []string
	seen := map[string]bool{}
	for _, s := range statements {
		if !seen[s.sql] {
			seen[s.sql] = true
			texts = append(texts, s.sql)
		}
	}
	var problems []string
	for _, pin := range pins {
		if strings.TrimSpace(pin.Reason()) == "" {
			problems = append(problems, fmt.Sprintf("mutation write %q (%s) has no reason", pin.Target(), pin.Statement()))
		}
		if !slices.ContainsFunc(texts, func(sql string) bool {
			return pin.AppliedTo(audit.Statement{SQL: sql})
		}) {
			problems = append(problems, fmt.Sprintf("mutation write %q (%s) is no longer exercised: delete the mutationWrites entry",
				pin.Target(), pin.Statement()))
		}
	}
	return problems
}

func waivedCapabilities(t *testing.T) map[string]bool {
	t.Helper()
	out := map[string]bool{}
	for _, capability := range readWaivers(t, "probe-waivers.txt") {
		out[capability] = true
	}
	return out
}

func TestStructuralAnswersMatchTheMatrixAndTheProbes(t *testing.T) {
	run := probedOnce()
	for _, problem := range structuralAnswerProblems(audit.StructuralAnswers(), declaredStores(t), waivedCapabilities(t), run.used) {
		t.Error(problem)
	}
}

func TestEveryMutationWritePinIsExercised(t *testing.T) {
	for _, problem := range mutationPinProblems(probedOnce().statements, audit.MutationWrites()) {
		t.Error(problem)
	}
}

// declarationComparisonProblems is the choke-point guard: in the given test
// sources, an audit.Undeclared call whose declaration is anything but nil or a
// composite literal bypasses UndeclaredFor and so the structural answers. A
// declaration held in a variable or a field (declared[capability], a variable
// assigned from declaredStores, a correction asserted equal to the matrix)
// cannot be told apart from a matrix declaration by its syntax, so every such
// comparison goes through UndeclaredFor; a classifier case with no capability
// passes the empty capability, which promotes nothing. Only a literal written
// at the call is left to Undeclared.
func declarationComparisonProblems(fset *token.FileSet, files map[string]*ast.File) []string {
	var problems []string
	for _, name := range sortedKeys(files) {
		ast.Inspect(files[name], func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) == 0 {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "Undeclared" {
				return true
			}
			if pkg, isIdent := sel.X.(*ast.Ident); !isIdent || pkg.Name != "audit" {
				return true
			}
			switch arg := call.Args[0].(type) {
			case *ast.CompositeLit:
				return true
			case *ast.Ident:
				if arg.Name == "nil" {
					return true
				}
			}
			problems = append(problems, fmt.Sprintf("%s: audit.Undeclared compares a declaration that is not a literal; use audit.UndeclaredFor",
				fset.Position(call.Pos())))
			return true
		})
	}
	return problems
}

func TestEveryDeclarationComparisonPromotesStructuralAnswers(t *testing.T) {
	paths, err := filepath.Glob("*_test.go")
	if err != nil || len(paths) == 0 {
		t.Fatalf("no test files: %v", err)
	}
	fset := token.NewFileSet()
	files := map[string]*ast.File{}
	for _, path := range paths {
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		files[path] = file
	}
	for _, problem := range declarationComparisonProblems(fset, files) {
		t.Error(problem)
	}
}
