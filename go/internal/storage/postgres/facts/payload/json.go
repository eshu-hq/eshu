// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package payloadstore

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"

	contractfactload "github.com/eshu-hq/eshu/go/internal/contract/fact/load"
	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"
	"github.com/eshu-hq/eshu/go/internal/facts"
)

var (
	// ErrInvalidFactPayload reports malformed, non-object, or trailing-token
	// fact payload JSON without echoing raw payload bytes.
	ErrInvalidFactPayload = errors.New("invalid fact payload json")
	// ErrFactPayloadNumberOutOfRange reports a JSON number outside finite
	// float64 range without echoing raw payload bytes.
	ErrFactPayloadNumberOutOfRange = errors.New("fact payload number out of float64 range")
)

// MarshalPayload encodes payload as Postgres-JSONB-safe JSON. An empty or nil
// payload marshals to the empty object "{}" rather than "null".
func MarshalPayload(payload map[string]any) ([]byte, error) {
	if len(payload) == 0 {
		return []byte("{}"), nil
	}

	data, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}

	data = sanitizeJSONB(data)
	if !json.Valid(data) {
		return []byte("{}"), nil
	}

	return data, nil
}

// sanitizeJSONB cleans marshaled JSON bytes for Postgres JSONB compatibility.
//
// Postgres JSONB rejects \u0000 escapes and raw control bytes. Source payloads
// may contain these bytes when repositories include binary or non-UTF-8 content.
func sanitizeJSONB(data []byte) []byte {
	needsSanitize := false
	for _, b := range data {
		if b < 0x20 && b != '\t' && b != '\n' && b != '\r' {
			needsSanitize = true
			break
		}
	}
	if !needsSanitize && !bytes.Contains(data, []byte(`\u0000`)) {
		return data
	}

	data = stripUnescapedJSONNulls(data)

	cleaned := make([]byte, 0, len(data))
	for _, b := range data {
		if b < 0x20 && b != '\t' && b != '\n' && b != '\r' {
			continue
		}
		cleaned = append(cleaned, b)
	}

	return cleaned
}

// stripUnescapedJSONNulls removes JSON null escapes while preserving source
// text that contains the six literal characters \u0000. JSON encodes that
// literal text with an escaped backslash (\\u0000); removing the suffix from
// the escaped form corrupts the JSON and can discard the entire fact payload.
func stripUnescapedJSONNulls(data []byte) []byte {
	const nullEscape = `\u0000`

	var cleaned []byte
	copyStart := 0
	for i := 0; i+len(nullEscape) <= len(data); i++ {
		if !bytes.Equal(data[i:i+len(nullEscape)], []byte(nullEscape)) {
			continue
		}

		precedingBackslashes := 0
		for j := i - 1; j >= 0 && data[j] == '\\'; j-- {
			precedingBackslashes++
		}
		if precedingBackslashes%2 != 0 {
			continue
		}

		if cleaned == nil {
			cleaned = make([]byte, 0, len(data)-len(nullEscape))
		}
		cleaned = append(cleaned, data[copyStart:i]...)
		copyStart = i + len(nullEscape)
		i = copyStart - 1
	}
	if cleaned == nil {
		return data
	}
	return append(cleaned, data[copyStart:]...)
}

// UnmarshalPayload decodes a JSONB payload column into a map. Empty input, or
// a decoded empty object, returns a nil map with no error.
func UnmarshalPayload(raw []byte) (map[string]any, error) {
	if len(raw) == 0 {
		return nil, nil
	}

	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, fmt.Errorf("decode payload json: %w", err)
	}
	if len(payload) == 0 {
		return nil, nil
	}

	return payload, nil
}

// UnmarshalFactPayload decodes a fact JSONB payload column into a map while
// preserving exact signed 64-bit integers. Empty input, JSON null, or an empty
// object "{}" returns a nil map with no error, matching [UnmarshalPayload].
//
// Numbers are decoded via json.Decoder.UseNumber and normalized recursively
// across maps and slices so no json.Number escapes to downstream consumers or
// Neo4j drivers:
//   - Integral JSON numbers without '.' that fit in signed int64 (including
//     exponent-integral forms like 7e0, 1e18, -0, and values > 2^53) become
//     int64.
//   - Any literal containing '.' (such as 1.0 or 0.85), any fractional value
//     (such as 1e-2), and any integral value outside signed int64 range (such
//     as 9223372036854775808 or 1e30) become finite float64.
//   - Malformed JSON, non-object JSON, trailing tokens, and non-finite or
//     out-of-float64-range numbers fail closed with a bounded classified error
//     wrapping [ErrInvalidFactPayload] or [ErrFactPayloadNumberOutOfRange]
//     without echoing raw payload bytes.
func UnmarshalFactPayload(raw []byte) (map[string]any, error) {
	if len(raw) == 0 {
		return nil, nil
	}

	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()

	var payload map[string]any
	if err := dec.Decode(&payload); err != nil {
		return nil, fmt.Errorf("decode fact payload json: %w", ErrInvalidFactPayload)
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, fmt.Errorf("decode fact payload json: %w", ErrInvalidFactPayload)
	}
	if len(payload) == 0 {
		return nil, nil
	}
	if err := normalizeFactPayloadMap(payload); err != nil {
		return nil, err
	}

	return payload, nil
}

func normalizeFactPayloadMap(m map[string]any) error {
	for k, v := range m {
		switch typed := v.(type) {
		case json.Number:
			normalized, err := normalizeFactNumber(typed)
			if err != nil {
				return err
			}
			m[k] = normalized
		case map[string]any:
			if err := normalizeFactPayloadMap(typed); err != nil {
				return err
			}
		case []any:
			if err := normalizeFactPayloadSlice(typed); err != nil {
				return err
			}
		}
	}
	return nil
}

func normalizeFactPayloadSlice(items []any) error {
	for i, v := range items {
		switch typed := v.(type) {
		case json.Number:
			normalized, err := normalizeFactNumber(typed)
			if err != nil {
				return err
			}
			items[i] = normalized
		case map[string]any:
			if err := normalizeFactPayloadMap(typed); err != nil {
				return err
			}
		case []any:
			if err := normalizeFactPayloadSlice(typed); err != nil {
				return err
			}
		}
	}
	return nil
}

func normalizeFactNumber(num json.Number) (any, error) {
	s := string(num)
	if strings.IndexByte(s, '.') < 0 {
		if strings.IndexByte(s, 'e') < 0 && strings.IndexByte(s, 'E') < 0 {
			if value, err := strconv.ParseInt(s, 10, 64); err == nil {
				return value, nil
			}
		} else if value, ok := parseExactJSONInt64(s); ok {
			return value, nil
		}
	}

	value, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsInf(value, 0) || math.IsNaN(value) {
		return nil, fmt.Errorf("decode fact payload json: %w", ErrFactPayloadNumberOutOfRange)
	}
	return value, nil
}

// parseExactJSONInt64 converts a mathematically integral RFC 8259 JSON number
// token into a signed int64 without float rounding or exponent expansion.
func parseExactJSONInt64(s string) (int64, bool) {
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
	value, err := strconv.ParseInt(string(buf[:pos]), 10, 64)
	if err != nil {
		return 0, false
	}
	return value, true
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

// EmptyToNil returns nil for an empty string, or value otherwise. Callers use
// it to bind optional string columns as SQL NULL instead of "".
func EmptyToNil(value string) any {
	if value == "" {
		return nil
	}

	return value
}

// EmptyToDefault returns fallback when value is empty, or value otherwise.
func EmptyToDefault(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

// DecodeTypedFilePayload decodes raw file-fact payload bytes into the used
// fields only. Clean shapes decode in one struct-driven pass; hostile shapes
// fall back to the tolerant map conversion. It errors only on malformed
// JSON; a shape mismatch at any field decodes as absent, never as an error.
func DecodeTypedFilePayload(raw []byte) (contractsupply.TypedFilePayload, error) {
	if typed, err := contractsupply.DecodeTypedFilePayloadFast(raw); err == nil {
		return typed, nil
	}
	wide, err := UnmarshalFactPayload(raw)
	if err != nil {
		return contractsupply.TypedFilePayload{}, err
	}
	return contractsupply.TypedFilePayloadFromMap(wide), nil
}

// ProjectTypedFileEnvelope rebuilds the envelope the existing per-file bodies
// read, carrying ONLY the used keys. Parity between the index built from
// these envelopes and the index built from full map-decoded envelopes proves
// a typed decode of the used fields is sufficient.
func ProjectTypedFileEnvelope(typed contractsupply.TypedFilePayload, factID, scopeID string, tombstone bool) facts.Envelope {
	return facts.Envelope{
		FactID: factID, ScopeID: scopeID, FactKind: contractfactload.FactKindFile,
		Payload: contractsupply.ProjectTypedFilePayloadMap(typed), IsTombstone: tombstone,
	}
}

// DecodeTypedFileEnvelope is the storage seam over the typed file-payload
// decode: it decodes raw file-fact payload bytes into the used fields only
// and projects the trimmed envelope the per-file bodies read. FactID,
// ScopeID, and the tombstone bit travel outside the payload column, so the
// caller supplies them; generation, observed-at, and source-ref metadata
// stays with the caller's row scan. It errors only on malformed JSON.
func DecodeTypedFileEnvelope(raw []byte, factID, scopeID string, tombstone bool) (facts.Envelope, error) {
	typed, err := DecodeTypedFilePayload(raw)
	if err != nil {
		return facts.Envelope{}, err
	}
	return ProjectTypedFileEnvelope(typed, factID, scopeID, tombstone), nil
}
