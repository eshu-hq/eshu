// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import (
	"context"
	"fmt"
	"reflect"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	factsincident "github.com/eshu-hq/eshu/go/internal/facts/incident"
	pgpd "github.com/eshu-hq/eshu/go/internal/storage/postgres/pagerdutyentities"
)

type lockedRecordingWriter struct {
	mu     sync.Mutex
	writes []pgpd.GenerationWrite
}

func (w *lockedRecordingWriter) ReplaceScopeGeneration(_ context.Context, write pgpd.GenerationWrite) (pgpd.WriteResult, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.writes = append(w.writes, write)
	return pgpd.WriteResult{
		EntitiesUpserted:  int64(len(write.Entities)),
		IncidentsUpserted: int64(len(write.Incidents)),
		PruneStatus:       pgpd.PruneStatusApplied,
	}, nil
}

func proofIncidents(now time.Time, count int) []facts.Envelope {
	envs := make([]facts.Envelope, 0, count)
	for i := range count {
		envs = append(envs, facts.Envelope{
			FactID: fmt.Sprintf("f-inc-%d", i), FactKind: factsincident.IncidentRecordFactKind,
			SchemaVersion: "1.0.0", FencingToken: 7, ObservedAt: now,
			Payload: map[string]any{
				"provider":             "pagerduty",
				"provider_incident_id": fmt.Sprintf("PINC%d", i),
				"title":                fmt.Sprintf("Incident %d", i),
				"status":               "triggered",
				"service_id":           "PSVC1",
			},
		})
	}
	return envs
}

// normalizeWriteOrder sorts the incident rows of one write so two
// redeliveries compare equal even though merge order follows map iteration
// (the store normalizes row order before persisting).
func normalizeWriteOrder(write pgpd.GenerationWrite) pgpd.GenerationWrite {
	sort.Slice(write.Incidents, func(i, j int) bool {
		return write.Incidents[i].IncidentID < write.Incidents[j].IncidentID
	})
	sort.Slice(write.Entities, func(i, j int) bool {
		if write.Entities[i].EntityKind != write.Entities[j].EntityKind {
			return write.Entities[i].EntityKind < write.Entities[j].EntityKind
		}
		return write.Entities[i].EntityID < write.Entities[j].EntityID
	})
	return write
}

// TestProjectorRedeliveryProducesIdenticalWrites proves a duplicate intent
// delivery for the same generation rebuilds the identical generation write
// (modulo row order, which the store normalizes), so the fence-guarded
// upsert converges instead of drifting.
func TestProjectorRedeliveryProducesIdenticalWrites(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	writer := &recordingWriter{}
	projector := NewProjector(writer, nil)
	req := Request{
		ScopeID:           "pagerduty:acct:prod",
		GenerationID:      "gen-replay",
		ReconcileComplete: true,
		Envelopes:         proofIncidents(now, 5),
	}
	for range 2 {
		res, err := projector.Project(context.Background(), req)
		if err != nil {
			t.Fatalf("Project() error = %v", err)
		}
		if res.IncidentsBuilt != 5 || !res.Complete {
			t.Fatalf("result = %+v, want 5 built and complete", res)
		}
	}
	if len(writer.writes) != 2 {
		t.Fatalf("writes = %d, want 2", len(writer.writes))
	}
	first := normalizeWriteOrder(writer.writes[0])
	second := normalizeWriteOrder(writer.writes[1])
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("redelivered write differs:\nfirst=%+v\nsecond=%+v", first, second)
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
				ScopeID:           fmt.Sprintf("pagerduty:acct:shard-%d", w),
				GenerationID:      "gen-concurrent",
				ReconcileComplete: true,
				Envelopes:         proofIncidents(now, 4),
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
