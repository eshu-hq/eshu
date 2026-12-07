// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package v1

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// TestDriftAllowlistContent locks the allowlist surface the host classifier
// and the extracted satellites share. Any addition or removal changes what
// drift can fire and what satellites may emit, so it must be a deliberate,
// reviewed edit to this table — not a silent drift of the map.
func TestDriftAllowlistContent(t *testing.T) {
	t.Parallel()

	want := map[string][]string{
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
		"data.aws_lb_target_group": {
			"arn",
			"id",
			"name",
			"port",
			"protocol",
			"target_type",
			"vpc_id",
		},
	}
	if !reflect.DeepEqual(driftAttributeAllowlist, want) {
		t.Fatalf("driftAttributeAllowlist = %#v, want %#v", driftAttributeAllowlist, want)
	}
	if got := DriftAllowlistResourceTypes(); !reflect.DeepEqual(got, []string{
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
	}) {
		t.Fatalf("DriftAllowlistResourceTypes() = %v, want sorted coverage", got)
	}
	if got := DriftAllowlistFor("aws_made_up_thing"); got != nil {
		t.Fatalf("DriftAllowlistFor(unknown) = %v, want nil", got)
	}
	for resourceType := range want {
		got := DriftAllowlistFor(resourceType)
		if !reflect.DeepEqual(got, want[resourceType]) {
			t.Fatalf("DriftAllowlistFor(%q) = %v, want %v", resourceType, got, want[resourceType])
		}
		got[0] = "mutated"
		if driftAttributeAllowlist[resourceType][0] == "mutated" {
			t.Fatalf("DriftAllowlistFor(%q) must return a copy: caller mutated the shared table", resourceType)
		}
	}
}

// TestDriftAllowlistExcludesSecretKeys ensures sensitive Terraform state keys
// and secret-bearing composite blocks never enter any drift allowlist entry,
// and verifies via dot-path traversal that secrets nested inside synthetic
// Terraform state objects are never extracted by allowlisted paths.
func TestDriftAllowlistExcludesSecretKeys(t *testing.T) {
	t.Parallel()

	forbiddenExactCompositeBlocks := map[string]struct{}{
		"advanced_security_options": {},
		"action":                    {},
		"default_action":            {},
		"default_action.allow":      {},
		"default_action.block":      {},
		"master_user_options":       {},
		"authenticate_oidc":         {},
		"saml_options":              {},
		"jwt_options":               {},
	}
	forbiddenSecretSubblocks := []string{
		"master_user_options",
		"authenticate_oidc",
		"saml_options",
		"jwt_options",
	}
	forbiddenSubstrings := []string{
		"password",
		"secret",
		"token",
		"private_key",
		"user_data",
		"credential",
	}
	// Explicit exceptions for non-secret configuration enums/booleans whose
	// Terraform attribute names contain a substring that overlaps a secret
	// token name:
	//   - metadata_options.http_tokens: IMDSv2 mode ("optional" | "required").
	//   - advanced_security_options.internal_user_database_enabled: boolean
	//     toggle whose "user_database" spelling overlaps "user_data".
	allowedNonSecretSubstringMatches := map[[2]string]struct{}{
		{"aws_launch_template:metadata_options.http_tokens", "token"}:                                   {},
		{"aws_opensearch_domain:advanced_security_options.internal_user_database_enabled", "user_data"}: {},
	}

	for _, resourceType := range DriftAllowlistResourceTypes() {
		for _, attr := range DriftAllowlistFor(resourceType) {
			lower := strings.ToLower(attr)
			if _, banned := forbiddenExactCompositeBlocks[lower]; banned {
				t.Errorf("drift allowlist %q contains forbidden composite block %q", resourceType, attr)
			}
			for _, seg := range strings.Split(lower, ".") {
				for _, subblock := range forbiddenSecretSubblocks {
					if seg == subblock {
						t.Errorf("drift allowlist %q contains forbidden secret sub-block %q in %q", resourceType, subblock, attr)
					}
				}
			}
			for _, forbidden := range forbiddenSubstrings {
				if !strings.Contains(lower, forbidden) {
					continue
				}
				if _, ok := allowedNonSecretSubstringMatches[[2]string{resourceType + ":" + lower, forbidden}]; ok {
					continue
				}
				t.Errorf("drift allowlist %q contains forbidden secret-like attribute %q (matched %q)", resourceType, attr, forbidden)
			}
		}
	}

	t.Run("dot-path traversal extracts safe leaves and omits nested secrets", func(t *testing.T) {
		cases := []struct {
			resourceType string
			state        map[string]any
			wantPresent  map[string]any
			forbidden    []string
		}{
			{
				resourceType: "aws_opensearch_domain",
				state: map[string]any{
					"domain_name": "prod-search",
					"advanced_security_options": []any{
						map[string]any{
							"enabled":                        true,
							"anonymous_auth_enabled":         false,
							"internal_user_database_enabled": true,
							"master_user_options": []any{
								map[string]any{
									"master_user_name":     "admin",
									"master_user_password": "s3cr3t-opensearch-password",
								},
							},
							"saml_options": []any{
								map[string]any{"idp": map[string]any{"metadata_content": "saml-secret-xml"}},
							},
							"jwt_options": []any{
								map[string]any{"public_key": "jwt-secret-key"},
							},
						},
					},
				},
				wantPresent: map[string]any{
					"domain_name":                                      "prod-search",
					"advanced_security_options.enabled":                true,
					"advanced_security_options.anonymous_auth_enabled": false,
				},
				forbidden: []string{"s3cr3t-opensearch-password", "saml-secret-xml", "jwt-secret-key"},
			},
			{
				resourceType: "aws_lb_listener_rule",
				state: map[string]any{
					"id":           "rule-123",
					"listener_arn": "arn:aws:elasticloadbalancing:us-east-1:1:listener/app/a/1/2",
					"action": []any{
						map[string]any{
							"order":            float64(1),
							"type":             "forward",
							"target_group_arn": "arn:aws:elasticloadbalancing:us-east-1:1:targetgroup/tg/1",
							"authenticate_oidc": []any{
								map[string]any{
									"client_id":     "oidc-client",
									"client_secret": "oidc-secret-value",
								},
							},
						},
					},
				},
				wantPresent: map[string]any{
					"id":                      "rule-123",
					"action.type":             "forward",
					"action.target_group_arn": "arn:aws:elasticloadbalancing:us-east-1:1:targetgroup/tg/1",
				},
				forbidden: []string{"oidc-secret-value"},
			},
			{
				resourceType: "aws_launch_template",
				state: map[string]any{
					"id":            "lt-123",
					"instance_type": "m6i.large",
					"user_data":     "base64secret-bootstrap-script",
					"metadata_options": []any{
						map[string]any{
							"http_endpoint":               "enabled",
							"http_put_response_hop_limit": float64(1),
							"http_tokens":                 "required",
						},
					},
				},
				wantPresent: map[string]any{
					"id":                           "lt-123",
					"metadata_options.http_tokens": "required",
				},
				forbidden: []string{"base64secret-bootstrap-script"},
			},
		}

		for _, tc := range cases {
			extracted := make(map[string]any)
			for _, path := range DriftAllowlistFor(tc.resourceType) {
				if val, ok := lookupAttributePath(tc.state, path); ok {
					extracted[path] = val
				}
			}
			for path, wantVal := range tc.wantPresent {
				gotVal, ok := extracted[path]
				if !ok || !reflect.DeepEqual(gotVal, wantVal) {
					t.Errorf("%s: extracted[%q] = (%#v, %v), want (%#v, true)", tc.resourceType, path, gotVal, ok, wantVal)
				}
			}
			serialized := fmt.Sprintf("%#v", extracted)
			for _, secret := range tc.forbidden {
				if strings.Contains(serialized, secret) {
					t.Errorf("%s: extracted allowlisted attributes leaked secret %q: %s", tc.resourceType, secret, serialized)
				}
			}
		}
	})
}

// lookupAttributePath mirrors the satellite's dot-path traversal across nested
// Terraform state maps and singleton block arrays.
func lookupAttributePath(attrs map[string]any, dotPath string) (any, bool) {
	var cur any = attrs
	for _, seg := range strings.Split(dotPath, ".") {
		for {
			slice, isSlice := cur.([]any)
			if !isSlice || len(slice) == 0 {
				break
			}
			if _, isMap := slice[0].(map[string]any); !isMap {
				break
			}
			cur = slice[0]
		}
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		next, exists := m[seg]
		if !exists {
			return nil, false
		}
		cur = next
	}
	return cur, true
}
