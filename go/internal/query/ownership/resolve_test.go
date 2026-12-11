// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownership

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"testing"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

func TestResolveInputValidationAndProfileGates(t *testing.T) {
	t.Parallel()

	h := &Handler{Neo4j: &fakeOwnershipGraph{}}

	t.Run("empty resources rejected with 400", func(t *testing.T) {
		rec := invokeResolve(t, h, `{"resources":[]}`, nil, false)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("over 100 resources rejected with 400", func(t *testing.T) {
		many := make([]string, MaxResources+1)
		for i := range many {
			many[i] = fmt.Sprintf("res-%d", i)
		}
		raw, _ := json.Marshal(ResolveRequest{Resources: many})
		rec := invokeResolve(t, h, string(raw), nil, false)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("blank selector rejected with 400", func(t *testing.T) {
		rec := invokeResolve(t, h, `{"resources":["orders-api","   "]}`, nil, false)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("unknown JSON field rejected with 400", func(t *testing.T) {
		rec := invokeResolve(t, h, `{"resources":["orders-api"],"extra":true}`, nil, false)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("local_lightweight rejected with 501", func(t *testing.T) {
		light := &Handler{Neo4j: &fakeOwnershipGraph{}, Profile: querycontract.ProfileLocalLightweight}
		rec := invokeResolve(t, light, `{"resources":["orders-api"]}`, nil, true)
		if rec.Code != http.StatusNotImplemented {
			t.Fatalf("status = %d, want 501: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("nil neo4j rejected with 503", func(t *testing.T) {
		noGraph := &Handler{Profile: querycontract.ProfileProduction}
		rec := invokeResolve(t, noGraph, `{"resources":["orders-api"]}`, nil, true)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("status = %d, want 503: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("graph timeout mapped via tracing.WriteGraphReadError to 504", func(t *testing.T) {
		failing := &Handler{Neo4j: &fakeOwnershipGraph{runErr: context.DeadlineExceeded}}
		rec := invokeResolve(t, failing, `{"resources":["orders-api"]}`, nil, true)
		if rec.Code != http.StatusGatewayTimeout {
			t.Fatalf("status = %d, want 504: %s", rec.Code, rec.Body.String())
		}
	})
}

func TestResolveStrictPrecedenceLadderAndCodeownersHydration(t *testing.T) {
	t.Parallel()

	g := &fakeOwnershipGraph{
		anchorRows: []map[string]any{
			{"matched_selector": "arn:t1a", "node_label": "CloudResource", "uid": "cr:t1a", "resource_type": "aws_ecr_repository", "name": "t1a", "arn": "arn:t1a", "owning_repo_id": "repository:r_t2"},
			{"matched_selector": "arn:t1b", "node_label": "CloudResource", "uid": "cr:t1b", "resource_type": "aws_s3_bucket", "name": "t1b", "arn": "arn:t1b", "owning_repo_id": "repository:r_t2"},
			{"matched_selector": "arn:t2", "node_label": "CloudResource", "uid": "cr:t2", "resource_type": "aws_rds_cluster", "name": "t2", "arn": "arn:t2", "owning_repo_id": "repository:r_t2"},
			{"matched_selector": "arn:t3", "node_label": "CloudResource", "uid": "cr:t3", "resource_type": "aws_lambda_function", "name": "t3", "arn": "arn:t3"},
			{"matched_selector": "oci-registry://123456789012.dkr.ecr.us-east-1.amazonaws.com/t6", "node_label": "OciRegistryRepository", "uid": "oci-registry://123456789012.dkr.ecr.us-east-1.amazonaws.com/t6", "resource_type": "oci_registry_repository", "name": "t6"},
			{"matched_selector": "arn:no-co", "node_label": "CloudResource", "uid": "cr:no-co", "resource_type": "aws_lambda_function", "name": "no-co", "arn": "arn:no-co", "owning_repo_id": "repository:r_no_co"},
			{"matched_selector": "arn:unowned", "node_label": "CloudResource", "uid": "cr:unowned", "resource_type": "aws_s3_bucket", "name": "unowned", "arn": "arn:unowned"},
		},
		provRows: []map[string]any{
			// t1a has Tier 1a, Tier 1b, Tier 3, AND Tier 6 derived -> Tier 1a MUST win.
			{"resource_uid": "cr:t1a", "resource_label": "CloudResource", "tier_rank": tierTerraformStateMatch, "match_basis": MatchBasisTerraformStateMatch, "confidence": ConfidenceExact, "repository_id": "repository:r_t1a", "repo_slug": "acme/t1a"},
			{"resource_uid": "cr:t1a", "resource_label": "CloudResource", "tier_rank": tierTerraformStateBackend, "match_basis": MatchBasisTerraformStateBackend, "confidence": ConfidenceExact, "repository_id": "repository:r_t1b"},
			{"resource_uid": "cr:t1a", "resource_label": "CloudResource", "tier_rank": tierDerived, "match_basis": "workflow_ecr_build_push_target", "confidence": ConfidenceDerived, "repository_id": "repository:r_t6", "evidence_kinds": []any{"github_actions_workflow"}},
			// t1b has Tier 1b + owning_repo_id -> Tier 1b MUST win.
			{"resource_uid": "cr:t1b", "resource_label": "CloudResource", "tier_rank": tierTerraformStateBackend, "match_basis": MatchBasisTerraformStateBackend, "confidence": ConfidenceExact, "repository_id": "repository:r_t1b", "remote_url": "https://github.com/acme/t1b.git"},
			// t3 has Tier 3 built_from + Tier 6 derived -> Tier 3 MUST win.
			{"resource_uid": "cr:t3", "resource_label": "CloudResource", "tier_rank": tierBuiltFrom, "match_basis": MatchBasisBuiltFrom, "confidence": ConfidenceExact, "repository_id": "repository:r_t3", "repo_slug": "acme/t3"},
			{"resource_uid": "cr:t3", "resource_label": "CloudResource", "tier_rank": tierDerived, "match_basis": "lambda_ecr_image_repo_owner", "confidence": ConfidenceDerived, "repository_id": "repository:r_t6"},
			// t6 OCI repo has ONLY Tier 6 derived (#12462).
			{"resource_uid": "oci-registry://123456789012.dkr.ecr.us-east-1.amazonaws.com/t6", "resource_label": "OciRegistryRepository", "tier_rank": tierDerived, "match_basis": "oci_repo_exact_built_from", "confidence": ConfidenceDerived, "repository_id": "repository:r_t6", "repo_slug": "acme/t6", "evidence_kinds": []any{"container_image_built_from", "oci_registry_repository"}},
		},
		hydrateRows: []map[string]any{
			// r_t1a: catch-all "*" at order 0 with two co-owners MUST beat path override at order 5.
			{"repository_id": "repository:r_t1a", "repository_name": "t1a", "repo_slug": "acme/t1a", "pattern": "*", "source_path": ".github/CODEOWNERS", "order_index": 0, "owner_ref": "@acme/team-b"},
			{"repository_id": "repository:r_t1a", "repository_name": "t1a", "repo_slug": "acme/t1a", "pattern": "*", "source_path": ".github/CODEOWNERS", "order_index": 0, "owner_ref": "@acme/team-a"},
			{"repository_id": "repository:r_t1a", "repository_name": "t1a", "repo_slug": "acme/t1a", "pattern": "docs/*", "source_path": ".github/CODEOWNERS", "order_index": 5, "owner_ref": "@acme/docs"},
			// r_t1b: NO catch-all, only path overrides -> fallback to highest order_index.
			{"repository_id": "repository:r_t1b", "repository_name": "t1b", "remote_url": "https://github.com/acme/t1b.git", "pattern": "infra/*", "source_path": "CODEOWNERS", "order_index": 2, "owner_ref": "@acme/infra"},
			// r_no_co: repository exists with NO DECLARES_CODEOWNER rows.
			{"repository_id": "repository:r_no_co", "repository_name": "no-co", "repo_slug": "acme/no-co", "pattern": "", "source_path": "", "order_index": 0, "owner_ref": ""},
		},
	}
	content := &fakeOwnershipContent{
		entries: []querycontract.RepositoryCatalogEntry{
			{ID: "repository:r_t5", Name: "direct-repo", RepoSlug: "acme/direct-repo"},
			{ID: "repository:r_t4", Name: "catalog-repo", RepoSlug: "acme/catalog-repo"},
			{ID: "repository:r_t6_sc", Name: "derived-repo", RepoSlug: "acme/derived-repo"},
		},
	}
	catalog := &fakeBatchCatalogStore{
		rows: []querycontract.ServiceCatalogCorrelationRow{
			{EntityRef: "component:default/orders-svc", DisplayName: "orders-svc", RepositoryID: "repository:r_t4", OwnerRef: "@acme/catalog-owner", Outcome: "exact"},
			{EntityRef: "component:default/derived-svc", DisplayName: "derived-svc", RepositoryID: "repository:r_t6_sc", OwnerRef: "@acme/derived-owner", Outcome: "derived"},
		},
	}

	h := &Handler{Neo4j: g, Content: content, Correlations: catalog}
	reqBody, _ := json.Marshal(ResolveRequest{Resources: []string{
		"arn:t1a",
		"arn:t1b",
		"arn:t2",
		"arn:t3",
		"component:default/orders-svc",
		"acme/direct-repo",
		"123456789012.dkr.ecr.us-east-1.amazonaws.com/t6",
		"derived-svc",
		"arn:no-co",
		"arn:unowned",
		"does-not-exist",
	}})

	rec := invokeResolve(t, h, string(reqBody), nil, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}

	var env struct {
		Data  ResolveResponse              `json:"data"`
		Truth *querycontract.TruthEnvelope `json:"truth"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	resp := env.Data
	if resp.Count != 11 || resp.ResolvedCount != 9 || resp.UnresolvedCount != 2 || resp.AmbiguousCount != 0 {
		t.Fatalf("counts = %+v, want count=11 resolved=9 ambiguous=0 unresolved=2", resp)
	}

	// Tier 1a + catch-all co-owners precedence.
	r0 := resp.Results[0]
	if r0.Status != StatusResolved || r0.MatchBasis != MatchBasisTerraformStateMatch || r0.Confidence != ConfidenceExact || r0.RepositoryID != "repository:r_t1a" {
		t.Fatalf("r0 = %+v, want Tier 1a exact repository:r_t1a", r0)
	}
	if !r0.HasCodeowners || !slices.Equal(r0.DefaultCodeowners, []string{"@acme/team-a", "@acme/team-b"}) || len(r0.PathOverrideOwners) != 1 {
		t.Fatalf("r0 codeowners = defaults:%v overrides:%+v has:%v", r0.DefaultCodeowners, r0.PathOverrideOwners, r0.HasCodeowners)
	}

	// Tier 1b + fallback owner + derived repo_slug from remote_url.
	r1 := resp.Results[1]
	if r1.MatchBasis != MatchBasisTerraformStateBackend || r1.RepositoryID != "repository:r_t1b" || r1.RepoSlug != "acme/t1b" || !slices.Equal(r1.DefaultCodeowners, []string{"@acme/infra"}) {
		t.Fatalf("r1 = %+v", r1)
	}

	// Tier 2 owning_repo_id.
	if resp.Results[2].MatchBasis != MatchBasisOwningRepoID || resp.Results[2].RepositoryID != "repository:r_t2" {
		t.Fatalf("r2 = %+v", resp.Results[2])
	}

	// Tier 3 built_from beats derived.
	if resp.Results[3].MatchBasis != MatchBasisBuiltFrom || resp.Results[3].Confidence != ConfidenceExact || resp.Results[3].RepositoryID != "repository:r_t3" {
		t.Fatalf("r3 = %+v", resp.Results[3])
	}

	// Tier 4 exact service_catalog + effective_owner from service_catalog.
	r4 := resp.Results[4]
	if r4.MatchBasis != MatchBasisServiceCatalog || r4.Confidence != ConfidenceExact || r4.RepositoryID != "repository:r_t4" || r4.EffectiveOwner == nil || r4.EffectiveOwner.OwnerRef != "@acme/catalog-owner" {
		t.Fatalf("r4 = %+v", r4)
	}

	// Tier 5 direct repository selector.
	r5 := resp.Results[5]
	if r5.MatchBasis != MatchBasisRepositorySelector || r5.Confidence != ConfidenceExact || r5.RepositoryID != "repository:r_t5" || r5.RepoSlug != "acme/direct-repo" {
		t.Fatalf("r5 = %+v", r5)
	}

	// Tier 6 derived graph edge (#12462) preserving match_basis and evidence_kinds.
	r6 := resp.Results[6]
	if r6.Status != StatusResolved || r6.Confidence != ConfidenceDerived || r6.MatchBasis != "oci_repo_exact_built_from" || r6.RepositoryID != "repository:r_t6" || !slices.Equal(r6.EvidenceKinds, []string{"container_image_built_from", "oci_registry_repository"}) {
		t.Fatalf("r6 = %+v", r6)
	}

	// Tier 6 derived service_catalog.
	r7 := resp.Results[7]
	if r7.Status != StatusResolved || r7.Confidence != ConfidenceDerived || r7.MatchBasis != MatchBasisServiceCatalogDerived || r7.RepositoryID != "repository:r_t6_sc" {
		t.Fatalf("r7 = %+v", r7)
	}

	// Resolved repo with no CODEOWNERS file: has_codeowners=false, distinct from unresolved.
	r8 := resp.Results[8]
	if r8.Status != StatusResolved || r8.RepositoryID != "repository:r_no_co" || r8.HasCodeowners || len(r8.DefaultCodeowners) != 0 {
		t.Fatalf("r8 = %+v", r8)
	}

	// Unowned cloud resource (unscoped) vs not found.
	if resp.Results[9].Status != StatusUnresolved || resp.Results[9].Reason != ReasonNoRepositoryOwner || resp.Results[9].Resource == nil {
		t.Fatalf("r9 = %+v", resp.Results[9])
	}
	if resp.Results[10].Status != StatusUnresolved || resp.Results[10].Reason != ReasonNotFound || resp.Results[10].Resource != nil {
		t.Fatalf("r10 = %+v", resp.Results[10])
	}

	// Total backend queries across all 5 legs MUST be <= 5 (3 Neo4j + 1 Content + 1 Postgres = 5).
	totalQueries := g.callCount() + content.calls + catalog.batchCalls + catalog.fallbackCalls
	if totalQueries > 5 {
		t.Fatalf("total backend queries = %d, want <= 5 (neo4j=%d content=%d pg_batch=%d)", totalQueries, g.callCount(), content.calls, catalog.batchCalls)
	}
}

func TestResolveAmbiguityFailsClosedAtWinningTierAndBoundsCandidates(t *testing.T) {
	t.Parallel()

	provRows := make([]map[string]any, 0, 13)
	for i := 12; i >= 1; i-- {
		provRows = append(provRows, map[string]any{
			"resource_uid":    "cr:shared",
			"resource_label":  "CloudResource",
			"tier_rank":       tierTerraformStateMatch,
			"match_basis":     MatchBasisTerraformStateMatch,
			"confidence":      ConfidenceExact,
			"repository_id":   fmt.Sprintf("repository:r_%02d", i),
			"repo_slug":       fmt.Sprintf("acme/repo-%02d", i),
			"repository_name": fmt.Sprintf("repo-%02d", i),
		})
	}
	// Add a unique lower-tier owning_repo_id to prove we NEVER fall through on ambiguity.
	g := &fakeOwnershipGraph{
		anchorRows: []map[string]any{
			{"matched_selector": "arn:shared", "node_label": "CloudResource", "uid": "cr:shared", "resource_type": "aws_ecr_repository", "name": "shared", "arn": "arn:shared", "owning_repo_id": "repository:r_unique_lower"},
		},
		provRows: provRows,
	}

	rec := invokeResolve(t, &Handler{Neo4j: g}, `{"resources":["arn:shared"]}`, nil, false)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var resp ResolveResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	r := resp.Results[0]
	if r.Status != StatusAmbiguous || r.MatchBasis != MatchBasisTerraformStateMatch || r.Confidence != ConfidenceExact || r.Reason != ReasonAmbiguousRepositoryOwnership {
		t.Fatalf("ambiguous result = %+v, want fail-closed ambiguous at Tier 1a", r)
	}
	if r.RepositoryID != "" {
		t.Fatalf("ambiguous result must leave repository_id empty, got %q", r.RepositoryID)
	}
	if len(r.Candidates) != MaxCandidates || !r.CandidatesTruncated {
		t.Fatalf("candidates len=%d truncated=%v, want len=%d truncated=true", len(r.Candidates), r.CandidatesTruncated, MaxCandidates)
	}
	if r.Candidates[0].RepositoryID != "repository:r_01" || r.Candidates[9].RepositoryID != "repository:r_10" {
		t.Fatalf("candidates not deterministically sorted: first=%q last=%q", r.Candidates[0].RepositoryID, r.Candidates[9].RepositoryID)
	}
}

func TestResolve100ItemBatchExecutesInBoundedFiveQueriesAndEmitsSpan(t *testing.T) {
	origTracer := queryHandlerTracer
	recorder := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	queryHandlerTracer = tp.Tracer("test")
	t.Cleanup(func() {
		queryHandlerTracer = origTracer
		_ = tp.Shutdown(context.Background())
	})

	selectors := make([]string, MaxResources)
	anchorRows := make([]map[string]any, 0, MaxResources)
	provRows := make([]map[string]any, 0, MaxResources)
	hydrateRows := make([]map[string]any, 0, MaxResources)
	for i := 0; i < MaxResources; i++ {
		sel := fmt.Sprintf("arn:aws:ecr:us-east-1:123456789012:repository/svc-%03d", i)
		selectors[i] = sel
		if i < 80 {
			uid := fmt.Sprintf("cr:%03d", i)
			repoID := fmt.Sprintf("repository:r_%03d", i)
			anchorRows = append(anchorRows, map[string]any{
				"matched_selector": sel,
				"node_label":       "CloudResource",
				"uid":              uid,
				"resource_type":    "aws_ecr_repository",
				"name":             fmt.Sprintf("svc-%03d", i),
				"arn":              sel,
			})
			tier := tierDerived
			conf := ConfidenceDerived
			basis := "workflow_ecr_build_push_target"
			if i < 40 {
				tier = tierTerraformStateMatch
				conf = ConfidenceExact
				basis = MatchBasisTerraformStateMatch
			}
			provRows = append(provRows, map[string]any{
				"resource_uid":   uid,
				"resource_label": "CloudResource",
				"tier_rank":      tier,
				"match_basis":    basis,
				"confidence":     conf,
				"repository_id":  repoID,
				"repo_slug":      fmt.Sprintf("acme/svc-%03d", i),
			})
			hydrateRows = append(hydrateRows, map[string]any{
				"repository_id": repoID,
				"repo_slug":     fmt.Sprintf("acme/svc-%03d", i),
				"pattern":       "*",
				"source_path":   "CODEOWNERS",
				"order_index":   0,
				"owner_ref":     "@acme/platform",
			})
		}
	}

	g := &fakeOwnershipGraph{
		anchorRows:  anchorRows,
		provRows:    provRows,
		hydrateRows: hydrateRows,
	}
	content := &fakeOwnershipContent{}
	catalog := &fakeBatchCatalogStore{}
	h := &Handler{Neo4j: g, Content: content, Correlations: catalog}

	body, _ := json.Marshal(ResolveRequest{Resources: selectors})
	rec := invokeResolve(t, h, string(body), nil, false)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}

	var resp ResolveResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp.Count != MaxResources || resp.ResolvedCount != 80 || resp.UnresolvedCount != 20 {
		t.Fatalf("counts = %+v, want 100/80/20", resp)
	}
	for i, sel := range selectors {
		if resp.Results[i].Selector != sel {
			t.Fatalf("input order violated at index %d: got %q, want %q", i, resp.Results[i].Selector, sel)
		}
	}

	totalQueries := g.callCount() + content.calls + catalog.batchCalls
	if totalQueries > 5 {
		t.Fatalf("100-item batch issued %d backend queries, want <= 5 (neo4j=%d content=%d pg=%d)", totalQueries, g.callCount(), content.calls, catalog.batchCalls)
	}

	ended := recorder.Ended()
	if len(ended) != 1 || ended[0].Name() != telemetry.SpanQueryOwnershipResolve {
		t.Fatalf("spans = %v, want 1 span named %q", ended, telemetry.SpanQueryOwnershipResolve)
	}
}

func TestResolveCodeownersOverflowSentinelAndBaseCatalogFallback(t *testing.T) {
	t.Parallel()

	// Build codeownersHydrationEdgeCap + 1 rows spanning r_a (complete) and r_b (cut off).
	hydrateRows := make([]map[string]any, 0, codeownersHydrationEdgeCap+1)
	hydrateRows = append(hydrateRows, map[string]any{
		"repository_id": "repository:r_a",
		"repo_slug":     "acme/a",
		"pattern":       "*",
		"source_path":   "CODEOWNERS",
		"order_index":   0,
		"owner_ref":     "@acme/alpha",
	})
	for i := 1; i <= codeownersHydrationEdgeCap; i++ {
		hydrateRows = append(hydrateRows, map[string]any{
			"repository_id": "repository:r_b",
			"repo_slug":     "acme/b",
			"pattern":       fmt.Sprintf("dir-%d/*", i),
			"source_path":   "CODEOWNERS",
			"order_index":   i,
			"owner_ref":     "@acme/beta",
		})
	}

	g := &fakeOwnershipGraph{
		anchorRows: []map[string]any{
			{"matched_selector": "arn:a", "node_label": "CloudResource", "uid": "cr:a", "name": "a", "owning_repo_id": "repository:r_a"},
			{"matched_selector": "arn:b", "node_label": "CloudResource", "uid": "cr:b", "name": "b", "owning_repo_id": "repository:r_b"},
		},
		hydrateRows: hydrateRows,
	}
	baseCatalog := &fakeBaseCatalogStore{
		rows: []querycontract.ServiceCatalogCorrelationRow{
			{RepositoryID: "repository:r_a", OwnerRef: "@acme/manifest-a", Outcome: "exact"},
		},
	}

	h := &Handler{Neo4j: g, Correlations: baseCatalog}
	rec := invokeResolve(t, h, `{"resources":["arn:a","arn:b"]}`, nil, false)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var resp ResolveResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp.Results[0].CodeownersTruncated || !slices.Equal(resp.Results[0].DefaultCodeowners, []string{"@acme/alpha"}) {
		t.Fatalf("r_a = %+v, want complete summary", resp.Results[0])
	}
	if resp.Results[0].EffectiveOwner == nil || resp.Results[0].EffectiveOwner.OwnerRef != "@acme/manifest-a" {
		t.Fatalf("r_a effective_owner = %+v, want @acme/manifest-a via base store fallback", resp.Results[0].EffectiveOwner)
	}
	if !resp.Results[1].CodeownersTruncated || !resp.Results[1].HasCodeowners {
		t.Fatalf("r_b = %+v, want codeowners_truncated=true has_codeowners=true", resp.Results[1])
	}
	if baseCatalog.calls != 1 {
		t.Fatalf("baseCatalog.calls = %d, want 1", baseCatalog.calls)
	}
}
