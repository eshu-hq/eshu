// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cpe

import (
	"strconv"
	"strings"
)

func normalizeObservedVersion(raw string) string {
	v := strings.TrimSpace(raw)
	v = strings.TrimPrefix(v, "v")
	v = strings.TrimPrefix(v, "V")
	if v == "" || v == "*" || v == "-" {
		return ""
	}
	return v
}

// compareVersions compares two dot/hyphen separated software versions conservatively.
func compareVersions(a, b string) (int, bool) {
	pa, okA := parseVersionParts(a)
	pb, okB := parseVersionParts(b)
	if !okA || !okB {
		return 0, false
	}
	maxLen := len(pa.nums)
	if len(pb.nums) > maxLen {
		maxLen = len(pb.nums)
	}
	for i := 0; i < maxLen; i++ {
		var va, vb int
		if i < len(pa.nums) {
			va = pa.nums[i]
		}
		if i < len(pb.nums) {
			vb = pb.nums[i]
		}
		if va < vb {
			return -1, true
		}
		if va > vb {
			return 1, true
		}
	}
	if pa.pre != pb.pre {
		if pa.pre == "" {
			return 1, true
		}
		if pb.pre == "" {
			return -1, true
		}
		return comparePrerelease(pa.pre, pb.pre), true
	}
	return 0, true
}

func comparePrerelease(a, b string) int {
	for a != "" || b != "" {
		ta, restA, numA := nextPreToken(a)
		tb, restB, numB := nextPreToken(b)
		if ta == "" && tb == "" {
			return 0
		}
		if ta == "" {
			return -1
		}
		if tb == "" {
			return 1
		}
		if numA != numB {
			if numA {
				return -1
			}
			return 1
		}
		if numA {
			na := strings.TrimLeft(ta, "0")
			nb := strings.TrimLeft(tb, "0")
			if len(na) != len(nb) {
				return cmpLen(len(na), len(nb))
			}
			if na != nb {
				return strings.Compare(na, nb)
			}
		} else if ta != tb {
			return strings.Compare(ta, tb)
		}
		a, b = restA, restB
	}
	return 0
}

func cmpLen(a, b int) int {
	if a < b {
		return -1
	}
	return 1
}

func nextPreToken(s string) (string, string, bool) {
	for len(s) > 0 && (s[0] == '.' || s[0] == '-') {
		s = s[1:]
	}
	if s == "" {
		return "", "", false
	}
	isDigit := s[0] >= '0' && s[0] <= '9'
	i := 1
	for i < len(s) {
		if s[i] == '.' || s[i] == '-' || (s[i] >= '0' && s[i] <= '9') != isDigit {
			break
		}
		i++
	}
	return s[:i], s[i:], isDigit
}

type parsedVersion struct {
	nums []int
	pre  string
}

func parseJavaUpdateSuffix(upd string) (string, bool) {
	var digits string
	switch {
	case strings.HasPrefix(upd, "update"):
		digits = upd[len("update"):]
	case strings.HasPrefix(upd, "u"):
		digits = upd[len("u"):]
	default:
		return "", false
	}
	if digits == "" || !isASCIIAllDigits(digits) {
		return "", false
	}
	return digits, true
}

func isASCIIAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func parseVersionParts(raw string) (parsedVersion, bool) {
	cleaned := strings.TrimSpace(raw)
	if cleaned == "" {
		return parsedVersion{}, false
	}
	// Strip SemVer build metadata (+...) before prerelease handling so
	// "17.0.8+7" == "17.0.8" and "2.0.0-rc1+5" retains prerelease "rc1".
	if plusIdx := strings.IndexByte(cleaned, '+'); plusIdx > 0 {
		cleaned = cleaned[:plusIdx]
	}
	// Trim non-prerelease Maven/RPM qualifiers like .Final, .RELEASE, .GA
	// while keeping .SP<n> service-pack numbers for ordering (.SP1 < .SP2).
	for _, suffix := range []string{".final", ".release", ".ga"} {
		lower := strings.ToLower(cleaned)
		if idx := strings.Index(lower, suffix); idx > 0 {
			cleaned = cleaned[:idx]
		}
	}
	var pre string
	if idx := strings.IndexByte(cleaned, '-'); idx > 0 {
		tail := strings.ToLower(cleaned[idx+1:])
		cleaned = cleaned[:idx]
		if !isReleaseQualifier(tail) {
			pre = tail
		}
	}
	fields := strings.Split(cleaned, ".")
	nums := make([]int, 0, len(fields))
	for i, field := range fields {
		if field == "" {
			continue
		}
		n, err := strconv.Atoi(field)
		if err != nil {
			lowerField := strings.ToLower(field)
			if lowerField == "sp" {
				continue
			}
			if strings.HasPrefix(lowerField, "sp") {
				if spNum, spErr := strconv.Atoi(lowerField[2:]); spErr == nil {
					nums = append(nums, spNum)
					continue
				}
			}
			// Handle Java-style update segments such as 0_292 or 8u382.
			if uIdx := strings.IndexAny(lowerField, "u_"); uIdx > 0 {
				hi, err1 := strconv.Atoi(field[:uIdx])
				lo, err2 := strconv.Atoi(field[uIdx+1:])
				if err1 == nil && err2 == nil {
					if len(fields) == 1 && i == 0 && lowerField[uIdx] == 'u' && hi >= 5 && hi <= 8 {
						nums = append(nums, 1, hi, 0, lo)
					} else {
						nums = append(nums, hi, lo)
					}
					continue
				}
			}
			return parsedVersion{}, false
		}
		nums = append(nums, n)
	}
	if len(nums) == 0 {
		return parsedVersion{}, false
	}
	return parsedVersion{nums: nums, pre: pre}, true
}

func isReleaseQualifier(q string) bool {
	switch q {
	case "final", "release", "ga":
		return true
	default:
		if len(q) >= 2 && q[0] == 'r' && isASCIIAllDigits(q[1:]) {
			return true
		}
		tag := q
		if dot := strings.IndexByte(q, '.'); dot > 0 && isASCIIAllDigits(q[:dot]) {
			tag = q[dot+1:]
		}
		for _, pref := range []struct {
			name      string
			needDigit bool
		}{
			{"amzn", false},
			{"rhel", false},
			{"el", true},
			{"fc", true},
		} {
			if !strings.HasPrefix(tag, pref.name) {
				continue
			}
			rest := tag[len(pref.name):]
			if rest == "" {
				return !pref.needDigit
			}
			if isReleaseTagDigitsSuffix(rest) {
				return true
			}
		}
		return false
	}
}

func isReleaseTagDigitsSuffix(s string) bool {
	if s == "" || s[0] < '0' || s[0] > '9' {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && c != '.' && c != '_' {
			return false
		}
	}
	return true
}

func formatVersionCPE23(vendor, product, version string) string {
	return "cpe:2.3:a:" + vendor + ":" + product + ":" + version + ":*:*:*:*:*:*:*"
}

func normalizeCPEProbeVersion(raw string) string {
	v := normalizeObservedVersion(raw)
	if plusIdx := strings.IndexByte(v, '+'); plusIdx > 0 {
		v = v[:plusIdx]
	}
	v = strings.ToLower(strings.TrimSpace(v))
	if v == "" || v == "*" || v == "-" || strings.ContainsAny(v, " \t\r\n") {
		return ""
	}
	return strings.NewReplacer(`\`, `\\`, `:`, `\:`).Replace(v)
}
