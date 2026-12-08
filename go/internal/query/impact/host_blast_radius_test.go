// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/impact/host"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

type hostGraphCall struct {
	cypher string
	params map[string]any
}

type fakeHostGraph struct {
	calls []hostGraphCall
	fn    func(callIdx int, cypher string, params map[string]any) ([]map[string]any, error)
}

func (f *fakeHostGraph) Run(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	idx := len(f.calls)
	cp := make(map[string]any, len(params))
	for k, v := range params {
		cp[k] = v
	}
	f.calls = append(f.calls, hostGraphCall{cypher: cypher, params: cp})
	if f.fn != nil {
		return f.fn(idx, cypher, cp)
	}
	return nil, nil
}

func (f *fakeHostGraph) RunSingle(ctx context.Context, cypher string, params map[string]any) (map[string]any, error) {
	rows, err := f.Run(ctx, cypher, params)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	return rows[0], nil
}

func postHostBlastRadius(t *testing.T, mux http.Handler, body string, ctx context.Context) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, host.RoutePath, bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	if ctx != nil {
		req = req.WithContext(ctx)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func TestHostBlastRadiusDependenciesHaveNoDBAndCapabilityRegistered(t *testing.T) {
	t.Parallel()

	typ := reflect.TypeOf(host.Dependencies{})
	for i := 0; i < typ.NumField(); i++ {
		f := typ.Field(i)
		if strings.EqualFold(f.Name, "DB") || strings.Contains(strings.ToLower(f.Type.String()), "sql.db") || strings.Contains(strings.ToLower(f.Type.String()), "readstore") {
			t.Fatalf("host.Dependencies must remain strictly graph-only, found %s (%s)", f.Name, f.Type)
		}
	}
	sup, ok := querycontract.CapabilitySupportFor(host.Capability)
	if !ok {
		t.Fatalf("capability %q not registered", host.Capability)
	}
	if sup.LocalLightweightMax != nil || sup.RequiredProfile != querycontract.ProfileLocalAuthoritative {
		t.Fatalf("unexpected capability support: %+v", sup)
	}
}

func TestHostBlastRadiusValidationAndUnsupportedProfile(t *testing.T) {
	t.Parallel()

	h501 := &Handler{Profile: querycontract.ProfileLocalLightweight}
	mux501 := http.NewServeMux()
	h501.Mount(mux501)
	if rec := postHostBlastRadius(t, mux501, `{"uid":"u1"}`, nil); rec.Code != http.StatusNotImplemented {
		t.Fatalf("lightweight status = %d, want 501", rec.Code)
	}

	h := &Handler{Neo4j: &fakeHostGraph{}, Profile: querycontract.ProfileLocalAuthoritative}
	mux := http.NewServeMux()
	h.Mount(mux)

	badBodies := []string{
		`{}`,
		`{"limit":10}`,
		`{"uid":"u1","unknown_field":"nope"}`,
		`{"uid":"u1"}{"extra":1}`,
		`{"uid":"u1","limit":0}`,
		`{"uid":"u1","limit":51}`,
		`{"uid":"u1","limit":-1}`,
	}
	for _, body := range badBodies {
		if rec := postHostBlastRadius(t, mux, body, nil); rec.Code != http.StatusBadRequest {
			t.Errorf("POST %s status = %d, want 400; resp=%s", body, rec.Code, rec.Body.String())
		}
	}
}

func TestHostBlastRadiusEmptyGrantAndDeniedIsolation(t *testing.T) {
	t.Parallel()

	graph := &fakeHostGraph{
		fn: func(_ int, cypher string, params map[string]any) ([]map[string]any, error) {
			if strings.Contains(cypher, "imds_v2_required") {
				return []map[string]any{{
					"uid":        "host-b",
					"scope_id":   "scope-b",
					"name":       "shared-host",
					"labels":     []any{"CloudResource"},
					"account_id": "222222222222",
				}}, nil
			}
			if strings.Contains(cypher, "n.uid IN $uids") {
				return nil, nil
			}
			return nil, fmt.Errorf("unexpected section query executed: %s", cypher)
		},
	}
	h := &Handler{Neo4j: graph, Profile: querycontract.ProfileLocalAuthoritative}
	mux := http.NewServeMux()
	h.Mount(mux)

	// Empty grant -> 0 graph calls + TruthBasisNoBackendRead
	emptyCtx := auth.ContextWithAuthContext(context.Background(), auth.AuthContext{Mode: auth.AuthModeScoped})
	recEmpty := postHostBlastRadius(t, mux, `{"hostname":"shared-host"}`, emptyCtx)
	if recEmpty.Code != http.StatusOK {
		t.Fatalf("empty grant status = %d, want 200; body=%s", recEmpty.Code, recEmpty.Body.String())
	}
	if len(graph.calls) != 0 {
		t.Fatalf("empty grant issued %d graph calls, want 0", len(graph.calls))
	}
	var envEmpty struct {
		Data  host.Response                `json:"data"`
		Truth *querycontract.TruthEnvelope `json:"truth"`
	}
	if err := json.Unmarshal(recEmpty.Body.Bytes(), &envEmpty); err != nil {
		t.Fatalf("unmarshal empty grant: %v", err)
	}
	if envEmpty.Data.Found || !envEmpty.Data.Scoped || len(envEmpty.Data.WithheldSections) == 0 {
		t.Fatalf("unexpected empty grant data: %+v", envEmpty.Data)
	}
	if envEmpty.Truth == nil || envEmpty.Truth.Basis != querycontract.TruthBasisNoBackendRead || envEmpty.Truth.Reason != querycontract.ReasonEmptyGrantNoBackendRead {
		t.Fatalf("unexpected empty grant truth: %+v", envEmpty.Truth)
	}

	// Foreign tenant -> 0 section traversals, identical found:false
	graph.calls = nil
	tenantACtx := auth.ContextWithAuthContext(context.Background(), auth.AuthContext{
		Mode:                 auth.AuthModeScoped,
		AllowedScopeIDs:      []string{"scope-a"},
		AllowedRepositoryIDs: []string{"repo-a"},
	})
	recDenied := postHostBlastRadius(t, mux, `{"hostname":"shared-host"}`, tenantACtx)
	if recDenied.Code != http.StatusOK {
		t.Fatalf("denied status = %d, want 200; body=%s", recDenied.Code, recDenied.Body.String())
	}
	var envDenied struct {
		Data host.Response `json:"data"`
	}
	if err := json.Unmarshal(recDenied.Body.Bytes(), &envDenied); err != nil {
		t.Fatalf("unmarshal denied: %v", err)
	}
	if envDenied.Data.Found || !envDenied.Data.Scoped {
		t.Fatalf("denied host should return found:false scoped:true, got %+v", envDenied.Data)
	}
	for _, c := range graph.calls {
		if strings.Contains(c.cypher, "EXPOSED_VIA") || strings.Contains(c.cypher, "USES_PROFILE") || strings.Contains(c.cypher, "CAN_REACH_LATERALLY") {
			t.Fatalf("section query leaked after denial: %s", c.cypher)
		}
	}
}

func TestHostBlastRadiusToxicSafeMissingDomainsAndIsolation(t *testing.T) {
	t.Parallel()

	graph := &fakeHostGraph{
		fn: func(_ int, cypher string, params map[string]any) ([]map[string]any, error) {
			switch {
			case strings.Contains(cypher, "imds_v2_required"):
				if params["uid"] == "host-safe" {
					return []map[string]any{{
						"uid": "host-safe", "arn": "arn:aws:ec2:us-east-1:111:instance/i-safe",
						"resource_id": "i-safe", "name": "safe-box", "resource_type": "aws_ec2_instance",
						"imds_v2_required": true, "imds_http_endpoint": "enabled", "imds_http_put_hop_limit": int64(1),
						"indirect_exposure_waf_posture": "enforced",
						"scope_id":                      "scope-a",
					}}, nil
				}
				return []map[string]any{{
					"uid": "host-toxic", "arn": "arn:aws:ec2:us-east-1:111:instance/i-toxic",
					"resource_id": "i-toxic", "name": "edge-toxic", "resource_type": "aws_ec2_instance",
					"account_id": "111", "region": "us-east-1", "environment": "prod",
					"public_ip_associated": true, "indirectly_exposed": true, "indirect_exposure_state": "exposed",
					"indirect_exposure_waf_posture": "none", "indirect_exposure_origin_bypass_risk": "high",
					"imds_v2_required": false, "imds_http_endpoint": "enabled", "imds_http_put_hop_limit": int64(2),
					"instance_profile_arn": "arn:aws:iam::111:instance-profile/edge",
					"scope_id":             "scope-a",
				}}, nil
			case params["uid"] == "host-safe" || params["instance_id"] == "i-safe":
				return nil, nil
			case strings.Contains(cypher, "EXPOSED_VIA"):
				return []map[string]any{{
					"uid": "alb-1", "name": "public-alb", "resource_type": "aws_elbv2_load_balancer",
					"exposure_mode": "alb_forward", "waf_posture": "none", "origin_bypass_risk": "high",
					"via_uids": []any{"alb-1"}, "hop_count": int64(1), "port": int64(443), "protocol": "HTTPS",
					"resolution_mode": "arn_exact", "source_fact_ids": []any{"f-exp-1"},
				}}, nil
			case strings.Contains(cypher, "SSMHostPlatform"):
				return []map[string]any{{
					"platform_type": "Linux", "platform_name": "Amazon Linux", "platform_version": "2",
					"source_fact_id": "f-ssm-plat", "account_id": "111", "region": "us-east-1",
				}}, nil
			case strings.Contains(cypher, "SSMHostApplication"):
				return []map[string]any{{
					"name": "python", "version": "3.8.18", "release": "1", "architecture": "x86_64",
					"source_fact_id": "f-ssm-app", "account_id": "111", "region": "us-east-1",
				}}, nil
			case strings.Contains(cypher, "INVOLVES_RESOURCE"):
				return []map[string]any{{
					"uid": "tcf:toxic-1", "rule_id": "internet_exposed_imds_v1_admin", "title": "Internet host with IMDSv1 & admin",
					"severity": "critical", "risk_score": int64(95), "factor_count": int64(3),
					"omitted_collectors": []any{"wafv2_or_cloudflare"}, "scope_id": "scope-a",
				}}, nil
			case strings.Contains(cypher, "USES_PROFILE"):
				return []map[string]any{{
					"profile_uid": "prof-1", "profile_arn": "arn:prof", "profile_name": "edge",
					"role_uid": "role-1", "role_arn": "arn:role", "role_name": "edge-role", "role_type": "aws_iam_role",
				}}, nil
			case strings.Contains(cypher, "CAN_ASSUME"):
				return []map[string]any{{"uid": "role-admin", "arn": "arn:admin", "name": "admin", "resource_type": "aws_iam_role"}}, nil
			case strings.Contains(cypher, "CAN_ESCALATE_TO"):
				return []map[string]any{{"uid": "role-admin", "arn": "arn:admin", "name": "admin", "resource_type": "aws_iam_role", "primitives": []any{"iam:PassRole"}, "primitive_count": int64(1)}}, nil
			case strings.Contains(cypher, "CAN_PERFORM_BROAD"):
				return []map[string]any{{"role_uid": "role-1", "wildcard_tier": "admin_star", "scope_kind": "service", "service": "s3", "actions": []any{"s3:*"}, "conditioned": false, "resource_pattern": "*"}}, nil
			case strings.Contains(cypher, "CAN_PERFORM]->"):
				return []map[string]any{{"role_uid": "role-1", "target_uid": "s3-1", "target_name": "prod-secrets", "target_type": "aws_s3_bucket", "actions": []any{"s3:GetObject"}, "action_count": int64(1)}}, nil
			case strings.Contains(cypher, "CAN_REACH_LATERALLY"):
				return []map[string]any{
					{"peer_uid": "db-owned", "peer_name": "orders-db", "peer_type": "aws_rds_db_instance", "peer_scope_id": "scope-a", "peer_labels": []any{"CloudResource"}, "protocols": []any{"tcp"}, "port_ranges": []any{"5432"}, "reachability_scope": "same_vpc", "confidence_tier": "exact", "target_auth_posture": "password"},
					{"peer_uid": "db-foreign", "peer_name": "other-db", "peer_type": "aws_rds_db_instance", "peer_scope_id": "scope-b", "peer_labels": []any{"CloudResource"}, "protocols": []any{"tcp"}, "port_ranges": []any{"5432"}},
				}, nil
			case strings.Contains(cypher, "CloudResourceOwnerCypher") || strings.Contains(cypher, "n.uid IN $uids"):
				return []map[string]any{{"uid": "host-toxic", "repo_id": "repo-a"}}, nil
			case strings.Contains(cypher, "ALLOWS_EGRESS"):
				return []map[string]any{{"eni_uid": "eni-1", "sg_uid": "sg-1", "sg_name": "edge-sg", "rule_uid": "sgr-1", "protocol": "-1", "cidr": "0.0.0.0/0"}}, nil
			case strings.Contains(cypher, "WorkloadInstance)-[:USES]->"):
				return []map[string]any{
					{"instance_id": "wi-a", "instance_uid": "wi-a", "workload_id": "w-a", "workload_name": "orders", "repo_id": "repo-a", "def_repo_id": "repo-a", "def_repo_name": "orders", "environment": "prod"},
					{"instance_id": "wi-b", "instance_uid": "wi-b", "workload_id": "w-b", "workload_name": "foreign", "repo_id": "repo-b", "def_repo_id": "repo-b", "def_repo_name": "foreign", "environment": "prod"},
				}, nil
			case strings.Contains(cypher, "APPLIED_AS"):
				return []map[string]any{{"tsr_uid": "tsr-a", "address": "aws_instance.edge", "resource_type": "aws_instance", "tsr_scope_id": "scope-a", "tsr_labels": []any{"TerraformStateResource"}}}, nil
			case strings.Contains(cypher, "MATCHES_STATE"):
				return []map[string]any{{"tsr_uid": "tsr-a", "tr_id": "tr-1", "repo_id": "repo-a", "repo_name": "orders-iac", "file_path": "ec2.tf"}}, nil
			case strings.Contains(cypher, "TAG_CORRELATED_WITH"):
				return []map[string]any{{
					"tsr_uid": "tsr-tag-1", "address": "aws_instance.candidate", "tsr_scope_id": "scope-a", "tsr_labels": []any{"TerraformStateResource"},
					"provenance_tier": "tag_candidate", "confidence": 0.65, "matched_tag_keys": []any{"service", "env"}, "normalized_tag_signature": "env=prod|service=edge",
				}}, nil
			case strings.Contains(cypher, "AFFECTED_BY"):
				return []map[string]any{{"repo_id": "repo-a", "advisory_group_id": "ag-1", "cve_ids": []any{"CVE-2026-0001"}, "ecosystem": "pypi"}}, nil
			case strings.Contains(cypher, "DECLARES_RUNTIME"):
				return []map[string]any{{"repo_id": "repo-a", "runtime": "python", "raw_spec": "3.8", "spec_kind": "exact"}}, nil
			case strings.Contains(cypher, "LOGS_TO"):
				srcs, _ := params["source_uids"].([]string)
				if slices.Contains(srcs, "host-safe") {
					return nil, nil
				}
				return []map[string]any{{"source_uid": "alb-1", "log_source_type": "alb_access_logs", "target_service_type": "aws_s3_bucket", "target_uid": "s3-logs", "target_arn": "arn:aws:s3:::logs", "target_name": "logs", "resolution_mode": "arn_exact"}}, nil
			default:
				return nil, nil
			}
		},
	}

	h := &Handler{Neo4j: graph, Profile: querycontract.ProfileLocalAuthoritative}
	mux := http.NewServeMux()
	h.Mount(mux)

	// 1) Toxic host under scoped caller owning scope-a / repo-a
	ctxA := auth.ContextWithAuthContext(context.Background(), auth.AuthContext{
		Mode:                 auth.AuthModeScoped,
		AllowedScopeIDs:      []string{"scope-a"},
		AllowedRepositoryIDs: []string{"repo-a"},
	})
	rec := postHostBlastRadius(t, mux, `{"uid":"host-toxic"}`, ctxA)
	if rec.Code != http.StatusOK {
		t.Fatalf("toxic status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if rec.Body.Len() >= host.MaxResponseBytes {
		t.Fatalf("payload bytes = %d, want < %d", rec.Body.Len(), host.MaxResponseBytes)
	}
	var env struct {
		Data  host.Response                `json:"data"`
		Truth *querycontract.TruthEnvelope `json:"truth"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal toxic response: %v", err)
	}
	d := env.Data
	if !d.Found || !d.Scoped || len(d.WithheldSections) == 0 {
		t.Fatalf("unexpected header metadata: found=%v scoped=%v withheld=%v", d.Found, d.Scoped, d.WithheldSections)
	}
	if d.IngressEdge.Status != "observed" || len(d.IngressEdge.EntryPoints) != 1 {
		t.Fatalf("ingress_edge unexpected: %+v", d.IngressEdge)
	}
	if d.HostPostureAndCVEs.Status != "observed" || len(d.HostPostureAndCVEs.EOLFindings) == 0 || len(d.HostPostureAndCVEs.ToxicCombinations) != 1 || len(d.HostPostureAndCVEs.Advisories) != 1 {
		t.Fatalf("host_posture_and_cves unexpected: %+v", d.HostPostureAndCVEs)
	}
	if d.IAMBlastRadius.Status != "observed" || len(d.IAMBlastRadius.EscalationTargets) != 1 || len(d.IAMBlastRadius.BroadWildcardGrants) != 1 {
		t.Fatalf("iam_blast_radius unexpected: %+v", d.IAMBlastRadius)
	}
	if d.VPCLateralReachability.Status != "observed" || len(d.VPCLateralReachability.LateralPeers) != 1 || d.VPCLateralReachability.LateralPeers[0].Peer.UID != "db-owned" {
		t.Fatalf("vpc_lateral_reachability failed scoped peer filtering: %+v", d.VPCLateralReachability)
	}
	if d.CodeAndIaCOwnership.Status != "observed" || len(d.CodeAndIaCOwnership.Authoritative.Workloads) != 1 || len(d.CodeAndIaCOwnership.HeuristicTagCandidates) != 1 {
		t.Fatalf("code_and_iac_ownership unexpected: %+v", d.CodeAndIaCOwnership)
	}
	if d.ForensicLogLocations.Status != "observed" || len(d.ForensicLogLocations.Sinks) != 1 {
		t.Fatalf("forensic_log_locations unexpected: %+v", d.ForensicLogLocations)
	}
	if len(env.Truth.Omissions) != 0 {
		t.Fatalf("expected 0 truth.omissions when all 6 sections observed, got %+v", env.Truth.Omissions)
	}

	// 2) Safe host -> missing sections report NOT_OBSERVED and emit truth.omissions
	recSafe := postHostBlastRadius(t, mux, `{"uid":"host-safe"}`, nil)
	if recSafe.Code != http.StatusOK {
		t.Fatalf("safe status = %d, want 200; body=%s", recSafe.Code, recSafe.Body.String())
	}
	var envSafe struct {
		Data  host.Response                `json:"data"`
		Truth *querycontract.TruthEnvelope `json:"truth"`
	}
	if err := json.Unmarshal(recSafe.Body.Bytes(), &envSafe); err != nil {
		t.Fatalf("unmarshal safe: %v", err)
	}
	if len(envSafe.Data.HostPostureAndCVEs.ToxicCombinations) != 0 || envSafe.Data.IAMBlastRadius.Status != "NOT_OBSERVED" {
		t.Fatalf("unexpected safe host posture/iam: %+v / %+v", envSafe.Data.HostPostureAndCVEs, envSafe.Data.IAMBlastRadius)
	}
	if len(envSafe.Truth.Omissions) < 4 {
		t.Fatalf("expected NOT_OBSERVED sections in truth.omissions, got %+v", envSafe.Truth.Omissions)
	}
}

func TestInvestigateHostBlastRadiusGraphError(t *testing.T) {
	t.Parallel()

	graph := &fakeHostGraph{
		fn: func(_ int, _ string, _ map[string]any) ([]map[string]any, error) {
			return nil, errors.New("neo4j timeout: context deadline exceeded")
		},
	}
	h := &Handler{Neo4j: graph, Profile: querycontract.ProfileLocalAuthoritative}
	mux := http.NewServeMux()
	h.Mount(mux)

	rec := postHostBlastRadius(t, mux, `{"uid":"u1"}`, nil)
	if rec.Code != http.StatusGatewayTimeout && rec.Code != http.StatusServiceUnavailable && rec.Code != http.StatusInternalServerError {
		t.Fatalf("unexpected graph error status = %d; body=%s", rec.Code, rec.Body.String())
	}
}
