// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package exactdeadcode

import (
	"go/parser"
	"go/token"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

var goGeneratedHeaderRE = regexp.MustCompile(`^// Code generated .* DO NOT EDIT\.$`)

// IsGoTestFile reports whether relPath is a Go test file (*_test.go).
func IsGoTestFile(relPath string) bool {
	return strings.HasSuffix(normalizeRelPath(relPath), "_test.go")
}

// IsGeneratedGoSource reports whether src carries the standard Go generated-file
// marker (`^// Code generated .* DO NOT EDIT\.$`). When src parses as Go, only
// actual comments are inspected so string literals cannot false-positive.
func IsGeneratedGoSource(src []byte) bool {
	if len(src) == 0 {
		return false
	}
	fset := token.NewFileSet()
	if file, err := parser.ParseFile(fset, "", src, parser.ParseComments); err == nil && file != nil {
		for _, cg := range file.Comments {
			for _, c := range cg.List {
				line := strings.TrimRight(c.Text, "\r")
				if goGeneratedHeaderRE.MatchString(line) {
					return true
				}
			}
		}
		return false
	}
	for line := range strings.SplitSeq(string(src), "\n") {
		if goGeneratedHeaderRE.MatchString(strings.TrimRight(line, "\r")) {
			return true
		}
	}
	return false
}

// ClassifyGoRoots merges pre-extracted snapshot.Roots with derived Go roots
// (main/init entrypoints, library_public_api, modeled signature callbacks,
// generated files, decorator overrides, and Go test roots) without duplicates.
func ClassifyGoRoots(snapshot Snapshot, opts Options) []SymbolRootRecord {
	fileByPath := make(map[string]FileRecord, len(snapshot.Files))
	for _, f := range snapshot.Files {
		f.Path = normalizeRelPath(f.Path)
		fileByPath[f.Path] = f
	}

	mainDirs := discoverMainDirs(snapshot, fileByPath)
	roots := make([]SymbolRootRecord, 0, len(snapshot.Roots)+len(snapshot.Nodes))

	for _, r := range snapshot.Roots {
		r.Path = normalizeRelPath(r.Path)
		roots = append(roots, r)
	}

	for _, n := range snapshot.Nodes {
		n.Path = normalizeRelPath(n.Path)
		if !isGoNode(n, fileByPath) {
			continue
		}
		f := fileByPath[n.Path]
		isTest := n.IsTest || isTestFileRecord(f) || IsGoTestFile(n.Path)
		isGenerated := f.IsGenerated

		if isGenerated {
			roots = append(roots, SymbolRootRecord{
				UID:      n.UID,
				Path:     n.Path,
				Category: RootCategoryGeneratedAndToolOwned,
				Kind:     "go.generated_file",
			})
		}

		if isTest {
			if n.Kind == "function" && n.Receiver == "" {
				if testKind, ok := goTestRootKind(n.Name); ok {
					roots = append(roots, SymbolRootRecord{
						UID:      n.UID,
						Path:     n.Path,
						Category: RootCategoryTestRoots,
						Kind:     testKind,
					})
				}
			}
			continue
		}

		if n.Kind == "function" && n.Receiver == "" {
			if n.Name == "init" {
				roots = append(roots, SymbolRootRecord{
					UID:      n.UID,
					Path:     n.Path,
					Category: RootCategoryLanguageEntrypoints,
					Kind:     "go.init_function",
				})
			} else if n.Name == "main" && isMainContext(n, mainDirs) {
				roots = append(roots, SymbolRootRecord{
					UID:      n.UID,
					Path:     n.Path,
					Category: RootCategoryLanguageEntrypoints,
					Kind:     "go.main_function",
				})
			}
		}

		if cb, ok := classifySignatureCallback(n); ok {
			roots = append(roots, cb)
		}

		if matchDecoratorOverride(n.Signature, opts.ExcludeDecorated) {
			roots = append(roots, SymbolRootRecord{
				UID:      n.UID,
				Path:     n.Path,
				Category: RootCategoryFrameworkCallbackRoots,
				Kind:     "go.user_decorator_override",
			})
		}

		if !opts.ClosedWorld && !isGenerated && isLibraryPublicAPI(n, mainDirs) {
			roots = append(roots, SymbolRootRecord{
				UID:      n.UID,
				Path:     n.Path,
				Category: RootCategoryLibraryPublicAPI,
				Kind:     "go.exported_package_symbol",
			})
		}
	}

	return dedupAndSortRoots(roots)
}

func discoverMainDirs(snapshot Snapshot, fileByPath map[string]FileRecord) map[string]bool {
	mainDirs := make(map[string]bool)
	for _, r := range snapshot.Roots {
		if r.Kind == "go.main_function" {
			mainDirs[pathDir(r.Path)] = true
		}
	}
	for _, n := range snapshot.Nodes {
		n.Path = normalizeRelPath(n.Path)
		if !isGoNode(n, fileByPath) {
			continue
		}
		if n.IsTest || isTestPath(n.Path, fileByPath) {
			continue
		}
		if n.Kind == "function" && n.Name == "main" && n.Receiver == "" && isMainPathOrModule(n) {
			mainDirs[pathDir(n.Path)] = true
		}
	}
	return mainDirs
}

func isMainFilePath(relPath string) bool {
	p := normalizeRelPath(relPath)
	return p == "main.go" || strings.HasSuffix(p, "/main.go")
}

func isMainPathOrModule(n NodeRecord) bool {
	if isMainFilePath(n.Path) || hasPathSegment(n.Path, "cmd") {
		return true
	}
	if n.ModulePath == "main" || strings.HasPrefix(n.Qualified, "main.") {
		return true
	}
	return false
}

func isMainContext(n NodeRecord, mainDirs map[string]bool) bool {
	if isMainPathOrModule(n) {
		return true
	}
	return mainDirs[pathDir(n.Path)]
}

func isLibraryPublicAPI(n NodeRecord, mainDirs map[string]bool) bool {
	exported := n.Exported || isGoExported(n.Name)
	if !exported {
		return false
	}
	if n.Kind == "method" && n.Receiver != "" && !isGoExported(n.Receiver) {
		return false
	}
	if hasPathSegment(n.Path, "internal") || hasPathSegment(n.Path, "cmd") {
		return false
	}
	if isMainContext(n, mainDirs) {
		return false
	}
	return true
}

func isNonLibraryExportedGoCandidate(n NodeRecord, opts Options, mainDirs map[string]bool) bool {
	if !isCallableKind(n.Kind) {
		return false
	}
	exported := n.Exported || isGoExported(n.Name)
	if !exported {
		return false
	}
	if n.Kind == "method" && n.Receiver != "" && !isGoExported(n.Receiver) {
		return false
	}
	if opts.ClosedWorld {
		return true
	}
	return hasPathSegment(n.Path, "internal") || hasPathSegment(n.Path, "cmd") || isMainContext(n, mainDirs)
}

func goTestRootKind(name string) (string, bool) {
	if name == "TestMain" {
		return "go.test_main", true
	}
	if hasGoTestingPrefix(name, "Test") {
		return "go.test_function", true
	}
	if hasGoTestingPrefix(name, "Benchmark") {
		return "go.benchmark_function", true
	}
	if hasGoTestingPrefix(name, "Fuzz") {
		return "go.fuzz_function", true
	}
	if hasGoTestingPrefix(name, "Example") {
		return "go.example_function", true
	}
	return "", false
}

func hasGoTestingPrefix(name, prefix string) bool {
	if !strings.HasPrefix(name, prefix) {
		return false
	}
	if len(name) == len(prefix) {
		return true
	}
	r, _ := utf8.DecodeRuneInString(name[len(prefix):])
	return !unicode.IsLower(r)
}

func classifySignatureCallback(n NodeRecord) (SymbolRootRecord, bool) {
	if n.Kind != "method" || n.Signature == "" {
		return SymbolRootRecord{}, false
	}
	switch n.Name {
	case "ServeHTTP":
		if strings.Contains(n.Signature, "ResponseWriter") && strings.Contains(n.Signature, "Request") {
			return SymbolRootRecord{
				UID:       n.UID,
				Path:      n.Path,
				Category:  RootCategoryHTTPAndRPCRoots,
				Kind:      "go.net_http_handler",
				Framework: FrameworkNetHTTP,
			}, true
		}
	case "Reconcile":
		if strings.Contains(n.Signature, "Request") && strings.Contains(n.Signature, "Result") {
			return SymbolRootRecord{
				UID:       n.UID,
				Path:      n.Path,
				Category:  RootCategoryFrameworkCallbackRoots,
				Kind:      "go.controller_runtime_reconciler",
				Framework: FrameworkControllerRuntime,
			}, true
		}
	case "SetupWithManager":
		if strings.Contains(n.Signature, "Manager") {
			return SymbolRootRecord{
				UID:       n.UID,
				Path:      n.Path,
				Category:  RootCategoryFrameworkCallbackRoots,
				Kind:      "go.controller_runtime_setup",
				Framework: FrameworkControllerRuntime,
			}, true
		}
	}
	return SymbolRootRecord{}, false
}

func matchDecoratorOverride(sig string, decorators []string) bool {
	if sig == "" || len(decorators) == 0 {
		return false
	}
	for _, dec := range decorators {
		dec = strings.TrimSpace(dec)
		if dec != "" && strings.Contains(sig, dec) {
			return true
		}
	}
	return false
}
