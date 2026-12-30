// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"testing"
	"time"

	projectorqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/projector"
	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/projector"
	"github.com/eshu-hq/eshu/go/internal/projector/failure"
	"github.com/eshu-hq/eshu/go/internal/projector/runtime"
)

func runProofProjectorCycle(t *testing.T, db *proofDomainDB, now time.Time) {
	t.Helper()
	runProofProjectorCycleWithInjector(t, db, now, nil)
}

func runProofProjectorCycleWithInjector(
	t *testing.T,
	db *proofDomainDB,
	now time.Time,
	retryInjector failure.RetryInjector,
) {
	t.Helper()
	runProofProjectorCycleWithWriters(
		t,
		db,
		now,
		retryInjector,
		&recordingCanonicalWriter{},
		&recordingContentWriter{},
	)
}

func runProofProjectorCycleWithWriters(
	t *testing.T,
	db *proofDomainDB,
	now time.Time,
	retryInjector failure.RetryInjector,
	canonicalWriter *recordingCanonicalWriter,
	contentWriter *recordingContentWriter,
) {
	t.Helper()

	if canonicalWriter == nil {
		canonicalWriter = &recordingCanonicalWriter{}
	}
	if contentWriter == nil {
		contentWriter = &recordingContentWriter{}
	}

	projectorQueue := projectorqueue.NewProjectorQueue(db, "projector-1", time.Minute)
	projectorQueue.RetryDelay = time.Second
	projectorQueue.Now = func() time.Time { return now }
	projectorService := projector.Service{
		PollInterval: time.Millisecond,
		WorkSource:   projectorQueue,
		FactStore:    NewFactStore(db),
		Runner: runtime.Runtime{
			CanonicalWriter: canonicalWriter,
			ContentWriter:   contentWriter,
			IntentWriter: func() reducerqueue.ReducerQueue {
				queue := reducerqueue.NewReducerQueue(db, "reducer-1", time.Minute)
				queue.Now = func() time.Time { return now }
				return queue
			}(),
			RetryInjector: retryInjector,
		},
		WorkSink:           projectorQueue,
		DeltaBaselineFence: projectorQueue,
		WriteMarker:        projectorQueue,
		Wait:               func(context.Context, time.Duration) error { return context.Canceled },
	}

	if err := projectorService.Run(context.Background()); err != nil {
		t.Fatalf("projector service Run() error = %v, want nil", err)
	}
}

func proofRepositoryFacts(
	scopeID string,
	generationID string,
	factID string,
	digest string,
	observedAt time.Time,
) []facts.Envelope {
	return []facts.Envelope{
		{
			FactID:        factID,
			ScopeID:       scopeID,
			GenerationID:  generationID,
			FactKind:      "repository",
			StableFactKey: "repository:" + factID,
			ObservedAt:    observedAt,
			Payload: map[string]any{
				"graph_id":   "repo-123",
				"graph_kind": "repository",
				"name":       "eshu",
				"digest":     digest,
				"repo_id":    "repo-123",
			},
			SourceRef: facts.Ref{
				SourceSystem: "git",
				FactKey:      factID,
			},
		},
	}
}
