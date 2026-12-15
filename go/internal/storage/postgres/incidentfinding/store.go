// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incidentfinding

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	bridge "github.com/eshu-hq/eshu/go/internal/reducer/incidentfinding"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// Table is the side table migration 506 creates.
const Table = "incident_finding_keys"

// replaceDeleteSQL clears one scope generation's rows before the fresh set
// lands; the (scope_id, generation_id) index serves it.
const replaceDeleteSQL = `DELETE FROM incident_finding_keys WHERE scope_id = $1 AND generation_id = $2`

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

// ReplaceIncidentKeys swaps one scope generation's key rows in a single
// transaction when a transaction surface is available: delete the old set,
// insert the fresh one. An empty row set still deletes, so a generation
// whose incidents lost their finding keys retracts its stale rows.
func (s *Store) ReplaceIncidentKeys(ctx context.Context, scopeID, generationID string, rows []bridge.KeyRow) error {
	if s == nil || s.DB == nil {
		return fmt.Errorf("incident finding key store database is required")
	}
	if strings.TrimSpace(scopeID) == "" || strings.TrimSpace(generationID) == "" {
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
	}
	if _, err := exec.ExecContext(ctx, replaceDeleteSQL, scopeID, generationID); err != nil {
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

// IncidentsForFindingKeys returns the distinct incident evidence rows
// behind keys, ordered by incident uid for deterministic re-projection.
func (s *Store) IncidentsForFindingKeys(ctx context.Context, keys []string) ([]bridge.IncidentEvidence, error) {
	if s == nil || s.DB == nil {
		return nil, fmt.Errorf("incident finding key store database is required")
	}
	if len(keys) == 0 {
		return nil, nil
	}
	rows, err := s.DB.QueryContext(ctx, lookupSQL, keys)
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
