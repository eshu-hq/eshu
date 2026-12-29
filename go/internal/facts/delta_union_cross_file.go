// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package facts

import (
	"path"
	"strings"
)

// RequiresDeltaUnionForCrossFileCanonical reports whether a pending delta's
// changed/deleted paths or emitted entities touch cross-file canonical Helm or
// Flux rules that require full-repository union materialization rather than
// the O(changed) fast path.
func RequiresDeltaUnionForCrossFileCanonical(deltaFacts []Envelope) bool {
	for i := range deltaFacts {
		env := deltaFacts[i]
		kind := strings.TrimSuffix(env.FactKind, "Fact")
		switch kind {
		case "repository":
			for _, raw := range deltaPayloadRawStrings(env.Payload, "delta_relative_paths") {
				if isCrossFileCanonicalPath(raw) {
					return true
				}
			}
			for _, raw := range deltaPayloadRawStrings(env.Payload, "delta_deleted_relative_paths") {
				if isCrossFileCanonicalPath(raw) {
					return true
				}
			}
		case "content_entity":
			if entityType, ok := env.Payload["entity_type"].(string); ok && isCrossFileCanonicalEntityType(entityType) {
				return true
			}
			if rel, ok := env.Payload["relative_path"].(string); ok && isCrossFileCanonicalPath(rel) {
				return true
			}
		case "file", "parsed_file_data":
			if rel, ok := env.Payload["relative_path"].(string); ok && isCrossFileCanonicalPath(rel) {
				return true
			}
		case "content":
			if rel, ok := env.Payload["content_path"].(string); ok && isCrossFileCanonicalPath(rel) {
				return true
			}
		}
	}
	return false
}

func isCrossFileCanonicalEntityType(entityType string) bool {
	trimmed := strings.TrimSpace(entityType)
	if trimmed == "" {
		return false
	}
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "flux") {
		return true
	}
	switch lower {
	case "helmtemplatevalueusage", "helm_template_value_usage",
		"helmvaluedefinition", "helm_value_definition",
		"helmvalues", "helm_values",
		"helmchart", "helm_chart":
		return true
	default:
		return false
	}
}

func isCrossFileCanonicalPath(raw string) bool {
	cleaned := strings.ToLower(path.Clean(strings.TrimSpace(raw)))
	switch cleaned {
	case ".", "":
		return false
	}
	switch path.Ext(cleaned) {
	case ".yaml", ".yml":
		return true
	case ".tpl":
		return strings.HasPrefix(cleaned, "templates/") || strings.Contains(cleaned, "/templates/")
	default:
		return false
	}
}

func deltaPayloadRawStrings(payload map[string]any, key string) []string {
	if payload == nil {
		return nil
	}
	raw, ok := payload[key]
	if !ok {
		return nil
	}
	switch typed := raw.(type) {
	case []string:
		return typed
	case []any:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}
