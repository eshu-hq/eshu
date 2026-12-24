// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cicdstore

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// ErrStaleFence reports that the row already stored for that scope+repository
// outranks a watermark write: an older claim of the same generation, or a
// different generation that observed an older run.
var ErrStaleFence = errors.New("ci/cd run watermark stale fence")

// WatermarkKey identifies one polled CI/CD run target: the ingestion scope and
// repository for which a bounded run window is tracked.
type WatermarkKey struct {
	ScopeID    string
	Repository string
}

// Validate rejects an incomplete key before it reaches storage.
func (k WatermarkKey) Validate() error {
	if strings.TrimSpace(k.ScopeID) == "" {
		return fmt.Errorf("ci/cd run watermark scope_id is required")
	}
	if strings.TrimSpace(k.Repository) == "" {
		return fmt.Errorf("ci/cd run watermark repository is required")
	}
	return nil
}

// Watermark is the persisted marker recording the newest provider run ID a
// claim observed for one WatermarkKey, fenced by the claim that wrote it.
type Watermark struct {
	Key          WatermarkKey
	LastRunID    string
	GenerationID string
	FencingToken int64
	UpdatedAt    time.Time
}

// Validate rejects an incomplete watermark before it reaches storage.
func (w Watermark) Validate() error {
	if err := w.Key.Validate(); err != nil {
		return err
	}
	if strings.TrimSpace(w.LastRunID) == "" {
		return fmt.Errorf("ci/cd run watermark last_run_id is required")
	}
	if _, err := strconv.ParseInt(w.LastRunID, 10, 64); err != nil {
		return fmt.Errorf("ci/cd run watermark last_run_id must be a decimal run id: %w", err)
	}
	if strings.TrimSpace(w.GenerationID) == "" {
		return fmt.Errorf("ci/cd run watermark generation_id is required")
	}
	if w.FencingToken <= 0 {
		return fmt.Errorf("ci/cd run watermark fencing_token must be positive")
	}
	return nil
}

// WatermarkStore persists claim-fenced CI/CD run watermarks.
type WatermarkStore interface {
	Load(context.Context, WatermarkKey) (Watermark, bool, error)
	Save(context.Context, Watermark) error
}

const cicdRunWatermarkSchemaSQL = `
CREATE TABLE IF NOT EXISTS cicd_run_watermarks (
    scope_id TEXT NOT NULL,
    repository TEXT NOT NULL,
    generation_id TEXT NOT NULL,
    fencing_token BIGINT NOT NULL,
    last_run_id TEXT NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (scope_id, repository)
);
`

const loadCICDRunWatermarkQuery = `
SELECT last_run_id, generation_id, fencing_token, updated_at
FROM cicd_run_watermarks
WHERE scope_id = $1
  AND repository = $2
`

// saveCICDRunWatermarkQuery intentionally has NO generation_id/fencing_token
// predicate on the SELECT side of the guard (unlike
// cloud/aws/pagination_checkpoint.go's Load): a watermark must be readable ACROSS
// generations, because gap detection compares this cycle's window against a
// PRIOR cycle's (necessarily different generation_id) watermark. Only Save
// is guarded.
//
// The fence is compared only inside one generation. A fencing token counts
// claims of one work item, and the planner mints one work item per generation,
// so each generation restarts at 1: comparing fences across generations would
// let one retried claim refuse every first-attempt claim after it (#10063).
// Across generations the guard orders by run ID, the same numeric order gap
// detection reads, so an older generation finishing late cannot regress the row.
// Watermark.Validate keeps both casts safe.
const saveCICDRunWatermarkQuery = `
INSERT INTO cicd_run_watermarks (
    scope_id,
    repository,
    generation_id,
    fencing_token,
    last_run_id,
    updated_at
) VALUES (
    $1, $2, $3, $4, $5, $6
)
ON CONFLICT (scope_id, repository) DO UPDATE SET
    generation_id = EXCLUDED.generation_id,
    fencing_token = EXCLUDED.fencing_token,
    last_run_id = EXCLUDED.last_run_id,
    updated_at = EXCLUDED.updated_at
WHERE (cicd_run_watermarks.generation_id = EXCLUDED.generation_id
       AND cicd_run_watermarks.fencing_token <= EXCLUDED.fencing_token)
   OR (cicd_run_watermarks.generation_id <> EXCLUDED.generation_id
       AND cicd_run_watermarks.last_run_id::bigint <= EXCLUDED.last_run_id::bigint)
`

// CICDRunWatermarkStore persists claim-fenced CI/CD run watermarks in
// Postgres, closing the #5429 cross-cycle gap-detection watermark across
// process restarts and collector replicas. Inside one generation it mirrors
// AWSPaginationCheckpointStore's fencing pattern (a Save carrying a fencing
// token older than the stored row is rejected); across generations it orders by
// run ID. Load has no generation/fencing predicate: unlike an AWS
// pagination checkpoint (resume state scoped to ONE generation's scan), a
// run watermark must be readable by a LATER generation to detect a gap
// against an EARLIER generation's progress.
type CICDRunWatermarkStore struct {
	database db.ExecQueryer
	Now      func() time.Time
}

// NewCICDRunWatermarkStore constructs a watermark store over the shared
// data-plane database.
func NewCICDRunWatermarkStore(database db.ExecQueryer) CICDRunWatermarkStore {
	return CICDRunWatermarkStore{database: database}
}

// CICDRunWatermarkSchemaSQL returns the DDL for CI/CD run watermark rows.
func CICDRunWatermarkSchemaSQL() string {
	return cicdRunWatermarkSchemaSQL
}

// EnsureSchema applies the CI/CD run watermark DDL.
func (s CICDRunWatermarkStore) EnsureSchema(ctx context.Context) error {
	if s.database == nil {
		return fmt.Errorf("ci/cd run watermark database is required")
	}
	if _, err := s.database.ExecContext(ctx, cicdRunWatermarkSchemaSQL); err != nil {
		return fmt.Errorf("ensure ci/cd run watermark schema: %w", err)
	}
	return nil
}

// Load returns the stored watermark for key, regardless of which generation
// wrote it.
func (s CICDRunWatermarkStore) Load(
	ctx context.Context,
	key WatermarkKey,
) (Watermark, bool, error) {
	if s.database == nil {
		return Watermark{}, false, fmt.Errorf("ci/cd run watermark database is required")
	}
	if err := key.Validate(); err != nil {
		return Watermark{}, false, err
	}
	rows, err := s.database.QueryContext(ctx, loadCICDRunWatermarkQuery, key.ScopeID, key.Repository)
	if err != nil {
		return Watermark{}, false, fmt.Errorf("load ci/cd run watermark: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return Watermark{}, false, fmt.Errorf("load ci/cd run watermark: %w", err)
		}
		return Watermark{}, false, nil
	}
	var lastRunID, generationID string
	var fencingToken int64
	var updatedAt time.Time
	if err := rows.Scan(&lastRunID, &generationID, &fencingToken, &updatedAt); err != nil {
		return Watermark{}, false, fmt.Errorf("scan ci/cd run watermark: %w", err)
	}
	if err := rows.Err(); err != nil {
		return Watermark{}, false, fmt.Errorf("load ci/cd run watermark: %w", err)
	}
	return Watermark{
		Key:          key,
		LastRunID:    lastRunID,
		GenerationID: generationID,
		FencingToken: fencingToken,
		UpdatedAt:    updatedAt.UTC(),
	}, true, nil
}

// Save upserts a watermark. Inside one generation, a fencing token strictly
// older than the stored row's is rejected with ErrStaleFence and an
// equal one succeeds (idempotent redelivery). Across generations, a run ID
// older than the stored row's is rejected the same way.
func (s CICDRunWatermarkStore) Save(ctx context.Context, value Watermark) error {
	if s.database == nil {
		return fmt.Errorf("ci/cd run watermark database is required")
	}
	if err := value.Validate(); err != nil {
		return err
	}
	updatedAt := value.UpdatedAt.UTC()
	if updatedAt.IsZero() {
		updatedAt = s.now()
	}
	result, err := s.database.ExecContext(
		ctx,
		saveCICDRunWatermarkQuery,
		value.Key.ScopeID,
		value.Key.Repository,
		value.GenerationID,
		value.FencingToken,
		value.LastRunID,
		updatedAt,
	)
	if err != nil {
		return fmt.Errorf("save ci/cd run watermark: %w", err)
	}
	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("read ci/cd run watermark mutation result: %w", err)
	}
	if rowsAffected == 0 {
		return ErrStaleFence
	}
	return nil
}

func (s CICDRunWatermarkStore) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

var _ WatermarkStore = CICDRunWatermarkStore{}
