// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownership

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func multiAccountAnchor(uid, account, arn string) map[string]any {
	return map[string]any{
		"matched_selector": "lambda-node-user-migration", "node_label": "CloudResource",
		"uid": uid, "resource_type": "aws_lambda_function", "name": "lambda-node-user-migration",
		"arn": arn, "account_id": account, "region": "us-east-1",
	}
}

func multiAccountProv(uid string, tier int, basis, confidence, repo string) map[string]any {
	return map[string]any{
		"resource_uid": uid, "resource_label": "CloudResource", "tier_rank": tier,
		"match_basis": basis, "confidence": confidence,
		"repository_id": repo, "repo_slug": "boatsgroup/" + repo,
	}
}

func resolveOne(t *testing.T, g *fakeOwnershipGraph, grants []string) ResolutionResult {
	t.Helper()
	ctx := scopedAuthContext(grants)
	if grants == nil {
		ctx = nil
	}
	rec := invokeResolve(t, &Handler{Neo4j: g}, `{"resources":["lambda-node-user-migration"]}`, ctx, false)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var resp ResolveResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	return resp.Results[0]
}

func TestResolveSameNameAcrossAccountsSameRepoIsAmbiguousResourceSelector(t *testing.T) {
	t.Parallel()
	g := &fakeOwnershipGraph{
		anchorRows: []map[string]any{
			multiAccountAnchor("cr:prod", "750829603544", "arn:aws:lambda:us-east-1:750829603544:function:lambda-node-user-migration"),
			multiAccountAnchor("cr:qa", "048922418463", "arn:aws:lambda:us-east-1:048922418463:function:lambda-node-user-migration"),
		},
		provRows: []map[string]any{
			multiAccountProv("cr:qa", tierTerraformStateMatch, MatchBasisTerraformStateMatch, ConfidenceExact, "repository:r_tf"),
			multiAccountProv("cr:prod", tierTerraformStateMatch, MatchBasisTerraformStateMatch, ConfidenceExact, "repository:r_tf"),
		},
	}
	r := resolveOne(t, g, nil)
	if r.Status != StatusAmbiguous || r.Reason != ReasonAmbiguousResourceSelector || r.RepositoryID != "" {
		t.Fatalf("result = %+v, want ambiguous_resource_selector", r)
	}
	if len(r.Candidates) != 2 {
		t.Fatalf("candidates = %+v, want 2", r.Candidates)
	}
	for i, wantAcct := range []string{"cr:prod", "cr:qa"} {
		c := r.Candidates[i]
		if c.Resource == nil || c.Resource.UID != wantAcct || c.RepositoryID != "repository:r_tf" {
			t.Fatalf("candidate[%d] = %+v, want uid %s owned by repository:r_tf", i, c, wantAcct)
		}
	}
}

func TestResolveSameNameAcrossAccountsMixedOwnerTiersIsAmbiguousForUnscoped(t *testing.T) {
	t.Parallel()
	g := &fakeOwnershipGraph{
		anchorRows: []map[string]any{
			multiAccountAnchor("cr:qa", "048922418463", "arn:qa"),
			multiAccountAnchor("cr:prod", "750829603544", "arn:prod"),
			multiAccountAnchor("cr:dev", "111111111111", "arn:dev"),
		},
		provRows: []map[string]any{
			multiAccountProv("cr:qa", tierTerraformStateMatch, MatchBasisTerraformStateMatch, ConfidenceExact, "repository:r_a"),
			multiAccountProv("cr:prod", tierDerived, MatchBasisDerivedOwnedBy, ConfidenceDerived, "repository:r_b"),
		},
	}
	r := resolveOne(t, g, nil)
	if r.Status != StatusAmbiguous || r.Reason != ReasonAmbiguousResourceSelector || len(r.Candidates) != 3 {
		t.Fatalf("result = %+v, want ambiguous with 3 candidates", r)
	}
	if r.Candidates[0].Resource.UID != "cr:dev" || r.Candidates[0].RepositoryID != "" {
		t.Fatalf("unowned candidate = %+v", r.Candidates[0])
	}
}

func TestResolveSameNameAcrossAccountsScopedCallerKeepsZeroOracle(t *testing.T) {
	t.Parallel()
	g := &fakeOwnershipGraph{
		anchorRows: []map[string]any{
			multiAccountAnchor("cr:qa", "048922418463", "arn:qa"),
			multiAccountAnchor("cr:prod", "750829603544", "arn:prod"),
		},
		provRows: []map[string]any{
			multiAccountProv("cr:qa", tierTerraformStateMatch, MatchBasisTerraformStateMatch, ConfidenceExact, "repository:r_granted"),
			multiAccountProv("cr:prod", tierTerraformStateMatch, MatchBasisTerraformStateMatch, ConfidenceExact, "repository:r_secret"),
		},
	}
	r := resolveOne(t, g, []string{"repository:r_granted"})
	if r.Status != StatusResolved || r.RepositoryID != "repository:r_granted" || r.Resource == nil || r.Resource.UID != "cr:qa" {
		t.Fatalf("scoped with one visible resource = %+v, want resolved to cr:qa", r)
	}
	b, _ := json.Marshal(r)
	for _, leak := range []string{"cr:prod", "750829603544", "r_secret"} {
		if strings.Contains(string(b), leak) {
			t.Fatalf("scoped result leaked %q: %s", leak, b)
		}
	}

	g.provRows[1] = multiAccountProv("cr:prod", tierTerraformStateMatch, MatchBasisTerraformStateMatch, ConfidenceExact, "repository:r_granted")
	r = resolveOne(t, g, []string{"repository:r_granted"})
	if r.Status != StatusAmbiguous || r.Reason != ReasonAmbiguousResourceSelector || len(r.Candidates) != 2 {
		t.Fatalf("scoped with two visible resources = %+v, want ambiguous", r)
	}
}
