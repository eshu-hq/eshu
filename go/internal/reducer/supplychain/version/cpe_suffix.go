// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package version

import "strings"

func applyCPEVersionSuffix(out *cpeVersion, sep byte, suffix string) bool {
	lower := strings.ToLower(strings.TrimSpace(suffix))
	if lower == "" {
		return false
	}
	if sep == '~' {
		out.tier, out.subRank = -1, 1
		out.qualNums, out.qualExtra = parseSuffixQualifiers(lower)
		return true
	}
	for _, tag := range []struct {
		prefix string
		rank   int
	}{
		{"snapshot", 1}, {"dev", 2}, {"alpha", 3}, {"beta", 4}, {"preview", 5}, {"pre", 6}, {"rc", 7}, {"a", 3}, {"b", 4},
	} {
		if rem, ok := matchSuffixTag(lower, tag.prefix); ok {
			if (tag.prefix == "a" || tag.prefix == "b") && rem != "" && (rem[0] < '0' || rem[0] > '9') && rem[0] != '.' {
				continue
			}
			out.tier, out.subRank = -1, tag.rank
			out.qualNums, out.qualExtra = parseSuffixQualifiers(rem)
			return true
		}
	}
	for _, tag := range []struct {
		prefix string
		rank   int
	}{
		{"patch", 1}, {"sp", 2}, {"p", 3}, {"r", 4},
	} {
		if rem, ok := matchSuffixTag(lower, tag.prefix); ok && rem != "" {
			rem = strings.TrimPrefix(rem, ".")
			if n, rest, ok := splitLeadingDigits(rem); ok && rest == "" {
				out.tier, out.subRank, out.qualNums = 1, tag.rank, []int{n}
				return true
			}
			return false
		}
	}
	return false
}

func matchSuffixTag(lower, prefix string) (string, bool) {
	if !strings.HasPrefix(lower, prefix) {
		return "", false
	}
	rem := lower[len(prefix):]
	if rem == "" || rem[0] == '.' || rem[0] == '-' || (rem[0] >= '0' && rem[0] <= '9') {
		return rem, true
	}
	return "", false
}

func parseSuffixQualifiers(rem string) ([]int, string) {
	rem = strings.TrimLeft(rem, ".-_")
	if rem == "" {
		return nil, ""
	}
	var nums []int
	parts := strings.FieldsFunc(rem, func(r rune) bool { return r == '.' || r == '-' || r == '_' })
	for i, part := range parts {
		n, rest, ok := splitLeadingDigits(part)
		if !ok || rest != "" {
			return nums, strings.Join(parts[i:], ".")
		}
		nums = append(nums, n)
	}
	return nums, ""
}
