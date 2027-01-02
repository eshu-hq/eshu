// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backfill

import (
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/relationships"
)

// TestDeferredRelationshipFamilySidecarSharesCandidateLiterals pins the
// no-drift contract between the fact-payload candidate predicate and the
// version-1 sidecar predicate (issue #10875): the artifact list, the path
// alternation, and the yaml-suffix gate are shared fragments, so a change to
// one predicate without the other fails here instead of silently
// under-selecting the keyed load.
func TestDeferredRelationshipFamilySidecarSharesCandidateLiterals(t *testing.T) {
	t.Parallel()

	for _, fragment := range []string{
		deferredRelationshipFamilyArtifactTypeListSQL,
		deferredRelationshipFamilyPathPatternSQL,
	} {
		if !strings.Contains(DeferredRelationshipFamilyCandidatePredicateSQL, fragment) {
			t.Error("candidate predicate lost shared fragment; keyed and legacy family arms drift")
		}
		if !strings.Contains(DeferredRelationshipFamilySidecarPredicateSQL, fragment) {
			t.Error("sidecar predicate lost shared fragment; keyed and legacy family arms drift")
		}
	}
	for _, marker := range []string{
		deferredRelationshipFamilyArgoCDContentMarkerSQL,
		DeferredRelationshipFamilySaltGitfsContentMarkerSQL,
	} {
		if !strings.Contains(marker, deferredRelationshipFamilyYamlSuffixPatternSQL) {
			t.Error("content marker lost the shared yaml-suffix gate")
		}
	}
	if !strings.Contains(DeferredRelationshipFamilySidecarPredicateSQL, deferredRelationshipFamilyYamlSuffixPatternSQL) {
		t.Error("sidecar predicate lost the shared yaml-suffix gate")
	}
}

// TestDeferredScopedKeyedQueryBindsRawAnchors proves the shipped deferred
// query carries the keyed arms and their $8 bind: version-gated sidecar
// selection, the position() anchor arm, the um_* marker arm, the legacy
// fallback gate for versioned rows, and the $8 parameter the loader binds.
func TestDeferredScopedKeyedQueryBindsRawAnchors(t *testing.T) {
	t.Parallel()

	for _, want := range []string{
		"keyed_reference_keys AS MATERIALIZED",
		"ref.keys_version >= 1",
		"keyed_anchor_matches AS MATERIALIZED",
		"keyed_marker_matches AS MATERIALIZED",
		"FROM keyed_anchor_matches AS ref",
		"FROM keyed_marker_matches AS ref",
		"FROM unnest($8::text[]) AS anchor(value)",
		"position(anchor.value in ref.reference_key) > 0",
		"FROM keyed_reference_keys AS keyed",
		"keyed.fact_id = fact.fact_id",
	} {
		if !strings.Contains(ListDeferredScopedRelationshipFactRecordsQuery, want) {
			t.Errorf("shipped deferred query lacks keyed fragment %q", want)
		}
	}
	if got := strings.Count(ListDeferredScopedRelationshipFactRecordsQuery, DeferredRelationshipFamilySidecarPredicateSQL); got != 2 {
		t.Errorf("sidecar predicate appears %d times, want 2 (anchor and marker arms)", got)
	}
}

// TestDeferredRelationshipFamilyCandidatePredicateOmitsStructuredSaltJSONB
// pins the v2 partial-index lockstep: adding the structured Salt JSONB arm
// to DeferredRelationshipFamilyCandidatePredicateSQL made PostgreSQL abandon
// fact_records_relationship_family_scope_generation_idx_v2_*. Structured Salt
// file facts are admitted through the sidecar UNION ALL arm instead.
func TestDeferredRelationshipFamilyCandidatePredicateOmitsStructuredSaltJSONB(t *testing.T) {
	t.Parallel()

	if strings.Contains(DeferredRelationshipFamilyCandidatePredicateSQL, "salt_gitfs_remotes") {
		t.Fatal("candidate predicate must stay byte-identical to the shipped v2 partial-index predicate; structured Salt belongs on the sidecar UNION ALL arm")
	}
	if strings.Contains(DeferredRelationshipFamilyCandidatePredicateSQL, DeferredRelationshipFamilySaltGitfsStructuredMarkerSQL) {
		t.Fatal("candidate predicate still embeds the structured Salt JSONB marker")
	}
}

// TestDeferredScopedQueryAdmitsStructuredSaltViaSidecarUnion proves the
// deferred load still sees YAML file facts whose parser captured a non-empty
// salt_gitfs_remotes array after the candidate predicate dropped the JSONB
// arm. The sidecar flag is partition-fenced, UNION ALL-deduplicated against
// the index-matching source arm, and kept in the payload-facts filter so
// keyed and legacy matching arms can still see those rows.
func TestDeferredScopedQueryAdmitsStructuredSaltViaSidecarUnion(t *testing.T) {
	t.Parallel()

	query := ListDeferredScopedRelationshipFactRecordsQuery
	for _, want := range []string{
		"UNION ALL",
		"sidecar_keys.salt_gitfs_nonempty",
		"sidecar_keys.scope_id = $3",
		"sidecar_keys.generation_id = $4",
		"sidecar_keys.fact_id = fact.fact_id",
		"AND (" + DeferredRelationshipFamilyCandidatePredicateSQL + ") IS NOT TRUE",
	} {
		if !strings.Contains(query, want) {
			t.Errorf("shipped deferred query lacks structured Salt sidecar fragment %q", want)
		}
	}
	if !strings.Contains(DeferredRelationshipFamilyPayloadFactsFilterSQL, "fact.admitted_by_sidecar") {
		t.Fatal("payload-facts filter drops sidecar-admitted structured Salt facts")
	}
	if strings.Contains(DeferredRelationshipFamilyPayloadFactsFilterSQL, "relationship_reference_candidate_keys") {
		t.Fatal("payload-facts filter re-probes relationship_reference_candidate_keys; source_facts already admitted those rows")
	}
	if !strings.Contains(query, "FALSE AS admitted_by_sidecar") || !strings.Contains(query, "TRUE AS admitted_by_sidecar") {
		t.Fatal("source_facts UNION ALL arms must project admitted_by_sidecar")
	}
	if !strings.Contains(DeferredRelationshipFamilySidecarPredicateSQL, "ref.salt_gitfs_nonempty") {
		t.Fatal("sidecar predicate missing salt_gitfs_nonempty")
	}
}

// TestDeferredRelationshipFamilyCandidatePredicateOmitsStructuredArgoCDJSONB
// pins the v2 partial-index lockstep: structured ArgoCD file facts belong on
// the sidecar UNION ALL arm, never inside the candidate predicate that must
// stay byte-identical to fact_records_relationship_family_scope_generation_idx_v2_*.
func TestDeferredRelationshipFamilyCandidatePredicateOmitsStructuredArgoCDJSONB(t *testing.T) {
	t.Parallel()

	if strings.Contains(DeferredRelationshipFamilyCandidatePredicateSQL, "argocd_applications") {
		t.Fatal("candidate predicate must stay byte-identical to the shipped v2 partial-index predicate; structured ArgoCD belongs on the sidecar UNION ALL arm")
	}
}

// TestDeferredScopedQueryAdmitsStructuredArgoCDViaSidecarUnion proves the
// deferred load still sees root-level Application and ApplicationSet file
// facts whose parser captured a non-empty argocd_applications or
// argocd_applicationsets array. Those file facts carry no artifact_type and
// no content/content_body, and a root-level path matches neither
// argocd/.* nor applicationsets?/.*, so the v2 family predicate is not true.
// The sidecar um_* bits are already stored; keyed marker matching and the
// partition-fenced UNION ALL must both admit them.
func TestDeferredScopedQueryAdmitsStructuredArgoCDViaSidecarUnion(t *testing.T) {
	t.Parallel()

	query := ListDeferredScopedRelationshipFactRecordsQuery
	for _, want := range []string{
		"UNION ALL",
		"sidecar_keys.salt_gitfs_nonempty",
		"sidecar_keys.um_argocd_applications",
		"sidecar_keys.um_argocd_applicationsets",
		"sidecar_keys.scope_id = $3",
		"sidecar_keys.generation_id = $4",
		"sidecar_keys.fact_id = fact.fact_id",
		"AND (" + DeferredRelationshipFamilyCandidatePredicateSQL + ") IS NOT TRUE",
	} {
		if !strings.Contains(query, want) {
			t.Errorf("shipped deferred query lacks structured ArgoCD sidecar fragment %q", want)
		}
	}
	if !strings.Contains(DeferredRelationshipFamilyPayloadFactsFilterSQL, "fact.admitted_by_sidecar") {
		t.Fatal("payload-facts filter drops sidecar-admitted structured ArgoCD facts")
	}
	for _, want := range []string{
		"ref.um_argocd_applications",
		"ref.um_argocd_applicationsets",
	} {
		if !strings.Contains(DeferredRelationshipFamilySidecarPredicateSQL, want) {
			t.Errorf("sidecar predicate missing %q; keyed marker/anchor arms cannot select root-level ArgoCD file facts", want)
		}
	}
}

// TestDiscoverEvidenceRootLevelArgoCDFileFactEmitsApplicationSource proves
// the collector-shaped file fact for a root-level Application (no
// content_body, no artifact_type, non-empty parsed_file_data.argocd_applications)
// emits ARGOCD_APPLICATION_SOURCE once DiscoverEvidence sees it. The deferred
// load dropping that fact is what made rc-argocd-deploys-from count=0.
func TestDiscoverEvidenceRootLevelArgoCDFileFactEmitsApplicationSource(t *testing.T) {
	t.Parallel()

	envelope := facts.Envelope{
		FactKind: "file",
		ScopeID:  "git-repository-scope:helm_argocd_platform",
		Payload: map[string]any{
			"repo_id":       "helm_argocd_platform",
			"relative_path": "application.yaml",
			"parsed_file_data": map[string]any{
				"argocd_applications": []any{
					map[string]any{
						"name":            "fixture-service",
						"source_repo":     "https://github.com/acme/deployable-source.git",
						"source_repos":    "https://github.com/acme/deployable-source.git",
						"source_path":     "chart",
						"source_revision": "v1.4.0",
						"dest_server":     "https://kubernetes.default.svc",
						"dest_namespace":  "fixture-service",
					},
				},
				"argocd_applicationsets": []any{},
			},
		},
	}
	catalog := []relationships.CatalogEntry{
		{RepoID: "helm_argocd_platform", Aliases: []string{"helm_argocd_platform"}},
		{RepoID: "deployable-source", Aliases: []string{"deployable-source", "acme/deployable-source"}},
	}
	evidence := relationships.DiscoverEvidence([]facts.Envelope{envelope}, catalog)
	found := false
	for _, item := range evidence {
		if item.EvidenceKind == relationships.EvidenceKindArgoCDAppSource &&
			item.RelationshipType == relationships.RelDeploysFrom &&
			item.SourceRepoID == "helm_argocd_platform" &&
			item.TargetRepoID == "deployable-source" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("DiscoverEvidence(%#v) = %#v, want ARGOCD_APPLICATION_SOURCE DEPLOYS_FROM helm_argocd_platform -> deployable-source", envelope.Payload, evidence)
	}

	contentOnly := facts.Envelope{
		FactKind: "content",
		ScopeID:  "git-repository-scope:helm_argocd_platform",
		Payload: map[string]any{
			"repo_id":      "helm_argocd_platform",
			"content_path": "application.yaml",
			"content_body": "apiVersion: argoproj.io/v1alpha1\nkind: Application\nspec:\n  source:\n    repoURL: https://github.com/acme/deployable-source.git\n",
		},
	}
	if got := relationships.DiscoverEvidence([]facts.Envelope{contentOnly}, catalog); len(got) != 0 {
		t.Fatalf("content-only Application evidence = %#v, want none under structured-only discovery", got)
	}
}

// TestDeferredRelationshipFamilyCandidatePredicateOmitsStructuredCrossplaneAndCloudFormationJSONB
// pins the v2 partial-index lockstep: structured Crossplane and CloudFormation
// file facts belong on the sidecar UNION ALL arm, never inside the candidate
// predicate that must stay byte-identical to
// fact_records_relationship_family_scope_generation_idx_v2_*.
func TestDeferredRelationshipFamilyCandidatePredicateOmitsStructuredCrossplaneAndCloudFormationJSONB(t *testing.T) {
	t.Parallel()

	for _, bucket := range []string{
		"crossplane_packages",
		"cloudformation_resources",
		"cloudformation_cross_stack_imports",
		"cloudformation_cross_stack_exports",
		"cloudformation_outputs",
	} {
		if strings.Contains(DeferredRelationshipFamilyCandidatePredicateSQL, bucket) {
			t.Fatalf("candidate predicate must stay byte-identical to the shipped v2 partial-index predicate; structured %s belongs on the sidecar UNION ALL arm", bucket)
		}
	}
}

// TestDeferredScopedQueryAdmitsStructuredCrossplaneAndCloudFormationViaSidecarUnion
// proves the deferred load still sees arbitrary-path YAML file facts whose
// parser captured a non-empty crossplane_packages or CloudFormation bucket.
// Those file facts carry no artifact_type and no content/content_body, and
// providers.yaml / infra/stack.yaml match none of the family path arms.
func TestDeferredScopedQueryAdmitsStructuredCrossplaneAndCloudFormationViaSidecarUnion(t *testing.T) {
	t.Parallel()

	query := ListDeferredScopedRelationshipFactRecordsQuery
	for _, want := range []string{
		"UNION ALL",
		"sidecar_keys.crossplane_packages_nonempty",
		"sidecar_keys.cloudformation_nonempty",
		"sidecar_keys.scope_id = $3",
		"sidecar_keys.generation_id = $4",
		"sidecar_keys.fact_id = fact.fact_id",
		"AND (" + DeferredRelationshipFamilyCandidatePredicateSQL + ") IS NOT TRUE",
	} {
		if !strings.Contains(query, want) {
			t.Errorf("shipped deferred query lacks structured Crossplane/CloudFormation sidecar fragment %q", want)
		}
	}
	if !strings.Contains(DeferredRelationshipFamilyPayloadFactsFilterSQL, "fact.admitted_by_sidecar") {
		t.Fatal("payload-facts filter drops sidecar-admitted structured Crossplane/CloudFormation facts")
	}
	for _, want := range []string{
		"ref.crossplane_packages_nonempty",
		"ref.cloudformation_nonempty",
	} {
		if !strings.Contains(DeferredRelationshipFamilySidecarPredicateSQL, want) {
			t.Errorf("sidecar predicate missing %q; keyed marker/anchor arms cannot select arbitrary-path Crossplane or CloudFormation file facts", want)
		}
	}
}

// TestDiscoverEvidenceArbitraryPathCrossplaneFileFactEmitsPackageInstall
// proves the collector-shaped file fact for providers.yaml (no content_body,
// no artifact_type, non-empty parsed_file_data.crossplane_packages) emits
// CROSSPLANE_PACKAGE_INSTALL once DiscoverEvidence sees it.
func TestDiscoverEvidenceArbitraryPathCrossplaneFileFactEmitsPackageInstall(t *testing.T) {
	t.Parallel()

	envelope := facts.Envelope{
		FactKind: "file",
		ScopeID:  "git-repository-scope:platform-gitops",
		Payload: map[string]any{
			"repo_id":       "platform-gitops",
			"relative_path": "providers.yaml",
			"parsed_file_data": map[string]any{
				"crossplane_packages": []any{
					map[string]any{
						"kind":         "Provider",
						"package":      "ghcr.io/example-org/configuration-platform:v1.4.0",
						"package_kind": "Provider",
						"object_name":  "provider-aws",
						"ref_kind":     "crossplane_package_install",
					},
				},
			},
		},
	}
	catalog := []relationships.CatalogEntry{
		{RepoID: "platform-gitops", Aliases: []string{"platform-gitops"}},
		{RepoID: "configuration-platform", Aliases: []string{"configuration-platform", "example-org/configuration-platform"}},
	}
	evidence := relationships.DiscoverEvidence([]facts.Envelope{envelope}, catalog)
	found := false
	for _, item := range evidence {
		if item.EvidenceKind == relationships.EvidenceKindCrossplanePackageInstall &&
			item.RelationshipType == relationships.RelDeploysFrom &&
			item.SourceRepoID == "platform-gitops" &&
			item.TargetRepoID == "configuration-platform" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("DiscoverEvidence(%#v) = %#v, want CROSSPLANE_PACKAGE_INSTALL DEPLOYS_FROM platform-gitops -> configuration-platform", envelope.Payload, evidence)
	}

	empty := envelope
	empty.Payload = map[string]any{
		"repo_id":       "platform-gitops",
		"relative_path": "providers.yaml",
		"parsed_file_data": map[string]any{
			"crossplane_packages": []any{},
		},
	}
	if got := relationships.DiscoverEvidence([]facts.Envelope{empty}, catalog); len(got) != 0 {
		t.Fatalf("empty crossplane_packages evidence = %#v, want none", got)
	}
}

// TestDiscoverEvidenceArbitraryPathCloudFormationFileFactEmitsTemplateURL
// proves the collector-shaped file fact for infra/stack.yaml emits
// CLOUDFORMATION_TEMPLATE_URL once DiscoverEvidence sees it. Content-only
// facts stay silent under structured-only discovery.
func TestDiscoverEvidenceArbitraryPathCloudFormationFileFactEmitsTemplateURL(t *testing.T) {
	t.Parallel()

	envelope := facts.Envelope{
		FactKind: "file",
		ScopeID:  "git-repository-scope:platform-stack",
		Payload: map[string]any{
			"repo_id":       "platform-stack",
			"relative_path": "infra/stack.yaml",
			"parsed_file_data": map[string]any{
				"cloudformation_resources": []any{
					map[string]any{
						"name":          "ServerlessApp",
						"resource_type": "AWS::Serverless::Application",
						"template_url":  "https://github.com/acme/shared-lambda-templates/app.yaml",
					},
				},
			},
		},
	}
	catalog := []relationships.CatalogEntry{
		{RepoID: "platform-stack", Aliases: []string{"platform-stack"}},
		{RepoID: "shared-lambda-templates", Aliases: []string{"shared-lambda-templates"}},
	}
	evidence := relationships.DiscoverEvidence([]facts.Envelope{envelope}, catalog)
	found := false
	for _, item := range evidence {
		if item.EvidenceKind == relationships.EvidenceKindCloudFormationTemplateURL &&
			item.RelationshipType == relationships.RelDeploysFrom &&
			item.SourceRepoID == "platform-stack" &&
			item.TargetRepoID == "shared-lambda-templates" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("DiscoverEvidence(%#v) = %#v, want CLOUDFORMATION_TEMPLATE_URL DEPLOYS_FROM platform-stack -> shared-lambda-templates", envelope.Payload, evidence)
	}

	empty := envelope
	empty.Payload = map[string]any{
		"repo_id":       "platform-stack",
		"relative_path": "infra/stack.yaml",
		"parsed_file_data": map[string]any{
			"cloudformation_resources":           []any{},
			"cloudformation_cross_stack_imports": []any{},
			"cloudformation_cross_stack_exports": []any{},
			"cloudformation_outputs":             []any{},
		},
	}
	if got := relationships.DiscoverEvidence([]facts.Envelope{empty}, catalog); len(got) != 0 {
		t.Fatalf("empty CloudFormation buckets evidence = %#v, want none", got)
	}

	contentOnly := facts.Envelope{
		FactKind: "content",
		ScopeID:  "git-repository-scope:platform-stack",
		Payload: map[string]any{
			"repo_id":      "platform-stack",
			"content_path": "infra/stack.yaml",
			"content_body": "Resources:\n  ServerlessApp:\n    Type: AWS::Serverless::Application\n    Properties:\n      Location: https://github.com/acme/shared-lambda-templates/app.yaml\n",
		},
	}
	if got := relationships.DiscoverEvidence([]facts.Envelope{contentOnly}, catalog); len(got) != 0 {
		t.Fatalf("content-only CloudFormation evidence = %#v, want none under structured-only discovery", got)
	}
}

// TestBackfillNonRepoIDAnchorRawTermsExcludesMarkersAndEmpties proves the
// $8 raw anchors are exactly the alias anchors the $1 LIKE terms wrap:
// no unconditional markers (the keyed marker arm covers those), no LIKE
// wrapping or escaping, no empty strings (position(” in x) matches every
// row), and every raw anchor appears inside some $1 LIKE term.
func TestBackfillNonRepoIDAnchorRawTermsExcludesMarkersAndEmpties(t *testing.T) {
	t.Parallel()

	catalog := []relationships.CatalogEntry{{
		RepoID:  "github.com/acme/app",
		Aliases: []string{"github.com/acme/app", "app", "  ", "APP"},
	}}
	raw := backfillNonRepoIDAnchorRawTerms(catalog)
	if len(raw) == 0 {
		t.Fatal("backfillNonRepoIDAnchorRawTerms() = nil, want anchors")
	}
	for _, anchor := range raw {
		if anchor == "" {
			t.Error("raw anchors contain an empty string, which matches every sidecar row")
		}
		if strings.ContainsAny(anchor, "%_\\") {
			t.Errorf("raw anchor %q carries LIKE syntax; $8 is matched with position(), not LIKE", anchor)
		}
	}
	for _, marker := range relationships.UnconditionalPayloadMarkers() {
		for _, anchor := range raw {
			if anchor == strings.ToLower(marker) {
				t.Errorf("raw anchors contain marker %q; markers belong to the um_* arm", marker)
			}
		}
	}
	likeTerms := buildPayloadAnchorLikeTerms(backfillNonRepoIDAnchorTerms(catalog))
	for _, anchor := range raw {
		found := false
		for _, term := range likeTerms {
			if strings.Contains(term, anchor) {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("raw anchor %q appears in no $1 LIKE term; $8 drifted from $1", anchor)
		}
	}
}
