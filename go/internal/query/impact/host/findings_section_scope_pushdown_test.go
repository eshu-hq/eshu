// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package host

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
)

// TestHostActiveSecurityFindingsPushesScopePredicateIntoCypher proves that
// scoped host blast radius requests push $allowed_scope_ids into Cypher BEFORE
// ORDER BY and LIMIT so a granted finding ranked behind >fetch-cap ungranted
// findings is still returned instead of being crowded out.
func TestHostActiveSecurityFindingsPushesScopePredicateIntoCypher(t *testing.T) {
	t.Parallel()

	const hostUID = "aws:111122223333:us-east-1:aws_ec2_instance:i-scoped-push"
	const grantedScope = "scope-granted"

	// Build 300 ungranted CRITICAL findings ranked ahead of 1 granted HIGH finding.
	allRows := make([]map[string]any, 0, 301)
	for i := range 300 {
		allRows = append(allRows, map[string]any{
			"uid":                  "cloud_security_finding:foreign-" + string(rune('a'+i%26)) + "-" + string(rune('0'+i%10)),
			"source_service":       "guardduty",
			"severity_label":       "CRITICAL",
			"severity_rank":        int64(5),
			"record_state":         "ACTIVE",
			"scope_id":             "scope-foreign",
			"scope_ids":            []any{"scope-foreign"},
			"matched_resource_uid": hostUID,
		})
	}
	grantedRow := map[string]any{
		"uid":                  "cloud_security_finding:granted-1",
		"source_service":       "guardduty",
		"severity_label":       "HIGH",
		"severity_rank":        int64(4),
		"record_state":         "ACTIVE",
		"scope_id":             grantedScope,
		"scope_ids":            []any{grantedScope},
		"matched_resource_uid": hostUID,
	}
	allRows = append(allRows, grantedRow)

	var sawScopedPredicate bool
	graph := &stubHostGraph{
		fn: func(cypher string, params map[string]any) ([]map[string]any, error) {
			switch {
			case strings.Contains(cypher, "imds_v2_required"):
				return []map[string]any{{
					"uid": hostUID, "resource_id": "i-scoped-push", "resource_type": "aws_ec2_instance", "account_id": "111122223333",
				}}, nil
			case strings.Contains(cypher, "n.uid IN $uids"):
				return []map[string]any{{"uid": hostUID, "repo_id": "repo-a"}}, nil
			case strings.Contains(cypher, "<-[:AFFECTS]-(f:CloudSecurityFinding)"):
				// Simulate real Neo4j/NornicDB evaluating WHERE before LIMIT.
				limit, _ := params["limit"].(int)
				if strings.Contains(cypher, "f.scope_id IN $allowed_scope_ids") && !strings.Contains(cypher, "AND NOT") {
					sawScopedPredicate = true
					allowed, _ := params["allowed_scope_ids"].([]string)
					var matched []map[string]any
					for _, row := range allRows {
						if sid, _ := row["scope_id"].(string); slices.Contains(allowed, sid) {
							matched = append(matched, row)
							if limit > 0 && len(matched) >= limit {
								break
							}
						}
					}
					return matched, nil
				}
				if limit > 0 && len(allRows) > limit {
					return allRows[:limit], nil
				}
				return allRows, nil
			default:
				return nil, nil
			}
		},
	}

	scopedCtx := auth.ContextWithAuthContext(context.Background(), auth.AuthContext{
		Mode:                 auth.AuthModeScoped,
		AllowedScopeIDs:      []string{grantedScope},
		AllowedRepositoryIDs: []string{"repo-a"},
	})
	code, resp, _ := invokeServe(t, graph, `{"uid":"`+hostUID+`","limit":10}`, scopedCtx)
	if code != http.StatusOK {
		t.Fatalf("status = %d, want 200", code)
	}
	if !sawScopedPredicate {
		t.Fatal("expected scoped Cypher query to push f.scope_id IN $allowed_scope_ids before ORDER BY/LIMIT")
	}
	if len(resp.ActiveSecurityFindings.Findings) != 1 || resp.ActiveSecurityFindings.Findings[0].UID != "cloud_security_finding:granted-1" {
		t.Fatalf("granted finding behind 300 ungranted findings was lost: %+v", resp.ActiveSecurityFindings.Findings)
	}
}
