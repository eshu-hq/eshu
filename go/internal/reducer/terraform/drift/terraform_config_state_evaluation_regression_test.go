// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package drift

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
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

	var logs bytes.Buffer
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
		Logger:         slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn})),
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
	warnEntries := decodeTFDriftRegressionLogs(t, logs.String())
	if len(warnEntries) != 2 {
		t.Fatalf("WARN logs = %d, want 2 (one per ambiguous competing candidate):\n%s", len(warnEntries), logs.String())
	}
	for i, entry := range warnEntries {
		if got, want := entry["failure_class"], "ambiguous_drift_candidate"; got != want {
			t.Fatalf("WARN[%d] failure_class = %v, want %q", i, got, want)
		}
	}

	// Non-ambiguous single-row run must emit zero ambiguous_drift_candidate WARN logs.
	var cleanLogs bytes.Buffer
	cleanHandler := TerraformConfigStateDriftHandler{
		Resolver:       handler.Resolver,
		EvidenceLoader: &stubDriftLoader{rows: rows[:1]},
		Writer:         &recordingTFDriftRegressionWriter{},
		Logger:         slog.New(slog.NewJSONHandler(&cleanLogs, &slog.HandlerOptions{Level: slog.LevelWarn})),
	}
	if _, err := cleanHandler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-tf-clean",
		Domain:       reducercontract.DomainConfigStateDrift,
		ScopeID:      stateScopeID,
		GenerationID: "gen-state-2",
		SourceSystem: "terraform",
		Cause:        "clean_regression_test",
	}); err != nil {
		t.Fatalf("Handle(clean) error = %v", err)
	}
	if entries := decodeTFDriftRegressionLogs(t, cleanLogs.String()); len(entries) != 0 {
		t.Fatalf("clean run WARN logs = %d, want 0:\n%s", len(entries), cleanLogs.String())
	}
}

func decodeTFDriftRegressionLogs(t *testing.T, text string) []map[string]any {
	t.Helper()
	var entries []map[string]any
	for _, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("unmarshal log line %q: %v", line, err)
		}
		entries = append(entries, entry)
	}
	return entries
}

func TestTerraformConfigStateDriftUsesDirectPackDefinition(t *testing.T) {
	t.Parallel()

	p := rules.TerraformConfigStateDriftRulePack()
	if p.Metadata.Name != rules.TerraformConfigStateDriftPackName {
		t.Fatalf("pack name = %q, want %q", p.Metadata.Name, rules.TerraformConfigStateDriftPackName)
	}
	if len(p.Rules) == 0 {
		t.Fatal("TerraformConfigStateDriftRulePack() has zero rules")
	}
}
