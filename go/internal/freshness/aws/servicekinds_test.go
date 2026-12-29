// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package freshness

import (
	"slices"
	"testing"
)

// TestSupportedServiceKindsAreSortedAndValid pins the host-owned scheduling
// vocabulary invariants after the in-tree scanner registry was retired: the
// supported list is non-empty, sorted, deduplicated, and consistent with
// SupportsServiceKind.
func TestSupportedServiceKindsAreSortedAndValid(t *testing.T) {
	t.Parallel()

	host := append([]string(nil), SupportedServiceKinds()...)
	if len(host) == 0 {
		t.Fatal("SupportedServiceKinds() is empty")
	}
	if !slices.IsSorted(host) {
		t.Fatal("SupportedServiceKinds() is not sorted")
	}
	seen := make(map[string]struct{}, len(host))
	for _, kind := range host {
		if kind == "" {
			t.Fatal("SupportedServiceKinds() contains an empty service kind")
		}
		if _, dup := seen[kind]; dup {
			t.Fatalf("SupportedServiceKinds() contains duplicate %q", kind)
		}
		seen[kind] = struct{}{}
		if !SupportsServiceKind(kind) {
			t.Fatalf("SupportsServiceKind(%q) = false, want true", kind)
		}
	}
	if SupportsServiceKind("nonexistent-service-kind") {
		t.Fatal("SupportsServiceKind(nonexistent-service-kind) = true, want false")
	}
}

// TestGlobalServiceKindsAreSupported pins the aws-global scheduling boundary:
// the global-only kinds are schedulable vocabulary, and the global region
// spelling matches the scope IDs the planners mint.
func TestGlobalServiceKindsAreSupported(t *testing.T) {
	t.Parallel()

	if GlobalRegion != "aws-global" {
		t.Fatalf("GlobalRegion = %q, want %q", GlobalRegion, "aws-global")
	}
	for _, kind := range []string{"iam", "route53", "cloudfront"} {
		if !SupportsServiceKind(kind) {
			t.Fatalf("SupportsServiceKind(%q) = false, want true (global scheduling boundary)", kind)
		}
		if !IsGlobalServiceKind(kind) {
			t.Fatalf("IsGlobalServiceKind(%q) = false, want true", kind)
		}
	}
	for _, kind := range []string{"ec2", "lambda", "s3"} {
		if IsGlobalServiceKind(kind) {
			t.Fatalf("IsGlobalServiceKind(%q) = true, want false", kind)
		}
	}
}

// TestNormalizationKindsAreSupported pins every service kind the EventBridge
// normalization maps can emit to the supported vocabulary, so a mapped kind
// can never fail the Validate call normalization itself performs.
func TestNormalizationKindsAreSupported(t *testing.T) {
	t.Parallel()

	for _, kind := range []string{
		"apigateway", "apigatewayv2", "cloudfront", "cloudwatch", "cloudwatchlogs", "dynamodb",
		"ec2", "ecr", "ecs", "eks", "elbv2", "eventbridge", "glue", "iam",
		"lambda", "rds", "redshift", "route53", "s3", "secretsmanager",
		"securityhub", "sns", "sqs", "ssm",
	} {
		if !SupportsServiceKind(kind) {
			t.Fatalf("SupportsServiceKind(%q) = false, want true (emitted by EventBridge normalization)", kind)
		}
	}
}
