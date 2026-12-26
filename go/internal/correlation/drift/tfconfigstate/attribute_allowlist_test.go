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

// TestAttributeAllowlistMatchesFrozenTable locks both the 14 managed resource
// types exposed by tfconfigstate (AllowlistFor / AllowlistResourceTypes) and
// the satellite-only data.aws_lb_target_group entry on terraformstate/v1
// against a frozen literal table. Comparing against a frozen literal rather
// than only delegating back to tfstatev1 ensures any drift in the pinned
// external eshu-sdk/factschema module fails loudly in core tests.
func TestAttributeAllowlistMatchesFrozenTable(t *testing.T) {
	t.Parallel()

	wantByType := map[string][]string{
		"aws_s3_bucket": {
			"versioning.enabled",
			"acl",
			"server_side_encryption_configuration.rule.apply_server_side_encryption_by_default.sse_algorithm",
		},
		"aws_instance": {
			"instance_type",
			"ami",
		},
		"aws_db_instance": {
			"engine",
			"engine_version",
			"instance_class",
		},
		"aws_lambda_function": {
			"runtime",
			"handler",
			"memory_size",
			"timeout",
		},
		"aws_iam_role": {
			"assume_role_policy",
		},
		"aws_iam_policy": {
			"policy",
		},
		"aws_iam_role_policy_attachment": {
			"policy_arn",
		},
		"aws_autoscaling_group": {
			"arn",
			"desired_capacity",
			"health_check_type",
			"launch_template.id",
			"launch_template.version",
			"max_size",
			"min_size",
			"name",
			"name_prefix",
			"target_group_arns",
			"vpc_zone_identifier",
		},
		"aws_launch_template": {
			"arn",
			"default_version",
			"iam_instance_profile.arn",
			"iam_instance_profile.name",
			"id",
			"image_id",
			"instance_type",
			"latest_version",
			"metadata_options.http_endpoint",
			"metadata_options.http_put_response_hop_limit",
			"metadata_options.http_tokens",
			"name",
			"name_prefix",
			"vpc_security_group_ids",
		},
		"aws_lb": {
			"access_logs.bucket",
			"access_logs.enabled",
			"access_logs.prefix",
			"arn",
			"dns_name",
			"drop_invalid_header_fields",
			"id",
			"internal",
			"load_balancer_type",
			"name",
			"name_prefix",
			"security_groups",
			"subnets",
		},
		"aws_lb_target_group": {
			"arn",
			"id",
			"name",
			"name_prefix",
			"port",
			"protocol",
			"target_type",
			"vpc_id",
		},
		"aws_lb_listener_rule": {
			"action.order",
			"action.target_group_arn",
			"action.type",
			"arn",
			"condition.host_header.values",
			"condition.path_pattern.values",
			"id",
			"listener_arn",
			"priority",
		},
		"aws_wafv2_web_acl": {
			"arn",
			"capacity",
			"description",
			"id",
			"name",
			"scope",
			"visibility_config.cloudwatch_metrics_enabled",
			"visibility_config.metric_name",
			"visibility_config.sampled_requests_enabled",
		},
		"aws_opensearch_domain": {
			"advanced_security_options.anonymous_auth_enabled",
			"advanced_security_options.enabled",
			"advanced_security_options.internal_user_database_enabled",
			"arn",
			"domain_endpoint_options.enforce_https",
			"domain_endpoint_options.tls_security_policy",
			"domain_id",
			"domain_name",
			"encrypt_at_rest.enabled",
			"engine_version",
			"node_to_node_encryption.enabled",
			"vpc_options.security_group_ids",
			"vpc_options.subnet_ids",
			"vpc_options.vpc_id",
		},
	}

	wantManagedTypes := make([]string, 0, len(wantByType))
	for rt := range wantByType {
		wantManagedTypes = append(wantManagedTypes, rt)
	}
	sort.Strings(wantManagedTypes)

	if got := AllowlistResourceTypes(); !reflect.DeepEqual(got, wantManagedTypes) {
		t.Errorf("AllowlistResourceTypes() = %v, want %v", got, wantManagedTypes)
	}
	for _, rt := range wantManagedTypes {
		wantAttrs := wantByType[rt]
		if got := AllowlistFor(rt); !reflect.DeepEqual(got, wantAttrs) {
			t.Errorf("AllowlistFor(%q) = %v, want frozen %v (order-sensitive)", rt, got, wantAttrs)
		}
		if got := tfstatev1.DriftAllowlistFor(rt); !reflect.DeepEqual(got, wantAttrs) {
			t.Errorf("tfstatev1.DriftAllowlistFor(%q) = %v, want frozen %v (order-sensitive)", rt, got, wantAttrs)
		}
	}

	// data.aws_lb_target_group is consumed exclusively by
	// eshu-collector-terraform-state (mode == "data") for cross-stack state
	// correlation (#12307). tfconfigstate.Classify does not load
	// terraform_data_sources, so AllowlistFor must return nil while the
	// contracts table preserves its 7 safe metadata keys for the satellite.
	if got := AllowlistFor("data.aws_lb_target_group"); got != nil {
		t.Errorf("AllowlistFor(data.aws_lb_target_group) = %v, want nil", got)
	}
	wantDataTargetGroup := []string{"arn", "id", "name", "port", "protocol", "target_type", "vpc_id"}
	if got := tfstatev1.DriftAllowlistFor("data.aws_lb_target_group"); !reflect.DeepEqual(got, wantDataTargetGroup) {
		t.Errorf("tfstatev1.DriftAllowlistFor(data.aws_lb_target_group) = %v, want %v", got, wantDataTargetGroup)
	}
	wantContractTypes := append(append([]string(nil), wantManagedTypes...), "data.aws_lb_target_group")
	sort.Strings(wantContractTypes)
	if got := tfstatev1.DriftAllowlistResourceTypes(); !reflect.DeepEqual(got, wantContractTypes) {
		t.Errorf("tfstatev1.DriftAllowlistResourceTypes() = %v, want %v", got, wantContractTypes)
	}
}
