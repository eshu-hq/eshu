// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"

	"github.com/eshu-hq/eshu/go/internal/storage/cypher/generic"
)

// DerivedConfidenceFloor is the lowest plugin confidence that maps to the
// derived truth level. Anything below it is heuristic. The host never stamps
// exact: exactness belongs to core-owned identity resolution, not to a plugin's
// self-reported confidence.
const DerivedConfidenceFloor = 0.8

// numericIdentityKeys are identity keys whose graph property is an integer.
// Intent identities are strings, so MERGE on them would create a twin node
// beside the integer-keyed one; the host refuses them instead.
var numericIdentityKeys = []string{"line_number", "function_line_number", "order_index"}

// effectiveTruth maps confidence to a truth level, then clamps it to ceiling.
// An empty ceiling does not clamp. A heuristic ceiling (the weakest input was
// weak) forces heuristic.
func effectiveTruth(confidence float64, ceiling generic.TruthLevel) generic.TruthLevel {
	level := generic.TruthLevelHeuristic
	if confidence >= DerivedConfidenceFloor {
		level = generic.TruthLevelDerived
	}
	if ceiling == generic.TruthLevelHeuristic {
		return generic.TruthLevelHeuristic
	}
	return level
}

// graphPropertyValue converts one intent property value into a value the graph
// driver stores as intended: strings and booleans pass through, json.Number
// becomes int64 or float64, and a list of those scalars passes through.
// Anything else (nil, nested maps, mixed lists) is refused, because the graph
// cannot store it and silently dropping it would hide a wrong result.
func graphPropertyValue(name string, value any) (any, error) {
	switch typed := value.(type) {
	case string, bool:
		return typed, nil
	case json.Number:
		if i, err := typed.Int64(); err == nil {
			return i, nil
		}
		f, err := typed.Float64()
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return nil, fmt.Errorf("%w: property %q is not a finite number", ErrAdmission, name)
		}
		return f, nil
	case int:
		return int64(typed), nil
	case int64:
		return typed, nil
	case float64:
		if math.IsNaN(typed) || math.IsInf(typed, 0) {
			return nil, fmt.Errorf("%w: property %q is not a finite number", ErrAdmission, name)
		}
		return typed, nil
	case []any:
		out := make([]any, 0, len(typed))
		for _, element := range typed {
			if _, isList := element.([]any); isList {
				return nil, fmt.Errorf("%w: property %q holds a nested list", ErrAdmission, name)
			}
			converted, err := graphPropertyValue(name, element)
			if err != nil {
				return nil, err
			}
			out = append(out, converted)
		}
		return out, nil
	default:
		return nil, fmt.Errorf("%w: property %q has an unsupported value type", ErrAdmission, name)
	}
}

// validateWriterIdentity checks label and identity keys against the writer
// contracts before any write, so an intent the writers would refuse fails the
// whole claim up front instead of midway through the dispatch.
func validateWriterIdentity(label string, keys []string) error {
	for _, key := range keys {
		if slices.Contains(numericIdentityKeys, key) {
			return fmt.Errorf("%w: identity key %q on %s is numeric in the graph and cannot be supplied as a string", ErrAdmission, key, label)
		}
	}
	if err := generic.ValidateIdentityKeys(label, keys); err != nil {
		return fmt.Errorf("%w: %w", ErrAdmission, err)
	}
	return nil
}

// propertyRow validates the property names of one intent and converts its
// values. It returns the sorted property names and the converted values.
func propertyRow(properties map[string]any, identityKeys []string) ([]string, map[string]any, error) {
	names := sortedAnyKeys(properties)
	values := make(map[string]any, len(names))
	for _, name := range names {
		if err := generic.ValidatePropertyName(name); err != nil {
			return nil, nil, fmt.Errorf("%w: %w", ErrAdmission, err)
		}
		if generic.IsProvenanceProperty(name) {
			return nil, nil, fmt.Errorf("%w: property %q is a host-owned provenance field", ErrAdmission, name)
		}
		if slices.Contains(identityKeys, name) {
			return nil, nil, fmt.Errorf("%w: property %q repeats an identity key", ErrAdmission, name)
		}
		converted, err := graphPropertyValue(name, properties[name])
		if err != nil {
			return nil, nil, err
		}
		values[name] = converted
	}
	return names, values, nil
}

func sortedAnyKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

func sortedStringKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}
