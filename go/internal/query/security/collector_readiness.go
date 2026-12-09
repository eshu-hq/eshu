// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"context"
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	pgcollectors "github.com/eshu-hq/eshu/go/internal/storage/postgres/status/collectors"
)

// CollectorReadinessSummaryStore reads aggregate collector fleet readiness
// counts without returning per-instance identifiers or scanning fact_records.
type CollectorReadinessSummaryStore interface {
	SummarizeCollectorReadiness(context.Context) (PostureCollectorReadiness, error)
}

// PostgresCollectorReadinessSummaryStore adapts storage/postgres/status/collectors
// SummaryStore onto the query security CollectorReadinessSummaryStore port.
type PostgresCollectorReadinessSummaryStore struct {
	store *pgcollectors.SummaryStore
}

// NewPostgresCollectorReadinessSummaryStoreWithReadStore builds a bounded
// collector readiness summary reader over reader. Returns nil when reader is nil.
func NewPostgresCollectorReadinessSummaryStoreWithReadStore(reader db.Queryer) CollectorReadinessSummaryStore {
	store := pgcollectors.NewSummaryStore(reader)
	if store == nil {
		return nil
	}
	return PostgresCollectorReadinessSummaryStore{store: store}
}

// SummarizeCollectorReadiness returns aggregate live, zero_observations,
// degraded, and disabled collector counts.
func (s PostgresCollectorReadinessSummaryStore) SummarizeCollectorReadiness(
	ctx context.Context,
) (PostureCollectorReadiness, error) {
	if s.store == nil {
		return PostureCollectorReadiness{}, fmt.Errorf("collector readiness summary reader is required")
	}
	summary, err := s.store.SummarizeReadiness(ctx)
	if err != nil {
		return PostureCollectorReadiness{}, fmt.Errorf("summarize collector readiness: %w", err)
	}
	return PostureCollectorReadiness{
		Total:            summary.Total,
		Live:             summary.Live,
		ZeroObservations: summary.ZeroObservations,
		Degraded:         summary.Degraded,
		Disabled:         summary.Disabled,
		Available:        true,
	}, nil
}
