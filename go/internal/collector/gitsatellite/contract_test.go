// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gitsatellite

import (
	"context"
	"strings"
	"testing"
	"time"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
)

func TestDefaultContractAdmitsDerivedDoctruthAndCoverageWarning(t *testing.T) {
	t.Parallel()

	contract := DefaultContract()
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	sdkReq, err := buildSDKRequest(context.Background(), sampleRequest(), contract, now)
	if err != nil {
		t.Fatalf("buildSDKRequest(DefaultContract()) error = %v", err)
	}
	sv, err := sdkcollector.NewValidator(contract).NewStreamValidator(sdkReq.Claim)
	if err != nil {
		t.Fatalf("NewStreamValidator(DefaultContract()) error = %v", err)
	}

	src := sdkcollector.SourceRef{
		SourceSystem: sdkReq.Claim.SourceSystem,
		ScopeID:      sdkReq.Claim.Scope.ID,
		GenerationID: sdkReq.Claim.GenerationID,
		FactKey:      "k1",
		URI:          "https://github.com/acme/terraform-stack-awstransfer/blob/main/README.md",
		RecordID:     "README.md",
	}
	admitted := []sdkcollector.Fact{
		{
			Kind:             "documentation_entity_mention",
			SchemaVersion:    "1.0.0",
			StableKey:        "mention-1",
			SourceConfidence: sdkcollector.SourceConfidenceDerived,
			ObservedAt:       now,
			SourceRef:        src,
			Payload:          map[string]any{"entity": "aws_transfer_server.main"},
		},
		{
			Kind:             "documentation_claim_candidate",
			SchemaVersion:    "1.0.0",
			StableKey:        "claim-1",
			SourceConfidence: sdkcollector.SourceConfidenceDerived,
			ObservedAt:       now,
			SourceRef:        src,
			Payload:          map[string]any{"claim": "uses transfer server"},
		},
		{
			Kind:             "documentation_finding",
			SchemaVersion:    "1.0.0",
			StableKey:        "finding-1",
			SourceConfidence: sdkcollector.SourceConfidenceDerived,
			ObservedAt:       now,
			SourceRef:        src,
			Payload:          map[string]any{"finding": "verified"},
		},
		{
			Kind:             "documentation_evidence_packet",
			SchemaVersion:    "1.0.0",
			StableKey:        "packet-1",
			SourceConfidence: sdkcollector.SourceConfidenceDerived,
			ObservedAt:       now,
			SourceRef:        src,
			Payload:          map[string]any{"packet": "ev-1"},
		},
		{
			Kind:             "observability.coverage_warning",
			SchemaVersion:    "1.0.0",
			StableKey:        "warn-1",
			SourceConfidence: sdkcollector.SourceConfidenceObserved,
			ObservedAt:       now,
			SourceRef:        src,
			Payload:          map[string]any{"warning": "unmatched"},
		},
	}
	for _, fact := range admitted {
		fact.SourceRef.FactKey = fact.StableKey
		if err := sv.ValidateFact(fact); err != nil {
			t.Fatalf("ValidateFact(%s, %s) unexpected error: %v", fact.Kind, fact.SourceConfidence, err)
		}
	}

	// Negative fail-closed cases: undeclared confidence must still be rejected.
	rejected := []sdkcollector.Fact{
		{
			Kind:             "documentation_entity_mention",
			SchemaVersion:    "1.0.0",
			StableKey:        "mention-inferred",
			SourceConfidence: sdkcollector.SourceConfidenceInferred,
			ObservedAt:       now,
			SourceRef:        src,
			Payload:          map[string]any{"entity": "x"},
		},
		{
			Kind:             "file",
			SchemaVersion:    "1.0.0",
			StableKey:        "file-derived",
			SourceConfidence: sdkcollector.SourceConfidenceDerived,
			ObservedAt:       now,
			SourceRef:        src,
			Payload:          map[string]any{"path": "a.go"},
		},
	}
	for _, fact := range rejected {
		fact.SourceRef.FactKey = fact.StableKey
		err := sv.ValidateFact(fact)
		if err == nil {
			t.Fatalf("ValidateFact(%s, %s) succeeded, want fail-closed undeclared confidence error", fact.Kind, fact.SourceConfidence)
		}
		if !strings.Contains(err.Error(), "is not declared") {
			t.Fatalf("ValidateFact(%s, %s) error = %v, want 'is not declared'", fact.Kind, fact.SourceConfidence, err)
		}
	}
}

func TestDefaultContractAdmitsRepositoryImportsMapAndDockerfileDroppedCount(t *testing.T) {
	t.Parallel()

	contract := DefaultContract()
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	sdkReq, err := buildSDKRequest(context.Background(), sampleRequest(), contract, now)
	if err != nil {
		t.Fatalf("buildSDKRequest(DefaultContract()) error = %v", err)
	}
	sv, err := sdkcollector.NewValidator(contract).NewStreamValidator(sdkReq.Claim)
	if err != nil {
		t.Fatalf("NewStreamValidator(DefaultContract()) error = %v", err)
	}

	src := sdkcollector.SourceRef{
		SourceSystem: sdkReq.Claim.SourceSystem,
		ScopeID:      sdkReq.Claim.Scope.ID,
		GenerationID: sdkReq.Claim.GenerationID,
		URI:          "https://github.com/acme/example-infra",
		RecordID:     "repo-1",
	}

	admitted := []sdkcollector.Fact{
		{
			Kind:             "repository",
			SchemaVersion:    "1.0.0",
			StableKey:        "repository:r_demo",
			SourceConfidence: sdkcollector.SourceConfidenceObserved,
			ObservedAt:       now,
			SourceRef:        src,
			Payload: map[string]any{
				"repo_id": "repository:r_demo",
				"imports_map": map[string]any{
					"read_secret": []any{"scripts/read_secret.py"},
					"test_job_keeps_passwords_out_of_the_server_log": []any{"tests/test_logs.py"},
				},
			},
		},
		{
			Kind:             "file",
			SchemaVersion:    "1.0.0",
			StableKey:        "file:r_demo:Dockerfile",
			SourceConfidence: sdkcollector.SourceConfidenceObserved,
			ObservedAt:       now,
			SourceRef:        src,
			Payload: map[string]any{
				"path": "Dockerfile",
				"parsed_file_data": map[string]any{
					"dockerfile_dropped_credentials": 2,
				},
			},
		},
	}
	for _, fact := range admitted {
		fact.SourceRef.FactKey = fact.StableKey
		if err := sv.ValidateFact(fact); err != nil {
			t.Fatalf("ValidateFact(%s) unexpected error: %v", fact.Kind, err)
		}
	}

	// Negative fail-closed cases must still be rejected.
	rejected := []sdkcollector.Fact{
		{
			Kind:             "repository",
			SchemaVersion:    "1.0.0",
			StableKey:        "repository:r_bad_imports",
			SourceConfidence: sdkcollector.SourceConfidenceObserved,
			ObservedAt:       now,
			SourceRef:        src,
			Payload: map[string]any{
				"imports_map": map[string]any{"read_secret": "raw-secret-value"},
			},
		},
		{
			Kind:             "file",
			SchemaVersion:    "1.0.0",
			StableKey:        "file:r_bad_docker:Dockerfile",
			SourceConfidence: sdkcollector.SourceConfidenceObserved,
			ObservedAt:       now,
			SourceRef:        src,
			Payload: map[string]any{
				"parsed_file_data": map[string]any{
					"dockerfile_dropped_credentials": "raw-secret-value",
				},
			},
		},
	}
	for _, fact := range rejected {
		fact.SourceRef.FactKey = fact.StableKey
		if err := sv.ValidateFact(fact); err == nil {
			t.Fatalf("ValidateFact(%s, %s) succeeded, want fail-closed payload rejection", fact.Kind, fact.StableKey)
		}
	}
}
