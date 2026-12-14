// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fenced

import (
	"encoding/json"
	"fmt"
	"strconv"
	"time"
)

// FormatInt renders an integer cell.
func FormatInt(v int64) string { return strconv.FormatInt(v, 10) }

// FormatTime renders a timestamptz cell in UTC RFC 3339 with nanoseconds.
func FormatTime(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

// FormatOptionalTime renders a nullable timestamptz cell: nil or zero is ”.
func FormatOptionalTime(t *time.Time) string {
	if t == nil || t.IsZero() {
		return ""
	}
	return FormatTime(*t)
}

// FormatOptionalBool renders a nullable boolean cell: nil is ”.
func FormatOptionalBool(v *bool) string {
	if v == nil {
		return ""
	}
	return strconv.FormatBool(*v)
}

// JSONStrings encodes values as a JSON array for a TextArray cell.
func JSONStrings(values []string) string {
	if len(values) == 0 {
		return "[]"
	}
	encoded, _ := json.Marshal(values)
	return string(encoded)
}

// JSONValue encodes value for a JSONB cell. empty is returned for a nil
// value so the column default shape ('[]' or '{}') stays stable.
func JSONValue(value any, empty string) (string, error) {
	if value == nil {
		return empty, nil
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return "", fmt.Errorf("encode jsonb cell: %w", err)
	}
	if string(encoded) == "null" {
		return empty, nil
	}
	return string(encoded), nil
}
