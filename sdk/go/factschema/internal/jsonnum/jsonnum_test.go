// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package jsonnum

import (
	"math"
	"strings"
	"testing"
)

func TestValid(t *testing.T) {
	t.Parallel()

	valid := []string{
		"0", "-0", "1", "-1", "42", "1.0", "0.5", "-0.001",
		"1e0", "1E0", "1e+10", "1e-10", "1.25e-3",
		"-0e999999999999999999999",
		"9223372036854775807", "-9223372036854775808",
	}
	for _, in := range valid {
		if !Valid(in) {
			t.Errorf("Valid(%q) = false, want true", in)
		}
	}

	invalid := []string{
		"", "-", "+1", "01", "-01", "1.", ".1", "1e", "1e+", "1e-",
		" 1", "1 ", "1_0", "0x10", "NaN", "Inf", "-Inf",
		"1e" + strings.Repeat("9", 10000) + "x",
	}
	for _, in := range invalid {
		if Valid(in) {
			t.Errorf("Valid(%q) = true, want false", in)
		}
	}
}

func TestParseInteger64BitBoundariesAndExponents(t *testing.T) {
	t.Parallel()

	valid := map[string]int64{
		"0":                                  0,
		"-0":                                 0,
		"0.000":                              0,
		"-0.0":                               0,
		"-0e999999999999999999999":           0,
		"0e-999999999999999999999":           0,
		"1":                                  1,
		"-1":                                 -1,
		"1.0":                                1,
		"1e3":                                1000,
		"1E+3":                               1000,
		"1000e-3":                            1,
		"1.2300e2":                           123,
		"0.0001e4":                           1,
		"9007199254740991":                   9007199254740991,
		"9007199254740992":                   9007199254740992,
		"9007199254740993":                   9007199254740993,
		"-9007199254740993":                  -9007199254740993,
		"9223372036854775807":                math.MaxInt64,
		"-9223372036854775808":               math.MinInt64,
		"123456789012345678900000000000e-11": 1234567890123456789,
		"1" + strings.Repeat("0", 10000) + "e-10000": 1,
	}
	for input, want := range valid {
		got, err := ParseInteger(input, 64)
		if err != nil || got != want {
			t.Errorf("ParseInteger(%q, 64) = (%d, %v), want (%d, nil)", input, got, err, want)
		}
	}
}

func TestParseInteger32BitBoundaries(t *testing.T) {
	t.Parallel()

	cases := []struct {
		input   string
		want    int64
		wantErr string
	}{
		{input: "0", want: 0},
		{input: "-0", want: 0},
		{input: "2147483647", want: math.MaxInt32},
		{input: "-2147483648", want: math.MinInt32},
		{input: "2.147483647e9", want: math.MaxInt32},
		{input: "2147483648", wantErr: "JSON number out of int32 range"},
		{input: "-2147483649", wantErr: "JSON number out of int32 range"},
		{input: "1e30", wantErr: "JSON number out of int32 range"},
	}
	for _, tc := range cases {
		got, err := ParseInteger(tc.input, 32)
		if tc.wantErr == "" {
			if err != nil || got != tc.want {
				t.Errorf("ParseInteger(%q, 32) = (%d, %v), want (%d, nil)", tc.input, got, err, tc.want)
			}
			continue
		}
		if err == nil || err.Error() != tc.wantErr {
			t.Errorf("ParseInteger(%q, 32) error = %v, want %q", tc.input, err, tc.wantErr)
		}
	}
}

func TestParseIntegerErrorsAreClassifiedAndBounded(t *testing.T) {
	t.Parallel()

	invalidGrammar := []string{
		"", "-", "+1", "01", "-01", "1.", ".1", "1e", "1e+", "1e-",
		" 1", "1 ", "1_0", "0x10", "NaN", "Inf",
		"1e" + strings.Repeat("9", 10000) + "x",
	}
	for _, in := range invalidGrammar {
		_, err := ParseInteger(in, 64)
		if err == nil || err.Error() != "invalid JSON number" {
			t.Errorf("ParseInteger(%q, 64) error = %v, want %q", in, err, "invalid JSON number")
		}
	}

	nonIntegral := []string{
		"1.5", "-0.1", "0.00001", "1e-1", "1e-1000",
		"1.0000000000000000001", "1e-999999999999999999",
	}
	for _, in := range nonIntegral {
		_, err := ParseInteger(in, 64)
		if err == nil || err.Error() != "non-integral JSON number" {
			t.Errorf("ParseInteger(%q, 64) error = %v, want %q", in, err, "non-integral JSON number")
		}
	}

	overflow64 := []string{
		"9223372036854775808",
		"-9223372036854775809",
		"1e19",
		"1e99999999999999999",
		strings.Repeat("9", 10000),
	}
	for _, in := range overflow64 {
		_, err := ParseInteger(in, 64)
		if err == nil || err.Error() != "JSON number out of int64 range" {
			t.Errorf("ParseInteger(%q, 64) error = %v, want %q", in, err, "JSON number out of int64 range")
		}
		if err != nil && len(err.Error()) > 128 {
			t.Errorf("error length %d exceeds 128 for %d-byte input", len(err.Error()), len(in))
		}
	}

	for _, badBits := range []int{0, -1, 65} {
		if _, err := ParseInteger("1", badBits); err == nil {
			t.Errorf("ParseInteger(\"1\", %d) succeeded, want error", badBits)
		}
	}
}
