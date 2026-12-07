// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfconfigstate

import "testing"

// TestClassifyExpandedAllowlistAttributeDrift covers positive, negative, and
// ambiguous Classify outcomes on the newly allowlisted resource types plus
// confirms data-source keys stay silent in config-vs-state drift.
func TestClassifyExpandedAllowlistAttributeDrift(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		config *ResourceRow
		state  *ResourceRow
		want   DriftKind
	}{
		{
			name: "positive_aws_lb_internal_differs",
			config: &ResourceRow{
				Address:      "aws_lb.ingress",
				ResourceType: "aws_lb",
				Attributes:   map[string]string{"internal": "true"},
			},
			state: &ResourceRow{
				Address:      "aws_lb.ingress",
				ResourceType: "aws_lb",
				Attributes:   map[string]string{"internal": "false"},
			},
			want: DriftKindAttributeDrift,
		},
		{
			name: "positive_aws_launch_template_imds_http_tokens_differs",
			config: &ResourceRow{
				Address:      "aws_launch_template.app",
				ResourceType: "aws_launch_template",
				Attributes:   map[string]string{"metadata_options.http_tokens": "required"},
			},
			state: &ResourceRow{
				Address:      "aws_launch_template.app",
				ResourceType: "aws_launch_template",
				Attributes:   map[string]string{"metadata_options.http_tokens": "optional"},
			},
			want: DriftKindAttributeDrift,
		},
		{
			name: "negative_aws_lb_allowlisted_leaves_match",
			config: &ResourceRow{
				Address:      "aws_lb.ingress",
				ResourceType: "aws_lb",
				Attributes: map[string]string{
					"internal":                   "true",
					"load_balancer_type":         "application",
					"drop_invalid_header_fields": "true",
				},
			},
			state: &ResourceRow{
				Address:      "aws_lb.ingress",
				ResourceType: "aws_lb",
				Attributes: map[string]string{
					"internal":                   "true",
					"load_balancer_type":         "application",
					"drop_invalid_header_fields": "true",
				},
			},
			want: "",
		},
		{
			name: "negative_aws_opensearch_domain_security_leaves_match",
			config: &ResourceRow{
				Address:      "aws_opensearch_domain.search",
				ResourceType: "aws_opensearch_domain",
				Attributes: map[string]string{
					"advanced_security_options.enabled": "true",
					"encrypt_at_rest.enabled":           "true",
				},
			},
			state: &ResourceRow{
				Address:      "aws_opensearch_domain.search",
				ResourceType: "aws_opensearch_domain",
				Attributes: map[string]string{
					"advanced_security_options.enabled": "true",
					"encrypt_at_rest.enabled":           "true",
				},
			},
			want: "",
		},
		{
			name: "ambiguous_aws_lb_listener_rule_repeated_block_and_list_unknown_suppressed",
			config: &ResourceRow{
				Address:      "aws_lb_listener_rule.api",
				ResourceType: "aws_lb_listener_rule",
				Attributes: map[string]string{
					"action.target_group_arn":       "aws_lb_target_group.api.arn",
					"condition.path_pattern.values": "var.api_paths",
					"priority":                      "100",
				},
				UnknownAttributes: map[string]bool{
					"action.target_group_arn":       true,
					"condition.path_pattern.values": true,
				},
			},
			state: &ResourceRow{
				Address:      "aws_lb_listener_rule.api",
				ResourceType: "aws_lb_listener_rule",
				Attributes: map[string]string{
					"action.target_group_arn":       "arn:aws:elasticloadbalancing:us-east-1:123456789012:targetgroup/api/abc123",
					"condition.path_pattern.values": `["/api/*"]`,
					"priority":                      "100",
				},
			},
			want: "",
		},
		{
			name: "ambiguous_aws_launch_template_vpc_security_group_ids_unknown_suppressed",
			config: &ResourceRow{
				Address:      "aws_launch_template.app",
				ResourceType: "aws_launch_template",
				Attributes: map[string]string{
					"vpc_security_group_ids": "local.app_sg_ids",
					"instance_type":          "m6i.large",
				},
				UnknownAttributes: map[string]bool{
					"vpc_security_group_ids": true,
				},
			},
			state: &ResourceRow{
				Address:      "aws_launch_template.app",
				ResourceType: "aws_launch_template",
				Attributes: map[string]string{
					"vpc_security_group_ids": `["sg-0123456789abcdef0"]`,
					"instance_type":          "m6i.large",
				},
			},
			want: "",
		},
		{
			name: "data_source_not_evaluated_by_managed_config_state_classifier",
			config: &ResourceRow{
				Address:      "data.aws_lb_target_group.shared",
				ResourceType: "data.aws_lb_target_group",
				Attributes:   map[string]string{"port": "80"},
			},
			state: &ResourceRow{
				Address:      "data.aws_lb_target_group.shared",
				ResourceType: "data.aws_lb_target_group",
				Attributes:   map[string]string{"port": "443"},
			},
			want: "",
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := Classify(tc.config, tc.state, nil)
			if got != tc.want {
				t.Fatalf("Classify() = %q, want %q", got, tc.want)
			}
		})
	}
}
