// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package crossrepo

import (
	"testing"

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
			"repo_id":      "repo-gitops",
			"content_path": path,
			"content_body": body,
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
