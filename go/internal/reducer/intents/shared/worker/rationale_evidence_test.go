// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package worker

import (
	"context"
	"reflect"
	"testing"
	"time"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/readiness"
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/model"
)

// readinessLookupFixed returns a gpphase.ReadinessLookup that always answers
// (ready, ok) regardless of the key and phase.
func readinessLookupFixed(ready, ok bool) readiness.ReadinessLookup {
	return func(readiness.PhaseKey, readiness.Phase) (bool, bool) {
		return ready, ok
	}
}

type rationaleEvidenceCapturingWriter struct {
	retractSources []string
	writeSources   []string
}

func (w *rationaleEvidenceCapturingWriter) RetractEdges(
	_ context.Context,
	domain string,
	_ []model.Row,
	evidenceSource string,
) error {
	if domain == reducercontract.DomainRationaleEdges {
		w.retractSources = append(w.retractSources, evidenceSource)
	}
	return nil
}

func (w *rationaleEvidenceCapturingWriter) WriteEdges(
	_ context.Context,
	domain string,
	_ []model.Row,
	evidenceSource string,
) (model.WriteReport, error) {
	if domain == reducercontract.DomainRationaleEdges {
		w.writeSources = append(w.writeSources, evidenceSource)
	}
	return model.WriteReport{}, nil
}

func TestSharedProjectionRunnerPassesRationaleEvidenceSourceToRetractAndWrite(t *testing.T) {
	t.Parallel()

	reader := &fakeSharedIntentReader{intents: []model.Row{{
		IntentID:         "rationale-intent-1",
		ProjectionDomain: reducercontract.DomainRationaleEdges,
		PartitionKey:     "rationale:edge:1",
		ScopeID:          "scope-a",
		AcceptanceUnitID: "repo-a",
		RepositoryID:     "repo-a",
		SourceRunID:      "run-1",
		GenerationID:     "gen-1",
		Payload: map[string]any{
			"action":           "upsert",
			"repo_id":          "repo-a",
			"rationale_uid":    "rationale:uid:WHY:abc",
			"target_entity_id": "content-entity:target",
			"comment_kind":     "WHY",
			"excerpt_hash":     "abc",
		},
		CreatedAt: time.Date(2026, 8, 15, 12, 0, 0, 0, time.UTC),
	}}}
	edges := &rationaleEvidenceCapturingWriter{}
	runner := Runner{
		IntentReader:    reader,
		LeaseManager:    &fakeLeaseManager{granted: true},
		EdgeWriter:      edges,
		AcceptedGen:     acceptedGenerationFixed("gen-1", true),
		ReadinessLookup: readinessLookupFixed(true, true),
		Config: RunnerConfig{
			PartitionCount: 1,
			LeaseOwner:     "test-runner",
		},
	}

	result := runner.runOneCycle(context.Background())
	if got, want := result.ProcessedIntents, 1; got != want {
		t.Fatalf("ProcessedIntents = %d, want %d", got, want)
	}
	wantSources := []string{reducercontract.RationaleEvidenceSource}
	if !reflect.DeepEqual(edges.retractSources, wantSources) {
		t.Fatalf("retract evidence sources = %#v, want %#v", edges.retractSources, wantSources)
	}
	if !reflect.DeepEqual(edges.writeSources, wantSources) {
		t.Fatalf("write evidence sources = %#v, want %#v", edges.writeSources, wantSources)
	}
}
