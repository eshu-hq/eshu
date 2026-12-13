// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package crossrepo

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/relationships"
)

// claimReplacingWriter is a replacingWriter whose persister also supports the
// claim-fenced activation the production claimed path calls.
type claimReplacingWriter struct {
	replacingWriter
}

func (w *claimReplacingWriter) ActivateResolutionGenerationForClaim(
	ctx context.Context, generationID, scopeID, _ string, _ time.Time,
) error {
	return w.ActivateResolutionGeneration(ctx, generationID, scopeID)
}

func replaceClaimEvidence() *fakeEvidenceFactLoader {
	return &fakeEvidenceFactLoader{facts: []relationships.EvidenceFact{{
		EvidenceKind: relationships.EvidenceKindTerraformConfigPath, RelationshipType: relationships.RelDeploysFrom,
		SourceRepoID: "repo-a", TargetRepoID: "repo-b", Confidence: 0.95,
	}}}
}

func activationFencedCount(t *testing.T, instruments func() metricdata.ResourceMetrics) int64 {
	t.Helper()
	var total int64
	for _, scope := range instruments().ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "eshu_dp_cross_repo_activation_fenced_total" {
				continue
			}
			sum, _ := m.Data.(metricdata.Sum[int64])
			for _, dp := range sum.DataPoints {
				total += dp.Value
			}
		}
	}
	return total
}

// The claimed resolution fences the replace on its exact reducer claim
// (#12724 P1), and the unclaimed path leaves it unfenced.
func TestCrossRepoResolutionReplaceCarriesReducerClaim(t *testing.T) {
	t.Parallel()

	claimedAt := time.Date(2026, time.December, 13, 9, 0, 0, 123000, time.UTC)
	writer := &claimReplacingWriter{}
	handler := CrossRepoRelationshipHandler{EvidenceLoader: replaceClaimEvidence(), IntentWriter: writer, Persister: writer}
	if _, _, err := handler.ResolveClaimedWithDigest(context.Background(), reducercontract.Intent{
		IntentID: "dm-12724", ScopeID: "git-repository-scope:repo-a", GenerationID: "gen-2", ClaimedAt: &claimedAt,
	}); err != nil {
		t.Fatalf("ResolveClaimedWithDigest() error = %v", err)
	}
	claim := writer.replaces[0].Claim
	if claim == nil || claim.WorkItemID != "dm-12724" || !claim.ClaimedAt.Equal(claimedAt) {
		t.Fatalf("replace claim = %+v, want dm-12724 at %s", claim, claimedAt)
	}

	unclaimed := &claimReplacingWriter{}
	handler = CrossRepoRelationshipHandler{EvidenceLoader: replaceClaimEvidence(), IntentWriter: unclaimed, Persister: unclaimed}
	if _, err := handler.Resolve(context.Background(), "git-repository-scope:repo-a", "gen-2"); err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if got := unclaimed.replaces[0].Claim; got != nil {
		t.Fatalf("unclaimed replace claim = %+v, want nil", got)
	}
}

// A rejected claim is the fence working: the resolution fails with the claim
// error, never activates or wakes, and does not count as a graph-acceptance
// commit failure.
func TestCrossRepoResolutionRejectedClaimSkipsActivationAndFenceCounter(t *testing.T) {
	t.Parallel()

	instruments, reader := newReplaceTestInstruments(t)
	collect := func() metricdata.ResourceMetrics {
		var rm metricdata.ResourceMetrics
		if err := reader.Collect(context.Background(), &rm); err != nil {
			t.Fatalf("Collect() error = %v", err)
		}
		return rm
	}
	claimedAt := time.Date(2026, time.December, 13, 9, 0, 0, 0, time.UTC)
	writer := &claimReplacingWriter{replacingWriter: replacingWriter{
		err: fmt.Errorf("lock claimant: %w", reducercontract.ErrExecutionClaimRejected),
	}}
	handler := CrossRepoRelationshipHandler{
		EvidenceLoader: replaceClaimEvidence(), IntentWriter: writer, Persister: writer,
		CorrelationWake: writer, Instruments: instruments,
	}
	_, _, err := handler.ResolveClaimedWithDigest(context.Background(), reducercontract.Intent{
		IntentID: "dm-zombie", ScopeID: "git-repository-scope:repo-a", GenerationID: "gen-2", ClaimedAt: &claimedAt,
	})
	if !errors.Is(err, reducercontract.ErrExecutionClaimRejected) {
		t.Fatalf("ResolveClaimedWithDigest() error = %v, want ErrExecutionClaimRejected", err)
	}
	if slices.Contains(writer.events, "activate") || len(writer.wakeCalls) != 0 {
		t.Fatalf("events = %v wakes = %v, want no activation and no wake", writer.events, writer.wakeCalls)
	}
	if n := activationFencedCount(t, collect); n != 0 {
		t.Fatalf("activation fenced counter = %d, want 0 for a claim rejection", n)
	}

	// A real replace failure still counts.
	failing := &claimReplacingWriter{replacingWriter: replacingWriter{err: errors.New("replace failed")}}
	handler.IntentWriter, handler.Persister, handler.CorrelationWake = failing, failing, failing
	if _, _, err := handler.ResolveClaimedWithDigest(context.Background(), reducercontract.Intent{
		IntentID: "dm-live", ScopeID: "git-repository-scope:repo-a", GenerationID: "gen-2", ClaimedAt: &claimedAt,
	}); err == nil {
		t.Fatal("ResolveClaimedWithDigest() error = nil, want the replace failure")
	}
	if n := activationFencedCount(t, collect); n != 1 {
		t.Fatalf("activation fenced counter = %d, want 1 for a replace failure", n)
	}
}

// When the replace reopens retract rows it synthesized for pruned units, the
// pass reports them as writes and the empty-set digest, so downstream replay
// (keyed on writes > 0) runs (#12724 P3).
func TestCrossRepoResolutionEmptyEvidenceCountsSynthesizedRetractWrites(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name       string
		reopened   []string
		wantWrites int
	}{
		{"own_retract_row_reopened", []string{"repository:r_reader"}, 1},
		{"synthesized_unit_reopened", []string{"repository:r_reader", "repository:r_other"}, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			writer := &replacingWriter{result: RepoDependencyGenerationReplaceResult{ReopenedRetractUnits: tc.reopened}}
			handler := CrossRepoRelationshipHandler{EvidenceLoader: &fakeEvidenceFactLoader{}, IntentWriter: writer, Persister: writer}
			writes, digest, err := handler.ResolveWithDigest(context.Background(), "git-repository-scope:repository:r_reader", "gen-1")
			if err != nil {
				t.Fatalf("ResolveWithDigest() error = %v", err)
			}
			if writes != tc.wantWrites || digest != resolvedSetDigest("gen-1", nil) {
				t.Fatalf("writes, digest = %d, %q; want %d and the empty-set digest", writes, digest, tc.wantWrites)
			}
		})
	}

	// A scope with no repository and no evidence emits no retract row; a
	// replace that still synthesized one reports it.
	writer := &replacingWriter{result: RepoDependencyGenerationReplaceResult{ReopenedRetractUnits: []string{"repository:r_other"}}}
	handler := CrossRepoRelationshipHandler{EvidenceLoader: &fakeEvidenceFactLoader{}, IntentWriter: writer, Persister: writer}
	writes, digest, err := handler.ResolveWithDigest(context.Background(), "scope-without-repo", "gen-1")
	if err != nil {
		t.Fatalf("ResolveWithDigest() error = %v", err)
	}
	if writes != 1 || digest != resolvedSetDigest("gen-1", nil) {
		t.Fatalf("writes, digest = %d, %q; want 1 and the empty-set digest", writes, digest)
	}
}
