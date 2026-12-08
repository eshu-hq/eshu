// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package infra

import (
	"slices"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

func ingestIaCRow(ensure func(kind, uid string) *itemBuilder, row map[string]any) {
	hopType := querycontract.FirstNonEmptyString(querycontract.StringVal(row, "hop_type"), "iac_state_apply")
	stateUID := querycontract.StringVal(row, "state_uid")
	tfName := querycontract.StringVal(row, "tf_resource_name")
	tfPath := querycontract.StringVal(row, "tf_resource_path")
	backendUID := querycontract.StringVal(row, "backend_uid")
	backendKind := querycontract.StringVal(row, "backend_kind")
	backendPath := querycontract.StringVal(row, "backend_path")

	if stateUID != "" {
		sb := ensure(KindTerraformStateResource, stateUID)
		addr := querycontract.FirstNonEmptyString(querycontract.StringVal(row, "state_address"), querycontract.StringVal(row, "state_name"), stateUID)
		sb.setIfNonEmpty("address", addr)
		sb.setIfNonEmpty("name", querycontract.FirstNonEmptyString(querycontract.StringVal(row, "state_name"), addr))
		sb.setIfNonEmpty("resource_type", querycontract.StringVal(row, "state_type"))
		sb.setIfNonEmpty("provider", normalizeProvider(querycontract.StringVal(row, "state_provider"), querycontract.StringVal(row, "state_type")))
		sb.setIfNonEmpty("lineage", querycontract.StringVal(row, "state_lineage"))
		sb.setIfNonEmpty("scope_id", querycontract.StringVal(row, "state_scope_id"))
		sb.setIfNonEmpty("config_repo_id", querycontract.StringVal(row, "state_config_repo_id"))
		sb.setIfNonEmpty("backend_kind", backendKind)
		sb.setIfNonEmpty("backend_uid", backendUID)
		sb.addHop(hopType)
		sb.addPath(hopType+":"+tfName+":"+backendUID+":"+stateUID, map[string]any{
			"hop_type":               hopType,
			"id":                     stateUID,
			"terraform_resource":     tfName,
			"terraform_file_path":    tfPath,
			"terraform_backend_uid":  backendUID,
			"terraform_backend_kind": backendKind,
			"terraform_backend_path": backendPath,
		})
	}

	if cb := upsertCloudFromRow(ensure, row); cb != nil {
		cb.addHop(hopType)
		cb.setIfNonEmpty("terraform_state_address", querycontract.StringVal(row, "state_address"))
		cb.addPath(hopType+":"+stateUID+":"+cb.uid, map[string]any{
			"hop_type":                hopType,
			"id":                      stateUID,
			"terraform_resource":      tfName,
			"terraform_file_path":     tfPath,
			"terraform_backend_uid":   backendUID,
			"terraform_backend_path":  backendPath,
			"terraform_state_uid":     stateUID,
			"terraform_state_address": querycontract.StringVal(row, "state_address"),
		})
	}
}

func ingestImageRow(ensure func(kind, uid string) *itemBuilder, row map[string]any) {
	cb := upsertCloudFromRow(ensure, row)
	if cb == nil {
		return
	}
	hopType := querycontract.FirstNonEmptyString(querycontract.StringVal(row, "hop_type"), "image_runtime_build")
	imgUID := querycontract.StringVal(row, "image_uid")
	instEnv := querycontract.StringVal(row, "instance_env")
	instUID := querycontract.StringVal(row, "instance_uid")
	cb.addHop(hopType)
	cb.addEnv(instEnv)
	cb.setIfNonEmpty("running_image_ref", querycontract.StringVal(row, "image_ref"))
	cb.setIfNonEmpty("running_image_digest", querycontract.StringVal(row, "image_digest"))
	cb.setIfNonEmpty("workload_id", querycontract.StringVal(row, "workload_id"))
	cb.addPath(hopType+":"+imgUID+":"+instUID+":"+cb.uid, map[string]any{
		"hop_type":               hopType,
		"id":                     imgUID,
		"image_uid":              imgUID,
		"image_digest":           querycontract.StringVal(row, "image_digest"),
		"image_ref":              querycontract.StringVal(row, "image_ref"),
		"workload_instance_uid":  instUID,
		"workload_instance_name": querycontract.StringVal(row, "instance_name"),
		"workload_id":            querycontract.StringVal(row, "workload_id"),
		"workload_name":          querycontract.StringVal(row, "workload_name"),
	})
}

func ingestWorkloadRow(ensure func(kind, uid string) *itemBuilder, row map[string]any) {
	cb := upsertCloudFromRow(ensure, row)
	if cb == nil {
		return
	}
	hopType := querycontract.FirstNonEmptyString(querycontract.StringVal(row, "hop_type"), "workload_instance_use")
	instUID := querycontract.StringVal(row, "instance_uid")
	workloadID := querycontract.StringVal(row, "workload_id")
	cb.addHop(hopType)
	cb.addEnv(querycontract.StringVal(row, "instance_env"))
	cb.setIfNonEmpty("workload_id", workloadID)
	cb.setIfNonEmpty("service_name", querycontract.StringVal(row, "workload_name"))
	cb.addPath(hopType+":"+workloadID+":"+instUID+":"+cb.uid, map[string]any{
		"hop_type":               hopType,
		"id":                     instUID,
		"workload_id":            workloadID,
		"workload_name":          querycontract.StringVal(row, "workload_name"),
		"workload_instance_uid":  instUID,
		"workload_instance_name": querycontract.StringVal(row, "instance_name"),
		"environment":            querycontract.StringVal(row, "instance_env"),
	})
}

func ingestDNSRow(ensure func(kind, uid string) *itemBuilder, cloudBuilders map[string]*itemBuilder, row map[string]any) {
	dnsUID := querycontract.StringVal(row, "dns_uid")
	if dnsUID == "" {
		return
	}
	hopType := querycontract.FirstNonEmptyString(querycontract.StringVal(row, "hop_type"), "dns_routes_to")
	db := ensure(KindDNSRecord, dnsUID)
	recName := querycontract.StringVal(row, "dns_name")
	recType := querycontract.StringVal(row, "dns_record_type")
	provider := normalizeProvider(querycontract.StringVal(row, "dns_provider"), recType)
	db.setIfNonEmpty("name", recName)
	db.setIfNonEmpty("record_name", recName)
	db.setIfNonEmpty("normalized_record_name", querycontract.StringVal(row, "dns_normalized"))
	db.setIfNonEmpty("record_type", recType)
	db.setIfNonEmpty("resource_type", recType)
	db.setIfNonEmpty("provider", provider)
	db.setIfNonEmpty("account_id", querycontract.StringVal(row, "dns_account_id"))
	db.setIfNonEmpty("region", querycontract.StringVal(row, "dns_region"))
	db.setIfNonEmpty("hosted_zone_id", querycontract.StringVal(row, "dns_hosted_zone_id"))
	db.setIfNonEmpty("hosted_zone_name", querycontract.StringVal(row, "dns_hosted_zone_name"))
	db.setIfNonEmpty("alias_target_dns_name", querycontract.StringVal(row, "dns_alias_target"))
	db.setIfNonEmpty("target_cloud_resource_uid", querycontract.StringVal(row, "dns_target_cloud_uid"))
	db.setIfNonEmpty("zone_cloud_resource_uid", querycontract.StringVal(row, "dns_zone_cloud_uid"))
	db.setIfNonEmpty("owning_repo_id", querycontract.StringVal(row, "dns_owner_repo"))
	if targets := querycontract.StringSliceMapValue(row, "dns_targets"); len(targets) > 0 {
		if _, set := db.fields["targets"]; !set {
			db.fields["targets"] = targets
		}
	}
	linkedCloudUID := querycontract.StringVal(row, "linked_cloud_uid")
	db.addHop(hopType)
	db.addPath(hopType+":"+dnsUID+":"+linkedCloudUID, map[string]any{
		"hop_type":              hopType,
		"id":                    dnsUID,
		"linked_cloud_uid":      linkedCloudUID,
		"hosted_zone_id":        querycontract.StringVal(row, "dns_hosted_zone_id"),
		"hosted_zone_name":      querycontract.StringVal(row, "dns_hosted_zone_name"),
		"record_name":           recName,
		"record_type":           recType,
		"target_cloud_resource": querycontract.StringVal(row, "dns_target_cloud_uid"),
	})

	if linkedCloudUID != "" {
		if cb, ok := cloudBuilders[linkedCloudUID]; ok {
			cb.addDNSHandle(dnsUID, map[string]any{
				"uid":                    dnsUID,
				"record_name":            recName,
				"normalized_record_name": querycontract.StringVal(row, "dns_normalized"),
				"record_type":            recType,
				"hosted_zone_id":         querycontract.StringVal(row, "dns_hosted_zone_id"),
				"hosted_zone_name":       querycontract.StringVal(row, "dns_hosted_zone_name"),
				"hop_type":               hopType,
			})
		}
	}
}

func upsertCloudFromRow(ensure func(kind, uid string) *itemBuilder, row map[string]any) *itemBuilder {
	uid := querycontract.StringVal(row, "cloud_uid")
	if uid == "" {
		return nil
	}
	cb := ensure(KindCloudResource, uid)
	resType := querycontract.StringVal(row, "cloud_type")
	provider := normalizeProvider(querycontract.FirstNonEmptyString(querycontract.StringVal(row, "cloud_provider"), querycontract.StringVal(row, "cloud_collector")), resType)
	if provider == "" {
		if prefix, _, ok := strings.Cut(uid, ":"); ok {
			provider = normalizeProvider(prefix, "")
		}
	}
	cb.setIfNonEmpty("name", querycontract.StringVal(row, "cloud_name"))
	cb.setIfNonEmpty("resource_type", resType)
	cb.setIfNonEmpty("provider", provider)
	cb.setIfNonEmpty("account_id", querycontract.StringVal(row, "cloud_account"))
	cb.setIfNonEmpty("region", querycontract.StringVal(row, "cloud_region"))
	cb.setIfNonEmpty("arn", querycontract.StringVal(row, "cloud_arn"))
	cb.setIfNonEmpty("resource_id", querycontract.StringVal(row, "cloud_resource_id"))
	cb.setIfNonEmpty("state", querycontract.StringVal(row, "cloud_state"))
	cb.setIfNonEmpty("service_name", querycontract.StringVal(row, "cloud_service"))
	cb.setIfNonEmpty("service_kind", querycontract.StringVal(row, "cloud_service_k"))
	cb.setIfNonEmpty("workload_id", querycontract.StringVal(row, "cloud_workload"))
	cb.setIfNonEmpty("owning_repo_id", querycontract.StringVal(row, "cloud_owner_repo"))
	cb.setIfNonEmpty("running_image_ref", querycontract.StringVal(row, "cloud_image_ref"))
	cb.setIfNonEmpty("running_image_digest", querycontract.StringVal(row, "cloud_image_dig"))
	return cb
}

func normalizeProvider(raw, resourceType string) string {
	v := strings.ToLower(strings.TrimSpace(raw))
	switch {
	case v == "aws", strings.HasPrefix(v, "aws_"):
		return "aws"
	case v == "gcp", strings.HasPrefix(v, "gcp_"):
		return "gcp"
	case v == "azure", strings.HasPrefix(v, "azure_"):
		return "azure"
	case v != "":
		return v
	}
	rt := strings.ToLower(strings.TrimSpace(resourceType))
	switch {
	case strings.HasPrefix(rt, "aws_"):
		return "aws"
	case strings.HasPrefix(rt, "google_"), strings.HasPrefix(rt, "gcp_"):
		return "gcp"
	case strings.HasPrefix(rt, "azurerm_"), strings.HasPrefix(rt, "azure_"):
		return "azure"
	}
	return ""
}

func matchesFilter(item map[string]any, filter Filter) bool {
	if !filter.IncludeDNS && querycontract.StringVal(item, "kind") == KindDNSRecord {
		return false
	}
	if filter.Provider != "" {
		want := normalizeProvider(filter.Provider, "")
		got := normalizeProvider(querycontract.StringVal(item, "provider"), querycontract.StringVal(item, "resource_type"))
		if want != got {
			return false
		}
	}
	if filter.AccountID != "" && querycontract.StringVal(item, "account_id") != filter.AccountID {
		return false
	}
	if filter.Region != "" && querycontract.StringVal(item, "region") != filter.Region {
		return false
	}
	if filter.ResourceType != "" {
		wantRT := filter.ResourceType
		gotRT := querycontract.StringVal(item, "resource_type")
		gotRec := querycontract.StringVal(item, "record_type")
		if gotRT != wantRT && gotRec != wantRT {
			return false
		}
	}
	if filter.Environment != "" {
		if querycontract.StringVal(item, "environment") != filter.Environment &&
			!slices.Contains(querycontract.StringSliceVal(item, "environments"), filter.Environment) {
			return false
		}
	}
	return true
}

func compareItemOrder(a, b map[string]any) int {
	for _, field := range []string{"kind", "resource_type", "name", "uid"} {
		va := querycontract.StringVal(a, field)
		vb := querycontract.StringVal(b, field)
		if va < vb {
			return -1
		}
		if va > vb {
			return 1
		}
	}
	return 0
}

func rowAllowedForAccess(access querycontract.RepositoryAccessFilter, row map[string]any, keys ...string) bool {
	if !access.Scoped() {
		return true
	}
	for _, key := range keys {
		if owner := strings.TrimSpace(querycontract.StringVal(row, key)); owner != "" && !access.AllowsRepositoryID(owner) {
			return false
		}
	}
	return true
}
