// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tags

import (
	"fmt"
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

func TestMatchStateToCloudByTagsRefusesCoupledBipartiteContention(t *testing.T) {
	t.Parallel()

	// Both state nodes and both cloud nodes participate in a 2x2 complete
	// bipartite component: S1->{C1,C2} and S2->{C1,C2}. Both sides have
	// degree > 1 and zero edges may survive, with ambiguity counted across
	// both state and cloud endpoints.
	res := MatchStateToCloudByTags(
		[]StateTagCandidate{
			{
				StateResourceUID: "tsr-s1",
				ResourceType:     "aws_autoscaling_group",
				RawTags:          map[string]any{"TerraformStack": "shared", "Service": "web"},
			},
			{
				StateResourceUID: "tsr-s2",
				ResourceType:     "aws_autoscaling_group",
				RawTags:          map[string]any{"TerraformStack": "shared", "Service": "web"},
			},
		},
		[]CloudTagCandidate{
			{
				CloudResourceUID: "cr-c1",
				ResourceType:     "aws_autoscaling_group",
				Tags:             map[string]string{"terraform-stack": "shared", "service": "web"},
			},
			{
				CloudResourceUID: "cr-c2",
				ResourceType:     "aws_autoscaling_group",
				Tags:             map[string]string{"terraform-stack": "shared", "service": "web"},
			},
		},
	)
	if len(res.Matches) != 0 || res.MatchedUnambiguous != 0 {
		t.Fatalf("coupled bipartite matches = %+v, want 0", res)
	}
	if res.AmbiguousRefused < 2 {
		t.Fatalf("AmbiguousRefused = %d, want >= 2 (both state and cloud degrees > 1)", res.AmbiguousRefused)
	}
}

func TestNormalizeCanonicalTagsDeterministicallyDropsConflictingCaseKeys(t *testing.T) {
	t.Parallel()

	for i := 0; i < 25; i++ {
		got := NormalizeCanonicalTags(map[string]any{
			"Service":         "api",
			"service":         "billing",
			"TerraformStack":  "Core",
			"terraform_stack": "core",
		})
		if _, exists := got["service"]; exists {
			t.Fatalf("iter %d: conflicting case-variant keys produced service=%q, want key dropped fail-closed", i, got["service"])
		}
		if got["terraform_stack"] != "core" {
			t.Fatalf("iter %d: agreeing case-variant keys gave terraform_stack=%q, want core", i, got["terraform_stack"])
		}
	}
}

func TestMatchStateToCloudByTagsPartialAndAsymmetricKeys(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		stateTags map[string]any
		cloudTags map[string]string
		wantMatch int
	}{
		{
			name:      "partial_state_env_missing_on_cloud_refused",
			stateTags: map[string]any{"Service": "api", "Environment": "staging"},
			cloudTags: map[string]string{"service": "api"},
			wantMatch: 0,
		},
		{
			name:      "partial_cloud_workspace_missing_on_state_refused",
			stateTags: map[string]any{"TerraformStack": "payments"},
			cloudTags: map[string]string{"terraform-stack": "payments", "workspace": "dev"},
			wantMatch: 0,
		},
		{
			name:      "cross_dimension_asymmetric_keys_refused",
			stateTags: map[string]any{"Service": "api", "Workspace": "blue"},
			cloudTags: map[string]string{"service": "api", "terraform_stack": "payments"},
			wantMatch: 0,
		},
		{
			name:      "symmetric_multi_key_ignoring_non_canonical_accepted",
			stateTags: map[string]any{"TerraformStack": "payments", "Environment": "prod", "CostCenter": "123"},
			cloudTags: map[string]string{"terraform-stack": "payments", "environment": "prod", "Owner": "platform"},
			wantMatch: 1,
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			res := MatchStateToCloudByTags(
				[]StateTagCandidate{{
					StateResourceUID: "tsr-1",
					ResourceType:     "aws_autoscaling_group",
					RawTags:          tc.stateTags,
				}},
				[]CloudTagCandidate{{
					CloudResourceUID: "cr-1",
					ResourceType:     "aws_autoscaling_group",
					Tags:             tc.cloudTags,
				}},
			)
			if len(res.Matches) != tc.wantMatch {
				t.Fatalf("%s: len(Matches) = %d, want %d (matches=%+v)", tc.name, len(res.Matches), tc.wantMatch, res.Matches)
			}
		})
	}
}

func TestMatchStateToCloudByTagsEdgeSemantics(t *testing.T) {
	t.Parallel()

	// 1. Delimiter characters ('|' and '=') inside tag values must not collide across buckets.
	delimRes := MatchStateToCloudByTags(
		[]StateTagCandidate{
			{StateResourceUID: "tsr-1", ResourceType: "aws_s3_bucket", RawTags: map[string]any{"TerraformStack": "a=b|service=c"}},
			{StateResourceUID: "tsr-2", ResourceType: "aws_s3_bucket", RawTags: map[string]any{"TerraformStack": "a=b", "Service": "c"}},
		},
		[]CloudTagCandidate{
			{CloudResourceUID: "cr-1", ResourceType: "aws_s3_bucket", Tags: map[string]string{"terraform_stack": "a=b|service=c"}},
			{CloudResourceUID: "cr-2", ResourceType: "aws_s3_bucket", Tags: map[string]string{"terraform_stack": "a=b", "service": "c"}},
		},
	)
	if delimRes.MatchedUnambiguous != 2 || delimRes.AmbiguousRefused != 0 || len(delimRes.Matches) != 2 {
		t.Fatalf("delimiter non-collision result = %+v, want 2 matches and 0 refused", delimRes)
	}

	// 2. Multiple states sharing tags with ZERO matching clouds -> degree=0, AmbiguousRefused=0.
	orphanMulti := MatchStateToCloudByTags(
		[]StateTagCandidate{
			{StateResourceUID: "tsr-a", ResourceType: "aws_s3_bucket", RawTags: map[string]any{"TerraformStack": "shared"}},
			{StateResourceUID: "tsr-b", ResourceType: "aws_s3_bucket", RawTags: map[string]any{"TerraformStack": "shared"}},
		},
		[]CloudTagCandidate{
			{CloudResourceUID: "cr-other", ResourceType: "aws_s3_bucket", Tags: map[string]string{"terraform_stack": "other"}},
		},
	)
	if orphanMulti.MatchedUnambiguous != 0 || orphanMulti.AmbiguousRefused != 0 {
		t.Fatalf("orphanMulti result = %+v, want 0 matched and 0 refused", orphanMulti)
	}

	// 3. M=2 states x N=2 clouds in same canonical bucket -> stateDegrees(2) + cloudDegrees(2) = 4 refused, 0 matched.
	twoByTwo := MatchStateToCloudByTags(
		[]StateTagCandidate{
			{StateResourceUID: "tsr-1", ResourceType: "aws_s3_bucket", RawTags: map[string]any{"TerraformStack": "dup", "Environment": "prod"}},
			{StateResourceUID: "tsr-2", ResourceType: "aws_s3_bucket", RawTags: map[string]any{"TerraformStack": "dup", "Environment": "prod"}},
		},
		[]CloudTagCandidate{
			{CloudResourceUID: "cr-1", ResourceType: "aws_s3_bucket", Tags: map[string]string{"terraform_stack": "dup", "environment": "prod"}},
			{CloudResourceUID: "cr-2", ResourceType: "aws_s3_bucket", Tags: map[string]string{"terraform_stack": "dup", "environment": "prod"}},
		},
	)
	if twoByTwo.MatchedUnambiguous != 0 || twoByTwo.AmbiguousRefused != 4 {
		t.Fatalf("twoByTwo result = %+v, want 0 matched and 4 ambiguous refused", twoByTwo)
	}

	// 4. Blank ResourceType or duplicate StateResourceUID candidates must preserve exact behavior.
	blankTypeAndDup := MatchStateToCloudByTags(
		[]StateTagCandidate{
			{StateResourceUID: "tsr-blank", ResourceType: "  ", RawTags: map[string]any{"TerraformStack": "s1"}},
			{StateResourceUID: "tsr-dup", ResourceType: "aws_s3_bucket", RawTags: map[string]any{"TerraformStack": "s2"}},
			{StateResourceUID: "tsr-dup", ResourceType: "aws_s3_bucket", RawTags: map[string]any{"terraform-stack": "s2"}},
		},
		[]CloudTagCandidate{
			{CloudResourceUID: "cr-blank", ResourceType: "", Tags: map[string]string{"terraform_stack": "s1"}},
			{CloudResourceUID: "cr-dup", ResourceType: "aws_s3_bucket", Tags: map[string]string{"terraform_stack": "s2"}},
		},
	)
	if blankTypeAndDup.MatchedUnambiguous != 0 || blankTypeAndDup.AmbiguousRefused != 1 {
		t.Fatalf("blankTypeAndDup result = %+v, want 0 matched and 1 cloud degree-2 refused", blankTypeAndDup)
	}
}

var benchmarkTagMatchResultSink TagMatchResult

func buildTagMatcherScaleFixture() ([]StateTagCandidate, []CloudTagCandidate) {
	resourceTypes := []string{
		"aws_s3_bucket",
		"aws_autoscaling_group",
		"aws_lb_target_group",
		"aws_db_instance",
		"aws_ecs_service",
		"aws_lambda_function",
		"aws_sqs_queue",
		"aws_sns_topic",
		"aws_kms_key",
		"aws_security_group",
	}
	const (
		stateCount = 10000
		cloudCount = 1000
	)
	states := make([]StateTagCandidate, stateCount)
	for i := 0; i < stateCount; i++ {
		rt := resourceTypes[i%len(resourceTypes)]
		stack := fmt.Sprintf("stack-%05d", i)
		if i >= 9950 {
			stack = "shared-ambiguous"
		}
		states[i] = StateTagCandidate{
			StateResourceUID: fmt.Sprintf("tsr-%05d", i),
			StateScopeID:     fmt.Sprintf("state_snapshot:s3:scope-%03d", i%100),
			Address:          fmt.Sprintf("%s.res_%05d", rt, i),
			ResourceType:     rt,
			RawTags: map[string]any{
				"TerraformStack": stack,
				"Service":        fmt.Sprintf("svc-%05d", i%2500),
				"Environment":    "prod",
				"CostCenter":     "cc-platform",
			},
		}
	}

	clouds := make([]CloudTagCandidate, cloudCount)
	for i := 0; i < cloudCount; i++ {
		var rt string
		var stack string
		var svc string
		if i < 500 {
			rt = resourceTypes[i%len(resourceTypes)]
			stack = fmt.Sprintf("stack-%05d", i)
			svc = fmt.Sprintf("svc-%05d", i%2500)
		} else if i < 520 {
			rt = resourceTypes[i%len(resourceTypes)]
			stack = "shared-ambiguous"
			svc = fmt.Sprintf("svc-%05d", (9950+i)%2500)
		} else {
			rt = resourceTypes[i%len(resourceTypes)]
			stack = fmt.Sprintf("unmatched-%05d", i)
			svc = fmt.Sprintf("cloud-svc-%05d", i)
		}
		clouds[i] = CloudTagCandidate{
			CloudResourceUID: fmt.Sprintf("cr-%05d", i),
			ResourceType:     rt,
			Tags: map[string]string{
				"terraform-stack": stack,
				"service":         svc,
				"environment":     "PROD",
				"Owner":           "platform-team",
			},
		}
	}
	return states, clouds
}

func BenchmarkMatchStateToCloudByTags(b *testing.B) {
	states, clouds := buildTagMatcherScaleFixture()
	probe := MatchStateToCloudByTags(states, clouds)
	if probe.MatchedUnambiguous != 500 {
		b.Fatalf("fixture sanity: MatchedUnambiguous = %d, want 500", probe.MatchedUnambiguous)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		benchmarkTagMatchResultSink = MatchStateToCloudByTags(states, clouds)
	}
}
