// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package decode

import (
	"encoding/json"
	"math"
	"strconv"
	"strings"
	"testing"
)

func TestPayloadIntHandlesJSONNumberAndExactInt64(t *testing.T) {
	t.Parallel()

	validCases := []struct {
		name  string
		value any
		want  int
	}{
		{name: "plain json.Number", value: json.Number("42"), want: 42},
		{name: "exponent integer 7e0", value: json.Number("7e0"), want: 7},
		{name: "exponent integer 1e3", value: json.Number("1e3"), want: 1000},
		{name: "negative zero", value: json.Number("-0"), want: 0},
		{name: "compensating exponent", value: json.Number("1000e-3"), want: 1},
		{name: "decimal integral 7.0", value: json.Number("7.0"), want: 7},
		{name: "leading zero decimal 0.00000000000000000001e20", value: json.Number("0.00000000000000000001e20"), want: 1},
		{name: "long compensating token", value: json.Number("1" + strings.Repeat("0", 1000) + "e-1000"), want: 1},
	}
	if strconv.IntSize == 64 {
		validCases = append(validCases,
			struct {
				name  string
				value any
				want  int
			}{name: "json.Number 2^53+1", value: json.Number("9007199254740993"), want: 9007199254740993},
			struct {
				name  string
				value any
				want  int
			}{name: "int64 2^53+1", value: int64(9007199254740993), want: 9007199254740993},
			struct {
				name  string
				value any
				want  int
			}{name: "json.Number MaxInt64", value: json.Number("9223372036854775807"), want: math.MaxInt},
			struct {
				name  string
				value any
				want  int
			}{name: "json.Number MinInt64", value: json.Number("-9223372036854775808"), want: math.MinInt},
		)
	}

	for _, tc := range validCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, ok := PayloadInt(map[string]any{"start_line": tc.value}, "start_line")
			if !ok || got != tc.want {
				t.Fatalf("PayloadInt(%T(%v)) = (%d, %t), want (%d, true)", tc.value, tc.value, got, ok, tc.want)
			}
		})
	}

	invalidCases := []json.Number{
		"7.5",
		"1.5e0",
		"1e-2",
		"9223372036854775808",
		"-9223372036854775809",
		"-100000000000000000001",
		"1234567890123456789e10",
		"10000000000e12",
		".0",
		"1e30",
		"1e309",
		"",
		"NaN",
		"Inf",
		"+7",
		"07",
		"7 ",
	}
	for _, raw := range invalidCases {
		t.Run("reject/"+string(raw), func(t *testing.T) {
			t.Parallel()
			if got, ok := PayloadInt(map[string]any{"start_line": raw}, "start_line"); ok || got != 0 {
				t.Fatalf("PayloadInt(json.Number(%q)) = (%d, %t), want (0, false)", raw, got, ok)
			}
		})
	}
}

func TestJSONNumberIsNeverStringifiedByPayloadAccessors(t *testing.T) {
	t.Parallel()

	payload := map[string]any{
		"name":        "service-a",
		"start_line":  json.Number("7e0"),
		"issue_count": json.Number("9007199254740993"),
		"flag_num":    json.Number("1"),
	}

	if got, ok := PayloadString(payload, "start_line"); ok || got != "" {
		t.Fatalf("PayloadString(json.Number) = (%q, %t), want (\"\", false)", got, ok)
	}
	if got, ok := PayloadRawText(payload, "issue_count"); ok || got != "" {
		t.Fatalf("PayloadRawText(json.Number) = (%q, %t), want (\"\", false)", got, ok)
	}
	if got := PayloadBoolPtr(payload, "flag_num"); got != nil {
		t.Fatalf("PayloadBoolPtr(json.Number(\"1\")) = %v, want nil", *got)
	}

	attrs := PayloadAttributes(payload)
	if len(attrs) != 1 || attrs["name"] != "service-a" {
		t.Fatalf("PayloadAttributes() = %#v, want only {\"name\": \"service-a\"} (no json.Number stringification)", attrs)
	}
}
