// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tags

import (
	"slices"
	"testing"
)

func TestNormalizeTagKey(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		"TerraformStack":        "terraform_stack",
		"terraform-stack":       "terraform_stack",
		"terraform_stack":       "terraform_stack",
		"TERRAFORM_STACK":       "terraform_stack",
		"terraform stack":       "terraform_stack",
		"Workspace":             "workspace",
		"workspace":             "workspace",
		"Service":               "service",
		"service-name":          "service_name",
		"Environment":           "environment",
		"  TerraformWorkspace ": "terraform_workspace",
		"":                      "",
	}
	for input, want := range cases {
		if got := NormalizeTagKey(input); got != want {
			t.Fatalf("NormalizeTagKey(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestMatchStateToCloudByTagsPositiveExactSingleKey(t *testing.T) {
	t.Parallel()

	res := MatchStateToCloudByTags(
		[]StateTagCandidate{
			{
				StateResourceUID: "tsr-1",
				ResourceType:     "aws_autoscaling_group",
				RawTags: map[string]any{
					"TerraformStack": "Payments-Core",
					"Owner":          map[string]any{"marker": "redacted:hmac-sha256:ignored"},
				},
			},
		},
		[]CloudTagCandidate{
			{
				CloudResourceUID: "cr-asg-1",
				ResourceType:     "aws_autoscaling_group",
				Tags: map[string]string{
					"terraform-stack": "payments-core",
				},
			},
		},
	)

	if res.MatchedUnambiguous != 1 || res.AmbiguousRefused != 0 {
		t.Fatalf("counts = (matched=%d, ambiguous=%d), want (1, 0)", res.MatchedUnambiguous, res.AmbiguousRefused)
	}
	if len(res.Matches) != 1 {
		t.Fatalf("len(Matches) = %d, want 1", len(res.Matches))
	}
	m := res.Matches[0]
	if m.StateResourceUID != "tsr-1" || m.CloudResourceUID != "cr-asg-1" {
		t.Fatalf("pair = (%q, %q), want (tsr-1, cr-asg-1)", m.StateResourceUID, m.CloudResourceUID)
	}
	if m.ResolutionMode != ResolutionModeTagExact {
		t.Fatalf("ResolutionMode = %q, want %q", m.ResolutionMode, ResolutionModeTagExact)
	}
	if m.MatchCardinality != MatchCardinalityUnique {
		t.Fatalf("MatchCardinality = %q, want %q", m.MatchCardinality, MatchCardinalityUnique)
	}
	if m.Confidence <= 0 || m.Confidence >= 0.80 {
		t.Fatalf("Confidence = %v, want strictly in (0, 0.80)", m.Confidence)
	}
	if !slices.Equal(m.MatchedTagKeys, []string{"terraform_stack"}) {
		t.Fatalf("MatchedTagKeys = %#v, want [terraform_stack]", m.MatchedTagKeys)
	}
	if m.NormalizedTagSignature != "terraform_stack=payments-core" {
		t.Fatalf("NormalizedTagSignature = %q, want %q", m.NormalizedTagSignature, "terraform_stack=payments-core")
	}
}

func TestMatchStateToCloudByTagsPositiveMultiKey(t *testing.T) {
	t.Parallel()

	res := MatchStateToCloudByTags(
		[]StateTagCandidate{
			{
				StateResourceUID: "tsr-2",
				ResourceType:     "aws_lb_target_group",
				RawTags: map[string]any{
					"terraform_stack": "checkout",
					"Workspace":       "prod-us-east-1",
					"Service":         "cart-api",
					"Environment":     "prod",
				},
			},
		},
		[]CloudTagCandidate{
			{
				CloudResourceUID: "cr-tg-2",
				ResourceType:     "aws_lb_target_group",
				Tags: map[string]string{
					"TerraformStack": "Checkout",
					"workspace":      "PROD-US-EAST-1",
					"service":        "cart-api",
					"environment":    "PROD",
				},
			},
		},
	)

	if res.MatchedUnambiguous != 1 || res.AmbiguousRefused != 0 || len(res.Matches) != 1 {
		t.Fatalf("unexpected match result: %+v", res)
	}
	m := res.Matches[0]
	if m.ResolutionMode != ResolutionModeTagMultiKey {
		t.Fatalf("ResolutionMode = %q, want %q", m.ResolutionMode, ResolutionModeTagMultiKey)
	}
	if m.Confidence <= 0 || m.Confidence >= 0.80 {
		t.Fatalf("Confidence = %v, want in (0, 0.80)", m.Confidence)
	}
	wantKeys := []string{"environment", "service", "terraform_stack", "workspace"}
	if !slices.Equal(m.MatchedTagKeys, wantKeys) {
		t.Fatalf("MatchedTagKeys = %#v, want %#v", m.MatchedTagKeys, wantKeys)
	}
}

func TestMatchStateToCloudByTagsRefusesAmbiguousTargets(t *testing.T) {
	t.Parallel()

	res := MatchStateToCloudByTags(
		[]StateTagCandidate{
			{
				StateResourceUID: "tsr-amb",
				ResourceType:     "aws_autoscaling_group",
				RawTags: map[string]any{
					"TerraformStack": "core",
					"Service":        "web",
				},
			},
		},
		[]CloudTagCandidate{
			{
				CloudResourceUID: "cr-asg-a",
				ResourceType:     "aws_autoscaling_group",
				Tags:             map[string]string{"terraform-stack": "core", "service": "web"},
			},
			{
				CloudResourceUID: "cr-asg-b",
				ResourceType:     "aws_autoscaling_group",
				Tags:             map[string]string{"terraform_stack": "core", "service": "web"},
			},
		},
	)

	if len(res.Matches) != 0 {
		t.Fatalf("len(Matches) = %d, want 0 on ambiguous 2-target match: %+v", len(res.Matches), res.Matches)
	}
	if res.MatchedUnambiguous != 0 {
		t.Fatalf("MatchedUnambiguous = %d, want 0", res.MatchedUnambiguous)
	}
	if res.AmbiguousRefused != 1 {
		t.Fatalf("AmbiguousRefused = %d, want 1", res.AmbiguousRefused)
	}
}

func TestMatchStateToCloudByTagsRefusesAmbiguousSources(t *testing.T) {
	t.Parallel()

	res := MatchStateToCloudByTags(
		[]StateTagCandidate{
			{
				StateResourceUID: "tsr-blue",
				ResourceType:     "aws_autoscaling_group",
				RawTags:          map[string]any{"Service": "api", "Environment": "prod"},
			},
			{
				StateResourceUID: "tsr-green",
				ResourceType:     "aws_autoscaling_group",
				RawTags:          map[string]any{"service": "api", "environment": "prod"},
			},
		},
		[]CloudTagCandidate{
			{
				CloudResourceUID: "cr-asg-only",
				ResourceType:     "aws_autoscaling_group",
				Tags:             map[string]string{"Service": "api", "Environment": "prod"},
			},
		},
	)

	if len(res.Matches) != 0 || res.MatchedUnambiguous != 0 {
		t.Fatalf("expected 0 matches on ambiguous reverse fan-in, got %+v", res)
	}
	if res.AmbiguousRefused == 0 {
		t.Fatalf("AmbiguousRefused = %d, want > 0", res.AmbiguousRefused)
	}
}

func TestMatchStateToCloudByTagsNegativeCasesEmitZeroEdges(t *testing.T) {
	t.Parallel()

	res := MatchStateToCloudByTags(
		[]StateTagCandidate{
			{
				StateResourceUID: "tsr-conflict",
				ResourceType:     "aws_autoscaling_group",
				RawTags:          map[string]any{"Service": "api", "Environment": "staging"},
			},
			{
				StateResourceUID: "tsr-env-only",
				ResourceType:     "aws_s3_bucket",
				RawTags:          map[string]any{"Environment": "prod"},
			},
			{
				StateResourceUID: "tsr-redacted",
				ResourceType:     "aws_lb_target_group",
				RawTags: map[string]any{
					"TerraformStack": map[string]any{"marker": "redacted:hmac-sha256:xyz"},
				},
			},
			{
				StateResourceUID: "tsr-type-mismatch",
				ResourceType:     "aws_s3_bucket",
				RawTags:          map[string]any{"TerraformStack": "unique-stack"},
			},
		},
		[]CloudTagCandidate{
			{
				CloudResourceUID: "cr-asg-prod",
				ResourceType:     "aws_autoscaling_group",
				Tags:             map[string]string{"Service": "api", "Environment": "prod"},
			},
			{
				CloudResourceUID: "cr-s3-prod",
				ResourceType:     "aws_s3_bucket",
				Tags:             map[string]string{"Environment": "prod"},
			},
			{
				CloudResourceUID: "cr-tg-1",
				ResourceType:     "aws_lb_target_group",
				Tags:             map[string]string{"TerraformStack": "redacted:hmac-sha256:xyz"},
			},
			{
				CloudResourceUID: "cr-asg-unique",
				ResourceType:     "aws_autoscaling_group",
				Tags:             map[string]string{"TerraformStack": "unique-stack"},
			},
		},
	)

	if len(res.Matches) != 0 || res.MatchedUnambiguous != 0 || res.AmbiguousRefused != 0 {
		t.Fatalf("expected clean zero match/ambiguous counts for negative cases, got %+v", res)
	}
}
