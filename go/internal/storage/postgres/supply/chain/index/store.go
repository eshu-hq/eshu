// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package index

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"
	supplyimpact "github.com/eshu-hq/eshu/go/internal/facts/supply/impact"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	payloadstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/payload"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/jackc/pgx/v5/pgconn"
)

// Backfill marker names persisted in supply_chain_impact_catalog_asset_index_state
// (#11943 Stage 2B-1).
const (
	MarkerVulnCatalogIndexV1 = "vuln_catalog_index_v1"
	MarkerAssetKeyIndexV1    = "asset_key_index_v1"
	MarkerAssetOwnedEvalV1   = "asset_owned_eval_v1"

	derivedImageScopePrefix = "image://derived/"
)

const (
	factEnvelopeColumns = `
    fact.fact_id, fact.scope_id, fact.generation_id, fact.fact_kind,
    fact.stable_fact_key, fact.schema_version, fact.collector_kind,
    fact.fencing_token, fact.source_confidence, fact.source_system,
    fact.source_fact_key, COALESCE(fact.source_uri, ''),
    COALESCE(fact.source_record_id, ''), fact.observed_at,
    fact.is_tombstone, fact.payload`

	markersCompleteCountSQL = `
SELECT COUNT(*)
FROM supply_chain_impact_catalog_asset_index_state
WHERE marker_name = ANY($1::text[])
  AND completed_at IS NOT NULL`

	ensureStateMarkerSQL = `
INSERT INTO supply_chain_impact_catalog_asset_index_state (marker_name)
VALUES ($1)
ON CONFLICT (marker_name) DO NOTHING`

	readStateMarkerSQL = `
SELECT cursor_scope_id, cursor_generation_id, scopes_processed, rows_written, completed_at
FROM supply_chain_impact_catalog_asset_index_state
WHERE marker_name = $1`

	advanceStateMarkerSQL = `
UPDATE supply_chain_impact_catalog_asset_index_state
SET cursor_scope_id = $2,
    cursor_generation_id = $3,
    scopes_processed = scopes_processed + $4,
    rows_written = rows_written + $5,
    updated_at = NOW()
WHERE marker_name = $1`

	completeStateMarkerSQL = `
INSERT INTO supply_chain_impact_catalog_asset_index_state (marker_name, completed_at, updated_at)
VALUES ($1, NOW(), NOW())
ON CONFLICT (marker_name) DO UPDATE SET
    completed_at = COALESCE(supply_chain_impact_catalog_asset_index_state.completed_at, NOW()),
    updated_at = NOW()`

	stage2b1PendingBackfillWorkExprSQL = `(
    EXISTS (
        SELECT 1
        FROM supply_chain_impact_asset_dirty_triggers
        WHERE trigger_reason = 'stage2b1_backfill'
    )
    OR EXISTS (
        SELECT 1
        FROM fact_work_items
        WHERE stage = 'reducer'
          AND domain = 'supply_chain_impact'
          AND status IN ('pending', 'claimed', 'running', 'retrying')
          AND payload->>'stage2b1_backfill' = 'true'
    )
)`

	hasPendingStage2B1BackfillWorkSQL = `SELECT ` + stage2b1PendingBackfillWorkExprSQL

	cutoverPrereqsReadySQL = `
SELECT
    EXISTS (
        SELECT 1
        FROM supply_chain_impact_finding_supports_backfill
        WHERE marker_name = 'supply_chain_impact_owner_scope_fill_v2'
          AND completed_at IS NOT NULL
          AND contract_version = 1
    )
    AND NOT ` + stage2b1PendingBackfillWorkExprSQL

	protectionEngagedProbeSQL = `SELECT 1 FROM eshu_security.role_policy_state WHERE singleton LIMIT 1`
)

// MarkerState is one row from supply_chain_impact_catalog_asset_index_state.
type MarkerState struct {
	MarkerName         string
	CursorScopeID      string
	CursorGenerationID string
	ScopesProcessed    int64
	RowsWritten        int64
	Completed          bool
	CompletedAt        time.Time
}

// Store implements the catalog/asset index port over Postgres (#11943 Stage
// 2B-1): the Layer 0 key half (contractsupply.CatalogAssetIndexKeys) plus the
// envelope reads.
type Store struct {
	DB             db.ExecQueryer
	Instruments    *telemetry.Instruments
	ManifestReader supplyimpact.ManifestDependencyReader
}

var _ contractsupply.CatalogAssetIndexKeys = Store{}

// NewStore wraps database for normalized catalog/asset index persistence.
func NewStore(database db.ExecQueryer) Store {
	return Store{DB: database}
}

// WithInstruments wires OTel instruments onto a copy of Store.
func (s Store) WithInstruments(inst *telemetry.Instruments) Store {
	s.Instruments = inst
	return s
}

// WithManifestReader wires a ManifestDependencyGenerationReader onto a copy of Store.
func (s Store) WithManifestReader(reader supplyimpact.ManifestDependencyReader) Store {
	s.ManifestReader = reader
	return s
}

// IsAssetOwnedEvalReady reports whether vuln_catalog_index_v1 and
// asset_key_index_v1 have both completed.
func (s Store) IsAssetOwnedEvalReady(ctx context.Context) (bool, error) {
	return s.markersComplete(ctx, []string{MarkerVulnCatalogIndexV1, MarkerAssetKeyIndexV1})
}

// IsCutoverReady reports whether all three Stage 2B-1 convergence markers
// (vuln_catalog_index_v1, asset_key_index_v1, asset_owned_eval_v1) have
// completed AND supply_chain_impact_owner_scope_fill_v2 is complete at
// contract_version = 1 AND zero pending stage2b1_backfill dirty triggers remain.
func (s Store) IsCutoverReady(ctx context.Context) (bool, error) {
	markersReady, err := s.markersComplete(ctx, []string{MarkerVulnCatalogIndexV1, MarkerAssetKeyIndexV1, MarkerAssetOwnedEvalV1})
	if err != nil || !markersReady {
		return markersReady, err
	}
	rows, err := s.DB.QueryContext(ctx, cutoverPrereqsReadySQL)
	if err != nil {
		return false, fmt.Errorf("read stage2b1 cutover prerequisites: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var ready bool
	if rows.Next() {
		if err := rows.Scan(&ready); err != nil {
			return false, fmt.Errorf("scan stage2b1 cutover prerequisites: %w", err)
		}
	}
	if err := rows.Err(); err != nil {
		return false, fmt.Errorf("read stage2b1 cutover prerequisites: %w", err)
	}
	return ready, nil
}

func (s Store) markersComplete(ctx context.Context, markers []string) (bool, error) {
	if s.DB == nil {
		return false, errors.New("catalog/asset index store database is required")
	}
	if len(markers) == 0 {
		return true, nil
	}
	rows, err := s.DB.QueryContext(ctx, markersCompleteCountSQL, array.Of(markers))
	if err != nil {
		return false, fmt.Errorf("read catalog/asset index readiness: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var count int
	if rows.Next() {
		if err := rows.Scan(&count); err != nil {
			return false, fmt.Errorf("scan catalog/asset index readiness: %w", err)
		}
	}
	if err := rows.Err(); err != nil {
		return false, fmt.Errorf("read catalog/asset index readiness: %w", err)
	}
	return count == len(markers), nil
}

// MarkComplete stamps completed_at on markerName idempotently.
func (s Store) MarkComplete(ctx context.Context, markerName string) error {
	if s.DB == nil {
		return errors.New("catalog/asset index store database is required")
	}
	markerName = strings.TrimSpace(markerName)
	if markerName == "" {
		return errors.New("marker_name is required")
	}
	if _, err := s.DB.ExecContext(ctx, completeStateMarkerSQL, markerName); err != nil {
		return fmt.Errorf("complete catalog/asset index marker %q: %w", markerName, err)
	}
	return nil
}

// ReadMarkerState returns the persisted state of markerName (creating an
// incomplete zero-cursor row if absent).
func (s Store) ReadMarkerState(ctx context.Context, markerName string) (MarkerState, error) {
	if s.DB == nil {
		return MarkerState{}, errors.New("catalog/asset index store database is required")
	}
	markerName = strings.TrimSpace(markerName)
	if markerName == "" {
		return MarkerState{}, errors.New("marker_name is required")
	}
	if _, err := s.DB.ExecContext(ctx, ensureStateMarkerSQL, markerName); err != nil {
		return MarkerState{}, fmt.Errorf("ensure catalog/asset index marker %q: %w", markerName, err)
	}
	rows, err := s.DB.QueryContext(ctx, readStateMarkerSQL, markerName)
	if err != nil {
		return MarkerState{}, fmt.Errorf("read catalog/asset index marker %q: %w", markerName, err)
	}
	defer func() { _ = rows.Close() }()
	state := MarkerState{MarkerName: markerName}
	if rows.Next() {
		var completedAt sql.NullTime
		if err := rows.Scan(&state.CursorScopeID, &state.CursorGenerationID, &state.ScopesProcessed, &state.RowsWritten, &completedAt); err != nil {
			return MarkerState{}, fmt.Errorf("scan catalog/asset index marker %q: %w", markerName, err)
		}
		if completedAt.Valid {
			state.Completed = true
			state.CompletedAt = completedAt.Time
		}
	}
	if err := rows.Err(); err != nil {
		return MarkerState{}, fmt.Errorf("read catalog/asset index marker %q: %w", markerName, err)
	}
	return state, nil
}

func hasPendingStage2B1BackfillWork(ctx context.Context, q db.Queryer) (bool, error) {
	rows, err := q.QueryContext(ctx, hasPendingStage2B1BackfillWorkSQL)
	if err != nil {
		return false, fmt.Errorf("check pending stage2b1 backfill work: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var pending bool
	if rows.Next() {
		if err := rows.Scan(&pending); err != nil {
			return false, fmt.Errorf("scan pending stage2b1 backfill work: %w", err)
		}
	}
	if err := rows.Err(); err != nil {
		return false, fmt.Errorf("check pending stage2b1 backfill work: %w", err)
	}
	return pending, nil
}

func (s Store) isProtectionEngaged(ctx context.Context) (bool, error) {
	if s.DB == nil {
		return false, errors.New("catalog/asset index store database is required")
	}
	rows, err := s.DB.QueryContext(ctx, protectionEngagedProbeSQL)
	if err != nil {
		if isAuthorityLayoutAbsent(err) {
			return false, nil
		}
		return false, fmt.Errorf("read protected policy engagement: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			if isAuthorityLayoutAbsent(err) {
				return false, nil
			}
			return false, fmt.Errorf("read protected policy engagement: %w", err)
		}
		return false, nil
	}
	if err := rows.Err(); err != nil {
		return false, fmt.Errorf("read protected policy engagement: %w", err)
	}
	return true, nil
}

func isAuthorityLayoutAbsent(err error) bool {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return false
	}
	if pgErr.Code == "42P01" {
		return strings.Contains(pgErr.Message, "role_policy_state")
	}
	return pgErr.Code == "3F000" && strings.Contains(pgErr.Message, "eshu_security")
}

func scanFactEnvelope(rows db.Rows) (facts.Envelope, error) {
	var (
		env           facts.Envelope
		sourceSystem  string
		sourceFactKey string
		sourceURI     string
		sourceRecID   string
		payloadRaw    []byte
	)
	if err := rows.Scan(
		&env.FactID,
		&env.ScopeID,
		&env.GenerationID,
		&env.FactKind,
		&env.StableFactKey,
		&env.SchemaVersion,
		&env.CollectorKind,
		&env.FencingToken,
		&env.SourceConfidence,
		&sourceSystem,
		&sourceFactKey,
		&sourceURI,
		&sourceRecID,
		&env.ObservedAt,
		&env.IsTombstone,
		&payloadRaw,
	); err != nil {
		return facts.Envelope{}, err
	}
	env.SourceRef = facts.Ref{
		SourceSystem:   sourceSystem,
		FactKey:        sourceFactKey,
		SourceURI:      sourceURI,
		SourceRecordID: sourceRecID,
	}
	if len(payloadRaw) > 0 {
		payload, err := payloadstore.UnmarshalFactPayload(payloadRaw)
		if err != nil {
			return facts.Envelope{}, fmt.Errorf("decode fact %q payload: %w", env.FactID, err)
		}
		env.Payload = payload
	}
	return env, nil
}
