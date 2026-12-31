// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

var pairLiveNow = time.Date(2026, time.December, 18, 12, 0, 0, 0, time.UTC)

func openPairProofDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the #13036 batched pair live proofs")
	}
	optIn := reducerFairnessProofOptIn(t, dsn)
	adminDSN, err := postgresproof.WithDatabase(dsn, "postgres")
	if err != nil {
		t.Fatalf("retarget pair proof DSN: %v", err)
	}
	template := postgresproof.OpenBootstrapTemplate(t, adminDSN, optIn, 5*time.Minute,
		postgresproof.FlavourPublicBootstrap,
		func(ctx context.Context, database *sql.DB) error {
			return ApplyBootstrap(ctx, SQLDB{DB: database})
		})
	return postgresproof.OpenBootstrapTemplateClone(t, adminDSN, optIn, 5*time.Minute, template)
}

func seedPairScopeGeneration(t *testing.T, ctx context.Context, database *sql.DB, scopeID, generationID string) {
	t.Helper()
	if _, err := database.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
  scope_id, scope_kind, source_system, source_key, collector_kind,
  partition_key, observed_at, ingested_at, status, payload
) VALUES ($1, 'container_image', 'synthetic', $1, 'synthetic', $1, $2, $2, 'active', '{}'::jsonb)`,
		scopeID, pairLiveNow); err != nil {
		t.Fatalf("insert scope %s: %v", scopeID, err)
	}
	if _, err := database.ExecContext(ctx, `
INSERT INTO scope_generations (
  generation_id, scope_id, trigger_kind, observed_at, ingested_at,
  status, activated_at, payload
) VALUES ($1, $2, 'synthetic', $3, $3, 'active', $3, '{}'::jsonb)`,
		generationID, scopeID, pairLiveNow); err != nil {
		t.Fatalf("insert generation %q: %v", generationID, err)
	}
	if _, err := database.ExecContext(ctx,
		`UPDATE ingestion_scopes SET active_generation_id = $1 WHERE scope_id = $2`,
		generationID, scopeID); err != nil {
		t.Fatalf("activate generation %q: %v", generationID, err)
	}
}

func seedPairFactPayload(t *testing.T, ctx context.Context, database *sql.DB, factID, scopeID, generationID, kind string, tombstone bool, observedAt time.Time, payload string) {
	t.Helper()
	if _, err := database.ExecContext(ctx, `
INSERT INTO fact_records (
  fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key,
  source_system, source_fact_key, observed_at, ingested_at, is_tombstone,
  payload, fencing_token
) VALUES ($1, $2, $3, $4, fact_domain_family($4), $1, 'synthetic', $1, $5, $5, $6, $7::jsonb, 0)`,
		factID, scopeID, generationID, kind, observedAt, tombstone, payload); err != nil {
		t.Fatalf("insert fact %s: %v", factID, err)
	}
}
