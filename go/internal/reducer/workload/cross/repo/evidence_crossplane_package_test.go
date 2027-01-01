// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package repo

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/relationships"
)

// crossplanePackageArtifactsFor discovers Crossplane package evidence from one
// manifest, resolves it, and returns the EvidenceArtifact summaries the
// reducer hands to the graph writer. It drives the production chain
// (DiscoverEvidence -> Resolve -> resolvedRelationshipEvidenceArtifacts)
// rather than hand-building an evidence_preview, so a missing Details key in
// the discovery step shows up here.
func crossplanePackageArtifactsFor(
	t *testing.T,
	path, body string,
	wantEvidenceKind relationships.EvidenceKind,
) []map[string]any {
	t.Helper()

	catalog := []relationships.CatalogEntry{{
		RepoID:    "repo-configuration-base",
		Aliases:   []string{"repo-configuration-base", "configuration-base", "example-org/configuration-base"},
		RemoteURL: "https://github.com/example-org/configuration-base",
	}}
	envelopes := []facts.Envelope{{
		ScopeID: "repo-gitops",
		Payload: map[string]any{
			"repo_id":          "repo-gitops",
			"content_path":     path,
			"content_body":     body,
			"parsed_file_data": crossplanePackageParsedFileData(body),
		},
	}}
	evidence := relationships.DiscoverEvidence(envelopes, catalog)
	var matched []relationships.EvidenceFact
	for _, fact := range evidence {
		if fact.EvidenceKind == wantEvidenceKind {
			matched = append(matched, fact)
		}
	}
	if len(matched) == 0 {
		t.Fatalf("no %s evidence discovered: %#v", wantEvidenceKind, evidence)
	}
	_, resolved := relationships.Resolve(matched, nil, 0)
	if len(resolved) != 1 {
		t.Fatalf("len(resolved) = %d, want 1: %#v", len(resolved), resolved)
	}
	return resolvedRelationshipEvidenceArtifacts(resolved[0])
}

// crossplanePackageParsedFileData returns the eshu-parser v0.5.0
// crossplane_packages bucket for the fixture bodies these tests drive.
func crossplanePackageParsedFileData(body string) map[string]any {
	switch {
	case strings.Contains(body, "123456789012.dkr.ecr.us-east-1.amazonaws.com/xpkg/configuration-base"):
		return map[string]any{"crossplane_packages": []any{
			map[string]any{
				"object_name":  "platform",
				"package":      "ghcr.io/example-org/configuration-base",
				"package_kind": "Configuration",
				"ref_kind":     "crossplane_package_dependency",
			},
			map[string]any{
				"object_name":  "platform",
				"package":      "123456789012.dkr.ecr.us-east-1.amazonaws.com/xpkg/configuration-base",
				"package_kind": "Configuration",
				"ref_kind":     "crossplane_package_dependency",
			},
		}}
	case strings.Contains(body, "dependsOn:"):
		return map[string]any{"crossplane_packages": []any{
			map[string]any{
				"object_name":  "platform",
				"package":      "ghcr.io/example-org/configuration-base",
				"package_kind": "Configuration",
				"ref_kind":     "crossplane_package_dependency",
			},
		}}
	default:
		return map[string]any{"crossplane_packages": []any{
			map[string]any{
				"object_name":  "base",
				"package":      "ghcr.io/example-org/configuration-base:v1",
				"package_kind": "Configuration",
				"ref_kind":     "crossplane_package_install",
			},
		}}
	}
}

// TestResolvedRelationshipEvidenceArtifactsReadsCrossplanePackageIdentity pins
// that both Crossplane package evidence kinds carry the matched package
// identity in matched_value, so the EvidenceArtifact node is attributable to
// the package the manifest named (issue #12641).
func TestResolvedRelationshipEvidenceArtifactsReadsCrossplanePackageIdentity(t *testing.T) {
	t.Parallel()

	install := "apiVersion: pkg.crossplane.io/v1\nkind: Configuration\nmetadata:\n  name: base\n" +
		"spec:\n  package: ghcr.io/example-org/configuration-base:v1\n"
	dependency := "apiVersion: meta.pkg.crossplane.io/v1\nkind: Configuration\nmetadata:\n  name: platform\n" +
		"spec:\n  dependsOn:\n    - configuration: ghcr.io/example-org/configuration-base\n"

	cases := []struct {
		name string
		kind relationships.EvidenceKind
		body string
	}{
		{name: "install", kind: relationships.EvidenceKindCrossplanePackageInstall, body: install},
		{name: "dependency", kind: relationships.EvidenceKindCrossplanePackageDependency, body: dependency},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			artifacts := crossplanePackageArtifactsFor(t, "packages/crossplane.yaml", tc.body, tc.kind)
			if got, want := len(artifacts), 1; got != want {
				t.Fatalf("len(artifacts) = %d, want %d: %#v", got, want, artifacts)
			}
			if got, want := artifacts[0]["matched_value"], "example-org/configuration-base"; got != want {
				t.Fatalf("matched_value = %#v, want %#v", got, want)
			}
			if got, want := artifacts[0]["evidence_kind"], string(tc.kind); got != want {
				t.Fatalf("evidence_kind = %#v, want %#v", got, want)
			}
		})
	}
}

// TestCrossplanePackageArtifactsStayDistinctForOneTarget proves two package
// references in the same file that reach one repository through different
// identities (an owner-qualified GHCR path and an ECR repository-name path)
// do not collapse into one EvidenceArtifact. The writer derives the artifact
// id from (resolved_id, evidence_kind, path, matched_value), and the first
// three are equal here, so matched_value is the only discriminator left.
func TestCrossplanePackageArtifactsStayDistinctForOneTarget(t *testing.T) {
	t.Parallel()

	body := "apiVersion: meta.pkg.crossplane.io/v1\nkind: Configuration\nmetadata:\n  name: platform\n" +
		"spec:\n  dependsOn:\n" +
		"    - configuration: ghcr.io/example-org/configuration-base\n" +
		"    - configuration: 123456789012.dkr.ecr.us-east-1.amazonaws.com/xpkg/configuration-base\n"
	artifacts := crossplanePackageArtifactsFor(t, "packages/crossplane.yaml", body, relationships.EvidenceKindCrossplanePackageDependency)
	if got, want := len(artifacts), 2; got != want {
		t.Fatalf("len(artifacts) = %d, want %d (one per identity): %#v", got, want, artifacts)
	}

	seen := map[[3]string]struct{}{}
	values := map[string]struct{}{}
	for _, artifact := range artifacts {
		key := [3]string{
			artifact["evidence_kind"].(string),
			artifact["path"].(string),
			artifact["matched_value"].(string),
		}
		if _, dup := seen[key]; dup {
			t.Fatalf("two artifacts share the id inputs %v: %#v", key, artifacts)
		}
		seen[key] = struct{}{}
		values[key[2]] = struct{}{}
	}
	for _, want := range []string{"example-org/configuration-base", "configuration-base"} {
		if _, ok := values[want]; !ok {
			t.Fatalf("matched_value %q missing from %#v", want, artifacts)
		}
	}
}

// TestCrossplanePackageB7FixtureIntentRowsAndEvidenceArtifacts drives the
// committed B-7 golden-corpus fixtures (crossplane-platform-packages,
// crossplane-config-base, crossplane-config-network) through DiscoverEvidence,
// Resolve, and ExtractRepoDependencyIntentRows and proves both DEPLOYS_FROM
// (CROSSPLANE_PACKAGE_INSTALL) and DEPENDS_ON (CROSSPLANE_PACKAGE_DEPENDENCY)
// intent rows carry source_tool=crossplane and non-empty matched_value
// evidence_artifacts (issues #12641, #12665).
func TestCrossplanePackageB7FixtureIntentRowsAndEvidenceArtifacts(t *testing.T) {
	t.Parallel()

	fixtureRoot := filepath.Join("..", "..", "..", "..", "..", "..", "tests", "fixtures", "ecosystems", "crossplane-platform-packages")
	installBody, err := os.ReadFile(filepath.Join(fixtureRoot, "packages", "configuration-install.yaml"))
	if err != nil {
		t.Fatalf("read install fixture: %v", err)
	}
	depBody, err := os.ReadFile(filepath.Join(fixtureRoot, "crossplane.yaml"))
	if err != nil {
		t.Fatalf("read dependency fixture: %v", err)
	}

	catalog := []relationships.CatalogEntry{
		{
			RepoID:    "repo-crossplane-platform-packages",
			Aliases:   []string{"crossplane-platform-packages", "acme/crossplane-platform-packages"},
			RemoteURL: "https://github.com/acme/crossplane-platform-packages",
		},
		{
			RepoID:    "repo-crossplane-config-base",
			Aliases:   []string{"crossplane-config-base", "acme/crossplane-config-base"},
			RemoteURL: "https://github.com/acme/crossplane-config-base",
		},
		{
			RepoID:    "repo-crossplane-config-network",
			Aliases:   []string{"crossplane-config-network", "acme/crossplane-config-network"},
			RemoteURL: "https://github.com/acme/crossplane-config-network",
		},
	}
	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-crossplane-platform-packages",
			Payload: map[string]any{
				"repo_id":      "repo-crossplane-platform-packages",
				"content_path": "packages/configuration-install.yaml",
				"content_body": string(installBody),
				"parsed_file_data": map[string]any{"crossplane_packages": []any{
					map[string]any{
						"object_name":  "platform-config-base",
						"package":      "ghcr.io/acme/crossplane-config-base:v1.0.0",
						"package_kind": "Configuration",
						"ref_kind":     "crossplane_package_install",
					},
					map[string]any{
						"object_name":  "provider-aws-upstream",
						"package":      "xpkg.upbound.io/crossplane-contrib/provider-aws:v1.0.0",
						"package_kind": "Provider",
						"ref_kind":     "crossplane_package_install",
					},
				}},
			},
		},
		{
			ScopeID: "repo-crossplane-platform-packages",
			Payload: map[string]any{
				"repo_id":      "repo-crossplane-platform-packages",
				"content_path": "crossplane.yaml",
				"content_body": string(depBody),
				"parsed_file_data": map[string]any{"crossplane_packages": []any{
					map[string]any{
						"object_name":  "platform-packages",
						"package":      "ghcr.io/acme/crossplane-config-network",
						"package_kind": "Configuration",
						"ref_kind":     "crossplane_package_dependency",
					},
					map[string]any{
						"object_name":  "platform-packages",
						"package":      "xpkg.upbound.io/crossplane-contrib/provider-aws",
						"package_kind": "Provider",
						"ref_kind":     "crossplane_package_dependency",
					},
				}},
			},
		},
	}

	evidence := relationships.DiscoverEvidence(envelopes, catalog)
	_, resolved := relationships.Resolve(evidence, nil, 0)
	rows, routeCounts := ExtractRepoDependencyIntentRows(
		resolved,
		"repo-crossplane-platform-packages",
		"run-b7-crossplane",
		"gen-b7-crossplane",
		time.Date(2026, time.December, 12, 0, 0, 0, 0, time.UTC),
	)
	if got, want := len(rows), 2; got != want {
		t.Fatalf("len(rows) = %d, want %d (routeCounts=%v)", got, want, routeCounts)
	}
	if routeCounts[string(relationships.RelDeploysFrom)] != 1 || routeCounts[string(relationships.RelDependsOn)] != 1 {
		t.Fatalf("routeCounts = %v, want 1 DEPLOYS_FROM and 1 DEPENDS_ON", routeCounts)
	}

	type wantRow struct {
		targetRepoID string
		evidenceKind string
		path         string
		matchedValue string
	}
	wantByRel := map[string]wantRow{
		string(relationships.RelDeploysFrom): {
			targetRepoID: "repo-crossplane-config-base",
			evidenceKind: string(relationships.EvidenceKindCrossplanePackageInstall),
			path:         "packages/configuration-install.yaml",
			matchedValue: "acme/crossplane-config-base",
		},
		string(relationships.RelDependsOn): {
			targetRepoID: "repo-crossplane-config-network",
			evidenceKind: string(relationships.EvidenceKindCrossplanePackageDependency),
			path:         "crossplane.yaml",
			matchedValue: "acme/crossplane-config-network",
		},
	}

	for _, row := range rows {
		relType, _ := row.Payload["relationship_type"].(string)
		want, ok := wantByRel[relType]
		if !ok {
			t.Fatalf("unexpected relationship_type %q in payload %#v", relType, row.Payload)
		}
		if got := row.Payload["target_repo_id"]; got != want.targetRepoID {
			t.Errorf("%s target_repo_id = %#v, want %q", relType, got, want.targetRepoID)
		}
		if got := row.Payload["source_tool"]; got != "crossplane" {
			t.Errorf("%s source_tool = %#v, want crossplane", relType, got)
		}
		kinds, _ := row.Payload["evidence_kinds"].([]string)
		if len(kinds) != 1 || kinds[0] != want.evidenceKind {
			t.Errorf("%s evidence_kinds = %#v, want [%s]", relType, kinds, want.evidenceKind)
		}
		artifacts, _ := row.Payload["evidence_artifacts"].([]map[string]any)
		if len(artifacts) != 1 {
			t.Fatalf("%s len(evidence_artifacts) = %d, want 1: %#v", relType, len(artifacts), row.Payload["evidence_artifacts"])
		}
		if got := artifacts[0]["evidence_kind"]; got != want.evidenceKind {
			t.Errorf("%s artifact evidence_kind = %#v, want %q", relType, got, want.evidenceKind)
		}
		if got := artifacts[0]["path"]; got != want.path {
			t.Errorf("%s artifact path = %#v, want %q", relType, got, want.path)
		}
		if got := artifacts[0]["matched_value"]; got != want.matchedValue {
			t.Errorf("%s artifact matched_value = %#v, want %q", relType, got, want.matchedValue)
		}
		if got := artifacts[0]["extractor"]; got != "crossplane" {
			t.Errorf("%s artifact extractor = %#v, want crossplane", relType, got)
		}
	}
}
