// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backfill

import (
	"strings"
	"testing"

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
		"LEFT JOIN ingestion_scopes AS scope",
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
}
