// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package schedule

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"golang.org/x/mod/semver"
)

// DefaultReconcileInterval is the coordinator's fallback reconcile cadence.
const DefaultReconcileInterval = 30 * time.Second

// ScanIntervalConfigKey is the optional per-instance configuration field that
// widens one collector instance's scheduled-scan bucket.
const ScanIntervalConfigKey = "scan_interval"

const (
	// DerivedTargetSkipReasonAdmissionUnauthorized marks a planned binding the
	// scanner authority refused to prove during target admission.
	DerivedTargetSkipReasonAdmissionUnauthorized = "derived_target_admission_unauthorized"
	// DerivedTargetSkipReasonConflictingDuplicate marks a plan dropped because
	// two bindings carried conflicting claims for the same source observation.
	DerivedTargetSkipReasonConflictingDuplicate = "derived_target_conflicting_duplicate"
)

// ParseScanInterval decodes scan_interval from one collector instance
// configuration document.
func ParseScanInterval(raw string) (time.Duration, bool, error) {
	var decoded map[string]json.RawMessage
	normalized := strings.TrimSpace(raw)
	if !strings.HasPrefix(normalized, "{") {
		return 0, false, nil
	}
	if err := json.Unmarshal([]byte(normalized), &decoded); err != nil {
		return 0, false, fmt.Errorf("decode collector configuration %s: %w", ScanIntervalConfigKey, err)
	}
	rawValue, present := decoded[ScanIntervalConfigKey]
	if !present {
		return 0, false, nil
	}
	return ParseScanIntervalValue(rawValue)
}

// ParseScanIntervalValue decodes the JSON value stored under
// ScanIntervalConfigKey.
func ParseScanIntervalValue(rawValue json.RawMessage) (time.Duration, bool, error) {
	if len(rawValue) == 0 {
		return 0, false, nil
	}
	var text string
	if err := json.Unmarshal(rawValue, &text); err != nil || JSONTypeName(rawValue) != "string" {
		return 0, false, fmt.Errorf("%s must be a duration string, got %s", ScanIntervalConfigKey, JSONTypeName(rawValue))
	}
	value := strings.TrimSpace(text)
	if value == "" {
		return 0, false, nil
	}
	parsed, err := time.ParseDuration(value)
	if err != nil {
		return 0, false, fmt.Errorf("%s: %w", ScanIntervalConfigKey, err)
	}
	return parsed, true, nil
}

// JSONTypeName names the JSON type of one raw value from its first byte.
func JSONTypeName(raw json.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return "null"
	}
	switch trimmed[0] {
	case '"':
		return "string"
	case '{':
		return "object"
	case '[':
		return "array"
	case 't', 'f':
		return "boolean"
	case 'n':
		return "null"
	default:
		return "number"
	}
}

// NonVersionOwnedDependencyPrefix reports whether lower, an already lowercased
// dependency version, names a source location rather than a published version.
func NonVersionOwnedDependencyPrefix(lower string) bool {
	for _, prefix := range []string{
		"file:",
		"git+",
		"git://",
		"github:",
		"gitlab:",
		"http:",
		"https:",
		"link:",
		"npm:",
		"portal:",
		"workspace:",
	} {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return false
}

// ExactOwnedDependencyVersionForEcosystem reports the version the vulnerability
// derivation queries for a stored dependency in the OSV ecosystem named.
func ExactOwnedDependencyVersionForEcosystem(ecosystem string, raw string) (string, bool) {
	version := strings.TrimSpace(raw)
	if !exactOwnedDependencyVersionSyntaxAllowed(version) {
		return "", false
	}
	if unresolvedOwnedDependencyVersion(ecosystem, version) {
		return "", false
	}
	if ecosystem != "go" {
		return version, true
	}
	if !strings.HasPrefix(version, "v") || !semver.IsValid(version) {
		return "", false
	}
	return version, true
}

func unresolvedOwnedDependencyVersion(ecosystem string, version string) bool {
	if strings.ContainsAny(version, "${}@") {
		return true
	}
	if ecosystem != "pypi" && strings.Contains(version, "!") {
		return true
	}
	return strings.HasPrefix(strings.ToLower(version), "latest.")
}

func exactOwnedDependencyVersionSyntaxAllowed(version string) bool {
	if version == "" {
		return false
	}
	lower := strings.ToLower(version)
	if lower == "latest" || NonVersionOwnedDependencyPrefix(lower) {
		return false
	}
	if lower == "main" || lower == "master" || lower == "develop" ||
		lower == "release" ||
		strings.HasPrefix(lower, "dev-") ||
		strings.HasPrefix(lower, "release-") ||
		strings.HasPrefix(lower, "feature-") ||
		strings.HasPrefix(lower, "bugfix-") ||
		strings.HasPrefix(lower, "hotfix-") ||
		strings.HasSuffix(lower, "-dev") ||
		strings.Contains(lower, "snapshot") {
		return false
	}
	if strings.ContainsAny(version, "<>^~*=|, []()/:\\") ||
		strings.Contains(version, ".+") ||
		strings.HasSuffix(version, "+") ||
		strings.Contains(lower, " - ") ||
		strings.Contains(lower, ".x") ||
		strings.Contains(lower, "x.") {
		return false
	}
	return true
}
