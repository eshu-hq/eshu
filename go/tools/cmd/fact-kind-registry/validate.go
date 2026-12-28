// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

const factschemaModulePath = "github.com/eshu-hq/eshu-sdk/factschema"

func resolveFactschemaDir(repoRoot string) (string, error) {
	goDir := filepath.Join(repoRoot, "go")
	// #nosec G204 -- module path and go list arguments are fixed constants.
	cmd := exec.Command("go", "list", "-mod=readonly", "-m", "-f", "{{.Dir}}", factschemaModulePath)
	cmd.Dir = goDir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("fact-kind-registry: resolve %s from %s: %w: %s", factschemaModulePath, goDir, err, strings.TrimSpace(stderr.String()))
	}
	dir := strings.TrimSpace(stdout.String())
	if dir == "" {
		return "", fmt.Errorf("fact-kind-registry: go list returned empty directory for %s in %s", factschemaModulePath, goDir)
	}
	return dir, nil
}

// validatePayloadSchemaReference fails closed when a non-blank payload_schema
// value is not a real file contained in the resolved factschema module's
// schema/ directory. It rejects, in order: a non-clean ref (anything that is
// not equal to its slash-cleaned form, which kills "..", "." and
// trailing-slash segments), a ref outside the canonical prefix, a resolved
// path that escapes schemaDir even after cleaning, a missing file, and a
// directory.
func validatePayloadSchemaReference(schemaDir, family, kind, payloadSchema string) error {
	ref := strings.TrimSpace(payloadSchema)
	if ref == "" {
		return nil
	}
	if ref != path.Clean(ref) {
		return fmt.Errorf("family %q kind %q payload_schema %q is not a clean path (no ., .., or trailing slash); use %s", family, kind, ref, path.Clean(ref))
	}
	wantPrefix := payloadSchemaDir + "/"
	if !strings.HasPrefix(ref, wantPrefix) {
		return fmt.Errorf("family %q kind %q payload_schema %q must be under %s", family, kind, ref, payloadSchemaDir)
	}
	relName := strings.TrimPrefix(ref, wantPrefix)
	abs := filepath.Join(schemaDir, filepath.FromSlash(relName))
	rel, err := filepath.Rel(schemaDir, abs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return fmt.Errorf("family %q kind %q payload_schema %q resolves outside %s", family, kind, ref, payloadSchemaDir)
	}
	info, err := os.Stat(abs)
	if err != nil {
		return fmt.Errorf("family %q kind %q payload_schema %q does not exist: %w", family, kind, ref, err)
	}
	if info.IsDir() {
		return fmt.Errorf("family %q kind %q payload_schema %q is a directory, want a file", family, kind, ref)
	}
	return nil
}

// validateLifecycleMarker fails closed when a non-blank deprecated_in or
// removed_in value is not a canonical MAJOR.MINOR.PATCH semver. These markers
// feed conformance and schema-diff tooling that compares them as versions, so a
// typo like "next" or "2" must never reach the generated source-of-truth
// artifact. It reuses facts.IsCanonicalSchemaVersion so the generator and the
// runtime classifier share one definition of a well-formed version.
func validateLifecycleMarker(family, kind, field, value string) error {
	v := strings.TrimSpace(value)
	if v == "" {
		return nil
	}
	if !facts.IsCanonicalSchemaVersion(v) {
		return fmt.Errorf("family %q kind %q %s %q is not a canonical semver (MAJOR.MINOR.PATCH)", family, kind, field, v)
	}
	return nil
}

// validateFamilyMetadata rejects a family whose required contract fields are
// blank or whose truth profile does not satisfy its extra constraint
// (deterministic requires provider-key independence, optional_semantic requires
// a policy gate).
func validateFamilyMetadata(name string, spec familySpec) error {
	required := map[string]string{
		"lifecycle_owner": spec.LifecycleOwner,
		"reducer_domain":  spec.ReducerDomain,
		"projection_hook": spec.ProjectionHook,
		"admission_hook":  spec.AdmissionHook,
		"read_surface":    spec.ReadSurface,
		"truth_profile":   spec.TruthProfile,
	}
	if spec.AdmissionExempt {
		// An admission-exempt family carries no schema version; it must be
		// left blank so nothing reads its kinds as version-admitted. The
		// per-kind schema_version_overrides map must also be empty: since
		// buildFamilyEntries skips the version branch for exempt families, a
		// non-empty override would be silently dropped, making the YAML look
		// like it declares per-kind version admission while runtime
		// classification stayed unknown_kind. Fail closed on both.
		if strings.TrimSpace(spec.SchemaVersion) != "" {
			return fmt.Errorf("admission-exempt family %q must not set schema_version, got %q", name, spec.SchemaVersion)
		}
		if len(spec.SchemaVersionOverride) != 0 {
			kinds := make([]string, 0, len(spec.SchemaVersionOverride))
			for kind := range spec.SchemaVersionOverride {
				kinds = append(kinds, kind)
			}
			return fmt.Errorf("admission-exempt family %q must not set schema_version_overrides (kinds: %v)", name, sortedUnique(kinds))
		}
	} else {
		required["schema_version"] = spec.SchemaVersion
	}
	for field, value := range required {
		if strings.TrimSpace(value) == "" {
			return fmt.Errorf("family %q missing %s", name, field)
		}
	}
	switch facts.FactKindTruthProfile(spec.TruthProfile) {
	case facts.FactKindTruthDeterministic:
		if !spec.ProviderKeyIndependent {
			return fmt.Errorf("family %q deterministic truth requires provider_key_independent", name)
		}
	case facts.FactKindTruthProviderGated, facts.FactKindTruthFixtureGated:
	case facts.FactKindTruthOptionalSemantic:
		if strings.TrimSpace(spec.PolicyGate) == "" {
			return fmt.Errorf("family %q optional_semantic truth requires policy_gate", name)
		}
	default:
		return fmt.Errorf("family %q unsupported truth_profile %q", name, spec.TruthProfile)
	}
	return nil
}

// validateKindOverrides rejects a per-kind override map whose value is blank or
// whose key is not one of the family's declared kinds, so a stale override
// cannot silently outlive the kind it referenced.
func validateKindOverrides(name, field string, overrides map[string]string, specKinds []string) error {
	if len(overrides) == 0 {
		return nil
	}
	known := make(map[string]struct{}, len(specKinds))
	for _, kind := range specKinds {
		known[kind] = struct{}{}
	}
	for kind, value := range overrides {
		if strings.TrimSpace(value) == "" {
			return fmt.Errorf("family %q %s for kind %q is blank", name, field, kind)
		}
		if _, ok := known[kind]; !ok {
			return fmt.Errorf("family %q %s references unknown kind %q", name, field, kind)
		}
	}
	return nil
}
