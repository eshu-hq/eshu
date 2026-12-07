// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package v1

import "sort"

// driftAttributeAllowlist is the single source of truth for the Terraform
// state attribute paths that config-vs-state drift detection compares. It
// maps a Terraform resource type (or "data.<resource_type>" for data sources)
// to the deterministic, ordered list of explicit leaf dot-path attribute keys
// the attribute_drift classifier evaluates.
//
// Keep this list small, high-signal, and leaf-only — every entry expands both
// the false-positive surface and the satellite emission surface, and entries
// MUST name explicit non-secret scalar or primitive-slice leaf dot-paths
// (never whole composite blocks that may contain secret nested fields such as
// user_data, master_user_options, authenticate_oidc, saml_options, or
// jwt_options). Covered categories:
//
//   - storage & bucket configuration (S3 versioning, ACL, encryption)
//   - compute, launch templates & autoscaling (EC2 instance_type/ami, Lambda
//     runtime/handler/memory_size/timeout, ASG capacity/targets/launch_template
//     refs, Launch Template image/IMDS/instance-profile/SG metadata)
//   - load balancing & edge security (ALB/NLB access_logs/scheme/subnets/SGs,
//     target groups including data.aws_lb_target_group, listener rule action
//     routing and host/path conditions, WAFv2 web ACL identity/capacity/visibility)
//   - database & search engines (RDS engine/version/class, OpenSearch domain
//     endpoint/encryption/VPC/FGAC flags)
//   - IAM policy identity (assume_role_policy, policy, policy_arn)
//
// Tags are intentionally omitted here because Terraform state tags and
// tags_all flow through the dedicated terraform_state_tag_observation path.
//
// Consumers:
//   - Managed resource types (14 entries): consumed by BOTH
//     eshu-collector-terraform-state and go/internal/correlation/drift/tfconfigstate.Classify
//     (via tfconfigstate.AllowlistFor), which compares managed
//     terraform_resources config rows against state rows.
//   - Data-source entries (1 entry: "data.aws_lb_target_group"): consumed
//     exclusively by eshu-collector-terraform-state (mode == "data") for
//     cross-stack state correlation (#12307). tfconfigstate.Classify does not
//     load terraform_data_sources and therefore fires config-vs-state
//     attribute_drift only on the 14 managed resource types (tfconfigstate
//     returns nil for "data."-prefixed keys and excludes them from
//     tfconfigstate.AllowlistResourceTypes).
//   - Extracted satellites (eshu-collector-terraform-state) emit
//     allowlist-only and fail-closed across all 15 entries — a resource type
//     with no entry emits no attributes, and only the listed leaf paths are
//     emitted, re-nested in the shape the drift evidence loader flattens. The
//     satellite additionally intersects this list with its hard-sensitive deny
//     list (aws_iam_policy policy is allowlisted here but never emitted there);
//     the classifier skips absent state values, so that exclusion is a
//     documented coverage gap, not false drift.
//
// Promotion to a versioned data file lives in a follow-up ADR.
var driftAttributeAllowlist = map[string][]string{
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

// DriftAllowlistFor returns the ordered leaf dot-path drift allowlist for one
// Terraform resource type. The table carries 14 managed resource types
// (consumed by both eshu-collector-terraform-state and tfconfigstate.Classify,
// which compares managed terraform_resources config rows against state rows)
// plus 1 data-source entry ("data.aws_lb_target_group") consumed exclusively
// by eshu-collector-terraform-state (mode == "data") for cross-stack state
// correlation (#12307). For Terraform data sources (mode == "data"), callers
// MUST pass "data." + resourceType (for example, "data.aws_lb_target_group");
// bare resourceType names match managed resources (mode == "managed") only.
// tfconfigstate.Classify does not load terraform_data_sources and therefore
// fires config-vs-state attribute_drift only on the 14 managed resource types.
// Returns nil when the type has no entry — attribute_drift cannot fire for
// such resources, and satellites must emit no attributes for them.
func DriftAllowlistFor(resourceType string) []string {
	attrs, ok := driftAttributeAllowlist[resourceType]
	if !ok {
		return nil
	}
	out := make([]string, len(attrs))
	copy(out, attrs)
	return out
}

// DriftAllowlistResourceTypes returns the sorted list of resource types
// covered by the drift allowlist.
func DriftAllowlistResourceTypes() []string {
	out := make([]string, 0, len(driftAttributeAllowlist))
	for k := range driftAttributeAllowlist {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
