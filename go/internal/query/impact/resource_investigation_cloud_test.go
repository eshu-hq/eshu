// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/impact/reverse"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/testutil"
)

func zipLambdaSelectorRows() [][]map[string]any {
	return [][]map[string]any{{
		{
			"id": "arn:aws:lambda:us-east-1:123456789012:function:acme-user-migration-lambda", "uid": "arn:aws:lambda:us-east-1:123456789012:function:acme-user-migration-lambda",
			"name": "acme-user-migration-lambda", "labels": []any{"CloudResource"},
			"resource_type": "aws_lambda_function", "provider": "aws", "environment": "prod",
			"arn": "arn:aws:lambda:us-east-1:123456789012:function:acme-user-migration-lambda",
		},
	}}
}

func investigateZipLambda(t *testing.T, graph *recordingResourceInvestigationGraph, ctx context.Context) map[string]any {
	t.Helper()
	handler := &Handler{Neo4j: graph, Profile: querycontract.ProfileLocalAuthoritative}
	mux := http.NewServeMux()
	handler.Mount(mux)
	req := httptest.NewRequest(
		http.MethodPost,
		"/api/v0/impact/resource-investigation",
		bytes.NewBufferString(`{"resource_id":"arn:aws:lambda:us-east-1:123456789012:function:acme-user-migration-lambda","resource_type":"cloud_resource"}`),
	)
	if ctx != nil {
		req = req.WithContext(ctx)
	}
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 body=%s", w.Code, w.Body.String())
	}
	return testutil.DecodeImpactEnvelopeData(t, w)
}

func stringsFromAny(t *testing.T, value any) []string {
	t.Helper()
	raw, _ := value.([]any)
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		text, ok := item.(string)
		if !ok {
			t.Fatalf("non-string item %#v", item)
		}
		out = append(out, text)
	}
	return out
}

func TestInvestigateResourceSurfacesCognitoCloudConsumersAndClearsUsageMissing(t *testing.T) {
	t.Parallel()

	graph := &recordingResourceInvestigationGraph{
		runRows: zipLambdaSelectorRows(),
		cloudConsumerRows: []map[string]any{
			{
				"consumer_uid": "arn:aws:cognito-idp:us-east-1:123456789012:userpool/us-east-1_B", "consumer_name": "pool-b",
				"consumer_resource_type": "aws_cognito_user_pool", "relationship_type": "AWS_cognito_user_pool_uses_lambda_trigger",
				"aws_relationship_type": "cognito_user_pool_uses_lambda_trigger",
			},
			{
				"consumer_uid": "arn:aws:cognito-idp:us-east-1:123456789012:userpool/us-east-1_A", "consumer_name": "pool-a",
				"consumer_resource_type": "aws_cognito_user_pool", "relationship_type": "AWS_cognito_user_pool_uses_lambda_trigger",
				"aws_relationship_type": "cognito_user_pool_uses_lambda_trigger",
			},
		},
	}
	data := investigateZipLambda(t, graph, nil)

	consumers, _ := data["cloud_consumers"].([]any)
	if len(consumers) != 2 {
		t.Fatalf("cloud_consumers = %#v, want 2 Cognito consumers", data["cloud_consumers"])
	}
	first := consumers[0].(map[string]any)
	if first["consumer_name"] != "pool-a" || first["relationship_type"] != "AWS_cognito_user_pool_uses_lambda_trigger" ||
		first["direction"] != "incoming" {
		t.Fatalf("cloud_consumers[0] = %#v, want sorted pool-a incoming Cognito trigger", first)
	}
	if missing := stringsFromAny(t, data["missing_evidence"]); slices.Contains(missing, "resource_usage_relationship_missing") {
		t.Fatalf("missing_evidence = %v, want resource_usage_relationship_missing cleared by cloud consumers", missing)
	}
	if limitations := stringsFromAny(t, data["limitations"]); slices.Contains(limitations, resourceInvestigationUsageMissingLimitation) {
		t.Fatalf("limitations = %v, want usage-missing limitation cleared", limitations)
	}
	if got := data["cloud_consumer_count"]; got != float64(2) {
		t.Fatalf("cloud_consumer_count = %#v, want 2", got)
	}

	var consumerCypher string
	for _, call := range graph.runCalls {
		if strings.Contains(call.cypher, "MATCH (consumer:CloudResource)-[rel:") {
			consumerCypher = call.cypher
		}
	}
	if !strings.Contains(consumerCypher, "AWS_cognito_user_pool_uses_lambda_trigger") ||
		!strings.Contains(consumerCypher, "resource.uid = $resource_uid") ||
		!strings.Contains(consumerCypher, "LIMIT $limit") {
		t.Fatalf("consumer cypher not anchored/bounded/allowlisted:\n%s", consumerCypher)
	}
}

func TestInvestigateResourceKeepsUsageMissingWithoutWorkloadsOrConsumers(t *testing.T) {
	t.Parallel()

	data := investigateZipLambda(t, &recordingResourceInvestigationGraph{runRows: zipLambdaSelectorRows()}, nil)
	if _, ok := data["cloud_consumers"]; ok {
		t.Fatalf("cloud_consumers present without consumers: %#v", data["cloud_consumers"])
	}
	if missing := stringsFromAny(t, data["missing_evidence"]); !slices.Contains(missing, "resource_usage_relationship_missing") {
		t.Fatalf("missing_evidence = %v, want resource_usage_relationship_missing", missing)
	}
}

func TestInvestigateResourceWithholdsUngrantedCloudConsumersFromScopedCaller(t *testing.T) {
	t.Parallel()

	graph := &recordingResourceInvestigationGraph{
		runRows: [][]map[string]any{{
			{
				"id": "cr:lambda", "uid": "cr:lambda", "name": "fn", "labels": []any{"CloudResource"},
				"resource_type": "aws_lambda_function", "repo_id": "repo-granted",
			},
		}},
		cloudConsumerRows: []map[string]any{
			{"consumer_uid": "cr:pool-untagged", "relationship_type": "AWS_cognito_user_pool_uses_lambda_trigger"},
			{"consumer_uid": "cr:pool-foreign", "consumer_repo_id": "repo-foreign", "relationship_type": "AWS_cognito_user_pool_uses_lambda_trigger"},
			{"consumer_uid": "cr:pool-granted", "consumer_repo_id": "repo-granted", "relationship_type": "AWS_cognito_user_pool_uses_lambda_trigger"},
		},
	}
	ctx := auth.ContextWithAuthContext(context.Background(), auth.AuthContext{
		Mode:                 auth.AuthModeScoped,
		AllowedRepositoryIDs: []string{"repo-granted"},
	})
	selected := &ResourceInvestigationCandidate{ID: "cr:lambda", UID: "cr:lambda", Labels: []string{"CloudResource"}}
	anchor, params := resourceInvestigationCloudAnchor(selected)
	consumers, _, err := reverse.LoadCloudConsumers(ctx, graph, anchor, params, 10,
		querycontract.RepositoryAccessFilterFromContext(ctx))
	if err != nil {
		t.Fatalf("LoadCloudConsumers() error = %v", err)
	}
	if len(consumers) != 1 || consumers[0]["consumer_uid"] != "cr:pool-granted" {
		t.Fatalf("consumers = %#v, want only the granted consumer", consumers)
	}
}

func TestInvestigateResourceSurfacesDerivedZipLambdaBuildRepo(t *testing.T) {
	t.Parallel()

	graph := &recordingResourceInvestigationGraph{
		runRows: zipLambdaSelectorRows(),
		derivedBuildRows: []map[string]any{{
			"repo_id": "repository:r_lambda", "repo_name": "acme/acme-user-migration-lambda",
			"match_key": "acme-user-migration-lambda", "evidence_refs": []any{".github/workflows/deploy-prod.yml:17"},
			"confidence": 0.8,
		}},
	}
	data := investigateZipLambda(t, graph, nil)
	build, _ := data["build_repo"].(map[string]any)
	if build["status"] != "derived" || build["confidence"] != "derived" ||
		build["repo_id"] != "repository:r_lambda" || build["resolution_path"] != "workflow_lambda_deploy_target" {
		t.Fatalf("build_repo = %#v, want derived workflow deploy-target repo", build)
	}
	if refs := stringsFromAny(t, build["evidence_refs"]); !slices.Equal(refs, []string{".github/workflows/deploy-prod.yml:17"}) {
		t.Fatalf("build_repo.evidence_refs = %v, want workflow file:line", refs)
	}
	var derivedCypher string
	for _, call := range graph.runCalls {
		if strings.Contains(call.cypher, "DERIVED_OWNED_BY") && strings.Contains(call.cypher, "workflow_lambda_deploy_target") {
			derivedCypher = call.cypher
		}
	}
	if derivedCypher == "" || !strings.Contains(derivedCypher, "resource.uid = $resource_uid") {
		t.Fatalf("derived build cypher missing or unanchored:\n%s", derivedCypher)
	}
}

func TestInvestigateResourceDerivedBuildAmbiguousAcrossRepos(t *testing.T) {
	t.Parallel()

	graph := &recordingResourceInvestigationGraph{
		runRows: zipLambdaSelectorRows(),
		derivedBuildRows: []map[string]any{
			{"repo_id": "repository:r_a", "repo_name": "a"},
			{"repo_id": "repository:r_b", "repo_name": "b"},
		},
	}
	data := investigateZipLambda(t, graph, nil)
	build, _ := data["build_repo"].(map[string]any)
	if build["status"] != "ambiguous" || build["confidence"] != "derived" {
		t.Fatalf("build_repo = %#v, want derived ambiguous", build)
	}
	if _, ok := build["repo_id"]; ok {
		t.Fatalf("ambiguous build_repo projected a top-level repo_id: %#v", build)
	}
}

func TestInvestigateResourceCloudEvidenceErrorFailsRoute(t *testing.T) {
	t.Parallel()

	graph := &recordingResourceInvestigationGraph{
		runRows:          zipLambdaSelectorRows(),
		cloudConsumerErr: errors.New("consumer read failed"),
	}
	handler := &Handler{Neo4j: graph, Profile: querycontract.ProfileLocalAuthoritative}
	mux := http.NewServeMux()
	handler.Mount(mux)
	req := httptest.NewRequest(http.MethodPost, "/api/v0/impact/resource-investigation",
		bytes.NewBufferString(`{"resource_id":"arn:aws:lambda:us-east-1:123456789012:function:acme-user-migration-lambda"}`))
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500 on cloud evidence read failure", w.Code)
	}
	if strings.Contains(w.Body.String(), "consumer read failed") {
		t.Fatalf("backend error leaked into body: %s", w.Body.String())
	}
}

// TestInvestigateResourceCloudGrantBoundBeforeLimit proves both cloud reads
// push the scoped caller's grant into WHERE before LIMIT $limit (with the
// grant arrays bound), so cross-tenant rows cannot consume the limit slots
// ahead of granted rows (#5167 filter-before-limit shape).
func TestInvestigateResourceCloudGrantBoundBeforeLimit(t *testing.T) {
	t.Parallel()

	graph := &recordingResourceInvestigationGraph{}
	ctx := auth.ContextWithAuthContext(context.Background(), auth.AuthContext{
		Mode:                 auth.AuthModeScoped,
		AllowedRepositoryIDs: []string{"repo-granted"},
	})
	access := querycontract.RepositoryAccessFilterFromContext(ctx)
	selected := &ResourceInvestigationCandidate{ID: "cr:lambda", UID: "cr:lambda", Labels: []string{"CloudResource"}}
	anchor, params := resourceInvestigationCloudAnchor(selected)
	if _, _, err := reverse.LoadCloudConsumers(ctx, graph, anchor, params, 10, access); err != nil {
		t.Fatalf("LoadCloudConsumers() error = %v", err)
	}
	if _, err := reverse.LoadDerivedBuilds(ctx, graph, anchor, params, 10, access); err != nil {
		t.Fatalf("LoadDerivedBuilds() error = %v", err)
	}
	assertGrantBeforeLimit := func(marker, predicate string) {
		t.Helper()
		for _, call := range graph.runCalls {
			if !strings.Contains(call.cypher, marker) {
				continue
			}
			grantAt := strings.Index(call.cypher, predicate)
			limitAt := strings.Index(call.cypher, "LIMIT $limit")
			if grantAt < 0 || limitAt < 0 || grantAt > limitAt {
				t.Fatalf("cypher for %s must carry %q before LIMIT $limit:\n%s", marker, predicate, call.cypher)
			}
			if !querycontract.GraphParamContains(call.params, "allowed_repository_ids", "repo-granted") {
				t.Fatalf("params for %s = %#v, want allowed_repository_ids bound with repo-granted", marker, call.params)
			}
			return
		}
		t.Fatalf("no recorded cypher contains %q: %#v", marker, graph.runCalls)
	}
	assertGrantBeforeLimit("MATCH (consumer:CloudResource)-[rel:", "consumer.repo_id IN $allowed_repository_ids")
	assertGrantBeforeLimit("DERIVED_OWNED_BY", "repo.id IN $allowed_repository_ids")
}

func TestResourceInvestigationCloudConsumersClearUsageMissingPastOffset(t *testing.T) {
	t.Parallel()

	req := ResourceInvestigationRequest{Limit: 1, Offset: 5}
	page := pageResourceInvestigationSections(req, nil, nil, nil, false, false, false)
	page.withCloudConsumers([]map[string]any{{
		"consumer_uid": "cr:pool", "relationship_type": "AWS_cognito_user_pool_uses_lambda_trigger",
	}}, false)
	resp := page.response(req, map[string]any{"status": "resolved"},
		&ResourceInvestigationCandidate{ID: "cr:lambda", Labels: []string{"CloudResource"}})
	missing, _ := resp["missing_evidence"].([]string)
	if slices.Contains(missing, "resource_usage_relationship_missing") {
		t.Fatalf("missing_evidence = %v, want usage marker cleared: verified consumers exist before the offset slice", missing)
	}
	limitations, _ := resp["limitations"].([]string)
	if slices.Contains(limitations, resourceInvestigationUsageMissingLimitation) {
		t.Fatalf("limitations = %v, want usage-missing limitation cleared past the offset", limitations)
	}
}

func TestInvestigateResourceSkipsCloudEvidenceForNonCloudAnchors(t *testing.T) {
	t.Parallel()

	handler := &Handler{Neo4j: &recordingResourceInvestigationGraph{}}
	got, err := handler.loadResourceInvestigationCloudEvidence(context.Background(), ResourceInvestigationRequest{Limit: 5},
		&ResourceInvestigationCandidate{ID: "tf:x", Labels: []string{"TerraformResource"}}, querycontract.RepositoryAccessFilter{})
	if err != nil || got.consumers != nil || got.derivedBuilds != nil {
		t.Fatalf("got=%+v err=%v, want no reads for non-CloudResource anchors", got, err)
	}
}
