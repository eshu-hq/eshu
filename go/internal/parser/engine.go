// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package parser

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	cabalparser "github.com/eshu-hq/eshu/go/internal/parser/cabal"
	"github.com/eshu-hq/eshu/go/internal/parser/content"
	deployconfig "github.com/eshu-hq/eshu/go/internal/parser/deploy/config"
	javaparser "github.com/eshu-hq/eshu/go/internal/parser/java"
	"github.com/eshu-hq/eshu/go/internal/parser/shared"
)

// Engine owns native parser dispatch.
type Engine struct {
	registry Registry
	runtime  *Runtime
}

// DefaultEngine constructs the native parser engine for the built-in registry.
func DefaultEngine() (*Engine, error) {
	return NewEngine(DefaultRegistry(), NewRuntime())
}

// NewEngine constructs one parser engine instance.
func NewEngine(registry Registry, runtime *Runtime) (*Engine, error) {
	if runtime == nil {
		return nil, fmt.Errorf("parser runtime is required")
	}
	return &Engine{
		registry: registry,
		runtime:  runtime,
	}, nil
}

// ParsePath parses one file through the built-in engine contract.
func (e *Engine) ParsePath(
	repoRoot string,
	path string,
	isDependency bool,
	options Options,
) (map[string]any, error) {
	resolvedRepoRoot, err := filepath.Abs(repoRoot)
	if err != nil {
		return nil, fmt.Errorf("resolve repo root %q: %w", repoRoot, err)
	}
	resolvedPath, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve path %q: %w", path, err)
	}

	definition, ok := e.registry.LookupByPath(resolvedPath)
	if !ok {
		return nil, fmt.Errorf("no parser registered for %q", resolvedPath)
	}

	// Prime the shared single-read cache with original bytes so the language
	// parser dispatched by parseDefinition (via shared.ReadSource or the local
	// readSource) and the content-metadata inference below reuse one physical
	// disk read. Readers
	// normalize their parser view; evidence that binds to raw source bytes
	// retains the original view. If the read fails here, nothing
	// is primed and both call sites fall back to their normal independent
	// read-and-fail behavior, so error handling is unchanged.
	_, primedSource, primeErr := shared.ReadSourceWithOriginal(resolvedPath)
	if primeErr == nil {
		primeSource(resolvedPath, primedSource)
		defer clearSource(resolvedPath)
	}

	payload, err := e.parseDefinition(resolvedRepoRoot, definition, resolvedPath, isDependency, options)
	if err != nil {
		return nil, err
	}
	if source, readErr := readSource(resolvedPath); readErr == nil {
		sourceText := string(source)
		var metadata content.Metadata
		if !content.ShouldSkip(resolvedPath, sourceText) {
			metadata = content.Infer(resolvedPath, sourceText)
		}
		if strings.TrimSpace(metadata.ArtifactType) != "" {
			payload["artifact_type"] = metadata.ArtifactType
		}
		if strings.TrimSpace(metadata.TemplateDialect) != "" {
			payload["template_dialect"] = metadata.TemplateDialect
		}
		payload["iac_relevant"] = metadata.IACRelevant
	}
	payload["repo_path"] = resolvedRepoRoot
	return payload, nil
}

// PreScanPaths returns the import-map contract used by the collector prescan path.
func (e *Engine) PreScanPaths(paths []string) (map[string][]string, error) {
	importsMap, _, _, err := e.preScanPathsWithRoot("", paths, 1, false)
	return importsMap, err
}

// PreScanRepositoryPaths returns the import-map contract used by collectors
// that already know the repository root and want prescan logic bounded to it.
func (e *Engine) PreScanRepositoryPaths(repoRoot string, paths []string) (map[string][]string, error) {
	importsMap, _, _, err := e.preScanPathsWithRoot(repoRoot, paths, 1, false)
	return importsMap, err
}

// PreScanRepositoryPathsWithWorkers returns repository-bounded pre-scan
// results using a bounded worker pool. Results are merged after workers finish
// so callers keep deterministic output ordering while large repositories avoid
// a single serial parser bottleneck before the normal parse stage.
func (e *Engine) PreScanRepositoryPathsWithWorkers(repoRoot string, paths []string, workers int) (map[string][]string, error) {
	importsMap, _, _, err := e.preScanPathsWithRoot(repoRoot, paths, workers, false)
	return importsMap, err
}

// PreScanFileStat carries one file's pre-scan language attribution and wall
// time so callers can build a per-language cost summary (mirroring the
// parse-stage parseLanguageStats) for the pre_scan stage. Path is the
// resolved absolute path; Language is empty when the file had no registered
// parser or its provider/language does not implement pre-scan (no work was
// actually dispatched, so it must not be counted as a zero-duration sample).
type PreScanFileStat struct {
	Path            string
	Language        string
	DurationSeconds float64
}

// PreScanRepositoryPathsWithWorkersStats is the stats-returning counterpart to
// PreScanRepositoryPathsWithWorkers, used by collectors that need to attribute
// pre_scan wall time per language (#4767). It performs the identical scan —
// same worker pool, same merge and sort behavior, same import-map contract —
// and additionally returns one PreScanFileStat per file that actually
// dispatched to a language pre-scanner, so an operator-facing summary reflects
// only the pre_scan work that really ran.
func (e *Engine) PreScanRepositoryPathsWithWorkersStats(
	repoRoot string, paths []string, workers int,
) (map[string][]string, []PreScanFileStat, error) {
	importsMap, stats, _, err := e.preScanPathsWithRoot(repoRoot, paths, workers, false)
	return importsMap, stats, err
}

func (e *Engine) preScanPathsWithRoot(
	repoRoot string, paths []string, workers int, tolerateOversize bool,
) (map[string][]string, []PreScanFileStat, []PreScanSkip, error) {
	resolvedRepoRoot := strings.TrimSpace(repoRoot)
	if resolvedRepoRoot != "" {
		absRepoRoot, err := filepath.Abs(resolvedRepoRoot)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("resolve prescan repo root %q: %w", repoRoot, err)
		}
		resolvedRepoRoot = absRepoRoot
	}

	if workers <= 1 || len(paths) <= 1 {
		return e.preScanPathsSequential(resolvedRepoRoot, paths, tolerateOversize)
	}
	return e.preScanPathsConcurrent(resolvedRepoRoot, paths, workers, tolerateOversize)
}

// preScanOnePath dispatches one file to the language-specific import-map
// scanner without mutating shared result state. The returned result's
// dispatched flag is true only when a language pre-scanner actually ran, so
// unregistered files and languages without pre-scan support never contribute
// a spurious zero-duration PreScanFileStat sample (see stat()).
func (e *Engine) preScanOnePath(resolvedRepoRoot string, rawPath string) (preScanPathResult, error) {
	resolvedPath, err := filepath.Abs(rawPath)
	if err != nil {
		return preScanPathResult{}, fmt.Errorf("resolve prescan path %q: %w", rawPath, err)
	}

	definition, ok := e.registry.LookupByPath(resolvedPath)
	if !ok {
		return preScanPathResult{}, nil
	}

	var names []string
	startedAt := time.Now()
	if definition.Provider != nil {
		if !definition.Provider.Capabilities().PreScan {
			return preScanPathResult{}, nil
		}
		names, err = definition.Provider.PreScan(PreScanRequest{
			RepoRoot: resolvedRepoRoot,
			Path:     resolvedPath,
		})
		if err != nil {
			return preScanPathResult{}, err
		}
		return preScanPathResult{
			path:            resolvedPath,
			names:           names,
			language:        definition.Language,
			durationSeconds: time.Since(startedAt).Seconds(),
			dispatched:      true,
		}, nil
	}
	if IsDerivedPreScanLanguage(definition.Language) {
		derivedLanguagePreScanDispatchCount.Add(1)
	}
	switch definition.Language {
	case "c":
		names, err = e.preScanC(resolvedPath)
	case "c_sharp":
		names, err = e.preScanCSharp(resolvedPath)
	case "cpp":
		names, err = e.preScanCPP(resolvedPath)
	case "cabal":
		names = nil
	case "dart":
		names, err = e.preScanDart(resolvedPath)
	case "elixir":
		names, err = e.preScanElixir(resolvedPath)
	case "haskell":
		names, err = e.preScanHaskell(resolvedPath)
	case "javascript":
		names, err = e.preScanJavaScriptLike(resolvedRepoRoot, resolvedPath, "javascript", "javascript")
	case "java":
		names, err = e.preScanJava(resolvedPath)
	case "java_metadata":
		names = nil
	case "kotlin":
		names, err = e.preScanKotlin(resolvedRepoRoot, resolvedPath)
	case "nuget_project":
		names = nil
	case "perl":
		names, err = e.preScanPerl(resolvedPath)
	case "php":
		names, err = e.preScanPHP(resolvedPath)
	case "python":
		names, err = e.preScanPython(resolvedPath)
	case "ruby":
		names, err = e.preScanRuby(resolvedPath)
	case "go":
		names, err = e.preScanGo(resolvedPath)
	case "groovy":
		names, err = e.preScanGroovy(resolvedPath)
	case "rust":
		names, err = e.preScanRust(resolvedPath)
	case "scala":
		names, err = e.preScanScala(resolvedPath)
	case "swift":
		names, err = e.preScanSwift(resolvedPath)
	case "tsx":
		names, err = e.preScanJavaScriptLike(resolvedRepoRoot, resolvedPath, "tsx", "tsx")
	case "typescript":
		names, err = e.preScanJavaScriptLike(resolvedRepoRoot, resolvedPath, "typescript", "typescript")
	default:
		return preScanPathResult{}, nil
	}
	if err != nil {
		return preScanPathResult{}, err
	}
	return preScanPathResult{
		path:            resolvedPath,
		names:           names,
		language:        definition.Language,
		durationSeconds: time.Since(startedAt).Seconds(),
		dispatched:      true,
	}, nil
}

func (e *Engine) parseDefinition(
	repoRoot string,
	definition Definition,
	resolvedPath string,
	isDependency bool,
	options Options,
) (map[string]any, error) {
	if definition.Provider != nil {
		return definition.Provider.Parse(ParseRequest{
			RepoRoot:     repoRoot,
			Path:         resolvedPath,
			IsDependency: isDependency,
			Options:      options,
		})
	}
	switch definition.Language {
	case "c":
		return e.parseC(repoRoot, resolvedPath, isDependency, options)
	case "c_sharp":
		return e.parseCSharp(resolvedPath, isDependency, options)
	case "cpp":
		return e.parseCPP(repoRoot, resolvedPath, isDependency, options)
	case "cabal":
		// Metadata-only: the cabal sub-package owns the tested-with reader;
		// the single call stays inline so the capped parser directory grows
		// by no file (#9308).
		return cabalparser.Parse(resolvedPath, isDependency, shared.Options{
			IndexSource:   options.IndexSource,
			VariableScope: options.VariableScope,
		})
	case "dart":
		return e.parseDart(resolvedPath, isDependency, options)
	case "dockerfile":
		return e.parseDockerfile(resolvedPath, isDependency, options)
	case "elixir":
		return e.parseElixir(resolvedPath, isDependency, options)
	case "haskell":
		return e.parseHaskell(resolvedPath, isDependency, options)
	case "javascript":
		return e.parseJavaScriptLike(repoRoot, resolvedPath, "javascript", "javascript", isDependency, options)
	case "json":
		return e.parseJSON(resolvedPath, isDependency, options)
	case "java":
		return e.parseJava(resolvedPath, isDependency, options)
	case "java_metadata":
		return javaparser.ParseMetadata(resolvedPath, isDependency)
	case "kotlin":
		return e.parseKotlin(repoRoot, resolvedPath, isDependency, options)
	case "npmrc":
		return parseNpmrc(resolvedPath, isDependency, options)
	case "nuget_project":
		return parseNuGetProject(resolvedPath, isDependency, options)
	case "perl":
		return e.parsePerl(resolvedPath, isDependency, options)
	case "perl_cpanfile":
		// The content-store policy keeps metadata only. The runtime reader
		// reads original bytes in the collector and emits guarded facts.
		return basePayload(resolvedPath, "perl_cpanfile", isDependency), nil
	case "php_config":
		return parsePHPConfig(resolvedPath, isDependency)
	case "deploy_config":
		return deployconfig.Parse(resolvedPath, isDependency)
	case "php":
		return e.parsePHP(repoRoot, resolvedPath, isDependency, options)
	case "python":
		return e.parsePython(repoRoot, resolvedPath, isDependency, options)
	case "python_requirements":
		return parsePythonRequirements(resolvedPath, isDependency)
	case "python_toml":
		return parsePythonTOML(resolvedPath, isDependency)
	case "ruby":
		return e.parseRuby(resolvedPath, isDependency, options)
	case "rust":
		return e.parseRust(repoRoot, resolvedPath, isDependency, options)
	case "go":
		return e.parseGo(resolvedPath, isDependency, options)
	case "gomod":
		return e.parseGoModule(resolvedPath, isDependency, options)
	case "hcl", "tfvars":
		return e.parseHCL(repoRoot, resolvedPath, isDependency, options)
	case "gradle", "gradle_wrapper", "sbt", "sbt_properties":
		return e.parseJVMBuild(definition.Language, repoRoot, resolvedPath, isDependency, options)
	case "groovy":
		return e.parseGroovy(resolvedPath, isDependency, options)
	case "maven":
		return e.parseMaven(resolvedPath, isDependency, options)
	case "scala":
		return e.parseScala(resolvedPath, isDependency, options)
	case "sql":
		return e.parseSQL(resolvedPath, isDependency, options)
	case "swift":
		return e.parseSwift(resolvedPath, isDependency, options)
	case "tsx":
		return e.parseJavaScriptLike(repoRoot, resolvedPath, "tsx", "tsx", isDependency, options)
	case "typescript":
		return e.parseJavaScriptLike(repoRoot, resolvedPath, "typescript", "typescript", isDependency, options)
	case "raw_text":
		return parseRawText(resolvedPath, isDependency), nil
	case "runtime_txt":
		// The content-store policy keeps metadata only. The runtime reader
		// reads original bytes in the collector and emits guarded facts.
		return basePayload(resolvedPath, "raw_text", isDependency), nil
	case "node_lockfile":
		return e.parseNodeLockfile(resolvedPath, isDependency, options)
	case "yaml", "yarnrc":
		return e.parseYAML(repoRoot, resolvedPath, isDependency, options)
	default:
		return nil, fmt.Errorf(
			"parser %q for language %q is not implemented in the native engine yet",
			definition.ParserKey,
			definition.Language,
		)
	}
}

// readSource reads one parser input file, reusing any bytes primeSource
// cached for this exact path during the current ParsePath call instead of
// issuing a second physical read. It delegates to shared.ReadSource, the same
// single-read-cache-aware helper every language sub-package under
// go/internal/parser calls, so the engine-local raw_text reader and the
// language parsers observe one physical disk read per ParsePath call.
func readSource(path string) ([]byte, error) {
	return shared.ReadSource(path)
}

// primeSource stores path's already-read bytes so every readSource and
// shared.ReadSource call for this exact path during the current ParsePath
// call reuses them instead of reading the file again.
func primeSource(path string, body []byte) {
	shared.PrimeSource(path, body)
}

// clearSource removes any cache entry primeSource stored for path. Callers
// MUST defer this immediately after priming so the cache never leaks into an
// unrelated ParsePath call or observes stale content on a later parse of the
// same path.
func clearSource(path string) {
	shared.ClearSource(path)
}
