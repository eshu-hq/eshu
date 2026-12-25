// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package apicontract

import (
	"sort"
	"strings"
)

// ServiceStoryItemLimit bounds relationship and instance fan-out attached to
// service workload context/story payloads so a single prompt-ready read stays
// within the route budget and exposes truncation explicitly.
const ServiceStoryItemLimit = 50

// ContextStoryItemLimit bounds relationship and instance fan-out attached to
// entity and workload context/story payloads so a single prompt-ready read
// stays within the route budget and exposes truncation explicitly.
const ContextStoryItemLimit = 50

// MapValue extracts a nested map from a map value, tolerating a missing key,
// a wrong type, or an empty map.
func MapValue(value map[string]any, key string) map[string]any {
	if len(value) == 0 {
		return nil
	}
	raw, ok := value[key]
	if !ok {
		return nil
	}
	typed, ok := raw.(map[string]any)
	if !ok || len(typed) == 0 {
		return nil
	}
	return typed
}

// UniqueSortedStrings drops blank and duplicate values and returns the set
// sorted.
func UniqueSortedStrings(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	seen := map[string]struct{}{}
	result := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	sort.Strings(result)
	return result
}

// CopyMap returns a shallow copy of the input map.
func CopyMap(input map[string]any) map[string]any {
	out := make(map[string]any, len(input))
	for key, value := range input {
		out[key] = value
	}
	return out
}

// AppendUniqueString appends candidate unless it is blank or already present.
func AppendUniqueString(values *[]string, candidate string) {
	if candidate = strings.TrimSpace(candidate); candidate == "" {
		return
	}
	for _, existing := range *values {
		if existing == candidate {
			return
		}
	}
	*values = append(*values, candidate)
}

// MapSliceValue extracts a []map[string]any from a map value, tolerating a
// missing key, a wrong type, non-map elements (skipped), or an empty map.
func MapSliceValue(value map[string]any, key string) []map[string]any {
	if len(value) == 0 {
		return nil
	}
	raw, ok := value[key]
	if !ok {
		return nil
	}
	items, ok := raw.([]map[string]any)
	if ok {
		return items
	}
	typed, ok := raw.([]any)
	if !ok {
		return nil
	}
	result := make([]map[string]any, 0, len(typed))
	for _, item := range typed {
		row, ok := item.(map[string]any)
		if ok {
			result = append(result, row)
		}
	}
	return result
}

// FirstNonEmptyString returns the first value with non-blank trimmed content,
// or "" when every value is blank.
func FirstNonEmptyString(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

// CleanMetadataString trims a metadata string, mapping empty and "<nil>" to "".
func CleanMetadataString(value string) string {
	value = strings.TrimSpace(value)
	if value == "" || value == "<nil>" {
		return ""
	}
	return value
}

// StringSliceValue extracts a []string from a map value, accepting a
// []string (blank entries dropped) or a []any of non-empty strings; anything
// else yields nil.
func StringSliceValue(value map[string]any, key string) []string {
	if len(value) == 0 {
		return nil
	}
	raw, ok := value[key]
	if !ok {
		return nil
	}
	switch typed := raw.(type) {
	case []string:
		return NonEmptyStrings(typed)
	case []any:
		result := make([]string, 0, len(typed))
		for _, item := range typed {
			text, ok := item.(string)
			if ok && strings.TrimSpace(text) != "" {
				result = append(result, strings.TrimSpace(text))
			}
		}
		return result
	default:
		return nil
	}
}

// MaxInt returns the larger of left and right.
func MaxInt(left, right int) int {
	if left > right {
		return left
	}
	return right
}

// MetadataString returns metadata's string value for key, or "" when the
// key is missing or not a string. Unlike StringVal it never formats
// non-strings.
func MetadataString(metadata map[string]any, key string) string {
	value, ok := metadata[key]
	if !ok {
		return ""
	}
	switch typed := value.(type) {
	case string:
		return typed
	default:
		return ""
	}
}
