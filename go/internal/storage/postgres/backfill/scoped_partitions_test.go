// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backfill

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/tools/go/packages"

	"github.com/eshu-hq/eshu/go/internal/scope"
)

var allExcludedNonRelationshipScopeKinds = []scope.ScopeKind{
	scope.KindCICDRun,
	scope.KindCluster,
	scope.KindContainerRegistryRepository,
	scope.KindDocumentationSource,
	scope.KindEventTrigger,
	scope.KindJiraSite,
	scope.KindPackageRegistry,
	scope.KindPagerDutyAccount,
	scope.KindRegion,
	scope.KindRepositoryRef,
	scope.KindSBOMAttestation,
	scope.KindScannerWorker,
	scope.KindSecurityAlert,
	scope.KindStateSnapshot,
	scope.KindVaultCluster,
	scope.KindVulnerabilityIntelligence,
}

func assertExcludesAllNonRelationshipScopeKinds(t *testing.T, name, query string) {
	t.Helper()
	for _, want := range []string{
		"FROM ingestion_scopes AS scope",
		"JOIN LATERAL (",
		"scope.scope_kind NOT IN (",
		"OR scope.scope_kind IS NULL)",
	} {
		if !strings.Contains(query, want) {
			t.Fatalf("%s missing %q:\n%s", name, want, query)
		}
	}
	for _, kind := range allExcludedNonRelationshipScopeKinds {
		quoted := "'" + string(kind) + "'"
		if !strings.Contains(query, quoted) {
			t.Fatalf("%s must exclude non-relationship scope_kind %s", name, quoted)
		}
	}
	// Restrict the allowed-kind check to the NOT IN (...) clause itself so
	// unrelated predicates like fact_kind = 'repository' do not false-fail.
	notInIdx := strings.Index(query, "scope.scope_kind NOT IN (")
	closeIdx := strings.Index(query[notInIdx:], ")")
	if notInIdx < 0 || closeIdx < 0 {
		t.Fatalf("%s missing scope_kind NOT IN (...) clause", name)
	}
	notInClause := query[notInIdx : notInIdx+closeIdx+1]
	for _, allowed := range []scope.ScopeKind{
		scope.KindRepository,
		scope.KindAccount,
	} {
		quoted := "'" + string(allowed) + "'"
		if strings.Contains(notInClause, quoted) {
			t.Fatalf("%s must NOT exclude relationship-bearing scope_kind %s", name, quoted)
		}
	}
}

func TestActiveScopeGenerationPartitionsQueryExcludesNonRelationshipScopeKinds(t *testing.T) {
	t.Parallel()
	assertExcludesAllNonRelationshipScopeKinds(t, "ActiveScopeGenerationPartitionsQuery", ActiveScopeGenerationPartitionsQuery)
}

func TestActiveRepositoryGenerationsQueryExcludesNonRelationshipScopeKinds(t *testing.T) {
	t.Parallel()
	assertExcludesAllNonRelationshipScopeKinds(t, "ActiveRepositoryGenerationsQuery", ActiveRepositoryGenerationsQuery)
	if count := strings.Count(ActiveRepositoryGenerationsQuery, "WHERE repo_id <> ''\n"); count != 1 {
		t.Fatalf("ActiveRepositoryGenerationsQuery has %d occurrences of targeted derivation marker, want 1", count)
	}
	for _, want := range []string{
		"NULLIF(BTRIM(fact.payload->>'repo_id'), '')",
		"NULLIF(BTRIM(fact.payload->>'graph_id'), '')",
		"NULLIF(BTRIM(fact.payload->>'name'), '')",
	} {
		if !strings.Contains(ActiveRepositoryGenerationsQuery, want) {
			t.Fatalf("ActiveRepositoryGenerationsQuery missing %q:\n%s", want, ActiveRepositoryGenerationsQuery)
		}
	}
}

func TestExcludedNonRelationshipScopeKindsCoverEveryDeclaredScopeKind(t *testing.T) {
	t.Parallel()
	declared := declaredScopeKinds(t)

	allowed := map[scope.ScopeKind]struct{}{
		scope.KindRepository: {},
		scope.KindAccount:    {},
	}
	excluded := make(map[scope.ScopeKind]struct{}, len(allExcludedNonRelationshipScopeKinds))
	for _, k := range allExcludedNonRelationshipScopeKinds {
		if _, dup := excluded[k]; dup {
			t.Fatalf("duplicate excluded scope_kind %q", k)
		}
		if _, overlap := allowed[k]; overlap {
			t.Fatalf("scope_kind %q appears in both allowed and excluded sets", k)
		}
		excluded[k] = struct{}{}
	}
	for k := range declared {
		_, isAllowed := allowed[k]
		_, isExcluded := excluded[k]
		if !isAllowed && !isExcluded {
			t.Fatalf("ScopeKind %q declared in the pinned SDK scope package is neither allowed nor excluded by deferred backfill", k)
		}
	}
	for k := range excluded {
		if _, exists := declared[k]; !exists {
			t.Fatalf("excluded ScopeKind %q no longer declared in the pinned SDK scope package", k)
		}
	}
}

func TestExcludedNonRelationshipScopeKindsNeverEmitRelationshipFactKinds(t *testing.T) {
	t.Parallel()
	// Deferred backfill loads only content, file, and gcp_cloud_relationship facts.
	// Pin both declared producer ownership in go/internal/facts and direct envelope
	// emit sites in go/internal/collector so a future collector cannot emit one of
	// those fact kinds under an excluded ScopeKind undetected.
	allowedProducers := map[string]map[string]bool{
		"file":                   {"git-parser-core": true, "collector-git": true},
		"content":                {"git-parser-core": true, "git-core": true, "collector-git": true},
		"gcp_cloud_relationship": {"collector-gcp-cloud": true},
	}
	factsRoot := filepath.Join("..", "..", "..", "facts")
	fset := token.NewFileSet()
	seenProducers := 0
	declaredHits := map[string]int{}
	err := filepath.WalkDir(factsRoot, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return walkErr
		}
		file, parseErr := parser.ParseFile(fset, path, nil, 0)
		if parseErr != nil {
			return parseErr
		}
		ast.Inspect(file, func(n ast.Node) bool {
			cl, ok := n.(*ast.CompositeLit)
			if !ok {
				return true
			}
			var id string
			var kinds []string
			for _, elt := range cl.Elts {
				kv, ok := elt.(*ast.KeyValueExpr)
				if !ok {
					continue
				}
				key, ok := kv.Key.(*ast.Ident)
				if !ok {
					continue
				}
				switch key.Name {
				case "ID":
					if lit, ok := kv.Value.(*ast.BasicLit); ok && lit.Kind == token.STRING {
						id, _ = strconv.Unquote(lit.Value)
					}
				case "Kinds":
					sliceLit, ok := kv.Value.(*ast.CompositeLit)
					if !ok {
						continue
					}
					for _, item := range sliceLit.Elts {
						if lit, ok := item.(*ast.BasicLit); ok && lit.Kind == token.STRING {
							if s, err := strconv.Unquote(lit.Value); err == nil {
								kinds = append(kinds, s)
							}
						}
					}
				}
			}
			if id == "" || len(kinds) == 0 {
				return true
			}
			seenProducers++
			for _, kind := range kinds {
				permitted, watched := allowedProducers[kind]
				if !watched {
					continue
				}
				declaredHits[kind]++
				if !permitted[id] {
					t.Errorf("%s: producer %q declares deferred-backfill fact_kind %q; verify its ScopeKind is not excluded in excludedNonRelationshipScopeKindsSQL", path, id, kind)
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", factsRoot, err)
	}
	if seenProducers == 0 {
		t.Fatalf("found 0 producer declarations under %s", factsRoot)
	}
	for _, mustDeclare := range []string{"file", "gcp_cloud_relationship"} {
		if declaredHits[mustDeclare] == 0 {
			t.Fatalf("found 0 contract.Producer declarations for %q under %s", mustDeclare, factsRoot)
		}
	}

	// content and file facts are emitted by the external eshu-collector-git
	// satellite (#13355) rather than in-tree collector packages: verify zero
	// in-tree collector packages emit content/file/gcp_cloud_relationship facts
	// directly outside their authorized packages, and assert gitsatellite's
	// admitted contract declares both content and file so this guard never
	// passes vacuously.
	collectorRoot := filepath.Join("..", "..", "..", "collector")
	err = filepath.WalkDir(collectorRoot, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return walkErr
		}
		rel, relErr := filepath.Rel(collectorRoot, path)
		if relErr != nil {
			return relErr
		}
		rel = filepath.ToSlash(rel)
		file, parseErr := parser.ParseFile(fset, path, nil, 0)
		if parseErr != nil {
			return parseErr
		}
		checkEmit := func(kind string) {
			switch kind {
			case "content", "file":
				t.Errorf("collector/%s emits %q fact directly in-tree; only the external eshu-collector-git satellite (repository scope) may emit it", rel, kind)
			case "gcp_cloud_relationship":
				if !strings.HasPrefix(rel, "gcpcloud/") {
					t.Errorf("collector/%s emits %q fact outside gcpcloud collector packages; verify its ScopeKind is not excluded", rel, kind)
				}
			}
		}
		ast.Inspect(file, func(n ast.Node) bool {
			switch node := n.(type) {
			case *ast.CallExpr:
				sel, ok := node.Fun.(*ast.SelectorExpr)
				if !ok || sel.Sel.Name != "FactEnvelope" || len(node.Args) == 0 {
					return true
				}
				if lit, ok := node.Args[0].(*ast.BasicLit); ok && lit.Kind == token.STRING {
					if kind, err := strconv.Unquote(lit.Value); err == nil {
						checkEmit(kind)
					}
				}
			case *ast.KeyValueExpr:
				key, ok := node.Key.(*ast.Ident)
				if !ok || key.Name != "FactKind" {
					return true
				}
				if lit, ok := node.Value.(*ast.BasicLit); ok && lit.Kind == token.STRING {
					if kind, err := strconv.Unquote(lit.Value); err == nil {
						checkEmit(kind)
					}
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", collectorRoot, err)
	}
	contractPath := filepath.Join(collectorRoot, "gitsatellite", "contract.go")
	contractFile, err := parser.ParseFile(fset, contractPath, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", contractPath, err)
	}
	admittedGitKinds := map[string]bool{}
	ast.Inspect(contractFile, func(n ast.Node) bool {
		kv, ok := n.(*ast.KeyValueExpr)
		if !ok {
			return true
		}
		key, ok := kv.Key.(*ast.Ident)
		if !ok || key.Name != "Kind" {
			return true
		}
		if lit, ok := kv.Value.(*ast.BasicLit); ok && lit.Kind == token.STRING {
			if kind, err := strconv.Unquote(lit.Value); err == nil {
				admittedGitKinds[kind] = true
			}
		}
		return true
	})
	for _, mustAdmit := range []string{"content", "file"} {
		if !admittedGitKinds[mustAdmit] {
			t.Fatalf("%s does not declare %q; external git satellite must own its emission", contractPath, mustAdmit)
		}
	}
}

// declaredScopeKinds returns every ScopeKind constant declared in the pinned
// SDK scope package source. The constants moved there in eshu-sdk#143 AC3
// (core go/internal/scope now aliases them), so this reads the exact module
// version go.mod pins from the module cache instead of the alias file.
func declaredScopeKinds(t *testing.T) map[scope.ScopeKind]struct{} {
	t.Helper()
	loaded, err := packages.Load(&packages.Config{
		Mode: packages.NeedName | packages.NeedFiles,
		Dir:  ".",
		Env:  append(os.Environ(), "GOWORK=off"),
	}, "github.com/eshu-hq/eshu-sdk/runtimecontract/scope")
	if err != nil {
		t.Fatalf("load SDK scope package: %v", err)
	}
	if len(loaded) != 1 || len(loaded[0].Errors) > 0 {
		t.Fatalf("load SDK scope package: got %d packages, errors %v", len(loaded), loaded)
	}
	declared := map[scope.ScopeKind]struct{}{}
	for _, scopeFile := range loaded[0].GoFiles {
		if strings.HasSuffix(scopeFile, "_test.go") {
			continue
		}
		parsed, parseErr := parser.ParseFile(token.NewFileSet(), scopeFile, nil, 0)
		if parseErr != nil {
			t.Fatalf("parse %s: %v", scopeFile, parseErr)
		}
		for _, decl := range parsed.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.CONST {
				continue
			}
			for _, spec := range gen.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok {
					continue
				}
				ident, ok := vs.Type.(*ast.Ident)
				if !ok || ident.Name != "ScopeKind" {
					continue
				}
				for i, val := range vs.Values {
					lit, ok := val.(*ast.BasicLit)
					if !ok || lit.Kind != token.STRING {
						continue
					}
					unquoted, unquoteErr := strconv.Unquote(lit.Value)
					if unquoteErr != nil {
						t.Fatalf("unquote %s: %v", vs.Names[i].Name, unquoteErr)
					}
					declared[scope.ScopeKind(unquoted)] = struct{}{}
				}
			}
		}
	}
	if len(declared) == 0 {
		t.Fatalf("found 0 ScopeKind constants in pinned SDK scope package")
	}
	return declared
}
