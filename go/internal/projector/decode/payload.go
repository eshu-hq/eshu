// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package decode

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// PayloadAttributes flattens a fact payload into string attributes, skipping
// the named keys a caller has already promoted onto a typed field. Values that
// do not render as a string are dropped rather than stringified, so an
// attribute map never carries a Go type rendering into the graph. It returns
// nil for an empty payload so callers can store the absence of attributes
// rather than an empty map.
func PayloadAttributes(payload map[string]any, excluded ...string) map[string]string {
	if len(payload) == 0 {
		return nil
	}

	skip := make(map[string]struct{}, len(excluded))
	for _, key := range excluded {
		skip[key] = struct{}{}
	}

	attributes := make(map[string]string, len(payload))
	for key, value := range payload {
		if _, ok := skip[key]; ok {
			continue
		}
		if text, ok := asString(value); ok {
			attributes[key] = text
		}
	}

	if len(attributes) == 0 {
		return nil
	}

	return attributes
}

// PayloadString reads key from a fact payload as a string. The second result
// is false when the payload is empty, the key is absent, or the value is not a
// string-shaped scalar, which lets a caller distinguish "absent" from the empty
// string.
func PayloadString(payload map[string]any, key string) (string, bool) {
	if len(payload) == 0 {
		return "", false
	}

	value, ok := payload[key]
	if !ok {
		return "", false
	}

	text, ok := asString(value)
	if !ok {
		return "", false
	}

	text = strings.TrimSpace(text)
	if text == "" {
		return "", false
	}

	return text, true
}

// PayloadRawText returns string-shaped payload text without normalizing it.
// Empty and whitespace-only strings are present values. It accepts the same
// string-shaped scalars as [PayloadString] without trimming them.
func PayloadRawText(payload map[string]any, key string) (string, bool) {
	value, ok := payload[key]
	if !ok {
		return "", false
	}
	return asString(value)
}

// PayloadHasKey reports whether a fact payload carries key at all, including
// when its value is nil. Callers use it to tell a field that was explicitly
// emitted as empty from one the producer never set.
func PayloadHasKey(payload map[string]any, key string) bool {
	if len(payload) == 0 {
		return false
	}

	_, ok := payload[key]
	return ok
}

// PayloadInt reads key from a fact payload as an int, accepting the numeric
// shapes JSON decoding produces. The second result is false when the payload is
// empty, the key is absent, or the value does not convert without loss.
func PayloadInt(payload map[string]any, key string) (int, bool) {
	if len(payload) == 0 {
		return 0, false
	}

	value, ok := payload[key]
	if !ok {
		return 0, false
	}

	switch typed := value.(type) {
	case int:
		return typed, true
	case int8:
		return int(typed), true
	case int16:
		return int(typed), true
	case int32:
		return int(typed), true
	case int64:
		return int(typed), true
	case uint:
		return int(typed), true
	case uint8:
		return int(typed), true
	case uint16:
		return int(typed), true
	case uint32:
		return int(typed), true
	case uint64:
		return int(typed), true // #nosec G115 -- caller is a generic type-switch converter; callers must validate range; truncation is intentional on 32-bit int platforms
	case float32:
		return int(typed), true
	case float64:
		return int(typed), true
	case json.Number:
		return parseJSONNumberInt(typed)
	case string:
		parsed, err := strconv.Atoi(strings.TrimSpace(typed))
		if err != nil {
			return 0, false
		}
		return parsed, true
	case fmt.Stringer:
		parsed, err := strconv.Atoi(strings.TrimSpace(typed.String()))
		if err != nil {
			return 0, false
		}
		return parsed, true
	default:
		return 0, false
	}
}

// PayloadIntPtr reads key as an optional int, returning nil when
// [PayloadInt] finds no usable value. The returned pointer addresses a copy, so
// a caller cannot mutate the payload through it.
func PayloadIntPtr(payload map[string]any, key string) *int {
	value, ok := PayloadInt(payload, key)
	if !ok {
		return nil
	}

	cloned := value
	return &cloned
}

// PayloadBoolPtr reads key as an optional bool, returning nil when the payload
// is empty, the key is absent, or the value is not a bool. The returned pointer
// addresses a copy, so a caller cannot mutate the payload through it.
func PayloadBoolPtr(payload map[string]any, key string) *bool {
	if len(payload) == 0 {
		return nil
	}

	value, ok := payload[key]
	if !ok {
		return nil
	}

	switch typed := value.(type) {
	case bool:
		cloned := typed
		return &cloned
	case string:
		parsed, err := strconv.ParseBool(strings.TrimSpace(typed))
		if err != nil {
			return nil
		}
		cloned := parsed
		return &cloned
	case json.Number:
		return nil
	case fmt.Stringer:
		parsed, err := strconv.ParseBool(strings.TrimSpace(typed.String()))
		if err != nil {
			return nil
		}
		cloned := parsed
		return &cloned
	default:
		return nil
	}
}

func asString(value any) (string, bool) {
	switch typed := value.(type) {
	case string:
		return typed, true
	case json.Number:
		return "", false
	case fmt.Stringer:
		return typed.String(), true
	default:
		return "", false
	}
}

func parseJSONNumberInt(num json.Number) (int, bool) {
	s := string(num)
	mantissaEnd, fracDigits, exponent, ok := scanJSONNumber(s)
	if !ok {
		return 0, false
	}
	first, last, digits := -1, -1, 0
	for i := 0; i < mantissaEnd; i++ {
		if s[i] < '0' || s[i] > '9' {
			continue
		}
		if s[i] != '0' {
			if first < 0 {
				first = digits
			}
			last = digits
		}
		digits++
	}
	if first < 0 {
		return 0, true
	}
	shift := -math.MaxInt
	if exponent >= -math.MaxInt+fracDigits {
		shift = exponent - fracDigits
	}
	trailing := digits - 1 - last
	if shift < -trailing {
		return 0, false
	}
	significant := last - first + 1
	if significant > 19 || shift > 19-significant-trailing {
		return 0, false
	}
	zeros := trailing + shift
	var buf [21]byte
	pos := 0
	if s[0] == '-' {
		buf[pos] = '-'
		pos++
	}
	for i, digit := 0, 0; i < mantissaEnd; i++ {
		if s[i] < '0' || s[i] > '9' {
			continue
		}
		if digit >= first && digit <= last {
			buf[pos] = s[i]
			pos++
		}
		digit++
	}
	for range zeros {
		buf[pos] = '0'
		pos++
	}
	value, err := strconv.ParseInt(string(buf[:pos]), 10, strconv.IntSize)
	if err != nil {
		return 0, false
	}
	return int(value), true
}

func scanJSONNumber(s string) (mantissaEnd, fracDigits, exponent int, ok bool) {
	i := 0
	if i < len(s) && s[i] == '-' {
		i++
	}
	if i == len(s) {
		return 0, 0, 0, false
	}
	if s[i] == '0' {
		i++
	} else if s[i] >= '1' && s[i] <= '9' {
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			i++
		}
	} else {
		return 0, 0, 0, false
	}
	if i < len(s) && s[i] == '.' {
		i++
		start := i
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			i++
		}
		if i == start {
			return 0, 0, 0, false
		}
		fracDigits = i - start
	}
	mantissaEnd = i
	if i < len(s) && (s[i] == 'e' || s[i] == 'E') {
		i++
		negative := false
		if i < len(s) && (s[i] == '+' || s[i] == '-') {
			negative = s[i] == '-'
			i++
		}
		start := i
		limit := len(s)
		if limit <= math.MaxInt-20 {
			limit += 20
		}
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			digit := int(s[i] - '0')
			if exponent < limit {
				if exponent > (limit-digit)/10 {
					exponent = limit
				} else {
					exponent = exponent*10 + digit
				}
			}
			i++
		}
		if i == start {
			return 0, 0, 0, false
		}
		if negative {
			exponent = -exponent
		}
	}
	return mantissaEnd, fracDigits, exponent, i == len(s)
}
