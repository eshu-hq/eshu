// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package assets

import (
	"context"
	"fmt"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	pgobs "github.com/eshu-hq/eshu/go/internal/storage/postgres/observabilityassets"
)

type lockedRecordingWriter struct {
	mu     sync.Mutex
	writes []pgobs.GenerationWrite
}

func (w *lockedRecordingWriter) ReplaceScopeGeneration(_ context.Context, write pgobs.GenerationWrite) (pgobs.WriteResult, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.writes = append(w.writes, write)
	return pgobs.WriteResult{Upserted: int64(len(write.Assets))}, nil
}

func proofDashboards(now time.Time, count int) []facts.Envelope {
	envs := make([]facts.Envelope, 0, count)
	for i := range count {
		envs = append(envs, facts.Envelope{
			FactID: fmt.Sprintf("f-dash-%d", i), FactKind: facts.ObservabilityObservedDashboardFactKind,
			SchemaVersion: "1.0.0", FencingToken: 9, ObservedAt: now,
			Payload: map[string]any{
				"source_instance_id":  "graf-1",
				"provider_object_uid": fmt.Sprintf("dash-%d", i),
				"title":               fmt.Sprintf("Dashboard %d", i),
			},
		})
	}
	return envs
}

// TestProjectorRedeliveryProducesIdenticalWrites proves a duplicate intent
// delivery for the same generation rebuilds the identical generation write,
// so the store's fence-guarded upsert converges instead of drifting.
func TestProjectorRedeliveryProducesIdenticalWrites(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	writer := &recordingWriter{}
	projector := NewProjector(writer, nil)
	req := Request{
		ScopeID:           "obs:grafana:prod",
		GenerationID:      "gen-replay",
		ReconcileComplete: true,
		Envelopes:         proofDashboards(now, 5),
	}
	for range 2 {
		res, err := projector.Project(context.Background(), req)
		if err != nil {
			t.Fatalf("Project() error = %v", err)
		}
		if res.Built != 5 || !res.Complete {
			t.Fatalf("result = %+v, want 5 built and complete", res)
		}
	}
	if len(writer.writes) != 2 {
		t.Fatalf("writes = %d, want 2", len(writer.writes))
	}
	if !reflect.DeepEqual(writer.writes[0], writer.writes[1]) {
		t.Fatalf("redelivered write differs:\nfirst=%+v\nsecond=%+v", writer.writes[0], writer.writes[1])
	}
}

// TestProjectorEmptyGenerationEmitsCompleteZeroRowWrite pins the #12436
// boundary: when the reducer runs a zero-refresh intent for an empty
// complete generation, the projector emits a complete zero-row write so the
// store prunes every prior row. The projector enqueues that intent for an
// eligible non-first generation with no lane facts. The reducer calls
// Project when ProbeScope reports the generation still active and either
// finds prior rows or the intent is a retry (AttemptCount > 1), and it runs
// the graph retract only after this fenced write is not Superseded.
func TestProjectorEmptyGenerationEmitsCompleteZeroRowWrite(t *testing.T) {
	t.Parallel()

	writer := &recordingWriter{}
	projector := NewProjector(writer, nil)

	res, err := projector.Project(context.Background(), Request{
		ScopeID:           "obs:grafana:prod",
		GenerationID:      "gen-empty",
		ReconcileComplete: true,
		Envelopes:         nil,
	})
	if err != nil {
		t.Fatalf("Project() error = %v", err)
	}
	if !res.Complete || res.Built != 0 {
		t.Fatalf("result = %+v, want complete with 0 built", res)
	}
	if len(writer.writes) != 1 {
		t.Fatalf("writes = %d, want 1", len(writer.writes))
	}
	write := writer.writes[0]
	if !write.Complete || len(write.Assets) != 0 || len(write.Deletions) != 0 || write.HasFencingToken {
		t.Fatalf("write = %+v, want complete zero-row write with no fence token", write)
	}
}

// TestProjectorConcurrentProjectsAreRaceFree proves one shared projector can
// serve concurrent intents (the reducer runs handlers in parallel) without
// shared-state races; run under -race by the race gate.
func TestProjectorConcurrentProjectsAreRaceFree(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	writer := &lockedRecordingWriter{}
	projector := NewProjector(writer, nil)

	const workers = 8
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for w := range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := projector.Project(context.Background(), Request{
				ScopeID:           fmt.Sprintf("obs:grafana:shard-%d", w),
				GenerationID:      "gen-concurrent",
				ReconcileComplete: true,
				Envelopes:         proofDashboards(now, 4),
			})
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent Project() error = %v", err)
		}
	}
	if len(writer.writes) != workers {
		t.Fatalf("writes = %d, want %d", len(writer.writes), workers)
	}
}

// ProbeScope satisfies the Writer probe; these tests never call it.
func (*lockedRecordingWriter) ProbeScope(context.Context, string, string) (ScopeProbe, error) {
	return ScopeProbe{}, nil
}
