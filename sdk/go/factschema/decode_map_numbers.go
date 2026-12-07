// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factschema

import (
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"strconv"

	"github.com/eshu-hq/eshu/sdk/go/factschema/internal/jsonnum"
)

// jsonNumberToInt64 coerces a number-preserving json.Number, a JSONB-native
// float64, or an in-memory int/int32/int64 into an int64. json.Number uses
// exact decimal value semantics; the historical input types retain their
// previous behavior.
func jsonNumberToInt64(raw any) (int64, error) {
	switch n := raw.(type) {
	case json.Number:
		return jsonnum.ParseInteger(string(n), 64)
	case float64:
		if math.Trunc(n) != n {
			return 0, fmt.Errorf("want integer, got non-integral number %v", n)
		}
		// int64 uses >= here (unlike jsonNumberToInt32's >) on purpose:
		// math.MaxInt64 is not exactly representable as float64, so the constant
		// rounds up to 2^63 in this comparison. A float64 that reaches 2^63 would
		// overflow int64(n), so it must be rejected; every representable int64
		// value below it (at most 2^63-2048 at this magnitude) still passes.
		if n < math.MinInt64 || n >= math.MaxInt64 {
			return 0, fmt.Errorf("number %v out of int64 range", n)
		}
		return int64(n), nil
	case int:
		return int64(n), nil
	case int32:
		return int64(n), nil
	case int64:
		return n, nil
	default:
		return 0, fmt.Errorf("want number, got %T", raw)
	}
}

// jsonNumberToFloat64 coerces a number-preserving json.Number, a JSONB-native
// float64, or an in-memory float32/int/int32/int64 into a float64. json.Number
// must have valid JSON number grammar and a finite float64 value. Historical
// input types retain their previous behavior.
func jsonNumberToFloat64(raw any) (float64, error) {
	switch n := raw.(type) {
	case json.Number:
		if !jsonnum.Valid(string(n)) {
			return 0, fmt.Errorf("invalid JSON number")
		}
		value, err := n.Float64()
		if err != nil || math.IsInf(value, 0) || math.IsNaN(value) {
			return 0, fmt.Errorf("JSON number out of float64 range")
		}
		return value, nil
	case float64:
		return n, nil
	case float32:
		return float64(n), nil
	case int:
		return float64(n), nil
	case int32:
		return float64(n), nil
	case int64:
		return float64(n), nil
	default:
		return 0, fmt.Errorf("want number, got %T", raw)
	}
}

// jsonNumberToInt32 coerces a number-preserving json.Number, a JSONB-native
// float64, or an in-memory int/int32/int64 into an int32.
//
// It fails closed: a non-integral float (for example a port of 8080.5) or a
// value outside the int32 range is rejected with an error rather than silently
// truncated or wrapped, so a malformed number dead-letters the fact as
// input_invalid instead of projecting a wrong port/hop-limit into the graph.
// This mirrors encoding/json, which returns an UnmarshalTypeError when a JSON
// number does not fit the target int32.
func jsonNumberToInt32(raw any) (int32, error) {
	switch n := raw.(type) {
	case json.Number:
		value, err := parseJSONInteger(string(n), 32)
		if err != nil {
			return 0, err
		}
		if value < math.MinInt32 || value > math.MaxInt32 {
			return 0, fmt.Errorf("JSON number out of int32 range")
		}
		return int32(value), nil
	case float64:
		if math.Trunc(n) != n {
			return 0, fmt.Errorf("want integer, got non-integral number %v", n)
		}
		if n < math.MinInt32 || n > math.MaxInt32 {
			return 0, fmt.Errorf("number %v out of int32 range", n)
		}
		return int32(n), nil
	case int:
		if int64(n) < math.MinInt32 || int64(n) > math.MaxInt32 {
			return 0, fmt.Errorf("number %v out of int32 range", n)
		}
		return int32(n), nil
	case int32:
		return n, nil
	case int64:
		if n < math.MinInt32 || n > math.MaxInt32 {
			return 0, fmt.Errorf("number %v out of int32 range", n)
		}
		return int32(n), nil
	default:
		return 0, fmt.Errorf("want number, got %T", raw)
	}
}

// jsonNumberToInt coerces a number-preserving json.Number, a JSONB-native
// float64, or an in-memory int/int32/int64 into a platform int (for example
// secretsiam/v1's VaultACLPolicyRule.PathDepth).
//
// The json.Number path checks the platform width; historical inputs delegate
// to jsonNumberToInt64 and retain their prior behavior. A
// float64 can be integral yet still exceed int64 range (for example 1e300):
// int(n) on such a value is implementation-defined and would silently project
// a wrong depth, so it must dead-letter as input_invalid instead. int is
// 64-bit on every Eshu build target, so the int64->int cast is lossless.
func jsonNumberToInt(raw any) (int, error) {
	if number, ok := raw.(json.Number); ok {
		value, err := jsonnum.ParseInteger(string(number), strconv.IntSize)
		return int(value), err
	}
	n, err := jsonNumberToInt64(raw)
	if err != nil {
		return 0, err
	}
	return int(n), nil
}

// parseJSONInteger delegates to internal/jsonnum.ParseInteger so root payload
// decoding and subpackages share one RFC 8259 integer grammar.
func parseJSONInteger(s string, bits int) (int64, error) {
	return jsonnum.ParseInteger(s, bits)
}

// assignNumberSlice handles the integer collections that contain preserved
// JSON numbers. Other collection shapes retain the legacy whole-value decoder.
// Legacy members use their original JSON conversion, including null-to-zero.
// The destination is updated only after every fresh element succeeds.
func assignNumberSlice(field reflect.Value, raw any) (error, bool) {
	kind := field.Type().Elem().Kind()
	if kind != reflect.Int && kind != reflect.Int32 {
		return nil, false
	}
	values, ok := raw.([]any)
	if !ok {
		return nil, false
	}
	containsNumber := false
	for _, value := range values {
		if _, ok := value.(json.Number); ok {
			containsNumber = true
			break
		}
	}
	if !containsNumber {
		return nil, false
	}
	result := reflect.MakeSlice(field.Type(), len(values), len(values))
	for i, value := range values {
		var err error
		if _, ok := value.(json.Number); ok {
			err = assignField(result.Index(i), value)
		} else {
			err = jsonRoundTripValue(result.Index(i), value)
		}
		if err != nil {
			return fmt.Errorf("element %d: %w", i, err), true
		}
	}
	field.Set(result)
	return nil, true
}
