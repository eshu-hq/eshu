// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

func analyzeReducerClaimBenchmarkTables(ctx context.Context, database db.Executor) error {
	for _, tableName := range []string{
		"ingestion_scopes",
		"scope_generations",
		"fact_work_items",
		"graph_projection_phase_state",
		"domain_readiness_gates",
	} {
		if _, err := database.ExecContext(ctx, "ANALYZE "+tableName); err != nil {
			return fmt.Errorf("analyze %s: %w", tableName, err)
		}
	}
	return nil
}

func applyReducerClaimBenchmarkSchema(ctx context.Context, database db.Executor) error {
	for _, stmt := range append(baselineStatementsForTest(),
		reducerClaimCapabilityColumnsSchemaSQL,
		pgshared.GraphProjectionPhaseStateSchemaSQL,
	) {
		if _, err := database.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("apply benchmark schema: %w", err)
		}
	}
	return nil
}

func createReducerClaimBenchmarkSchema(ctx context.Context, database db.Executor, schemaName string) error {
	if _, err := database.ExecContext(ctx, "CREATE SCHEMA "+schemaName); err != nil {
		return fmt.Errorf("create schema: %w", err)
	}
	if _, err := database.ExecContext(ctx, "SET search_path TO "+schemaName+", public"); err != nil {
		return fmt.Errorf("set search_path: %w", err)
	}
	if _, err := database.ExecContext(ctx, "SELECT pg_advisory_xact_lock(7260006809); CREATE EXTENSION IF NOT EXISTS pg_trgm WITH SCHEMA public"); err != nil {
		return fmt.Errorf("install pg_trgm: %w", err)
	}
	return applyReducerClaimBenchmarkSchema(ctx, database)
}

// cteBody slices the body of the CTE that starts at startMarker from the
// shipped query, ending before endMarker. It scopes a pin to one CTE when
// the pinned text legitimately appears in several.

// discardCypherExecutor accepts every write; the guard must fail the pass
// before any deployment-source statement runs.
// enrolledBackwardEvidenceRow is one fan-in readiness row of the enrolled
// phase.

// openReducerAckFanoutFreshProofDB mirrors openReducerAckFanoutProofDB but
// provisions an isolated fresh schema for proofs that execute DDL (such as
// CREATE FUNCTION / CREATE TRIGGER) so schema-cached DML slots stay clean.

// Match the contention job's ESHU_POSTGRES_DSN contract while reusing the
// existing isolated-schema bootstrap helper, which takes the test DSN name.

// openReducerFairnessClaimerDB opens an independent single-connection handle
// on the fairness proof's disposable database. Concurrency proofs give each
// concurrent claimer its own handle so that N claimers hold N live Postgres
// connections and their claim statements truly interleave at the database;
// sharing one handle (which caps at a single pooled connection) would serialize
// them and make a fence/atomicity proof vacuous. targetDSN is the second
// value openReducerFairnessDBWithSchema returns.

// openReducerFairnessDBWithSchema bootstraps a fresh disposable database on
// the public schema and returns the owning handle plus a DSN targeting that
// database, so concurrency proofs can open additional independent
// connections against the SAME database (see openReducerFairnessClaimerDB),
// which is required to exercise real concurrent claim statements rather
// than serializing behind one pooled connection.
//
// Database-level isolation (not an isolated schema): the lane's 241a/241b
// authority migrations are public-only, so ApplyBootstrapWithOptions skips
// them on an isolated schema and the later 242a definition then fails with
// a missing eshu_security schema. A fresh database keeps the full install
// and stays private to the proof.
//
// The layout derives from applyQueueTestBootstrap (#6680):
// the previous hand-picked definition list silently fell behind the
// production schema on every migration a claim or Ack path depended on
// (provenance_edge_identity_upgrade_required, projector_scope_claim_fences,
// delta_baseline_commit_sha, ...).
// TestReducerFairnessIsolatedSchemaDerivesFromBootstrap guards the
// derivation against the same production bootstrap.

// Clones the process template (#10148 PR-A) instead of bootstrapping again.

type reducerClaimBenchmarkConn struct {
	conn *sql.Conn
}

func (c reducerClaimBenchmarkConn) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return c.conn.ExecContext(ctx, query, args...)
}

func (c reducerClaimBenchmarkConn) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return c.conn.QueryContext(ctx, query, args...)
}

// reducerClaimCapabilityColumnsSchemaSQL keeps minimal Claim/ClaimBatch test
// schemas aligned with the post-base fact_work_items columns referenced by
// production SQL. These harnesses intentionally omit fact_records, so
// applying the complete container-image migrations would add unrelated schema
// dependencies.
//
// The tracked set is derived, not listed:
// TestReducerClaimCapabilityColumnsSchemaTracksClaimSQL extracts every
// fact_work_items column the production claim/ack constants reference and
// requires this statement to define each one the base fact_work_items
// migration does not. The reopened_at and last_requeue_reason columns below
// duplicate their companion migrations (reducer_work_item_reopened_at and
// fact_work_items_last_requeue_reason), which harnesses also apply; keeping
// them declared here lets the derived assertion read against this one
// statement instead of re-encoding each harness's composition.
const reducerClaimCapabilityColumnsSchemaSQL = `
ALTER TABLE fact_work_items
    ADD COLUMN IF NOT EXISTS
        container_image_identity_v2_required
        BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS
        container_image_identity_claim_epoch BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS
        container_image_identity_v2_authorized_status
        TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS
        container_image_identity_v3_required
        BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS
        container_image_identity_v3_authorized_status
        TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS
        provenance_edge_identity_upgrade_required
        BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS
        cross_scope_replay_required
        BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS
        reopened_at
        TIMESTAMPTZ NULL,
    ADD COLUMN IF NOT EXISTS
        last_requeue_reason
        TEXT NULL,
    ADD COLUMN IF NOT EXISTS
        replay_attempt_baseline
        BIGINT NOT NULL DEFAULT 0
`

func reducerDomainFairnessDSN() string {
	if dsn := strings.TrimSpace(os.Getenv("ESHU_REDUCER_FAIRNESS_PROOF_DSN")); dsn != "" {
		return dsn
	}
	return strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
}

// reducerFairnessProofOptIn routes the disposable opt-in for the DSN the
// caller resolved through reducerDomainFairnessDSN (or, for one enrolled
// proof, ESHU_POSTGRES_TEST_DSN directly): the fairness family's own
// opt-in, fail-closed when the family DSN is set without it, else the
// generic fallback the local pair sets. An opt-in other than "1" skips in
// openDisposablePublicBootstrapDB: a proof that cannot isolate itself must
// not run half-isolated.
func reducerFairnessProofOptIn(t *testing.T, dsn string) string {
	t.Helper()
	if family := strings.TrimSpace(os.Getenv("ESHU_REDUCER_FAIRNESS_PROOF_DSN")); family != "" && dsn == family {
		if os.Getenv("ESHU_REDUCER_FAIRNESS_PROOF_DISPOSABLE") != "1" {
			t.Fatal("ESHU_REDUCER_FAIRNESS_PROOF_DSN is set without ESHU_REDUCER_FAIRNESS_PROOF_DISPOSABLE=1")
		}
		return "1"
	}
	return os.Getenv("ESHU_POSTGRES_DISPOSABLE")
}

// currentProofDatabase returns the database a proof handle is connected to.

// parsePositiveInt parses a benchmark shape field as a positive integer.
// It lived in reducer_queue_claim_readiness_bench_test.go before Wave
// 1A-L3 (#13538) moved that file into queue/reducer; root benchmark tests
// (status_active_generation_index_bench_test.go) still call it here.
func parsePositiveInt(raw string) (int, bool) {
	value, err := strconv.Atoi(strings.TrimSpace(raw))
	return value, err == nil && value > 0
}
