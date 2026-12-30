// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"go/ast"
	"go/constant"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/tools/go/packages"

	"github.com/eshu-hq/eshu/go/internal/scope"
)

// terminalFailureGaugeName is the gauge whose failure_class label the operator
// docs bound in prose. A doc unit that names it and counts "bounded classes" is
// a statement of the label bound.
const terminalFailureGaugeName = "eshu_runtime_coordinator_collector_terminal_failure_instances"

// failureClassBoundDocs are the operator docs that state the failure_class
// label bound in prose, keyed by path relative to this package directory. The
// test reads each one, so both are lockstep test inputs
// (specs/baselines/ci-docs-lockstep-paths.txt): editing either doc alone must still run
// this test. The value marks the doc that also spells out how the bounded
// classes split (shared by every kind, written by the extension host, added by
// first-party kinds), so a doc that states only the totals is not forced to
// restate the split.
var failureClassBoundDocs = map[string]bool{
	"../../../../docs/public/reference/telemetry/metrics.md":                         true,
	"../../../../docs/internal/observability/telemetry-coverage-runtime-surfaces.md": false,
}

// sdkFailureClassSets holds the unexported failure-class sets read from the
// pinned SDK package source (eshu-sdk#143 AC3). The sets moved to
// runtimecontract/status/collector, so core reads them from the AST of the
// exact module version go.mod pins instead of weakening these lockstep tests.
type sdkFailureClassSets struct {
	common        []string
	extensionHost []string
	kind          map[string][]string
	pattern       string
}

// loadSDKFailureClassSets parses terminal_failure_classes.go from the pinned
// SDK collector package (hermetic from the module cache via go/packages) and
// evaluates its string-slice and per-kind map literals.
func loadSDKFailureClassSets(t *testing.T) sdkFailureClassSets {
	t.Helper()
	loaded, err := packages.Load(&packages.Config{
		Mode: packages.NeedName | packages.NeedFiles | packages.NeedTypes,
		Dir:  ".",
		Env:  append(os.Environ(), "GOWORK=off"),
	}, "github.com/eshu-hq/eshu-sdk/runtimecontract/status/collector",
		"github.com/eshu-hq/eshu-sdk/runtimecontract/scope")
	if err != nil {
		t.Fatalf("load SDK packages: %v", err)
	}
	var collectorPkg, scopePkg *packages.Package
	for _, pkg := range loaded {
		if len(pkg.Errors) > 0 {
			t.Fatalf("load SDK packages: %v", pkg.Errors)
		}
		if strings.HasSuffix(pkg.PkgPath, "status/collector") {
			collectorPkg = pkg
		}
		if strings.HasSuffix(pkg.PkgPath, "runtimecontract/scope") {
			scopePkg = pkg
		}
	}
	if collectorPkg == nil || scopePkg == nil {
		t.Fatalf("SDK packages not loaded: %v", loaded)
	}
	scopeConsts := map[string]string{}
	for _, name := range scopePkg.Types.Scope().Names() {
		if c, ok := scopePkg.Types.Scope().Lookup(name).(*types.Const); ok && c.Val().Kind() == constant.String {
			scopeConsts[name] = constant.StringVal(c.Val())
		}
	}
	var srcFile string
	for _, f := range collectorPkg.GoFiles {
		if filepath.Base(f) == "terminal_failure_classes.go" {
			srcFile = f
		}
	}
	if srcFile == "" {
		t.Fatal("terminal_failure_classes.go not found in pinned SDK collector package")
	}
	file, err := parser.ParseFile(token.NewFileSet(), srcFile, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", srcFile, err)
	}
	vars := map[string]ast.Expr{}
	for _, decl := range file.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.VAR {
			continue
		}
		for _, spec := range gd.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if ok && len(vs.Names) == 1 && len(vs.Values) == 1 {
				vars[vs.Names[0].Name] = vs.Values[0]
			}
		}
	}
	var evalSlice func(ast.Expr) []string
	evalSlice = func(expr ast.Expr) []string {
		switch e := expr.(type) {
		case *ast.CompositeLit:
			var out []string
			for _, elt := range e.Elts {
				if lit, ok := elt.(*ast.BasicLit); ok {
					v, _ := strconv.Unquote(lit.Value)
					out = append(out, v)
				}
			}
			return out
		case *ast.Ident:
			if target, ok := vars[e.Name]; ok {
				return evalSlice(target)
			}
		case *ast.CallExpr:
			if sel, ok := e.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Clone" && len(e.Args) == 1 {
				return evalSlice(e.Args[0])
			}
			if id, ok := e.Fun.(*ast.Ident); ok && id.Name == "append" && len(e.Args) >= 1 {
				out := evalSlice(e.Args[0])
				for _, arg := range e.Args[1:] {
					if lit, ok := arg.(*ast.BasicLit); ok {
						v, _ := strconv.Unquote(lit.Value)
						out = append(out, v)
					}
				}
				return out
			}
		}
		t.Fatalf("unsupported failure-class expression %T in pinned SDK source", expr)
		return nil
	}
	sets := sdkFailureClassSets{kind: map[string][]string{}}
	if expr, ok := vars["commonFailureClasses"]; ok {
		sets.common = evalSlice(expr)
	}
	if expr, ok := vars["extensionHostFailureClasses"]; ok {
		sets.extensionHost = evalSlice(expr)
	}
	if expr, ok := vars["kindFailureClasses"]; ok {
		if lit, ok := expr.(*ast.CompositeLit); ok {
			for _, elt := range lit.Elts {
				kv, ok := elt.(*ast.KeyValueExpr)
				if !ok {
					continue
				}
				call, ok := kv.Key.(*ast.CallExpr)
				if !ok || len(call.Args) != 1 {
					t.Fatalf("unsupported kindFailureClasses key %T", kv.Key)
				}
				sel, ok := call.Args[0].(*ast.SelectorExpr)
				if !ok {
					t.Fatalf("unsupported kindFailureClasses key arg %T", call.Args[0])
				}
				kind, ok := scopeConsts[sel.Sel.Name]
				if !ok {
					t.Fatalf("scope constant %s not found in pinned SDK scope package", sel.Sel.Name)
				}
				sets.kind[kind] = evalSlice(kv.Value)
			}
		}
	}
	if expr, ok := vars["extensionFailureClassPattern"]; ok {
		if call, ok := expr.(*ast.CallExpr); ok && len(call.Args) == 1 {
			if lit, ok := call.Args[0].(*ast.BasicLit); ok {
				sets.pattern, _ = strconv.Unquote(lit.Value)
			}
		}
	}
	if len(sets.common) == 0 || len(sets.extensionHost) == 0 || len(sets.kind) == 0 || sets.pattern == "" {
		t.Fatalf("incomplete failure-class sets read from pinned SDK: %+v", sets)
	}
	return sets
}

// kindOwnFailureClassCount counts the distinct classes that first-party kinds
// add beyond the common and extension host classes.
func kindOwnFailureClassCount(sets sdkFailureClassSets) int {
	shared := make(map[string]struct{})
	for _, class := range sets.common {
		shared[class] = struct{}{}
	}
	for _, class := range sets.extensionHost {
		shared[class] = struct{}{}
	}
	own := make(map[string]struct{})
	for _, classes := range sets.kind {
		for _, class := range classes {
			if _, ok := shared[class]; !ok {
				own[class] = struct{}{}
			}
		}
	}
	return len(own)
}

// failureClassBoundUnits returns the prose paragraphs and table rows of doc that
// name the terminal-failure gauge and count its bounded classes. Whitespace is
// collapsed, so a phrase the doc wraps across lines still matches.
func failureClassBoundUnits(doc string) []string {
	var units []string
	var paragraph []string
	flush := func() {
		if len(paragraph) > 0 {
			units = append(units, strings.Join(strings.Fields(strings.Join(paragraph, " ")), " "))
			paragraph = nil
		}
	}
	for _, line := range strings.Split(doc, "\n") {
		switch {
		case strings.TrimSpace(line) == "":
			flush()
		case strings.HasPrefix(line, "|"):
			flush()
			units = append(units, strings.Join(strings.Fields(line), " "))
		default:
			paragraph = append(paragraph, line)
		}
	}
	flush()
	var statements []string
	for _, unit := range units {
		if strings.Contains(unit, terminalFailureGaugeName) && strings.Contains(unit, "bounded classes") {
			statements = append(statements, unit)
		}
	}
	return statements
}

// TestTerminalFailureDocCountsMatchTheCode ties the class counts the operator
// docs state for the failure_class label to the code (eshu-hq/eshu#10746). The
// hand-written counts drifted twice: a doc said the label takes 51 values when
// BoundedFailureClasses() holds 51 and the label adds unknown, and another still
// counted the classes before the last additions. Every figure is derived here,
// so adding a class fails this test until the docs are updated with it.
func TestTerminalFailureDocCountsMatchTheCode(t *testing.T) {
	t.Parallel()
	sets := loadSDKFailureClassSets(t)
	bounded := len(BoundedFailureClasses())
	own := kindOwnFailureClassCount(sets)
	if got := len(sets.common) + len(sets.extensionHost) + own + 1; got != bounded {
		t.Fatalf("common %d + extension host %d + first-party %d + extension_defined 1 = %d, want %d: "+
			"the class sets overlap, so the split the docs state cannot add up",
			len(sets.common), len(sets.extensionHost), own, got, bounded)
	}
	checks := []struct {
		name        string
		pattern     *regexp.Regexp
		want        int
		splitOnly   bool
		explanation string
	}{
		{
			"bounded classes", regexp.MustCompile(`(\d+) bounded classes`), bounded, false,
			"len(BoundedFailureClasses())",
		},
		// The label also takes UnknownFailureToken, which BoundedFailureClasses excludes.
		{
			"label values", regexp.MustCompile(`at most (\d+) values`), bounded + 1, false,
			"len(BoundedFailureClasses()) plus " + UnknownFailureToken,
		},
		{
			"classes every kind shares", regexp.MustCompile(`(\d+) classes every kind shares`),
			len(sets.common), true, "len(commonFailureClasses)",
		},
		{
			"classes the extension host writes", regexp.MustCompile(`(\d+) the extension host writes`),
			len(sets.extensionHost), true, "len(extensionHostFailureClasses)",
		},
		{
			"classes first-party kinds add", regexp.MustCompile(`(\d+) more that individual first-party kinds add`),
			own, true, "the distinct kindFailureClasses outside the common and host sets",
		},
	}
	for docPath, composition := range failureClassBoundDocs {
		raw, err := os.ReadFile(docPath)
		if err != nil {
			t.Fatalf("read %s: %v", docPath, err)
		}
		units := failureClassBoundUnits(string(raw))
		if len(units) == 0 {
			t.Errorf("%s has no paragraph or table row that names %s and counts its bounded classes; "+
				"restore the statement or update this test", docPath, terminalFailureGaugeName)
			continue
		}
		for _, unit := range units {
			for _, check := range checks {
				if check.splitOnly && !composition {
					continue
				}
				matches := check.pattern.FindAllStringSubmatch(unit, -1)
				if len(matches) == 0 {
					t.Errorf("%s does not state the %s (pattern %s); want %d", docPath, check.name, check.pattern, check.want)
					continue
				}
				for _, match := range matches {
					got, err := strconv.Atoi(match[1])
					if err != nil {
						t.Fatalf("%s: %q is not a count: %v", docPath, match[1], err)
					}
					if got != check.want {
						t.Errorf("%s says %d for the %s, want %d (%s)", docPath, got, check.name, check.want, check.explanation)
					}
				}
			}
		}
	}
}

// TestKindFailureClassesNameFirstPartyKinds pins that every key of the
// per-kind map is a collector kind the platform ships, so a misspelled kind
// cannot leave its classes unreachable while the tests for other kinds pass.
func TestKindFailureClassesNameFirstPartyKinds(t *testing.T) {
	t.Parallel()
	sets := loadSDKFailureClassSets(t)
	firstPartyKinds := map[string]struct{}{}
	for _, kind := range scope.AllCollectorKinds() {
		firstPartyKinds[string(kind)] = struct{}{}
	}
	for kind, classes := range sets.kind {
		if _, ok := firstPartyKinds[kind]; !ok {
			t.Errorf("kindFailureClasses key %q is not a first-party collector kind", kind)
		}
		if len(classes) == 0 {
			t.Errorf("kindFailureClasses[%q] is empty, want classes or no entry", kind)
		}
	}
}

// TestExtensionFailureClassPatternMatchesTheHost pins that the shape the status
// leaf uses to collapse an extension-defined class equals the shape the
// extension host enforces. The host package is read as source so the status
// leaf stays free of collector runtime imports in shipped code.
func TestExtensionFailureClassPatternMatchesTheHost(t *testing.T) {
	t.Parallel()
	sets := loadSDKFailureClassSets(t)
	src, err := os.ReadFile("../../collector/extensionhost/failure.go")
	if err != nil {
		t.Fatalf("read extension host failure.go: %v", err)
	}
	m := regexp.MustCompile("failureClassPattern\\s*=\\s*regexp\\.MustCompile\\(`([^`]+)`\\)").FindSubmatch(src)
	if m == nil {
		t.Fatal("extensionhost failureClassPattern declaration not found; update this test with the host")
	}
	if got, want := sets.pattern, string(m[1]); got != want {
		t.Fatalf("status pattern %q differs from the extension host pattern %q", got, want)
	}
}
