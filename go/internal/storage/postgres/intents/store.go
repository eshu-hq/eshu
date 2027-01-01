// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package intents

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"

	sharedintent "github.com/eshu-hq/eshu/go/internal/contract/intent"
)

const sharedIntentSchemaSQL = `
CREATE TABLE IF NOT EXISTS shared_projection_intents (
    intent_id TEXT PRIMARY KEY,
    projection_domain TEXT NOT NULL,
    partition_key TEXT NOT NULL,
    scope_id TEXT NOT NULL DEFAULT '',
    acceptance_unit_id TEXT NOT NULL DEFAULT '',
    repository_id TEXT NOT NULL,
    source_run_id TEXT NOT NULL,
    generation_id TEXT NOT NULL,
    partition_hash NUMERIC(20, 0) NULL,
    payload JSONB NOT NULL,
    created_at TIMESTAMPTZ NOT NULL,
    completed_at TIMESTAMPTZ NULL
);
ALTER TABLE shared_projection_intents
    ADD COLUMN IF NOT EXISTS scope_id TEXT NOT NULL DEFAULT '';
ALTER TABLE shared_projection_intents
    ADD COLUMN IF NOT EXISTS acceptance_unit_id TEXT NOT NULL DEFAULT '';
ALTER TABLE shared_projection_intents
    ADD COLUMN IF NOT EXISTS partition_hash NUMERIC(20, 0) NULL;
ALTER TABLE shared_projection_intents
    ADD COLUMN IF NOT EXISTS first_code_call_shortfall_at TIMESTAMPTZ NULL;
ALTER TABLE shared_projection_intents
    ADD COLUMN IF NOT EXISTS reopened_at TIMESTAMPTZ NULL;
ALTER TABLE shared_projection_intents
    ADD COLUMN IF NOT EXISTS projection_epoch INTEGER NOT NULL DEFAULT 0;
ALTER TABLE shared_projection_intents
    ADD COLUMN IF NOT EXISTS is_refresh_intent BOOLEAN NOT NULL
    GENERATED ALWAYS AS (COALESCE(payload->>'action' = 'refresh', false)) STORED;
CREATE INDEX IF NOT EXISTS shared_projection_intents_repo_run_idx
    ON shared_projection_intents (repository_id, source_run_id, projection_domain, created_at);
CREATE INDEX IF NOT EXISTS shared_projection_intents_acceptance_lookup_idx
    ON shared_projection_intents (scope_id, acceptance_unit_id, source_run_id, projection_domain, created_at);
CREATE INDEX IF NOT EXISTS shared_projection_intents_acceptance_partition_pending_idx
    ON shared_projection_intents (scope_id, acceptance_unit_id, source_run_id, projection_domain, partition_key, created_at, intent_id)
    WHERE completed_at IS NULL;
CREATE INDEX IF NOT EXISTS shared_projection_intents_domain_partition_pending_idx
    ON shared_projection_intents (projection_domain, created_at, intent_id)
    WHERE completed_at IS NULL AND partition_hash IS NOT NULL;
-- Drop the #3451 index whose created_at-primary order cannot serve the
-- refresh-first-primary query (#3474).
DROP INDEX IF EXISTS shared_projection_intents_domain_partition_refresh_first_idx;
CREATE INDEX IF NOT EXISTS shared_projection_intents_domain_partition_refresh_primary_idx
    ON shared_projection_intents (
        projection_domain,
        is_refresh_intent DESC,
        created_at ASC,
        intent_id ASC
    )
    WHERE completed_at IS NULL AND partition_hash IS NOT NULL;
-- Same refresh-first-primary order for the legacy NULL-partition_hash lane so
-- unhashed refresh intents are not starved during a migration window (#3474).
DROP INDEX IF EXISTS shared_projection_intents_domain_unhashed_pending_idx;
CREATE INDEX IF NOT EXISTS shared_projection_intents_domain_unhashed_refresh_primary_idx
    ON shared_projection_intents (
        projection_domain,
        is_refresh_intent DESC,
        created_at ASC,
        intent_id ASC
    )
    WHERE completed_at IS NULL AND partition_hash IS NULL;
CREATE INDEX IF NOT EXISTS shared_projection_intents_pending_idx
    ON shared_projection_intents (projection_domain, completed_at, created_at);
CREATE INDEX IF NOT EXISTS shared_projection_intents_repo_dep_epoch_idx
    ON shared_projection_intents (projection_epoch, acceptance_unit_id, created_at DESC, intent_id DESC)
    WHERE projection_domain = 'repo_dependency' AND completed_at IS NOT NULL;

CREATE TABLE IF NOT EXISTS shared_projection_partition_leases (
    projection_domain TEXT NOT NULL,
    partition_id INTEGER NOT NULL,
    partition_count INTEGER NOT NULL,
    lease_owner TEXT,
    lease_expires_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (projection_domain, partition_id, partition_count)
);
-- Claim epoch for the retirement barrier (#8659): set when a new owner
-- takes the lease, kept across that owner's heartbeats. Migration 209
-- carries the same statement for deployed databases.
ALTER TABLE shared_projection_partition_leases
    ADD COLUMN IF NOT EXISTS claimed_at TIMESTAMPTZ NULL;
`

// SharedIntentSchemaSQL returns the DDL for shared projection intent tables.
func SharedIntentSchemaSQL() string {
	return sharedIntentSchemaSQL
}

const listSharedIntentsSQL = `
SELECT intent_id, projection_domain, partition_key, scope_id,
       acceptance_unit_id, repository_id,
       source_run_id, generation_id, payload, created_at, completed_at
FROM shared_projection_intents
WHERE repository_id = $1
  AND source_run_id = $2
  AND ($3 = '' OR projection_domain = $3)
ORDER BY created_at ASC, intent_id ASC
LIMIT $4
`

const listPendingDomainIntentsSQL = `
SELECT intent_id, projection_domain, partition_key, scope_id,
       acceptance_unit_id, repository_id,
       source_run_id, generation_id, payload, created_at, completed_at
FROM shared_projection_intents
WHERE projection_domain = $1
  AND completed_at IS NULL
ORDER BY created_at ASC, intent_id ASC
LIMIT $2
`

const markIntentsCompletedSQL = `
UPDATE shared_projection_intents
SET completed_at = $1
WHERE intent_id = ANY($2)
`

// stampCodeCallShortfallOnceSQL anchors the #10947 shortfall park
// COALESCE-once in one batch-atomic statement: the first park wins, and
// RETURNING hands the caller every surviving id with its anchor so it can
// take the oldest. An intent deleted mid-cycle returns no row, which the
// caller reads as "no anchor" (NULL defers).
const stampCodeCallShortfallOnceSQL = `
UPDATE shared_projection_intents
SET first_code_call_shortfall_at = COALESCE(first_code_call_shortfall_at, $1)
WHERE intent_id = ANY($2)
RETURNING intent_id, first_code_call_shortfall_at
`

const listPendingAcceptanceUnitIntentsSQL = `
SELECT intent_id, projection_domain, partition_key, scope_id,
       acceptance_unit_id, repository_id,
       source_run_id, generation_id, payload, created_at, completed_at
FROM shared_projection_intents
WHERE scope_id = $1
  AND acceptance_unit_id = $2
  AND source_run_id = $3
  AND projection_domain = $4
  AND completed_at IS NULL
ORDER BY created_at ASC, intent_id ASC
LIMIT $5
`

const listPendingAcceptanceUnitPartitionIntentsSQL = `
SELECT intent_id, projection_domain, partition_key, scope_id,
       acceptance_unit_id, repository_id,
       source_run_id, generation_id, payload, created_at, completed_at
FROM shared_projection_intents
WHERE scope_id = $1
  AND acceptance_unit_id = $2
  AND source_run_id = $3
  AND projection_domain = $4
  AND partition_key = $5
  AND completed_at IS NULL
ORDER BY created_at ASC, intent_id ASC
LIMIT $6
`

const listAcceptanceUnitDomainIntentsSQL = `
SELECT intent_id, projection_domain, partition_key, scope_id,
       acceptance_unit_id, repository_id,
       source_run_id, generation_id, payload, created_at, completed_at
FROM shared_projection_intents
WHERE acceptance_unit_id = $1
  AND projection_domain = $2
ORDER BY created_at ASC, intent_id ASC
LIMIT $3
`

// SharedIntentFilter specifies query parameters for listing shared intents.
type SharedIntentFilter struct {
	RepositoryID     string
	SourceRunID      string
	ProjectionDomain *string
	Limit            int
}

// SharedIntentStore persists shared projection intents in PostgreSQL.
type SharedIntentStore struct {
	database db.ExecQueryer
}

// NewSharedIntentStore creates a shared intent store backed by the given
// database.
//
// ClaimPartitionLease and ReleasePartitionLease also need database to
// implement db.LockedWriteBatcher (a pool handle such as SQLDB or
// InstrumentedDB); over any other handle they return an error wrapping
// db.ErrLockedWriteBatchUnsupported and run nothing. The stores this package
// builds over a caller's handle never reach claim or release: the
// repo-dependency acceptance gate hands its transaction-backed store to its
// callback only as a reducer.RepoDependencyProjectionIntentReader (intent
// reads and completion), and upsertSharedIntentArtifacts only upserts intents.
func NewSharedIntentStore(database db.ExecQueryer) *SharedIntentStore {
	return &SharedIntentStore{database: database}
}

// EnsureSchema applies the shared projection intent DDL.
func (s *SharedIntentStore) EnsureSchema(ctx context.Context) error {
	_, err := s.database.ExecContext(ctx, sharedIntentSchemaSQL)
	return err
}

// ListIntents returns persisted intents for one repository/run pair.
func (s *SharedIntentStore) ListIntents(ctx context.Context, f SharedIntentFilter) ([]sharedintent.Row, error) {
	limit := max(f.Limit, 1)

	projDomain := ""
	if f.ProjectionDomain != nil {
		projDomain = *f.ProjectionDomain
	}

	sqlRows, err := s.database.QueryContext(
		ctx, listSharedIntentsSQL,
		f.RepositoryID,
		f.SourceRunID,
		projDomain,
		limit,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = sqlRows.Close() }()

	return scanSharedIntentRows(sqlRows)
}

// ListPendingDomainIntents returns uncompleted intents for one projection
// domain.
func (s *SharedIntentStore) ListPendingDomainIntents(ctx context.Context, domain string, limit int) ([]sharedintent.Row, error) {
	l := max(limit, 1)

	sqlRows, err := s.database.QueryContext(ctx, listPendingDomainIntentsSQL, domain, l)
	if err != nil {
		return nil, err
	}
	defer func() { _ = sqlRows.Close() }()

	return scanSharedIntentRows(sqlRows)
}

// MarkIntentsCompleted marks intents as completed by setting completed_at.
// It returns the number of rows the update matched, so the caller can tell a
// fully applied batch from a batch whose rows were deleted mid-cycle: a
// 0-row update after a non-empty request is a silent no-op the worker logs
// (#7853). A row already completed still matches (the statement does not
// filter on completed_at IS NULL), so the count is "rows matched", not "rows
// newly completed".
func (s *SharedIntentStore) MarkIntentsCompleted(ctx context.Context, intentIDs []string, completedAt time.Time) (int64, error) {
	if len(intentIDs) == 0 {
		return 0, nil
	}

	result, err := s.database.ExecContext(ctx, markIntentsCompletedSQL, completedAt, intentIDs)
	if err != nil {
		return 0, err
	}

	affected, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("count completed shared intents: %w", err)
	}
	return affected, nil
}

// StampCodeCallShortfallOnce records the first-shortfall anchor COALESCE-once
// for one parked batch (#10947) and returns the anchor per surviving intent
// id. The single UPDATE is batch-atomic: concurrent parks of the same batch
// converge on the earliest stamp instead of racing. A requested id with no
// returned row was deleted mid-cycle; the caller treats that as "no anchor"
// and keeps the batch parked (NULL defers).
func (s *SharedIntentStore) StampCodeCallShortfallOnce(ctx context.Context, intentIDs []string, now time.Time) (map[string]time.Time, error) {
	if len(intentIDs) == 0 {
		return map[string]time.Time{}, nil
	}

	sqlRows, err := s.database.QueryContext(ctx, stampCodeCallShortfallOnceSQL, now.UTC(), intentIDs)
	if err != nil {
		return nil, fmt.Errorf("stamp code call shortfall: %w", err)
	}
	defer func() { _ = sqlRows.Close() }()

	stamps := make(map[string]time.Time, len(intentIDs))
	for sqlRows.Next() {
		var intentID string
		var stamp time.Time
		if err := sqlRows.Scan(&intentID, &stamp); err != nil {
			return nil, fmt.Errorf("scan code call shortfall stamp: %w", err)
		}
		stamps[intentID] = stamp.UTC()
	}
	return stamps, sqlRows.Err()
}

// ListPendingAcceptanceUnitIntents lists uncompleted intents for one bounded
// freshness key and projection domain.
func (s *SharedIntentStore) ListPendingAcceptanceUnitIntents(
	ctx context.Context,
	key sharedintent.AcceptanceKey,
	domain string,
	limit int,
) ([]sharedintent.Row, error) {
	l := max(limit, 1)

	sqlRows, err := s.database.QueryContext(
		ctx,
		listPendingAcceptanceUnitIntentsSQL,
		key.ScopeID,
		key.AcceptanceUnitID,
		key.SourceRunID,
		domain,
		l,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = sqlRows.Close() }()

	return scanSharedIntentRows(sqlRows)
}

// ListPendingAcceptanceUnitPartitionIntents lists uncompleted intents for one
// bounded freshness key, projection domain, and selected partition key.
func (s *SharedIntentStore) ListPendingAcceptanceUnitPartitionIntents(
	ctx context.Context,
	key sharedintent.AcceptanceKey,
	domain string,
	partitionKey string,
	limit int,
) ([]sharedintent.Row, error) {
	l := max(limit, 1)

	sqlRows, err := s.database.QueryContext(
		ctx,
		listPendingAcceptanceUnitPartitionIntentsSQL,
		key.ScopeID,
		key.AcceptanceUnitID,
		key.SourceRunID,
		domain,
		partitionKey,
		l,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = sqlRows.Close() }()

	return scanSharedIntentRows(sqlRows)
}

// ListAcceptanceUnitDomainIntents lists all intents, including already
// completed ones, for one acceptance unit and projection domain. Repo-owned
// execution uses this full slice to reconstruct the authoritative snapshot
// across multiple contributing scopes before retracting repo-wide edges.
func (s *SharedIntentStore) ListAcceptanceUnitDomainIntents(
	ctx context.Context,
	acceptanceUnitID string,
	domain string,
	limit int,
) ([]sharedintent.Row, error) {
	l := max(limit, 1)

	sqlRows, err := s.database.QueryContext(
		ctx,
		listAcceptanceUnitDomainIntentsSQL,
		acceptanceUnitID,
		domain,
		l,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = sqlRows.Close() }()

	return scanSharedIntentRows(sqlRows)
}

func scanSharedIntentRows(rows db.Rows) ([]sharedintent.Row, error) {
	var result []sharedintent.Row
	for rows.Next() {
		var r sharedintent.Row
		var payloadBytes []byte
		var completedAt sql.NullTime
		if err := rows.Scan(
			&r.IntentID,
			&r.ProjectionDomain,
			&r.PartitionKey,
			&r.ScopeID,
			&r.AcceptanceUnitID,
			&r.RepositoryID,
			&r.SourceRunID,
			&r.GenerationID,
			&payloadBytes,
			&r.CreatedAt,
			&completedAt,
		); err != nil {
			return nil, fmt.Errorf("scan shared intent: %w", err)
		}
		if len(payloadBytes) > 0 {
			if err := json.Unmarshal(payloadBytes, &r.Payload); err != nil {
				return nil, fmt.Errorf("unmarshal payload: %w", err)
			}
		}
		if completedAt.Valid {
			r.CompletedAt = &completedAt.Time
		}
		result = append(result, r)
	}

	return result, rows.Err()
}

// sharedIntentScopeID keeps the storage layer compatible while reducer callers
// migrate to explicit Option B identity fields.
func sharedIntentScopeID(row sharedintent.Row) string {
	if value := strings.TrimSpace(row.ScopeID); value != "" {
		return value
	}
	return sharedIntentPayloadString(row.Payload, "scope_id")
}

// sharedIntentAcceptanceUnitID falls back to repository identity so the current
// Git collector path remains stable while the broader bounded-unit contract
// lands across the reducer.
func sharedIntentAcceptanceUnitID(row sharedintent.Row) string {
	if value := strings.TrimSpace(row.AcceptanceUnitID); value != "" {
		return value
	}
	if value := sharedIntentPayloadString(row.Payload, "acceptance_unit_id"); value != "" {
		return value
	}
	return row.RepositoryID
}

func sharedIntentPayloadString(payload map[string]any, key string) string {
	if payload == nil {
		return ""
	}
	value, ok := payload[key]
	if !ok || value == nil {
		return ""
	}
	switch typed := value.(type) {
	case string:
		return typed
	default:
		return fmt.Sprint(typed)
	}
}

// init registers the shared intent schema in the bootstrap definitions.
