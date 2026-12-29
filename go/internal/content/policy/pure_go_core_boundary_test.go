// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package policy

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
	"./internal/collector/gitsatellite",
	"./internal/collector/githost/...",
}

var forbiddenCorePackagePrefixes = []string{
	"github.com/eshu-hq/eshu/go/internal/parser",
	"github.com/eshu-hq/eshu/go/internal/collector/repo",
	"github.com/eshu-hq/eshu/go/internal/collector/git",
	"github.com/eshu-hq/eshu/go/internal/workflowimage",
}

// unconditionallyForbiddenGoModSubstrings are matched case-insensitively
// against every non-comment line of go/go.mod. The Wave 2 pure-Go core
// excision deleted the embedded local graph, embedded Postgres, and the
// Bubble Tea local supervisor, so no tree-sitter, Brf.it, go-sqlite3,
// embedded-postgres, or charmbracelet module may reappear in the core
// module for any reason. The OIDC/SAML runtime libraries are equally
// unconditional now that the E2E mock IdP commands (mock-oidc-idp,
// mock-github, mock-saml-idp) moved to eshu-hq/eshu-e2e (#13515):
// no in-tree target may pull go-oidc, crewjam/saml, or goxmldsig back
// into the core module.
var unconditionallyForbiddenGoModSubstrings = []string{
	"go-sitter-forest",
	"eshu-parser",
	"tree-sitter",
	"treesitter",
	"brf.it",
	"go-sqlite3",
	"embedded-postgres",
	"charmbracelet",
	"go-oidc",
	"crewjam/saml",
	"goxmldsig",
}

// TestPureGoCoreBinariesHaveNoParserCollectorOrCGODeps pins the pure-Go core
// boundary: all commands under ./cmd/... plus
// internal/collector/gitsatellite and internal/collector/githost/... must
// resolve under CGO_ENABLED=0 with zero internal/parser, tree-sitter,
// internal/collector/repo, internal/collector/git, internal/workflowimage,
// or runtime/cgo dependencies. The devcmd tree now lives in the nested
// go/tools module, so it is checked with a second `go list` run rooted there.
//
// Under CGO_ENABLED=0, `go list -deps` itself fails closed if any transitive
// dependency requires a CGO-only tree-sitter grammar package (build
// constraints exclude all Go files), and the post-list scan additionally
// rejects pure-Go internal/parser, internal/collector/{repo,git},
// internal/workflowimage, tree-sitter, and runtime/cgo packages.
func TestPureGoCoreBinariesHaveNoParserCollectorOrCGODeps(t *testing.T) {
	t.Parallel()

	goModuleDir := contentPolicyGoModuleDir(t)
	assertPureGoDeps(t, goModuleDir, pureGoCoreTargets)
	assertPureGoDeps(t, filepath.Join(goModuleDir, "tools"), []string{"./internal/devcmd/..."})
}

func assertPureGoDeps(t *testing.T, moduleDir string, targets []string) {
	t.Helper()

	args := append([]string{"list", "-deps", "-f", "{{.ImportPath}}"}, targets...)
	cmd := exec.Command("go", args...)
	cmd.Dir = moduleDir
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("CGO_ENABLED=0 go list -deps in %s failed (fails closed on CGO-only tree-sitter or broken pure-Go core imports): %v\n%s", moduleDir, err, string(output))
	}

	if violations := findForbiddenCoreDeps(string(output)); len(violations) > 0 {
		t.Fatalf("pure-Go core targets in %s pulled forbidden dependencies:\n%s", moduleDir, strings.Join(violations, "\n"))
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

// TestGoModHasNoForbiddenCGOModules pins the Wave 2 pure-Go core excision:
// go/go.mod and the nested go/tools/go.mod must contain zero tree-sitter,
// Brf.it, go-sqlite3, embedded-postgres, charmbracelet, eshu-parser,
// go-sitter-forest, go-oidc, crewjam/saml, or goxmldsig module references,
// with no allowlist.
func TestGoModHasNoForbiddenCGOModules(t *testing.T) {
	t.Parallel()

	goModuleDir := contentPolicyGoModuleDir(t)
	for _, goModPath := range []string{
		filepath.Join(goModuleDir, "go.mod"),
		filepath.Join(goModuleDir, "tools", "go.mod"),
	} {
		raw, err := os.ReadFile(goModPath)
		if err != nil {
			t.Fatalf("read %s: %v", goModPath, err)
		}
		if violations := findForbiddenGoModRefs(string(raw)); len(violations) > 0 {
			t.Fatalf("%s contains forbidden CGO/parser module references:\n%s", goModPath, strings.Join(violations, "\n"))
		}
	}
}

// TestNoSourceFileImportsTreeSitter scans every Go source file in go/ (across
// all build tags, including //go:build cgo) and fails if any file imports a
// tree-sitter, Brf.it, go-sitter-forest, or eshu-parser package. The
// build-tagged localgraph bridge that used to be the one exception was
// deleted in the Wave 2 pure-Go core excision.
func TestNoSourceFileImportsTreeSitter(t *testing.T) {
	t.Parallel()

	goModuleDir := contentPolicyGoModuleDir(t)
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
		relPath, relErr := filepath.Rel(goModuleDir, path)
		if relErr != nil {
			relPath = path
		}
		for _, spec := range parsed.Imports {
			impPath, unquoteErr := strconv.Unquote(spec.Path.Value)
			if unquoteErr != nil {
				continue
			}
			if violation := checkSourceFileTreeSitterImport(relPath, impPath); violation != "" {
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

func checkSourceFileTreeSitterImport(relPath string, impPath string) string {
	lower := strings.ToLower(impPath)
	if strings.Contains(lower, "eshu-parser") || strings.Contains(lower, "go-sitter-forest") || strings.Contains(lower, "brf.it") {
		return relPath + ": forbidden import " + impPath
	}
	if hasTreeSitterSubstring(lower) {
		return relPath + ": forbidden tree-sitter import " + impPath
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
	if violations := findForbiddenGoModRefs("\tgithub.com/example/foo-treesitter v0.1.0\n"); len(violations) != 1 {
		t.Fatalf("findForbiddenGoModRefs(hyphenless) = %v, want 1 violation", violations)
	}
	for _, modLine := range []string{
		"\tgithub.com/indigo-net/Brf.it v0.21.0\n",
		"\tgithub.com/ncruces/go-sqlite3 v0.39.0\n",
		"\tgithub.com/fergusstrange/embedded-postgres/v2 v2.0.1\n",
		"\tgithub.com/charmbracelet/bubbletea v1.3.11\n",
		"\tgithub.com/tree-sitter/go-tree-sitter v0.25.0\n",
		"\tgithub.com/coreos/go-oidc/v3 v3.22.0\n",
		"\tgithub.com/crewjam/saml v0.6.5\n",
		"\tgithub.com/russellhaering/goxmldsig v1.6.1\n",
	} {
		if violations := findForbiddenGoModRefs(modLine); len(violations) != 1 {
			t.Errorf("findForbiddenGoModRefs(%q) = %v, want 1 violation", modLine, violations)
		}
	}
	if violations := findForbiddenGoModRefs("\tgithub.com/eshu-hq/eshu-sdk/workflowv1 v0.1.0\n"); len(violations) != 0 {
		t.Fatalf("findForbiddenGoModRefs(clean SDK module) = %v, want no violations", violations)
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
		impPath       string
		wantViolation bool
	}{
		{
			name:          "hyphenless swift rejected",
			relPath:       "internal/reducer/bad.go",
			impPath:       "github.com/indigo-net/Brf.it/pkg/parser/treesitter/grammars/swift",
			wantViolation: true,
		},
		{
			name:          "hyphenated tree-sitter rejected",
			relPath:       "internal/reducer/bad.go",
			impPath:       "github.com/tree-sitter/go-tree-sitter",
			wantViolation: true,
		},
		{
			name:          "clean internal package accepted",
			relPath:       "internal/reducer/ok.go",
			impPath:       "github.com/eshu-hq/eshu/go/internal/facts",
			wantViolation: false,
		},
	}
	for _, tc := range importCases {
		got := checkSourceFileTreeSitterImport(tc.relPath, tc.impPath)
		if (got != "") != tc.wantViolation {
			t.Errorf("%s: checkSourceFileTreeSitterImport(%q, %q) = %q, wantViolation=%v", tc.name, tc.relPath, tc.impPath, got, tc.wantViolation)
		}
	}
}

// TestCheckAuthLibraryImportRejectsEverywhere pins the post-#13515
// rule directly: the mock IdP commands moved to eshu-hq/eshu-e2e, so
// even a path under their old directories no longer exempts an
// OIDC/SAML runtime import.
func TestCheckAuthLibraryImportRejectsEverywhere(t *testing.T) {
	t.Parallel()

	for _, relPath := range []string{
		filepath.Join("cmd", "mock-oidc-idp", "server.go"),
		filepath.Join("cmd", "mock-saml-idp", "server.go"),
		filepath.Join("internal", "reducer", "bad.go"),
	} {
		for _, impPath := range []string{
			"github.com/coreos/go-oidc/v3",
			"github.com/crewjam/saml",
			"github.com/russellhaering/goxmldsig",
		} {
			if got := checkAuthLibraryImport(relPath, impPath); got == "" {
				t.Errorf("checkAuthLibraryImport(%q, %q) = \"\", want violation", relPath, impPath)
			}
		}
	}
	if got := checkAuthLibraryImport(filepath.Join("internal", "reducer", "ok.go"), "github.com/eshu-hq/eshu/go/internal/facts"); got != "" {
		t.Errorf("checkAuthLibraryImport(clean) = %q, want \"\"", got)
	}
}

func contentPolicyGoModuleDir(t *testing.T) string {
	t.Helper()
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(thisFile), "..", "..", ".."))
}

// authLibraryImportSubstrings are the OIDC/SAML runtime libraries the
// Wave 2 seam-1 excision removed from every production binary
// (core-api, bootstrapauth, declarative auth, and the Postgres auth
// stores). They briefly survived only for the two E2E-only mock IdP
// commands, which moved to eshu-hq/eshu-e2e (#13515), so no in-tree
// target may import them for any reason now.
var authLibraryImportSubstrings = []string{
	"github.com/coreos/go-oidc",
	"github.com/crewjam/saml",
	"github.com/russellhaering/goxmldsig",
}

// TestAuthLibrariesBannedFromCore pins the seam-1 excision after the
// mock IdPs moved to eshu-hq/eshu-e2e (#13515): no Go source file may
// import the OIDC or SAML runtime libraries, with no allowlist. The
// auth/session lifecycle lives in the eshu-api satellite; core keeps
// only the auth table DDL.
func TestAuthLibrariesBannedFromCore(t *testing.T) {
	t.Parallel()

	goModuleDir := contentPolicyGoModuleDir(t)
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
		relPath, relErr := filepath.Rel(goModuleDir, path)
		if relErr != nil {
			relPath = path
		}
		for _, spec := range parsed.Imports {
			impPath, unquoteErr := strconv.Unquote(spec.Path.Value)
			if unquoteErr != nil {
				continue
			}
			if violation := checkAuthLibraryImport(relPath, impPath); violation != "" {
				violations = append(violations, violation)
			}
		}
		return nil
	})
	if walkErr != nil {
		t.Fatalf("walk %s: %v", goModuleDir, walkErr)
	}
	if len(violations) > 0 {
		t.Fatalf("auth library confinement violated:\n%s", strings.Join(violations, "\n"))
	}
}

// checkAuthLibraryImport reports an OIDC/SAML runtime import, or ""
// when the import is allowed.
func checkAuthLibraryImport(relPath string, impPath string) string {
	for _, needle := range authLibraryImportSubstrings {
		if strings.Contains(impPath, needle) {
			return relPath + ": forbidden auth runtime import " + impPath + " (mock IdPs moved to eshu-hq/eshu-e2e)"
		}
	}
	return ""
}
