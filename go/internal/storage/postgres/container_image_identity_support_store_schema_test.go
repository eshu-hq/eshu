// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"strings"
	"testing"
)

func TestContainerImageIdentityCurrentFactsRanksIdentityStrength(t *testing.T) {
	t.Parallel()

	sql := baselineSQLForTest()
	for _, want := range []string{
		"identity_strengths AS MATERIALIZED",
		"PARTITION BY support.digest",
		"WHEN 'explicit_digest' THEN 50",
		"WHEN 'oci_config_source_label_with_digest' THEN 40",
		"WHEN 'artifact_digest_with_registry_observation' THEN 30",
		"WHEN 'immutable_digest' THEN 20",
		"WHEN 'tag_observation_with_digest' THEN 10",
		"support.identity_strength ASC",
		"support.support_id",
		"identity_strength.value AS identity_strength",
		"'evidence_fact_ids', to_jsonb(folded.evidence_fact_ids)",
		"'identity_strength', folded.identity_strength",
	} {
		if !containsSQLForTest(sql, want) {
			t.Errorf("identity-strength migration missing %q", want)
		}
	}
	if containsSQLForTest(sql, "'identity_strength', winner.identity_strength") {
		t.Fatal("identity-strength migration still publishes the incidental row winner")
	}
}

func TestContainerImageIdentitySupportPaginationUsesBytewiseFactIDOrder(t *testing.T) {
	t.Parallel()

	sql := baselineSQLForTest()
	for _, want := range []string{
		"convert_to(state.scope_id, 'UTF8')",
		"convert_to(support.digest, 'UTF8')",
		"convert_to(fact.payload->>'digest', 'UTF8')",
		"convert_to(cursor.scope_id, 'UTF8')",
		"convert_to(cursor.digest, 'UTF8')",
	} {
		if !containsSQLForTest(sql, want) {
			t.Fatalf("support pagination migration missing bytewise key %q:\n%s", want, sql)
		}
	}
	for _, forbidden := range []string{
		"(state.scope_id, support.digest, support.support_id) >",
		"ORDER BY state.scope_id, support.digest, support.support_id",
		"(state.scope_id, fact.payload->>'digest', sha256(convert_to(fact.fact_id, 'UTF8'))) >",
	} {
		if containsSQLForTest(sql, forbidden) {
			t.Fatalf("support pagination migration retains collation-sensitive key %q:\n%s", forbidden, sql)
		}
	}
	// #8880: the supply-chain caller orders core evidence by bytes in Go and
	// bounds the suppression tail with a byte-order statement; the collation
	// must never decide either order.
	suppression := sqlWithoutLineComments(supplyChainImpactBranch(t, "vulnerability_suppression").SQL)
	if !strings.Contains(suppression, "ORDER BY convert_to(fact.fact_id, 'UTF8')") {
		t.Fatalf("supply-chain suppression statement missing the bytewise order key:\n%s", suppression)
	}
}
