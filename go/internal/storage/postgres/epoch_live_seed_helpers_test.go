// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"testing"
	"time"
)

func seedIngestionScopeLive(t *testing.T, db *sql.DB, scopeID, generationID string) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()

	_, err := db.ExecContext(ctx,
		`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
		 VALUES ($1, 'repository', 'oci_registry', $1, 'oci_registry', $1, $2, $2, 'active', $3)`,
		scopeID, now, generationID)
	if err != nil {
		t.Fatalf("seed ingestion_scopes: %v", err)
	}

	_, err = db.ExecContext(ctx,
		`INSERT INTO scope_generations (scope_id, generation_id, trigger_kind, observed_at, ingested_at, status)
		 VALUES ($1, $2, 'manual', $3, $3, 'active')`,
		scopeID, generationID, now)
	if err != nil {
		t.Fatalf("seed scope_generations: %v", err)
	}
}

// seedIdentityFactLive seeds one identity fact_records row for scopeID/generationID.
func seedIdentityFactLive(t *testing.T, db *sql.DB, scopeID, generationID string) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()

	factID := "fact-" + generationID + "-1"
	_, err := db.ExecContext(
		ctx,
		`INSERT INTO fact_records (
		    fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
		    schema_version, collector_kind, fencing_token, source_confidence,
		    source_system, source_fact_key, source_uri, source_record_id,
		    observed_at, ingested_at, is_tombstone, payload, domain_family
		 ) VALUES (
		    $1, $2, $3, 'oci_registry.image_tag_observation', $4,
		    '1.0.0', 'oci_registry', 0, 'reported',
		    'oci_registry', $4, 'oci://example/repo:latest', 'repo:latest',
		    $5, $5, FALSE, '{"registry":"example.com","repository":"repo","tag":"latest"}'::jsonb, fact_domain_family('oci_registry.image_tag_observation')
		 )`,
		factID, scopeID, generationID, "stable-"+factID, now,
	)
	if err != nil {
		t.Fatalf("seed fact_records: %v", err)
	}
}

// seedIdentityFactAtLive seeds one identity fact_records row with an explicit
// fact ID and observed_at, so a test can hold count and max(observed_at)
// equal across a supersession while the active pair changes.
func seedIdentityFactAtLive(t *testing.T, db *sql.DB, factID, scopeID, generationID string, observedAt time.Time) {
	t.Helper()
	ctx := context.Background()

	_, err := db.ExecContext(
		ctx,
		`INSERT INTO fact_records (
		    fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
		    schema_version, collector_kind, fencing_token, source_confidence,
		    source_system, source_fact_key, source_uri, source_record_id,
		    observed_at, ingested_at, is_tombstone, payload, domain_family
		 ) VALUES (
		    $1, $2, $3, 'oci_registry.image_tag_observation', $4,
		    '1.0.0', 'oci_registry', 0, 'reported',
		    'oci_registry', $4, 'oci://example/repo:latest', 'repo:latest',
		    $5, $5, FALSE, '{"registry":"example.com","repository":"repo","tag":"latest"}'::jsonb, fact_domain_family('oci_registry.image_tag_observation')
		 )`,
		factID, scopeID, generationID, "stable-"+factID, observedAt,
	)
	if err != nil {
		t.Fatalf("seed fact_records: %v", err)
	}
}
