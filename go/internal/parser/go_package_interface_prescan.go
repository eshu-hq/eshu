// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package parser

import (
	"fmt"
	"path/filepath"
	"strings"
	"sync"

	"github.com/eshu-hq/eshu/go/internal/cpubudget"
	golangparser "github.com/eshu-hq/eshu/go/internal/parser/golang"
	tree_sitter "github.com/tree-sitter/go-tree-sitter"
)

// defaultPackagePrescanWorkerCap matches the snapshot parse-worker default.
const defaultPackagePrescanWorkerCap = 8

// effectivePackagePrescanWorkers normalizes the worker count callers request,
// defaulting to min(UsableCPUs, 8) and clamping positive overrides to 2x CPUs.
func effectivePackagePrescanWorkers(configured int) int {
	cpu := cpubudget.UsableCPUs()
	if configured <= 0 {
		if cpu < defaultPackagePrescanWorkerCap {
			return cpu
		}
		return defaultPackagePrescanWorkerCap
	}
	if configured > cpu*2 {
		return cpu * 2
	}
	return configured
}

// PreScanGoPackageSemanticRoots returns package-level Go reachability evidence
// collected before per-file parsing, delegating to the default worker pool.
func (e *Engine) PreScanGoPackageSemanticRoots(
	repoRoot string,
	paths []string,
) (GoPackageSemanticRoots, error) {
	return e.PreScanGoPackageSemanticRootsWithWorkers(repoRoot, paths, 0)
}

// PreScanGoPackageSemanticRootsWithWorkers is the worker-count-aware variant
// of PreScanGoPackageSemanticRoots. Per-file parse passes run on a pool of
// size effectivePackagePrescanWorkers(workers); aggregation stays sequential
// in caller-supplied file order for determinism.
func (e *Engine) PreScanGoPackageSemanticRootsWithWorkers(
	repoRoot string,
	paths []string,
	workers int,
) (GoPackageSemanticRoots, error) {
	orderedPaths, err := e.ResolveGoPrescanPaths(repoRoot, paths)
	if err != nil {
		return nil, err
	}
	evidenceByPath, err := e.PreScanGoFileEvidence(repoRoot, orderedPaths, workers)
	if err != nil {
		return nil, err
	}
	packageInterfaceReturns := AggregateGoPackageInterfaceReturns(orderedPaths, evidenceByPath)
	chainedByPath, err := e.PreScanGoChainedMethodCallRoots(repoRoot, orderedPaths, packageInterfaceReturns, workers)
	if err != nil {
		return nil, err
	}
	return AggregateGoPackageSemanticRoots(repoRoot, orderedPaths, evidenceByPath, chainedByPath)
}

// ResolveGoPrescanPaths filters and resolves Go source paths under repoRoot in
// caller-supplied order.
func (e *Engine) ResolveGoPrescanPaths(repoRoot string, paths []string) ([]string, error) {
	resolvedRepoRoot, err := filepath.Abs(repoRoot)
	if err != nil {
		return nil, fmt.Errorf("resolve go package interface prescan repo root %q: %w", repoRoot, err)
	}
	out := make([]string, 0, len(paths))
	for _, rawPath := range paths {
		resolvedPath, err := filepath.Abs(rawPath)
		if err != nil {
			return nil, fmt.Errorf("resolve go package interface prescan path %q: %w", rawPath, err)
		}
		rel, err := filepath.Rel(resolvedRepoRoot, resolvedPath)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			continue
		}
		definition, ok := e.registry.LookupByPath(resolvedPath)
		if !ok || definition.Language != "go" {
			continue
		}
		out = append(out, resolvedPath)
	}
	return out, nil
}

// PreScanGoFileEvidence runs Pass 1 (per-file Go semantic evidence) over paths
// on the package prescan worker pool, keyed by resolved absolute path.
func (e *Engine) PreScanGoFileEvidence(
	repoRoot string,
	paths []string,
	workers int,
) (map[string]*golangparser.PrescanFileEvidence, error) {
	orderedPaths, err := e.ResolveGoPrescanPaths(repoRoot, paths)
	if err != nil {
		return nil, err
	}
	prescanFiles := make([]prescanFile, len(orderedPaths))
	for i, p := range orderedPaths {
		prescanFiles[i] = prescanFile{resolvedPath: p, packageDir: filepath.Dir(p)}
	}
	workerCount := effectivePackagePrescanWorkers(workers)
	if err := e.runPackagePrescanPass(workerCount, prescanFiles, func(parser *tree_sitter.Parser, idx int) error {
		evidence, err := golangparser.PreScanFileEvidence(parser, prescanFiles[idx].resolvedPath)
		if err != nil {
			return err
		}
		prescanFiles[idx].evidence = evidence
		return nil
	}); err != nil {
		return nil, err
	}
	out := make(map[string]*golangparser.PrescanFileEvidence, len(prescanFiles))
	for _, fe := range prescanFiles {
		out[fe.resolvedPath] = fe.evidence
	}
	return out, nil
}

// AggregateGoPackageInterfaceReturns combines per-file local interface return
// metadata by package directory in caller-supplied file order (Pass 4).
func AggregateGoPackageInterfaceReturns(
	orderedPaths []string,
	evidenceByPath map[string]*golangparser.PrescanFileEvidence,
) map[string]map[string]string {
	packageInterfaceReturns := make(map[string]map[string]string)
	for _, resolvedPath := range orderedPaths {
		evidence := evidenceByPath[resolvedPath]
		if evidence == nil || len(evidence.LocalInterfaceImportedMethodReturns) == 0 {
			continue
		}
		pkgDir := filepath.Dir(resolvedPath)
		if packageInterfaceReturns[pkgDir] == nil {
			packageInterfaceReturns[pkgDir] = make(map[string]string)
		}
		for key, typeName := range evidence.LocalInterfaceImportedMethodReturns {
			packageInterfaceReturns[pkgDir][key] = typeName
		}
	}
	return packageInterfaceReturns
}

// PreScanGoChainedMethodCallRoots runs Pass 5 (chained method call roots using
// package-level interface returns) over paths whose package has non-empty
// interface returns, keyed by resolved absolute path.
func (e *Engine) PreScanGoChainedMethodCallRoots(
	repoRoot string,
	paths []string,
	packageInterfaceReturns map[string]map[string]string,
	workers int,
) (map[string]golangparser.GoDirectMethodCallRoots, error) {
	orderedPaths, err := e.ResolveGoPrescanPaths(repoRoot, paths)
	if err != nil {
		return nil, err
	}
	prescanFiles := make([]prescanFile, 0, len(orderedPaths))
	for _, p := range orderedPaths {
		pkgDir := filepath.Dir(p)
		if len(packageInterfaceReturns[pkgDir]) == 0 {
			continue
		}
		prescanFiles = append(prescanFiles, prescanFile{resolvedPath: p, packageDir: pkgDir})
	}
	chainedPerFile := make([]golangparser.GoDirectMethodCallRoots, len(prescanFiles))
	workerCount := effectivePackagePrescanWorkers(workers)
	if err := e.runPackagePrescanPass(workerCount, prescanFiles, func(parser *tree_sitter.Parser, idx int) error {
		interfaceReturns := packageInterfaceReturns[prescanFiles[idx].packageDir]
		fileRoots, err := golangparser.ImportedDirectMethodCallRootsWithInterfaceReturns(parser, prescanFiles[idx].resolvedPath, interfaceReturns)
		if err != nil {
			return err
		}
		chainedPerFile[idx] = fileRoots
		return nil
	}); err != nil {
		return nil, err
	}
	out := make(map[string]golangparser.GoDirectMethodCallRoots, len(prescanFiles))
	for i, fe := range prescanFiles {
		if chainedPerFile[i] == nil {
			out[fe.resolvedPath] = golangparser.GoDirectMethodCallRoots{}
		} else {
			out[fe.resolvedPath] = chainedPerFile[i]
		}
	}
	return out, nil
}

// AggregateGoPackageSemanticRoots folds Pass 1 per-file evidence and Pass 5
// per-file chained roots across orderedPaths in memory, producing byte-identical
// output to PreScanGoPackageSemanticRootsWithWorkers.
func AggregateGoPackageSemanticRoots(
	repoRoot string,
	orderedPaths []string,
	evidenceByPath map[string]*golangparser.PrescanFileEvidence,
	chainedByPath map[string]golangparser.GoDirectMethodCallRoots,
) (GoPackageSemanticRoots, error) {
	resolvedRepoRoot, err := filepath.Abs(repoRoot)
	if err != nil {
		return nil, fmt.Errorf("resolve go package interface prescan repo root %q: %w", repoRoot, err)
	}
	packageDirs := make(map[string]struct{})
	prescanFiles := make([]prescanFile, 0, len(orderedPaths))
	for _, resolvedPath := range orderedPaths {
		pkgDir := filepath.Dir(resolvedPath)
		packageDirs[pkgDir] = struct{}{}
		prescanFiles = append(prescanFiles, prescanFile{
			resolvedPath: resolvedPath,
			packageDir:   pkgDir,
			evidence:     evidenceByPath[resolvedPath],
		})
	}

	packageImportPaths := make(map[string]string)
	modulePathsByDir := make(map[string]string)
	for packageDir := range packageDirs {
		if importPath, ok := golangparser.GoImportPathForNearestModule(resolvedRepoRoot, packageDir, modulePathsByDir); ok {
			packageImportPaths[packageDir] = importPath
		}
	}
	for i := range prescanFiles {
		prescanFiles[i].importPath = packageImportPaths[prescanFiles[i].packageDir]
	}

	results := make(GoPackageSemanticRoots, len(packageDirs))
	for packageDir := range packageDirs {
		options := results[packageDir]
		options.ImportPath = packageImportPaths[packageDir]
		options.ImportedInterfaceParamMethods = make(GoImportedInterfaceParamMethods)
		options.DirectMethodCallRoots = make(GoDirectMethodCallRoots)
		results[packageDir] = options
	}

	for _, fe := range prescanFiles {
		if fe.evidence == nil || len(fe.evidence.ImportedInterfaceParamMethods) == 0 {
			continue
		}
		options := results[fe.packageDir]
		mergeGoImportedInterfaceParamMethods(
			options.ImportedInterfaceParamMethods,
			GoImportedInterfaceParamMethods(fe.evidence.ImportedInterfaceParamMethods),
		)
		results[fe.packageDir] = options
	}

	if len(packageImportPaths) > 0 {
		qualifiedTargets := make(GoImportedInterfaceParamMethods)
		for _, fe := range prescanFiles {
			if fe.importPath == "" || fe.evidence == nil {
				continue
			}
			for functionName, byIndex := range fe.evidence.ExportedInterfaceParamMethods {
				key := strings.ToLower(fe.importPath + "." + functionName)
				if _, ok := qualifiedTargets[key]; !ok {
					qualifiedTargets[key] = make(map[int][]string)
				}
				for index, methods := range byIndex {
					qualifiedTargets[key][index] = appendUniqueGoMethods(qualifiedTargets[key][index], methods)
				}
			}
		}
		for packageDir := range packageDirs {
			options := results[packageDir]
			mergeGoImportedInterfaceParamMethods(options.ImportedInterfaceParamMethods, qualifiedTargets)
			results[packageDir] = options
		}
	}

	directMethodRoots := make(GoDirectMethodCallRoots)
	for _, fe := range prescanFiles {
		if fe.evidence != nil {
			mergeGoDirectMethodCallRoots(directMethodRoots, GoDirectMethodCallRoots(fe.evidence.ImportedDirectMethodCallRoots))
		}
	}
	chainedDirectMethodRoots := make(GoDirectMethodCallRoots)
	for _, fe := range prescanFiles {
		if fileRoots := chainedByPath[fe.resolvedPath]; len(fileRoots) > 0 {
			mergeGoDirectMethodCallRoots(chainedDirectMethodRoots, GoDirectMethodCallRoots(fileRoots))
		}
	}
	mergeGoDirectMethodCallRoots(directMethodRoots, chainedDirectMethodRoots)
	for packageDir, importPath := range packageImportPaths {
		options := results[packageDir]
		mergeGoDirectMethodCallRootsForImportPath(options.DirectMethodCallRoots, directMethodRoots, importPath)
		results[packageDir] = options
	}

	packageInterfaces := make(map[string]map[string][]string)
	packageConstraints := make(map[string][]string)
	packageMethods := make(map[string][]string)
	for _, fe := range prescanFiles {
		if fe.evidence == nil {
			continue
		}
		if len(fe.evidence.LocalInterfaceMethods) > 0 && packageInterfaces[fe.packageDir] == nil {
			packageInterfaces[fe.packageDir] = make(map[string][]string)
		}
		for name, methods := range fe.evidence.LocalInterfaceMethods {
			packageInterfaces[fe.packageDir][name] = appendUniqueGoMethods(packageInterfaces[fe.packageDir][name], methods)
		}
		packageConstraints[fe.packageDir] = appendUniqueGoMethods(packageConstraints[fe.packageDir], fe.evidence.GenericConstraintInterfaceNames)
		packageMethods[fe.packageDir] = appendUniqueGoMethods(packageMethods[fe.packageDir], fe.evidence.MethodDeclarationKeys)
	}
	for packageDir, importPath := range packageImportPaths {
		options := results[packageDir]
		for _, constraint := range packageConstraints[packageDir] {
			requiredMethods := packageInterfaces[packageDir][constraint]
			if len(requiredMethods) == 0 {
				continue
			}
			for _, methodKey := range packageMethods[packageDir] {
				_, methodName, ok := strings.Cut(methodKey, ".")
				if !ok || !goMethodListContains(requiredMethods, methodName) {
					continue
				}
				qualifiedKey := strings.ToLower(importPath + "." + methodKey)
				options.DirectMethodCallRoots[qualifiedKey] = appendUniqueGoMethods(
					options.DirectMethodCallRoots[qualifiedKey],
					[]string{"go.generic_constraint_method"},
				)
			}
		}
		results[packageDir] = options
	}
	return results, nil
}

func goMethodListContains(methods []string, method string) bool {
	normalized := strings.ToLower(strings.TrimSpace(method))
	for _, candidate := range methods {
		if candidate == normalized {
			return true
		}
	}
	return false
}

// prescanFile is the per-file working set the parent passes between worker
// pool steps. Declared at file scope so the worker-pool helper can name the
// type in its signature; pass-1 workers populate the evidence slot, and the
// post-parse aggregation loop in PreScanGoPackageSemanticRootsWithWorkers
// reads each slot in original order.
type prescanFile struct {
	resolvedPath string
	packageDir   string
	importPath   string
	evidence     *golangparser.PrescanFileEvidence
}

// runPackagePrescanPass dispatches one job per file index across a worker
// pool capped to the number of files. Each worker owns its own tree-sitter
// parser (tree-sitter parsers are not safe for concurrent use) and reuses it
// across every file it processes. The first non-nil error any worker returns
// is reported back to the caller after all workers finish.
//
// Workers do not synchronize on file results — work is expected to write to
// pre-allocated slots in a caller-owned slice indexed by job index, which
// preserves byte-identical aggregation order across runs.
func (e *Engine) runPackagePrescanPass(
	workers int,
	files []prescanFile,
	work func(parser *tree_sitter.Parser, idx int) error,
) error {
	workers = packagePrescanPassWorkerCount(workers, len(files))
	if workers == 0 {
		return nil
	}

	jobs := make(chan int, len(files))
	for i := range files {
		jobs <- i
	}
	close(jobs)

	var (
		wg       sync.WaitGroup
		errMu    sync.Mutex
		firstErr error
	)
	setErr := func(err error) {
		if err == nil {
			return
		}
		errMu.Lock()
		if firstErr == nil {
			firstErr = err
		}
		errMu.Unlock()
	}

	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			parser, err := e.runtime.Parser("go")
			if err != nil {
				setErr(err)
				return
			}
			defer e.runtime.PutParser("go", parser)
			for idx := range jobs {
				if err := work(parser, idx); err != nil {
					setErr(err)
				}
			}
		}()
	}
	wg.Wait()
	return firstErr
}

func packagePrescanPassWorkerCount(workers int, fileCount int) int {
	if fileCount <= 0 {
		return 0
	}
	if workers < 1 {
		return 1
	}
	if workers > fileCount {
		return fileCount
	}
	return workers
}

func mergeGoImportedInterfaceParamMethods(
	target GoImportedInterfaceParamMethods,
	source GoImportedInterfaceParamMethods,
) {
	for functionName, byIndex := range source {
		if _, ok := target[functionName]; !ok {
			target[functionName] = make(map[int][]string)
		}
		for index, methods := range byIndex {
			target[functionName][index] = appendUniqueGoMethods(target[functionName][index], methods)
		}
	}
}

func appendUniqueGoMethods(target []string, methods []string) []string {
	for _, method := range methods {
		trimmed := strings.TrimSpace(strings.ToLower(method))
		if trimmed == "" {
			continue
		}
		found := false
		for _, existing := range target {
			if existing == trimmed {
				found = true
				break
			}
		}
		if !found {
			target = append(target, trimmed)
		}
	}
	return target
}

func mergeGoDirectMethodCallRoots(target GoDirectMethodCallRoots, source GoDirectMethodCallRoots) {
	for key, kinds := range source {
		target[key] = appendUniqueGoMethods(target[key], kinds)
	}
}

func mergeGoDirectMethodCallRootsForImportPath(
	target GoDirectMethodCallRoots,
	source GoDirectMethodCallRoots,
	importPath string,
) {
	prefix := strings.ToLower(strings.TrimSpace(importPath)) + "."
	for key, kinds := range source {
		if strings.HasPrefix(key, prefix) {
			target[key] = appendUniqueGoMethods(target[key], kinds)
		}
	}
}
