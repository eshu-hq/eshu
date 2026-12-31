// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	factkeys "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/keys"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/relationships"
	payloadstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/payload"
)

// TestDeriveRelationshipReferenceCandidateKeyAnsiblePrefix proves the
// artifact_type_norm column keeps the ansible_ prefix the family predicate
// matches with LIKE 'ansible_%' (#10875).
func TestDeriveRelationshipReferenceCandidateKeyAnsiblePrefix(t *testing.T) {
	t.Parallel()

	row, ok, err := deriveRelationshipReferenceCandidateKeyRow(facts.Envelope{
		FactID:       "fact-ansible",
		ScopeID:      "git-repository-scope:github.com/acme/app",
		GenerationID: "gen-1",
		FactKind:     "content",
		Payload: map[string]any{
			"repo_id":       "github.com/acme/app",
			"artifact_type": "Ansible_Playbook",
			"content":       "hosts: all",
		},
	})
	if err != nil {
		t.Fatalf("deriveRelationshipReferenceCandidateKeyRow() error = %v, want nil", err)
	}
	if !ok {
		t.Fatal("deriveRelationshipReferenceCandidateKeyRow() ok = false, want true")
	}
	if row.ArtifactTypeNorm != "ansible_playbook" {
		t.Fatalf("ArtifactTypeNorm = %q, want %q", row.ArtifactTypeNorm, "ansible_playbook")
	}
	if row.KeysVersion != factkeys.RelationshipReferenceCandidateKeysVersion {
		t.Fatalf("KeysVersion = %d, want %d", row.KeysVersion, factkeys.RelationshipReferenceCandidateKeysVersion)
	}
}

// TestDeriveRelationshipReferenceCandidateKeyYamlSuffixGate proves the
// path_norm column keeps the yaml suffix the family predicate gates the
// ArgoCD and Salt content markers on (#10875).
func TestDeriveRelationshipReferenceCandidateKeyYamlSuffixGate(t *testing.T) {
	t.Parallel()

	row, ok, err := deriveRelationshipReferenceCandidateKeyRow(facts.Envelope{
		FactID:       "fact-yaml",
		ScopeID:      "scope",
		GenerationID: "gen",
		FactKind:     "content",
		Payload: map[string]any{
			"repo_id":       "repo-a",
			"artifact_type": "argocd",
			"content_path":  "deploy/App.YAML",
			"content":       "kind: Application",
		},
	})
	if err != nil {
		t.Fatalf("deriveRelationshipReferenceCandidateKeyRow() error = %v, want nil", err)
	}
	if !ok {
		t.Fatal("deriveRelationshipReferenceCandidateKeyRow() ok = false, want true")
	}
	if row.PathNorm != "deploy/app.yaml" {
		t.Fatalf("PathNorm = %q, want %q", row.PathNorm, "deploy/app.yaml")
	}
	if !row.ContentArgoCDKind {
		t.Error("ContentArgoCDKind = false, want true for 'kind: Application'")
	}
}

// TestDeriveRelationshipReferenceCandidateKeyApplicationSet proves an
// applicationset kind sets the ArgoCD marker through the application
// substring, exactly as the SQL LIKE '%kind: application%' does (#10875).
func TestDeriveRelationshipReferenceCandidateKeyApplicationSet(t *testing.T) {
	t.Parallel()

	row, ok, err := deriveRelationshipReferenceCandidateKeyRow(facts.Envelope{
		FactID:       "fact-appset",
		ScopeID:      "scope",
		GenerationID: "gen",
		FactKind:     "content",
		Payload: map[string]any{
			"repo_id": "repo-a",
			"content": "KIND: ApplicationSet",
		},
	})
	if err != nil {
		t.Fatalf("deriveRelationshipReferenceCandidateKeyRow() error = %v, want nil", err)
	}
	if !ok {
		t.Fatal("deriveRelationshipReferenceCandidateKeyRow() ok = false, want true")
	}
	if !row.ContentArgoCDKind {
		t.Error("ContentArgoCDKind = false, want true for 'KIND: ApplicationSet'")
	}
}

// TestDeriveRelationshipReferenceCandidateKeySaltSpaceBeforeColon proves the
// Salt conjunction is false when LIKE passes but the line regex fails:
// 'gitfs_remotes :' has a space before the colon, so the SQL conjunction
// (LIKE '%gitfs_remotes:%' AND ~ line) is false and Go must agree (#10875).
func TestDeriveRelationshipReferenceCandidateKeySaltSpaceBeforeColon(t *testing.T) {
	t.Parallel()

	row, ok, err := deriveRelationshipReferenceCandidateKeyRow(facts.Envelope{
		FactID:       "fact-salt",
		ScopeID:      "scope",
		GenerationID: "gen",
		FactKind:     "content",
		Payload: map[string]any{
			"repo_id":       "repo-a",
			"relative_path": "salt.sls",
			"content":       "gitfs_remotes :\n  - https://example.com/repo.git",
		},
	})
	if err != nil {
		t.Fatalf("deriveRelationshipReferenceCandidateKeyRow() error = %v, want nil", err)
	}
	if !ok {
		t.Fatal("deriveRelationshipReferenceCandidateKeyRow() ok = false, want true")
	}
	if row.ContentSaltGitfs {
		t.Error("ContentSaltGitfs = true, want false when a space precedes the colon")
	}
}

// TestDeriveRelationshipReferenceCandidateKeySaltPositive pins the true arm
// of the Salt conjunction: a line-anchored 'gitfs_remotes:' entry (#10875).
func TestDeriveRelationshipReferenceCandidateKeySaltPositive(t *testing.T) {
	t.Parallel()

	row, ok, err := deriveRelationshipReferenceCandidateKeyRow(facts.Envelope{
		FactID:       "fact-salt-pos",
		ScopeID:      "scope",
		GenerationID: "gen",
		FactKind:     "content",
		Payload: map[string]any{
			"repo_id": "repo-a",
			"content": "files:\ngitfs_remotes:\n  - https://example.com/repo.git",
		},
	})
	if err != nil {
		t.Fatalf("deriveRelationshipReferenceCandidateKeyRow() error = %v, want nil", err)
	}
	if !ok {
		t.Fatal("deriveRelationshipReferenceCandidateKeyRow() ok = false, want true")
	}
	if !row.ContentSaltGitfs {
		t.Error("ContentSaltGitfs = false, want true for a line-anchored gitfs_remotes entry")
	}
}

// TestDeriveRelationshipReferenceCandidateKeyFluxEmptyArray proves an empty
// flux_git_repositories array does not set the Flux marker: the parser
// serializes an empty array into every YAML file (#10875).
func TestDeriveRelationshipReferenceCandidateKeyFluxEmptyArray(t *testing.T) {
	t.Parallel()

	row, ok, err := deriveRelationshipReferenceCandidateKeyRow(facts.Envelope{
		FactID:       "fact-flux-empty",
		ScopeID:      "scope",
		GenerationID: "gen",
		FactKind:     "file",
		Payload: map[string]any{
			"repo_id":          "repo-a",
			"parsed_file_data": map[string]any{"flux_git_repositories": []any{}},
		},
	})
	if err != nil {
		t.Fatalf("deriveRelationshipReferenceCandidateKeyRow() error = %v, want nil", err)
	}
	if !ok {
		t.Fatal("deriveRelationshipReferenceCandidateKeyRow() ok = false, want true")
	}
	if row.FluxGitNonEmpty {
		t.Error("FluxGitNonEmpty = true, want false for an empty array")
	}
	if row.UMFluxGitRepositories {
		t.Error("UMFluxGitRepositories = true, want false for an empty array")
	}
}

// TestDeriveRelationshipReferenceCandidateKeyUnconditionalMarkers proves the
// nested and case-variant unconditional markers land in the um_* columns
// (#10875).
func TestDeriveRelationshipReferenceCandidateKeyUnconditionalMarkers(t *testing.T) {
	t.Parallel()

	row, ok, err := deriveRelationshipReferenceCandidateKeyRow(facts.Envelope{
		FactID:       "fact-markers",
		ScopeID:      "scope",
		GenerationID: "gen",
		FactKind:     "file",
		Payload: map[string]any{
			"repo_id":       "repo-a",
			"Artifact_Type": "ArgoCD",
			"nested": map[string]any{
				"ArgoCD_Applications": []any{map[string]any{"name": "x"}},
			},
		},
	})
	if err != nil {
		t.Fatalf("deriveRelationshipReferenceCandidateKeyRow() error = %v, want nil", err)
	}
	if !ok {
		t.Fatal("deriveRelationshipReferenceCandidateKeyRow() ok = false, want true")
	}
	if !row.UMArtifactArgoCD {
		t.Error("UMArtifactArgoCD = false, want true for case-variant artifact_type key")
	}
	if !row.UMArgoCDApplications {
		t.Error("UMArgoCDApplications = false, want true for nested non-empty array")
	}
	if row.UMArgoCDApplicationsets {
		t.Error("UMArgoCDApplicationsets = true, want false (absent)")
	}
	if row.UMFluxGitRepositories {
		t.Error("UMFluxGitRepositories = true, want false (absent)")
	}
}

// TestDeriveRelationshipReferenceCandidateKeyEmptyStreamStillWrites proves a
// version-1 row is derived even when the token stream is empty: the reader
// trusts per-row keys_version, and an absent row means legacy fallback.
// Every non-tombstone eligible fact gets a row (#10875).
func TestDeriveRelationshipReferenceCandidateKeyEmptyStreamStillWrites(t *testing.T) {
	t.Parallel()

	row, ok, err := deriveRelationshipReferenceCandidateKeyRow(facts.Envelope{
		FactID:       "fact-empty",
		ScopeID:      "scope",
		GenerationID: "gen",
		FactKind:     "content",
		Payload:      map[string]any{},
	})
	if err != nil {
		t.Fatalf("deriveRelationshipReferenceCandidateKeyRow() error = %v, want nil", err)
	}
	if !ok {
		t.Fatal("deriveRelationshipReferenceCandidateKeyRow() ok = false, want true for empty stream")
	}
	if row.ReferenceKey != "" {
		t.Fatalf("ReferenceKey = %q, want empty for a payload with no tokens", row.ReferenceKey)
	}
}

// TestDeriveRelationshipReferenceCandidateKeyMarshalErrorPropagates proves a
// payload the fact insert itself could not marshal is an error here, never a
// silent skip that would leave the row missing while the fact exists
// (#10875, #10861 D2).
func TestDeriveRelationshipReferenceCandidateKeyMarshalErrorPropagates(t *testing.T) {
	t.Parallel()

	_, _, err := deriveRelationshipReferenceCandidateKeyRow(facts.Envelope{
		FactID:       "fact-bad",
		ScopeID:      "scope",
		GenerationID: "gen",
		FactKind:     "content",
		Payload:      map[string]any{"repo_id": "repo-a", "bad": func() {}},
	})
	if err == nil {
		t.Fatal("deriveRelationshipReferenceCandidateKeyRow() error = nil, want marshal failure")
	}
}

// TestDeriveRelationshipReferenceCandidateKeySkipsTombstonesAndOtherKinds
// proves tombstones and ineligible kinds still yield no row (#10875).
func TestDeriveRelationshipReferenceCandidateKeySkipsTombstonesAndOtherKinds(t *testing.T) {
	t.Parallel()

	for name, envelope := range map[string]facts.Envelope{
		"tombstone": {
			FactID: "tombstone", ScopeID: "scope", GenerationID: "gen",
			FactKind: "content", IsTombstone: true,
			Payload: map[string]any{"repo_id": "repo-a"},
		},
		"repository": {
			FactID: "repository", ScopeID: "scope", GenerationID: "gen",
			FactKind: "repository",
			Payload:  map[string]any{"repo_id": "repo-a"},
		},
	} {
		_, ok, err := deriveRelationshipReferenceCandidateKeyRow(envelope)
		if err != nil {
			t.Fatalf("%s: error = %v, want nil", name, err)
		}
		if ok {
			t.Fatalf("%s: ok = true, want false", name)
		}
	}
}

func jsonbTextSimForMarkerDiff(compact []byte) string {
	var text strings.Builder
	inString, escaped := false, false
	for _, ch := range string(compact) {
		text.WriteRune(ch)
		switch {
		case escaped:
			escaped = false
		case inString && ch == '\\':
			escaped = true
		case ch == '"':
			inString = !inString
		case !inString && (ch == ':' || ch == ','):
			text.WriteByte(' ')
		}
	}
	return text.String()
}

func anyRelationshipUMBit(row factkeys.RelationshipReferenceCandidateKeyRow) bool {
	return row.UMKindApplication ||
		row.UMArtifactArgoCD ||
		row.UMArgoCDApplications ||
		row.UMArgoCDApplicationsets ||
		row.UMFluxGitRepositories
}

// TestDeriveRelationshipReferenceCandidateKeyDifferentialSuperset proves that
// every payload matched by legacy lower(payload::text) LIKE ANY(UnconditionalPayloadMarkers)
// sets at least one um_* bit in deriveRelationshipReferenceCandidateKeyRow across
// both in-memory typed shapes and JSONB-decoded shapes, with zero false negatives (#12019).
func TestDeriveRelationshipReferenceCandidateKeyDifferentialSuperset(t *testing.T) {
	t.Parallel()

	if factkeys.RelationshipReferenceCandidateKeysVersion != 3 {
		t.Fatalf("relationshipReferenceCandidateKeysVersion = %d, want 3", factkeys.RelationshipReferenceCandidateKeysVersion)
	}
	markers := relationships.UnconditionalPayloadMarkers()
	if len(markers) != 5 {
		t.Fatalf("UnconditionalPayloadMarkers() len = %d, want 5 (update um_* columns and version contract if markers changed)", len(markers))
	}

	cases := []struct {
		name           string
		factKind       string
		isTombstone    bool
		payload        map[string]any
		expectPositive bool
		expectNegative bool
	}{
		{"content_kind_application_yaml", "content", false, map[string]any{"repo_id": "r1", "content": "apiVersion: argoproj.io/v1alpha1\nkind: Application\n"}, true, false},
		{"content_kind_applicationset_mixed_case", "content", false, map[string]any{"repo_id": "r1", "content_body": "KIND: ApplicationSet"}, true, false},
		{"artifact_type_argocd_top_level", "content", false, map[string]any{"repo_id": "r1", "artifact_type": "argocd"}, true, false},
		{"artifact_type_argocd_nested_mixed_case", "file", false, map[string]any{"repo_id": "r1", "nested": map[string]any{"Artifact_Type": "ArgoCD"}}, true, false},
		{"argocd_applications_json_slice", "file", false, map[string]any{"repo_id": "r1", "parsed_file_data": map[string]any{"argocd_applications": []any{map[string]any{"name": "app"}}}}, true, false},
		{"argocd_applicationsets_json_slice", "file", false, map[string]any{"repo_id": "r1", "parsed_file_data": map[string]any{"argocd_applicationsets": []any{map[string]any{"name": "set"}}}}, true, false},
		{"flux_git_repositories_json_slice", "file", false, map[string]any{"repo_id": "r1", "parsed_file_data": map[string]any{"flux_git_repositories": []any{map[string]any{"url": "https://github.com/acme/a"}}}}, true, false},
		{"in_memory_string_slice_kind_application", "content", false, map[string]any{"repo_id": "r1", "lines": []string{"apiVersion: v1", "kind: Application"}}, true, false},
		{"in_memory_map_string_string_artifact_type", "content", false, map[string]any{"repo_id": "r1", "meta": map[string]string{"artifact_type": "ArgoCD"}}, true, false},
		{"in_memory_map_string_string_key_marker", "content", false, map[string]any{"repo_id": "r1", "meta": map[string]string{"kind: Application": "yes"}}, true, false},
		{"in_memory_map_any_key_marker", "content", false, map[string]any{"repo_id": "r1", "kind: ApplicationSet": true}, true, false},
		{"in_memory_typed_map_slice_argocd_apps", "file", false, map[string]any{"repo_id": "r1", "parsed_file_data": map[string]any{"argocd_applications": []map[string]any{{"name": "a"}}}}, true, false},
		{"in_memory_typed_map_slice_argocd_appsets", "file", false, map[string]any{"repo_id": "r1", "parsed_file_data": map[string]any{"argocd_applicationsets": []map[string]any{{"name": "s"}}}}, true, false},
		{"in_memory_typed_map_slice_flux_git", "file", false, map[string]any{"repo_id": "r1", "parsed_file_data": map[string]any{"flux_git_repositories": []map[string]any{{"url": "u"}}}}, true, false},
		{"in_memory_typed_map_string_slice_bucket", "file", false, map[string]any{"repo_id": "r1", "parsed_file_data": map[string]any{"flux_git_repositories": []map[string]string{{"url": "u"}}}}, true, false},
		{"json_raw_message_compact_artifact_argocd", "file", false, map[string]any{"repo_id": "r1", "raw": json.RawMessage(`{"artifact_type":"argocd","service":"raw-svc"}`)}, true, false},
		{"in_memory_struct_time_and_oversized_blob", "content", false, map[string]any{
			"repo_id": "r1",
			"meta": struct {
				Target string `json:"target_service"`
			}{Target: "struct-svc"},
			"ts":      time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
			"content": "blob=" + strings.Repeat("ab", 2048) + " short-svc",
		}, false, true},
		{"gcp_cloud_relationship_with_marker", cloud.GCPCloudRelationshipFactKind, false, map[string]any{"artifact_type": "argocd", "target": "svc"}, true, false},
		{"negative_empty_buckets", "file", false, map[string]any{"repo_id": "r1", "parsed_file_data": map[string]any{"argocd_applications": []any{}, "argocd_applicationsets": []map[string]any{}, "flux_git_repositories": nil}}, false, true},
		{"negative_non_object_array_elements", "file", false, map[string]any{"repo_id": "r1", "parsed_file_data": map[string]any{"argocd_applications": []any{"not-an-object"}, "flux_git_repositories": []string{"https://example.com"}}}, false, true},
		{"negative_artifact_type_prefix_only", "content", false, map[string]any{"repo_id": "r1", "artifact_type": "argocd-other"}, false, true},
		{"negative_kind_deployment_and_kubernetes", "content", false, map[string]any{"repo_id": "r1", "artifact_type": "kubernetes", "content": "kind: Deployment\nmetadata:\n  name: application-svc"}, false, true},
		{"tombstone_with_markers_skipped", "content", true, map[string]any{"repo_id": "r1", "artifact_type": "argocd", "content": "kind: Application"}, false, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			env := facts.Envelope{
				FactID: "f-" + tc.name, ScopeID: "git-repository-scope:r1", GenerationID: "g1",
				FactKind: tc.factKind, IsTombstone: tc.isTombstone, Payload: tc.payload,
			}
			inMemRow, ok, err := deriveRelationshipReferenceCandidateKeyRow(env)
			if err != nil {
				t.Fatalf("derive in-memory: %v", err)
			}
			if tc.isTombstone {
				if ok {
					t.Fatal("tombstone must return ok=false")
				}
				return
			}
			if !ok {
				t.Fatal("eligible non-tombstone returned ok=false")
			}
			raw, err := payloadstore.MarshalPayload(tc.payload)
			if err != nil {
				t.Fatalf("MarshalPayload: %v", err)
			}
			var decoded map[string]any
			if err := json.Unmarshal(raw, &decoded); err != nil {
				t.Fatalf("json.Unmarshal: %v", err)
			}
			decodedEnv := env
			decodedEnv.Payload = decoded
			decodedRow, ok, err := deriveRelationshipReferenceCandidateKeyRow(decodedEnv)
			if err != nil || !ok {
				t.Fatalf("derive json-decoded = (%v, %v), want (true, nil)", ok, err)
			}
			if inMemRow.KeysVersion != 3 || decodedRow.KeysVersion != 3 {
				t.Fatalf("KeysVersion inMem=%d decoded=%d, want 3/3", inMemRow.KeysVersion, decodedRow.KeysVersion)
			}
			if !reflect.DeepEqual(inMemRow.ReferenceTokens, decodedRow.ReferenceTokens) {
				t.Fatalf("ReferenceTokens mismatch between in-memory write and JSONB-decoded backfill:\ninMem:   %v\ndecoded: %v",
					inMemRow.ReferenceTokens, decodedRow.ReferenceTokens)
			}
			for _, tok := range inMemRow.ReferenceTokens {
				if len(tok) > relationships.MaxCatalogReferenceTokenBytes {
					t.Fatalf("ReferenceTokens emitted oversized token len=%d > %d", len(tok), relationships.MaxCatalogReferenceTokenBytes)
				}
			}

			loweredJSONB := strings.ToLower(jsonbTextSimForMarkerDiff(raw))
			legacyMatched := false
			for _, m := range markers {
				if strings.Contains(loweredJSONB, m) {
					legacyMatched = true
					break
				}
			}
			inMemUM := anyRelationshipUMBit(inMemRow)
			decodedUM := anyRelationshipUMBit(decodedRow)
			if legacyMatched && (!inMemUM || !decodedUM) {
				t.Fatalf("FALSE NEGATIVE vs legacy UnconditionalPayloadMarkers: legacyMatched=true inMemUM=%v decodedUM=%v jsonb=%s",
					inMemUM, decodedUM, loweredJSONB)
			}
			if tc.expectPositive && (!legacyMatched || !inMemUM || !decodedUM) {
				t.Fatalf("positive case mismatch: legacyMatched=%v inMemUM=%v decodedUM=%v jsonb=%s",
					legacyMatched, inMemUM, decodedUM, loweredJSONB)
			}
			if tc.expectNegative && (legacyMatched || inMemUM || decodedUM) {
				t.Fatalf("negative control matched: legacyMatched=%v inMemUM=%v decodedUM=%v jsonb=%s",
					legacyMatched, inMemUM, decodedUM, loweredJSONB)
			}
		})
	}
}
