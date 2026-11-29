// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backfill

import (
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/scope"
)

func TestActiveScopeGenerationPartitionsQueryExcludesNonRelationshipScopeKinds(t *testing.T) {
	t.Parallel()

	query := ActiveScopeGenerationPartitionsQuery
	for _, want := range []string{
		"LEFT JOIN ingestion_scopes AS scope",
		"scope.scope_kind NOT IN (",
		"OR scope.scope_kind IS NULL)",
	} {
		if !strings.Contains(query, want) {
			t.Fatalf("ActiveScopeGenerationPartitionsQuery missing %q:\n%s", want, query)
		}
	}

	excluded := []scope.ScopeKind{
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
	for _, kind := range excluded {
		quoted := "'" + string(kind) + "'"
		if !strings.Contains(query, quoted) {
			t.Fatalf("ActiveScopeGenerationPartitionsQuery must exclude non-relationship scope_kind %s", quoted)
		}
	}

	for _, allowed := range []scope.ScopeKind{
		scope.KindRepository,
		scope.KindAccount,
	} {
		quoted := "'" + string(allowed) + "'"
		if strings.Contains(query, quoted) {
			t.Fatalf("ActiveScopeGenerationPartitionsQuery must NOT exclude relationship-bearing scope_kind %s", quoted)
		}
	}
}
