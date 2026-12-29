// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pagerdutyentities

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fenced"
)

const upsertBatchSize = 500

// ErrTransactionRequired reports a Store built over a non-transactional DB handle.
var ErrTransactionRequired = errors.New("pagerduty entities store requires a transactional database")

// Store persists PagerDuty entities and incidents into Postgres.
type Store struct {
	DB db.ExecQueryer
}

// NewStore builds a Store over database.
func NewStore(database db.ExecQueryer) *Store {
	return &Store{DB: database}
}

// ProbeScope answers the #12436 zero-refresh probe for one scope
// generation in a single read: whether the scope owns any pagerduty_entities_current or incidents_current row, and
// whether generationID is superseded by a different active generation. The
// reducer calls it while it holds the scope's conflict lease: only that
// lease writes these rows, so no row can appear before the handler finishes
// (a scope-retirement cascade can only remove rows, which leaves nothing to
// prune). It reads outside a transaction and takes no lock.
func (s *Store) ProbeScope(ctx context.Context, scopeID, generationID string) (ScopeProbe, error) {
	if s == nil || s.DB == nil {
		return ScopeProbe{}, fmt.Errorf("pagerduty entities store database is required")
	}
	scopeID = strings.TrimSpace(scopeID)
	generationID = strings.TrimSpace(generationID)
	if scopeID == "" || generationID == "" {
		return ScopeProbe{}, fmt.Errorf("pagerduty entities scope probe requires scope_id and generation_id")
	}
	rows, err := s.DB.QueryContext(db.WithQuerySummary(ctx, "pagerduty_entities.scope_probe"), scopeProbeSQL, scopeID)
	if err != nil {
		return ScopeProbe{}, fmt.Errorf("probe pagerduty entities rows for scope %s: %w", scopeID, err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return ScopeProbe{}, fmt.Errorf("iterate pagerduty entities scope probe: %w", err)
		}
		return ScopeProbe{}, fmt.Errorf("pagerduty entities scope probe returned no row")
	}
	var (
		exists bool
		active sql.NullString
	)
	if err := rows.Scan(&exists, &active); err != nil {
		return ScopeProbe{}, fmt.Errorf("scan pagerduty entities scope probe: %w", err)
	}
	if err := rows.Err(); err != nil {
		return ScopeProbe{}, fmt.Errorf("iterate pagerduty entities scope probe: %w", err)
	}
	probe := ScopeProbe{HasRows: exists}
	if active.Valid {
		probe.ActiveGenerationID = strings.TrimSpace(active.String)
	}
	probe.Superseded = probe.ActiveGenerationID != "" && probe.ActiveGenerationID != generationID
	return probe, nil
}

// ReplaceScopeGeneration applies one scope generation atomically across
// pagerduty_entities_current and incidents_current under one per-scope lock.
func (s *Store) ReplaceScopeGeneration(ctx context.Context, write GenerationWrite) (WriteResult, error) {
	if s == nil || s.DB == nil {
		return WriteResult{}, fmt.Errorf("pagerduty entities store database is required")
	}
	write.ScopeID = strings.TrimSpace(write.ScopeID)
	write.GenerationID = strings.TrimSpace(write.GenerationID)
	if write.ScopeID == "" || write.GenerationID == "" {
		return WriteResult{}, fmt.Errorf("pagerduty entities write requires scope_id and generation_id")
	}
	entities, err := normalizeEntities(write.Entities, write.GenerationID)
	if err != nil {
		return WriteResult{}, err
	}
	incidents, err := normalizeIncidents(write.Incidents, write.GenerationID)
	if err != nil {
		return WriteResult{}, err
	}
	if err := validateDeletions(write.EntityDeletions, write.IncidentDeletions); err != nil {
		return WriteResult{}, err
	}
	beginner, ok := s.DB.(db.Beginner)
	if !ok {
		return WriteResult{}, ErrTransactionRequired
	}

	txCtx := db.WithQuerySummary(ctx, "pagerduty_entities.replace_scope_generation")
	tx, err := beginner.Begin(txCtx)
	if err != nil {
		return WriteResult{}, fmt.Errorf("begin pagerduty_entities_current transaction: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	if _, err := tx.ExecContext(txCtx, lockScopeSQL, write.ScopeID); err != nil {
		return WriteResult{}, fmt.Errorf("lock pagerduty_entities_current scope: %w", err)
	}
	activeID, err := activeGeneration(txCtx, tx, write.ScopeID)
	if err != nil {
		return WriteResult{}, err
	}
	if activeID != "" && activeID != write.GenerationID {
		return WriteResult{
			Superseded:            true,
			PruneStatus:           PruneStatusSuperseded,
			EntitiesStaleSkipped:  int64(len(entities)),
			IncidentsStaleSkipped: int64(len(incidents)),
		}, nil
	}

	result := WriteResult{PruneStatus: PruneStatusNotComplete}
	for start := 0; start < len(entities); start += upsertBatchSize {
		end := min(start+upsertBatchSize, len(entities))
		affected, err := execUpsertEntitiesBatch(txCtx, tx, write, entities[start:end])
		if err != nil {
			return WriteResult{}, err
		}
		result.EntitiesUpserted += affected
	}
	result.EntitiesStaleSkipped = int64(len(entities)) - result.EntitiesUpserted

	for start := 0; start < len(incidents); start += upsertBatchSize {
		end := min(start+upsertBatchSize, len(incidents))
		affected, err := execUpsertIncidentsBatch(txCtx, tx, write, incidents[start:end])
		if err != nil {
			return WriteResult{}, err
		}
		result.IncidentsUpserted += affected
	}
	result.IncidentsStaleSkipped = int64(len(incidents)) - result.IncidentsUpserted

	if len(write.EntityDeletions) > 0 {
		deleted, err := execEntityDeletions(txCtx, tx, write.ScopeID, write.GenerationID, write.EntityDeletions)
		if err != nil {
			return WriteResult{}, err
		}
		result.EntitiesDeleted = deleted
	}
	if len(write.IncidentDeletions) > 0 {
		deleted, err := execIncidentDeletions(txCtx, tx, write.ScopeID, write.GenerationID, write.IncidentDeletions)
		if err != nil {
			return WriteResult{}, err
		}
		result.IncidentsDeleted = deleted
	}

	if write.Complete {
		ePruned, iPruned, status, source, err := execPrune(txCtx, tx, write, entities, incidents, activeID == write.GenerationID)
		if err != nil {
			return WriteResult{}, err
		}
		result.EntitiesPruned = ePruned
		result.IncidentsPruned = iPruned
		result.PruneStatus = status
		result.PruneFenceSource = source
	}

	if err := tx.Commit(); err != nil {
		return WriteResult{}, fmt.Errorf("commit pagerduty_entities_current transaction: %w", err)
	}
	committed = true
	return result, nil
}

type entityKey struct {
	kind string
	id   string
}

type incidentKey struct {
	provider string
	id       string
}

func normalizeEntities(entities []Entity, generationID string) ([]Entity, error) {
	if len(entities) == 0 {
		return nil, nil
	}
	byKey := make(map[entityKey]Entity, len(entities))
	for _, e := range entities {
		e.EntityKind = strings.TrimSpace(e.EntityKind)
		e.EntityID = strings.TrimSpace(e.EntityID)
		if e.EntityKind == "" || e.EntityID == "" {
			return nil, fmt.Errorf("pagerduty entity requires entity_kind and entity_id")
		}
		if e.Provider == "" {
			e.Provider = "pagerduty"
		}
		if e.ObservedAt.IsZero() {
			return nil, fmt.Errorf("pagerduty entity %s/%s requires observed_at", e.EntityKind, e.EntityID)
		}
		k := entityKey{kind: e.EntityKind, id: e.EntityID}
		e.GenerationID = rowFence(e.GenerationID, e.FencingToken, e.ObservedAt, generationID).GenerationID
		if existing, ok := byKey[k]; ok && !fenceWinsOrEqual(
			rowFence(e.GenerationID, e.FencingToken, e.ObservedAt, generationID),
			rowFence(existing.GenerationID, existing.FencingToken, existing.ObservedAt, generationID)) {
			continue
		}
		byKey[k] = e
	}
	keys := make([]entityKey, 0, len(byKey))
	for k := range byKey {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].kind != keys[j].kind {
			return keys[i].kind < keys[j].kind
		}
		return keys[i].id < keys[j].id
	})
	ordered := make([]Entity, 0, len(keys))
	for _, k := range keys {
		ordered = append(ordered, byKey[k])
	}
	return ordered, nil
}

func normalizeIncidents(incidents []Incident, generationID string) ([]Incident, error) {
	if len(incidents) == 0 {
		return nil, nil
	}
	byKey := make(map[incidentKey]Incident, len(incidents))
	for _, inc := range incidents {
		inc.Provider = strings.TrimSpace(inc.Provider)
		inc.IncidentID = strings.TrimSpace(inc.IncidentID)
		if inc.Provider == "" || inc.IncidentID == "" {
			return nil, fmt.Errorf("incident requires provider and incident_id")
		}
		if inc.ObservedAt.IsZero() {
			return nil, fmt.Errorf("incident %s/%s requires observed_at", inc.Provider, inc.IncidentID)
		}
		k := incidentKey{provider: inc.Provider, id: inc.IncidentID}
		inc.GenerationID = rowFence(inc.GenerationID, inc.FencingToken, inc.ObservedAt, generationID).GenerationID
		if existing, ok := byKey[k]; ok && !fenceWinsOrEqual(
			rowFence(inc.GenerationID, inc.FencingToken, inc.ObservedAt, generationID),
			rowFence(existing.GenerationID, existing.FencingToken, existing.ObservedAt, generationID)) {
			continue
		}
		byKey[k] = inc
	}
	keys := make([]incidentKey, 0, len(byKey))
	for k := range byKey {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].provider != keys[j].provider {
			return keys[i].provider < keys[j].provider
		}
		return keys[i].id < keys[j].id
	})
	ordered := make([]Incident, 0, len(keys))
	for _, k := range keys {
		ordered = append(ordered, byKey[k])
	}
	return ordered, nil
}

// rowFence builds the generation-aware fence for one candidate row. An
// empty generationID resolves to the write's generation, so a row binds
// its own fact's generation when the caller stamps one.
func rowFence(generationID string, token int64, observedAt time.Time, writeGenerationID string) fenced.Fence {
	return fenced.Fence{
		GenerationID: strings.TrimSpace(generationID),
		Token:        token,
		ObservedAt:   observedAt,
	}.OrGeneration(writeGenerationID)
}

// fenceWinsOrEqual reports whether incoming outranks or equals existing
// under the generation-aware fence, so an identical replay replaces the
// prior candidate and converges.
func fenceWinsOrEqual(incoming, existing fenced.Fence) bool {
	return !existing.After(incoming)
}

func validateDeletions(entityDels []EntityDeletion, incidentDels []IncidentDeletion) error {
	for _, d := range entityDels {
		if strings.TrimSpace(d.EntityKind) == "" || strings.TrimSpace(d.EntityID) == "" {
			return fmt.Errorf("pagerduty entity deletion requires entity_kind and entity_id")
		}
		if d.ObservedAt.IsZero() {
			return fmt.Errorf("pagerduty entity deletion %s/%s requires observed_at", d.EntityKind, d.EntityID)
		}
	}
	for _, d := range incidentDels {
		if strings.TrimSpace(d.Provider) == "" || strings.TrimSpace(d.IncidentID) == "" {
			return fmt.Errorf("incident deletion requires provider and incident_id")
		}
		if d.ObservedAt.IsZero() {
			return fmt.Errorf("incident deletion %s/%s requires observed_at", d.Provider, d.IncidentID)
		}
	}
	return nil
}
