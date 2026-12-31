// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package targeted_test

import (
	"context"
	"database/sql"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	factkeys "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/keys"
)

// refreshCandidateKeysForSeededFacts derives the relationship-reference
// sidecar rows (relationship_reference_candidate_keys) for every relationship
// fact a fixture seeded directly with SQL.
//
// Production writes the sidecar at fact-commit time through
// factkeys.RefreshRelationshipReferenceCandidateKeys. Since #12922 the keyed
// v3 loaders read only the sidecar, with no readiness marker and no
// fact_records fallback, so a fixture that seeds fact_records alone loads zero
// facts. This helper runs the production refresher over the seeded rows so
// the fixture reaches the state a committed generation reaches, instead of
// copying the key derivation. It reads rows straight from fact_records, not
// through FactStore, so it also works on the hand-built proof schemas that
// carry no delta-generation columns.
//
// The hand-built proof schema (testfixtures.DeferredPartitionProofSchemaSQL)
// declares fact_records.domain_family nullable and its seed helpers omit it.
// The keyed hydration reads only the partition leaf its domain_family names, so
// a NULL row is invisible to it. Stamp the NULL rows with the family the
// shipped fact_domain_family() function assigns each kind (it does not exist in
// that schema); on a bootstrap schema every row already carries one and this is
// a no-op.
func refreshCandidateKeysForSeededFacts(t *testing.T, ctx context.Context, database *sql.DB) {
	t.Helper()
	if _, err := database.ExecContext(ctx, `
UPDATE fact_records
SET domain_family = CASE
    WHEN fact_kind IN ('content', 'file', 'repository') THEN 'code'
    WHEN fact_kind = 'gcp_cloud_relationship' THEN 'cloud_infra'
  END
WHERE domain_family IS NULL`); err != nil {
		t.Fatalf("stamp seeded domain_family: %v", err)
	}
	rows, err := database.QueryContext(ctx, `
SELECT
    fact.fact_id, fact.scope_id, fact.generation_id, fact.fact_kind,
    fact.stable_fact_key, fact.schema_version, fact.collector_kind,
    fact.fencing_token, fact.source_confidence, fact.source_system,
    fact.source_fact_key, COALESCE(fact.source_uri, ''),
    COALESCE(fact.source_record_id, ''), fact.observed_at,
    fact.is_tombstone, fact.payload
FROM fact_records AS fact
WHERE fact.fact_kind IN ('content', 'file', 'gcp_cloud_relationship')
ORDER BY fact.fact_id ASC`)
	if err != nil {
		t.Fatalf("load seeded relationship facts: %v", err)
	}
	var envelopes []facts.Envelope
	for rows.Next() {
		envelope, scanErr := backfill.ScanFactEnvelope(rows)
		if scanErr != nil {
			_ = rows.Close()
			t.Fatalf("scan seeded relationship fact: %v", scanErr)
		}
		envelopes = append(envelopes, envelope)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		t.Fatalf("iterate seeded relationship facts: %v", err)
	}
	if err := rows.Close(); err != nil {
		t.Fatalf("close seeded relationship facts: %v", err)
	}
	const batch = 500
	for start := 0; start < len(envelopes); start += batch {
		end := min(start+batch, len(envelopes))
		if err := factkeys.RefreshRelationshipReferenceCandidateKeys(ctx, postgres.SQLDB{DB: database}, envelopes[start:end]); err != nil {
			t.Fatalf("refresh candidate keys [%d:%d]: %v", start, end, err)
		}
	}
}
