// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package host

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

type recordedHostQuery struct {
	cypher string
	params map[string]any
}

type stubHostGraph struct {
	calls []recordedHostQuery
	fn    func(cypher string, params map[string]any) ([]map[string]any, error)
}

func (s *stubHostGraph) Run(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	cp := make(map[string]any, len(params))
	for k, v := range params {
		cp[k] = v
	}
	s.calls = append(s.calls, recordedHostQuery{cypher: cypher, params: cp})
	if s.fn != nil {
		return s.fn(cypher, params)
	}
	return nil, nil
}

func (s *stubHostGraph) RunSingle(ctx context.Context, cypher string, params map[string]any) (map[string]any, error) {
	rows, err := s.Run(ctx, cypher, params)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	return rows[0], nil
}

func invokeServe(t *testing.T, graph *stubHostGraph, body string, ctx context.Context) (int, Response, *querycontract.TruthEnvelope) {
	t.Helper()
	if ctx == nil {
		ctx = context.Background()
	}
	req := httptest.NewRequest(http.MethodPost, RoutePath, strings.NewReader(body)).WithContext(ctx)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	Serve(rec, req, Dependencies{
		Neo4j:   graph,
		Profile: querycontract.ProfileLocalAuthoritative,
	})
	var env struct {
		Data  Response                     `json:"data"`
		Truth *querycontract.TruthEnvelope `json:"truth"`
	}
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("unmarshal response: %v; body=%s", err, rec.Body.String())
		}
	}
	return rec.Code, env.Data, env.Truth
}

func TestActiveSecurityFindingsSectionIncludesHostAndIAMRoleFindings(t *testing.T) {
	t.Parallel()

	hostUID := "aws:111122223333:us-east-1:aws_ec2_instance:i-001"
	roleUID := "aws:111122223333:aws-global:aws_iam_role:app-role"
	profileUID := "aws:111122223333:aws-global:aws_iam_instance_profile:app-prof"

	graph := &stubHostGraph{
		fn: func(cypher string, params map[string]any) ([]map[string]any, error) {
			switch {
			case strings.Contains(cypher, "imds_v2_required"):
				return []map[string]any{{
					"uid": hostUID, "resource_id": "i-001", "arn": "arn:aws:ec2:us-east-1:111122223333:instance/i-001",
					"resource_type": "aws_ec2_instance", "account_id": "111122223333", "region": "us-east-1",
				}}, nil
			case strings.Contains(cypher, "USES_PROFILE"):
				return []map[string]any{{
					"profile_uid": profileUID, "profile_arn": "arn:aws:iam::111122223333:instance-profile/app-prof",
					"role_uid": roleUID, "role_arn": "arn:aws:iam::111122223333:role/app-role", "role_name": "app-role",
				}}, nil
			case strings.Contains(cypher, "<-[:AFFECTS]-(f:CloudSecurityFinding)"):
				targets, _ := params["target_uids"].([]string)
				if !slices.Contains(targets, hostUID) || !slices.Contains(targets, roleUID) || !slices.Contains(targets, profileUID) {
					t.Fatalf("expected target_uids to contain host, instance profile, and IAM role UIDs; got %v", targets)
				}
				return []map[string]any{
					{
						"uid":                   "cloud_security_finding:f-iam",
						"source_service":        "guardduty",
						"source_services":       []any{"guardduty"},
						"finding_id":            "gd-iam-1",
						"finding_type":          "UnauthorizedAccess:IAMUser/InstanceCredentialExfiltration.OutsideAWS",
						"severity_label":        "CRITICAL",
						"severity_rank":         int64(5),
						"record_state":          "ACTIVE",
						"category":              "threat",
						"title":                 "Instance credentials used from external IP",
						"severity_score":        float64(8.9),
						"last_seen_at":          "2026-12-08T12:00:00Z",
						"scope_id":              "scope-sec-a",
						"scope_ids":             []any{"scope-sec-a"},
						"matched_resource_uid":  roleUID,
						"matched_resource_arn":  "arn:aws:iam::111122223333:role/app-role",
						"matched_resource_type": "aws_iam_role",
					},
					{
						"uid":                   "cloud_security_finding:f-host",
						"source_service":        "inspector2",
						"source_services":       []any{"inspector2"},
						"finding_id":            "insp-1",
						"finding_type":          "PackageVulnerability",
						"severity_label":        "HIGH",
						"severity_rank":         int64(4),
						"record_state":          "ACTIVE",
						"category":              "vulnerability",
						"title":                 "OpenSSL CVE on instance",
						"last_seen_at":          "2026-12-08T11:00:00Z",
						"scope_id":              "scope-sec-a",
						"scope_ids":             []any{"scope-sec-a"},
						"matched_resource_uid":  hostUID,
						"matched_resource_arn":  "arn:aws:ec2:us-east-1:111122223333:instance/i-001",
						"matched_resource_type": "aws_ec2_instance",
					},
				}, nil
			default:
				return nil, nil
			}
		},
	}

	code, resp, truth := invokeServe(t, graph, `{"uid":"`+hostUID+`"}`, nil)
	if code != http.StatusOK {
		t.Fatalf("status = %d, want 200", code)
	}
	if resp.ActiveSecurityFindings.Status != statusObserved {
		t.Fatalf("active_security_findings.status = %q, want %q", resp.ActiveSecurityFindings.Status, statusObserved)
	}
	if len(resp.ActiveSecurityFindings.Findings) != 2 {
		t.Fatalf("findings len = %d, want 2: %+v", len(resp.ActiveSecurityFindings.Findings), resp.ActiveSecurityFindings.Findings)
	}
	if resp.ActiveSecurityFindings.Findings[0].UID != "cloud_security_finding:f-iam" ||
		resp.ActiveSecurityFindings.Findings[0].MatchedResourceUID != roleUID {
		t.Fatalf("expected CRITICAL IAM finding first, got %+v", resp.ActiveSecurityFindings.Findings[0])
	}
	for _, om := range truth.Omissions {
		if om.Section == "active_security_findings" {
			t.Fatalf("unexpected omission for observed active_security_findings: %+v", om)
		}
	}
}

func TestActiveSecurityFindingsCollectorPresenceVsNotObservedAndScopedWithheld(t *testing.T) {
	t.Parallel()

	hostUID := "aws:111122223333:us-east-1:aws_ec2_instance:i-002"

	t.Run("collector present with zero active host findings marks observed without omission", func(t *testing.T) {
		t.Parallel()
		graph := &stubHostGraph{
			fn: func(cypher string, _ map[string]any) ([]map[string]any, error) {
				switch {
				case strings.Contains(cypher, "imds_v2_required"):
					return []map[string]any{{
						"uid": hostUID, "resource_id": "i-002", "resource_type": "aws_ec2_instance", "account_id": "111122223333",
					}}, nil
				case strings.Contains(cypher, "MATCH (f:CloudSecurityFinding") && strings.Contains(cypher, "LIMIT 1"):
					return []map[string]any{{"uid": "cloud_security_finding:other-host"}}, nil
				default:
					return nil, nil
				}
			},
		}
		code, resp, truth := invokeServe(t, graph, `{"uid":"`+hostUID+`"}`, nil)
		if code != http.StatusOK {
			t.Fatalf("status = %d, want 200", code)
		}
		if resp.ActiveSecurityFindings.Status != statusObserved || len(resp.ActiveSecurityFindings.Findings) != 0 {
			t.Fatalf("got %+v, want status=%q with 0 findings", resp.ActiveSecurityFindings, statusObserved)
		}
		for _, om := range truth.Omissions {
			if om.Section == "active_security_findings" {
				t.Fatalf("unexpected active_security_findings omission when collector presence observed: %+v", om)
			}
		}
	})

	t.Run("absent collector emits NOT_OBSERVED omission", func(t *testing.T) {
		t.Parallel()
		graph := &stubHostGraph{
			fn: func(cypher string, _ map[string]any) ([]map[string]any, error) {
				if strings.Contains(cypher, "imds_v2_required") {
					return []map[string]any{{
						"uid": hostUID, "resource_id": "i-002", "resource_type": "aws_ec2_instance", "account_id": "111122223333",
					}}, nil
				}
				return nil, nil
			},
		}
		code, resp, truth := invokeServe(t, graph, `{"uid":"`+hostUID+`"}`, nil)
		if code != http.StatusOK {
			t.Fatalf("status = %d, want 200", code)
		}
		if resp.ActiveSecurityFindings.Status != statusNotObserved {
			t.Fatalf("status = %q, want %q", resp.ActiveSecurityFindings.Status, statusNotObserved)
		}
		foundOm := false
		for _, om := range truth.Omissions {
			if om.Section == "active_security_findings" {
				foundOm = true
				break
			}
		}
		if !foundOm {
			t.Fatalf("expected active_security_findings truth omission, got %+v", truth.Omissions)
		}
	})

	t.Run("scoped caller filters ungranted findings and discloses withheld section", func(t *testing.T) {
		t.Parallel()
		graph := &stubHostGraph{
			fn: func(cypher string, _ map[string]any) ([]map[string]any, error) {
				switch {
				case strings.Contains(cypher, "imds_v2_required"):
					return []map[string]any{{
						"uid": hostUID, "resource_id": "i-002", "resource_type": "aws_ec2_instance", "account_id": "111122223333",
					}}, nil
				case strings.Contains(cypher, "n.uid IN $uids"):
					return []map[string]any{{"uid": hostUID, "repo_id": "repo-a"}}, nil
				case strings.Contains(cypher, "<-[:AFFECTS]-(f:CloudSecurityFinding)"):
					return []map[string]any{
						{
							"uid":            "cloud_security_finding:granted",
							"source_service": "guardduty",
							"finding_id":     "gd-ok",
							"severity_label": "HIGH",
							"severity_rank":  int64(4),
							"record_state":   "ACTIVE",
							"scope_id":       "scope-a",
							"scope_ids":      []any{"scope-a"},
						},
						{
							"uid":            "cloud_security_finding:foreign",
							"source_service": "securityhub",
							"finding_id":     "sh-foreign",
							"severity_label": "CRITICAL",
							"severity_rank":  int64(5),
							"record_state":   "ACTIVE",
							"scope_id":       "scope-foreign",
							"scope_ids":      []any{"scope-foreign"},
						},
					}, nil
				default:
					return nil, nil
				}
			},
		}
		scopedCtx := auth.ContextWithAuthContext(context.Background(), auth.AuthContext{
			Mode:                 auth.AuthModeScoped,
			AllowedScopeIDs:      []string{"scope-a"},
			AllowedRepositoryIDs: []string{"repo-a"},
		})
		code, resp, _ := invokeServe(t, graph, `{"uid":"`+hostUID+`"}`, scopedCtx)
		if code != http.StatusOK {
			t.Fatalf("status = %d, want 200", code)
		}
		if len(resp.ActiveSecurityFindings.Findings) != 1 || resp.ActiveSecurityFindings.Findings[0].UID != "cloud_security_finding:granted" {
			t.Fatalf("expected only granted finding, got %+v", resp.ActiveSecurityFindings.Findings)
		}
		if !slices.Contains(resp.WithheldSections, withheldActiveSecurityFindings) {
			t.Fatalf("expected %q in withheld_sections, got %v", withheldActiveSecurityFindings, resp.WithheldSections)
		}
	})
}

func TestActiveSecurityFindingsBudgetTrimming(t *testing.T) {
	t.Parallel()

	findings := make([]HostSecurityFinding, 400)
	for i := range findings {
		findings[i] = HostSecurityFinding{
			UID:           "cloud_security_finding:" + strings.Repeat("x", 400),
			SourceService: "guardduty",
			FindingID:     "gd-budget",
			FindingType:   "UnauthorizedAccess:EC2/TorIPCaller",
			SeverityLabel: "HIGH",
			SeverityRank:  4,
			RecordState:   "ACTIVE",
			Title:         strings.Repeat("y", 400),
		}
	}
	resp := emptyNotObservedResponse(QueryEcho{UID: "host-1", Limit: DefaultLimit}, false)
	resp.Found = true
	resp.ActiveSecurityFindings = ActiveSecurityFindingsSection{
		Status:   statusObserved,
		Findings: findings,
	}
	truth := querycontract.BuildTruthEnvelope(
		querycontract.ProfileLocalAuthoritative,
		Capability,
		querycontract.TruthBasisAuthoritativeGraph,
		"budget test",
	)
	trimmed, updatedTruth := enforceResponseBudget(resp, truth)
	if !updatedTruth.Truncated {
		t.Fatal("expected truth.Truncated = true when active_security_findings exceeds budget")
	}
	if size := estimatedEnvelopeSize(trimmed, updatedTruth); size >= MaxResponseBytes {
		t.Fatalf("trimmed envelope size = %d >= %d", size, MaxResponseBytes)
	}
}

func TestActiveSecurityFindingsDeterministicOrderUnscopedMultiResourceTruncationAndWithheldOmissions(t *testing.T) {
	t.Parallel()

	for name, cypher := range map[string]string{
		"byUIDs": hostActiveSecurityFindingsByUIDsCypher,
		"byARNs": hostActiveSecurityFindingsByARNsCypher,
	} {
		if !strings.Contains(cypher, "ORDER BY coalesce(f.severity_rank, 0) DESC, coalesce(f.last_seen_at, '') DESC, f.uid ASC, r.uid ASC\nLIMIT $limit") {
			t.Fatalf("%s missing deterministic ORDER BY before LIMIT $limit:\n%s", name, cypher)
		}
	}
	if !strings.Contains(securityFindingScopedPresenceCypher, "f.scope_id IN $allowed_scope_ids") ||
		!strings.Contains(securityFindingScopedPresenceCypher, "any(sid IN coalesce(f.scope_ids, []) WHERE sid IN $allowed_scope_ids)") {
		t.Fatalf("securityFindingScopedPresenceCypher must check both scope_id and scope_ids:\n%s", securityFindingScopedPresenceCypher)
	}

	hostUID := "aws:111122223333:us-east-1:aws_ec2_instance:i-trunc"
	roleUID := "aws:111122223333:global:aws_iam_role:role-trunc"

	// Unscoped request with limit=2 (fetchLimit=3): Cypher returns 3 rows where f1 duplicates across host + role,
	// collapsing byUID down to 2 (== limit), yet truncated MUST stay true because Neo4j hit LIMIT 3!
	graphTrunc := &stubHostGraph{
		fn: func(cypher string, _ map[string]any) ([]map[string]any, error) {
			switch {
			case strings.Contains(cypher, "imds_v2_required"):
				return []map[string]any{{
					"uid": hostUID, "resource_id": "i-trunc", "resource_type": "aws_ec2_instance", "account_id": "111122223333",
				}}, nil
			case strings.Contains(cypher, "MATCH (f:CloudSecurityFinding)-[rel:AFFECTS]") || strings.Contains(cypher, "<-[:AFFECTS]-(f:CloudSecurityFinding)"):
				return []map[string]any{
					{
						"uid": "cloud_security_finding:f1", "source_service": "guardduty", "severity_label": "CRITICAL",
						"severity_rank": int64(5), "record_state": "ACTIVE", "matched_resource_uid": hostUID,
					},
					{
						"uid": "cloud_security_finding:f1", "source_service": "guardduty", "severity_label": "CRITICAL",
						"severity_rank": int64(5), "record_state": "ACTIVE", "matched_resource_uid": roleUID,
					},
					{
						"uid": "cloud_security_finding:f2", "source_service": "securityhub", "severity_label": "HIGH",
						"severity_rank": int64(4), "record_state": "ACTIVE", "matched_resource_uid": hostUID,
					},
				}, nil
			default:
				return nil, nil
			}
		},
	}
	code, respTrunc, truthTrunc := invokeServe(t, graphTrunc, `{"uid":"`+hostUID+`","limit":2}`, nil)
	if code != http.StatusOK {
		t.Fatalf("status = %d, want 200", code)
	}
	if len(respTrunc.ActiveSecurityFindings.Findings) != 2 {
		t.Fatalf("findings len = %d, want 2 after UID dedup", len(respTrunc.ActiveSecurityFindings.Findings))
	}
	if !truthTrunc.Truncated {
		t.Fatalf("truth.Truncated = false, want true when unscoped raw row count >= fetchLimit (%d) despite UID dedup collapsing to <= limit", 3)
	}

	// Scoped caller sees ONLY ungranted findings on the host -> section is WITHHELD, NOT "NOT_OBSERVED"!
	graphWithheld := &stubHostGraph{
		fn: func(cypher string, _ map[string]any) ([]map[string]any, error) {
			switch {
			case strings.Contains(cypher, "imds_v2_required"):
				return []map[string]any{{
					"uid": hostUID, "resource_id": "i-trunc", "resource_type": "aws_ec2_instance", "account_id": "111122223333",
				}}, nil
			case strings.Contains(cypher, "n.uid IN $uids"):
				return []map[string]any{{"uid": hostUID, "repo_id": "repo-a"}}, nil
			case strings.Contains(cypher, "<-[:AFFECTS]-(f:CloudSecurityFinding)"):
				return []map[string]any{{
					"uid": "cloud_security_finding:other", "source_service": "guardduty",
					"severity_label": "HIGH", "severity_rank": int64(4), "record_state": "ACTIVE",
					"scope_id": "scope-foreign", "scope_ids": []any{"scope-foreign"},
				}}, nil
			default:
				return nil, nil
			}
		},
	}
	scopedCtx := auth.ContextWithAuthContext(context.Background(), auth.AuthContext{
		Mode:                 auth.AuthModeScoped,
		AllowedScopeIDs:      []string{"scope-a"},
		AllowedRepositoryIDs: []string{"repo-a"},
	})
	code, respWithheld, truthWithheld := invokeServe(t, graphWithheld, `{"uid":"`+hostUID+`"}`, scopedCtx)
	if code != http.StatusOK {
		t.Fatalf("withheld status = %d, want 200", code)
	}
	if !slices.Contains(respWithheld.WithheldSections, withheldActiveSecurityFindings) {
		t.Fatalf("expected %q in withheld_sections, got %v", withheldActiveSecurityFindings, respWithheld.WithheldSections)
	}
	for _, om := range truthWithheld.Omissions {
		if om.Section == "active_security_findings" && strings.HasPrefix(om.Detail, "NOT_OBSERVED") {
			t.Fatalf("withheld section must NOT falsely claim NOT_OBSERVED in truth.omissions: %+v", om)
		}
	}
}
