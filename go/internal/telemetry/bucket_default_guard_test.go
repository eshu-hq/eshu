// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// defaultBucketSecondsAllowlist names _seconds histograms that may stay on the
// OTEL default boundary set (0, 5, 10 ... 10000, sized for milliseconds). An
// entry needs a real justification: a seconds-unit histogram on the default
// set cannot resolve anything below 5 s, so p95 over it is meaningless for
// sub-5-second work. The list is empty on purpose (#7084); add to it only with
// a written reason that the recorded values genuinely span 0..10000 seconds.
var defaultBucketSecondsAllowlist = map[string]string{}

// dynamicHistogramCallsiteAllowlist names the exact module-relative
// "<slash-path>#<func>" callsites allowed to register a dynamic-name histogram
// with explicit runtime bounds. Every other dynamic-name registration fails
// closed because an empty bounds slice passed via WithExplicitBucketBoundaries
// falls back to OTEL's millisecond-scaled default buckets at runtime.
var dynamicHistogramCallsiteAllowlist = map[string]string{
	"internal/collector/extensionhost/telemetry_replay.go#admitHistogram": "replays validated satellite HistogramDelta instruments; replayHistogram enforces len(h.Bounds) > 0 for *_seconds metrics at runtime before calling admitHistogram",
}

// histogramRegistration is one meter.Float64Histogram or meter.Int64Histogram call found in source.
type histogramRegistration struct {
	Name          string
	File          string
	Func          string
	Line          int
	HasBoundaries bool
	// DynamicName is true when the instrument name is not a string literal or
	// a package-level string constant of the same package.
	DynamicName bool
	// SpreadOptions is true when options arrive as a spread slice (opts...).
	SpreadOptions bool
	// Unresolved is set when the scanner cannot prove the boundaries statically.
	Unresolved string
}

// scanHistogramRegistrations returns every Float64Histogram or
// Int64Histogram registration in one parsed file. consts maps the
// package-level string constants of the file's own package directory to
// their values; see evalStringExpr for what folds.
func scanHistogramRegistrations(fset *token.FileSet, file *ast.File, consts map[string]string) []histogramRegistration {
	var out []histogramRegistration
	inspectNode := func(root ast.Node, funcName string) {
		ast.Inspect(root, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || (sel.Sel.Name != "Float64Histogram" && sel.Sel.Name != "Int64Histogram") || len(call.Args) == 0 {
				return true
			}
			pos := fset.Position(call.Pos())
			reg := histogramRegistration{
				File: filepath.ToSlash(pos.Filename),
				Func: funcName,
				Line: pos.Line,
			}
			reg.Name = evalStringExpr(call.Args[0], file, consts)
			for _, opt := range call.Args[1:] {
				c, ok := opt.(*ast.CallExpr)
				if !ok {
					continue
				}
				if s, ok := c.Fun.(*ast.SelectorExpr); ok && s.Sel.Name == "WithExplicitBucketBoundaries" && len(c.Args) > 0 {
					reg.HasBoundaries = true
				}
			}
			if reg.Name == "" {
				reg.DynamicName = true
				reg.Unresolved = "instrument name is not a string literal or a package-level string constant of the same package (a parameter, local, or imported constant does not fold); register with a literal name"
			}
			if call.Ellipsis.IsValid() {
				reg.SpreadOptions = true
				reg.Unresolved = "options passed as a spread slice; boundaries not provable"
			}
			out = append(out, reg)
			return true
		})
	}
	for _, decl := range file.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok {
			if fn.Body != nil {
				inspectNode(fn.Body, fn.Name.Name)
			}
			continue
		}
		inspectNode(decl, "")
	}
	return out
}

// evalStringExpr folds a string literal, a package-level string constant of
// the same package, or a "+" concatenation of those. It returns "" for
// anything else, which the caller reports as unresolved and fails closed:
// a function parameter or local (even one named like a constant elsewhere),
// a package-qualified constant from another package, or any call. consts holds
// only the constants of the file's own package directory, and an identifier
// with a resolved object folds only when that object is a package-level
// constant of this file; an identifier the parser left unresolved is defined
// in a sibling file of the package, which consts covers.
func evalStringExpr(expr ast.Expr, file *ast.File, consts map[string]string) string {
	switch e := expr.(type) {
	case *ast.BasicLit:
		if e.Kind == token.STRING {
			if v, err := strconv.Unquote(e.Value); err == nil {
				return v
			}
		}
	case *ast.Ident:
		if e.Obj != nil && (e.Obj.Kind != ast.Con || file.Scope.Lookup(e.Name) != e.Obj) {
			return ""
		}
		return consts[e.Name]
	case *ast.ParenExpr:
		return evalStringExpr(e.X, file, consts)
	case *ast.BinaryExpr:
		if e.Op != token.ADD {
			return ""
		}
		l, r := evalStringExpr(e.X, file, consts), evalStringExpr(e.Y, file, consts)
		if l == "" || r == "" {
			return ""
		}
		return l + r
	}
	return ""
}

// collectStringConsts adds one file's package-level string constants to
// consts, keyed by identifier. consts is scoped to one package directory.
func collectStringConsts(file *ast.File, consts map[string]string) {
	for _, decl := range file.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.CONST {
			continue
		}
		for _, spec := range gd.Specs {
			vs := spec.(*ast.ValueSpec)
			for i, name := range vs.Names {
				if i >= len(vs.Values) {
					continue
				}
				if v := evalStringExpr(vs.Values[i], file, consts); v != "" {
					consts[name.Name] = v
				}
			}
		}
	}
}

// defaultBucketSecondsViolations returns one message per _seconds histogram
// registered without explicit boundaries and not allowlisted, plus one per
// registration the scanner cannot resolve (unless explicitly allowlisted by
// exact file#func callsite with explicit runtime bucket boundaries).
func defaultBucketSecondsViolations(regs []histogramRegistration, allow, dynamicAllow map[string]string) []string {
	var out []string
	for _, r := range regs {
		loc := r.File + ":" + strconv.Itoa(r.Line)
		if r.Unresolved != "" {
			if r.DynamicName && !r.SpreadOptions && r.HasBoundaries && r.Func != "" {
				callsite := filepath.ToSlash(r.File) + "#" + r.Func
				if strings.TrimSpace(dynamicAllow[callsite]) != "" {
					continue
				}
			}
			out = append(out, loc+": cannot audit histogram registration: "+r.Unresolved)
			continue
		}
		if !strings.HasSuffix(r.Name, "_seconds") || r.HasBoundaries {
			continue
		}
		if strings.TrimSpace(allow[r.Name]) != "" {
			continue
		}
		out = append(out, loc+": "+r.Name+" is a _seconds histogram registered with no WithExplicitBucketBoundaries; the default OTEL set is millisecond-scaled")
	}
	sort.Strings(out)
	return out
}

// scanModuleHistograms walks the Go module at root and returns every
// Float64Histogram or Int64Histogram registration in non-test production
// sources.
func scanModuleHistograms(t *testing.T, root string) []histogramRegistration {
	t.Helper()
	fset := token.NewFileSet()
	var files []*ast.File
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if n := d.Name(); path != root && (n == "testdata" || n == "vendor" || strings.HasPrefix(n, ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		file, err := parser.ParseFile(fset, filepath.ToSlash(rel), src, 0)
		if err != nil {
			return err
		}
		files = append(files, file)
		return nil
	})
	if err != nil {
		t.Fatalf("scan module for histograms: %v", err)
	}
	return scanParsedFiles(fset, files)
}

// scanParsedFiles returns every Float64Histogram or Int64Histogram registration in files.
// Constants are collected per package directory, so a same-named constant in
// an unrelated package cannot change how a registration resolves.
func scanParsedFiles(fset *token.FileSet, files []*ast.File) []histogramRegistration {
	byDir := map[string][]*ast.File{}
	for _, f := range files {
		dir := filepath.Dir(fset.Position(f.Pos()).Filename)
		byDir[dir] = append(byDir[dir], f)
	}
	var regs []histogramRegistration
	for _, dirFiles := range byDir {
		consts := map[string]string{}
		// Repeat the collection so a const defined from another const
		// (MetricPrefix + "x") resolves regardless of file order.
		for pass := 0; pass < 3; pass++ {
			for _, f := range dirFiles {
				collectStringConsts(f, consts)
			}
		}
		for _, f := range dirFiles {
			regs = append(regs, scanHistogramRegistrations(fset, f, consts)...)
		}
	}
	return regs
}

// TestSecondsHistogramsHaveExplicitBuckets fails when any production
// meter.Float64Histogram or meter.Int64Histogram named *_seconds is
// registered without metric.WithExplicitBucketBoundaries (#7084). Unlike
// bucketAuditTable, this scans the source of the whole module, so a new
// histogram cannot escape by lacking a row in the table.
func TestSecondsHistogramsHaveExplicitBuckets(t *testing.T) {
	regs := scanModuleHistograms(t, filepath.Join("..", ".."))
	if len(regs) < 50 {
		t.Fatalf("scanner found only %d histogram registrations; module walk is broken", len(regs))
	}
	for _, v := range defaultBucketSecondsViolations(regs, defaultBucketSecondsAllowlist, dynamicHistogramCallsiteAllowlist) {
		t.Error(v)
	}
}

// TestSecondsHistogramGuardSeededViolation proves the guard is not vacuous:
// a planted default-bucket _seconds histogram is flagged, while explicit
// boundaries, a non-_seconds name, and a justified allowlist entry are not.
func TestSecondsHistogramGuardSeededViolation(t *testing.T) {
	const src = `package seeded

import "go.opentelemetry.io/otel/metric"

const constName = "eshu_dp_seeded_const_seconds"

func register(meter metric.Meter) {
	meter.Float64Histogram("eshu_dp_seeded_default_seconds", metric.WithUnit("s"))
	meter.Float64Histogram(constName)
	meter.Float64Histogram("eshu_dp_seeded_explicit_seconds", metric.WithExplicitBucketBoundaries(0.1, 1))
	meter.Float64Histogram("eshu_dp_seeded_batch_size")
	meter.Float64Histogram("eshu_dp_seeded_allowed_seconds")
	meter.Float64Histogram("eshu_dp_seeded_spread_seconds", opts...)
	meter.Int64Histogram("eshu_dp_seeded_int_default_seconds", metric.WithUnit("s"))
}
`
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "seeded.go", src, 0)
	if err != nil {
		t.Fatalf("parse seeded source: %v", err)
	}
	regs := scanParsedFiles(fset, []*ast.File{file})
	allow := map[string]string{"eshu_dp_seeded_allowed_seconds": "values genuinely span hours"}
	got := strings.Join(defaultBucketSecondsViolations(regs, allow, nil), "\n")

	for _, want := range []string{"eshu_dp_seeded_default_seconds", "eshu_dp_seeded_const_seconds", "eshu_dp_seeded_int_default_seconds", "cannot audit histogram registration"} {
		if !strings.Contains(got, want) {
			t.Errorf("guard missed planted violation %q; violations:\n%s", want, got)
		}
	}
	for _, clean := range []string{"eshu_dp_seeded_explicit_seconds", "eshu_dp_seeded_batch_size", "eshu_dp_seeded_allowed_seconds"} {
		if strings.Contains(got, clean) {
			t.Errorf("guard flagged clean registration %q; violations:\n%s", clean, got)
		}
	}
}

// TestBucketAuditRowRejectsDefaultSecondsHistogram proves the table audit
// marks a nil-Buckets _seconds row as failing while a nil-Buckets count row
// keeps its "default" verdict.
func TestBucketAuditRowRejectsDefaultSecondsHistogram(t *testing.T) {
	if got := auditEntry(bucketAuditEntry{MetricName: "eshu_dp_seeded_default_seconds"}).Verdict; got != "fails" {
		t.Errorf("nil-bucket _seconds row verdict = %q, want fails", got)
	}
	if got := auditEntry(bucketAuditEntry{MetricName: "eshu_dp_seeded_batch_size"}).Verdict; got != "default" {
		t.Errorf("nil-bucket count row verdict = %q, want default", got)
	}
}

// TestSecondsHistogramGuardShadowedNames proves an instrument name that is a
// function parameter, or a constant that lives in another package, never
// folds to a value: the registration stays unresolved and the guard fails
// closed. Before the guard resolved names per package, a same-named constant
// in an unrelated package made a wrapper registration pass.
func TestSecondsHistogramGuardShadowedNames(t *testing.T) {
	sources := map[string]string{
		"pkg/wrapper/wrapper.go": `package wrapper

import "go.opentelemetry.io/otel/metric"

func newDuration(meter metric.Meter, name string) {
	meter.Float64Histogram(name, metric.WithUnit("s"))
}
`,
		"pkg/other/other.go": `package other

const name = "unrelated_total"
const crossPackage = "eshu_dp_cross_package_seconds"
`,
		"pkg/user/user.go": `package user

import (
	"go.opentelemetry.io/otel/metric"
	"example.com/pkg/other"
)

func register(meter metric.Meter) {
	meter.Float64Histogram(crossPackage)
	meter.Float64Histogram(other.crossPackage)
}
`,
		"pkg/samedir/a.go": `package samedir

import "go.opentelemetry.io/otel/metric"

func register(meter metric.Meter) {
	meter.Float64Histogram(sameDirConst)
	meter.Float64Histogram(sameDirPrefix + "suffix_seconds")
}
`,
		"pkg/samedir/b.go": `package samedir

const sameDirPrefix = "eshu_dp_samedir_"
const sameDirConst = "eshu_dp_samedir_const_seconds"
`,
		"pkg/local/local.go": `package local

import "go.opentelemetry.io/otel/metric"

const metricName = "eshu_dp_package_level_seconds"

func register(meter metric.Meter, metricName string) {
	meter.Float64Histogram(metricName)
}
`,
		"pkg/emptyopt/emptyopt.go": `package emptyopt

import "go.opentelemetry.io/otel/metric"

func register(meter metric.Meter) {
	meter.Float64Histogram("eshu_dp_empty_boundaries_seconds", metric.WithExplicitBucketBoundaries())
}
`,
		"pkg/replay/replay.go": `package replay

import "go.opentelemetry.io/otel/metric"

func registerDynamicEmptySlice(meter metric.Meter, name string) {
	var empty []float64
	meter.Float64Histogram(name, metric.WithExplicitBucketBoundaries(empty...))
}

func allowedDynamic(meter metric.Meter, name string, bounds []float64) {
	meter.Float64Histogram(name, metric.WithExplicitBucketBoundaries(bounds...))
}
`,
	}
	fset := token.NewFileSet()
	var files []*ast.File
	for path, src := range sources {
		f, err := parser.ParseFile(fset, path, src, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		files = append(files, f)
	}
	dynamicAllow := map[string]string{
		"pkg/replay/replay.go#allowedDynamic": "enforces non-empty runtime bounds before calling",
	}
	got := defaultBucketSecondsViolations(scanParsedFiles(fset, files), nil, dynamicAllow)
	joined := strings.Join(got, "\n")

	wantUnresolved := []string{
		"pkg/wrapper/wrapper.go:6",
		"pkg/user/user.go:9",
		"pkg/user/user.go:10",
		"pkg/local/local.go:8",
		"pkg/replay/replay.go:7",
	}
	for _, loc := range wantUnresolved {
		if !strings.Contains(joined, loc+": cannot audit histogram registration") {
			t.Errorf("%s should be unresolved (fail closed); violations:\n%s", loc, joined)
		}
	}
	for _, want := range []string{
		"pkg/samedir/a.go:6: eshu_dp_samedir_const_seconds is a _seconds histogram",
		"pkg/samedir/a.go:7: eshu_dp_samedir_suffix_seconds is a _seconds histogram",
		"pkg/emptyopt/emptyopt.go:6: eshu_dp_empty_boundaries_seconds is a _seconds histogram",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing violation %q; violations:\n%s", want, joined)
		}
	}
	if strings.Contains(joined, "pkg/replay/replay.go:11") {
		t.Errorf("exact allowlisted dynamic callsite should pass; violations:\n%s", joined)
	}
}
