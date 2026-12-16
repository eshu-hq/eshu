// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

const cloudInventoryAppSyncKeyLifecyclesAttributeKey = "api_key_lifecycles"

// cloudInventoryAppSyncKeyLifecycleAttributes keeps only expiry and deletion
// timestamps from the AppSync lifecycle summary. It drops identifiers,
// descriptions, and every other nested value even if malformed input contains
// them.
func cloudInventoryAppSyncKeyLifecycleAttributes(raw any) []map[string]string {
	elements, ok := raw.([]any)
	if !ok || len(elements) == 0 {
		return nil
	}
	type lifecycle struct {
		attributes map[string]string
		expires    time.Time
		deletes    time.Time
	}
	ordered := make([]lifecycle, 0, len(elements))
	for _, element := range elements {
		item, ok := element.(map[string]any)
		if !ok {
			continue
		}
		attributes := map[string]string{}
		var expires, deletes time.Time
		for _, key := range []string{"expires", "deletes"} {
			value, ok := item[key].(string)
			if !ok || strings.TrimSpace(value) == "" {
				continue
			}
			parsed, err := time.Parse(time.RFC3339, value)
			if err != nil {
				continue
			}
			attributes[key] = parsed.UTC().Format(time.RFC3339)
			if key == "expires" {
				expires = parsed
			} else {
				deletes = parsed
			}
		}
		if len(attributes) == 0 {
			continue
		}
		ordered = append(ordered, lifecycle{attributes: attributes, expires: expires, deletes: deletes})
	}
	sort.Slice(ordered, func(i, j int) bool {
		if !ordered[i].expires.Equal(ordered[j].expires) {
			return ordered[i].expires.Before(ordered[j].expires)
		}
		return ordered[i].deletes.Before(ordered[j].deletes)
	})
	if len(ordered) == 0 {
		return nil
	}
	result := make([]map[string]string, 0, len(ordered))
	for _, item := range ordered {
		result = append(result, item.attributes)
	}
	return result
}

// extractAllowlistedCloudResourceAttributes projects a strictly non-secret,
// per-resource-type allowlist of scalar attributes from a provider fact's
// attributes map. Every unlisted key (environment, tags, role_arn, kms_key_id,
// vpc_config, network_interfaces, secrets, user_data, etc.) is dropped.
func extractAllowlistedCloudResourceAttributes(resourceType string, raw map[string]any) map[string]any {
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

func mergeGraphCloudResourceAttributes(resourceType string, graphRow map[string]any, base map[string]any) map[string]any {
	merged := map[string]any{}
	for k, v := range base {
		merged[k] = v
	}
	setIfAbsent := func(attrKey, graphKey string) {
		if _, exists := merged[attrKey]; !exists {
			if v := StringVal(graphRow, graphKey); v != "" {
				merged[attrKey] = v
			}
		}
	}
	switch strings.TrimSpace(resourceType) {
	case "aws_ec2_instance":
		setIfAbsent("ami_id", "ami_id")
		setIfAbsent("display_name", "display_name")
		setIfAbsent("launch_template_id", "launch_template_id")
		setIfAbsent("autoscaling_group_name", "autoscaling_group_name")
	case "aws_rds_db_instance", "aws_rds_db_cluster":
		setIfAbsent("engine", "rds_engine")
		if _, exists := merged["multi_az"]; !exists {
			if b, ok := graphRow["rds_multi_az"].(bool); ok {
				merged["multi_az"] = b
			}
		}
	case "aws_lambda_function", "lambda.function":
		setIfAbsent("image_uri", "running_image_ref")
	}
	if len(merged) == 0 {
		return nil
	}
	return merged
}

type cloudResourceEnrichTarget struct {
	UID               string
	ResourceType      string
	SourceFactID      string
	ARN               string
	OwnerOrigin       string
	OwnerRepo         string
	OwnerStateAddress string
}

func loadCloudResourceEnrichmentTargets(
	ctx context.Context,
	queryer db.Queryer,
	uids []string,
) (map[string]cloudResourceEnrichTarget, []string, []string, error) {
	rows, err := queryer.QueryContext(ctx, `
SELECT owner.uid,
       COALESCE(owner.winning_row->>'resource_type', ''),
       COALESCE(owner.winning_row->>'source_fact_id', ''),
       COALESCE(`+cloudResourceOwnerRawIdentityExpr+`, ''),
       COALESCE(owner.winning_row->>'management_origin', ''),
       COALESCE(owner.winning_row->>'owning_repo_id', ''),
       COALESCE(owner.winning_row->>'terraform_state_address', '')
FROM graph_node_owner AS owner
WHERE owner.uid = ANY($1::text[])`, uids)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("load cloud resource enrichment targets: %w", err)
	}
	defer func() { _ = rows.Close() }()

	targets := make(map[string]cloudResourceEnrichTarget, len(uids))
	var sourceFactIDs, arns []string
	seenSrc := map[string]struct{}{}
	seenARN := map[string]struct{}{}
	for rows.Next() {
		var t cloudResourceEnrichTarget
		if err := rows.Scan(&t.UID, &t.ResourceType, &t.SourceFactID, &t.ARN, &t.OwnerOrigin, &t.OwnerRepo, &t.OwnerStateAddress); err != nil {
			return nil, nil, nil, fmt.Errorf("scan cloud resource enrichment target: %w", err)
		}
		targets[t.UID] = t
		if sf := strings.TrimSpace(t.SourceFactID); sf != "" {
			if _, ok := seenSrc[sf]; !ok {
				seenSrc[sf] = struct{}{}
				sourceFactIDs = append(sourceFactIDs, sf)
			}
		}
		if arn := strings.TrimSpace(t.ARN); arn != "" {
			if _, ok := seenARN[arn]; !ok {
				seenARN[arn] = struct{}{}
				arns = append(arns, arn)
			}
		}
	}
	return targets, sourceFactIDs, arns, rows.Err()
}
