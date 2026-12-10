// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"strings"
	"testing"

	storagepostgres "github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

func TestContainerImageIdentityListQueryFoldsAuthorizedCurrentSupports(t *testing.T) {
	t.Parallel()

	query := listContainerImageIdentitiesQuery
	for _, want := range []string{
		"FROM container_image_identity_current_supports",
		"source_repository_ids && $8::text[]",
		"PARTITION BY digest",
		"identity_id > $6",
		"ORDER BY winner.identity_id ASC",
	} {
		if !strings.Contains(query, want) {
			t.Fatalf("list query missing %q:\n%s", want, query)
		}
	}
	if strings.Contains(query, "FROM fact_records") {
		t.Fatalf("v3 list query must not read legacy fact_records:\n%s", query)
	}
	authPos := strings.Index(query, "source_repository_ids && $8::text[]")
	foldPos := strings.Index(query, "PARTITION BY digest")
	if authPos < 0 || foldPos < 0 || authPos > foldPos {
		t.Fatalf("authorization must filter supports before canonical folding:\n%s", query)
	}
}

func TestContainerImageIdentityAggregateQueriesCountCanonicalDigests(t *testing.T) {
	t.Parallel()

	for name, query := range map[string]string{
		"rollup":              containerImageIdentityAggregateRollupQuery,
		"canonical_inventory": containerImageIdentityCanonicalInventoryQueryTemplate,
		"inventory":           containerImageIdentityInventoryQueryTemplate,
	} {
		if !strings.Contains(query, "container_image_identity_current_supports") {
			t.Fatalf("%s query does not read current v3 supports:\n%s", name, query)
		}
		if strings.Contains(query, "FROM fact_records") {
			t.Fatalf("%s query still reads legacy fact_records:\n%s", name, query)
		}
		if !strings.Contains(query, "source_repository_ids && $6::text[]") {
			t.Fatalf("%s query does not authorize supports before folding:\n%s", name, query)
		}
	}
	if !strings.Contains(containerImageIdentityAggregateRollupQuery, "GROUP BY GROUPING SETS") {
		t.Fatalf("rollup query must compute total and buckets in one GROUPING SETS pass:\n%s", containerImageIdentityAggregateRollupQuery)
	}
	if !strings.Contains(containerImageIdentityAggregateRollupQuery, "WHERE support.support_rank = 1") {
		t.Fatalf("rollup query must fold to one canonical row per digest before counting:\n%s", containerImageIdentityAggregateRollupQuery)
	}
	if !strings.Contains(containerImageIdentityInventoryQueryTemplate, "COUNT(DISTINCT digest)") {
		t.Fatalf("repository inventory must count each digest once per visible association:\n%s", containerImageIdentityInventoryQueryTemplate)
	}
}

func TestContainerImageIdentityCanonicalWinnerBreaksCrossScopeTies(t *testing.T) {
	t.Parallel()

	for name, query := range map[string]string{
		"list":                listContainerImageIdentitiesQuery,
		"aggregate":           containerImageIdentityAggregateRollupQuery,
		"canonical_inventory": containerImageIdentityCanonicalInventoryQueryTemplate,
	} {
		if !strings.Contains(query, "repository_id,\n                image_ref,\n                scope_id,\n                support_id") {
			t.Fatalf("%s canonical ranking lacks a deterministic cross-scope tie-break:\n%s", name, query)
		}
	}
}

func TestContainerImageIdentityCanonicalStrengthIsFoldedIndependently(t *testing.T) {
	t.Parallel()

	strengthMarkers := []string{
		"WHEN 'explicit_digest' THEN 50",
		"WHEN 'oci_config_source_label_with_digest' THEN 40",
		"WHEN 'artifact_digest_with_registry_observation' THEN 30",
		"WHEN 'immutable_digest' THEN 20",
		"WHEN 'tag_observation_with_digest' THEN 10",
		"support.identity_strength ASC",
		"support.support_id",
	}
	for name, query := range map[string]string{
		"list":                listContainerImageIdentitiesQuery,
		"aggregate":           containerImageIdentityAggregateRollupQuery,
		"canonical_inventory": containerImageIdentityCanonicalInventoryQueryTemplate,
	} {
		for _, want := range strengthMarkers {
			if !strings.Contains(query, want) {
				t.Errorf("%s query missing strength precedence %q:\n%s", name, want, query)
			}
		}
	}
	if !strings.Contains(listContainerImageIdentitiesQuery, "identity_strengths AS MATERIALIZED") {
		t.Fatalf("list query missing identity_strengths fold:\n%s", listContainerImageIdentitiesQuery)
	}
	if !strings.Contains(listContainerImageIdentitiesQuery, "'identity_strength', grouped.identity_strength") {
		t.Fatalf("list query does not expose folded identity strength:\n%s", listContainerImageIdentitiesQuery)
	}
	if strings.Contains(listContainerImageIdentitiesQuery, "'identity_strength', winner.identity_strength") {
		t.Fatalf("list query exposes metadata-winner strength instead of the independent fold:\n%s", listContainerImageIdentitiesQuery)
	}
	for name, query := range map[string]string{
		"aggregate":           containerImageIdentityAggregateRollupQuery,
		"canonical_inventory": containerImageIdentityCanonicalInventoryQueryTemplate,
	} {
		if !strings.Contains(query, "first_value(support.identity_strength) OVER (") {
			t.Fatalf("%s query must compute independent strength fold via first_value window:\n%s", name, query)
		}
		if strings.Contains(query, "JOIN identity_strengths") {
			t.Fatalf("%s query must not self-join identity_strengths:\n%s", name, query)
		}
		if !strings.Contains(query, "canonical_identity_strength") {
			t.Fatalf("%s query does not expose folded identity strength:\n%s", name, query)
		}
	}
}

func TestContainerImageIdentityStrengthOrderMatchesDeployedFunction(t *testing.T) {
	t.Parallel()

	normalize := func(sql string) string {
		return strings.Join(strings.Fields(sql), " ")
	}
	deployed := normalize(storagepostgres.MigrationSQL("container_image_identity_strength_precedence"))
	strengthOrder := normalize(containerImageIdentityStrengthOrderSQL)
	if got := strings.Count(deployed, strengthOrder); got != 1 {
		t.Fatalf("deployed strength order occurrences = %d, want exactly 1 for %q", got, strengthOrder)
	}
}
