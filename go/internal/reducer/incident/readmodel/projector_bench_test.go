// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import (
	"context"
	"testing"
	"time"

	pgpd "github.com/eshu-hq/eshu/go/internal/storage/postgres/pagerdutyentities"
)

type benchWriter struct{}

func (benchWriter) ReplaceScopeGeneration(_ context.Context, write pgpd.GenerationWrite) (pgpd.WriteResult, error) {
	return pgpd.WriteResult{
		EntitiesUpserted:  int64(len(write.Entities)),
		IncidentsUpserted: int64(len(write.Incidents)),
	}, nil
}

// BenchmarkProjectorProject measures the decode+build cost of one
// generation projection (writer is a no-op) as a regression guard for the
// reducer hot path. No latency claim is attached to it.
func BenchmarkProjectorProject(b *testing.B) {
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	projector := NewProjector(benchWriter{}, nil)
	req := Request{
		ScopeID:           "pagerduty:acct:prod",
		GenerationID:      "gen-bench",
		ReconcileComplete: true,
		Envelopes:         proofIncidents(now, 200),
	}
	ctx := context.Background()
	b.ReportAllocs()
	for b.Loop() {
		if _, err := projector.Project(ctx, req); err != nil {
			b.Fatalf("Project() error = %v", err)
		}
	}
}

// ProbeScope satisfies the Writer probe; these tests never call it.
func (benchWriter) ProbeScope(context.Context, string, string) (ScopeProbe, error) {
	return ScopeProbe{}, nil
}
