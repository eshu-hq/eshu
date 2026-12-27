// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gitsatellite

import (
	"context"
	"errors"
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
			Kind:             "repository",
			SchemaVersion:    "1.0.0",
			StableKey:        "repository:r_null_imports",
			SourceConfidence: sdkcollector.SourceConfidenceObserved,
			ObservedAt:       now,
			SourceRef:        src,
			Payload: map[string]any{
				"repo_id":     "repository:r_null_imports",
				"imports_map": nil,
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
		{
			Kind:             "file",
			SchemaVersion:    "1.0.0",
			StableKey:        "file:r_demo:Dockerfile.nil",
			SourceConfidence: sdkcollector.SourceConfidenceObserved,
			ObservedAt:       now,
			SourceRef:        src,
			Payload: map[string]any{
				"path": "Dockerfile.nil",
				"parsed_file_data": map[string]any{
					"dockerfile_dropped_credentials": nil,
				},
			},
		},
	}
	for _, fact := range admitted {
		fact.SourceRef.FactKey = fact.StableKey
		if err := sv.ValidateFact(fact); err != nil {
			t.Fatalf("ValidateFact(%s, %s) unexpected error: %v", fact.Kind, fact.StableKey, err)
		}
	}

	// Negative fail-closed cases must be rejected with the exact sentinel error.
	rejected := []struct {
		name    string
		fact    sdkcollector.Fact
		wantErr error
	}{
		{
			name: "non-slice string value under imports_map",
			fact: sdkcollector.Fact{
				Kind:             "repository",
				SchemaVersion:    "1.0.0",
				StableKey:        "repository:r_bad_imports_string",
				SourceConfidence: sdkcollector.SourceConfidenceObserved,
				ObservedAt:       now,
				SourceRef:        src,
				Payload: map[string]any{
					"imports_map": map[string]any{"read_secret": "raw-secret-value"},
				},
			},
			wantErr: sdkcollector.ErrInvalidPayload,
		},
		{
			name: "nested map under imports_map",
			fact: sdkcollector.Fact{
				Kind:             "repository",
				SchemaVersion:    "1.0.0",
				StableKey:        "repository:r_bad_imports_nested",
				SourceConfidence: sdkcollector.SourceConfidenceObserved,
				ObservedAt:       now,
				SourceRef:        src,
				Payload: map[string]any{
					"imports_map": map[string]any{"read_secret": map[string]any{"password": "shhh"}},
				},
			},
			wantErr: sdkcollector.ErrInvalidPayload,
		},
		{
			name: "imports_map on wrong fact kind",
			fact: sdkcollector.Fact{
				Kind:             "file",
				SchemaVersion:    "1.0.0",
				StableKey:        "file:r_bad_imports_kind",
				SourceConfidence: sdkcollector.SourceConfidenceObserved,
				ObservedAt:       now,
				SourceRef:        src,
				Payload: map[string]any{
					"imports_map": map[string]any{"read_secret": []any{"a.go"}},
				},
			},
			wantErr: sdkcollector.ErrSensitivePayloadKey,
		},
		{
			name: "non-count string for dockerfile_dropped_credentials",
			fact: sdkcollector.Fact{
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
			wantErr: sdkcollector.ErrSensitivePayloadKey,
		},
	}
	for _, tc := range rejected {
		tc.fact.SourceRef.FactKey = tc.fact.StableKey
		err := sv.ValidateFact(tc.fact)
		if !errors.Is(err, tc.wantErr) {
			t.Fatalf("ValidateFact(%s) error = %v, want errors.Is(_, %v)", tc.name, err, tc.wantErr)
		}
	}

	// Wrong schema major (2.0.0) must not inherit the v1 imports_map carve-out.
	v2Contract := contract
	v2Contract.Facts = []sdkcollector.FactDeclaration{
		{
			Kind:             "repository",
			SchemaVersions:   []string{"2.0.0"},
			SourceConfidence: []sdkcollector.SourceConfidence{sdkcollector.SourceConfidenceObserved},
		},
	}
	v2SV, err := sdkcollector.NewValidator(v2Contract).NewStreamValidator(sdkReq.Claim)
	if err != nil {
		t.Fatalf("NewStreamValidator(v2Contract) error = %v", err)
	}
	v2Fact := sdkcollector.Fact{
		Kind:             "repository",
		SchemaVersion:    "2.0.0",
		StableKey:        "repository:r_v2_imports",
		SourceConfidence: sdkcollector.SourceConfidenceObserved,
		ObservedAt:       now,
		SourceRef:        src,
		Payload: map[string]any{
			"imports_map": map[string]any{"read_secret": []any{"a.go"}},
		},
	}
	v2Fact.SourceRef.FactKey = v2Fact.StableKey
	if err := v2SV.ValidateFact(v2Fact); !errors.Is(err, sdkcollector.ErrSensitivePayloadKey) {
		t.Fatalf("ValidateFact(repository 2.0.0 imports_map) error = %v, want ErrSensitivePayloadKey", err)
	}

	// Context-free ValidateShareSafeKeys must still reject imports_map.read_secret.
	if err := sdkcollector.ValidateShareSafeKeys(map[string]any{
		"imports_map": map[string]any{"read_secret": []any{"a.go"}},
	}); !errors.Is(err, sdkcollector.ErrSensitivePayloadKey) {
		t.Fatalf("ValidateShareSafeKeys(imports_map.read_secret) error = %v, want ErrSensitivePayloadKey", err)
	}
}
