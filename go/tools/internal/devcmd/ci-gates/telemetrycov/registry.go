// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetrycov

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

const (
	registryRelPath       = "specs/telemetry-registry.v1.json"
	registrySchemaVersion = "v1"
)

// MetricRegistry is the machine-readable schema for specs/telemetry-registry.v1.json.
type MetricRegistry struct {
	SchemaVersion    string   `json:"schema_version"`
	DataPlaneMetrics []string `json:"data_plane_metrics"`
	RuntimeMetrics   []string `json:"runtime_metrics"`
}

var (
	otelAnyMetricCtorRE   = regexp.MustCompile(`\.(?:Int64|Float64)(?:Counter|Histogram|UpDownCounter|Gauge|ObservableGauge|ObservableCounter|ObservableUpDownCounter)\(\s*"((?:eshu_dp_|eshu_runtime_)[a-zA-Z0-9_]+)"`)
	runtimeWriteMetricRE  = regexp.MustCompile(`\b(?:writeGauge|writeCounter|writeTerminalFailureSeries)\([^)]*"(eshu_runtime_[a-zA-Z0-9_]+)"`)
	runtimeConstMetricRE  = regexp.MustCompile(`^eshu_runtime_[a-zA-Z0-9_]+$`)
	dataPlaneMetricNameRE = regexp.MustCompile(`^eshu_dp_[a-zA-Z0-9_]+$`)
)

var otelCtorNames = map[string]struct{}{
	"Int64Counter":                   {},
	"Float64Counter":                 {},
	"Int64Histogram":                 {},
	"Float64Histogram":               {},
	"Int64UpDownCounter":             {},
	"Float64UpDownCounter":           {},
	"Int64Gauge":                     {},
	"Float64Gauge":                   {},
	"Int64ObservableGauge":           {},
	"Float64ObservableGauge":         {},
	"Int64ObservableCounter":         {},
	"Float64ObservableCounter":       {},
	"Int64ObservableUpDownCounter":   {},
	"Float64ObservableUpDownCounter": {},
}

var promOptsTypeNames = map[string]struct{}{
	"CounterOpts":      {},
	"CounterVecOpts":   {},
	"GaugeOpts":        {},
	"GaugeVecOpts":     {},
	"HistogramOpts":    {},
	"HistogramVecOpts": {},
	"SummaryOpts":      {},
	"SummaryVecOpts":   {},
	"UntypedOpts":      {},
	"UntypedVecOpts":   {},
}

var runtimeWriterFuncNames = map[string]struct{}{
	"writeGauge":                 {},
	"writeCounter":               {},
	"writeTerminalFailureSeries": {},
}

// CollectMetricRegistry walks go/, sdk/, and examples/ for non-test Go files
// (excluding testdata/, fixtures/, hidden dirs, and vendor/) and returns the
// sorted unique eshu_dp_* and eshu_runtime_* metric names registered via OTEL
// constructors, Prometheus-direct Opts, or runtime gauge writers.
func CollectMetricRegistry(repoRoot string) (MetricRegistry, error) {
	dpSeen := make(map[string]struct{})
	runtimeSeen := make(map[string]struct{})

	for _, root := range []string{"go", "sdk", "examples"} {
		dir := filepath.Join(repoRoot, root)
		info, err := os.Stat(dir)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return MetricRegistry{}, fmt.Errorf("stat %s for metric registry: %w", root, err)
		}
		if !info.IsDir() {
			continue
		}
		if err := walkMetricRegistryDir(dir, dpSeen, runtimeSeen); err != nil {
			return MetricRegistry{}, fmt.Errorf("walk %s for metric registry: %w", root, err)
		}
	}

	return MetricRegistry{
		SchemaVersion:    registrySchemaVersion,
		DataPlaneMetrics: sortedKeys(dpSeen),
		RuntimeMetrics:   sortedKeys(runtimeSeen),
	}, nil
}

func walkMetricRegistryDir(dir string, dpSeen, runtimeSeen map[string]struct{}) error {
	rootFS, err := os.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("open root %s: %w", dir, err)
	}
	defer func() { _ = rootFS.Close() }()

	filesByDir := make(map[string][][]byte)
	err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return fmt.Errorf("walk %s: %w", p, walkErr)
		}
		name := d.Name()
		if d.IsDir() {
			if name == "testdata" || name == "fixtures" || name == "vendor" || (strings.HasPrefix(name, ".") && p != dir) {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			return nil
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return fmt.Errorf("relative path for %s: %w", p, err)
		}
		raw, err := rootFS.ReadFile(rel)
		if err != nil {
			return fmt.Errorf("read %s: %w", rel, err)
		}
		pkgDir := filepath.Dir(rel)
		filesByDir[pkgDir] = append(filesByDir[pkgDir], raw)
		return nil
	})
	if err != nil {
		return err
	}

	for _, pkgFiles := range filesByDir {
		extractPackageMetrics(pkgFiles, dpSeen, runtimeSeen)
	}
	return nil
}

func extractPackageMetrics(pkgFiles [][]byte, dpSeen, runtimeSeen map[string]struct{}) {
	pkgConsts := make(map[string]string)
	parsed := make([]*ast.File, 0, len(pkgFiles))

	for _, raw := range pkgFiles {
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, "", raw, parser.SkipObjectResolution)
		if err != nil {
			extractMetricsRegexFallback(raw, dpSeen, runtimeSeen)
			continue
		}
		parsed = append(parsed, file)
		collectPackageStringConsts(file, pkgConsts, runtimeSeen)
	}

	for _, file := range parsed {
		ast.Inspect(file, func(n ast.Node) bool {
			switch node := n.(type) {
			case *ast.CallExpr:
				extractCallExprMetric(node, pkgConsts, dpSeen, runtimeSeen)
			case *ast.CompositeLit:
				extractPromOptsMetric(node, pkgConsts, dpSeen, runtimeSeen)
			}
			return true
		})
	}
}

func extractMetricsRegexFallback(raw []byte, dpSeen, runtimeSeen map[string]struct{}) {
	for _, m := range otelAnyMetricCtorRE.FindAllSubmatch(raw, -1) {
		recordMetricByPrefix(string(m[1]), dpSeen, runtimeSeen)
	}
	for _, m := range runtimeWriteMetricRE.FindAllSubmatch(raw, -1) {
		recordMetricByPrefix(string(m[1]), dpSeen, runtimeSeen)
	}
}

func collectPackageStringConsts(file *ast.File, pkgConsts map[string]string, runtimeSeen map[string]struct{}) {
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.CONST {
			continue
		}
		for _, spec := range gen.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for i, ident := range vs.Names {
				if i >= len(vs.Values) {
					continue
				}
				val, ok := unquoteStringLit(vs.Values[i])
				if !ok {
					continue
				}
				pkgConsts[ident.Name] = val
				if runtimeConstMetricRE.MatchString(val) {
					runtimeSeen[val] = struct{}{}
				}
			}
		}
	}
}

func extractCallExprMetric(call *ast.CallExpr, pkgConsts map[string]string, dpSeen, runtimeSeen map[string]struct{}) {
	if len(call.Args) == 0 {
		return
	}
	funcName := callFuncName(call.Fun)
	if _, ok := otelCtorNames[funcName]; ok {
		if name, ok := resolveStringExpr(call.Args[0], pkgConsts); ok {
			recordMetricByPrefix(name, dpSeen, runtimeSeen)
		}
		return
	}
	if _, ok := runtimeWriterFuncNames[funcName]; ok {
		for _, arg := range call.Args {
			if name, ok := resolveStringExpr(arg, pkgConsts); ok && runtimeConstMetricRE.MatchString(name) {
				runtimeSeen[name] = struct{}{}
			}
		}
	}
}

func extractPromOptsMetric(lit *ast.CompositeLit, pkgConsts map[string]string, dpSeen, runtimeSeen map[string]struct{}) {
	typeName := compositeTypeName(lit.Type)
	if _, ok := promOptsTypeNames[typeName]; !ok {
		return
	}
	var ns, sub, name string
	for _, elt := range lit.Elts {
		kv, ok := elt.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		key, ok := kv.Key.(*ast.Ident)
		if !ok {
			continue
		}
		val, ok := resolveStringExpr(kv.Value, pkgConsts)
		if !ok {
			continue
		}
		switch key.Name {
		case "Namespace":
			ns = val
		case "Subsystem":
			sub = val
		case "Name":
			name = val
		}
	}
	parts := make([]string, 0, 3)
	for _, p := range []string{ns, sub, name} {
		if p != "" {
			parts = append(parts, p)
		}
	}
	if len(parts) == 0 {
		return
	}
	recordMetricByPrefix(strings.Join(parts, "_"), dpSeen, runtimeSeen)
}

func callFuncName(expr ast.Expr) string {
	switch fn := expr.(type) {
	case *ast.SelectorExpr:
		return fn.Sel.Name
	case *ast.Ident:
		return fn.Name
	default:
		return ""
	}
}

func compositeTypeName(expr ast.Expr) string {
	switch t := expr.(type) {
	case *ast.SelectorExpr:
		return t.Sel.Name
	case *ast.Ident:
		return t.Name
	default:
		return ""
	}
}

func resolveStringExpr(expr ast.Expr, pkgConsts map[string]string) (string, bool) {
	if val, ok := unquoteStringLit(expr); ok {
		return val, true
	}
	if ident, ok := expr.(*ast.Ident); ok {
		val, found := pkgConsts[ident.Name]
		return val, found
	}
	return "", false
}

func unquoteStringLit(expr ast.Expr) (string, bool) {
	lit, ok := expr.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", false
	}
	val, err := strconv.Unquote(lit.Value)
	if err != nil {
		return "", false
	}
	return val, true
}

func recordMetricByPrefix(name string, dpSeen, runtimeSeen map[string]struct{}) {
	switch {
	case dataPlaneMetricNameRE.MatchString(name):
		dpSeen[name] = struct{}{}
	case runtimeConstMetricRE.MatchString(name):
		runtimeSeen[name] = struct{}{}
	}
}

// RenderMetricRegistry returns deterministic indented JSON with a trailing
// newline for reg.
func RenderMetricRegistry(reg MetricRegistry) ([]byte, error) {
	normalized := MetricRegistry{
		SchemaVersion:    reg.SchemaVersion,
		DataPlaneMetrics: uniqueSorted(reg.DataPlaneMetrics),
		RuntimeMetrics:   uniqueSorted(reg.RuntimeMetrics),
	}
	if normalized.SchemaVersion == "" {
		normalized.SchemaVersion = registrySchemaVersion
	}
	raw, err := json.MarshalIndent(normalized, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshal telemetry registry: %w", err)
	}
	return append(raw, '\n'), nil
}

func uniqueSorted(items []string) []string {
	if len(items) == 0 {
		return []string{}
	}
	seen := make(map[string]struct{}, len(items))
	for _, it := range items {
		seen[it] = struct{}{}
	}
	out := make([]string, 0, len(seen))
	for it := range seen {
		out = append(out, it)
	}
	sort.Strings(out)
	return out
}

// CheckMetricRegistry verifies that targetPath matches the freshly extracted
// MetricRegistry for repoRoot byte-for-byte.
func CheckMetricRegistry(repoRoot, targetPath string) ([]string, error) {
	expectedReg, err := CollectMetricRegistry(repoRoot)
	if err != nil {
		return nil, err
	}
	expectedBytes, err := RenderMetricRegistry(expectedReg)
	if err != nil {
		return nil, err
	}
	displayPath := targetPath
	if rel, relErr := filepath.Rel(repoRoot, targetPath); relErr == nil && !strings.HasPrefix(rel, "..") {
		displayPath = filepath.ToSlash(rel)
	}

	actualBytes, err := os.ReadFile(targetPath) // #nosec G304 -- operator or repo-confined registry path
	if err != nil {
		if os.IsNotExist(err) {
			return []string{fmt.Sprintf("  - %s is missing; run telemetry-registry --write to generate it", displayPath)}, nil
		}
		return nil, fmt.Errorf("read %s: %w", displayPath, err)
	}
	if bytes.Equal(actualBytes, expectedBytes) {
		return nil, nil
	}

	var actualReg MetricRegistry
	if err := json.Unmarshal(actualBytes, &actualReg); err != nil {
		return []string{fmt.Sprintf("  - %s is not valid JSON (%v); regenerate with telemetry-registry --write", displayPath, err)}, nil
	}

	var findings []string
	if actualReg.SchemaVersion != expectedReg.SchemaVersion {
		findings = append(findings, fmt.Sprintf("  - %s schema_version is %q, expected %q", displayPath, actualReg.SchemaVersion, expectedReg.SchemaVersion))
	}
	for _, m := range diffSorted(expectedReg.DataPlaneMetrics, actualReg.DataPlaneMetrics) {
		findings = append(findings, fmt.Sprintf("  - %s is missing registered data-plane metric `%s`", displayPath, m))
	}
	for _, m := range diffSorted(actualReg.DataPlaneMetrics, expectedReg.DataPlaneMetrics) {
		findings = append(findings, fmt.Sprintf("  - %s lists unregistered data-plane metric `%s`", displayPath, m))
	}
	for _, m := range diffSorted(expectedReg.RuntimeMetrics, actualReg.RuntimeMetrics) {
		findings = append(findings, fmt.Sprintf("  - %s is missing registered runtime metric `%s`", displayPath, m))
	}
	for _, m := range diffSorted(actualReg.RuntimeMetrics, expectedReg.RuntimeMetrics) {
		findings = append(findings, fmt.Sprintf("  - %s lists unregistered runtime metric `%s`", displayPath, m))
	}
	if len(findings) == 0 {
		findings = append(findings, fmt.Sprintf("  - %s has non-canonical formatting or ordering; regenerate with telemetry-registry --write", displayPath))
	}
	return findings, nil
}

// RunRegistry executes the `ci-gates telemetry-registry` subcommand in --write
// or --check mode.
func RunRegistry(args []string, stdout, stderr io.Writer) error {
	return runRegistryWithEnv(args, os.Getenv, stdout, stderr)
}

func runRegistryWithEnv(args []string, getenv func(string) string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("telemetry-registry", flag.ContinueOnError)
	fs.SetOutput(stderr)
	repoRootFlag := fs.String("repo-root", "", "repository root directory (default: ESHU_TELEMETRY_COVERAGE_REPO_ROOT or checkout root)")
	outputFlag := fs.String("output", registryRelPath, "output path for the telemetry registry JSON (relative to repo root unless absolute)")
	writeFlag := fs.Bool("write", false, "regenerate and write the telemetry registry JSON")
	checkFlag := fs.Bool("check", false, "verify the committed telemetry registry JSON matches the repository")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected positional arguments: %s", strings.Join(fs.Args(), " "))
	}
	if *writeFlag && *checkFlag {
		return fmt.Errorf("--write and --check are mutually exclusive")
	}

	repoRoot, err := resolveRepoRoot(*repoRootFlag, getenv("ESHU_TELEMETRY_COVERAGE_REPO_ROOT"))
	if err != nil {
		return err
	}

	targetPath := *outputFlag
	if !filepath.IsAbs(targetPath) {
		targetPath = filepath.Join(repoRoot, filepath.FromSlash(targetPath))
	}

	if *writeFlag {
		reg, err := CollectMetricRegistry(repoRoot)
		if err != nil {
			return err
		}
		rendered, err := RenderMetricRegistry(reg)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(targetPath), 0o750); err != nil {
			return fmt.Errorf("create directory for %s: %w", targetPath, err)
		}
		if err := os.WriteFile(targetPath, rendered, 0o644); err != nil { // #nosec G306 -- committed spec artifact is world-readable
			return fmt.Errorf("write %s: %w", targetPath, err)
		}
		_, _ = fmt.Fprintf(stdout, "telemetry-registry: wrote %s (%d data-plane metrics, %d runtime metrics)\n",
			*outputFlag, len(reg.DataPlaneMetrics), len(reg.RuntimeMetrics))
		return nil
	}

	findings, err := CheckMetricRegistry(repoRoot, targetPath)
	if err != nil {
		return err
	}
	if len(findings) > 0 {
		_, _ = fmt.Fprintf(stderr, "telemetry-registry: drift detected in %s\n", *outputFlag)
		for _, f := range findings {
			_, _ = fmt.Fprintln(stderr, f)
		}
		_, _ = fmt.Fprintln(stderr, "FIX: run (cd go/tools && go run ./internal/devcmd/ci-gates telemetry-registry --repo-root ../.. --write) and commit the updated specs/telemetry-registry.v1.json")
		return ErrDrift
	}

	_, _ = fmt.Fprintf(stdout, "telemetry-registry: %s is up to date\n", *outputFlag)
	return nil
}
