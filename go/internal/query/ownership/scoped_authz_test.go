// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownership

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

func scopedAuthContext(allowedRepoIDs []string) context.Context {
	return auth.ContextWithAuthContext(context.Background(), auth.AuthContext{
		Mode:                 auth.AuthModeScoped,
		TenantID:             "tenant-a",
		WorkspaceID:          "tenant-a",
		SubjectClass:         "team",
		SubjectIDHash:        "sha256:tenant-a",
		PolicyRevisionHash:   "sha256:policy",
		AllowedRepositoryIDs: allowedRepoIDs,
	})
}

func TestResolveScopedEmptyGrantFastPathExecutesZeroBackendQueries(t *testing.T) {
	t.Parallel()

	g := &fakeOwnershipGraph{}
	content := &fakeOwnershipContent{}
	catalog := &fakeBatchCatalogStore{}
	h := &Handler{Neo4j: g, Content: content, Correlations: catalog}

	ctx := scopedAuthContext(nil)
	rec := invokeResolve(t, h, `{"resources":["arn:aws:ecr:us-east-1:123456789012:repository/secret","acme/secret"]}`, ctx, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}

	var env struct {
		Data  ResolveResponse              `json:"data"`
		Truth *querycontract.TruthEnvelope `json:"truth"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if env.Truth == nil || env.Truth.Basis != querycontract.TruthBasisNoBackendRead {
		t.Fatalf("truth basis = %+v, want %q", env.Truth, querycontract.TruthBasisNoBackendRead)
	}
	if env.Data.Count != 2 || env.Data.UnresolvedCount != 2 || env.Data.ResolvedCount != 0 {
		t.Fatalf("data = %+v, want 2 unresolved", env.Data)
	}
	for i, item := range env.Data.Results {
		if item.Status != StatusUnresolved || item.Reason != ReasonNotFound || item.Resource != nil || item.RepositoryID != "" || item.RepoSlug != "" {
			t.Fatalf("results[%d] = %+v, want clean not_found with zero leakage", i, item)
		}
	}
	if g.callCount() != 0 || content.calls != 0 || catalog.batchCalls != 0 || catalog.fallbackCalls != 0 {
		t.Fatalf("empty grant executed backend queries: neo4j=%d content=%d pg=%d/%d", g.callCount(), content.calls, catalog.batchCalls, catalog.fallbackCalls)
	}
}

func TestResolveScopedAuthzNoExistenceOracleAndGrantFilterBeforeAmbiguityAndHydration(t *testing.T) {
	t.Parallel()

	const grantedRepo = "repository:r_granted"
	const ungrantedRepo = "repository:r_secret_tenant"

	g := &fakeOwnershipGraph{
		anchorRows: []map[string]any{
			// Linked ONLY to ungranted repo -> MUST omit resource/repo and return not_found.
			{"matched_selector": "arn:secret-only", "node_label": "CloudResource", "uid": "cr:secret-only", "resource_type": "aws_ecr_repository", "name": "secret-only", "arn": "arn:secret-only", "owning_repo_id": ungrantedRepo},
			// Linked to BOTH granted and ungranted repo at Tier 1a -> grant filter runs BEFORE ambiguity, so it resolves cleanly!
			{"matched_selector": "arn:mixed", "node_label": "CloudResource", "uid": "cr:mixed", "resource_type": "aws_lambda_function", "name": "mixed", "arn": "arn:mixed"},
			// CloudResource with zero owners -> scoped caller still gets not_found with resource=nil.
			{"matched_selector": "arn:orphan", "node_label": "CloudResource", "uid": "cr:orphan", "resource_type": "aws_s3_bucket", "name": "orphan", "arn": "arn:orphan"},
		},
		provRows: []map[string]any{
			{"resource_uid": "cr:secret-only", "resource_label": "CloudResource", "tier_rank": tierTerraformStateMatch, "match_basis": MatchBasisTerraformStateMatch, "confidence": ConfidenceExact, "repository_id": ungrantedRepo, "repo_slug": "other/secret"},
			{"resource_uid": "cr:mixed", "resource_label": "CloudResource", "tier_rank": tierTerraformStateMatch, "match_basis": MatchBasisTerraformStateMatch, "confidence": ConfidenceExact, "repository_id": grantedRepo, "repo_slug": "acme/granted"},
			{"resource_uid": "cr:mixed", "resource_label": "CloudResource", "tier_rank": tierTerraformStateMatch, "match_basis": MatchBasisTerraformStateMatch, "confidence": ConfidenceExact, "repository_id": ungrantedRepo, "repo_slug": "other/secret"},
		},
		hydrateRows: []map[string]any{
			{"repository_id": grantedRepo, "repo_slug": "acme/granted", "pattern": "*", "source_path": "CODEOWNERS", "order_index": 0, "owner_ref": "@acme/granted-team"},
		},
	}
	content := &fakeOwnershipContent{
		entries: []querycontract.RepositoryCatalogEntry{
			{ID: grantedRepo, Name: "shared-name", RepoSlug: "acme/granted"},
			{ID: ungrantedRepo, Name: "shared-name", RepoSlug: "other/secret"},
		},
	}
	catalog := &fakeBatchCatalogStore{
		rows: []querycontract.ServiceCatalogCorrelationRow{
			{EntityRef: "secret-svc", RepositoryID: ungrantedRepo, OwnerRef: "@other/secret-team", Outcome: "exact"},
			{EntityRef: "granted-svc", RepositoryID: grantedRepo, OwnerRef: "@acme/granted-team", Outcome: "exact"},
		},
	}

	h := &Handler{Neo4j: g, Content: content, Correlations: catalog}
	ctx := scopedAuthContext([]string{grantedRepo})
	rec := invokeResolve(t, h, `{"resources":["arn:secret-only","arn:mixed","arn:orphan","shared-name","secret-svc"]}`, ctx, false)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}

	var resp ResolveResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	// 1. Secret-only CloudResource: zero existence oracle.
	r0 := resp.Results[0]
	if r0.Status != StatusUnresolved || r0.Reason != ReasonNotFound || r0.Resource != nil || r0.RepositoryID != "" || r0.RepoSlug != "" {
		t.Fatalf("secret-only leaked metadata: %+v", r0)
	}
	// 2. Mixed granted+ungranted: resolves cleanly to grantedRepo (NOT ambiguous!).
	r1 := resp.Results[1]
	if r1.Status != StatusResolved || r1.RepositoryID != grantedRepo || r1.Resource == nil || r1.Resource.UID != "cr:mixed" {
		t.Fatalf("mixed = %+v, want resolved to grantedRepo", r1)
	}
	// 3. Orphan CloudResource under scoped token: zero existence oracle.
	r2 := resp.Results[2]
	if r2.Status != StatusUnresolved || r2.Reason != ReasonNotFound || r2.Resource != nil {
		t.Fatalf("orphan leaked metadata to scoped caller: %+v", r2)
	}
	// 4. Direct repository selector "shared-name": only granted repo visible, resolves cleanly!
	r3 := resp.Results[3]
	if r3.Status != StatusResolved || r3.RepositoryID != grantedRepo || r3.MatchBasis != MatchBasisRepositorySelector {
		t.Fatalf("shared-name = %+v, want resolved to grantedRepo", r3)
	}
	// 5. Ungranted service-catalog correlation filtered out in Go.
	r4 := resp.Results[4]
	if r4.Status != StatusUnresolved || r4.Reason != ReasonNotFound || r4.RepositoryID != "" {
		t.Fatalf("secret-svc leaked: %+v", r4)
	}

	// Verify ungrantedRepo NEVER entered Leg 4 (CODEOWNERS hydration) or Leg 5 (service-catalog repo IDs).
	if slices.Contains(catalog.lastRepoIDs, ungrantedRepo) {
		t.Fatalf("Leg 5 received ungranted repository ID: %v", catalog.lastRepoIDs)
	}
	for _, call := range g.calls {
		if strings.Contains(call.cypher, "DECLARES_CODEOWNER") {
			repoIDs, _ := call.params["repo_ids"].([]string)
			if slices.Contains(repoIDs, ungrantedRepo) {
				t.Fatalf("Leg 4 CODEOWNERS hydration received ungranted repo_id: %v", repoIDs)
			}
		}
	}
	// Verify zero cross-tenant identifiers appear anywhere in the serialized HTTP response.
	if strings.Contains(rec.Body.String(), ungrantedRepo) || strings.Contains(rec.Body.String(), "other/secret") {
		t.Fatalf("response body leaked cross-tenant identifier: %s", rec.Body.String())
	}
}

func TestResolveScopedAuthzNoCrossTenantServiceCatalogOrResourceOracle(t *testing.T) {
	t.Parallel()

	const (
		tenantARepo = "repository:r_tenant_a"
		tenantBRepo = "repository:r_tenant_b"
		tenantBARN  = "arn:aws:ecr:us-east-1:222222222222:repository/shared-svc"
		tenantBUID  = "aws:ecr:repository:222222222222:us-east-1:shared-svc"
	)

	g := &fakeOwnershipGraph{
		anchorRows: []map[string]any{
			{
				"matched_selector": tenantBARN,
				"node_label":       "CloudResource",
				"uid":              tenantBUID,
				"resource_type":    "aws_ecr_repository",
				"name":             "shared-svc",
				"arn":              tenantBARN,
				"account_id":       "222222222222",
				"region":           "us-east-1",
				"owning_repo_id":   tenantBRepo,
			},
			{
				"matched_selector": "shared-svc",
				"node_label":       "CloudResource",
				"uid":              tenantBUID,
				"resource_type":    "aws_ecr_repository",
				"name":             "shared-svc",
				"arn":              tenantBARN,
				"account_id":       "222222222222",
				"region":           "us-east-1",
				"owning_repo_id":   tenantBRepo,
			},
		},
		provRows: []map[string]any{
			{
				"resource_uid":   tenantBUID,
				"resource_label": "CloudResource",
				"tier_rank":      tierOwningRepoID,
				"match_basis":    MatchBasisOwningRepoID,
				"confidence":     ConfidenceExact,
				"repository_id":  tenantBRepo,
				"repo_slug":      "tenant-b/shared-svc",
			},
		},
		hydrateRows: []map[string]any{
			{
				"repository_id": tenantARepo,
				"repo_slug":     "acme/shared-svc",
				"pattern":       "*",
				"source_path":   "CODEOWNERS",
				"order_index":   0,
				"owner_ref":     "@acme/tenant-a",
			},
		},
	}
	catalog := &fakeBatchCatalogStore{
		rows: []querycontract.ServiceCatalogCorrelationRow{
			{
				EntityRef:    "component:default/shared-svc",
				DisplayName:  "shared-svc",
				RepositoryID: tenantARepo,
				OwnerRef:     "@acme/tenant-a",
				Outcome:      "exact",
			},
		},
	}

	h := &Handler{Neo4j: g, Correlations: catalog}
	ctx := scopedAuthContext([]string{tenantARepo})

	// Path 1: Tenant A probes Tenant B's ARN whose name matches Tenant A's service_catalog row.
	// Must fail closed as unresolved/not_found with zero Tenant B metadata or repo attribution.
	rec1 := invokeResolve(t, h, `{"resources":["`+tenantBARN+`"]}`, ctx, false)
	if rec1.Code != http.StatusOK {
		t.Fatalf("path 1 status = %d, want 200: %s", rec1.Code, rec1.Body.String())
	}
	var resp1 ResolveResponse
	if err := json.Unmarshal(rec1.Body.Bytes(), &resp1); err != nil {
		t.Fatalf("path 1 unmarshal: %v", err)
	}
	r1 := resp1.Results[0]
	if r1.Status != StatusUnresolved || r1.Reason != ReasonNotFound || r1.Resource != nil || r1.RepositoryID != "" || r1.RepoSlug != "" {
		t.Fatalf("path 1 leaked cross-tenant existence or attribution: %+v", r1)
	}
	// Note: selector echoes the caller's own input string, so check resource/UID/repo fields specifically.
	if strings.Contains(rec1.Body.String(), tenantBUID) || strings.Contains(rec1.Body.String(), tenantBRepo) || strings.Contains(rec1.Body.String(), tenantARepo) {
		t.Fatalf("path 1 response leaked forbidden identifiers: %s", rec1.Body.String())
	}

	// Path 2: Tenant A queries "shared-svc" (matches Tenant A service_catalog AND Tenant B CloudResource).
	// Must resolve to Tenant A via service_catalog with resource=nil and zero Tenant B identifiers.
	rec2 := invokeResolve(t, h, `{"resources":["shared-svc"]}`, ctx, false)
	if rec2.Code != http.StatusOK {
		t.Fatalf("path 2 status = %d, want 200: %s", rec2.Code, rec2.Body.String())
	}
	var resp2 ResolveResponse
	if err := json.Unmarshal(rec2.Body.Bytes(), &resp2); err != nil {
		t.Fatalf("path 2 unmarshal: %v", err)
	}
	r2 := resp2.Results[0]
	if r2.Status != StatusResolved || r2.MatchBasis != MatchBasisServiceCatalog || r2.RepositoryID != tenantARepo || r2.Resource != nil {
		t.Fatalf("path 2 = %+v, want resolved to tenantARepo via service_catalog with nil resource", r2)
	}
	for _, forbidden := range []string{"222222222222", tenantBUID, tenantBARN, tenantBRepo} {
		if strings.Contains(rec2.Body.String(), forbidden) {
			t.Fatalf("path 2 leaked cross-tenant string %q: %s", forbidden, rec2.Body.String())
		}
	}
}
