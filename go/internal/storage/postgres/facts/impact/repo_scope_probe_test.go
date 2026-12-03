// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factimpact

import (
	"slices"
	"strings"
	"testing"
)

func TestRepositoryScopeUsesDedicatedPartialCoveringIndex(t *testing.T) {
	t.Parallel()

	const wantIndex = "fact_records_supply_chain_impact_repo_scope_probe_idx"
	branch := branchNamed(t, "repository_scope")
	if branch.Shape != ShapeScope {
		t.Fatalf("repository_scope shape = %q, want %q", branch.Shape, ShapeScope)
	}
	if branch.Anchor != wantIndex {
		t.Fatalf("repository_scope anchor = %q, want %q", branch.Anchor, wantIndex)
	}
	if len(branch.EquivalentAnchors) != 0 {
		t.Fatalf("repository_scope EquivalentAnchors = %v, want empty (must never fall onto unpartial scope_generation indexes)", branch.EquivalentAnchors)
	}
	if !slices.Equal(branch.Kinds, repositoryGrowthKinds()) {
		t.Fatalf("repository_scope kinds = %v, want %v", branch.Kinds, repositoryGrowthKinds())
	}
	if !slices.Equal(branch.Params, []Param{RepositoryScopeIDs, RepositoryGenerationIDs}) {
		t.Fatalf("repository_scope params = %v, want [RepositoryScopeIDs RepositoryGenerationIDs]", branch.Params)
	}
	if !slices.Equal(branch.RunWhen, []Param{RepositoryScopeIDs}) {
		t.Fatalf("repository_scope RunWhen = %v, want [RepositoryScopeIDs]", branch.RunWhen)
	}

	var found *Index
	for _, idx := range NewIndexes() {
		if idx.Name == wantIndex {
			copyIdx := idx
			found = &copyIdx
			break
		}
	}
	if found == nil {
		t.Fatalf("NewIndexes() missing %s", wantIndex)
	}
	for _, want := range []string{
		"CREATE INDEX CONCURRENTLY IF NOT EXISTS " + wantIndex,
		"ON fact_records (scope_id, generation_id, fact_kind, fact_id)",
		"WHERE fact_kind IN ('reducer_package_consumption_correlation', 'reducer_ci_cd_run_correlation')",
		"AND is_tombstone = FALSE;",
	} {
		if !strings.Contains(found.Statement, want) {
			t.Errorf("%s statement missing %q:\n%s", wantIndex, want, found.Statement)
		}
	}
}

func TestProtectedStaticRepositoryScopePreservesAnchorAndExcludesDerived(t *testing.T) {
	t.Parallel()

	const wantIndex = "fact_records_supply_chain_impact_repo_scope_probe_idx"
	var branch Branch
	for _, candidate := range ProtectedStaticBranches() {
		if candidate.Name == "repository_scope" {
			branch = candidate
			break
		}
	}
	if branch.Name == "" {
		t.Fatal("ProtectedStaticBranches() missing repository_scope")
	}
	if branch.Anchor != wantIndex || len(branch.EquivalentAnchors) != 0 {
		t.Fatalf("protected repository_scope anchor = %q equiv = %v, want %q / empty", branch.Anchor, branch.EquivalentAnchors, wantIndex)
	}
	for _, want := range []string{
		"fact.scope_id NOT LIKE 'image://derived/%'",
		"fact.fact_kind IN ('reducer_package_consumption_correlation', 'reducer_ci_cd_run_correlation')",
		"fact.is_tombstone = FALSE",
		"fact.scope_id = ANY($1::text[])",
		"fact.generation_id = ANY($2::text[])",
	} {
		if !strings.Contains(branch.SQL, want) {
			t.Errorf("protected repository_scope SQL missing %q:\n%s", want, branch.SQL)
		}
	}
}
