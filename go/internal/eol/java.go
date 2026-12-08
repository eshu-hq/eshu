// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package eol

import (
	"strconv"
	"strings"
	"time"
)

// JavaSpec holds a normalized Java runtime and version specification.
type JavaSpec struct {
	// Vendor is the normalized Java distribution slug (for example,
	// "corretto", "temurin", "openjdk", "oracle"), or empty when unspecified.
	Vendor string
	// Major is the canonical Java feature release number (for example, 8, 11, 17, 21).
	Major int
	// Cycle is the string form of Major (for example, "8", "11", "17", "21").
	Cycle string
	// Raw is the original version input before normalization.
	Raw string
}

type javaPrefix struct {
	prefix string
	vendor string
}

// javaVersionPrefixes lists vendor and runtime prefixes that may appear at the
// start of a Java version string (ordered longest-first for greedy matching).
var javaVersionPrefixes = []javaPrefix{
	{prefix: "amazon-corretto", vendor: "corretto"},
	{prefix: "amazon_corretto", vendor: "corretto"},
	{prefix: "eclipse-temurin", vendor: "temurin"},
	{prefix: "eclipse_temurin", vendor: "temurin"},
	{prefix: "adoptopenjdk", vendor: "temurin"},
	{prefix: "oracle-java", vendor: "oracle"},
	{prefix: "oracle-jdk", vendor: "oracle"},
	{prefix: "oracle_jdk", vendor: "oracle"},
	{prefix: "oracle-jre", vendor: "oracle"},
	{prefix: "corretto", vendor: "corretto"},
	{prefix: "temurin", vendor: "temurin"},
	{prefix: "adoptium", vendor: "temurin"},
	{prefix: "openjdk", vendor: "openjdk"},
	{prefix: "open-jdk", vendor: "openjdk"},
	{prefix: "oracle", vendor: "oracle"},
	{prefix: "java", vendor: ""},
	{prefix: "jdk", vendor: ""},
	{prefix: "jre", vendor: ""},
}

// lookupJavaRuntime reports whether runtime denotes Java or a known Java
// distribution alias, returning its normalized vendor slug (empty for plain
// "java"/"jdk"/"jre"/"jvm").
func lookupJavaRuntime(runtime string) (vendor string, isJava bool) {
	switch strings.ToLower(strings.TrimSpace(runtime)) {
	case "java", "jdk", "jre", "jvm":
		return "", true
	case "corretto", "amazon-corretto", "amazon_corretto", "amazoncorretto", "java-corretto":
		return "corretto", true
	case "temurin", "eclipse-temurin", "eclipse_temurin", "eclipsetemurin", "adoptium", "adoptopenjdk":
		return "temurin", true
	case "openjdk", "open-jdk", "open_jdk", "java-openjdk":
		return "openjdk", true
	case "oracle", "oracle-jdk", "oracle_jdk", "oraclejdk", "oracle-java", "oracle-jre", "sun-jdk":
		return "oracle", true
	default:
		return "", false
	}
}

// normalizeJavaVendor maps vendor aliases to a canonical Java vendor slug.
func normalizeJavaVendor(vendor string) string {
	switch strings.ToLower(strings.TrimSpace(vendor)) {
	case "corretto", "amazon-corretto", "amazon_corretto", "amazoncorretto", "amzn":
		return "corretto"
	case "temurin", "eclipse-temurin", "eclipse_temurin", "eclipsetemurin", "adoptium", "adoptopenjdk", "tem":
		return "temurin"
	case "openjdk", "open-jdk", "open_jdk":
		return "openjdk"
	case "oracle", "oracle-jdk", "oracle_jdk", "oraclejdk", "oracle-java", "oracle-jre", "sun", "sun-jdk":
		return "oracle"
	default:
		return ""
	}
}

// NormalizeJava parses a Java runtime, optional vendor, and version string
// into its canonical Java major cycle and normalized vendor. Legacy 1.x
// strings ("1.6", "1.7", "1.8.0_292"), update strings ("8u382", "7u80"),
// modern semver/Corretto strings ("11.0.20", "17.0.8.8.1", "21.0.2+13"), and
// vendor-prefixed specs ("corretto-11.0.20", "temurin-17", "oracle-1.7") are
// normalized; ranges, wildcards, placeholders, and bare "1" return false.
func NormalizeJava(runtime, vendor, version string) (JavaSpec, bool) {
	rtVendor, isJava := lookupJavaRuntime(runtime)
	if !isJava {
		return JavaSpec{}, false
	}

	resolvedVendor := normalizeJavaVendor(vendor)
	if resolvedVendor == "" {
		resolvedVendor = rtVendor
	}

	raw := strings.TrimSpace(version)
	if raw == "" || hasForbiddenVersionChars(raw) {
		return JavaSpec{}, false
	}

	trimmed, prefixVendor := stripJavaVersionPrefix(raw)
	if resolvedVendor == "" && prefixVendor != "" {
		resolvedVendor = prefixVendor
	}
	if trimmed == "" {
		return JavaSpec{}, false
	}

	major, ok := parseJavaMajor(trimmed)
	if !ok {
		return JavaSpec{}, false
	}
	if resolvedVendor == "" {
		resolvedVendor = detectJavaVendorSuffix(trimmed)
	}

	return JavaSpec{
		Vendor: resolvedVendor,
		Major:  major,
		Cycle:  strconv.Itoa(major),
		Raw:    raw,
	}, true
}

func stripJavaVersionPrefix(version string) (string, string) {
	lower := strings.ToLower(version)
	for _, p := range javaVersionPrefixes {
		if !strings.HasPrefix(lower, p.prefix) {
			continue
		}
		rest := version[len(p.prefix):]
		if rest == "" {
			return "", p.vendor
		}
		switch rest[0] {
		case '-', '_', '/', ':':
			return rest[1:], p.vendor
		default:
			if isASCIIByteDigit(rest[0]) {
				return rest, p.vendor
			}
		}
	}
	return version, ""
}

func detectJavaVendorSuffix(version string) string {
	idx := strings.IndexByte(version, '-')
	if idx < 0 || idx+1 >= len(version) {
		return ""
	}
	suffix := strings.ToLower(version[idx+1:])
	for _, part := range strings.Split(suffix, "-") {
		if v := normalizeJavaVendor(part); v != "" {
			return v
		}
	}
	return ""
}

func parseJavaMajor(v string) (int, bool) {
	if len(v) > 1 && (v[0] == 'v' || v[0] == 'V') && isASCIIByteDigit(v[1]) {
		v = v[1:]
	}
	if v == "" || v[len(v)-1] == '+' || v[len(v)-1] == '-' {
		return 0, false
	}

	first, rest, ok := scanDigits(v)
	if !ok || first <= 0 {
		return 0, false
	}

	if first == 1 {
		if len(rest) < 2 || rest[0] != '.' {
			return 0, false
		}
		second, after, ok := scanDigits(rest[1:])
		if !ok || second < 1 || second > 8 {
			return 0, false
		}
		if !validJavaTail(after, true) {
			return 0, false
		}
		return second, true
	}

	if rest == "" {
		return first, true
	}
	if rest[0] == 'u' || rest[0] == 'U' {
		_, after, ok := scanDigits(rest[1:])
		if !ok {
			return 0, false
		}
		if after == "" {
			return first, true
		}
		if after[0] != '-' && after[0] != '+' {
			return 0, false
		}
		return first, validJavaQualifier(after, true)
	}
	if !validJavaTail(rest, false) {
		return 0, false
	}
	return first, true
}

func validJavaTail(tail string, hasDot bool) bool {
	for len(tail) > 0 && tail[0] == '.' {
		hasDot = true
		_, after, ok := scanDigits(tail[1:])
		if !ok {
			return false
		}
		tail = after
	}
	if len(tail) > 0 && tail[0] == '_' {
		_, after, ok := scanDigits(tail[1:])
		if !ok {
			return false
		}
		tail = after
	}
	if tail == "" {
		return true
	}
	if tail[0] != '+' && tail[0] != '-' {
		return false
	}
	return validJavaQualifier(tail, hasDot)
}

func validJavaQualifier(qual string, hasDot bool) bool {
	if len(qual) < 2 {
		return false
	}
	if qual[0] == '-' && !hasDot && isASCIIByteDigit(qual[1]) {
		// Reject bare-major hyphen ranges like "11-17".
		return false
	}
	for i := 1; i < len(qual); i++ {
		if !isValidJavaQualifierChar(qual[i]) {
			return false
		}
	}
	return true
}

func isValidJavaQualifierChar(c byte) bool {
	return isASCIIByteDigit(c) ||
		(c >= 'a' && c <= 'z') ||
		(c >= 'A' && c <= 'Z') ||
		c == '.' || c == '-' || c == '+' || c == '_'
}

func resolveJavaMajor(sn Snapshot, vendor string, major int, now time.Time) Answer {
	ans := newUnknownAnswerForSnapshot(sn, now)
	if sn.loadErr != nil {
		return ans
	}
	ans.Product = "java"
	ans.Vendor = vendor

	found, matched := lookupJavaCycle(sn, vendor, major)
	if !matched {
		ans.Reason = "no matching java cycle in snapshot"
		return ans
	}
	return populateAnswer(ans, found, now)
}

func lookupJavaCycle(sn Snapshot, vendor string, major int) (cycle, bool) {
	if vendor != "" {
		if cycles, ok := sn.Products[vendor]; ok {
			if c, matched := matchCycle(cycles, major, 0, false); matched {
				return c, true
			}
		}
		if sn.catalog != nil {
			if cycles, ok := sn.catalog.javaVendors[vendor]; ok {
				if c, matched := matchCycle(cycles, major, 0, false); matched {
					return c, true
				}
			}
		}
	}
	if cycles, ok := sn.Products["java"]; ok {
		return matchCycle(cycles, major, 0, false)
	}
	return cycle{}, false
}

func scanDigits(s string) (int, string, bool) {
	i := 0
	for i < len(s) && isASCIIByteDigit(s[i]) {
		i++
	}
	if i == 0 {
		return 0, s, false
	}
	n, err := strconv.Atoi(s[:i])
	if err != nil {
		return 0, s, false
	}
	return n, s[i:], true
}

func isASCIIByteDigit(b byte) bool {
	return b >= '0' && b <= '9'
}

func hasForbiddenVersionChars(s string) bool {
	return strings.ContainsAny(s, "<>=^~*,[]()|&${}? \t\r\n")
}
