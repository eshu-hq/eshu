// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gotypecheck

import (
	"context"
	"fmt"
	"path/filepath"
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

// afterPackagesLoadHook is an internal test seam invoked right after
// packages.Load completes inside analyzeModule.
var afterPackagesLoadHook func()

// Analyze discovers Go modules under opts.WorktreeRoot, runs pure-Go
// (CGO_ENABLED=0) AST blocker scanning, go/types static call/reference/
// implements extraction, framework root detection, combined SSA+RTA (for main
// binaries), and workspace-only go/types dynamic interface dispatch. Broken or
// timed-out Go modules degrade gracefully into ModuleErrors,
// BlockerTypecheckError, and BlockerMissingCompilerCoverage without returning a
// fatal error.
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
	var timeouts []TimeoutDetail

	patterns := opts.Patterns
	if len(patterns) == 0 {
		patterns = []string{"./..."}
	}

	for _, modDir := range modDirs {
		if ctx.Err() != nil {
			relMod := relModPath(absRoot, modDir)
			res.Stats.TimedOutModules++
			timeouts = append(timeouts, TimeoutDetail{
				ModuleDir: relMod,
				Phase:     "module_start",
				ElapsedMS: time.Since(started).Milliseconds(),
			})
			modErrors = append(modErrors, ModuleError{
				ModuleDir: relMod,
				Message:   ctx.Err().Error(),
			})
			markModuleFilesErrored(absRoot, modDir, indexedGoFiles, ctx.Err().Error(), failedSet, &allBlockers)
			continue
		}

		modRes := analyzeModule(ctx, absRoot, modDir, patterns, opts.IncludeTests, indexedGoFiles, resolver)
		res.Stats.ModulesLoaded += modRes.loaded
		res.Stats.PackagesLoaded += modRes.packagesLoaded
		res.Stats.PackagesFailed += modRes.packagesFailed
		res.Stats.TimedOutModules += modRes.timedOut
		res.Stats.RTASkippedUnseeded += modRes.rtaSkippedUnseeded
		modErrors = append(modErrors, modRes.moduleErrors...)
		timeouts = append(timeouts, modRes.timeouts...)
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
	res.Timeouts = timeouts
	populateStats(&res, started)

	return res, nil
}

type moduleAnalysisOutput struct {
	loaded             int
	packagesLoaded     int
	packagesFailed     int
	timedOut           int
	rtaSkippedUnseeded int
	covered            map[string]struct{}
	failed             map[string]struct{}
	edges              []Edge
	roots              []RootHint
	blockers           []Blocker
	moduleErrors       []ModuleError
	timeouts           []TimeoutDetail
}

func analyzeModule(
	ctx context.Context,
	absRoot, modDir string,
	patterns []string,
	includeTests bool,
	indexedGoFiles []string,
	resolver *nodeResolver,
) moduleAnalysisOutput {
	modStarted := time.Now()
	relMod := relModPath(absRoot, modDir)
	out := moduleAnalysisOutput{
		covered: make(map[string]struct{}),
		failed:  make(map[string]struct{}),
	}

	abortTimeout := func(phase string, err error) moduleAnalysisOutput {
		out.covered = make(map[string]struct{})
		out.edges = nil
		out.roots = nil
		out.timedOut = 1
		out.timeouts = append(out.timeouts, TimeoutDetail{
			ModuleDir: relMod,
			Phase:     phase,
			ElapsedMS: time.Since(modStarted).Milliseconds(),
		})
		out.moduleErrors = append(out.moduleErrors, ModuleError{
			ModuleDir: relMod,
			Message:   fmt.Sprintf("%s: %s", phase, err.Error()),
		})
		markModuleFilesErrored(absRoot, modDir, indexedGoFiles, err.Error(), out.failed, &out.blockers)
		return out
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
		if ctx.Err() != nil {
			return abortTimeout("packages_load", ctx.Err())
		}
		out.moduleErrors = append(out.moduleErrors, ModuleError{
			ModuleDir: relMod,
			Message:   err.Error(),
		})
		markModuleFilesErrored(absRoot, modDir, indexedGoFiles, err.Error(), out.failed, &out.blockers)
		return out
	}
	if afterPackagesLoadHook != nil {
		afterPackagesLoadHook()
	}
	if err := ctx.Err(); err != nil {
		return abortTimeout("post_packages_load", err)
	}
	out.loaded = 1

	var cleanPkgs []*packages.Package
	for _, pkg := range pkgs {
		if err := ctx.Err(); err != nil {
			return abortTimeout("collect_packages", err)
		}
		if pkg == nil {
			continue
		}
		wsFiles := workspacePackageFiles(pkg, resolver)
		if len(wsFiles) == 0 && len(pkg.Errors) == 0 {
			continue
		}
		if len(pkg.Errors) > 0 {
			out.packagesFailed++
			recordPackageErrors(pkg, wsFiles, resolver, out.failed, &out.blockers, &out.moduleErrors, relMod)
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
		if err := ctx.Err(); err != nil {
			return abortTimeout("extract_package_edges", err)
		}
		out.edges = append(out.edges, extractPackageEdges(pkg, resolver)...)
		out.roots = append(out.roots, extractPackageRoots(pkg, resolver)...)
	}

	concretes, implEdges, extRoots, err := extractImplementsAndExternalRoots(ctx, cleanPkgs, resolver)
	if err != nil {
		return abortTimeout("extract_implements", err)
	}
	out.edges = append(out.edges, implEdges...)
	out.roots = append(out.roots, extRoots...)

	rtaRes, err := extractRTACallGraphEdges(ctx, cleanPkgs, resolver, out.roots)
	if err != nil {
		phase := rtaRes.abortedPhase
		if phase == "" {
			phase = "rta"
		}
		return abortTimeout(phase, err)
	}
	out.rtaSkippedUnseeded = rtaRes.skippedUnseeded
	out.edges = append(out.edges, rtaRes.edges...)

	dispatchEdges, err := extractWorkspaceInterfaceDispatch(ctx, cleanPkgs, concretes, rtaRes.coveredUIDs, resolver)
	if err != nil {
		return abortTimeout("workspace_interface_dispatch", err)
	}
	out.edges = append(out.edges, dispatchEdges...)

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
