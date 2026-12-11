// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package awscarry

import (
	"reflect"
	"testing"

	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

func TestDecideSlicesCarriesTransientWholeServiceFailures(t *testing.T) {
	t.Parallel()
	own := []facts.Envelope{
		resourceFact("ec2", "us-east-1", "i-1"),
		findingFact("securityhub", "us-east-1", "sh-1"),
		warningFact(t, "inspector2", "us-east-1", awsv1.WarningKindLoaderFailed, awsv1.ErrorClassThrottled, "loader-failed"),
		warningFact(t, "guardduty", "us-west-2", awsv1.WarningKindLoaderFailed, awsv1.ErrorClassNetworkTimeout, "loader-failed"),
	}
	got, rejected := DecideSlices(own)
	want := []Slice{
		{ServiceKind: "guardduty", Region: "us-west-2", ErrorClass: awsv1.ErrorClassNetworkTimeout},
		{ServiceKind: "inspector2", Region: "us-east-1", ErrorClass: awsv1.ErrorClassThrottled},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("DecideSlices() = %+v, want %+v", got, want)
	}
	if rejected != 0 {
		t.Fatalf("rejected = %d, want 0", rejected)
	}
}

func TestDecideSlicesRejectsNonTransientAndIneligibleWarnings(t *testing.T) {
	t.Parallel()
	cases := map[string]facts.Envelope{
		"access_denied":     warningFact(t, "guardduty", "us-east-1", awsv1.WarningKindLoaderFailed, awsv1.ErrorClassAccessDenied, "loader-failed"),
		"permission_denied": warningFact(t, "guardduty", "us-east-1", awsv1.WarningKindLoaderFailed, awsv1.ErrorClassPermissionDenied, "loader-failed"),
		"not_found":         warningFact(t, "guardduty", "us-east-1", awsv1.WarningKindLoaderFailed, awsv1.ErrorClassNotFound, "loader-failed"),
		"loader_error":      warningFact(t, "guardduty", "us-east-1", awsv1.WarningKindLoaderFailed, awsv1.ErrorClassLoaderError, "loader-failed"),
		"permission kind":   warningFact(t, "guardduty", "us-east-1", awsv1.WarningKindPermissionDenied, awsv1.ErrorClassThrottled, "loader-failed"),
		"pagination effect": warningFact(t, "guardduty", "us-east-1", awsv1.WarningKindLoaderFailed, awsv1.ErrorClassThrottled, "pagination-cap-truncated"),
		"empty service":     warningFact(t, "", "us-east-1", awsv1.WarningKindLoaderFailed, awsv1.ErrorClassThrottled, "loader-failed"),
	}
	for name, warning := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got, _ := DecideSlices([]facts.Envelope{warning}); len(got) != 0 {
				t.Fatalf("DecideSlices() = %+v, want no carry", got)
			}
		})
	}
}

func TestDecideSlicesSkipsServiceWithOwnFacts(t *testing.T) {
	t.Parallel()
	own := []facts.Envelope{
		warningFact(t, "guardduty", "us-east-1", awsv1.WarningKindLoaderFailed, awsv1.ErrorClassThrottled, "loader-failed"),
		findingFact("guardduty", "us-east-1", "gd-1"),
		warningFact(t, "iam", "aws-global", awsv1.WarningKindLoaderFailed, awsv1.ErrorClassThrottled, "loader-failed"),
		resourceFact("iam", "aws-global", "role-1"),
		// An own aws-global row for a regional warning also means the slice
		// the reader would carry is not empty.
		warningFact(t, "ecr", "us-east-1", awsv1.WarningKindLoaderFailed, awsv1.ErrorClassThrottled, "loader-failed"),
		resourceFact("ecr", "aws-global", "repo-1"),
	}
	if got, _ := DecideSlices(own); len(got) != 0 {
		t.Fatalf("DecideSlices() = %+v, want no carry when the service has own facts", got)
	}
}

func TestDecideSlicesOwnFactsInAnotherRegionDoNotBlockCarry(t *testing.T) {
	t.Parallel()
	own := []facts.Envelope{
		warningFact(t, "guardduty", "us-east-1", awsv1.WarningKindLoaderFailed, awsv1.ErrorClassThrottled, "loader-failed"),
		findingFact("guardduty", "us-west-2", "gd-west"),
	}
	got, _ := DecideSlices(own)
	want := []Slice{{ServiceKind: "guardduty", Region: "us-east-1", ErrorClass: awsv1.ErrorClassThrottled}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("DecideSlices() = %+v, want %+v", got, want)
	}
}

func TestDecideSlicesCountsUndecodableWarnings(t *testing.T) {
	t.Parallel()
	bad := warningFact(t, "guardduty", "us-east-1", awsv1.WarningKindLoaderFailed, awsv1.ErrorClassThrottled, "loader-failed")
	bad.SchemaVersion = "9.0.0"
	got, rejected := DecideSlices([]facts.Envelope{bad})
	if len(got) != 0 || rejected != 1 {
		t.Fatalf("DecideSlices() = %+v rejected %d, want none and 1", got, rejected)
	}
}

func TestDecideSlicesCollapsesDuplicateWarningsDeterministically(t *testing.T) {
	t.Parallel()
	own := []facts.Envelope{
		warningFact(t, "guardduty", "us-east-1", awsv1.WarningKindLoaderFailed, awsv1.ErrorClassThrottled, "loader-failed"),
		warningFact(t, "guardduty", "us-east-1", awsv1.WarningKindLoaderFailed, awsv1.ErrorClassNetworkTimeout, "loader-failed"),
	}
	got, _ := DecideSlices(own)
	want := []Slice{{ServiceKind: "guardduty", Region: "us-east-1", ErrorClass: awsv1.ErrorClassNetworkTimeout}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("DecideSlices() = %+v, want %+v", got, want)
	}
}

// TestDecideSlicesOwnGlobalRowBlocksRegionalSlice pins the aws-global
// assumption in DecideSlices: an own aws-global row for the failed service
// means the service answered, so the regional slice does not carry. Without
// that row the same warning carries.
func TestDecideSlicesOwnGlobalRowBlocksRegionalSlice(t *testing.T) {
	t.Parallel()
	warning := warningFact(t, "iam", "us-east-1", awsv1.WarningKindLoaderFailed, awsv1.ErrorClassThrottled, "loader-failed")
	if got, _ := DecideSlices([]facts.Envelope{warning, resourceFact("iam", GlobalRegion, "role-1")}); len(got) != 0 {
		t.Fatalf("DecideSlices(warning + own aws-global row) = %+v, want none", got)
	}
	want := []Slice{{ServiceKind: "iam", Region: "us-east-1", ErrorClass: awsv1.ErrorClassThrottled}}
	if got, _ := DecideSlices([]facts.Envelope{warning, resourceFact("ec2", GlobalRegion, "other-1")}); !reflect.DeepEqual(got, want) {
		t.Fatalf("DecideSlices(warning + another service's aws-global row) = %+v, want %+v", got, want)
	}
}
