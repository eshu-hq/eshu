// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package crossplanestore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	reducercrossplane "github.com/eshu-hq/eshu/go/internal/contract/crossplane/targets"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// ListCrossplaneCompositionRedriveTargetScopesQuery discovers OTHER scopes
// with active CrossplaneComposition targets matching one XRD's
// (composite_group, composite_kind) whose confirmed_xrd_uid differs from the
// activating XRD's UID ($6). Joins ingestion_scopes and scope_generations so
// inactive or retired scopes are excluded and quiet delta generations return
// the scope's current active_generation_id.
//
// Placeholders: $1 composite_group, $2 composite_kind, $3 xrd_scope_id,
// $4 after_scope_id cursor, $5 page limit, $6 activating xrd_uid.
const ListCrossplaneCompositionRedriveTargetScopesQuery = `
SELECT
    target.scope_id,
    scope.active_generation_id
FROM crossplane_composition_targets AS target
JOIN ingestion_scopes AS scope
  ON scope.scope_id = target.scope_id
 AND scope.active_generation_id IS NOT NULL
JOIN scope_generations AS generation
  ON generation.scope_id = scope.scope_id
 AND generation.generation_id = scope.active_generation_id
 AND generation.status = 'active'
WHERE target.composite_group = $1
  AND target.composite_kind = $2
  AND target.scope_id <> $3
  AND target.scope_id > $4
  AND target.confirmed_xrd_uid <> $6
ORDER BY target.scope_id ASC
LIMIT $5
`

// lockCompositionTargetsScopeSQL serializes per-scope target replacements with
// a transaction-scoped FIPS-safe 64-bit advisory lock (never md5).
const lockCompositionTargetsScopeSQL = `SELECT pg_advisory_xact_lock(hashtextextended('crossplane_composition_targets|' || $1, 0))`

const compositionTargetsActiveGenerationSQL = `SELECT active_generation_id FROM ingestion_scopes WHERE scope_id = $1`

const deleteAllCompositionTargetsForScopeSQL = `DELETE FROM crossplane_composition_targets WHERE scope_id = $1`

const deleteRemovedCompositionTargetsForScopeSQL = `
DELETE FROM crossplane_composition_targets
WHERE scope_id = $1
  AND NOT EXISTS (
      SELECT 1
      FROM unnest($2::text[], $3::text[]) AS keep(composite_group, composite_kind)
      WHERE keep.composite_group = crossplane_composition_targets.composite_group
        AND keep.composite_kind = crossplane_composition_targets.composite_kind
  )`

const upsertCompositionTargetsSQL = `
INSERT INTO crossplane_composition_targets
    (scope_id, generation_id, composite_group, composite_kind, confirmed_xrd_uid, updated_at)
SELECT $1, $2, target.composite_group, target.composite_kind, '', $5
FROM unnest($3::text[], $4::text[]) AS target(composite_group, composite_kind)
ON CONFLICT (composite_group, composite_kind, scope_id) DO UPDATE
SET generation_id = EXCLUDED.generation_id,
    updated_at = EXCLUDED.updated_at
RETURNING (xmax = 0)`

const updateConfirmedCompositionXRDSQL = `
UPDATE crossplane_composition_targets
SET confirmed_xrd_uid = $5,
    updated_at = $6
WHERE scope_id = $1
  AND generation_id = $2
  AND composite_group = $3
  AND composite_kind = $4`

var _ reducercrossplane.CompositionTargetStore = (*CrossplaneCompositionTargetStore)(nil)

// CrossplaneCompositionTargetStore persists per-scope CrossplaneComposition
// target keys and their confirmed XRD UIDs in crossplane_composition_targets.
// It implements crossplane.CompositionTargetStore.
type CrossplaneCompositionTargetStore struct {
	database db.ExecQueryer
	tx       db.Beginner
	Now      func() time.Time
}

// NewCrossplaneCompositionTargetStore builds a store over database.
// ReplaceScopeTargets requires database to also implement db.Beginner and
// fails closed when given a non-transactional adapter.
func NewCrossplaneCompositionTargetStore(database db.ExecQueryer) *CrossplaneCompositionTargetStore {
	s := &CrossplaneCompositionTargetStore{database: database}
	if beginner, ok := database.(db.Beginner); ok {
		s.tx = beginner
	}
	return s
}

func (s *CrossplaneCompositionTargetStore) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

// ReplaceScopeTargets atomically replaces one scope's CrossplaneComposition
// target keys inside a single advisory-locked, active-generation-fenced
// transaction. Surviving (composite_group, composite_kind) rows preserve their
// confirmed_xrd_uid while removed rows are deleted and newly inserted rows
// start with confirmed_xrd_uid = ”. Returns hasNewKey = true when at least
// one new (composite_group, composite_kind) row was inserted for the scope.
func (s *CrossplaneCompositionTargetStore) ReplaceScopeTargets(
	ctx context.Context,
	scopeID string,
	generationID string,
	targets []reducercrossplane.CompositionTargetKey,
) (bool, error) {
	if s == nil || s.database == nil {
		return false, errors.New("crossplane composition target store database is required")
	}
	if s.tx == nil {
		return false, errors.New("crossplane composition target store requires transactional database")
	}
	scopeID = strings.TrimSpace(scopeID)
	generationID = strings.TrimSpace(generationID)
	if scopeID == "" || generationID == "" {
		return false, errors.New("crossplane composition target replace requires scope and generation")
	}

	normalized := normalizeCompositionTargetKeys(targets)

	tx, err := s.tx.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("begin crossplane composition target replace: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, lockCompositionTargetsScopeSQL, scopeID); err != nil {
		return false, fmt.Errorf("lock crossplane composition targets scope: %w", err)
	}

	activeID, err := activeCompositionTargetGeneration(ctx, tx, scopeID)
	if err != nil {
		return false, err
	}
	if activeID != "" && activeID != generationID {
		return false, nil
	}

	if len(normalized) == 0 {
		if _, err := tx.ExecContext(ctx, deleteAllCompositionTargetsForScopeSQL, scopeID); err != nil {
			return false, fmt.Errorf("delete stale crossplane composition targets: %w", err)
		}
		if err := tx.Commit(); err != nil {
			return false, fmt.Errorf("commit crossplane composition target replace: %w", err)
		}
		return false, nil
	}

	groups := make([]string, len(normalized))
	kinds := make([]string, len(normalized))
	for i, target := range normalized {
		groups[i] = target.CompositeGroup
		kinds[i] = target.CompositeKind
	}

	if _, err := tx.ExecContext(ctx, deleteRemovedCompositionTargetsForScopeSQL, scopeID, array.Of(groups), array.Of(kinds)); err != nil {
		return false, fmt.Errorf("delete removed crossplane composition targets: %w", err)
	}

	hasNewKey, err := upsertCompositionTargets(ctx, tx, scopeID, generationID, groups, kinds, s.now())
	if err != nil {
		return false, err
	}

	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit crossplane composition target replace: %w", err)
	}
	return hasNewKey, nil
}

// UpdateConfirmedXRD updates confirmed_xrd_uid for one (scope, generation,
// composite_group, composite_kind) row. Generation fencing ensures a late
// update from a superseded generation never clobbers a newer generation's row.
func (s *CrossplaneCompositionTargetStore) UpdateConfirmedXRD(
	ctx context.Context,
	scopeID string,
	generationID string,
	key reducercrossplane.CompositionTargetKey,
	confirmedXRDUID string,
) error {
	if s == nil || s.database == nil {
		return errors.New("crossplane composition target store database is required")
	}
	scopeID = strings.TrimSpace(scopeID)
	generationID = strings.TrimSpace(generationID)
	group := strings.TrimSpace(key.CompositeGroup)
	kind := strings.TrimSpace(key.CompositeKind)
	if scopeID == "" || generationID == "" || group == "" || kind == "" {
		return errors.New("crossplane composition target confirmed xrd update requires scope, generation, group, and kind")
	}
	if _, err := s.database.ExecContext(
		ctx,
		updateConfirmedCompositionXRDSQL,
		scopeID,
		generationID,
		group,
		kind,
		strings.TrimSpace(confirmedXRDUID),
		s.now(),
	); err != nil {
		return fmt.Errorf("update crossplane composition target confirmed xrd: %w", err)
	}
	return nil
}

func activeCompositionTargetGeneration(ctx context.Context, q db.Queryer, scopeID string) (string, error) {
	rows, err := q.QueryContext(ctx, compositionTargetsActiveGenerationSQL, scopeID)
	if err != nil {
		return "", fmt.Errorf("read crossplane composition targets active generation: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return "", fmt.Errorf("iterate crossplane composition targets active generation: %w", err)
		}
		return "", nil
	}
	var active sql.NullString
	if err := rows.Scan(&active); err != nil {
		return "", fmt.Errorf("scan crossplane composition targets active generation: %w", err)
	}
	if err := rows.Err(); err != nil {
		return "", fmt.Errorf("iterate crossplane composition targets active generation: %w", err)
	}
	if !active.Valid {
		return "", nil
	}
	return strings.TrimSpace(active.String), nil
}

func upsertCompositionTargets(
	ctx context.Context,
	q db.Queryer,
	scopeID string,
	generationID string,
	groups []string,
	kinds []string,
	updatedAt time.Time,
) (bool, error) {
	rows, err := q.QueryContext(ctx, upsertCompositionTargetsSQL, scopeID, generationID, array.Of(groups), array.Of(kinds), updatedAt)
	if err != nil {
		return false, fmt.Errorf("upsert crossplane composition targets: %w", err)
	}
	defer func() { _ = rows.Close() }()
	hasNewKey := false
	for rows.Next() {
		var inserted bool
		if err := rows.Scan(&inserted); err != nil {
			return false, fmt.Errorf("scan crossplane composition target upsert result: %w", err)
		}
		if inserted {
			hasNewKey = true
		}
	}
	if err := rows.Err(); err != nil {
		return false, fmt.Errorf("iterate crossplane composition target upsert results: %w", err)
	}
	return hasNewKey, nil
}

func normalizeCompositionTargetKeys(targets []reducercrossplane.CompositionTargetKey) []reducercrossplane.CompositionTargetKey {
	if len(targets) == 0 {
		return nil
	}
	seen := make(map[reducercrossplane.CompositionTargetKey]struct{}, len(targets))
	out := make([]reducercrossplane.CompositionTargetKey, 0, len(targets))
	for _, target := range targets {
		group := strings.TrimSpace(target.CompositeGroup)
		kind := strings.TrimSpace(target.CompositeKind)
		if group == "" || kind == "" {
			continue
		}
		key := reducercrossplane.CompositionTargetKey{CompositeGroup: group, CompositeKind: kind}
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, key)
	}
	sort.Slice(out, func(a, b int) bool {
		if out[a].CompositeGroup != out[b].CompositeGroup {
			return out[a].CompositeGroup < out[b].CompositeGroup
		}
		return out[a].CompositeKind < out[b].CompositeKind
	})
	return out
}
