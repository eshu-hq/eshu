// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"io"
	"strings"

	"gopkg.in/yaml.v3"
)

func parseYAMLDocuments(content string) []map[string]any {
	decoder := yaml.NewDecoder(strings.NewReader(content))
	var documents []map[string]any
	for {
		var document map[string]any
		err := decoder.Decode(&document)
		if err == nil {
			if len(document) > 0 {
				documents = append(documents, document)
			}
			continue
		}
		if err == io.EOF {
			return documents
		}
		return documents
	}
}

func matchingCatalogEntries(candidate string, matcher *catalogMatcher) []CatalogEntry {
	matches := matcher.match(candidate, "")
	result := make([]CatalogEntry, 0, len(matches))
	for _, match := range matches {
		result = append(result, match.entry)
	}
	return result
}

func nestedMap(root map[string]any, key string) (map[string]any, bool) {
	if root == nil {
		return nil, false
	}
	value, ok := root[key]
	if !ok {
		return nil, false
	}
	result, ok := value.(map[string]any)
	return result, ok
}

func sliceValue(value any) []any {
	items, ok := value.([]any)
	if !ok {
		return nil
	}
	return items
}

func stringValue(value any) string {
	text, ok := value.(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(text)
}

func uniqueStrings(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(values))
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
	return result
}
