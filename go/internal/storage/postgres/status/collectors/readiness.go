// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collectors

import (
	"context"
	"fmt"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// DefaultDegradedWindow matches /status/collectors's
// defaultCoordinatorRecentFailureWindow (30 minutes) so aged historical
// failed_terminal rows do not permanently classify a recovered collector
// instance as degraded.
const DefaultDegradedWindow = 30 * time.Minute

// CollectorReadinessSummarySQL is the bounded read-only SQL statement executed
// by SummaryStore. Exported as a constant so live PostgreSQL EXPLAIN proofs
// measure the exact shipped statement text. $1 binds the rolling window cutoff
// timestamp (asOf - DefaultDegradedWindow).
const CollectorReadinessSummarySQL = `
WITH terminal_failed AS (
    SELECT DISTINCT t.collector_kind, t.collector_instance_id
    FROM workflow_work_items AS t
    WHERE t.status = 'failed_terminal'
      AND t.updated_at >= $1::timestamptz
      AND NOT EXISTS (
          SELECT 1
          FROM workflow_work_items AS s
          WHERE s.collector_kind = t.collector_kind
            AND s.collector_instance_id = t.collector_instance_id
            AND s.scope_id = t.scope_id
            AND s.status = 'completed'
            AND s.updated_at > t.updated_at
      )
)
SELECT
    COUNT(*) AS total,
    COUNT(*) FILTER (WHERE NOT ci.enabled OR ci.deactivated_at IS NOT NULL) AS disabled,
    COUNT(*) FILTER (WHERE ci.enabled AND ci.deactivated_at IS NULL AND tf.collector_instance_id IS NOT NULL) AS degraded,
    COUNT(*) FILTER (WHERE ci.enabled AND ci.deactivated_at IS NULL AND tf.collector_instance_id IS NULL AND ci.last_observed_at > '1970-01-01T00:00:00Z'::timestamptz) AS live,
    COUNT(*) FILTER (WHERE ci.enabled AND ci.deactivated_at IS NULL AND tf.collector_instance_id IS NULL AND ci.last_observed_at <= '1970-01-01T00:00:00Z'::timestamptz) AS zero_observations
FROM collector_instances AS ci
LEFT JOIN terminal_failed AS tf
  ON tf.collector_kind = ci.collector_kind
 AND tf.collector_instance_id = ci.instance_id`

// Summary holds aggregate collector fleet readiness counts without exposing
// per-instance identifiers.
type Summary struct {
	Total            int
	Live             int
	ZeroObservations int
	Degraded         int
	Disabled         int
}

// SummaryStore queries aggregate collector readiness counts over a read-only
// PostgreSQL db.Queryer.
type SummaryStore struct {
	reader db.Queryer
	now    func() time.Time
	window time.Duration
}

// NewSummaryStore builds a bounded collector readiness summary reader over
// reader. Returns nil when reader is nil.
func NewSummaryStore(reader db.Queryer) *SummaryStore {
	if reader == nil {
		return nil
	}
	return &SummaryStore{
		reader: reader,
		now:    time.Now,
		window: DefaultDegradedWindow,
	}
}

// SummarizeReadiness returns aggregate live, zero_observations, degraded, and
// disabled collector counts using the rolling failure window aligned with
// /status/collectors.
func (s *SummaryStore) SummarizeReadiness(ctx context.Context) (Summary, error) {
	if s == nil || s.reader == nil {
		return Summary{}, fmt.Errorf("collector readiness summary reader is required")
	}
	nowFn := s.now
	if nowFn == nil {
		nowFn = time.Now
	}
	window := s.window
	if window <= 0 {
		window = DefaultDegradedWindow
	}
	cutoff := nowFn().UTC().Add(-window)
	rows, err := s.reader.QueryContext(ctx, CollectorReadinessSummarySQL, cutoff)
	if err != nil {
		return Summary{}, fmt.Errorf("summarize collector readiness: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out Summary
	if rows.Next() {
		if err := rows.Scan(&out.Total, &out.Disabled, &out.Degraded, &out.Live, &out.ZeroObservations); err != nil {
			return Summary{}, fmt.Errorf("scan collector readiness summary: %w", err)
		}
	}
	if err := rows.Err(); err != nil {
		return Summary{}, fmt.Errorf("read collector readiness summary: %w", err)
	}
	return out, nil
}
