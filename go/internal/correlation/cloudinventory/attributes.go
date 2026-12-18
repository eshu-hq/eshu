// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudinventory

import (
	"slices"
	"strings"
)

// allowlistedCloudResourceAttributeKeys maps every strictly non-secret,
// filterable cloud resource attribute key to whether its persisted JSONB value
// is boolean (true) or string (false). Kept in lockstep with
// ExtractAllowlistedCloudResourceAttributes.
var allowlistedCloudResourceAttributeKeys = map[string]bool{
	"ami_creation_date":       false,
	"ami_description":         false,
	"ami_id":                  false,
	"ami_name":                false,
	"ami_owner_id":            false,
	"ami_platform_details":    false,
	"architecture":            false,
	"autoscaling_group_name":  false,
	"block_public_access_all": true,
	"cluster_arn":             false,
	"display_name":            false,
	"encryption":              false,
	"engine":                  false,
	"engine_version":          false,
	"image_uri":               false,
	"instance_type":           false,
	"launch_template_id":      false,
	"launch_type":             false,
	"multi_az":                true,
	"package_type":            false,
	"platform":                false,
	"platform_details":        false,
	"runtime":                 false,
	"subnet_id":               false,
	"task_definition_arn":     false,
	"versioning_status":       false,
	"vpc_id":                  false,
}

// allowlistedCloudResourceTypes lists the resource_type literals for which
// ExtractAllowlistedCloudResourceAttributes can project non-empty attributes.
var allowlistedCloudResourceTypes = []string{
	"aws_ami",
	"aws_ec2_ami",
	"aws_ec2_instance",
	"aws_ecs_service",
	"aws_ecs_task",
	"aws_lambda_function",
	"aws_rds_db_cluster",
	"aws_rds_db_instance",
	"aws_s3_bucket",
	"ecs.service",
	"ecs.task",
	"lambda.function",
}

// AllowlistedCloudResourceResourceTypes returns a sorted copy of the resource
// types whose provider facts carry allowlisted non-secret attributes.
func AllowlistedCloudResourceResourceTypes() []string {
	return slices.Clone(allowlistedCloudResourceTypes)
}

// AllowlistedCloudResourceAttributeKeys returns a sorted slice of every
// allowlisted non-secret cloud resource attribute key.
func AllowlistedCloudResourceAttributeKeys() []string {
	keys := make([]string, 0, len(allowlistedCloudResourceAttributeKeys))
	for key := range allowlistedCloudResourceAttributeKeys {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

// IsAllowlistedCloudResourceAttributeKey reports whether key belongs to the
// closed non-secret cloud resource attribute allowlist.
func IsAllowlistedCloudResourceAttributeKey(key string) bool {
	_, ok := allowlistedCloudResourceAttributeKeys[key]
	return ok
}

// IsAllowlistedCloudResourceBoolAttributeKey reports whether key is an
// allowlisted cloud resource attribute whose persisted JSONB value is boolean.
func IsAllowlistedCloudResourceBoolAttributeKey(key string) bool {
	return allowlistedCloudResourceAttributeKeys[key]
}

// ExtractAllowlistedCloudResourceAttributes projects a strictly non-secret,
// per-resource-type allowlist of scalar attributes from a provider fact's
// attributes map. Every unlisted key (environment, tags, role_arn, kms_key_id,
// vpc_config, network_interfaces, secrets, user_data, etc.) is dropped.
func ExtractAllowlistedCloudResourceAttributes(resourceType string, raw map[string]any) map[string]any {
	if len(raw) == 0 {
		return nil
	}
	out := map[string]any{}
	copyString := func(key string) {
		if s, ok := raw[key].(string); ok {
			if trimmed := strings.TrimSpace(s); trimmed != "" {
				out[key] = trimmed
			}
		}
	}
	copyBool := func(key string) {
		if b, ok := raw[key].(bool); ok {
			out[key] = b
		}
	}

	switch strings.TrimSpace(resourceType) {
	case "aws_ec2_instance":
		for _, k := range []string{
			"instance_type", "vpc_id", "ami_id", "subnet_id",
			"display_name", "launch_template_id", "autoscaling_group_name",
			"platform", "platform_details", "architecture",
			"ami_name", "ami_description", "ami_creation_date", "ami_owner_id", "ami_platform_details",
		} {
			copyString(k)
		}
	case "aws_ami", "aws_ec2_ami":
		for _, k := range []string{
			"display_name", "platform", "platform_details", "architecture",
			"ami_name", "ami_description", "ami_creation_date", "ami_owner_id", "ami_platform_details",
		} {
			copyString(k)
		}
	case "aws_rds_db_instance", "aws_rds_db_cluster":
		copyString("engine")
		copyString("engine_version")
		copyString("vpc_id")
		copyBool("multi_az")
	case "aws_s3_bucket":
		copyString("versioning_status")
		if b, ok := raw["block_public_access_all"].(bool); ok {
			out["block_public_access_all"] = b
		} else if b, ok := raw["block_public_access_all_enabled"].(bool); ok {
			out["block_public_access_all"] = b
		} else if b, ok := deriveS3BlockPublicAccessAll(raw); ok {
			out["block_public_access_all"] = b
		}
		if enc := deriveS3Encryption(raw); enc != "" {
			out["encryption"] = enc
		}
	case "aws_ecs_service", "aws_ecs_task", "ecs.service", "ecs.task":
		copyString("cluster_arn")
		copyString("launch_type")
		copyString("task_definition_arn")
	case "aws_lambda_function", "lambda.function":
		copyString("runtime")
		copyString("package_type")
		copyString("vpc_id")
		if _, hasVPC := out["vpc_id"]; !hasVPC {
			if vpcCfg, ok := raw["vpc_config"].(map[string]any); ok {
				if s, ok := vpcCfg["vpc_id"].(string); ok {
					if trimmed := strings.TrimSpace(s); trimmed != "" {
						out["vpc_id"] = trimmed
					}
				}
			}
		}
		copyString("image_uri")
	default:
		return nil
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func deriveS3BlockPublicAccessAll(raw map[string]any) (bool, bool) {
	all := true
	for _, key := range []string{"block_public_acls", "ignore_public_acls", "block_public_policy", "restrict_public_buckets"} {
		b, ok := raw[key].(bool)
		if !ok {
			return false, false
		}
		all = all && b
	}
	return all, true
}

func deriveS3Encryption(raw map[string]any) string {
	if s, ok := raw["encryption"].(string); ok {
		if trimmed := strings.TrimSpace(s); trimmed != "" {
			return trimmed
		}
	}
	for _, key := range []string{"default_encryption_algorithms", "encryption_algorithms"} {
		if vals := nonEmptyStringsFromAny(raw[key]); len(vals) > 0 {
			return strings.Join(vals, ",")
		}
	}
	return ""
}

func nonEmptyStringsFromAny(raw any) []string {
	var out []string
	switch typed := raw.(type) {
	case []string:
		for _, s := range typed {
			if t := strings.TrimSpace(s); t != "" {
				out = append(out, t)
			}
		}
	case []any:
		for _, item := range typed {
			if s, ok := item.(string); ok {
				if t := strings.TrimSpace(s); t != "" {
					out = append(out, t)
				}
			}
		}
	}
	return out
}
