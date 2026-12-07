// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package v1

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
)

func TestAttributeInt64(t *testing.T) {
	t.Parallel()

	t.Run("accepts absent, nil, integral float64, int types, and exact json.Number integers", func(t *testing.T) {
		if got, err := attributeInt64(nil, "attributes.count", "count"); err != nil || got != nil {
			t.Fatalf("absent = (%v, %v), want (nil, nil)", got, err)
		}
		if got, err := attributeInt64(map[string]any{"count": nil}, "attributes.count", "count"); err != nil || got != nil {
			t.Fatalf("nil = (%v, %v), want (nil, nil)", got, err)
		}
		for _, tc := range []struct {
			name string
			in   any
			want int64
		}{
			{name: "float64", in: float64(42), want: 42},
			{name: "zero_float64", in: float64(0), want: 0},
			{name: "negative_float64", in: float64(-17), want: -17},
			{name: "min_int64_float64", in: float64(math.MinInt64), want: math.MinInt64},
			{name: "int", in: int(7), want: 7},
			{name: "negative_int", in: int(-42), want: -42},
			{name: "int32", in: int32(9), want: 9},
			{name: "int64", in: int64(123456789012), want: 123456789012},
			{name: "min_int64", in: int64(math.MinInt64), want: math.MinInt64},
			{name: "max_int64", in: int64(math.MaxInt64), want: math.MaxInt64},
			{name: "json_number_plain", in: json.Number("8080"), want: 8080},
			{name: "json_number_negative", in: json.Number("-42"), want: -42},
			{name: "json_number_decimal_zero", in: json.Number("1.0"), want: 1},
			{name: "json_number_exponent", in: json.Number("1e2"), want: 100},
			{name: "json_number_exponent_1e3", in: json.Number("1e3"), want: 1000},
			{name: "json_number_negative_zero", in: json.Number("-0"), want: 0},
			{name: "json_number_min_int64", in: json.Number("-9223372036854775808"), want: math.MinInt64},
			{name: "json_number_max_int64", in: json.Number("9223372036854775807"), want: math.MaxInt64},
			{name: "json_number_beyond_float64_precision", in: json.Number("9007199254740993"), want: 9007199254740993},
		} {
			got, err := attributeInt64(map[string]any{"count": tc.in}, "attributes.count", "count")
			if err != nil {
				t.Fatalf("%s: unexpected error: %v", tc.name, err)
			}
			if got == nil || *got != tc.want {
				t.Fatalf("%s: got %v, want %d", tc.name, got, tc.want)
			}
		}
	})

	t.Run("rejects non-integral floats, overflow, non-numbers, and bad json.Number", func(t *testing.T) {
		badValues := []struct {
			name string
			in   any
		}{
			{name: "string", in: "42"},
			{name: "bool", in: true},
			{name: "slice", in: []any{1}},
			{name: "fractional_float64", in: float64(1.5)},
			{name: "nan", in: math.NaN()},
			{name: "pos_inf", in: math.Inf(1)},
			{name: "neg_inf", in: math.Inf(-1)},
			{name: "float64_max_int64_rounds_to_2_63", in: float64(math.MaxInt64)},
			{name: "float64_overflow", in: float64(1e30)},
			{name: "json_number_empty", in: json.Number("")},
			{name: "json_number_leading_plus", in: json.Number("+1")},
			{name: "json_number_leading_zero", in: json.Number("01")},
			{name: "json_number_neg_leading_zero", in: json.Number("-01")},
			{name: "json_number_fractional", in: json.Number("42.5")},
			{name: "json_number_overflow_pos", in: json.Number("9223372036854775808")},
			{name: "json_number_overflow_neg", in: json.Number("-9223372036854775809")},
			{name: "json_number_not_a_number", in: json.Number("not-a-number")},
		}
		for _, tc := range badValues {
			_, err := attributeInt64(map[string]any{"count": tc.in}, "attributes.count", "count")
			assertShapeError(t, err, "attributes.count")
		}
	})

	t.Run("4KB invalid json.Number produces bounded error without echoing input", func(t *testing.T) {
		huge := json.Number(strings.Repeat("9", 4096) + "x")
		_, err := attributeInt64(map[string]any{"count": huge}, "attributes.count", "count")
		assertShapeError(t, err, "attributes.count")
		if len(err.Error()) > 128 {
			t.Fatalf("error length = %d, want <= 128: %q", len(err.Error()), err.Error())
		}
		if strings.Contains(err.Error(), "99999999") {
			t.Fatalf("error echoed arbitrary-length json.Number input: %q", err.Error())
		}
	})
}
