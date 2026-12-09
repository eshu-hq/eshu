// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"context"
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// CollectorReadinessSummaryStore reads aggregate collector fleet readiness
// counts without returning per-instance identifiers or scanning fact_records.
type CollectorReadinessSummaryStore interface {
	SummarizeCollectorReadiness(context.Context) (PostureCollectorReadiness, error)
}

const collectorReadinessSummarySQL = `
WITH terminal_failed AS (
    SELECT DISTINCT collector_kind, collector_instance_id
    FROM workflow_work_items
    WHERE status = 'failed_terminal'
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

// CollectorReadinessSummarySQL returns the exact read-only SQL statement
// executed by PostgresCollectorReadinessSummaryStore so live plan proofs
// measure the shipped query text rather than a hand-copied twin.
func CollectorReadinessSummarySQL() string {
	return collectorReadinessSummarySQL
}

// PostgresCollectorReadinessSummaryStore queries aggregate collector readiness
// counts over a read-only Postgres db.Queryer.
type PostgresCollectorReadinessSummaryStore struct {
	reader db.Queryer
}

// NewPostgresCollectorReadinessSummaryStoreWithReadStore builds a bounded
// collector readiness summary reader over reader. Returns nil when reader is nil.
func NewPostgresCollectorReadinessSummaryStoreWithReadStore(reader db.Queryer) CollectorReadinessSummaryStore {
	if reader == nil {
		return nil
	}
	return PostgresCollectorReadinessSummaryStore{reader: reader}
}

// SummarizeCollectorReadiness returns aggregate live, zero_observations,
// degraded, and disabled collector counts.
func (s PostgresCollectorReadinessSummaryStore) SummarizeCollectorReadiness(
	ctx context.Context,
) (PostureCollectorReadiness, error) {
	if s.reader == nil {
		return PostureCollectorReadiness{}, fmt.Errorf("collector readiness summary reader is required")
	}
	rows, err := s.reader.QueryContext(ctx, collectorReadinessSummarySQL)
	if err != nil {
		return PostureCollectorReadiness{}, fmt.Errorf("summarize collector readiness: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := PostureCollectorReadiness{Available: true}
	if rows.Next() {
		if err := rows.Scan(&out.Total, &out.Disabled, &out.Degraded, &out.Live, &out.ZeroObservations); err != nil {
			return PostureCollectorReadiness{}, fmt.Errorf("scan collector readiness summary: %w", err)
		}
	}
	if err := rows.Err(); err != nil {
		return PostureCollectorReadiness{}, fmt.Errorf("read collector readiness summary: %w", err)
	}
	return out, nil
}
