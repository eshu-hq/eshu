// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package crossrepo

import (
	"context"

	"github.com/eshu-hq/eshu/go/internal/reducer/sharedintent"
	"github.com/eshu-hq/eshu/go/internal/relationships"
)

// --- Test doubles ---

type fakeEvidenceFactLoader struct {
	facts []relationships.EvidenceFact
	err   error
	calls int
}

func (f *fakeEvidenceFactLoader) ListEvidenceFacts(_ context.Context, _ string) ([]relationships.EvidenceFact, error) {
	f.calls++
	return f.facts, f.err
}

type fakeAssertionLoader struct {
	assertions []relationships.Assertion
	err        error
}

func (f *fakeAssertionLoader) ListAssertions(_ context.Context, _ *relationships.RelationshipType) ([]relationships.Assertion, error) {
	return f.assertions, f.err
}

type fakeResolutionPersister struct {
	candidates           []relationships.Candidate
	resolved             []relationships.ResolvedRelationship
	activatedGenerations []string
}

func (f *fakeResolutionPersister) UpsertCandidates(_ context.Context, _ string, candidates []relationships.Candidate) error {
	f.candidates = append(f.candidates, candidates...)
	return nil
}

func (f *fakeResolutionPersister) UpsertResolved(
	_ context.Context,
	_ string,
	resolved []relationships.ResolvedRelationship,
) (ResolvedUpsertResult, error) {
	f.resolved = append(f.resolved, resolved...)
	repos := make([]string, 0)
	seen := map[string]struct{}{}
	for _, r := range resolved {
		for _, repoID := range []string{r.SourceRepoID, r.TargetRepoID} {
			if repoID == "" {
				continue
			}
			if _, ok := seen[repoID]; ok {
				continue
			}
			seen[repoID] = struct{}{}
			repos = append(repos, repoID)
		}
	}
	return ResolvedUpsertResult{Inserted: int64(len(resolved)), RepoIDs: repos}, nil
}

func (f *fakeResolutionPersister) ActivateResolutionGeneration(_ context.Context, generationID, _ string) error {
	f.activatedGenerations = append(f.activatedGenerations, generationID)
	return nil
}

type recordingRepoDependencyIntentWriter struct {
	rows [][]sharedintent.Row
	// sink receives the replace's candidates and resolved rows, which the
	// production writer persists inside its replace transaction (#12724).
	sink resolutionSink
}

// resolutionSink is the candidate and resolved write a test double performs
// for a replace: production persists both inside the claim-fenced replace
// transaction, so a double that models persistence routes them here.
type resolutionSink interface {
	UpsertCandidates(ctx context.Context, generationID string, candidates []relationships.Candidate) error
	UpsertResolved(ctx context.Context, generationID string, resolved []relationships.ResolvedRelationship) (ResolvedUpsertResult, error)
}

// persistReplaceResolution writes a replace's candidates and resolved rows to
// sink, as the production writer does inside its transaction. A nil sink
// persists nothing.
func persistReplaceResolution(ctx context.Context, sink resolutionSink, req RepoDependencyGenerationReplace) (ResolvedUpsertResult, error) {
	if sink == nil {
		return ResolvedUpsertResult{}, nil
	}
	if err := sink.UpsertCandidates(ctx, req.GenerationID, req.Candidates); err != nil {
		return ResolvedUpsertResult{}, err
	}
	return sink.UpsertResolved(ctx, req.GenerationID, req.Resolved)
}

func (r *recordingRepoDependencyIntentWriter) UpsertIntents(_ context.Context, rows []sharedintent.Row) error {
	r.rows = append(r.rows, append([]sharedintent.Row(nil), rows...))
	return nil
}

func intValue(v any) int {
	switch value := v.(type) {
	case int:
		return value
	case int64:
		return int(value)
	case float64:
		return int(value)
	default:
		return 0
	}
}

func floatValueForTest(v any) float64 {
	switch value := v.(type) {
	case float64:
		return value
	case float32:
		return float64(value)
	case int:
		return float64(value)
	case int64:
		return float64(value)
	default:
		return 0
	}
}

func mapSliceValueForTest(v any) []map[string]any {
	switch value := v.(type) {
	case []map[string]any:
		return value
	case []any:
		out := make([]map[string]any, 0, len(value))
		for _, item := range value {
			if mapped, ok := item.(map[string]any); ok {
				out = append(out, mapped)
			}
		}
		return out
	default:
		return nil
	}
}

func stringSliceValue(v any) []string {
	switch value := v.(type) {
	case []string:
		return value
	case []any:
		out := make([]string, 0, len(value))
		for _, item := range value {
			if str, ok := item.(string); ok {
				out = append(out, str)
			}
		}
		return out
	default:
		return nil
	}
}

// ReplaceRepoDependencyGenerationIntents persists the replace's candidates
// and resolved rows to the sink and forwards its rows to UpsertIntents; this
// double does not model same-generation pruning.
func (r *recordingRepoDependencyIntentWriter) ReplaceRepoDependencyGenerationIntents(
	ctx context.Context,
	req RepoDependencyGenerationReplace,
) (RepoDependencyGenerationReplaceResult, error) {
	resolved, err := persistReplaceResolution(ctx, r.sink, req)
	if err != nil {
		return RepoDependencyGenerationReplaceResult{}, err
	}
	result := RepoDependencyGenerationReplaceResult{Resolved: resolved}
	rows := append(append([]sharedintent.Row(nil), req.RetractRows...), req.Rows...)
	if len(rows) == 0 {
		return result, nil
	}
	return result, r.UpsertIntents(ctx, rows)
}
