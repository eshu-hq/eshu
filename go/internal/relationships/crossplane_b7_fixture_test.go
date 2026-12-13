// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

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

	evidence, stats := DiscoverEvidenceWithStats(envelopes, catalog)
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
