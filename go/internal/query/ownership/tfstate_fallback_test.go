// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownership

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	reducertfstatecloud "github.com/eshu-hq/eshu/go/internal/reducer/cloud/tfstate"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
)

const (
	tfstateFallbackAlarmARN = "arn:aws:cloudwatch:us-east-1:750829603544:alarm:Lambda/lambda-node-user-migration-failure"
	tfstateFallbackScope    = "state_snapshot:s3:locator-user-mgmt"
	tfstateFallbackRepo     = "repository:terraform-stack-user-management"
)

// fakeTerraformStateARNLookup is a recording
// reducertfstatecloud.StateARNLookup double replaying canned active-state ARN
// matches.
type fakeTerraformStateARNLookup struct {
	matches  []reducertfstatecloud.ActiveStateARNMatch
	err      error
	calls    int
	lastARNs []string
}

func (f *fakeTerraformStateARNLookup) LoadActiveTerraformStateMatchesByARN(
	_ context.Context,
	_, _ string,
	arns []string,
) ([]reducertfstatecloud.ActiveStateARNMatch, error) {
	f.calls++
	f.lastARNs = append([]string(nil), arns...)
	if f.err != nil {
		return nil, f.err
	}
	return f.matches, nil
}

// fakeTerraformBackendQuery is a tfstatebackend.TerraformBackendQuery double
// replaying canned backend rows keyed by (backend_kind, locator_hash).
type fakeTerraformBackendQuery struct {
	rows map[tfstatebackend.BackendLocatorKey][]tfstatebackend.TerraformBackendRow
	err  error
}

func (f *fakeTerraformBackendQuery) ListTerraformBackendsByLocator(
	_ context.Context,
	backendKind, locatorHash string,
) ([]tfstatebackend.TerraformBackendRow, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.rows[tfstatebackend.BackendLocatorKey{BackendKind: backendKind, LocatorHash: locatorHash}], nil
}

func tfstateFallbackMatch() reducertfstatecloud.ActiveStateARNMatch {
	return reducertfstatecloud.ActiveStateARNMatch{
		ARN:               tfstateFallbackAlarmARN,
		StateScopeID:      tfstateFallbackScope,
		StateGenerationID: "gen-state-1",
		Address:           "aws_cloudwatch_metric_alarm.lambda-node-user-migration-failure",
		ResourceType:      "aws_cloudwatch_metric_alarm",
		Lineage:           "lineage-user-mgmt",
	}
}

func tfstateFallbackBackendRow(repoID string) tfstatebackend.TerraformBackendRow {
	return tfstatebackend.TerraformBackendRow{
		RepoID:      repoID,
		ScopeID:     "repo:" + repoID,
		CommitID:    "abc123",
		BackendKind: "s3",
		LocatorHash: "locator-user-mgmt",
	}
}

func resolveSingleResult(t *testing.T, recBody []byte) ResolutionResult {
	t.Helper()
	var resp ResolveResponse
	if err := json.Unmarshal(recBody, &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(resp.Results) != 1 {
		t.Fatalf("results = %d, want 1: %+v", len(resp.Results), resp.Results)
	}
	return resp.Results[0]
}

// TestResolveTerraformStateARNFallbackResolvesStateOnlyAlarm proves the #12977
// fallback: a Terraform-managed CloudWatch alarm ARN with no :CloudResource
// node resolves to its owning repository via the active terraform_state_resource
// ARN index plus backend ownership.
func TestResolveTerraformStateARNFallbackResolvesStateOnlyAlarm(t *testing.T) {
	t.Parallel()

	g := &fakeOwnershipGraph{
		hydrateRows: []map[string]any{
			{"repository_id": tfstateFallbackRepo, "repo_slug": "example-org/terraform-stack-user-management", "repository_name": "terraform-stack-user-management"},
		},
	}
	h := &Handler{
		Neo4j:              g,
		Content:            &fakeOwnershipContent{},
		Correlations:       &fakeBatchCatalogStore{},
		TerraformStateARNs: &fakeTerraformStateARNLookup{matches: []reducertfstatecloud.ActiveStateARNMatch{tfstateFallbackMatch()}},
		TerraformStateBackends: tfstatebackend.NewResolver(&fakeTerraformBackendQuery{
			rows: map[tfstatebackend.BackendLocatorKey][]tfstatebackend.TerraformBackendRow{
				{BackendKind: "s3", LocatorHash: "locator-user-mgmt"}: {tfstateFallbackBackendRow(tfstateFallbackRepo)},
			},
		}),
	}

	rec := invokeResolve(t, h, `{"resources":["`+tfstateFallbackAlarmARN+`"]}`, context.Background(), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	res := resolveSingleResult(t, rec.Body.Bytes())
	if res.Status != StatusResolved {
		t.Fatalf("status = %q, want resolved: %+v", res.Status, res)
	}
	if res.RepositoryID != tfstateFallbackRepo {
		t.Fatalf("repository_id = %q, want %q", res.RepositoryID, tfstateFallbackRepo)
	}
	if res.MatchBasis != MatchBasisTerraformStateARN {
		t.Fatalf("match_basis = %q, want %q", res.MatchBasis, MatchBasisTerraformStateARN)
	}
	if res.Confidence != ConfidenceExact {
		t.Fatalf("confidence = %q, want exact", res.Confidence)
	}
	if res.Resource == nil || res.Resource.ARN != tfstateFallbackAlarmARN {
		t.Fatalf("resource = %+v, want tfstate anchor carrying the alarm ARN", res.Resource)
	}
	if res.RepoSlug != "example-org/terraform-stack-user-management" {
		t.Fatalf("repo_slug = %q, want hydrated slug", res.RepoSlug)
	}
}

// TestResolveTerraformStateARNFallbackUnknownARNStaysNotFound proves an ARN
// with neither a :CloudResource node nor a terraform_state_resource match
// still resolves not_found with no resource metadata.
func TestResolveTerraformStateARNFallbackUnknownARNStaysNotFound(t *testing.T) {
	t.Parallel()

	arns := &fakeTerraformStateARNLookup{}
	h := &Handler{
		Neo4j:                  &fakeOwnershipGraph{},
		Content:                &fakeOwnershipContent{},
		Correlations:           &fakeBatchCatalogStore{},
		TerraformStateARNs:     arns,
		TerraformStateBackends: tfstatebackend.NewResolver(&fakeTerraformBackendQuery{}),
	}

	rec := invokeResolve(t, h, `{"resources":["arn:aws:lambda:us-east-1:750829603544:function:ghost"]}`, context.Background(), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	res := resolveSingleResult(t, rec.Body.Bytes())
	if res.Status != StatusUnresolved || res.Reason != ReasonNotFound {
		t.Fatalf("result = %+v, want unresolved not_found", res)
	}
	if res.Resource != nil || res.RepositoryID != "" {
		t.Fatalf("result leaked metadata: %+v", res)
	}
	if arns.calls != 1 {
		t.Fatalf("ARN lookup calls = %d, want 1 (unanchored ARN consults the fallback)", arns.calls)
	}
}

// TestResolveTerraformStateARNFallbackOwnerlessStateReportsNoOwner proves a
// tfstate-managed ARN whose backend no config repo owns resolves
// no_repository_owner (not not_found): the resource provably exists in state,
// it just has no owning repository.
func TestResolveTerraformStateARNFallbackOwnerlessStateReportsNoOwner(t *testing.T) {
	t.Parallel()

	h := &Handler{
		Neo4j:                  &fakeOwnershipGraph{},
		Content:                &fakeOwnershipContent{},
		Correlations:           &fakeBatchCatalogStore{},
		TerraformStateARNs:     &fakeTerraformStateARNLookup{matches: []reducertfstatecloud.ActiveStateARNMatch{tfstateFallbackMatch()}},
		TerraformStateBackends: tfstatebackend.NewResolver(&fakeTerraformBackendQuery{}),
	}

	rec := invokeResolve(t, h, `{"resources":["`+tfstateFallbackAlarmARN+`"]}`, context.Background(), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	res := resolveSingleResult(t, rec.Body.Bytes())
	if res.Status != StatusUnresolved || res.Reason != ReasonNoRepositoryOwner {
		t.Fatalf("result = %+v, want unresolved no_repository_owner", res)
	}
	if res.Resource == nil || res.Resource.ARN != tfstateFallbackAlarmARN {
		t.Fatalf("resource = %+v, want tfstate anchor carrying the alarm ARN", res.Resource)
	}
}

// TestResolveTerraformStateARNFallbackScopedGrants proves the fallback honors
// scoped repository grants: a granted caller resolves, while an ungranted
// caller gets a clean not_found with zero existence oracle.
func TestResolveTerraformStateARNFallbackScopedGrants(t *testing.T) {
	t.Parallel()

	newHandler := func() (*Handler, *fakeTerraformStateARNLookup) {
		arns := &fakeTerraformStateARNLookup{matches: []reducertfstatecloud.ActiveStateARNMatch{tfstateFallbackMatch()}}
		return &Handler{
			Neo4j:              &fakeOwnershipGraph{},
			Content:            &fakeOwnershipContent{},
			Correlations:       &fakeBatchCatalogStore{},
			TerraformStateARNs: arns,
			TerraformStateBackends: tfstatebackend.NewResolver(&fakeTerraformBackendQuery{
				rows: map[tfstatebackend.BackendLocatorKey][]tfstatebackend.TerraformBackendRow{
					{BackendKind: "s3", LocatorHash: "locator-user-mgmt"}: {tfstateFallbackBackendRow(tfstateFallbackRepo)},
				},
			}),
		}, arns
	}

	t.Run("granted resolves", func(t *testing.T) {
		t.Parallel()
		h, _ := newHandler()
		rec := invokeResolve(t, h, `{"resources":["`+tfstateFallbackAlarmARN+`"]}`, scopedAuthContext([]string{tfstateFallbackRepo}), false)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
		}
		res := resolveSingleResult(t, rec.Body.Bytes())
		if res.Status != StatusResolved || res.RepositoryID != tfstateFallbackRepo {
			t.Fatalf("result = %+v, want resolved to granted repo", res)
		}
	})

	t.Run("ungranted stays not_found with zero oracle", func(t *testing.T) {
		t.Parallel()
		h, _ := newHandler()
		rec := invokeResolve(t, h, `{"resources":["`+tfstateFallbackAlarmARN+`"]}`, scopedAuthContext([]string{"repository:other"}), false)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
		}
		res := resolveSingleResult(t, rec.Body.Bytes())
		if res.Status != StatusUnresolved || res.Reason != ReasonNotFound {
			t.Fatalf("result = %+v, want unresolved not_found", res)
		}
		if res.Resource != nil || res.RepositoryID != "" || res.RepoSlug != "" || len(res.Candidates) != 0 {
			t.Fatalf("result leaked metadata: %+v", res)
		}
	})
}

// TestResolveTerraformStateARNFallbackAmbiguousAcrossStates proves one ARN
// claimed by two state scopes owned by different repos fails closed as
// ambiguous with both candidates.
func TestResolveTerraformStateARNFallbackAmbiguousAcrossStates(t *testing.T) {
	t.Parallel()

	second := tfstateFallbackMatch()
	second.StateScopeID = "state_snapshot:s3:locator-other"
	const otherRepo = "repository:terraform-stack-other"
	h := &Handler{
		Neo4j:              &fakeOwnershipGraph{},
		Content:            &fakeOwnershipContent{},
		Correlations:       &fakeBatchCatalogStore{},
		TerraformStateARNs: &fakeTerraformStateARNLookup{matches: []reducertfstatecloud.ActiveStateARNMatch{tfstateFallbackMatch(), second}},
		TerraformStateBackends: tfstatebackend.NewResolver(&fakeTerraformBackendQuery{
			rows: map[tfstatebackend.BackendLocatorKey][]tfstatebackend.TerraformBackendRow{
				{BackendKind: "s3", LocatorHash: "locator-user-mgmt"}: {tfstateFallbackBackendRow(tfstateFallbackRepo)},
				{BackendKind: "s3", LocatorHash: "locator-other"}:     {tfstateFallbackBackendRow(otherRepo)},
			},
		}),
	}

	rec := invokeResolve(t, h, `{"resources":["`+tfstateFallbackAlarmARN+`"]}`, context.Background(), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	res := resolveSingleResult(t, rec.Body.Bytes())
	if res.Status != StatusAmbiguous {
		t.Fatalf("status = %q, want ambiguous: %+v", res.Status, res)
	}
	if len(res.Candidates) != 2 {
		t.Fatalf("candidates = %+v, want 2", res.Candidates)
	}
}

// TestResolveTerraformStateARNFallbackSkipsAnchoredAndNonARNSelectors proves
// the fallback only consults Postgres for unanchored ARN selectors: graph
// anchors and repository selectors never trigger the lookup.
func TestResolveTerraformStateARNFallbackSkipsAnchoredAndNonARNSelectors(t *testing.T) {
	t.Parallel()

	arns := &fakeTerraformStateARNLookup{}
	h := &Handler{
		Neo4j: &fakeOwnershipGraph{
			anchorRows: []map[string]any{
				{"matched_selector": "arn:anchored", "node_label": "CloudResource", "uid": "cr:anchored", "resource_type": "aws_lambda_function", "name": "anchored", "arn": "arn:anchored"},
			},
		},
		Content: &fakeOwnershipContent{
			entries: []querycontract.RepositoryCatalogEntry{
				{ID: "repository:acme", Name: "acme-web", RepoSlug: "acme/web"},
			},
		},
		Correlations:           &fakeBatchCatalogStore{},
		TerraformStateARNs:     arns,
		TerraformStateBackends: tfstatebackend.NewResolver(&fakeTerraformBackendQuery{}),
	}

	rec := invokeResolve(t, h, `{"resources":["arn:anchored","acme/web"]}`, context.Background(), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if arns.calls != 0 {
		t.Fatalf("ARN lookup calls = %d, want 0 (anchored ARN + repo selector skip the fallback)", arns.calls)
	}
}

// TestResolveTerraformStateARNFallbackDisabledWithoutWiring proves existing
// behavior is preserved when the fallback stores are unwired: a state-only
// ARN resolves not_found without consulting Postgres.
func TestResolveTerraformStateARNFallbackDisabledWithoutWiring(t *testing.T) {
	t.Parallel()

	h := &Handler{
		Neo4j:        &fakeOwnershipGraph{},
		Content:      &fakeOwnershipContent{},
		Correlations: &fakeBatchCatalogStore{},
	}

	rec := invokeResolve(t, h, `{"resources":["`+tfstateFallbackAlarmARN+`"]}`, context.Background(), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	res := resolveSingleResult(t, rec.Body.Bytes())
	if res.Status != StatusUnresolved || res.Reason != ReasonNotFound {
		t.Fatalf("result = %+v, want unresolved not_found", res)
	}
}
