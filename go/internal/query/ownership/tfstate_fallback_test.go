// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownership

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	reducertfstatecloud "github.com/eshu-hq/eshu/go/internal/reducer/cloud/tfstate"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
)

const (
	tfstateFallbackAlarmARN = "arn:aws:cloudwatch:us-east-1:123456789012:alarm:Lambda/orders-worker-failure"
	tfstateFallbackScope    = "state_snapshot:s3:locator-orders"
	tfstateFallbackRepo     = "repository:acme-terraform-stack-orders"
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
		Address:           "aws_cloudwatch_metric_alarm.orders-worker-failure",
		ResourceType:      "aws_cloudwatch_metric_alarm",
		Lineage:           "lineage-orders",
	}
}

func tfstateFallbackBackendRow(repoID string) tfstatebackend.TerraformBackendRow {
	return tfstatebackend.TerraformBackendRow{
		RepoID:      repoID,
		ScopeID:     "repo:" + repoID,
		CommitID:    "abc123",
		BackendKind: "s3",
		LocatorHash: "locator-orders",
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
			{"repository_id": tfstateFallbackRepo, "repo_slug": "acme/terraform-stack-orders", "repository_name": "terraform-stack-orders"},
		},
	}
	h := &Handler{
		Neo4j:              g,
		Content:            &fakeOwnershipContent{},
		Correlations:       &fakeBatchCatalogStore{},
		TerraformStateARNs: &fakeTerraformStateARNLookup{matches: []reducertfstatecloud.ActiveStateARNMatch{tfstateFallbackMatch()}},
		TerraformStateBackends: tfstatebackend.NewResolver(&fakeTerraformBackendQuery{
			rows: map[tfstatebackend.BackendLocatorKey][]tfstatebackend.TerraformBackendRow{
				{BackendKind: "s3", LocatorHash: "locator-orders"}: {tfstateFallbackBackendRow(tfstateFallbackRepo)},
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
	if res.RepoSlug != "acme/terraform-stack-orders" {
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

	rec := invokeResolve(t, h, `{"resources":["arn:aws:lambda:us-east-1:123456789012:function:ghost"]}`, context.Background(), false)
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
					{BackendKind: "s3", LocatorHash: "locator-orders"}: {tfstateFallbackBackendRow(tfstateFallbackRepo)},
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
				{BackendKind: "s3", LocatorHash: "locator-orders"}: {tfstateFallbackBackendRow(tfstateFallbackRepo)},
				{BackendKind: "s3", LocatorHash: "locator-other"}:  {tfstateFallbackBackendRow(otherRepo)},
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
	if res.Reason != ReasonAmbiguousRepositoryOwnership {
		t.Fatalf("reason = %q, want %q: %+v", res.Reason, ReasonAmbiguousRepositoryOwnership, res)
	}
	if len(res.Candidates) != 2 {
		t.Fatalf("candidates = %+v, want 2", res.Candidates)
	}
}

// TestResolveTerraformStateARNFallbackSameRepoMultiStateCollapses proves one
// ARN claimed by two state scopes owned by the SAME repo resolves to that
// repo: the fallback keys one physical anchor per ARN, so the two same-repo
// claims collapse instead of tripping ambiguous_resource_selector (#12980).
func TestResolveTerraformStateARNFallbackSameRepoMultiStateCollapses(t *testing.T) {
	t.Parallel()

	second := tfstateFallbackMatch()
	second.StateScopeID = "state_snapshot:s3:locator-orders-replica"
	h := &Handler{
		Neo4j:              &fakeOwnershipGraph{},
		Content:            &fakeOwnershipContent{},
		Correlations:       &fakeBatchCatalogStore{},
		TerraformStateARNs: &fakeTerraformStateARNLookup{matches: []reducertfstatecloud.ActiveStateARNMatch{tfstateFallbackMatch(), second}},
		TerraformStateBackends: tfstatebackend.NewResolver(&fakeTerraformBackendQuery{
			rows: map[tfstatebackend.BackendLocatorKey][]tfstatebackend.TerraformBackendRow{
				{BackendKind: "s3", LocatorHash: "locator-orders"}:         {tfstateFallbackBackendRow(tfstateFallbackRepo)},
				{BackendKind: "s3", LocatorHash: "locator-orders-replica"}: {tfstateFallbackBackendRow(tfstateFallbackRepo)},
			},
		}),
	}

	rec := invokeResolve(t, h, `{"resources":["`+tfstateFallbackAlarmARN+`"]}`, context.Background(), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	res := resolveSingleResult(t, rec.Body.Bytes())
	if res.Status != StatusResolved || res.RepositoryID != tfstateFallbackRepo {
		t.Fatalf("result = %+v, want resolved to the single owning repo", res)
	}
	if res.MatchBasis != MatchBasisTerraformStateARN {
		t.Fatalf("match_basis = %q, want %q", res.MatchBasis, MatchBasisTerraformStateARN)
	}
}

// TestResolveTerraformStateARNFallbackOwnedPlusOwnerlessResolves proves one
// ARN claimed by an owned state and an ownerless state resolves to the owning
// repo for an unscoped caller: the ownerless match contributes its anchor but
// no claim, and the single physical anchor keeps the selector out of
// ambiguous_resource_selector.
func TestResolveTerraformStateARNFallbackOwnedPlusOwnerlessResolves(t *testing.T) {
	t.Parallel()

	ownerless := tfstateFallbackMatch()
	ownerless.StateScopeID = "state_snapshot:s3:locator-orphan"
	h := &Handler{
		Neo4j:              &fakeOwnershipGraph{},
		Content:            &fakeOwnershipContent{},
		Correlations:       &fakeBatchCatalogStore{},
		TerraformStateARNs: &fakeTerraformStateARNLookup{matches: []reducertfstatecloud.ActiveStateARNMatch{tfstateFallbackMatch(), ownerless}},
		TerraformStateBackends: tfstatebackend.NewResolver(&fakeTerraformBackendQuery{
			rows: map[tfstatebackend.BackendLocatorKey][]tfstatebackend.TerraformBackendRow{
				{BackendKind: "s3", LocatorHash: "locator-orders"}: {tfstateFallbackBackendRow(tfstateFallbackRepo)},
			},
		}),
	}

	rec := invokeResolve(t, h, `{"resources":["`+tfstateFallbackAlarmARN+`"]}`, context.Background(), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	res := resolveSingleResult(t, rec.Body.Bytes())
	if res.Status != StatusResolved || res.RepositoryID != tfstateFallbackRepo {
		t.Fatalf("result = %+v, want resolved to the owning repo", res)
	}
}

// TestResolveTerraformStateARNFallbackMixedGrantMultiState proves a scoped
// caller granted one of two owning repos resolves to the granted repo with
// zero oracle of the other: no candidates, no foreign repository id.
func TestResolveTerraformStateARNFallbackMixedGrantMultiState(t *testing.T) {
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
				{BackendKind: "s3", LocatorHash: "locator-orders"}: {tfstateFallbackBackendRow(tfstateFallbackRepo)},
				{BackendKind: "s3", LocatorHash: "locator-other"}:  {tfstateFallbackBackendRow(otherRepo)},
			},
		}),
	}

	rec := invokeResolve(t, h, `{"resources":["`+tfstateFallbackAlarmARN+`"]}`, scopedAuthContext([]string{tfstateFallbackRepo}), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	res := resolveSingleResult(t, rec.Body.Bytes())
	if res.Status != StatusResolved || res.RepositoryID != tfstateFallbackRepo {
		t.Fatalf("result = %+v, want resolved to the granted repo", res)
	}
	if len(res.Candidates) != 0 {
		t.Fatalf("candidates = %+v, want none (zero oracle of the ungranted repo)", res.Candidates)
	}
}

// TestResolveTerraformStateARNFallbackAmbiguousBackendOwnerClaimsNothing proves
// a match whose state backend two config repos claim contributes no ownership
// claim (mirroring the TRACKS_STATE edge rule): an unscoped caller sees
// no_repository_owner with the anchor-recorded resource, not an ambiguous
// pick between the competing backends.
func TestResolveTerraformStateARNFallbackAmbiguousBackendOwnerClaimsNothing(t *testing.T) {
	t.Parallel()

	h := &Handler{
		Neo4j:              &fakeOwnershipGraph{},
		Content:            &fakeOwnershipContent{},
		Correlations:       &fakeBatchCatalogStore{},
		TerraformStateARNs: &fakeTerraformStateARNLookup{matches: []reducertfstatecloud.ActiveStateARNMatch{tfstateFallbackMatch()}},
		TerraformStateBackends: tfstatebackend.NewResolver(&fakeTerraformBackendQuery{
			rows: map[tfstatebackend.BackendLocatorKey][]tfstatebackend.TerraformBackendRow{
				{BackendKind: "s3", LocatorHash: "locator-orders"}: {
					tfstateFallbackBackendRow(tfstateFallbackRepo),
					tfstateFallbackBackendRow("repository:terraform-stack-other"),
				},
			},
		}),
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

// TestResolveTerraformStateARNFallbackMalformedScopeClaimsNothing proves a
// match whose StateScopeID is not a canonical state_snapshot:<backend>:<hash>
// id contributes no ownership claim: an unscoped caller sees
// no_repository_owner with the anchor-recorded resource rather than a claim
// resolved through a misparsed backend key.
func TestResolveTerraformStateARNFallbackMalformedScopeClaimsNothing(t *testing.T) {
	t.Parallel()

	malformed := tfstateFallbackMatch()
	malformed.StateScopeID = "bogus-scope-id"
	h := &Handler{
		Neo4j:              &fakeOwnershipGraph{},
		Content:            &fakeOwnershipContent{},
		Correlations:       &fakeBatchCatalogStore{},
		TerraformStateARNs: &fakeTerraformStateARNLookup{matches: []reducertfstatecloud.ActiveStateARNMatch{malformed}},
		TerraformStateBackends: tfstatebackend.NewResolver(&fakeTerraformBackendQuery{
			rows: map[tfstatebackend.BackendLocatorKey][]tfstatebackend.TerraformBackendRow{
				{BackendKind: "s3", LocatorHash: "locator-orders"}: {tfstateFallbackBackendRow(tfstateFallbackRepo)},
			},
		}),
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

// TestResolveTerraformStateARNFallbackStorageErrorsFailClosed pins the error
// contract for both fallback storage dependencies: ARN-index and backend-query
// failures fail the ownership request closed (HTTP 500) rather than silently
// downgrading to not_found.
func TestResolveTerraformStateARNFallbackStorageErrorsFailClosed(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("postgres unavailable")
	cases := []struct {
		name    string
		arns    *fakeTerraformStateARNLookup
		backend *fakeTerraformBackendQuery
	}{
		{
			name:    "arn_index_error",
			arns:    &fakeTerraformStateARNLookup{err: sentinel},
			backend: &fakeTerraformBackendQuery{},
		},
		{
			name:    "backend_resolver_error",
			arns:    &fakeTerraformStateARNLookup{matches: []reducertfstatecloud.ActiveStateARNMatch{tfstateFallbackMatch()}},
			backend: &fakeTerraformBackendQuery{err: sentinel},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			h := &Handler{
				Neo4j:                  &fakeOwnershipGraph{},
				Content:                &fakeOwnershipContent{},
				Correlations:           &fakeBatchCatalogStore{},
				TerraformStateARNs:     tc.arns,
				TerraformStateBackends: tfstatebackend.NewResolver(tc.backend),
			}
			rec := invokeResolve(t, h, `{"resources":["`+tfstateFallbackAlarmARN+`"]}`, context.Background(), false)
			if rec.Code != http.StatusInternalServerError {
				t.Fatalf("status = %d, want 500: %s", rec.Code, rec.Body.String())
			}
		})
	}
}
