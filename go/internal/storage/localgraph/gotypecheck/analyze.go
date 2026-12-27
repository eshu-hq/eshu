// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gotypecheck

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/tools/go/packages"
)

var skippedWalkDirs = map[string]struct{}{
	".git":         {},
	"vendor":       {},
	"node_modules": {},
	"testdata":     {},
}

// Analyze discovers Go modules under opts.WorktreeRoot, runs pure-Go
// (CGO_ENABLED=0) AST blocker scanning, go/types static call/reference/
// implements extraction, framework root detection, and hybrid SSA+RTA+CHA
// dynamic callgraph resolution. Broken or missing modules degrade gracefully
// into BlockerTypecheckError / BlockerMissingCompilerCoverage entries without
// returning a fatal error.
func Analyze(ctx context.Context, opts Options) (Result, error) {
	started := time.Now()
	if opts.WorktreeRoot == "" {
		return Result{}, fmt.Errorf("gotypecheck: WorktreeRoot must not be empty")
	}
	absRoot, err := filepath.Abs(opts.WorktreeRoot)
	if err != nil {
		return Result{}, fmt.Errorf("gotypecheck: resolve worktree root: %w", err)
	}
	absRoot = filepath.Clean(absRoot)
	resolvedRoot := absRoot
	if evalRoot, evalErr := filepath.EvalSymlinks(absRoot); evalErr == nil {
		resolvedRoot = filepath.Clean(evalRoot)
	}

	if opts.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, opts.Timeout)
		defer cancel()
	}

	resolver := newNodeResolver(absRoot, resolvedRoot, opts.NodesByPath)
	modDirs, discoveredGoFiles, err := discoverWorktreeGoLayout(absRoot)
	if err != nil {
		return Result{}, fmt.Errorf("gotypecheck: walk worktree: %w", err)
	}

	indexedGoFiles := normalizeIndexedGoFiles(opts.IndexedGoFiles, discoveredGoFiles)
	scansByPath, generatedSet, allBlockers := scanIndexedFiles(absRoot, indexedGoFiles)

	var res Result
	res.Stats.ModulesFound = len(modDirs)

	coveredSet := make(map[string]struct{})
	failedSet := make(map[string]struct{})
	var allEdges []Edge
	var allRoots []RootHint
	var modErrors []ModuleError

	patterns := opts.Patterns
	if len(patterns) == 0 {
		patterns = []string{"./..."}
	}

	for _, modDir := range modDirs {
		if ctx.Err() != nil {
			modErrors = append(modErrors, ModuleError{
				ModuleDir: relModPath(absRoot, modDir),
				Message:   ctx.Err().Error(),
			})
			markModuleFilesErrored(absRoot, modDir, indexedGoFiles, ctx.Err().Error(), failedSet, &allBlockers)
			continue
		}

		modRes := analyzeModule(ctx, absRoot, modDir, patterns, opts.IncludeTests, indexedGoFiles, resolver)
		res.Stats.ModulesLoaded += modRes.loaded
		res.Stats.PackagesLoaded += modRes.packagesLoaded
		res.Stats.PackagesFailed += modRes.packagesFailed
		modErrors = append(modErrors, modRes.moduleErrors...)
		allEdges = append(allEdges, modRes.edges...)
		allRoots = append(allRoots, modRes.roots...)
		allBlockers = append(allBlockers, modRes.blockers...)
		for p := range modRes.covered {
			coveredSet[p] = struct{}{}
		}
		for p := range modRes.failed {
			failedSet[p] = struct{}{}
		}
	}

	// Never claim compiler coverage for any file that belonged to an errored package.
	for failedPath := range failedSet {
		delete(coveredSet, failedPath)
	}

	// Classify indexed Go files that were not compiled by packages.Load.
	classifyUncoveredFiles(absRoot, modDirs, indexedGoFiles, opts.IncludeTests, scansByPath, coveredSet, failedSet, &allBlockers)

	res.CoveredFiles = sortedKeys(coveredSet)
	res.GeneratedFiles = sortedKeys(generatedSet)
	res.Edges = dedupSortEdges(allEdges)
	res.Blockers = dedupSortBlockers(allBlockers)
	res.Roots = dedupSortRoots(allRoots)
	res.ModuleErrors = dedupSortModuleErrors(modErrors)
	populateStats(&res, started)

	return res, nil
}

type moduleAnalysisOutput struct {
	loaded         int
	packagesLoaded int
	packagesFailed int
	covered        map[string]struct{}
	failed         map[string]struct{}
	edges          []Edge
	roots          []RootHint
	blockers       []Blocker
	moduleErrors   []ModuleError
}

func analyzeModule(
	ctx context.Context,
	absRoot, modDir string,
	patterns []string,
	includeTests bool,
	indexedGoFiles []string,
	resolver *nodeResolver,
) moduleAnalysisOutput {
	out := moduleAnalysisOutput{
		covered: make(map[string]struct{}),
		failed:  make(map[string]struct{}),
	}

	cfg := &packages.Config{
		Context: ctx,
		Dir:     modDir,
		Env:     pureGoEnv(),
		Tests:   includeTests,
		Mode: packages.NeedName |
			packages.NeedFiles |
			packages.NeedCompiledGoFiles |
			packages.NeedImports |
			packages.NeedDeps |
			packages.NeedTypes |
			packages.NeedTypesSizes |
			packages.NeedSyntax |
			packages.NeedTypesInfo |
			packages.NeedModule,
	}

	pkgs, err := packages.Load(cfg, patterns...)
	if err != nil {
		out.moduleErrors = append(out.moduleErrors, ModuleError{
			ModuleDir: relModPath(absRoot, modDir),
			Message:   err.Error(),
		})
		markModuleFilesErrored(absRoot, modDir, indexedGoFiles, err.Error(), out.failed, &out.blockers)
		return out
	}
	out.loaded = 1

	var cleanPkgs []*packages.Package
	for _, pkg := range pkgs {
		if pkg == nil {
			continue
		}
		wsFiles := workspacePackageFiles(pkg, resolver)
		if len(wsFiles) == 0 && len(pkg.Errors) == 0 {
			continue
		}
		if len(pkg.Errors) > 0 {
			out.packagesFailed++
			recordPackageErrors(pkg, wsFiles, resolver, out.failed, &out.blockers, &out.moduleErrors, relModPath(absRoot, modDir))
			continue
		}

		out.packagesLoaded++
		for _, relPath := range wsFiles {
			out.covered[relPath] = struct{}{}
		}
		for _, file := range pkg.Syntax {
			if file == nil {
				continue
			}
			pos := pkg.Fset.Position(file.Pos())
			if relPath, ok := resolver.toRelPath(pos.Filename); ok {
				resolver.registerFallbackFile(relPath, pkg.Fset, file)
			}
		}
		cleanPkgs = append(cleanPkgs, pkg)
	}

	for _, pkg := range cleanPkgs {
		out.edges = append(out.edges, extractPackageEdges(pkg, resolver)...)
		out.roots = append(out.roots, extractPackageRoots(pkg, resolver)...)
	}

	implEdges, extRoots := extractImplementsAndExternalRoots(cleanPkgs, resolver)
	out.edges = append(out.edges, implEdges...)
	out.roots = append(out.roots, extRoots...)

	cgEdges := extractCallGraphEdges(cleanPkgs, resolver, out.roots)
	out.edges = append(out.edges, cgEdges...)

	return out
}

func workspacePackageFiles(pkg *packages.Package, resolver *nodeResolver) []string {
	seen := make(map[string]struct{})
	for _, f := range pkg.CompiledGoFiles {
		if rel, ok := resolver.toRelPath(f); ok {
			seen[rel] = struct{}{}
		}
	}
	if len(seen) == 0 {
		for _, f := range pkg.GoFiles {
			if rel, ok := resolver.toRelPath(f); ok {
				seen[rel] = struct{}{}
			}
		}
	}
	return sortedKeys(seen)
}

func recordPackageErrors(
	pkg *packages.Package,
	wsFiles []string,
	resolver *nodeResolver,
	failed map[string]struct{},
	blockers *[]Blocker,
	modErrors *[]ModuleError,
	relModDir string,
) {
	firstMsg := pkg.Errors[0].Msg
	if firstMsg == "" {
		firstMsg = pkg.Errors[0].Error()
	}
	*modErrors = append(*modErrors, ModuleError{
		ModuleDir: relModDir,
		Message:   fmt.Sprintf("package %s: %s", pkg.PkgPath, firstMsg),
	})

	fileSpecific := make(map[string]bool, len(wsFiles))
	for _, perr := range pkg.Errors {
		errRel, errLine := parsePackageErrorPos(perr.Pos, resolver)
		if errRel != "" {
			failed[errRel] = struct{}{}
			fileSpecific[errRel] = true
			*blockers = append(*blockers, Blocker{
				Path:   errRel,
				Kind:   BlockerTypecheckError,
				Line:   errLine,
				Detail: perr.Msg,
			})
		}
	}
	for _, relPath := range wsFiles {
		failed[relPath] = struct{}{}
		if !fileSpecific[relPath] {
			*blockers = append(*blockers, Blocker{
				Path:   relPath,
				Kind:   BlockerTypecheckError,
				Line:   0,
				Detail: firstMsg,
			})
		}
	}
}

func parsePackageErrorPos(pos string, resolver *nodeResolver) (string, int) {
	if pos == "" || pos == "-" {
		return "", 0
	}
	parts := strings.Split(pos, ":")
	if len(parts) < 2 {
		return "", 0
	}
	// Handle file:line or file:line:col.
	filePart := parts[0]
	lineIdx := 1
	if len(parts) >= 3 {
		if _, err := strconv.Atoi(parts[len(parts)-1]); err == nil {
			if _, err2 := strconv.Atoi(parts[len(parts)-2]); err2 == nil {
				filePart = strings.Join(parts[:len(parts)-2], ":")
				lineIdx = len(parts) - 2
			}
		}
	}
	rel, ok := resolver.toRelPath(filePart)
	if !ok {
		return "", 0
	}
	line, _ := strconv.Atoi(parts[lineIdx])
	return rel, line
}

func discoverWorktreeGoLayout(absRoot string) (modDirs, goFiles []string, err error) {
	err = filepath.WalkDir(absRoot, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if p != absRoot {
				if _, skip := skippedWalkDirs[name]; skip || strings.HasPrefix(name, ".") {
					return filepath.SkipDir
				}
			}
			return nil
		}
		if name == "go.mod" {
			modDirs = append(modDirs, filepath.Dir(p))
			return nil
		}
		if strings.HasSuffix(name, ".go") {
			if rel, ok := relWithinRoot(absRoot, p); ok {
				goFiles = append(goFiles, rel)
			}
		}
		return nil
	})
	if err != nil {
		return nil, nil, fmt.Errorf("walk %s: %w", absRoot, err)
	}
	sort.Strings(modDirs)
	sort.Strings(goFiles)
	return modDirs, goFiles, nil
}

func normalizeIndexedGoFiles(provided, discovered []string) []string {
	src := provided
	if len(src) == 0 {
		src = discovered
	}
	seen := make(map[string]struct{}, len(src))
	for _, p := range src {
		norm := filepath.ToSlash(filepath.Clean(p))
		if strings.HasSuffix(norm, ".go") {
			seen[norm] = struct{}{}
		}
	}
	return sortedKeys(seen)
}

func scanIndexedFiles(absRoot string, goFiles []string) (map[string]FileASTScan, map[string]struct{}, []Blocker) {
	scans := make(map[string]FileASTScan, len(goFiles))
	generated := make(map[string]struct{})
	var blockers []Blocker

	for _, relPath := range goFiles {
		fullPath := filepath.Join(absRoot, filepath.FromSlash(relPath))
		// #nosec G304 -- reads indexed Go source file under the resolved local worktree root.
		data, err := os.ReadFile(fullPath)
		if err != nil {
			continue
		}
		scan := ScanFileAST(relPath, data)
		scans[relPath] = scan
		if scan.Generated {
			generated[relPath] = struct{}{}
		}
		blockers = append(blockers, scan.Blockers...)
	}
	return scans, generated, blockers
}

func classifyUncoveredFiles(
	absRoot string,
	modDirs, indexedGoFiles []string,
	includeTests bool,
	scans map[string]FileASTScan,
	covered, failed map[string]struct{},
	blockers *[]Blocker,
) {
	for _, relPath := range indexedGoFiles {
		if !includeTests && strings.HasSuffix(relPath, "_test.go") {
			continue
		}
		if _, ok := covered[relPath]; ok {
			continue
		}
		if _, ok := failed[relPath]; ok {
			continue
		}
		scan := scans[relPath]
		inMod := fileBelongsToAnyModule(absRoot, modDirs, relPath)
		if inMod && scan.HasBuildTags {
			*blockers = append(*blockers, Blocker{
				Path:   relPath,
				Kind:   BlockerUncompiledBuildTag,
				Line:   1,
				Detail: "excluded from packages.Load by build constraint",
			})
			continue
		}
		*blockers = append(*blockers, Blocker{
			Path:   relPath,
			Kind:   BlockerMissingCompilerCoverage,
			Line:   0,
			Detail: missingCoverageDetail(inMod),
		})
	}
}

func missingCoverageDetail(inMod bool) string {
	if !inMod {
		return "no enclosing go.mod found"
	}
	return "not included in compiled Go packages"
}

func fileBelongsToAnyModule(absRoot string, modDirs []string, relPath string) bool {
	absFile := filepath.Join(absRoot, filepath.FromSlash(relPath))
	for _, modDir := range modDirs {
		if _, ok := relWithinRoot(modDir, absFile); ok {
			return true
		}
	}
	return false
}

func markModuleFilesErrored(
	absRoot, modDir string,
	indexedGoFiles []string,
	msg string,
	failed map[string]struct{},
	blockers *[]Blocker,
) {
	for _, relPath := range indexedGoFiles {
		absFile := filepath.Join(absRoot, filepath.FromSlash(relPath))
		if _, ok := relWithinRoot(modDir, absFile); !ok {
			continue
		}
		failed[relPath] = struct{}{}
		*blockers = append(*blockers, Blocker{
			Path:   relPath,
			Kind:   BlockerTypecheckError,
			Line:   0,
			Detail: msg,
		})
	}
}

func relModPath(absRoot, modDir string) string {
	if modDir == absRoot {
		return "."
	}
	if rel, ok := relWithinRoot(absRoot, modDir); ok {
		return rel
	}
	return modDir
}

func pureGoEnv() []string {
	env := os.Environ()
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if strings.HasPrefix(kv, "CGO_ENABLED=") {
			continue
		}
		out = append(out, kv)
	}
	out = append(out, "CGO_ENABLED=0")
	return out
}
