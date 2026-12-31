// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	activefacts "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/active"
	"github.com/eshu-hq/eshu/go/internal/testutil/reporoot"
	"gopkg.in/yaml.v3"
)

func TestListActiveSBOMAttestationAttachmentFactsQueryIsDigestBoundedAndPaged(t *testing.T) {
	t.Parallel()

	for _, want := range []string{
		"WITH eligible_scopes AS MATERIALIZED (",
		"scope.collector_kind IN (",
		"'sbom_attestation'",
		"'oci_registry'",
		"'scanner_worker'",
		"'synthetic'",
		"generation.generation_id = scope.active_generation_id",
		"generation.status = 'active'",
		"legacy_facts AS MATERIALIZED (",
		"CROSS JOIN unnest(ARRAY[",
		"JOIN LATERAL (",
		"fact.scope_id = scope.scope_id",
		"fact.generation_id = scope.generation_id",
		"fact.fact_kind >= kind.fact_kind",
		"fact.fact_kind <= kind.fact_kind",
		"ORDER BY fact.fact_kind ASC, fact.observed_at DESC",
		"OFFSET 0",
		"COALESCE(fact.source_uri, '') AS source_uri",
		"COALESCE(fact.source_record_id, '') AS source_record_id",
		"$1::text[]",
		"$2 = ''",
		"LIMIT $3",
		"'oci_registry.image_referrer'",
		"'sbom.document'",
		"'sbom.component'",
		"'sbom.dependency_relationship'",
		"'sbom.external_reference'",
		"'attestation.statement'",
		"'attestation.signature_verification'",
		"'attestation.slsa_provenance'",
		"'sbom.warning'",
		"fact.payload->>'statement_id' = ANY($1::text[])",
		"fact.payload->>'subject_digest' = ANY($1::text[])",
		"fact.payload->>'referrer_digest' = ANY($1::text[])",
		"fact.payload->>'document_digest' = ANY($1::text[])",
		"fact.payload->>'document_id' = ANY($1::text[])",
		"convert_to(fact.fact_id, 'UTF8') > convert_to($2, 'UTF8')",
		"ORDER BY convert_to(fact.fact_id, 'UTF8') ASC",
	} {
		if !strings.Contains(listActiveSBOMAttestationAttachmentFactsQuery, want) {
			t.Fatalf("listActiveSBOMAttestationAttachmentFactsQuery missing %q:\n%s", want, listActiveSBOMAttestationAttachmentFactsQuery)
		}
	}
	if strings.Contains(listActiveSBOMAttestationAttachmentFactsQuery, "'reducer_container_image_identity'") {
		t.Fatalf("legacy SBOM query must exclude identity rows:\n%s", listActiveSBOMAttestationAttachmentFactsQuery)
	}
	for _, forbidden := range []string{"identity_facts AS MATERIALIZED", "UNION ALL", "container_image_identity_current_support_facts_for("} {
		if strings.Contains(listActiveSBOMAttestationAttachmentFactsQuery, forbidden) {
			t.Fatalf("legacy SBOM query retains mixed identity operation %q:\n%s", forbidden, listActiveSBOMAttestationAttachmentFactsQuery)
		}
	}
	if !strings.Contains(activefacts.ListCurrentContainerImageIdentitySupportFactsQuery, "container_image_identity_current_support_facts_for(") {
		t.Fatalf("separate SBOM identity stream must use the support-grain function:\n%s", activefacts.ListCurrentContainerImageIdentitySupportFactsQuery)
	}
	if strings.Contains(listActiveSBOMAttestationAttachmentFactsQuery, "container_image_identity_current_facts AS") {
		t.Fatalf("SBOM loader must use the bounded current-facts function:\n%s", listActiveSBOMAttestationAttachmentFactsQuery)
	}
	if strings.Contains(listActiveSBOMAttestationAttachmentFactsQuery, "container_image_identity_current_facts_for(") {
		t.Fatalf("SBOM reducer loader must preserve support-grain correlation:\n%s", listActiveSBOMAttestationAttachmentFactsQuery)
	}

	protected := FactStore{impactStaticSnapshot: true}
	rewritten, err := protected.protectedImpactStaticFactSQL(listActiveSBOMAttestationAttachmentFactsQuery)
	if err != nil {
		t.Fatalf("protectedImpactStaticFactSQL(SBOM query) error = %v", err)
	}
	if !strings.Contains(rewritten, "WHERE fact.scope_id NOT LIKE 'image://derived/%'") {
		t.Fatalf("protectedImpactStaticFactSQL(SBOM query) omitted derived-scope fence:\n%s", rewritten)
	}
}

// TestListActiveSBOMAttestationAttachmentFactsCollectorKindsMatchRegistry reads
// specs/generated/fact-kind-registry-contracts.d/kinds/ for all nine fact kinds queried
// by listActiveSBOMAttestationAttachmentFactsQuery and asserts that every
// registered producer maps to a collector_kind allowed in eligible_scopes
// (#12901). Adding a new producer for any of these kinds fails this test
// instead of silently dropping rows at runtime.
func TestListActiveSBOMAttestationAttachmentFactsCollectorKindsMatchRegistry(t *testing.T) {
	t.Parallel()

	shardRoot := reporoot.Join(t, "specs", "generated", "fact-kind-registry-contracts.d", "kinds")

	type registryKindShard struct {
		Kind      string   `yaml:"kind"`
		Producers []string `yaml:"producers"`
	}
	producersByKind := make(map[string][]string)
	if err := filepath.WalkDir(shardRoot, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() || !strings.HasSuffix(path, ".yaml") {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		var shard registryKindShard
		if err := yaml.Unmarshal(raw, &shard); err != nil {
			return err
		}
		if shard.Kind != "" {
			producersByKind[shard.Kind] = shard.Producers
		}
		return nil
	}); err != nil {
		t.Fatalf("walk fact-kind registry shards under %s: %v", shardRoot, err)
	}

	// Explicit producer -> scope collector_kind mapping. Any new registry
	// producer fails this test so eligible_scopes is updated in lockstep.
	producerToCollectorKind := map[string]string{
		"collector-sbom-attestation": "sbom_attestation",
		"collector-oci-registry":     "oci_registry",
		"scanner-worker":             "scanner_worker",
	}

	for _, collectorKind := range sbomAttestationAttachmentCollectorKinds {
		if !strings.Contains(listActiveSBOMAttestationAttachmentFactsQuery, "'"+collectorKind+"'") {
			t.Errorf("listActiveSBOMAttestationAttachmentFactsQuery missing collector_kind %q", collectorKind)
		}
	}

	if got, want := len(sbomAttestationAttachmentFactKinds), 9; got != want {
		t.Fatalf("len(sbomAttestationAttachmentFactKinds) = %d, want %d", got, want)
	}
	for _, kind := range sbomAttestationAttachmentFactKinds {
		if !strings.Contains(listActiveSBOMAttestationAttachmentFactsQuery, "'"+kind+"'") {
			t.Errorf("listActiveSBOMAttestationAttachmentFactsQuery missing fact_kind %q", kind)
		}
		producers, found := producersByKind[kind]
		if !found {
			t.Fatalf("fact-kind registry under %s has no shard for %q", shardRoot, kind)
		}
		if len(producers) == 0 {
			t.Fatalf("fact-kind registry shard for %q declares no producers", kind)
		}
		for _, producer := range producers {
			collectorKind, mapped := producerToCollectorKind[producer]
			if !mapped {
				t.Errorf("fact kind %q has unmapped producer %q; add its collector_kind to eligible_scopes and this contract test", kind, producer)
				continue
			}
			if !slices.Contains(sbomAttestationAttachmentCollectorKinds, collectorKind) {
				t.Errorf("fact kind %q producer %q maps to collector_kind %q, missing from sbomAttestationAttachmentCollectorKinds", kind, producer, collectorKind)
			}
			if !strings.Contains(listActiveSBOMAttestationAttachmentFactsQuery, "'"+collectorKind+"'") {
				t.Errorf("fact kind %q producer %q maps to collector_kind %q, missing from SQL eligible_scopes", kind, producer, collectorKind)
			}
		}
	}
}
