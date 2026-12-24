// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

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

const previous12137CandidateArmPredicate = `    WHERE CASE
            WHEN scope.scope_kind IS DISTINCT FROM '` + string(scope.KindVulnerabilityIntelligence) + `'
              THEN scope.scope_id NOT LIKE '` + scope.GitRepositoryScopePrefix + `%'
            ELSE FALSE
          END`

// derivePrevious12137RepositoryFreshnessResolveQuery derives the pre-#12137
// CASE-predicated query directly from the shipped repositoryFreshnessResolveQuery
// constant by swapping only the second candidate_scopes arm's WHERE predicate.
// Deriving rather than hand-copying guarantees the live differential test stays
// locked to production SQL outside the predicate under test.
func derivePrevious12137RepositoryFreshnessResolveQuery(t *testing.T) string {
	t.Helper()
	const unionMarker = "\n    UNION\n"
	const closeCTEMarker = "\n),\nlatest_generations AS ("

	unionIdx := strings.Index(repositoryFreshnessResolveQuery, unionMarker)
	if unionIdx < 0 {
		t.Fatalf("repositoryFreshnessResolveQuery missing %q", unionMarker)
	}
	closeIdx := strings.Index(repositoryFreshnessResolveQuery, closeCTEMarker)
	if closeIdx < 0 || closeIdx <= unionIdx {
		t.Fatalf("repositoryFreshnessResolveQuery missing %q after UNION", closeCTEMarker)
	}

	secondArm := repositoryFreshnessResolveQuery[unionIdx:closeIdx]
	whereIdx := strings.Index(secondArm, "\n    WHERE ")
	if whereIdx < 0 {
		t.Fatalf("repositoryFreshnessResolveQuery second arm missing WHERE clause:\n%s", secondArm)
	}

	prefix := repositoryFreshnessResolveQuery[:unionIdx+whereIdx+1]
	suffix := repositoryFreshnessResolveQuery[closeIdx:]
	return prefix + previous12137CandidateArmPredicate + suffix
}

// TestRepositoryFreshnessResolveQueryHasNoCaseCandidateArm is the #12137
// regression gate: Arm 2 of candidate_scopes must use a planner-estimable
// plain AND predicate over scope_kind and scope_id NOT LIKE rather than a CASE
// expression (which PostgreSQL estimates with a 0.5 default selectivity,
// inflating cost above jit_above_cost = 100000 on mixed stores).
func TestRepositoryFreshnessResolveQueryHasNoCaseCandidateArm(t *testing.T) {
	t.Parallel()

	if strings.Contains(repositoryFreshnessResolveQuery, "WHERE CASE") {
		t.Fatalf("repositoryFreshnessResolveQuery still uses a CASE predicate in candidate_scopes Arm 2:\n%s", repositoryFreshnessResolveQuery)
	}
	for _, want := range []string{
		"scope.scope_kind NOT IN (",
		"'" + string(scope.KindVulnerabilityIntelligence) + "'",
		"'" + string(scope.KindRepositoryRef) + "'",
		"OR scope.scope_kind IS NULL)",
		"AND scope.scope_id NOT LIKE '" + scope.GitRepositoryScopePrefix + "%'",
	} {
		if !strings.Contains(repositoryFreshnessResolveQuery, want) {
			t.Fatalf("repositoryFreshnessResolveQuery missing %q:\n%s", want, repositoryFreshnessResolveQuery)
		}
	}

	// Verify the derived pre-#12137 query shares exact byte-for-byte prefix and
	// suffix with production outside Arm 2's WHERE predicate.
	derived := derivePrevious12137RepositoryFreshnessResolveQuery(t)
	derivedPrefix, derivedSuffix, found := strings.Cut(derived, previous12137CandidateArmPredicate)
	if !found {
		t.Fatalf("derived pre-#12137 query missing previous CASE predicate")
	}
	if !strings.HasPrefix(repositoryFreshnessResolveQuery, derivedPrefix) {
		t.Fatalf("derived pre-#12137 query prefix diverged from production")
	}
	if !strings.HasSuffix(repositoryFreshnessResolveQuery, derivedSuffix) {
		t.Fatalf("derived pre-#12137 query suffix diverged from production")
	}
	if !strings.Contains(derivedPrefix, "\n    UNION\n") || !strings.HasSuffix(derivedPrefix, "FROM ingestion_scopes AS scope\n") {
		t.Fatalf("derived pre-#12137 query prefix did not splice at Arm 2 WHERE boundary:\n%s", derivedPrefix)
	}
	const closeCTEMarker = "\n),\nlatest_generations AS ("
	if !strings.HasPrefix(derivedSuffix, closeCTEMarker) {
		t.Fatalf("derived pre-#12137 query suffix did not start at %q", closeCTEMarker)
	}
	prodArm2Where := repositoryFreshnessResolveQuery[len(derivedPrefix) : len(repositoryFreshnessResolveQuery)-len(derivedSuffix)]
	if !strings.HasPrefix(prodArm2Where, "    WHERE ") {
		t.Fatalf("production Arm 2 slice between derived prefix/suffix is not a WHERE clause: %q", prodArm2Where)
	}
	if derivedPrefix+prodArm2Where+derivedSuffix != repositoryFreshnessResolveQuery {
		t.Fatalf("derived prefix/suffix failed round-trip identity against production SQL")
	}
}

// TestRepositoryFreshnessExcludedScopeKindsCoverEveryDeclaredScopeKind pins
// that every ScopeKind constant declared in the pinned SDK scope package is
// explicitly accounted for in repositoryFreshnessResolveQuery's Arm 2 denylist
// (every kind except KindRepository). A newly added ScopeKind fails this test
// until its repository-fact eligibility is deliberately decided.
func TestRepositoryFreshnessExcludedScopeKindsCoverEveryDeclaredScopeKind(t *testing.T) {
	t.Parallel()

	declared := declaredScopeKinds(t)

	const marker = "scope.scope_kind NOT IN ("
	start := strings.Index(repositoryFreshnessResolveQuery, marker)
	if start < 0 {
		t.Fatalf("repositoryFreshnessResolveQuery missing %q", marker)
	}
	rest := repositoryFreshnessResolveQuery[start+len(marker):]
	end := strings.Index(rest, ")")
	if end < 0 {
		t.Fatalf("repositoryFreshnessResolveQuery unclosed NOT IN list")
	}

	excluded := map[scope.ScopeKind]struct{}{}
	for _, raw := range strings.Split(rest[:end], ",") {
		item := strings.TrimSpace(raw)
		if len(item) < 2 || item[0] != '\'' || item[len(item)-1] != '\'' {
			t.Fatalf("malformed scope_kind literal %q in NOT IN list", item)
		}
		kind := scope.ScopeKind(item[1 : len(item)-1])
		if _, dup := excluded[kind]; dup {
			t.Fatalf("duplicate excluded scope_kind %q", kind)
		}
		excluded[kind] = struct{}{}
	}

	if _, isExcluded := excluded[scope.KindRepository]; isExcluded {
		t.Fatalf("KindRepository must never be excluded from repository freshness resolve")
	}
	for kind := range declared {
		if kind == scope.KindRepository {
			continue
		}
		if _, ok := excluded[kind]; !ok {
			t.Errorf("ScopeKind %q declared in the pinned SDK scope package is missing from repositoryFreshnessResolveQuery Arm 2 denylist", kind)
		}
	}
	for kind := range excluded {
		if _, exists := declared[kind]; !exists {
			t.Errorf("excluded ScopeKind %q is no longer declared in the pinned SDK scope package", kind)
		}
	}
}

// TestRepositoryFreshnessRepositoryFactsRestrictedToGitProducer pins that
// only git-parser-core declares fact_kind = "repository" in go/internal/facts.
// Production git collectors emit repository facts under KindRepository and
// KindRepositoryRef with scope.GitRepositoryScopePrefix (already handled by
// Arm 1 and excluded from Arm 2 by NOT LIKE), so non-git collector scope kinds
// never emit repository facts (#12137).
func TestRepositoryFreshnessRepositoryFactsRestrictedToGitProducer(t *testing.T) {
	t.Parallel()

	allowedProducers := map[string]bool{
		"git-parser-core": true,
	}
	factsRoot := filepath.Join("..", "..", "facts")
	fset := token.NewFileSet()
	hits := 0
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
			var hasRepositoryKind bool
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
							if s, err := strconv.Unquote(lit.Value); err == nil && s == "repository" {
								hasRepositoryKind = true
							}
						}
					}
				}
			}
			if id != "" && hasRepositoryKind {
				hits++
				if !allowedProducers[id] {
					t.Errorf("%s: producer %q declares fact_kind \"repository\"; update repositoryFreshnessResolveQuery Arm 2 denylist if it runs under a non-repository ScopeKind", path, id)
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", factsRoot, err)
	}
	if hits == 0 {
		t.Fatalf("found 0 contract.Producer declarations for fact_kind \"repository\" under %s", factsRoot)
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
