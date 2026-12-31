// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package drift

import (
	"context"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/correlation/drift/tfconfigstate"
	"github.com/eshu-hq/eshu/go/internal/correlation/engine"
	"github.com/eshu-hq/eshu/go/internal/correlation/model"
	"github.com/eshu-hq/eshu/go/internal/correlation/rules"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
)

type recordingTFDriftRegressionWriter struct {
	writes []TerraformConfigStateDriftWrite
}

func (w *recordingTFDriftRegressionWriter) WriteTerraformConfigStateDriftFindings(
	_ context.Context,
	write TerraformConfigStateDriftWrite,
) (TerraformConfigStateDriftWriteResult, error) {
	w.writes = append(w.writes, write)
	return TerraformConfigStateDriftWriteResult{CanonicalWrites: len(write.Candidates)}, nil
}

func TestTerraformConfigStateDriftHandlerAbstainsOnAmbiguousCompetingAddress(t *testing.T) {
	t.Parallel()

	const (
		addr        = "aws_s3_bucket.logs"
		locatorHash = "hash-1"
	)
	anchor := tfstatebackend.CommitAnchor{
		BackendKind: "s3",
		LocatorHash: locatorHash,
		RepoID:      "repo-infra",
		ScopeID:     "repo:infra",
	}
	rows := []tfconfigstate.AddressedRow{
		{
			Address:      addr,
			ResourceType: "aws_s3_bucket",
			State: &tfconfigstate.ResourceRow{
				Address:      addr,
				ResourceType: "aws_s3_bucket",
			},
		},
		{
			Address:      addr,
			ResourceType: "aws_s3_bucket",
			Config: &tfconfigstate.ResourceRow{
				Address:      addr,
				ResourceType: "aws_s3_bucket",
			},
		},
	}

	stateScopeID := "state_snapshot:s3:" + locatorHash
	candidates := tfconfigstate.BuildCandidates(rows, anchor, stateScopeID)
	eval, err := engine.Evaluate(rules.TerraformConfigStateDriftRulePack(), candidates)
	if err != nil {
		t.Fatalf("engine.Evaluate() error = %v", err)
	}
	if len(eval.Results) != 2 {
		t.Fatalf("len(eval.Results) = %d, want 2", len(eval.Results))
	}
	for _, r := range eval.Results {
		if r.Candidate.State != model.CandidateStateAmbiguous {
			t.Fatalf("competing candidate %q state = %q, want %q (abstain_ambiguous, never lexicographic ID tie-break)",
				r.Candidate.ID, r.Candidate.State, model.CandidateStateAmbiguous)
		}
	}

	writer := &recordingTFDriftRegressionWriter{}
	handler := TerraformConfigStateDriftHandler{
		Resolver: tfstatebackend.NewResolver(&stubBackendQuery{
			rows: []tfstatebackend.TerraformBackendRow{{
				RepoID:           "repo-infra",
				ScopeID:          "repo:infra",
				CommitID:         "abc123",
				CommitObservedAt: time.Now(),
				BackendKind:      "s3",
				LocatorHash:      locatorHash,
			}},
		}),
		EvidenceLoader: &stubDriftLoader{rows: rows},
		Writer:         writer,
	}

	res, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-tf-ambiguous",
		Domain:       reducercontract.DomainConfigStateDrift,
		ScopeID:      stateScopeID,
		GenerationID: "gen-state-1",
		SourceSystem: "terraform",
		Cause:        "ambiguous_regression_test",
	})
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if res.Status != reducercontract.ResultStatusSucceeded {
		t.Fatalf("Status = %q, want succeeded", res.Status)
	}
	if len(writer.writes) != 0 {
		t.Fatalf("len(writer.writes) = %d, want 0 when competing drift candidates share the same address", len(writer.writes))
	}
	if res.EvidenceSummary != "drift candidates admitted: 0" {
		t.Fatalf("EvidenceSummary = %q, want %q", res.EvidenceSummary, "drift candidates admitted: 0")
	}
}
