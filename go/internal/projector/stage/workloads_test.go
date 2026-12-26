// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package stage

import (
	"errors"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/projector/decode"
)

func TestWorkloadStageExtractsRepositoryIDs(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			FactID:   "repo-1",
			FactKind: "repository",
			Payload: map[string]any{
				"repo_id":       "repository:r_payments",
				"source_run_id": "run-42",
			},
		},
	}

	result, err := ProjectWorkloadStage(envelopes)
	if err != nil {
		t.Fatalf("ProjectWorkloadStage() error = %v", err)
	}
	if len(result.RepositoryIDs) != 1 {
		t.Fatalf("RepositoryIDs len = %d, want 1", len(result.RepositoryIDs))
	}
	if result.RepositoryIDs[0] != "repository:r_payments" {
		t.Errorf("RepositoryIDs[0] = %q", result.RepositoryIDs[0])
	}
	if result.SourceRunPairs["repository:r_payments"] != "run-42" {
		t.Errorf("SourceRunPairs missing run-42")
	}
}

func TestWorkloadStageDeduplicatesRepos(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{FactID: "r-1", FactKind: "repository", Payload: map[string]any{"repo_id": "repo:r1"}},
		{FactID: "r-2", FactKind: "repository", Payload: map[string]any{"repo_id": "repo:r1"}},
	}

	result, err := ProjectWorkloadStage(envelopes)
	if err != nil {
		t.Fatalf("ProjectWorkloadStage() error = %v", err)
	}
	if len(result.RepositoryIDs) != 1 {
		t.Errorf("RepositoryIDs len = %d, want 1 (deduped)", len(result.RepositoryIDs))
	}
}

func TestWorkloadStageCollectsReducerIntents(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			FactID:       "w-1",
			FactKind:     "file",
			ScopeID:      "scope-1",
			GenerationID: "gen-1",
			Payload: map[string]any{
				"reducer_domain": "cloud_asset_resolution",
				"entity_key":     "platform:aws:ecs",
			},
		},
	}

	result, err := ProjectWorkloadStage(envelopes)
	if err != nil {
		t.Fatalf("ProjectWorkloadStage() error = %v", err)
	}
	if len(result.Intents) != 1 {
		t.Fatalf("Intents len = %d, want 1", len(result.Intents))
	}
}

func TestWorkloadStageSkipsEmptyRepoID(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{FactID: "r-1", FactKind: "repository", Payload: map[string]any{"repo_id": ""}},
	}

	result, err := ProjectWorkloadStage(envelopes)
	if err != nil {
		t.Fatalf("ProjectWorkloadStage() error = %v", err)
	}
	if len(result.RepositoryIDs) != 0 {
		t.Errorf("RepositoryIDs len = %d, want 0", len(result.RepositoryIDs))
	}
}

func TestWorkloadStageReturnsWrappedErrorForMalformedRepositoryFact(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		envelope facts.Envelope
	}{
		{
			name:     "empty payload",
			envelope: facts.Envelope{FactID: "r-empty", FactKind: "repository", Payload: map[string]any{}},
		},
		{
			name:     "missing repo_id",
			envelope: facts.Envelope{FactID: "r-missing", FactKind: "repository", Payload: map[string]any{"graph_id": "repo:r1", "source_run_id": "run-1"}},
		},
		{
			name:     "wrong repo_id type",
			envelope: facts.Envelope{FactID: "r-type", FactKind: "repository", Payload: map[string]any{"repo_id": 123}},
		},
		{
			name: "unsupported schema major",
			envelope: facts.Envelope{
				FactID:        "r-major",
				FactKind:      "repository",
				SchemaVersion: "99.0.0",
				Payload:       map[string]any{"repo_id": "repo:r1"},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := ProjectWorkloadStage([]facts.Envelope{tc.envelope})
			if err == nil {
				t.Fatalf("ProjectWorkloadStage() error = nil, want wrapped *decode.Error")
			}
			var decodeErr *decode.Error
			if !errors.As(err, &decodeErr) {
				t.Fatalf("ProjectWorkloadStage() error = %v, want *decode.Error", err)
			}
		})
	}
}
