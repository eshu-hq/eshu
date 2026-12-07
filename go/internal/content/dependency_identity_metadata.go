// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package content

import "strings"

// metadataStringValue reads a string-typed metadata value, returning "" for a
// missing key or a value of any other type.
func metadataStringValue(metadata map[string]any, key string) string {
	value, ok := metadata[key]
	if !ok {
		return ""
	}
	text, _ := value.(string)
	return text
}

// metadataStringSliceValue reads a string-slice metadata value, accepting
// both a native []string (the collector snapshot mint site's shape) and a
// []any of strings (the shape a JSON-decoded fact-replay payload produces).
// Any other type, or a missing key, returns nil.
func metadataStringSliceValue(metadata map[string]any, key string) []string {
	value, ok := metadata[key]
	if !ok {
		return nil
	}
	switch typed := value.(type) {
	case []string:
		return append([]string(nil), typed...)
	case []any:
		out := make([]string, 0, len(typed))
		for _, element := range typed {
			if text, ok := element.(string); ok {
				out = append(out, text)
			}
		}
		return out
	default:
		return nil
	}
}

// metadataLockfileAbsentOrFalse reports whether a row's "lockfile" metadata
// permits section-keyed dependency identity. It is deliberately fail-safe:
// section-keying is allowed ONLY when the key is absent, or its value is a
// recognized false (native bool false, or the strings "false"/"" after
// trimming, case-insensitive). ANY other present value — bool true, string
// "true", but also an unrecognized truthy scalar a future producer might emit
// (JSON number 1, "1", "yes", nil, an unexpected type) — returns false so the
// caller falls back to the legacy line-keyed CanonicalEntityID.
func metadataLockfileAbsentOrFalse(metadata map[string]any) bool {
	value, present := metadata["lockfile"]
	if !present {
		return true
	}
	switch typed := value.(type) {
	case bool:
		return !typed
	case string:
		trimmed := strings.TrimSpace(typed)
		return trimmed == "" || strings.EqualFold(trimmed, "false")
	default:
		return false
	}
}
