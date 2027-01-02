// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factkeys

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
)

type failingJSONMarshaler struct {
	err error
}

func (f failingJSONMarshaler) MarshalJSON() ([]byte, error) {
	return nil, f.err
}

func TestRelationshipReferenceCandidateKeyDerivationAndRefresh(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	if err := RefreshRelationshipReferenceCandidateKeys(ctx, nil, nil); err != nil {
		t.Fatalf("nil error = %v", err)
	}
	if err := RefreshRelationshipReferenceCandidateKeys(ctx, &fakeKeyExecQueryer{}, nil); err != nil {
		t.Fatalf("empty envelopes error = %v", err)
	}
	if err := RefreshRelationshipReferenceCandidateKeys(ctx, nil, []facts.Envelope{{FactID: "fact-nil-db"}}); err != nil {
		t.Fatalf("nil db with non-empty envelopes error = %v", err)
	}
	if rows, err := RelationshipReferenceCandidateKeyRowsStrict(nil); err != nil || rows != nil {
		t.Fatalf("nil strict rows = %v, %v", rows, err)
	}
	if err := insertRelationshipReferenceCandidateKeyBatch(ctx, &fakeKeyExecQueryer{}, nil); err != nil {
		t.Fatalf("empty batch error = %v", err)
	}
	if err := RefreshRelationshipReferenceCandidateKeys(ctx, &fakeKeyExecQueryer{}, []facts.Envelope{{FactID: " "}}); err != nil {
		t.Fatalf("blank fact IDs error = %v", err)
	}

	rich := facts.Envelope{
		FactID:       "ref-1",
		ScopeID:      "git:repo-a",
		GenerationID: "gen-1",
		FactKind:     "file",
		Payload: map[string]any{
			"repo_id":       "REPO-A",
			"artifact_type": "argocd",
			"content":       "kind: Application\ngitfs_remotes:\n  - https://example.com/a.git",
			"content_path":  "deploy/app.yaml",
			"extra_num":     42,
			"nil_field":     nil,
			"parsed_file_data": map[string]any{
				"argocd_applications":    []map[string]any{{"name": "app"}},
				"argocd_applicationsets": []map[string]string{{"name": "appset"}},
				"flux_git_repositories":  []any{map[string]any{"url": "https://example.com/flux"}},
			},
			"nested_strings": map[string]string{"note": `"artifact_type": "argocd" "argocd_applications": [{ "argocd_applicationsets": [{ "flux_git_repositories": [{`},
			"raw":            json.RawMessage(`{"k":"kind: application"}`),
			"slice_str":      []string{"kind: application"},
			"slice_any":      []any{struct{ A int }{A: 1}},
		},
	}
	var rawRow RelationshipReferenceCandidateKeyRow
	scanRelationshipReferenceMarkers(map[string]any{"bad_raw": json.RawMessage(`{not json kind: application`)}, &rawRow)
	if !rawRow.UMKindApplication {
		t.Fatal("scanRelationshipReferenceMarkers should fall back to string scan on invalid json.RawMessage")
	}
	tomb := facts.Envelope{FactID: "tomb", FactKind: "content", IsTombstone: true, Payload: map[string]any{}}
	other := facts.Envelope{FactID: "other", FactKind: "repository", Payload: map[string]any{}}
	gcp := facts.Envelope{FactID: "gcp", ScopeID: "repository:acme/web", FactKind: cloud.GCPCloudRelationshipFactKind, Payload: map[string]any{"content_body": "body", "path": "x"}}

	rows, err := RelationshipReferenceCandidateKeyRowsStrict([]facts.Envelope{rich, tomb, other, gcp})
	if err != nil {
		t.Fatalf("derived rows error = %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("derived rows = %d, want 2", len(rows))
	}
	if !rows[0].ContentArgoCDKind || !rows[0].ContentSaltGitfs || !rows[0].FluxGitNonEmpty ||
		!rows[0].UMKindApplication || !rows[0].UMArtifactArgoCD || !rows[0].UMArgoCDApplications ||
		!rows[0].UMArgoCDApplicationsets || !rows[0].UMFluxGitRepositories || rows[0].SourceRepoID != "repo-a" {
		t.Fatalf("unexpected rich row flags: %+v", rows[0])
	}
	if RelationshipReferenceCandidateKeysVersion != 3 {
		t.Fatalf("RelationshipReferenceCandidateKeysVersion = %d, want 3; salt_gitfs_nonempty is additive and must not bump the v3 token/cutover contract", RelationshipReferenceCandidateKeysVersion)
	}
	if RelationshipReferencePayloadText(map[string]any{"n": 7}, "n") != "7" ||
		RelationshipReferencePayloadText(map[string]any{"n": nil}, "missing") != "" ||
		RelationshipReferencePathText(map[string]any{"relative_path": nil}) != "" ||
		RelationshipReferenceContentText(map[string]any{}) != "" ||
		RelationshipReferenceFluxGitNonEmpty(map[string]any{"parsed_file_data": map[string]any{"flux_git_repositories": []map[string]any{{"a": 1}}}}) != true ||
		RelationshipReferenceSaltGitfsNonEmpty(map[string]any{"parsed_file_data": map[string]any{"salt_gitfs_remotes": []map[string]any{{"git_source": "https://github.com/acme/formulas.git"}}}}) != true ||
		RelationshipReferenceSaltGitfsNonEmpty(map[string]any{"parsed_file_data": map[string]any{"salt_gitfs_remotes": []any{}}}) ||
		isNonEmptyObjectSlice(nil) || isNonEmptyObjectSlice([]any{}) || isNonEmptyObjectSlice([]int{1}) {
		t.Fatal("unexpected helper edge-case behavior")
	}
	if ids := AcceptedFactIDs([]facts.Envelope{{FactID: ""}, {FactID: "a"}, {FactID: "a"}}); len(ids) != 1 || ids[0] != "a" {
		t.Fatalf("AcceptedFactIDs = %v, want [a]", ids)
	}

	// Marshal failure propagates in strict derivation and Refresh.
	bad := facts.Envelope{FactID: "bad", FactKind: "file", Payload: map[string]any{"fn": func() {}}}
	if _, err := RelationshipReferenceCandidateKeyRowsStrict([]facts.Envelope{bad}); err == nil {
		t.Fatal("strict rows should return marshal error")
	}
	if err := RefreshRelationshipReferenceCandidateKeys(ctx, &fakeKeyExecQueryer{}, []facts.Envelope{bad}); err == nil {
		t.Fatal("Refresh should propagate marshal error")
	}

	dbExec := &fakeKeyExecQueryer{}
	batch := make([]facts.Envelope, 0, relationshipReferenceCandidateKeyBatchSize+2)
	for i := 0; i < relationshipReferenceCandidateKeyBatchSize+2; i++ {
		e := gcp
		e.FactID = fmt.Sprintf("r-%d", i)
		batch = append(batch, e)
	}
	if err := RefreshRelationshipReferenceCandidateKeys(ctx, dbExec, batch); err != nil {
		t.Fatalf("Refresh batch error = %v", err)
	}
	if len(dbExec.calls) != 3 {
		t.Fatalf("exec calls = %d, want 3", len(dbExec.calls))
	}
	if err := RefreshRelationshipReferenceCandidateKeys(ctx, &fakeKeyExecQueryer{}, []facts.Envelope{other}); err != nil {
		t.Fatalf("no-op refresh for skipped kind error = %v", err)
	}

	delErr := errors.New("del fail")
	if err := RefreshRelationshipReferenceCandidateKeys(ctx, &fakeKeyExecQueryer{execErrors: map[int]error{0: delErr}}, batch[:1]); !errors.Is(err, delErr) {
		t.Fatalf("delete error = %v, want wrapped %v", err, delErr)
	}
	insErr := errors.New("ins fail")
	if err := RefreshRelationshipReferenceCandidateKeys(ctx, &fakeKeyExecQueryer{execErrors: map[int]error{1: insErr}}, batch[:1]); !errors.Is(err, insErr) {
		t.Fatalf("insert error = %v, want wrapped %v", err, insErr)
	}
}

func TestDeriveRelationshipReferenceCandidateKeyRowErrorsReturnFalseAndWrapCause(t *testing.T) {
	t.Parallel()

	marshalSentinel := errors.New("marshal boom")
	badMarshal := facts.Envelope{
		FactID:   "bad-marshal",
		FactKind: "file",
		Payload:  map[string]any{"broken": failingJSONMarshaler{err: marshalSentinel}},
	}
	row, ok, err := DeriveRelationshipReferenceCandidateKeyRow(badMarshal)
	if ok {
		t.Fatalf("DeriveRelationshipReferenceCandidateKeyRow(badMarshal) ok = true, want false (row=%+v)", row)
	}
	if !errors.Is(err, marshalSentinel) {
		t.Fatalf("DeriveRelationshipReferenceCandidateKeyRow(badMarshal) error = %v, want wrapped %v", err, marshalSentinel)
	}
	if !strings.Contains(err.Error(), "marshal relationship reference payload") {
		t.Fatalf("DeriveRelationshipReferenceCandidateKeyRow(badMarshal) error = %q, want marshal context", err.Error())
	}

	overflowToken := facts.Envelope{
		FactID:   "bad-token",
		FactKind: "file",
		Payload:  map[string]any{"overflow": json.RawMessage("1e999")},
	}
	row, ok, err = DeriveRelationshipReferenceCandidateKeyRow(overflowToken)
	if ok {
		t.Fatalf("DeriveRelationshipReferenceCandidateKeyRow(overflowToken) ok = true, want false (row=%+v)", row)
	}
	var typeErr *json.UnmarshalTypeError
	if !errors.As(err, &typeErr) {
		t.Fatalf("DeriveRelationshipReferenceCandidateKeyRow(overflowToken) error = %v, want wrapped *json.UnmarshalTypeError", err)
	}
	if !strings.Contains(err.Error(), "extract relationship reference tokens") {
		t.Fatalf("DeriveRelationshipReferenceCandidateKeyRow(overflowToken) error = %q, want token extraction context", err.Error())
	}
}

// TestScanRelationshipReferenceMarkersIgnoresQuotedMarkerText pins the
// equivalence the derivation claims with the legacy lower(payload::text) LIKE
// arm: jsonb text escapes the quotes inside a string value or key, so marker
// text that carries a quote can only match through the real key and shape
// (the structural arm). A string that merely quotes the text must not set the
// bit, or the keyed loader admits rows the legacy predicate never selected
// (#13722). The quote-free `kind: application` marker stays a text match.
func TestScanRelationshipReferenceMarkersIgnoresQuotedMarkerText(t *testing.T) {
	t.Parallel()

	quoted := map[string]any{
		"as_value": `{"argocd_applications": [{"name": "sample"}], "argocd_applicationsets": [{"name": "sample"}]}`,
		"source":   `"flux_git_repositories": [{"url": "x"}] "artifact_type": "argocd"`,
		"nested":   map[string]string{`"argocd_applications": [{`: "v"},
		"list":     []string{`"artifact_type": "argocd"`},
		"raw":      json.RawMessage(`{"k":"\"argocd_applicationsets\": [{"}`),
		// Empty buckets stay unflagged, as before.
		"argocd_applications": nil,
	}
	var row RelationshipReferenceCandidateKeyRow
	scanRelationshipReferenceMarkers(quoted, &row)
	if row.UMArtifactArgoCD || row.UMArgoCDApplications || row.UMArgoCDApplicationsets || row.UMFluxGitRepositories || row.UMKindApplication {
		t.Fatalf("quoted marker text set marker bits: %+v", row)
	}

	structural := map[string]any{
		"artifact_type": "ArgoCD",
		"parsed_file_data": map[string]any{
			"argocd_applications":    []any{map[string]any{"name": "a"}},
			"argocd_applicationsets": []any{map[string]any{"name": "s"}},
			"flux_git_repositories":  []any{map[string]any{"url": "u"}},
		},
		"content": "apiVersion: argoproj.io/v1alpha1\nkind: Application\n",
	}
	var positive RelationshipReferenceCandidateKeyRow
	scanRelationshipReferenceMarkers(structural, &positive)
	if !positive.UMArtifactArgoCD || !positive.UMArgoCDApplications || !positive.UMArgoCDApplicationsets ||
		!positive.UMFluxGitRepositories || !positive.UMKindApplication {
		t.Fatalf("structural markers lost: %+v", positive)
	}
}

func TestRelationshipReferenceCrossplanePackagesNonEmptyShapes(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		payload map[string]any
		want    bool
	}{
		{name: "missing parsed_file_data", payload: map[string]any{}, want: false},
		{name: "empty any slice", payload: map[string]any{"parsed_file_data": map[string]any{"crossplane_packages": []any{}}}, want: false},
		{name: "non-empty any slice", payload: map[string]any{"parsed_file_data": map[string]any{"crossplane_packages": []any{map[string]any{"package": "ghcr.io/example-org/configuration-platform:v1.4.0"}}}}, want: true},
		{name: "empty map slice", payload: map[string]any{"parsed_file_data": map[string]any{"crossplane_packages": []map[string]any{}}}, want: false},
		{name: "non-empty map slice", payload: map[string]any{"parsed_file_data": map[string]any{"crossplane_packages": []map[string]any{{"package": "ghcr.io/example-org/configuration-platform:v1.4.0"}}}}, want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := RelationshipReferenceCrossplanePackagesNonEmpty(tc.payload); got != tc.want {
				t.Fatalf("RelationshipReferenceCrossplanePackagesNonEmpty() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestRelationshipReferenceCloudFormationNonEmptyShapes(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		payload map[string]any
		want    bool
	}{
		{name: "missing parsed_file_data", payload: map[string]any{}, want: false},
		{name: "empty resources", payload: map[string]any{"parsed_file_data": map[string]any{"cloudformation_resources": []any{}}}, want: false},
		{name: "non-empty resources", payload: map[string]any{"parsed_file_data": map[string]any{"cloudformation_resources": []any{map[string]any{"name": "App"}}}}, want: true},
		{name: "non-empty imports only stays false", payload: map[string]any{"parsed_file_data": map[string]any{"cloudformation_cross_stack_imports": []any{map[string]any{"name": "Vpc"}}}}, want: false},
		{name: "non-empty exports only stays false", payload: map[string]any{"parsed_file_data": map[string]any{"cloudformation_cross_stack_exports": []any{map[string]any{"name": "Svc"}}}}, want: false},
		{name: "non-empty outputs only stays false", payload: map[string]any{"parsed_file_data": map[string]any{"cloudformation_outputs": []any{map[string]any{"name": "URL"}}}}, want: false},
		{name: "all empty buckets", payload: map[string]any{"parsed_file_data": map[string]any{
			"cloudformation_resources":           []any{},
			"cloudformation_cross_stack_imports": []any{},
			"cloudformation_cross_stack_exports": []any{},
			"cloudformation_outputs":             []any{},
		}}, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := RelationshipReferenceCloudFormationNonEmpty(tc.payload); got != tc.want {
				t.Fatalf("RelationshipReferenceCloudFormationNonEmpty() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestDeriveArbitraryPathCrossplaneAndCloudFormationFileFactsSetSidecarBits(t *testing.T) {
	t.Parallel()

	crossplane, ok, err := DeriveRelationshipReferenceCandidateKeyRow(facts.Envelope{
		FactID:       "file:platform-gitops:providers.yaml",
		ScopeID:      "git-repository-scope:platform-gitops",
		GenerationID: "gen-1",
		FactKind:     "file",
		Payload: map[string]any{
			"repo_id":       "platform-gitops",
			"relative_path": "providers.yaml",
			"parsed_file_data": map[string]any{
				"crossplane_packages": []any{
					map[string]any{"package": "ghcr.io/example-org/configuration-platform:v1.4.0"},
				},
			},
		},
	})
	if err != nil || !ok {
		t.Fatalf("derive crossplane row: ok=%v err=%v", ok, err)
	}
	if !crossplane.CrossplanePackagesNonEmpty {
		t.Fatal("CrossplanePackagesNonEmpty = false, want true for non-empty parsed_file_data.crossplane_packages")
	}
	if crossplane.CloudFormationNonEmpty {
		t.Fatal("CloudFormationNonEmpty = true, want false for a Crossplane-only file fact")
	}

	cfn, ok, err := DeriveRelationshipReferenceCandidateKeyRow(facts.Envelope{
		FactID:       "file:platform-stack:infra/stack.yaml",
		ScopeID:      "git-repository-scope:platform-stack",
		GenerationID: "gen-1",
		FactKind:     "file",
		Payload: map[string]any{
			"repo_id":       "platform-stack",
			"relative_path": "infra/stack.yaml",
			"parsed_file_data": map[string]any{
				"cloudformation_resources": []any{
					map[string]any{"name": "ServerlessApp", "template_url": "https://github.com/acme/shared-lambda-templates/app.yaml"},
				},
			},
		},
	})
	if err != nil || !ok {
		t.Fatalf("derive cloudformation row: ok=%v err=%v", ok, err)
	}
	if !cfn.CloudFormationNonEmpty {
		t.Fatal("CloudFormationNonEmpty = false, want true for non-empty parsed_file_data.cloudformation_resources")
	}
	if cfn.CrossplanePackagesNonEmpty {
		t.Fatal("CrossplanePackagesNonEmpty = true, want false for a CloudFormation-only file fact")
	}

	empty, ok, err := DeriveRelationshipReferenceCandidateKeyRow(facts.Envelope{
		FactID:       "file:platform-gitops:empty.yaml",
		ScopeID:      "git-repository-scope:platform-gitops",
		GenerationID: "gen-1",
		FactKind:     "file",
		Payload: map[string]any{
			"repo_id":       "platform-gitops",
			"relative_path": "empty.yaml",
			"parsed_file_data": map[string]any{
				"crossplane_packages":      []any{},
				"cloudformation_resources": []any{},
			},
		},
	})
	if err != nil || !ok {
		t.Fatalf("derive empty row: ok=%v err=%v", ok, err)
	}
	if empty.CrossplanePackagesNonEmpty || empty.CloudFormationNonEmpty {
		t.Fatalf("empty structured buckets set sidecar bits: %+v", empty)
	}
}

func TestRelationshipReferenceSaltGitfsNonEmptyShapes(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		payload map[string]any
		want    bool
	}{
		{name: "missing parsed_file_data", payload: map[string]any{}, want: false},
		{name: "parsed_file_data not a map", payload: map[string]any{"parsed_file_data": "nope"}, want: false},
		{name: "missing salt_gitfs_remotes", payload: map[string]any{"parsed_file_data": map[string]any{}}, want: false},
		{name: "nil salt_gitfs_remotes", payload: map[string]any{"parsed_file_data": map[string]any{"salt_gitfs_remotes": nil}}, want: false},
		{name: "empty any slice", payload: map[string]any{"parsed_file_data": map[string]any{"salt_gitfs_remotes": []any{}}}, want: false},
		{name: "non-empty any slice", payload: map[string]any{"parsed_file_data": map[string]any{"salt_gitfs_remotes": []any{map[string]any{"git_source": "https://example.com/a.git"}}}}, want: true},
		{name: "empty map slice", payload: map[string]any{"parsed_file_data": map[string]any{"salt_gitfs_remotes": []map[string]any{}}}, want: false},
		{name: "non-empty map slice", payload: map[string]any{"parsed_file_data": map[string]any{"salt_gitfs_remotes": []map[string]any{{"git_source": "https://example.com/a.git"}}}}, want: true},
		{name: "non-slice default", payload: map[string]any{"parsed_file_data": map[string]any{"salt_gitfs_remotes": "https://example.com/a.git"}}, want: false},
		{name: "empty typed string slice", payload: map[string]any{"parsed_file_data": map[string]any{"salt_gitfs_remotes": []string{}}}, want: false},
		{name: "non-empty typed string slice", payload: map[string]any{"parsed_file_data": map[string]any{"salt_gitfs_remotes": []string{"https://example.com/a.git"}}}, want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := RelationshipReferenceSaltGitfsNonEmpty(tc.payload); got != tc.want {
				t.Fatalf("RelationshipReferenceSaltGitfsNonEmpty() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestDeriveRootLevelArgoCDFileFactSetsApplicationMarker(t *testing.T) {
	t.Parallel()

	envelope := facts.Envelope{
		FactID:       "file:helm_argocd_platform:application.yaml",
		ScopeID:      "git-repository-scope:helm_argocd_platform",
		GenerationID: "gen-1",
		FactKind:     "file",
		Payload: map[string]any{
			"repo_id":       "helm_argocd_platform",
			"relative_path": "application.yaml",
			"parsed_file_data": map[string]any{
				"argocd_applications": []any{
					map[string]any{
						"name":        "fixture-service",
						"source_repo": "https://github.com/acme/deployable-source.git",
					},
				},
				"argocd_applicationsets": []any{},
			},
		},
	}
	row, ok, err := DeriveRelationshipReferenceCandidateKeyRow(envelope)
	if err != nil {
		t.Fatalf("DeriveRelationshipReferenceCandidateKeyRow() error = %v", err)
	}
	if !ok {
		t.Fatal("DeriveRelationshipReferenceCandidateKeyRow() ok = false, want sidecar row for file fact")
	}
	if row.PathNorm != "application.yaml" {
		t.Fatalf("PathNorm = %q, want application.yaml", row.PathNorm)
	}
	if row.ArtifactTypeNorm != "" {
		t.Fatalf("ArtifactTypeNorm = %q, want empty for collector file facts", row.ArtifactTypeNorm)
	}
	if row.ContentArgoCDKind {
		t.Fatal("ContentArgoCDKind = true, want false when file fact has no content/content_body")
	}
	if !row.UMArgoCDApplications {
		t.Fatal("UMArgoCDApplications = false, want true for non-empty parsed_file_data.argocd_applications")
	}
	if row.UMArgoCDApplicationsets {
		t.Fatal("UMArgoCDApplicationsets = true, want false for empty applicationsets bucket")
	}
	if row.UMKindApplication {
		t.Fatal("UMKindApplication = true, want false when file fact payload has no 'kind: application' text")
	}
	if row.UMArtifactArgoCD || row.UMFluxGitRepositories {
		t.Fatalf("unexpected ArgoCD artifact / Flux markers set on application-only file fact: %+v", row)
	}
	if !strings.Contains(row.ReferenceKey, "deployable-source") {
		t.Fatalf("ReferenceKey = %q, want catalog token for deployable-source", row.ReferenceKey)
	}

	appSet := envelope
	appSet.FactID = "file:gitops:applicationset.yaml"
	appSet.Payload = map[string]any{
		"repo_id":       "gitops",
		"relative_path": "applicationset.yaml",
		"parsed_file_data": map[string]any{
			"argocd_applications": []any{},
			"argocd_applicationsets": []any{
				map[string]any{
					"name":                   "fixture-envs",
					"generator_source_repos": "https://github.com/acme/deployable-config.git",
				},
			},
		},
	}
	appSetRow, ok, err := DeriveRelationshipReferenceCandidateKeyRow(appSet)
	if err != nil {
		t.Fatalf("applicationset DeriveRelationshipReferenceCandidateKeyRow() error = %v", err)
	}
	if !ok {
		t.Fatal("applicationset DeriveRelationshipReferenceCandidateKeyRow() ok = false")
	}
	if appSetRow.UMArgoCDApplications {
		t.Fatal("applicationset UMArgoCDApplications = true, want false")
	}
	if !appSetRow.UMArgoCDApplicationsets {
		t.Fatal("applicationset UMArgoCDApplicationsets = false, want true")
	}
}

func TestInsertRelationshipReferenceCandidateKeyBatchUsesSequentialPlaceholders(t *testing.T) {
	t.Parallel()

	dbExec := &fakeKeyExecQueryer{}
	rows := []RelationshipReferenceCandidateKeyRow{
		{FactID: "fact-a", ScopeID: "scope-a", GenerationID: "gen-a", SourceRepoID: "repo-a", ReferenceKey: "key-a", KeysVersion: 3, FactKind: "file"},
		{FactID: "fact-b", ScopeID: "scope-b", GenerationID: "gen-b", SourceRepoID: "repo-b", ReferenceKey: "key-b", KeysVersion: 3, FactKind: "content"},
	}
	if err := insertRelationshipReferenceCandidateKeyBatch(context.Background(), dbExec, rows); err != nil {
		t.Fatalf("insert batch error = %v", err)
	}
	if len(dbExec.calls) != 1 {
		t.Fatalf("exec calls = %d, want 1", len(dbExec.calls))
	}
	query := dbExec.calls[0].query
	wantValues := "VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21), ($22, $23, $24, $25, $26, $27, $28, $29, $30, $31, $32, $33, $34, $35, $36, $37, $38, $39, $40, $41, $42)\nON CONFLICT"
	if !strings.Contains(query, wantValues) {
		t.Fatalf("batch VALUES clause mismatch:\ngot:  %s\nwant substring: %s", query, wantValues)
	}
	if got, want := len(dbExec.calls[0].args), 42; got != want {
		t.Fatalf("insert args = %d, want %d", got, want)
	}
	if got, want := cap(dbExec.calls[0].args), 42; got != want {
		t.Fatalf("insert args cap = %d, want exact preallocation %d", got, want)
	}
	if got, want := dbExec.calls[0].args[0], "fact-a"; got != want {
		t.Fatalf("first fact_id = %v, want %q", got, want)
	}
	if got, want := dbExec.calls[0].args[21], "fact-b"; got != want {
		t.Fatalf("second fact_id = %v, want %q", got, want)
	}
}
