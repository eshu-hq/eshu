// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package str

import (
	"fmt"
	"strings"
)

// PayloadStr renders payload[key] as a trimmed string, returning "" for an
// absent key. A value that renders as the literal "<nil>" is also reported as
// "", which is what distinguishes it from a raw fmt.Sprint rendering.
func PayloadStr(payload map[string]any, key string) string {
	val, ok := payload[key]
	if !ok {
		return ""
	}
	s := strings.TrimSpace(fmt.Sprint(val))
	if s == "<nil>" {
		return ""
	}
	return s
}

// PayloadMap returns payload[key] when it holds a nested map, and nil for an
// absent key, a nil value, or a value of any other type.
func PayloadMap(payload map[string]any, key string) map[string]any {
	if payload == nil {
		return nil
	}
	value, ok := payload[key]
	if !ok || value == nil {
		return nil
	}
	m, ok := value.(map[string]any)
	if !ok {
		return nil
	}
	return m
}

// MapSlice coerces a payload value into a slice of maps, accepting a
// []map[string]any or a []any whose items are maps. Non-map items are skipped
// and any other value yields nil.
func MapSlice(value any) []map[string]any {
	switch typed := value.(type) {
	case []map[string]any:
		return typed
	case []any:
		result := make([]map[string]any, 0, len(typed))
		for _, item := range typed {
			asMap, ok := item.(map[string]any)
			if ok {
				result = append(result, asMap)
			}
		}
		return result
	default:
		return nil
	}
}

// SemanticPayloadStringSlice returns the trimmed, non-empty strings at
// payload[key], accepting a []string or a []any of strings. It returns nil
// rather than an empty slice when nothing survives trimming.
func SemanticPayloadStringSlice(payload map[string]any, key string) []string {
	if payload == nil {
		return nil
	}
	value, ok := payload[key]
	if !ok || value == nil {
		return nil
	}
	switch typed := value.(type) {
	case []string:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			if trimmed := strings.TrimSpace(item); trimmed != "" {
				out = append(out, trimmed)
			}
		}
		if len(out) == 0 {
			return nil
		}
		return out
	case []any:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			text, ok := item.(string)
			if !ok {
				continue
			}
			if trimmed := strings.TrimSpace(text); trimmed != "" {
				out = append(out, trimmed)
			}
		}
		if len(out) == 0 {
			return nil
		}
		return out
	default:
		return nil
	}
}
