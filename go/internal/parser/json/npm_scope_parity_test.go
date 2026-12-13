// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package json

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/parser/shared"
)

func TestParsePackageJSONEmitsRuntimeDevOptionalAndPeerScopes(t *testing.T) {
	t.Parallel()

	path := writeJSONTestFile(t, "package.json", `{
  "dependencies": {"express": "^4.18.2"},
  "devDependencies": {"vitest": "^2.0.0"},
  "optionalDependencies": {"fsevents": "^2.3.3"},
  "peerDependencies": {"react": ">=18"}
}`)

	payload, err := Parse(path, false, shared.Options{}, Config{})
	if err != nil {
		t.Fatalf("Parse(package.json) error = %v", err)
	}
	rows, ok := payload["variables"].([]map[string]any)
	if !ok {
		t.Fatalf("variables = %T, want []map[string]any", payload["variables"])
	}
	got := dependencyRowsByName(rows)

	assertNPMDependencyScope(t, got["express"], "dependencies", "runtime", false)
	assertNPMDependencyScope(t, got["vitest"], "devDependencies", "dev", true)
	assertNPMDependencyScope(t, got["fsevents"], "optionalDependencies", "optional", false)
	assertNPMDependencyScope(t, got["react"], "peerDependencies", "peer", false)
}

func TestParsePackageLockEmitsExactVersionScopeFlags(t *testing.T) {
	t.Parallel()

	path := writeJSONTestFile(t, "package-lock.json", `{
  "name": "demo",
  "lockfileVersion": 3,
  "packages": {
    "": {
      "dependencies": {"express": "^4.18.2"},
      "devDependencies": {"vitest": "^2.0.0"},
      "optionalDependencies": {"fsevents": "^2.3.3"},
      "peerDependencies": {"react": ">=18"}
    },
    "node_modules/express": {"version": "4.18.2"},
    "node_modules/vitest": {"version": "2.0.0", "dev": true},
    "node_modules/fsevents": {"version": "2.3.3", "optional": true},
    "node_modules/react": {"version": "18.3.1"}
  }
}`)

	payload, err := Parse(path, false, shared.Options{}, Config{})
	if err != nil {
		t.Fatalf("Parse(package-lock.json) error = %v", err)
	}
	rows, ok := payload["variables"].([]map[string]any)
	if !ok {
		t.Fatalf("variables = %T, want []map[string]any", payload["variables"])
	}
	got := dependencyRowsByName(rows)

	assertNPMDependencyScope(t, got["express"], "package-lock", "runtime", false)
	assertNPMDependencyScope(t, got["vitest"], "package-lock", "dev", true)
	assertNPMDependencyScope(t, got["fsevents"], "package-lock", "optional", false)
	assertNPMDependencyScope(t, got["react"], "package-lock", "peer", false)
	assertPackageLockChain(t, got["react"], []string{"react"}, 1, true)
}

func assertNPMDependencyScope(
	t *testing.T,
	row map[string]any,
	wantSection string,
	wantScope string,
	wantDev bool,
) {
	t.Helper()
	if row == nil {
		t.Fatalf("dependency row missing")
	}
	if got := row["package_manager"]; got != "npm" {
		t.Fatalf("package_manager = %#v, want npm", got)
	}
	if got := row["section"]; got != wantSection {
		t.Fatalf("section = %#v, want %q", got, wantSection)
	}
	if got := row["dependency_scope"]; got != wantScope {
		t.Fatalf("dependency_scope = %#v, want %q", got, wantScope)
	}
	if got := row["development_dependency"]; got != wantDev {
		t.Fatalf("development_dependency = %#v, want %v", got, wantDev)
	}
}

func TestParsePackageJSONEmitsNormalizedManifestOwner(t *testing.T) {
	t.Parallel()

	path := writeJSONTestFile(t, "package.json", `{
  "name": "  @Acme/Shared-SDK  ",
  "dependencies": {"react": "^18.2.0"}
}`)
	payload, err := Parse(path, false, shared.Options{}, Config{})
	if err != nil {
		t.Fatalf("Parse(package.json) error = %v", err)
	}
	manifest, ok := payload["package_manifest"].(map[string]any)
	if !ok {
		t.Fatalf("package_manifest = %#v, want map[string]any", payload["package_manifest"])
	}
	if got, want := manifest["ecosystem"], "npm"; got != want {
		t.Fatalf("ecosystem = %#v, want %q", got, want)
	}
	if got, want := manifest["name"], "@acme/shared-sdk"; got != want {
		t.Fatalf("name = %#v, want %q", got, want)
	}
	if got, want := manifest["raw_name"], "@Acme/Shared-SDK"; got != want {
		t.Fatalf("raw_name = %#v, want %q", got, want)
	}

	unnamedPath := writeJSONTestFile(t, "package.json", `{"name": 42, "dependencies": {"react": "^18.2.0"}}`)
	unnamedPayload, err := Parse(unnamedPath, false, shared.Options{}, Config{})
	if err != nil {
		t.Fatalf("Parse(unnamed package.json) error = %v", err)
	}
	if _, exists := unnamedPayload["package_manifest"]; exists {
		t.Fatalf("unexpected package_manifest for non-string name: %#v", unnamedPayload["package_manifest"])
	}
}

func TestParseComposerJSONEmitsNormalizedManifestOwner(t *testing.T) {
	t.Parallel()

	path := writeJSONTestFile(t, "composer.json", `{
  "name": "Acme/PHP-SDK",
  "require": {"acme/core-utils": "^1.0"},
  "require-dev": {"phpunit/phpunit": "^11.0"}
}`)
	payload, err := Parse(path, false, shared.Options{}, Config{})
	if err != nil {
		t.Fatalf("Parse(composer.json) error = %v", err)
	}
	manifest, ok := payload["package_manifest"].(map[string]any)
	if !ok {
		t.Fatalf("package_manifest = %#v, want map[string]any", payload["package_manifest"])
	}
	if got, want := manifest["ecosystem"], "composer"; got != want {
		t.Fatalf("ecosystem = %#v, want %q", got, want)
	}
	if got, want := manifest["name"], "acme/php-sdk"; got != want {
		t.Fatalf("name = %#v, want %q", got, want)
	}
	if got, want := manifest["raw_name"], "Acme/PHP-SDK"; got != want {
		t.Fatalf("raw_name = %#v, want %q", got, want)
	}

	invalidPath := writeJSONTestFile(t, "composer.json", `{"name": "not-a-vendor-name", "require": {}}`)
	invalidPayload, err := Parse(invalidPath, false, shared.Options{}, Config{})
	if err != nil {
		t.Fatalf("Parse(invalid composer.json) error = %v", err)
	}
	if _, exists := invalidPayload["package_manifest"]; exists {
		t.Fatalf("unexpected package_manifest for invalid composer name: %#v", invalidPayload["package_manifest"])
	}
}
