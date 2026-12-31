// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package drift

import (
	"context"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/correlation/drift/cloudruntime"
	"github.com/eshu-hq/eshu/go/internal/correlation/drift/multicloud"
	"github.com/eshu-hq/eshu/go/internal/correlation/engine"
	"github.com/eshu-hq/eshu/go/internal/correlation/model"
	"github.com/eshu-hq/eshu/go/internal/correlation/rules"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

type stubMultiCloudRegressionLoader struct {
	rows []multicloud.Row
}

func (s *stubMultiCloudRegressionLoader) LoadMultiCloudRuntimeDriftEvidence(
	_ context.Context,
	_ string,
	_ string,
) ([]multicloud.Row, error) {
	return s.rows, nil
}

type recordingMultiCloudRegressionWriter struct {
	writes []MultiCloudRuntimeDriftWrite
}

func (w *recordingMultiCloudRegressionWriter) WriteMultiCloudRuntimeDriftFindings(
	_ context.Context,
	write MultiCloudRuntimeDriftWrite,
) (MultiCloudRuntimeDriftWriteResult, error) {
	w.writes = append(w.writes, write)
	return MultiCloudRuntimeDriftWriteResult{CanonicalWrites: len(write.Candidates)}, nil
}

func TestMultiCloudRuntimeDriftHandlerAbstainsOnAmbiguousCompetingUID(t *testing.T) {
	t.Parallel()

	const uid = "cloud:gcp:proj-1:us-central1:gce_instance:inst-dup"
	rows := []multicloud.Row{
		{
			CloudResourceUID: uid,
			Provider:         "gcp",
			RawIdentity:      "//compute.googleapis.com/projects/proj-1/zones/us-central1-a/instances/inst-dup",
			FindingKind:      cloudruntime.FindingKindOrphanedCloudResource,
			Cloud: &cloudruntime.ResourceRow{
				ARN:     uid,
				ScopeID: "cloud:gcp:proj-1",
			},
		},
		{
			CloudResourceUID: uid,
			Provider:         "gcp",
			RawIdentity:      "//compute.googleapis.com/projects/proj-1/zones/us-central1-a/instances/inst-dup",
			FindingKind:      cloudruntime.FindingKindUnmanagedCloudResource,
			State: &cloudruntime.ResourceRow{
				ARN:     uid,
				Address: "google_compute_instance.app",
				ScopeID: "state_snapshot:gcs:abc",
			},
		},
	}

	writer := &recordingMultiCloudRegressionWriter{}
	handler := MultiCloudRuntimeDriftHandler{
		EvidenceLoader: &stubMultiCloudRegressionLoader{rows: rows},
		Writer:         writer,
	}

	res, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-mc-ambiguous",
		Domain:       reducercontract.DomainMultiCloudRuntimeDrift,
		ScopeID:      "cloud:gcp:proj-1",
		GenerationID: "gen-mc-1",
		SourceSystem: "gcp",
		Cause:        "ambiguous_regression_test",
	})
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if res.Status != reducercontract.ResultStatusSucceeded {
		t.Fatalf("Status = %q, want succeeded", res.Status)
	}
	if len(writer.writes) != 1 {
		t.Fatalf("len(writer.writes) = %d, want 1", len(writer.writes))
	}
	if got := len(writer.writes[0].Candidates); got != 0 {
		t.Fatalf("admitted competing candidates = %d, want 0 (abstain_ambiguous, never lexicographic ID tie-break)", got)
	}

	candidates := multicloud.BuildCandidates(rows, "cloud:gcp:proj-1")
	eval, err := engine.Evaluate(rules.MultiCloudRuntimeDriftRulePack(), candidates)
	if err != nil {
		t.Fatalf("engine.Evaluate() error = %v", err)
	}
	for _, r := range eval.Results {
		if r.Candidate.State != model.CandidateStateAmbiguous {
			t.Fatalf("candidate %q state = %q, want %q", r.Candidate.ID, r.Candidate.State, model.CandidateStateAmbiguous)
		}
	}
}
