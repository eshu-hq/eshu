// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package observer

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason claimed-expired reducer reclaim-backlog metric against live PostgreSQL; isolated schema from ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN; enrolled in the live-postgres-readiness runner
//eshu:readiness:env ESHU_POSTGRES_DSN ESHU_REDUCER_FAIRNESS_PROOF_DSN

import (
	"context"
	"testing"
	"time"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

// TestReducerClaimedExpiredCountsLive proves the metric query against a
// live Postgres: two expired holds count with the oldest lease's exact age,
// while a live lease and a pending row stay invisible. The query text the
// hermetic pin above checks is the query that runs here.
func TestReducerClaimedExpiredCountsLive(t *testing.T) {
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the claimed-expired metric proof")
	}

	ctx := context.Background()
	db := openReducerFairnessDB(t, ctx, dsn)

	now := time.Date(2026, time.November, 18, 10, 0, 0, 0, time.UTC)
	seedReducerFairnessScope(t, ctx, db, "scope-claimed-expired", now)

	insertExpired := func(id string, claimUntil time.Time) {
		t.Helper()
		insertReducerFairnessWorkItem(t, ctx, db, reducerFairnessWorkItem{
			workItemID:     id,
			scopeID:        "scope-claimed-expired",
			generationID:   "gen-fair",
			domain:         string(reducercontract.DomainSupplyChainImpact),
			conflictDomain: reducerqueue.ReducerConflictDomainScope,
			conflictKey:    id + "-key",
			updatedAt:      now,
		})
		if _, err := db.ExecContext(ctx, `
UPDATE fact_work_items
SET status = 'claimed', lease_owner = 'metric-proof', claim_until = $2
WHERE work_item_id = $1`, id, claimUntil); err != nil {
			t.Fatalf("mark %q claimed: %v", id, err)
		}
	}

	claimAt := now.Add(2 * time.Hour)
	// Two expired holds: oldest age must be claimAt minus the older lease.
	insertExpired("metric-old", now.Add(30*time.Minute))
	insertExpired("metric-new", now.Add(90*time.Minute))
	// A live lease and a pending row: invisible to the metric.
	insertExpired("metric-live", now.Add(3*time.Hour))
	insertReducerFairnessWorkItem(t, ctx, db, reducerFairnessWorkItem{
		workItemID:     "metric-pending",
		scopeID:        "scope-claimed-expired",
		generationID:   "gen-fair",
		domain:         string(reducercontract.DomainSupplyChainImpact),
		conflictDomain: reducerqueue.ReducerConflictDomainScope,
		conflictKey:    "metric-pending-key",
		updatedAt:      now,
	})

	queueObserver := NewQueueObserverStore(SQLDB{DB: db})
	queueObserver.Now = func() time.Time { return claimAt }
	count, age, err := queueObserver.ReducerClaimedExpiredCounts(ctx)
	if err != nil {
		t.Fatalf("ReducerClaimedExpiredCounts() error = %v", err)
	}
	if count != 2 {
		t.Fatalf("ReducerClaimedExpiredCounts() count = %d, want 2 (live lease and pending row must stay invisible)", count)
	}
	// claimAt (now+2h) minus the older lease (now+30m) = 90 minutes.
	if want := 90 * 60.0; age != want {
		t.Fatalf("ReducerClaimedExpiredCounts() age = %v, want %v", age, want)
	}
}
