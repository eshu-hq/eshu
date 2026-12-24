// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package toolprobe

import "sort"

// Arguments returns, in order, the argument maps a caller can try when it
// needs a schema-valid example call without a real one: the required-only
// example, then a placeholder for every property (some routes need one of
// several optional selectors), then no arguments. Audit probes use the
// first map that the tool dispatcher accepts to drive a tool against a
// capture handler.
func Arguments(schema any) []map[string]any {
	return []map[string]any{
		placeholderArguments(schema, false),
		placeholderArguments(schema, true),
		{},
	}
}

// placeholderArguments fills the required properties of an object schema,
// or every property when all is true.
func placeholderArguments(raw any, all bool) map[string]any {
	out := map[string]any{}
	schema, ok := raw.(map[string]any)
	if !ok {
		return out
	}
	properties, _ := schema["properties"].(map[string]any)
	names := requiredNames(schema["required"])
	if all {
		names = names[:0]
		for name := range properties {
			names = append(names, name)
		}
		sort.Strings(names)
	}
	for _, name := range names {
		out[name] = placeholderValue(name, properties[name], all)
	}
	return out
}

// requiredNames extracts the string entries of a schema "required" array.
func requiredNames(raw any) []string {
	items, ok := raw.([]any)
	if !ok {
		return nil
	}
	names := make([]string, 0, len(items))
	for _, item := range items {
		if s, ok := item.(string); ok {
			names = append(names, s)
		}
	}
	return names
}

// placeholderValue builds one schema-valid example value: the first enum
// value, else the default, else a typed placeholder ("<name>" for strings).
func placeholderValue(name string, raw any, all bool) any {
	schema, _ := raw.(map[string]any)
	if options, ok := schema["enum"].([]any); ok && len(options) > 0 {
		return options[0]
	}
	if value, ok := schema["default"]; ok && value != nil {
		return value
	}
	switch schema["type"] {
	case "integer":
		return int(numberPlaceholder(schema))
	case "number":
		return numberPlaceholder(schema)
	case "boolean":
		return false
	case "array":
		return []any{}
	case "object":
		return placeholderArguments(schema, all)
	}
	if schema["format"] == "date-time" {
		return "2026-01-01T00:00:00Z"
	}
	return "<" + name + ">"
}

// numberPlaceholder returns 1 clamped into the schema's minimum/maximum.
func numberPlaceholder(schema map[string]any) float64 {
	value := 1.0
	if minimum, ok := schema["minimum"].(float64); ok && value < minimum {
		value = minimum
	}
	if maximum, ok := schema["maximum"].(float64); ok && value > maximum {
		value = maximum
	}
	return value
}
