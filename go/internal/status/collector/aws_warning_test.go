// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/status/cloud"
)

func TestRuntimeAndPromotionProofJSONCarryAWSWarningFields(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 7, 13, 30, 0, 0, time.UTC)
	ev := Evidence{
		AsOf: now,
		Instances: []InstanceSummary{{
			InstanceID:     "collector-aws-claims",
			CollectorKind:  "aws",
			Mode:           "claim",
			Enabled:        true,
			ClaimsEnabled:  true,
			LastObservedAt: now.Add(-2 * time.Minute),
			UpdatedAt:      now.Add(-1 * time.Minute),
		}},
		AWSScans: []cloud.AWSScanStatus{{
			CollectorInstanceID: "collector-aws-claims",
			AccountID:           "123456789012",
			Region:              "us-east-1",
			ServiceKind:         "ec2",
			ScopeID:             "aws:123456789012:us-east-1:aws",
			GenerationID:        "gen-1",
			Status:              "succeeded",
			CommitStatus:        "committed",
			WarningCount:        3,
			FactWarningCount:    3,
			WarningsTruncated:   true,
			DeniedServices:      []string{"ec2", "iam"},
			SkippedServices:     []string{"eks"},
			LastObservedAt:      now.Add(-2 * time.Minute),
			UpdatedAt:           now.Add(-1 * time.Minute),
		}},
	}

	runtimeRows := RuntimeStatusesJSON(RuntimeStatuses(ev))
	if len(runtimeRows) != 1 {
		t.Fatalf("len(RuntimeStatusesJSON) = %d, want 1", len(runtimeRows))
	}
	if runtimeRows[0].Health != "partial" {
		t.Fatalf("runtime Health = %q, want partial", runtimeRows[0].Health)
	}
	if !slices.Equal(runtimeRows[0].DeniedServices, []string{"ec2", "iam"}) ||
		!slices.Equal(runtimeRows[0].SkippedServices, []string{"eks"}) ||
		runtimeRows[0].WarningCount != 3 ||
		!runtimeRows[0].WarningsTruncated {
		t.Fatalf("runtime warning fields = %+v", runtimeRows[0])
	}
	rawRuntime, err := json.Marshal(runtimeRows[0])
	if err != nil {
		t.Fatalf("marshal RuntimeStatusJSON: %v", err)
	}
	var decodedRuntime map[string]any
	if err := json.Unmarshal(rawRuntime, &decodedRuntime); err != nil {
		t.Fatalf("unmarshal RuntimeStatusJSON: %v", err)
	}
	for _, key := range []string{"denied_services", "skipped_services", "warning_count", "warnings_truncated"} {
		if _, ok := decodedRuntime[key]; !ok {
			t.Fatalf("RuntimeStatusJSON missing %q: %s", key, rawRuntime)
		}
	}

	proofs := PromotionProofsJSON(PromotionProofs(ev, PromotionOptions{
		Catalog: []CatalogEntry{{
			CollectorKind: "aws",
			DisplayName:   "AWS",
			ClaimDriven:   true,
			SourceScope:   "account",
		}},
		AsOf:       now,
		StaleAfter: DefaultPromotionStaleAfter,
	}))
	if len(proofs) != 1 {
		t.Fatalf("len(PromotionProofsJSON) = %d, want 1", len(proofs))
	}
	if proofs[0].PromotionState != PromotionPartial {
		t.Fatalf("PromotionState = %q, want %q", proofs[0].PromotionState, PromotionPartial)
	}
	if !slices.Equal(proofs[0].DeniedServices, []string{"ec2", "iam"}) ||
		!slices.Equal(proofs[0].SkippedServices, []string{"eks"}) ||
		proofs[0].WarningCount != 3 ||
		!proofs[0].WarningsTruncated {
		t.Fatalf("promotion proof warning fields = %+v", proofs[0])
	}
	if len(proofs[0].Blockers) == 0 || !strings.Contains(proofs[0].Blockers[0], "aws_warning") {
		t.Fatalf("promotion proof blockers = %v, want aws_warning partial blocker", proofs[0].Blockers)
	}
	rawProof, err := json.Marshal(proofs[0])
	if err != nil {
		t.Fatalf("marshal PromotionProofJSON: %v", err)
	}
	var decodedProof map[string]any
	if err := json.Unmarshal(rawProof, &decodedProof); err != nil {
		t.Fatalf("unmarshal PromotionProofJSON: %v", err)
	}
	for _, key := range []string{"denied_services", "skipped_services", "warning_count", "warnings_truncated"} {
		if _, ok := decodedProof[key]; !ok {
			t.Fatalf("PromotionProofJSON missing %q: %s", key, rawProof)
		}
	}
}

func TestRuntimeAndPromotionProofJSONOmitEmptyAWSWarningFields(t *testing.T) {
	t.Parallel()

	rawRuntime, err := json.Marshal(RuntimeStatusesJSON([]RuntimeStatus{{
		InstanceID:    "collector-aws-clean",
		CollectorKind: "aws",
		Health:        "observed",
	}})[0])
	if err != nil {
		t.Fatalf("marshal clean RuntimeStatusJSON: %v", err)
	}
	var decodedRuntime map[string]any
	if err := json.Unmarshal(rawRuntime, &decodedRuntime); err != nil {
		t.Fatalf("unmarshal clean RuntimeStatusJSON: %v", err)
	}
	for _, key := range []string{"denied_services", "skipped_services", "warning_count", "warnings_truncated"} {
		if _, ok := decodedRuntime[key]; ok {
			t.Fatalf("expected %q omitted from clean RuntimeStatusJSON: %s", key, rawRuntime)
		}
	}

	rawProof, err := json.Marshal(PromotionProofsJSON([]PromotionProof{{
		CollectorKind:  "aws",
		PromotionState: PromotionImplemented,
	}})[0])
	if err != nil {
		t.Fatalf("marshal clean PromotionProofJSON: %v", err)
	}
	var decodedProof map[string]any
	if err := json.Unmarshal(rawProof, &decodedProof); err != nil {
		t.Fatalf("unmarshal clean PromotionProofJSON: %v", err)
	}
	for _, key := range []string{"denied_services", "skipped_services", "warning_count", "warnings_truncated"} {
		if _, ok := decodedProof[key]; ok {
			t.Fatalf("expected %q omitted from clean PromotionProofJSON: %s", key, rawProof)
		}
	}
}
