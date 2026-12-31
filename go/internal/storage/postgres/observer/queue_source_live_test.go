// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package observer

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason source-scoped queue observer depths and ages against live PostgreSQL; isolated schema from ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN; enrolled in the live-postgres-readiness runner
//eshu:readiness:env ESHU_POSTGRES_DSN ESHU_REDUCER_FAIRNESS_PROOF_DSN

import (
	"context"
	"testing"
	"time"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"
)

func TestQueueObserverStoreSourceQueriesRunOnPostgres(t *testing.T) {
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the source queue observer Postgres proof")
	}

	ctx := context.Background()
	db, _ := openReducerFairnessDBWithSchema(t, ctx, dsn)
	now := time.Date(2026, time.June, 28, 12, 30, 0, 0, time.UTC)

	seedProjectorSourceFairnessScope(t, ctx, db, "observer-git-scope", "observer-git-gen", "git", now)
	insertProjectorSourceFairnessWork(t, ctx, db, "observer-git-scope", "observer-git-gen", now)
	seedReducerFairnessScope(t, ctx, db, "observer-aws-scope", now)
	insertReducerFairnessWorkItem(t, ctx, db, reducerFairnessWorkItem{
		workItemID:     "observer-reducer-aws",
		scopeID:        "observer-aws-scope",
		generationID:   "gen-fair",
		domain:         "runtime_truth",
		conflictDomain: reducerqueue.ReducerConflictDomainScope,
		conflictKey:    "observer-reducer-aws",
		sourceSystem:   "aws",
		updatedAt:      now,
	})

	queueObserver := NewQueueObserverStore(SQLDB{DB: db})
	queueObserver.Now = func() time.Time { return now.Add(5 * time.Minute) }

	depths, err := queueObserver.SourceQueueDepths(ctx)
	if err != nil {
		t.Fatalf("SourceQueueDepths() error = %v", err)
	}
	if got, want := depths["projector"]["git"]["pending"], int64(1); got != want {
		t.Fatalf("projector git pending depth = %d, want %d", got, want)
	}
	if got, want := depths["reducer"]["aws"]["pending"], int64(1); got != want {
		t.Fatalf("reducer aws pending depth = %d, want %d", got, want)
	}

	ages, err := queueObserver.SourceQueueOldestAge(ctx)
	if err != nil {
		t.Fatalf("SourceQueueOldestAge() error = %v", err)
	}
	if got := ages["projector"]["git"]; got <= 0 {
		t.Fatalf("projector git oldest age = %f, want positive", got)
	}
	if got := ages["reducer"]["aws"]; got <= 0 {
		t.Fatalf("reducer aws oldest age = %f, want positive", got)
	}
}
