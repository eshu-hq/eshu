// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cigates

import (
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"
)

// The decoded-YAML walk drift check 18 (checkDocsCLIEnvRefsStep in
// docsclienvrefs.go, #12118) asserts on. These helpers live here to keep the
// check file under the repository's 500-line cap; the check is their only
// consumer.

// decodedEntry is one key/value pair of a decoded YAML mapping. Keys are the
// parser-decoded scalars, so every spelling that decodes to the same key —
// quoted, unicode-escaped, folded, or the explicit `? key` form — arrives as
// the same string. Duplicate keys stay separate entries; a decoded Go map
// would collapse them last-wins and hide a duplicated `run:` or `if:`.
type decodedEntry struct {
	key   string
	value *yaml.Node
}

// resolveAlias follows YAML alias nodes to the anchored node they name.
func resolveAlias(node *yaml.Node) *yaml.Node {
	for node != nil && node.Kind == yaml.AliasNode {
		node = node.Alias
	}
	return node
}

// decodedMapping returns the entries of a mapping node (document nodes are
// unwrapped first), expanding merge keys recursively so keys contributed by
// an anchored mapping are inspected like literal ones.
func decodedMapping(node *yaml.Node) ([]decodedEntry, error) {
	node = resolveAlias(node)
	if node == nil {
		return nil, fmt.Errorf("missing mapping")
	}
	if node.Kind == yaml.DocumentNode {
		if len(node.Content) != 1 {
			return nil, fmt.Errorf("document holds %d roots, want 1", len(node.Content))
		}
		node = resolveAlias(node.Content[0])
	}
	if node.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("node is not a mapping")
	}
	var entries []decodedEntry
	for i := 0; i+1 < len(node.Content); i += 2 {
		keyNode, valueNode := node.Content[i], node.Content[i+1]
		key, ok := decodedScalar(keyNode)
		if !ok {
			return nil, fmt.Errorf("mapping key is not a scalar")
		}
		key = strings.TrimSpace(key)
		if key == "<<" {
			merged, err := decodedMergeEntries(valueNode)
			if err != nil {
				return nil, err
			}
			entries = append(entries, merged...)
			continue
		}
		entries = append(entries, decodedEntry{key: key, value: valueNode})
	}
	return entries, nil
}

// decodedMergeEntries expands a merge-key value: one mapping, or a sequence
// of mappings, each possibly behind an alias.
func decodedMergeEntries(node *yaml.Node) ([]decodedEntry, error) {
	node = resolveAlias(node)
	if node != nil && node.Kind == yaml.SequenceNode {
		var entries []decodedEntry
		for _, item := range node.Content {
			merged, err := decodedMapping(item)
			if err != nil {
				return nil, fmt.Errorf("merge key: %w", err)
			}
			entries = append(entries, merged...)
		}
		return entries, nil
	}
	entries, err := decodedMapping(node)
	if err != nil {
		return nil, fmt.Errorf("merge key: %w", err)
	}
	return entries, nil
}

// decodedValues returns every value stored under key, in document order.
// Comparison is case-insensitive: GitHub resolves workflow keys without
// regard to case, so a `Continue-On-Error` key neuters like the lowercase
// spelling.
func decodedValues(entries []decodedEntry, key string) []*yaml.Node {
	var values []*yaml.Node
	for _, entry := range entries {
		if strings.EqualFold(entry.key, key) {
			values = append(values, entry.value)
		}
	}
	return values
}

// decodedSingle returns the one value stored under key, or an error naming
// the key when it is missing or duplicated.
func decodedSingle(entries []decodedEntry, key string) (*yaml.Node, error) {
	values := decodedValues(entries, key)
	if len(values) != 1 {
		return nil, fmt.Errorf("mapping must hold exactly one %q key, found %d", key, len(values))
	}
	return values[0], nil
}

// decodedScalar returns a scalar node's decoded string. Aliases are resolved
// first; non-scalar values report ok=false.
func decodedScalar(node *yaml.Node) (string, bool) {
	node = resolveAlias(node)
	if node == nil || node.Kind != yaml.ScalarNode {
		return "", false
	}
	return node.Value, true
}
