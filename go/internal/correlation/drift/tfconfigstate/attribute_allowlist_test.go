// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfconfigstate

import (
	"reflect"
	"sort"
	"strings"
	"testing"

	tfstatev1 "github.com/eshu-hq/eshu-sdk/factschema/terraformstate/v1"
)

func TestAttributeAllowlistIsNonEmpty(t *testing.T) {
	t.Parallel()

	types := AllowlistResourceTypes()
	if len(types) == 0 {
		t.Fatal("AllowlistResourceTypes() is empty, want non-empty seed")
	}
	if len(types) < 5 {
		t.Fatalf("AllowlistResourceTypes() = %d, want >= 5 seed entries", len(types))
	}
}

func TestAttributeAllowlistResourceTypesAreSorted(t *testing.T) {
	t.Parallel()

	types := AllowlistResourceTypes()
	if !sort.StringsAreSorted(types) {
		t.Fatalf("AllowlistResourceTypes() = %v, want sorted", types)
	}
}

func TestAttributeAllowlistHasNoDuplicateAttributes(t *testing.T) {
	t.Parallel()

	for _, rt := range AllowlistResourceTypes() {
		attrs := AllowlistFor(rt)
		seen := map[string]struct{}{}
		for _, a := range attrs {
			if strings.TrimSpace(a) == "" {
				t.Fatalf("AllowlistFor(%q) contains a blank attribute", rt)
			}
			if _, ok := seen[a]; ok {
				t.Fatalf("AllowlistFor(%q) contains duplicate attribute %q", rt, a)
			}
			seen[a] = struct{}{}
		}
	}
}

func TestAllowlistForUnknownTypeReturnsNil(t *testing.T) {
	t.Parallel()

	if got := AllowlistFor("aws_made_up_thing"); got != nil {
		t.Fatalf("AllowlistFor(unknown) = %v, want nil", got)
	}
}

func TestAllowlistForReturnsCopy(t *testing.T) {
	t.Parallel()

	got := AllowlistFor("aws_s3_bucket")
	if len(got) == 0 {
		t.Fatal("AllowlistFor(aws_s3_bucket) = empty, want non-empty")
	}
	got[0] = "MUTATED"

	again := AllowlistFor("aws_s3_bucket")
	if again[0] == "MUTATED" {
		t.Fatal("AllowlistFor returned a shared slice; mutation leaked across calls")
	}
}

func TestAttributeAllowlistCoversV1Surface(t *testing.T) {
	t.Parallel()

	expectations := map[string][]string{
		"aws_s3_bucket": {
			"acl",
			"versioning.enabled",
			"server_side_encryption_configuration.rule.apply_server_side_encryption_by_default.sse_algorithm",
		},
		"aws_instance":                   {"instance_type", "ami"},
		"aws_lambda_function":            {"runtime", "handler", "memory_size", "timeout"},
		"aws_db_instance":                {"engine", "engine_version", "instance_class"},
		"aws_iam_role":                   {"assume_role_policy"},
		"aws_iam_policy":                 {"policy"},
		"aws_iam_role_policy_attachment": {"policy_arn"},
	}

	for resourceType, want := range expectations {
		got := AllowlistFor(resourceType)
		gotSet := make(map[string]struct{}, len(got))
		for _, a := range got {
			gotSet[a] = struct{}{}
		}
		for _, attr := range want {
			if _, ok := gotSet[attr]; !ok {
				t.Errorf("AllowlistFor(%q) missing %q; have %v", resourceType, attr, got)
			}
		}
	}
}

// TestAttributeAllowlistMatchesContractsTable locks the classifier table
// byte-for-byte to the contracts-owned drift allowlist
// (github.com/eshu-hq/eshu-sdk/factschema/terraformstate/v1
// DriftAllowlistFor / DriftAllowlistResourceTypes). Any divergence on either
// side fails here first so the handoff cannot silently skew what drift can
// fire versus what satellites may emit.
func TestAttributeAllowlistMatchesContractsTable(t *testing.T) {
	t.Parallel()

	wantTypes := []string{
		"aws_autoscaling_group",
		"aws_db_instance",
		"aws_iam_policy",
		"aws_iam_role",
		"aws_iam_role_policy_attachment",
		"aws_instance",
		"aws_lambda_function",
		"aws_launch_template",
		"aws_lb",
		"aws_lb_listener_rule",
		"aws_lb_target_group",
		"aws_opensearch_domain",
		"aws_s3_bucket",
		"aws_wafv2_web_acl",
		"data.aws_lb_target_group",
	}
	if got := AllowlistResourceTypes(); !reflect.DeepEqual(got, wantTypes) {
		t.Errorf("AllowlistResourceTypes() = %v, want %v", got, wantTypes)
	}
	if got, want := AllowlistResourceTypes(), tfstatev1.DriftAllowlistResourceTypes(); !reflect.DeepEqual(got, want) {
		t.Errorf("AllowlistResourceTypes() = %v, want contracts DriftAllowlistResourceTypes() %v", got, want)
	}
	for _, resourceType := range tfstatev1.DriftAllowlistResourceTypes() {
		wantAttrs := tfstatev1.DriftAllowlistFor(resourceType)
		if got := AllowlistFor(resourceType); !reflect.DeepEqual(got, wantAttrs) {
			t.Errorf("AllowlistFor(%q) = %v, want contracts DriftAllowlistFor %v (order-sensitive)", resourceType, got, wantAttrs)
		}
	}
}
