// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package generic

import (
	"fmt"
	"slices"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/graph"
	"github.com/eshu-hq/eshu/go/internal/graph/edgetype"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

// isStaticIdentifier reports whether token is a non-empty ASCII Cypher
// identifier matching [A-Za-z_][A-Za-z0-9_]* with no leading or trailing
// whitespace.
func isStaticIdentifier(token string) bool {
	if token == "" || token != strings.TrimSpace(token) {
		return false
	}
	first := token[0]
	if (first < 'a' || first > 'z') && (first < 'A' || first > 'Z') && first != '_' {
		return false
	}
	for i := 1; i < len(token); i++ {
		ch := token[i]
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '_' {
			continue
		}
		return false
	}
	return true
}

// ValidateLabel validates that label is a safe Cypher identifier registered in
// graph.IsRegisteredLabel.
func ValidateLabel(label string) error {
	if !isStaticIdentifier(label) {
		return fmt.Errorf("graph label %q is not a valid static identifier", label)
	}
	if !graph.IsRegisteredLabel(label) {
		return fmt.Errorf("graph label %q is not registered in schema", label)
	}
	return nil
}

// ValidateEdgeType validates that edgeType is a safe Cypher identifier
// registered in edgetype.IsRegistered.
func ValidateEdgeType(edgeType string) error {
	if !isStaticIdentifier(edgeType) {
		return fmt.Errorf("graph edge type %q is not a valid static identifier", edgeType)
	}
	if !edgetype.IsRegistered(edgeType) {
		return fmt.Errorf("graph edge type %q is not registered in edgetype", edgeType)
	}
	return nil
}

// ValidateIdentityKeys verifies that keys is a non-empty, deduplicated slice
// of static identifiers matching one complete uniqueness, node-key, or
// uid-lookup (Rationale) key group returned by
// graph.IdentityKeyGroupsForLabel(label) (order-insensitive). Partial subsets
// (for example Function{name}) and cross-group combinations (for example
// Repository{id, path}) fail closed.
func ValidateIdentityKeys(label string, keys []string) error {
	if err := ValidateLabel(label); err != nil {
		return err
	}
	if len(keys) == 0 {
		return fmt.Errorf("graph label %q requires at least one identity key", label)
	}
	groups, ok := graph.IdentityKeyGroupsForLabel(label)
	if !ok || len(groups) == 0 {
		return fmt.Errorf("graph label %q has no registered identity key groups", label)
	}
	seen := make(map[string]struct{}, len(keys))
	for _, key := range keys {
		if !isStaticIdentifier(key) {
			return fmt.Errorf("identity key %q for label %q is not a valid static identifier", key, label)
		}
		if _, dup := seen[key]; dup {
			return fmt.Errorf("duplicate identity key %q for label %q", key, label)
		}
		seen[key] = struct{}{}
	}
	for _, group := range groups {
		if len(group) != len(seen) {
			continue
		}
		matched := true
		for _, prop := range group {
			if _, present := seen[prop]; !present {
				matched = false
				break
			}
		}
		if matched {
			return nil
		}
	}
	return fmt.Errorf("identity keys %v do not match any uniqueness key group for label %q (valid groups: %v)", keys, label, groups)
}

// ValidatePropertyName verifies that name is a safe Cypher property identifier
// and does not attempt to write the Postgres-only "attributes" map key.
func ValidatePropertyName(name string) error {
	if !isStaticIdentifier(name) {
		return fmt.Errorf("graph property %q is not a valid static identifier", name)
	}
	if name == "attributes" {
		return fmt.Errorf("graph property %q is reserved and stripped because Neo4j cannot store nested maps", name)
	}
	return nil
}

// ValidateRowToken validates a dynamic token field on a row map using
// storage/cypher.ValidateStaticGraphToken against a closed allowlist.
func ValidateRowToken(row map[string]any, field string, vocabulary map[string]struct{}, label string) (string, error) {
	return sourcecypher.ValidateStaticGraphToken(row, field, vocabulary, label)
}

const (
	identityValueOK = iota
	identityValueMissing
	identityValueBlank
	identityValueNestedMap
)

func isBlankString(s string) bool {
	if len(s) == 0 {
		return true
	}
	if s[0] > ' ' && s[0] < 0x80 {
		return false
	}
	return strings.TrimSpace(s) == ""
}

func classifyIdentityValue(val any, present bool) int {
	if !present || val == nil {
		return identityValueMissing
	}
	if str, ok := val.(string); ok {
		if isBlankString(str) {
			return identityValueBlank
		}
		return identityValueOK
	}
	if isNestedMapValue(val) {
		return identityValueNestedMap
	}
	return identityValueOK
}

func identityValueError(code int, rowKey string, rowIdx int, kind string, target string) error {
	switch code {
	case identityValueMissing:
		return fmt.Errorf("%s row %d (%s): missing required identity key %q", kind, rowIdx, target, rowKey)
	case identityValueBlank:
		return fmt.Errorf("%s row %d (%s): identity key %q must not be blank", kind, rowIdx, target, rowKey)
	default:
		return fmt.Errorf("%s row %d (%s): identity key %q must not be a nested map", kind, rowIdx, target, rowKey)
	}
}

func validateNonEmptyIdentityValue(row map[string]any, rowKey string, rowIdx int, kind string, target string) (any, error) {
	val, present := row[rowKey]
	if code := classifyIdentityValue(val, present); code != identityValueOK {
		return nil, identityValueError(code, rowKey, rowIdx, kind, target)
	}
	return val, nil
}

// IsProvenanceProperty reports whether name is one of the standardized
// provenance property names the writers stamp automatically.
func IsProvenanceProperty(name string) bool {
	return isProvenanceProperty(name)
}

func isProvenanceProperty(name string) bool {
	return slices.Contains(provenanceProperties, name)
}

// ValidateProvenancePrefix verifies that prefix is non-blank, that prefix plus
// every standardized provenance name is a valid property identifier, and that
// no prefixed name collides with an unprefixed primary provenance name. A
// rule-pack manifest calls it at compile time so a bad prefix fails closed
// before any write.
func ValidateProvenancePrefix(prefix string) error {
	if strings.TrimSpace(prefix) == "" {
		return fmt.Errorf("provenance prefix is required and must be non-empty so property writes and retracts never clobber primary node provenance")
	}
	for _, prop := range provenanceProperties {
		full := prefix + prop
		if err := ValidatePropertyName(full); err != nil {
			return fmt.Errorf("invalid provenance prefix %q: %w", prefix, err)
		}
		if isProvenanceProperty(full) {
			return fmt.Errorf("invalid provenance prefix %q: prefixed property %q collides with unprefixed primary provenance", prefix, full)
		}
	}
	return nil
}
