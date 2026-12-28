// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contentpolicy

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

var pureGoCoreTargets = []string{
	"./cmd/...",
	"./internal/devcmd/...",
	"./internal/collector/gitsatellite",
	"./internal/collector/githost/...",
	"./internal/storage/localgraph/...",
}

var forbiddenCorePackagePrefixes = []string{
	"github.com/eshu-hq/eshu/go/internal/parser",
	"github.com/eshu-hq/eshu/go/internal/collector/repo",
	"github.com/eshu-hq/eshu/go/internal/collector/git",
	"github.com/eshu-hq/eshu/go/internal/workflowimage",
}

var unconditionallyForbiddenGoModSubstrings = []string{
	"go-sitter-forest",
	"eshu-parser",
}

// allowedLocalgraphTreeSitterModules is the exact closed allowlist permitted
// for the build-tagged (`//go:build cgo`) optional tree-sitter AST bridge in
// go/internal/storage/localgraph/. It contains the 12 core tree-sitter modules
// plus the exact Swift grammar subpackage
// (`github.com/indigo-net/Brf.it/pkg/parser/treesitter/grammars/swift`, which
// backs Swift parity extraction in localgraph without allowlisting any other
// grammar under Brf.it). All parser-only grammar modules (dart, perl, sql,
// groovy, elixir, haskell, go, scala) and any new tree-sitter or treesitter
// dependency outside this set are forbidden.
var allowedLocalgraphTreeSitterModules = map[string]struct{}{
	"github.com/indigo-net/Brf.it/pkg/parser/treesitter/grammars/swift": {},
	"github.com/tree-sitter/go-tree-sitter":                             {},
	"github.com/tree-sitter-grammars/tree-sitter-kotlin":                {},
	"github.com/tree-sitter/tree-sitter-c":                              {},
	"github.com/tree-sitter/tree-sitter-c-sharp":                        {},
	"github.com/tree-sitter/tree-sitter-cpp":                            {},
	"github.com/tree-sitter/tree-sitter-java":                           {},
	"github.com/tree-sitter/tree-sitter-javascript":                     {},
	"github.com/tree-sitter/tree-sitter-php":                            {},
	"github.com/tree-sitter/tree-sitter-python":                         {},
	"github.com/tree-sitter/tree-sitter-ruby":                           {},
	"github.com/tree-sitter/tree-sitter-rust":                           {},
	"github.com/tree-sitter/tree-sitter-typescript":                     {},
}

// TestPureGoCoreBinariesHaveNoParserCollectorOrCGODeps pins the #13355 Wave 3A
// boundary: all commands under ./cmd/... and ./internal/devcmd/... plus
// internal/collector/gitsatellite, internal/collector/githost/..., and
// internal/storage/localgraph/... must resolve under CGO_ENABLED=0 with zero
// internal/parser, tree-sitter, internal/collector/repo,
// internal/collector/git, internal/workflowimage, or runtime/cgo dependencies.
//
// Under CGO_ENABLED=0, `go list -deps` itself fails closed if any transitive
// dependency requires a CGO-only tree-sitter grammar package (build constraints
// exclude all Go files), and the post-list scan additionally rejects pure-Go
// internal/parser, internal/collector/{repo,git}, internal/workflowimage,
// tree-sitter, and runtime/cgo packages.
func TestPureGoCoreBinariesHaveNoParserCollectorOrCGODeps(t *testing.T) {
	t.Parallel()

	goModuleDir := contentPolicyGoModuleDir(t)

	args := append([]string{"list", "-deps", "-f", "{{.ImportPath}}"}, pureGoCoreTargets...)
	cmd := exec.Command("go", args...)
	cmd.Dir = goModuleDir
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("CGO_ENABLED=0 go list -deps failed (fails closed on CGO-only tree-sitter or broken pure-Go core imports): %v\n%s", err, string(output))
	}

	if violations := findForbiddenCoreDeps(string(output)); len(violations) > 0 {
		t.Fatalf("pure-Go core targets pulled forbidden dependencies:\n%s", strings.Join(violations, "\n"))
	}
}

func findForbiddenCoreDeps(depsOutput string) []string {
	var violations []string
	for line := range strings.SplitSeq(depsOutput, "\n") {
		dep := strings.TrimSpace(line)
		if dep == "" {
			continue
		}
		if dep == "runtime/cgo" || hasTreeSitterSubstring(dep) || strings.Contains(strings.ToLower(dep), "go-sitter-forest") {
			violations = append(violations, dep)
			continue
		}
		for _, forbidden := range forbiddenCorePackagePrefixes {
			if dep == forbidden || strings.HasPrefix(dep, forbidden+"/") {
				violations = append(violations, dep)
				break
			}
		}
	}
	return violations
}

// TestGoModHasOnlyAllowlistedLocalgraphTreeSitterAndNoParserRefs pins the
// #13355 Wave 3A-2b cutover (as amended for #13408): go/go.mod must contain
// zero eshu-parser or go-sitter-forest module references and zero tree-sitter
// module references outside allowedLocalgraphTreeSitterModules.
func TestGoModHasOnlyAllowlistedLocalgraphTreeSitterAndNoParserRefs(t *testing.T) {
	t.Parallel()

	goModPath := filepath.Join(contentPolicyGoModuleDir(t), "go.mod")
	raw, err := os.ReadFile(goModPath)
	if err != nil {
		t.Fatalf("read %s: %v", goModPath, err)
	}
	if violations := findForbiddenGoModRefs(string(raw)); len(violations) > 0 {
		t.Fatalf("go/go.mod contains forbidden parser/tree-sitter module references:\n%s", strings.Join(violations, "\n"))
	}
}

// TestOnlyLocalgraphImportsTreeSitter scans every Go source file in go/ (across
// all build tags, including //go:build cgo) and fails if any file outside
// go/internal/storage/localgraph/ imports a tree-sitter, go-sitter-forest, or
// eshu-parser package. Even inside go/internal/storage/localgraph/, imports are
// restricted to allowedLocalgraphTreeSitterModules.
func TestOnlyLocalgraphImportsTreeSitter(t *testing.T) {
	t.Parallel()

	goModuleDir := contentPolicyGoModuleDir(t)
	localgraphDir := filepath.Join(goModuleDir, "internal", "storage", "localgraph")
	fset := token.NewFileSet()

	var violations []string
	walkErr := filepath.WalkDir(goModuleDir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			name := entry.Name()
			if name == ".git" || name == "vendor" || name == "testdata" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(entry.Name(), ".go") {
			return nil
		}

		parsed, parseErr := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if parseErr != nil {
			return parseErr
		}
		inLocalgraph := filepath.Dir(path) == localgraphDir
		relPath, relErr := filepath.Rel(goModuleDir, path)
		if relErr != nil {
			relPath = path
		}
		for _, spec := range parsed.Imports {
			impPath, unquoteErr := strconv.Unquote(spec.Path.Value)
			if unquoteErr != nil {
				continue
			}
			if violation := checkSourceFileTreeSitterImport(relPath, inLocalgraph, impPath); violation != "" {
				violations = append(violations, violation)
			}
		}
		return nil
	})
	if walkErr != nil {
		t.Fatalf("walk %s: %v", goModuleDir, walkErr)
	}
	if len(violations) > 0 {
		t.Fatalf("tree-sitter import isolation violated:\n%s", strings.Join(violations, "\n"))
	}
}

func checkSourceFileTreeSitterImport(relPath string, inLocalgraph bool, impPath string) string {
	lower := strings.ToLower(impPath)
	if strings.Contains(lower, "eshu-parser") || strings.Contains(lower, "go-sitter-forest") {
		return relPath + ": forbidden import " + impPath
	}
	if !hasTreeSitterSubstring(lower) {
		return ""
	}
	if !inLocalgraph {
		return relPath + ": tree-sitter import outside internal/storage/localgraph: " + impPath
	}
	if !isAllowlistedTreeSitterImport(impPath) {
		return relPath + ": non-allowlisted tree-sitter import in localgraph: " + impPath
	}
	return ""
}

func findForbiddenGoModRefs(goModContent string) []string {
	var violations []string
	for line := range strings.SplitSeq(goModContent, "\n") {
		code, _, _ := strings.Cut(line, "//")
		trimmed := strings.TrimSpace(code)
		if trimmed == "" {
			continue
		}
		lower := strings.ToLower(trimmed)
		for _, needle := range unconditionallyForbiddenGoModSubstrings {
			if strings.Contains(lower, needle) {
				violations = append(violations, trimmed)
				break
			}
		}
		if !hasTreeSitterSubstring(lower) {
			continue
		}
		for _, field := range strings.Fields(trimmed) {
			if !hasTreeSitterSubstring(field) {
				continue
			}
			if _, ok := allowedLocalgraphTreeSitterModules[field]; !ok {
				violations = append(violations, trimmed)
				break
			}
		}
	}
	return violations
}

func hasTreeSitterSubstring(value string) bool {
	lower := strings.ToLower(value)
	return strings.Contains(lower, "tree-sitter") || strings.Contains(lower, "treesitter")
}

func TestTreeSitterBoundaryCatchesHyphenlessImports(t *testing.T) {
	t.Parallel()

	if !hasTreeSitterSubstring("github.com/indigo-net/Brf.it/pkg/parser/treesitter/grammars/swift") {
		t.Fatal("hasTreeSitterSubstring missed hyphenless treesitter import path")
	}
	if !hasTreeSitterSubstring("github.com/tree-sitter/go-tree-sitter") {
		t.Fatal("hasTreeSitterSubstring missed hyphenated tree-sitter import path")
	}
	if !isAllowlistedTreeSitterImport("github.com/indigo-net/Brf.it/pkg/parser/treesitter/grammars/swift") {
		t.Fatal("expected localgraph Swift grammar import to be allowlisted")
	}
	if isAllowlistedTreeSitterImport("github.com/indigo-net/Brf.it/pkg/parser/treesitter/grammars/perl") {
		t.Fatal("non-Swift Brf.it treesitter grammar must not be allowlisted")
	}
	if violations := findForbiddenGoModRefs("\tgithub.com/example/foo-treesitter v0.1.0\n"); len(violations) != 1 {
		t.Fatalf("findForbiddenGoModRefs(hyphenless) = %v, want 1 violation", violations)
	}

	// Guard the CGO_ENABLED=0 core dep scan predicate directly.
	coreDeps := strings.Join([]string{
		"github.com/eshu-hq/eshu/go/internal/facts",
		"github.com/indigo-net/Brf.it/pkg/parser/treesitter/grammars/swift",
		"github.com/example/foo-treesitter",
	}, "\n")
	if got := findForbiddenCoreDeps(coreDeps); len(got) != 2 {
		t.Fatalf("findForbiddenCoreDeps(hyphenless) = %v, want 2 violations", got)
	}

	// Guard the per-file source import scan loop predicate directly.
	importCases := []struct {
		name          string
		relPath       string
		inLocalgraph  bool
		impPath       string
		wantViolation bool
	}{
		{
			name:          "hyphenless swift outside localgraph rejected",
			relPath:       "internal/reducer/bad.go",
			inLocalgraph:  false,
			impPath:       "github.com/indigo-net/Brf.it/pkg/parser/treesitter/grammars/swift",
			wantViolation: true,
		},
		{
			name:          "non-allowlisted hyphenless outside localgraph rejected",
			relPath:       "internal/reducer/bad.go",
			inLocalgraph:  false,
			impPath:       "github.com/example/foo-treesitter",
			wantViolation: true,
		},
		{
			name:          "allowlisted swift inside localgraph accepted",
			relPath:       "internal/storage/localgraph/extract_treesitter_cgo.go",
			inLocalgraph:  true,
			impPath:       "github.com/indigo-net/Brf.it/pkg/parser/treesitter/grammars/swift",
			wantViolation: false,
		},
		{
			name:          "non-swift Brf.it grammar inside localgraph rejected",
			relPath:       "internal/storage/localgraph/extract_treesitter_cgo.go",
			inLocalgraph:  true,
			impPath:       "github.com/indigo-net/Brf.it/pkg/parser/treesitter/grammars/perl",
			wantViolation: true,
		},
		{
			name:          "clean internal package accepted",
			relPath:       "internal/reducer/ok.go",
			inLocalgraph:  false,
			impPath:       "github.com/eshu-hq/eshu/go/internal/facts",
			wantViolation: false,
		},
	}
	for _, tc := range importCases {
		got := checkSourceFileTreeSitterImport(tc.relPath, tc.inLocalgraph, tc.impPath)
		if (got != "") != tc.wantViolation {
			t.Errorf("%s: checkSourceFileTreeSitterImport(%q, %v, %q) = %q, wantViolation=%v", tc.name, tc.relPath, tc.inLocalgraph, tc.impPath, got, tc.wantViolation)
		}
	}
}

func isAllowlistedTreeSitterImport(importPath string) bool {
	for modPath := range allowedLocalgraphTreeSitterModules {
		if importPath == modPath || strings.HasPrefix(importPath, modPath+"/") {
			return true
		}
	}
	return false
}

func contentPolicyGoModuleDir(t *testing.T) string {
	t.Helper()
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(thisFile), "..", ".."))
}
