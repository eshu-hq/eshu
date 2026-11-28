// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package workflow

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/scope"
)

type desiredCollectorInstanceConfig struct {
	InstanceID    string          `json:"instance_id"`
	CollectorKind string          `json:"collector_kind"`
	Mode          string          `json:"mode"`
	Enabled       bool            `json:"enabled"`
	Bootstrap     bool            `json:"bootstrap"`
	ClaimsEnabled bool            `json:"claims_enabled"`
	DisplayName   string          `json:"display_name"`
	Configuration json.RawMessage `json:"configuration"`
}

// ParseDesiredCollectorInstancesJSON parses operator-supplied collector
// instance JSON into the desired workflow shape shared by coordinators and
// claim-aware collector runtimes.
func ParseDesiredCollectorInstancesJSON(raw string) ([]DesiredCollectorInstance, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}

	var decoded []desiredCollectorInstanceConfig
	if err := json.Unmarshal([]byte(trimmed), &decoded); err != nil {
		return nil, fmt.Errorf("parse collector instances JSON: %w", err)
	}

	instances := make([]DesiredCollectorInstance, 0, len(decoded))
	for _, candidate := range decoded {
		instance := DesiredCollectorInstance{
			InstanceID:    strings.TrimSpace(candidate.InstanceID),
			CollectorKind: scope.CollectorKind(strings.TrimSpace(candidate.CollectorKind)),
			Mode:          CollectorMode(strings.TrimSpace(candidate.Mode)),
			Enabled:       candidate.Enabled,
			Bootstrap:     candidate.Bootstrap,
			ClaimsEnabled: candidate.ClaimsEnabled,
			DisplayName:   strings.TrimSpace(candidate.DisplayName),
			Configuration: string(candidate.Configuration),
		}
		if strings.TrimSpace(instance.Configuration) == "" {
			instance.Configuration = "{}"
		}
		instances = append(instances, instance)
	}
	return instances, nil
}

// CanonicalCollectorConfiguration returns the document PostgreSQL jsonb stores
// for a collector instance configuration, so every derivation that must agree
// with the scheduler and the status reader (which read configuration::text
// back from jsonb) can run on one input before anything is written.
//
// The contract mirrors the jsonb rules that change what a decoder sees: in
// every object, at every depth and inside arrays, keys that decode to the same
// string collapse to the last value, kept whole with no merging; keys are
// emitted ordered by byte length, then bytewise; arrays keep their order;
// scalars are copied byte for byte, so number literals and string escapes are
// never rewritten; the output is compact. A blank configuration becomes "{}".
// duplicateKeys counts the object members dropped by the collapse, so a caller
// can warn without naming keys or values. Only invalid JSON returns an error.
// The function is idempotent.
func CanonicalCollectorConfiguration(raw string) (canonical string, duplicateKeys int, err error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "{}", 0, nil
	}
	if !json.Valid([]byte(trimmed)) {
		return "", 0, fmt.Errorf("canonicalize collector configuration: invalid JSON")
	}
	var out bytes.Buffer
	if err := canonicalizeJSONValue(&out, []byte(trimmed), &duplicateKeys); err != nil {
		return "", 0, fmt.Errorf("canonicalize collector configuration: %w", err)
	}
	return out.String(), duplicateKeys, nil
}

// canonicalizeJSONValue writes the canonical form of one valid JSON value.
func canonicalizeJSONValue(out *bytes.Buffer, value []byte, duplicateKeys *int) error {
	value = bytes.TrimSpace(value)
	switch value[0] {
	case '{':
		return canonicalizeJSONObject(out, value, duplicateKeys)
	case '[':
		var elements []json.RawMessage
		if err := json.Unmarshal(value, &elements); err != nil {
			return fmt.Errorf("decode array: %w", err)
		}
		out.WriteByte('[')
		for i, element := range elements {
			if i > 0 {
				out.WriteByte(',')
			}
			if err := canonicalizeJSONValue(out, element, duplicateKeys); err != nil {
				return err
			}
		}
		out.WriteByte(']')
		return nil
	default:
		out.Write(value)
		return nil
	}
}

type canonicalMember struct {
	key   string
	value json.RawMessage
}

// canonicalizeJSONObject collapses duplicate decoded keys to the last value and
// writes the members in jsonb order.
func canonicalizeJSONObject(out *bytes.Buffer, value []byte, duplicateKeys *int) error {
	decoder := json.NewDecoder(bytes.NewReader(value))
	if _, err := decoder.Token(); err != nil {
		return fmt.Errorf("read object start: %w", err)
	}
	members := make([]canonicalMember, 0, 8)
	index := make(map[string]int, 8)
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return fmt.Errorf("read object key: %w", err)
		}
		key, ok := token.(string)
		if !ok {
			return fmt.Errorf("object key is not a string")
		}
		var member json.RawMessage
		if err := decoder.Decode(&member); err != nil {
			return fmt.Errorf("read object value: %w", err)
		}
		if at, seen := index[key]; seen {
			members[at].value = member
			*duplicateKeys++
			continue
		}
		index[key] = len(members)
		members = append(members, canonicalMember{key: key, value: member})
	}
	sort.Slice(members, func(i, j int) bool {
		if len(members[i].key) != len(members[j].key) {
			return len(members[i].key) < len(members[j].key)
		}
		return members[i].key < members[j].key
	})
	out.WriteByte('{')
	for i, member := range members {
		if i > 0 {
			out.WriteByte(',')
		}
		encodedKey, err := encodeJSONString(member.key)
		if err != nil {
			return err
		}
		out.Write(encodedKey)
		out.WriteByte(':')
		if err := canonicalizeJSONValue(out, member.value, duplicateKeys); err != nil {
			return err
		}
	}
	out.WriteByte('}')
	return nil
}

// encodeJSONString encodes s without HTML escaping so the canonical text stays
// readable; the decoded key is identical either way.
func encodeJSONString(s string) ([]byte, error) {
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(s); err != nil {
		return nil, fmt.Errorf("encode object key: %w", err)
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}
