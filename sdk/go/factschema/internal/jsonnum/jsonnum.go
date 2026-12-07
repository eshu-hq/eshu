// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package jsonnum

import (
	"fmt"
	"math"
	"strconv"
)

// shape records only bounded indices and an exponent clamped to token length.
// Clamping cannot change an int64 result: beyond that limit a nonzero mantissa
// is necessarily out of range or fractional.
type shape struct {
	mantissaEnd int
	fracDigits  int
	exponent    int
}

// Valid reports whether s conforms to the complete RFC 8259 JSON number
// grammar.
func Valid(s string) bool {
	_, ok := scan(s)
	return ok
}

// scan validates the complete RFC 8259 JSON number grammar. It keeps scanning
// after exponent saturation, so malformed suffixes cannot hide behind overflow.
func scan(s string) (shape, bool) {
	var sh shape
	i := 0
	if i < len(s) && s[i] == '-' {
		i++
	}
	if i == len(s) {
		return sh, false
	}
	if s[i] == '0' {
		i++
	} else if s[i] >= '1' && s[i] <= '9' {
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			i++
		}
	} else {
		return sh, false
	}
	if i < len(s) && s[i] == '.' {
		i++
		start := i
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			i++
		}
		if i == start {
			return sh, false
		}
		sh.fracDigits = i - start
	}
	sh.mantissaEnd = i
	if i < len(s) && (s[i] == 'e' || s[i] == 'E') {
		i++
		negative := false
		if i < len(s) && (s[i] == '+' || s[i] == '-') {
			negative = s[i] == '-'
			i++
		}
		start := i
		// A token this long cannot be represented in memory; the guard keeps
		// the limit arithmetic safe even at the maximum theoretical string size.
		limit := len(s)
		if limit <= math.MaxInt-20 {
			limit += 20
		}
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			digit := int(s[i] - '0')
			if sh.exponent < limit {
				if sh.exponent > (limit-digit)/10 {
					sh.exponent = limit
				} else {
					sh.exponent = sh.exponent*10 + digit
				}
			}
			i++
		}
		if i == start {
			return sh, false
		}
		if negative {
			sh.exponent = -sh.exponent
		}
	}
	return sh, i == len(s)
}

// ParseInteger converts a mathematically integral RFC 8259 JSON decimal into a
// signed integer of width bits (1..64) without float rounding, exponent
// expansion, or storage proportional to token length. A second linear scan
// identifies significant digits; only up to 19 digits plus a sign are copied
// before strconv.ParseInt checks the target width.
//
// Error messages are bounded and never echo arbitrary-length input tokens.
func ParseInteger(s string, bits int) (int64, error) {
	if bits < 1 || bits > 64 {
		return 0, fmt.Errorf("invalid integer bit width %d", bits)
	}
	sh, ok := scan(s)
	if !ok {
		return 0, fmt.Errorf("invalid JSON number")
	}
	first, last, digits := -1, -1, 0
	for i := 0; i < sh.mantissaEnd; i++ {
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
		return 0, nil
	}
	shift := -math.MaxInt
	if sh.exponent >= -math.MaxInt+sh.fracDigits {
		shift = sh.exponent - sh.fracDigits
	}
	trailing := digits - 1 - last
	if shift < -trailing {
		return 0, fmt.Errorf("non-integral JSON number")
	}
	significant := last - first + 1
	if significant > 19 || shift > 19-significant-trailing {
		return 0, fmt.Errorf("JSON number out of int%d range", bits)
	}
	zeros := trailing + shift
	var buf [21]byte
	pos := 0
	if s[0] == '-' {
		buf[pos] = '-'
		pos++
	}
	for i, digit := 0, 0; i < sh.mantissaEnd; i++ {
		if s[i] < '0' || s[i] > '9' {
			continue
		}
		if digit >= first && digit <= last {
			buf[pos] = s[i]
			pos++
		}
		digit++
	}
	for i := 0; i < zeros; i++ {
		buf[pos] = '0'
		pos++
	}
	value, err := strconv.ParseInt(string(buf[:pos]), 10, bits)
	if err != nil {
		return 0, fmt.Errorf("JSON number out of int%d range", bits)
	}
	return value, nil
}
