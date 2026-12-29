// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incidentfinding

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	bridge "github.com/eshu-hq/eshu/go/internal/contract/incident/finding"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// Table is the side table migration 507 creates.
const Table = "incident_finding_keys"

// lockScopeSQL serializes per-scope replaces using a transaction-scoped
// FIPS-safe 64-bit advisory lock (never md5).
const lockScopeSQL = `SELECT pg_advisory_xact_lock(hashtextextended('incident_finding_keys|' || $1, 0))`

// activeGenerationSQL reads the scope's current active generation so a
// superseded generation never deletes or overwrites a newer generation's keys.
const activeGenerationSQL = `SELECT active_generation_id FROM ingestion_scopes WHERE scope_id = $1`

// replaceDeleteSQL clears one scope's current rows before the fresh set lands;
// incident_finding_keys_scope_generation_idx leads with scope_id and serves it.
const replaceDeleteSQL = `DELETE FROM incident_finding_keys WHERE scope_id = $1`

// insertSQL upserts one key row. The conflict target is the primary key, so
// a concurrent replay of the same generation converges instead of erroring.
const insertSQL = `
INSERT INTO incident_finding_keys
    (finding_key, incident_uid, scope_id, generation_id, title, alert_key, summary, created_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
ON CONFLICT (finding_key, incident_uid) DO UPDATE SET
    scope_id = EXCLUDED.scope_id, generation_id = EXCLUDED.generation_id,
    title = EXCLUDED.title, alert_key = EXCLUDED.alert_key,
    summary = EXCLUDED.summary, created_at = EXCLUDED.created_at`

// lookupSQL returns the distinct incidents behind a set of finding keys; the
// primary key's leading column serves the equality probe.
const lookupSQL = `
SELECT DISTINCT incident_uid, scope_id, generation_id, title, alert_key, summary, created_at
FROM incident_finding_keys
WHERE finding_key = ANY($1::text[])
ORDER BY incident_uid`

// Store persists incident_finding_keys. It implements
// bridge.KeyStore.
type Store struct {
	DB db.ExecQueryer
	Tx db.Beginner
}

// NewStore builds a Store over database. When database also opens
// transactions, replaces run atomically.
func NewStore(database db.ExecQueryer) *Store {
	s := &Store{DB: database}
	if beginner, ok := database.(db.Beginner); ok {
		s.Tx = beginner
	}
	return s
}

// ReplaceIncidentKeys swaps one scope's current key rows in a single
// transaction when a transaction surface is available: lock the scope, check
// ingestion_scopes.active_generation_id so a superseded generation never
// overwrites or deletes a newer one, delete the scope's old rows, and insert
// the fresh set. An empty row set still deletes, so a generation whose
// incidents lost their finding keys retracts its stale rows.
func (s *Store) ReplaceIncidentKeys(ctx context.Context, scopeID, generationID string, rows []bridge.KeyRow) error {
	if s == nil || s.DB == nil {
		return fmt.Errorf("incident finding key store database is required")
	}
	scopeID = strings.TrimSpace(scopeID)
	generationID = strings.TrimSpace(generationID)
	if scopeID == "" || generationID == "" {
		return fmt.Errorf("incident finding key replace requires scope and generation")
	}
	exec := db.ExecQueryer(s.DB)
	var tx db.Transaction
	if s.Tx != nil {
		var err error
		tx, err = s.Tx.Begin(ctx)
		if err != nil {
			return fmt.Errorf("begin incident finding key replace: %w", err)
		}
		defer func() { _ = tx.Rollback() }()
		exec = tx
		if _, err := tx.ExecContext(ctx, lockScopeSQL, scopeID); err != nil {
			return fmt.Errorf("lock incident finding keys scope: %w", err)
		}
	}
	activeID, err := activeGeneration(ctx, exec, scopeID)
	if err != nil {
		return err
	}
	if activeID != "" && activeID != generationID {
		return nil
	}
	if _, err := exec.ExecContext(ctx, replaceDeleteSQL, scopeID); err != nil {
		return fmt.Errorf("delete stale incident finding keys: %w", err)
	}
	for _, row := range rows {
		inc := row.Incident
		if _, err := exec.ExecContext(ctx, insertSQL,
			row.FindingKey, inc.IncidentUID, inc.ScopeID, inc.GenerationID,
			inc.Title, inc.AlertKey, inc.Summary, nullTime(inc.CreatedAt),
		); err != nil {
			return fmt.Errorf("insert incident finding key %q: %w", row.FindingKey, err)
		}
	}
	if tx != nil {
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("commit incident finding key replace: %w", err)
		}
	}
	return nil
}

func activeGeneration(ctx context.Context, q db.Queryer, scopeID string) (string, error) {
	rows, err := q.QueryContext(ctx, activeGenerationSQL, scopeID)
	if err != nil {
		return "", fmt.Errorf("read incident finding keys active generation: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return "", fmt.Errorf("iterate incident finding keys active generation: %w", err)
		}
		return "", nil
	}
	var active sql.NullString
	if err := rows.Scan(&active); err != nil {
		return "", fmt.Errorf("scan incident finding keys active generation: %w", err)
	}
	if err := rows.Err(); err != nil {
		return "", fmt.Errorf("iterate incident finding keys active generation: %w", err)
	}
	if !active.Valid {
		return "", nil
	}
	return strings.TrimSpace(active.String), nil
}

// IncidentsForFindingKeys returns the distinct incident evidence rows
// behind keys, ordered by incident uid for deterministic re-projection.
func (s *Store) IncidentsForFindingKeys(ctx context.Context, keys []string) ([]bridge.IncidentEvidence, error) {
	if s == nil || s.DB == nil {
		return nil, fmt.Errorf("incident finding key store database is required")
	}
	if len(keys) == 0 {
		return nil, nil
	}
	rows, err := s.DB.QueryContext(ctx, lookupSQL, array.Of(keys))
	if err != nil {
		return nil, fmt.Errorf("lookup incidents by finding key: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []bridge.IncidentEvidence
	for rows.Next() {
		var inc bridge.IncidentEvidence
		var created sql.NullTime
		if err := rows.Scan(&inc.IncidentUID, &inc.ScopeID, &inc.GenerationID, &inc.Title, &inc.AlertKey, &inc.Summary, &created); err != nil {
			return nil, fmt.Errorf("scan incident finding key row: %w", err)
		}
		if created.Valid {
			inc.CreatedAt = created.Time
		}
		out = append(out, inc)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read incident finding key rows: %w", err)
	}
	return out, nil
}

// nullTime maps the zero time to SQL NULL so an incident without a created
// time round-trips as unset instead of year 1.
func nullTime(t time.Time) sql.NullTime {
	if t.IsZero() {
		return sql.NullTime{}
	}
	return sql.NullTime{Time: t, Valid: true}
}
