// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package assets

import (
	obsassets "github.com/eshu-hq/eshu/go/internal/reducer/obscoverage/assets"
)

// allowedMetadataSummaryKeys is the explicit allowlist of structural metadata
// keys projected from observability_assets_current.metadata_summary into HTTP,
// MCP, and enrichment responses (#12237). Unrecognized keys are dropped so raw
// payloads or unexpected credential fields can never leak through.
var allowedMetadataSummaryKeys = map[string]struct{}{
	"access":                  {},
	"active_alert_count":      {},
	"active_at":               {},
	"annotations":             {},
	"client_namespace":        {},
	"condition":               {},
	"connection_type":         {},
	"datasource_names":        {},
	"datasource_type":         {},
	"datasource_types":        {},
	"disable_resolve_message": {},
	"error_count":             {},
	"error_rate":              {},
	"exec_err_state":          {},
	"expression":              {},
	"file":                    {},
	"fingerprint":             {},
	"for":                     {},
	"group_name":              {},
	"integration_type":        {},
	"is_default":              {},
	"k8s_deployment_name":     {},
	"last_evaluation_at":      {},
	"last_seen_at":            {},
	"no_data_state":           {},
	"p95_latency_ms":          {},
	"panel_count":             {},
	"referenced_queries":      {},
	"request_count":           {},
	"request_rate":            {},
	"routes":                  {},
	"rule_type":               {},
	"rule_uid":                {},
	"scrape_pool":             {},
	"server_namespace":        {},
	"service_namespace":       {},
	"tag_scope":               {},
	"target_identifier":       {},
	"updated_at":              {},
	"value":                   {},
	"volume_bytes":            {},
	"volume_entries":          {},
	"volume_streams":          {},
	"window_seconds":          {},
}

// SanitizeMetadataSummary returns an allowlisted copy of raw with annotations
// sanitized through the shared obsassets.SanitizeAnnotations helper (dropping
// sensitive keys and stripping URL userinfo, query strings, fragments, and
// webhook path tokens).
func SanitizeMetadataSummary(raw map[string]any) map[string]any {
	if len(raw) == 0 {
		return map[string]any{}
	}
	out := make(map[string]any, len(raw))
	for k, v := range raw {
		if _, ok := allowedMetadataSummaryKeys[k]; !ok {
			continue
		}
		if k == "annotations" {
			if clean := sanitizeAnnotationsAny(v); len(clean) > 0 {
				out[k] = clean
			}
			continue
		}
		out[k] = v
	}
	return out
}

func sanitizeAnnotationsAny(raw any) map[string]string {
	switch m := raw.(type) {
	case map[string]string:
		return obsassets.SanitizeAnnotations(m)
	case map[string]any:
		converted := make(map[string]string, len(m))
		for k, v := range m {
			if s, ok := v.(string); ok {
				converted[k] = s
			}
		}
		return obsassets.SanitizeAnnotations(converted)
	default:
		return nil
	}
}
