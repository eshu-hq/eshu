// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// crossplanePackageContentEnvelope builds a git content fact the way the
// collector emits it (content_path/content_body), which is the fact shape
// that carries raw YAML into discoverFromEnvelopeWithIndex.
func crossplanePackageContentEnvelope(sourceRepoID, filePath, body string) facts.Envelope {
	return facts.Envelope{
		ScopeID: sourceRepoID,
		Payload: map[string]any{
			"repo_id":      sourceRepoID,
			"content_path": filePath,
			"content_body": body,
		},
	}
}

// crossplanePackageCatalog is a catalog shaped like RepositoryCatalogEntry
// output: RepoID first, then name, then the owner/name repo_slug.
func crossplanePackageCatalog() []CatalogEntry {
	return []CatalogEntry{
		{
			RepoID:    "repo-gitops",
			Aliases:   []string{"repo-gitops", "platform-gitops", "example-org/platform-gitops"},
			RemoteURL: "https://github.com/example-org/platform-gitops",
		},
		{
			RepoID:    "repo-configuration-platform",
			Aliases:   []string{"repo-configuration-platform", "configuration-platform", "example-org/configuration-platform"},
			RemoteURL: "https://github.com/example-org/configuration-platform",
		},
		{
			RepoID:    "repo-configuration-base",
			Aliases:   []string{"repo-configuration-base", "configuration-base", "example-org/configuration-base"},
			RemoteURL: "https://github.com/example-org/configuration-base",
		},
		{
			RepoID:    "repo-provider-internal",
			Aliases:   []string{"repo-provider-internal", "provider-internal", "example-org/provider-internal"},
			RemoteURL: "https://github.com/example-org/provider-internal",
		},
		{
			RepoID:    "repo-function-render",
			Aliases:   []string{"repo-function-render", "function-render", "example-org/function-render"},
			RemoteURL: "https://github.com/example-org/function-render",
		},
		{
			// A fork that shares its name with the upstream community provider.
			// Only an owner-qualified ref naming example-org may reach it.
			RepoID:    "repo-provider-aws-fork",
			Aliases:   []string{"repo-provider-aws-fork", "provider-aws", "example-org/provider-aws"},
			RemoteURL: "https://github.com/example-org/provider-aws",
		},
	}
}

func crossplanePackageInstallManifest(kind, name, pkg string) string {
	return "apiVersion: pkg.crossplane.io/v1\n" +
		"kind: " + kind + "\n" +
		"metadata:\n  name: " + name + "\n" +
		"spec:\n  package: " + pkg + "\n"
}

func TestDiscoverCrossplanePackageInstallLinksPackageToSourceRepository(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		kind       string
		pkg        string
		wantTarget string
		wantMode   string
		wantValue  string
	}{
		{
			name: "registry host with owner path", kind: "Configuration",
			pkg:        "ghcr.io/example-org/configuration-platform:v1.4.0",
			wantTarget: "repo-configuration-platform", wantMode: "owner_slug", wantValue: "example-org/configuration-platform",
		},
		{
			name: "host-less owner path", kind: "Configuration",
			pkg:        "example-org/configuration-base:v0.2.0",
			wantTarget: "repo-configuration-base", wantMode: "owner_slug", wantValue: "example-org/configuration-base",
		},
		{
			name: "registry host with port keeps the port out of the tag", kind: "Function",
			pkg:        "registry.example.com:5000/example-org/function-render:v1",
			wantTarget: "repo-function-render", wantMode: "owner_slug", wantValue: "example-org/function-render",
		},
		{
			name: "digest pinned", kind: "Provider",
			pkg:        "ghcr.io/example-org/provider-internal@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
			wantTarget: "repo-provider-internal", wantMode: "owner_slug", wantValue: "example-org/provider-internal",
		},
		{
			name: "oci scheme prefix", kind: "Configuration",
			pkg:        "oci://ghcr.io/example-org/configuration-platform:v1.4.0",
			wantTarget: "repo-configuration-platform", wantMode: "owner_slug", wantValue: "example-org/configuration-platform",
		},
		{
			name: "ECR repository resolves by repository name", kind: "Configuration",
			pkg:        "123456789012.dkr.ecr.us-east-1.amazonaws.com/xpkg/configuration-platform:v1.4.0",
			wantTarget: "repo-configuration-platform", wantMode: "repository_name", wantValue: "configuration-platform",
		},
		{
			name: "China-partition ECR repository resolves by repository name", kind: "Configuration",
			pkg:        "123456789012.dkr.ecr.cn-north-1.amazonaws.com.cn/xpkg/configuration-platform:v1.4.0",
			wantTarget: "repo-configuration-platform", wantMode: "repository_name", wantValue: "configuration-platform",
		},
		{
			name: "localhost registry with a port keeps the owner", kind: "Function",
			pkg:        "localhost:5000/example-org/function-render:v1",
			wantTarget: "repo-function-render", wantMode: "owner_slug", wantValue: "example-org/function-render",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			envelopes := []facts.Envelope{crossplanePackageContentEnvelope(
				"repo-gitops", "crossplane/packages.yaml",
				crossplanePackageInstallManifest(tc.kind, "platform-package", tc.pkg),
			)}
			evidence, stats := discoverEvidenceWithStats(t, envelopes, crossplanePackageCatalog())

			fact, ok := findEvidenceByKind(evidence, EvidenceKindCrossplanePackageInstall)
			if !ok {
				t.Fatalf("missing CROSSPLANE_PACKAGE_INSTALL evidence: %#v", evidence)
			}
			if fact.RelationshipType != RelDeploysFrom {
				t.Fatalf("relationship type = %q, want %q", fact.RelationshipType, RelDeploysFrom)
			}
			if fact.SourceRepoID != "repo-gitops" || fact.TargetRepoID != tc.wantTarget {
				t.Fatalf("edge = %q -> %q, want repo-gitops -> %q", fact.SourceRepoID, fact.TargetRepoID, tc.wantTarget)
			}
			if want := DefaultConfidenceRegistry.ConfidenceFor(EvidenceKindCrossplanePackageInstall); fact.Confidence != want || want == 0 {
				t.Fatalf("confidence = %v, want registry value %v (non-zero)", fact.Confidence, want)
			}
			wantDetails := map[string]any{
				"path":                        "crossplane/packages.yaml",
				"extractor":                   "crossplane",
				"crossplane_package":          tc.pkg,
				"crossplane_package_kind":     tc.kind,
				"crossplane_object_name":      "platform-package",
				"crossplane_match_mode":       tc.wantMode,
				"crossplane_package_identity": tc.wantValue,
				"matched_value":               tc.wantValue,
			}
			for key, want := range wantDetails {
				if got := fact.Details[key]; got != want {
					t.Errorf("details[%s] = %#v, want %#v", key, got, want)
				}
			}
			if got := stats.CrossplanePackageResolution; got != (CrossplanePackageResolutionStats{Linked: 1}) {
				t.Fatalf("stats = %#v, want exactly one linked", got)
			}
		})
	}
}

func TestDiscoverCrossplanePackageDependenciesLinkEachResolvableDependency(t *testing.T) {
	t.Parallel()

	manifest := `apiVersion: meta.pkg.crossplane.io/v1
kind: Configuration
metadata:
  name: configuration-platform
spec:
  dependsOn:
    - configuration: ghcr.io/example-org/configuration-base
      version: ">=v0.2.0"
    - provider: xpkg.upbound.io/crossplane-contrib/provider-aws-s3
      version: ">=v1.0.0"
    - apiVersion: pkg.crossplane.io/v1
      kind: Provider
      package: ghcr.io/example-org/provider-internal
      version: ">=v0.1.0"
    - function: ""
`
	envelopes := []facts.Envelope{crossplanePackageContentEnvelope(
		"repo-configuration-platform", "crossplane.yaml", manifest,
	)}
	evidence, stats := discoverEvidenceWithStats(t, envelopes, crossplanePackageCatalog())

	targets := map[string]EvidenceFact{}
	for _, fact := range evidence {
		if fact.EvidenceKind != EvidenceKindCrossplanePackageDependency {
			t.Fatalf("unexpected evidence kind %q: %#v", fact.EvidenceKind, fact)
		}
		if fact.RelationshipType != RelDependsOn {
			t.Fatalf("relationship type = %q, want %q", fact.RelationshipType, RelDependsOn)
		}
		targets[fact.TargetRepoID] = fact
	}
	if len(targets) != 2 {
		t.Fatalf("targets = %v, want configuration-base and provider-internal only", targets)
	}
	if got := targets["repo-configuration-base"].Details["crossplane_package_kind"]; got != "Configuration" {
		t.Fatalf("configuration dependency kind = %#v, want Configuration", got)
	}
	if got := targets["repo-provider-internal"].Details["crossplane_package_kind"]; got != "Provider" {
		t.Fatalf("package-keyed dependency kind = %#v, want Provider", got)
	}
	// The empty function entry is not a reference and is not tallied.
	if got := stats.CrossplanePackageResolution; got != (CrossplanePackageResolutionStats{Linked: 2, Unresolved: 1}) {
		t.Fatalf("stats = %#v, want 2 linked + 1 unresolved", got)
	}
}

func TestDiscoverCrossplanePackageFailsClosed(t *testing.T) {
	t.Parallel()

	ambiguousCatalog := append(crossplanePackageCatalog(), CatalogEntry{
		RepoID:    "repo-configuration-platform-mirror",
		Aliases:   []string{"repo-configuration-platform-mirror", "configuration-platform", "other-org/configuration-platform"},
		RemoteURL: "https://gitlab.example.com/other-org/configuration-platform",
	})
	cases := []struct {
		name      string
		sourceID  string
		path      string
		body      string
		catalog   []CatalogEntry
		wantStats CrossplanePackageResolutionStats
	}{
		{
			name:     "upstream owner never reaches a same-named fork",
			sourceID: "repo-gitops", path: "providers.yaml",
			body:      crossplanePackageInstallManifest("Provider", "provider-aws", "xpkg.upbound.io/crossplane-contrib/provider-aws:v1.0.0"),
			catalog:   crossplanePackageCatalog(),
			wantStats: CrossplanePackageResolutionStats{Unresolved: 1},
		},
		{
			name:     "repository name shared by two repositories is ambiguous",
			sourceID: "repo-gitops", path: "packages.yaml",
			body:      crossplanePackageInstallManifest("Configuration", "platform", "123456789012.dkr.ecr.us-east-1.amazonaws.com/configuration-platform:v1"),
			catalog:   ambiguousCatalog,
			wantStats: CrossplanePackageResolutionStats{Ambiguous: 1},
		},
		{
			name:     "package built from the hosting repository is self",
			sourceID: "repo-configuration-platform", path: "examples/install.yaml",
			body:      crossplanePackageInstallManifest("Configuration", "platform", "ghcr.io/example-org/configuration-platform:v1"),
			catalog:   crossplanePackageCatalog(),
			wantStats: CrossplanePackageResolutionStats{Self: 1},
		},
		{
			name:     "non-package Crossplane kinds are ignored",
			sourceID: "repo-gitops", path: "runtime.yaml",
			body: "apiVersion: pkg.crossplane.io/v1beta1\nkind: DeploymentRuntimeConfig\nmetadata:\n  name: default\n" +
				"spec:\n  package: ghcr.io/example-org/configuration-platform\n",
			catalog: crossplanePackageCatalog(),
		},
		{
			name:     "a non-YAML file that mentions the API group is ignored",
			sourceID: "repo-gitops", path: "docs/packages.md",
			body:    crossplanePackageInstallManifest("Configuration", "platform", "ghcr.io/example-org/configuration-platform:v1"),
			catalog: crossplanePackageCatalog(),
		},
		{
			name:     "a package without a repository path is ignored",
			sourceID: "repo-gitops", path: "packages.yaml",
			body:    crossplanePackageInstallManifest("Configuration", "platform", "ghcr.io/"),
			catalog: crossplanePackageCatalog(),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			envelopes := []facts.Envelope{crossplanePackageContentEnvelope(tc.sourceID, tc.path, tc.body)}
			var evidence []EvidenceFact
			var stats DiscoveryStats
			if strings.HasSuffix(tc.path, ".md") {
				// docs/packages.md is not parser-admitted; discovery must ignore it
				// without a recorded parsed_file_data fixture.
				evidence, stats = DiscoverEvidenceWithStats(envelopes, tc.catalog)
			} else {
				evidence, stats = discoverEvidenceWithStats(t, envelopes, tc.catalog)
			}
			for _, fact := range evidence {
				if fact.EvidenceKind == EvidenceKindCrossplanePackageInstall ||
					fact.EvidenceKind == EvidenceKindCrossplanePackageDependency {
					t.Fatalf("unexpected crossplane evidence: %#v", fact)
				}
			}
			if got := stats.CrossplanePackageResolution; got != tc.wantStats {
				t.Fatalf("stats = %#v, want %#v", got, tc.wantStats)
			}
		})
	}
}

// TestDiscoverCrossplanePackageDedupesAcrossFactsForOnePath proves the
// dispatcher wiring: the content fact and the parsed file fact for the same
// path both reach discoverFromEnvelopeWithIndex, and the pair yields exactly
// one edge.
func TestDiscoverCrossplanePackageDedupesAcrossFactsForOnePath(t *testing.T) {
	t.Parallel()

	body := crossplanePackageInstallManifest("Configuration", "platform", "ghcr.io/example-org/configuration-platform:v1")
	fileFact := facts.Envelope{
		ScopeID: "repo-gitops",
		Payload: map[string]any{
			"repo_id":          "repo-gitops",
			"relative_path":    "packages.yaml",
			"parsed_file_data": map[string]any{"k8s_resources": []any{}},
		},
	}
	envelopes := []facts.Envelope{
		crossplanePackageContentEnvelope("repo-gitops", "packages.yaml", body),
		fileFact,
		crossplanePackageContentEnvelope("repo-gitops", "packages.yaml", body),
	}
	evidence, _ := discoverEvidenceWithStats(t, envelopes, crossplanePackageCatalog())

	count := 0
	for _, fact := range evidence {
		if fact.EvidenceKind == EvidenceKindCrossplanePackageInstall {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("CROSSPLANE_PACKAGE_INSTALL evidence count = %d, want 1: %#v", count, evidence)
	}
}

func TestParseCrossplanePackageRef(t *testing.T) {
	t.Parallel()

	cases := []struct {
		raw      string
		wantHost string
		wantPath string
		wantOK   bool
	}{
		{raw: "ghcr.io/Example-Org/Configuration-Platform:v1", wantHost: "ghcr.io", wantPath: "example-org/configuration-platform", wantOK: true},
		{raw: "example-org/configuration-base", wantPath: "example-org/configuration-base", wantOK: true},
		{raw: "provider-local:v1", wantPath: "provider-local", wantOK: true},
		{raw: "localhost/example-org/function-render", wantHost: "localhost", wantPath: "example-org/function-render", wantOK: true},
		{raw: "localhost:5000/example-org/function-render", wantHost: "localhost:5000", wantPath: "example-org/function-render", wantOK: true},
		{raw: "registry.example.com:5000/example-org/function-render", wantHost: "registry.example.com:5000", wantPath: "example-org/function-render", wantOK: true},
		{raw: "ghcr.io/example-org/provider-internal:v1@sha256:abcd", wantHost: "ghcr.io", wantPath: "example-org/provider-internal", wantOK: true},
		{raw: "  ", wantOK: false},
		{raw: "ghcr.io/", wantOK: false},
		{raw: "ghcr.io//configuration-platform", wantOK: false},
		{raw: ":v1", wantOK: false},
	}
	for _, tc := range cases {
		ref, ok := parseCrossplanePackageRef(tc.raw)
		if ok != tc.wantOK {
			t.Errorf("parseCrossplanePackageRef(%q) ok = %v, want %v", tc.raw, ok, tc.wantOK)
			continue
		}
		if !ok {
			continue
		}
		if ref.host != tc.wantHost || strings.Join(ref.path, "/") != tc.wantPath {
			t.Errorf("parseCrossplanePackageRef(%q) = host %q path %q, want host %q path %q",
				tc.raw, ref.host, strings.Join(ref.path, "/"), tc.wantHost, tc.wantPath)
		}
	}
}

func TestIsECRRegistryHost(t *testing.T) {
	t.Parallel()

	cases := []struct {
		host string
		want bool
	}{
		{host: "123456789012.dkr.ecr.us-east-1.amazonaws.com", want: true},
		{host: "123456789012.dkr.ecr.cn-north-1.amazonaws.com.cn", want: true},
		{host: "123456789012.dkr.ecr.us-east-1.amazonaws.com.evil.example", want: false},
		{host: "public.ecr.aws", want: false},
		{host: "123456789012.dkr.s3.us-east-1.amazonaws.com", want: false},
		{host: "ghcr.io", want: false},
		{host: "", want: false},
	}
	for _, tc := range cases {
		if got := isECRRegistryHost(tc.host); got != tc.want {
			t.Errorf("isECRRegistryHost(%q) = %v, want %v", tc.host, got, tc.want)
		}
	}
}

// TestCrossplanePlatformPackagesB7FixtureResolves guards the B-7 corpus fixtures
// tests/fixtures/ecosystems/crossplane-platform-packages,
// crossplane-config-base, and crossplane-config-network against drift (issues
// #12641, #12665). It reads the committed manifests, runs DiscoverEvidenceWithStats
// and Resolve with the exact acme remotes the golden gate synthesizes, and
// proves:
//   - pkg.crossplane.io Configuration spec.package emits CROSSPLANE_PACKAGE_INSTALL
//     (DEPLOYS_FROM -> crossplane-config-base, matched_value=acme/crossplane-config-base);
//   - meta.pkg.crossplane.io Configuration spec.dependsOn emits
//     CROSSPLANE_PACKAGE_DEPENDENCY (DEPENDS_ON -> crossplane-config-network,
//     matched_value=acme/crossplane-config-network);
//   - the upstream community package references stay unresolved (fail-closed).
func TestCrossplanePlatformPackagesB7FixtureResolves(t *testing.T) {
	t.Parallel()

	fixtureRoot := filepath.Join("..", "..", "..", "tests", "fixtures", "ecosystems", "crossplane-platform-packages")
	installBody, err := os.ReadFile(filepath.Join(fixtureRoot, "packages", "configuration-install.yaml"))
	if err != nil {
		t.Fatalf("read B-7 crossplane install fixture: %v", err)
	}
	depBody, err := os.ReadFile(filepath.Join(fixtureRoot, "crossplane.yaml"))
	if err != nil {
		t.Fatalf("read B-7 crossplane dependency fixture: %v", err)
	}

	envelopes := []facts.Envelope{
		{
			ScopeID: "crossplane-platform-packages",
			Payload: map[string]any{
				"repo_id":      "crossplane-platform-packages",
				"content_path": "packages/configuration-install.yaml",
				"content_body": string(installBody),
			},
		},
		{
			ScopeID: "crossplane-platform-packages",
			Payload: map[string]any{
				"repo_id":      "crossplane-platform-packages",
				"content_path": "crossplane.yaml",
				"content_body": string(depBody),
			},
		},
	}
	catalog := []CatalogEntry{
		{
			RepoID:    "crossplane-platform-packages",
			Aliases:   []string{"crossplane-platform-packages", "acme/crossplane-platform-packages"},
			RemoteURL: "https://github.com/acme/crossplane-platform-packages",
		},
		{
			RepoID:    "crossplane-config-base",
			Aliases:   []string{"crossplane-config-base", "acme/crossplane-config-base"},
			RemoteURL: "https://github.com/acme/crossplane-config-base",
		},
		{
			RepoID:    "crossplane-config-network",
			Aliases:   []string{"crossplane-config-network", "acme/crossplane-config-network"},
			RemoteURL: "https://github.com/acme/crossplane-config-network",
		},
	}

	evidence, stats := discoverEvidenceWithStats(t, envelopes, catalog)
	wantStats := CrossplanePackageResolutionStats{Linked: 2, Unresolved: 2}
	if stats.CrossplanePackageResolution != wantStats {
		t.Fatalf("CrossplanePackageResolution stats = %+v, want %+v", stats.CrossplanePackageResolution, wantStats)
	}

	type wantEvidence struct {
		relType      RelationshipType
		targetRepoID string
		path         string
		matchedValue string
	}
	expected := map[EvidenceKind]wantEvidence{
		EvidenceKindCrossplanePackageInstall: {
			relType:      RelDeploysFrom,
			targetRepoID: "crossplane-config-base",
			path:         "packages/configuration-install.yaml",
			matchedValue: "acme/crossplane-config-base",
		},
		EvidenceKindCrossplanePackageDependency: {
			relType:      RelDependsOn,
			targetRepoID: "crossplane-config-network",
			path:         "crossplane.yaml",
			matchedValue: "acme/crossplane-config-network",
		},
	}

	seenKinds := make(map[EvidenceKind]int, len(expected))
	for _, fact := range evidence {
		want, ok := expected[fact.EvidenceKind]
		if !ok {
			continue
		}
		seenKinds[fact.EvidenceKind]++
		if fact.RelationshipType != want.relType {
			t.Errorf("%s relationship = %q, want %q", fact.EvidenceKind, fact.RelationshipType, want.relType)
		}
		if fact.TargetRepoID != want.targetRepoID {
			t.Errorf("%s target = %q, want %q", fact.EvidenceKind, fact.TargetRepoID, want.targetRepoID)
		}
		if got := fact.Details["path"]; got != want.path {
			t.Errorf("%s path = %#v, want %q", fact.EvidenceKind, got, want.path)
		}
		if got := fact.Details["matched_value"]; got != want.matchedValue {
			t.Errorf("%s matched_value = %#v, want %q", fact.EvidenceKind, got, want.matchedValue)
		}
		if got := fact.Details["extractor"]; got != "crossplane" {
			t.Errorf("%s extractor = %#v, want crossplane", fact.EvidenceKind, got)
		}
	}
	for kind := range expected {
		if got := seenKinds[kind]; got != 1 {
			t.Fatalf("%s evidence count = %d, want 1 (all evidence: %+v)", kind, got, evidence)
		}
	}

	_, resolved := Resolve(evidence, nil, 0)
	foundDeploysFrom := false
	foundDependsOn := false
	for _, r := range resolved {
		if r.SourceRepoID == "crossplane-platform-packages" && r.TargetRepoID == "crossplane-config-base" && r.RelationshipType == RelDeploysFrom {
			foundDeploysFrom = true
		}
		if r.SourceRepoID == "crossplane-platform-packages" && r.TargetRepoID == "crossplane-config-network" && r.RelationshipType == RelDependsOn {
			foundDependsOn = true
		}
	}
	if !foundDeploysFrom {
		t.Fatalf("missing resolved DEPLOYS_FROM crossplane-platform-packages -> crossplane-config-base; resolved=%+v", resolved)
	}
	if !foundDependsOn {
		t.Fatalf("missing resolved DEPENDS_ON crossplane-platform-packages -> crossplane-config-network; resolved=%+v", resolved)
	}
}
