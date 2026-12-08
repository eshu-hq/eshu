// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloud

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestAWSScansJSONSerializesAndOmitsWarningServiceLists(t *testing.T) {
	t.Parallel()

	projected := AWSScansJSON([]AWSScanStatus{
		{
			CollectorInstanceID: "aws-main",
			AccountID:           "123456789012",
			Region:              "us-east-1",
			ServiceKind:         "ec2",
			Status:              "succeeded",
			CommitStatus:        "committed",
			WarningCount:        2,
			WarningsTruncated:   true,
			DeniedServices:      []string{"ec2", "iam"},
			SkippedServices:     []string{"eks"},
		},
		{
			CollectorInstanceID: "aws-clean",
			AccountID:           "123456789012",
			Region:              "us-west-2",
			ServiceKind:         "s3",
			Status:              "succeeded",
			CommitStatus:        "committed",
		},
	})
	if len(projected) != 2 {
		t.Fatalf("len(AWSScansJSON) = %d, want 2", len(projected))
	}

	rawWithWarnings, err := json.Marshal(projected[0])
	if err != nil {
		t.Fatalf("marshal projected[0]: %v", err)
	}
	var decodedWith map[string]any
	if err := json.Unmarshal(rawWithWarnings, &decodedWith); err != nil {
		t.Fatalf("unmarshal projected[0]: %v", err)
	}
	if !slices.Equal(projected[0].DeniedServices, []string{"ec2", "iam"}) {
		t.Fatalf("DeniedServices = %v, want [ec2 iam]", projected[0].DeniedServices)
	}
	if !slices.Equal(projected[0].SkippedServices, []string{"eks"}) {
		t.Fatalf("SkippedServices = %v, want [eks]", projected[0].SkippedServices)
	}
	if _, ok := decodedWith["denied_services"]; !ok {
		t.Fatalf("marshaled JSON missing denied_services: %s", rawWithWarnings)
	}
	if _, ok := decodedWith["skipped_services"]; !ok {
		t.Fatalf("marshaled JSON missing skipped_services: %s", rawWithWarnings)
	}
	if got, ok := decodedWith["warnings_truncated"].(bool); !ok || !got {
		t.Fatalf("marshaled JSON warnings_truncated = %#v, want true: %s", decodedWith["warnings_truncated"], rawWithWarnings)
	}

	rawClean, err := json.Marshal(projected[1])
	if err != nil {
		t.Fatalf("marshal projected[1]: %v", err)
	}
	var decodedClean map[string]any
	if err := json.Unmarshal(rawClean, &decodedClean); err != nil {
		t.Fatalf("unmarshal projected[1]: %v", err)
	}
	if _, ok := decodedClean["denied_services"]; ok {
		t.Fatalf("expected denied_services omitted when empty, got: %s", rawClean)
	}
	if _, ok := decodedClean["skipped_services"]; ok {
		t.Fatalf("expected skipped_services omitted when empty, got: %s", rawClean)
	}
	if _, ok := decodedClean["warnings_truncated"]; ok {
		t.Fatalf("expected warnings_truncated omitted when false, got: %s", rawClean)
	}
}

func TestCloneAWSScanStatusesDeepCopiesWarningSlices(t *testing.T) {
	t.Parallel()

	src := []AWSScanStatus{{
		CollectorInstanceID: "aws-main",
		ScopeID:             "aws:123456789012:us-east-1:aws",
		GenerationID:        "gen-1",
		FactWarningCount:    3,
		DeniedServices:      []string{"iam"},
		SkippedServices:     []string{"eks"},
	}}
	cloned := CloneAWSScanStatuses(src)
	cloned[0].DeniedServices[0] = "mutated-denied"
	cloned[0].SkippedServices[0] = "mutated-skipped"

	if src[0].DeniedServices[0] != "iam" {
		t.Fatalf("CloneAWSScanStatuses aliased DeniedServices: src = %v", src[0].DeniedServices)
	}
	if src[0].SkippedServices[0] != "eks" {
		t.Fatalf("CloneAWSScanStatuses aliased SkippedServices: src = %v", src[0].SkippedServices)
	}
}
