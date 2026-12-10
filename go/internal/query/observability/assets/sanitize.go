// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package assets

import (
	"net/url"
	"strings"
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

var sensitiveAnnotationSubstrings = []string{
	"token", "secret", "password", "passwd", "credential", "authorization",
	"api_key", "apikey", "routing_key", "integration_key", "webhook",
	"bearer", "cookie", "private_key",
}

// SanitizeMetadataSummary returns an allowlisted copy of raw with annotations
// stripped of sensitive keys and URL userinfo, query parameters, and fragments.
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
		return sanitizeAnnotationsStrings(m)
	case map[string]any:
		converted := make(map[string]string, len(m))
		for k, v := range m {
			if s, ok := v.(string); ok {
				converted[k] = s
			}
		}
		return sanitizeAnnotationsStrings(converted)
	default:
		return nil
	}
}

func sanitizeAnnotationsStrings(raw map[string]string) map[string]string {
	if len(raw) == 0 {
		return nil
	}
	out := make(map[string]string, len(raw))
	for k, v := range raw {
		key := strings.TrimSpace(k)
		if key == "" || isSensitiveAnnotationKey(key) {
			continue
		}
		cleaned := sanitizeAnnotationValue(key, v)
		if cleaned != "" {
			out[key] = cleaned
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func isSensitiveAnnotationKey(key string) bool {
	lower := strings.ToLower(key)
	for _, needle := range sensitiveAnnotationSubstrings {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return false
}

func sanitizeAnnotationValue(key, raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	lowerKey := strings.ToLower(key)
	lowerVal := strings.ToLower(trimmed)
	isURLField := strings.HasSuffix(lowerKey, "_url") || lowerKey == "url" || strings.HasSuffix(lowerKey, "_uri") || lowerKey == "uri"
	if isURLField || strings.HasPrefix(lowerVal, "http://") || strings.HasPrefix(lowerVal, "https://") {
		parsed, err := url.Parse(trimmed)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
			return ""
		}
		clean := url.URL{Scheme: parsed.Scheme, Host: parsed.Host, Path: parsed.Path, RawPath: parsed.RawPath}
		return clean.String()
	}
	if strings.Contains(lowerVal, "http://") || strings.Contains(lowerVal, "https://") {
		fields := strings.Fields(trimmed)
		changed := false
		for i, tok := range fields {
			lt := strings.ToLower(tok)
			if strings.HasPrefix(lt, "http://") || strings.HasPrefix(lt, "https://") {
				if parsed, err := url.Parse(tok); err == nil && (parsed.Scheme == "http" || parsed.Scheme == "https") && parsed.Host != "" {
					clean := url.URL{Scheme: parsed.Scheme, Host: parsed.Host, Path: parsed.Path, RawPath: parsed.RawPath}
					fields[i] = clean.String()
					changed = true
				}
			}
		}
		if changed {
			return strings.Join(fields, " ")
		}
	}
	return trimmed
}
