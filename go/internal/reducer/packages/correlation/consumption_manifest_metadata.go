// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package correlation

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/packageidentity"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
)

func packageManifestMetadataString(payload map[string]any, key string) string {
	if value := payloadcore.PayloadStr(payload, key); value != "" {
		return value
	}
	raw, ok := payload["entity_metadata"].(map[string]any)
	if !ok {
		return ""
	}
	return payloadcore.PayloadStr(raw, key)
}

// packageManifestObservedVersion returns the observed version only for rows
// the parser left resolved. An unresolved row keeps its literal text as the
// value, so even exact-looking text (a single '!', semver build metadata) is
// a requested range, not an observation (issue #9101). Rows that predate the
// resolution-state key keep the syntactic behavior below.
func packageManifestObservedVersion(payload map[string]any, packageManager string, lockfile bool) string {
	if !packageManifestCanObserveExactVersion(packageManager, lockfile) {
		return ""
	}
	if packageManifestMetadataString(payload, "dependency_resolution_state") == "unresolved" {
		return ""
	}
	for _, key := range []string{"resolved_version", "value"} {
		value := sanitizePipRequirementSpecifier(packageManager, packageManifestMetadataString(payload, key))
		if version, ok := payloadcore.ExactManifestDependencyVersion(value); ok {
			return version
		}
	}
	return ""
}

func packageManifestCanObserveExactVersion(packageManager string, lockfile bool) bool {
	switch packageidentity.NormalizeEcosystem(packageidentity.Ecosystem(packageManager)) {
	case packageidentity.EcosystemCargo, packageidentity.EcosystemNuGet:
		return lockfile
	default:
		return true
	}
}

func packageManifestRequestedRange(payload map[string]any, packageManager string) string {
	return sanitizePipRequirementSpecifier(packageManager, payloadcore.FirstNonBlank(
		packageManifestMetadataString(payload, "requested_range"),
		packageManifestMetadataString(payload, "requested_version"),
		packageManifestMetadataString(payload, "value"),
	))
}

// sanitizePipRequirementSpecifier strips trailing pip per-requirement flags
// (such as `--hash=sha256:...` from `pip-compile --generate-hashes`) that
// older parser runs concatenated onto PyPI requirement values (#12883).
func sanitizePipRequirementSpecifier(packageManager, raw string) string {
	if packageidentity.NormalizeEcosystem(packageidentity.Ecosystem(packageManager)) != packageidentity.EcosystemPyPI {
		return raw
	}
	cut := len(raw)
	for _, flag := range []string{
		"--hash=",
		"--global-option=",
		"--install-option=",
		"--config-settings=",
		"--no-binary=",
		"--only-binary=",
	} {
		if idx := strings.Index(raw, flag); idx >= 0 && idx < cut {
			cut = idx
		}
	}
	if cut == len(raw) {
		return raw
	}
	return strings.TrimSpace(raw[:cut])
}

func packageManifestMetadataStrings(payload map[string]any, key string) []string {
	values := payloadOrderedStrings(payload, key)
	if len(values) > 0 {
		return values
	}
	raw, ok := payload["entity_metadata"].(map[string]any)
	if !ok {
		return nil
	}
	return payloadOrderedStrings(raw, key)
}

// payloadOrderedStrings forwards to [payloadcore.PayloadOrderedStrings].
func payloadOrderedStrings(payload map[string]any, key string) []string {
	return payloadcore.PayloadOrderedStrings(payload, key)
}

func packageManifestMetadataInt(payload map[string]any, key string) int {
	if value := packageManifestMetadataString(payload, key); value != "" {
		parsed, _ := strconv.Atoi(value)
		return parsed
	}
	return 0
}

func packageManifestMetadataBool(payload map[string]any, key string) *bool {
	raw := packageManifestMetadataString(payload, key)
	if raw == "" {
		return nil
	}
	value := strings.EqualFold(raw, "true")
	return &value
}

// packageManifestMetadataBoolValue returns the metadata boolean for key as a
// plain bool, defaulting to false when missing. It is used for flags whose
// absence and false value carry the same meaning, such as lockfile and
// source_ambiguous, where only true changes downstream behavior.
func packageManifestMetadataBoolValue(payload map[string]any, key string) bool {
	value := packageManifestMetadataBool(payload, key)
	return value != nil && *value
}

// centralFlagText returns a payload flag as the readiness SQL reads it: a
// missing key and null are empty, only ASCII blanks are trimmed (the set BTRIM
// takes in the postgres package's NotCentralVersionDeclarationSQL), and a
// literal "<nil>" is ordinary text. It differs on purpose from
// packageManifestMetadataString, whose strings.TrimSpace also strips Unicode
// spaces such as NBSP and NEL and whose PayloadStr blanks "<nil>": with that
// rule a NBSP-padded "true" would be a pin here and consumption in the
// sidecar and readiness count. It mirrors the postgres package's helper of
// the same name instead of importing it, because the reducer must not depend
// on storage.
func centralFlagText(payload map[string]any, key string) string {
	if payload == nil {
		return ""
	}
	value, ok := payload[key]
	if !ok || value == nil {
		return ""
	}
	return strings.Trim(fmt.Sprint(value), " \t\n\r\f\v")
}

// ConsumptionKeys returns the registry-identity join keys for this manifest
// dependency, in the same "ecosystem\x00name" form as PackageConsumptionKeys.
// It is the one place a dependency row becomes keys, so an sbt row joins the
// Maven identity of its published artifact (sbt_binary_artifact for `%%`, the
// exact name for `%`) and never the unsuffixed organization:name; see
// packageidentity.ManifestConsumptionKeys for the rules. names are the name
// forms the caller wants matched, such as DependencyName.
func (d PackageManifestDependency) ConsumptionKeys(names ...string) []string {
	identityKeys := packageidentity.ManifestConsumptionKeys(packageidentity.ManifestKeyInput{
		PackageManager:    d.PackageManager,
		Names:             names,
		SBTCrossVersion:   d.SBTCrossVersion,
		SBTBinaryArtifact: d.SBTBinaryArtifact,
	})
	keys := make([]string, 0, len(identityKeys))
	for _, key := range identityKeys {
		keys = append(keys, string(key.Ecosystem)+"\x00"+key.PackageName)
	}
	return payloadcore.UniqueSortedStrings(keys)
}
