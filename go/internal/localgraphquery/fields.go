// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraphquery

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

var errInvalidFields = errors.New("invalid fields parameter")

func validateAndParseFields(fields []string) ([][]string, error) {
	if len(fields) == 0 {
		return nil, nil
	}
	if len(fields) > MaxFieldsCount {
		return nil, fmt.Errorf("%w: at most %d fields allowed, got %d", errInvalidFields, MaxFieldsCount, len(fields))
	}
	parsed := make([][]string, 0, len(fields))
	seen := make(map[string]struct{}, len(fields))
	for _, raw := range fields {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return nil, fmt.Errorf("%w: field path must not be empty", errInvalidFields)
		}
		if _, dup := seen[trimmed]; dup {
			continue
		}
		segments := strings.Split(trimmed, ".")
		for _, seg := range segments {
			if !isValidFieldSegment(seg) {
				return nil, fmt.Errorf("%w: invalid field path %q", errInvalidFields, raw)
			}
		}
		seen[trimmed] = struct{}{}
		parsed = append(parsed, segments)
	}
	return parsed, nil
}

func isValidFieldSegment(seg string) bool {
	if seg == "" {
		return false
	}
	for i := 0; i < len(seg); i++ {
		c := seg[i]
		isAlpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		isDigit := c >= '0' && c <= '9'
		if !isAlpha && !isDigit && c != '_' && c != '-' {
			return false
		}
	}
	return true
}

func decodeJSONMap(v any) (map[string]any, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("marshal payload for fields projection: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var out map[string]any
	if err := dec.Decode(&out); err != nil {
		return nil, fmt.Errorf("decode payload for fields projection: %w", err)
	}
	return out, nil
}

func projectDataList(data any, listKey string, parsedFields [][]string) (any, error) {
	if len(parsedFields) == 0 {
		return data, nil
	}
	root, err := decodeJSONMap(data)
	if err != nil {
		return nil, err
	}
	rawList, ok := root[listKey]
	if !ok || rawList == nil {
		return root, nil
	}
	slice, ok := rawList.([]any)
	if !ok {
		return root, nil
	}
	projected := make([]map[string]any, 0, len(slice))
	for _, elem := range slice {
		row, ok := elem.(map[string]any)
		if !ok {
			continue
		}
		projected = append(projected, projectMapByPaths(row, parsedFields))
	}
	root[listKey] = projected
	return root, nil
}

func projectDataObject(data any, parsedFields [][]string, preserveKeys ...string) (any, error) {
	if len(parsedFields) == 0 {
		return data, nil
	}
	root, err := decodeJSONMap(data)
	if err != nil {
		return nil, err
	}
	projected := projectMapByPaths(root, parsedFields)
	for _, key := range preserveKeys {
		if val, ok := root[key]; ok {
			projected[key] = val
		}
	}
	return projected, nil
}

func projectMapByPaths(src map[string]any, parsedFields [][]string) map[string]any {
	dst := make(map[string]any, len(parsedFields))
	for _, segments := range parsedFields {
		if val, found := extractPathValue(src, segments); found {
			setPathValue(dst, segments, val)
		}
	}
	return dst
}

func extractPathValue(curr any, segments []string) (any, bool) {
	if len(segments) == 0 {
		return curr, true
	}
	switch node := curr.(type) {
	case map[string]any:
		next, ok := node[segments[0]]
		if !ok {
			return nil, false
		}
		return extractPathValue(next, segments[1:])
	case []any:
		out := make([]any, 0, len(node))
		foundAny := false
		for _, elem := range node {
			val, ok := extractPathValue(elem, segments)
			if ok {
				foundAny = true
				out = append(out, val)
			}
		}
		if !foundAny {
			return nil, false
		}
		return out, true
	default:
		return nil, false
	}
}

func setPathValue(dst map[string]any, segments []string, val any) {
	if len(segments) == 0 {
		return
	}
	if len(segments) == 1 {
		dst[segments[0]] = val
		return
	}
	child, ok := dst[segments[0]].(map[string]any)
	if !ok {
		child = make(map[string]any)
		dst[segments[0]] = child
	}
	setPathValue(child, segments[1:], val)
}
