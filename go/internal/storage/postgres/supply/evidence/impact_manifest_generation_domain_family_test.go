// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence_test

import (
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	supplyevidence "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/evidence"
	supplyfanout "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/fanout"
)

// The production fan-out port (cmd/reducer supplyChainImpactFanOutFor returns
// this store unwrapped) must satisfy the reader the marker branch asserts;
// without it every marker intent fails terminally on its first claim.
var _ supplychaincore.ManifestDependencyGenerationReader = supplyfanout.SupplyChainImpactFanOutStore{}

// TestManifestGenerationQueriesDomainFamilyDriftGuard pins #13040 partition
// pruning across the SIX fact_records scans in
// supply_chain_impact_manifest_generation.go. Every scan reads a code kind
// (repository, repositoryFact, content_entity), so each carries a bare
// `fact.domain_family = 'code'` literal beside its fact_kind predicate
// (never an OR/IS NULL fallback). The tombstone arm keeps its
// `fact_kind NOT LIKE 'reducer\_%'` guard untouched.
func TestManifestGenerationQueriesDomainFamilyDriftGuard(t *testing.T) {
	t.Parallel()

	const want = "fact.domain_family = 'code'"

	for _, kind := range []string{"repository", "repositoryFact", "content_entity"} {
		resolved, err := facts.DomainFamilyForFactKind(kind)
		if err != nil {
			t.Fatalf("DomainFamilyForFactKind(%q): %v", kind, err)
		}
		if resolved != "code" {
			t.Errorf("kind %q resolves to %q, want pinned %q (update the SQL predicate if the kind crossed families)", kind, resolved, "code")
		}
	}

	queries := map[string]string{
		"manifestGenerationRepositoryQuery": supplyevidence.ManifestGenerationRepositoryQuery,
		"manifestGenerationRepoIDsQuery":    supplyevidence.ManifestGenerationRepoIDsQuery,
		"manifestGenerationDependencyQuery": supplyevidence.ManifestGenerationDependencyQuery,
		"manifestGenerationTombstoneQuery":  supplyevidence.ManifestGenerationTombstoneQuery,
	}
	// Two UNION arms each in the repository and repo-IDs reads, one scan
	// each in the dependency and tombstone reads.
	wantCounts := map[string]int{
		"manifestGenerationRepositoryQuery": 2,
		"manifestGenerationRepoIDsQuery":    2,
		"manifestGenerationDependencyQuery": 1,
		"manifestGenerationTombstoneQuery":  1,
	}
	for name, query := range queries {
		if got := strings.Count(query, want); got != wantCounts[name] {
			t.Errorf("%s: has %d occurrences of %q, want %d", name, got, want, wantCounts[name])
		}
		if strings.Contains(query, "domain_family IS NULL") ||
			strings.Contains(query, "OR fact.domain_family") ||
			strings.Contains(query, "OR domain_family") {
			t.Errorf("%s: must carry a bare literal predicate, never an OR/IS NULL fallback", name)
		}
	}
	if !strings.Contains(supplyevidence.ManifestGenerationTombstoneQuery, `fact.fact_kind NOT LIKE 'reducer\_%'`) {
		t.Error("manifestGenerationTombstoneQuery lost its fact_kind NOT LIKE 'reducer\\_%' guard")
	}
}
