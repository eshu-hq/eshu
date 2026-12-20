// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// sgRulesGraph dispatches canned rows by Cypher content for the rules handler.
type sgRulesGraph struct {
	calls int
	err   error
}

func (g *sgRulesGraph) Run(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
	g.calls++
	if g.err != nil {
		return nil, g.err
	}
	switch {
	case strings.Contains(cypher, "AWS_ec2_security_group_in_vpc"):
		return []map[string]any{{"sg_uid": "sg-uid-1", "vpc_id": "vpc-1", "vpc_uid": "vpc-uid-1"}}, nil
	case strings.Contains(cypher, "count(eni)"):
		return []map[string]any{{"sg_uid": "sg-uid-1", "eni_count": int64(2)}}, nil
	case strings.Contains(cypher, "ALLOWS_INGRESS"):
		return []map[string]any{
			{"sg_uid": "sg-uid-1", "rel_type": "ALLOWS_INGRESS", "rule_uid": "r-pub", "direction": "ingress", "ip_protocol": "tcp", "from_port": "22", "to_port": "22", "source_kind": "cidr", "rule_is_internet": true, "endpoint_labels": []any{"CidrBlock"}, "cidr": "0.0.0.0/0", "cidr_is_internet": true, "endpoint_uid": "hash-uid-secret"},
			{"sg_uid": "sg-uid-1", "rel_type": "ALLOWS_INGRESS", "rule_uid": "r-priv", "direction": "ingress", "ip_protocol": "tcp", "from_port": int64(443), "to_port": int64(443), "source_kind": "cidr", "endpoint_labels": []any{"CidrBlock"}, "cidr": "10.1.0.0/16", "endpoint_uid": "hash-uid-secret"},
			{"sg_uid": "sg-uid-1", "rel_type": "ALLOWS_EGRESS", "rule_uid": "r-eg", "direction": "egress", "ip_protocol": "-1", "from_port": int64(-1), "to_port": int64(-1), "endpoint_labels": []any{"CidrBlock"}, "cidr": "0.0.0.0/0", "cidr_is_internet": true},
			{"sg_uid": "sg-uid-1", "rel_type": "ALLOWS_INGRESS", "rule_uid": "r-peer", "direction": "ingress", "ip_protocol": "tcp", "from_port": int64(8080), "to_port": int64(8080), "endpoint_labels": []any{"CloudResource"}, "endpoint_resource_id": "sg-peer", "endpoint_name": "peer-sg"},
		}, nil
	default:
		return []map[string]any{{"uid": "sg-uid-1", "resource_id": "sg-1", "name": "web", "account_id": "1111", "region": "us-east-1"}}, nil
	}
}

func (g *sgRulesGraph) RunSingle(ctx context.Context, cypher string, params map[string]any) (map[string]any, error) {
	rows, err := g.Run(ctx, cypher, params)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return rows[0], nil
}

func serveSGRules(t *testing.T, g *sgRulesGraph, target string) (int, string, SGRulesResponse) {
	t.Helper()
	h := &Handler{Neo4j: g, Profile: querycontract.ProfileLocalAuthoritative}
	mux := http.NewServeMux()
	h.Mount(mux)
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	body := rec.Body.String()
	var resp SGRulesResponse
	if rec.Code == http.StatusOK {
		var env struct {
			Data SGRulesResponse `json:"data"`
		}
		if err := json.Unmarshal([]byte(body), &env); err != nil {
			t.Fatalf("decode envelope: %v body=%s", err, body)
		}
		resp = env.Data
	}
	return rec.Code, body, resp
}

func TestListSGRulesPublicPrivateAndPeer(t *testing.T) {
	t.Parallel()
	code, body, resp := serveSGRules(t, &sgRulesGraph{}, "/api/v0/cloud/security-groups/rules")
	if code != http.StatusOK {
		t.Fatalf("status=%d body=%s", code, body)
	}
	if resp.Count != 4 {
		t.Fatalf("count=%d want 4 body=%s", resp.Count, body)
	}
	if strings.Contains(body, "10.1.0.0/16") || strings.Contains(body, "hash-uid-secret") {
		t.Fatalf("private CIDR or CidrBlock uid leaked: %s", body)
	}
	byUID := map[string]SGRuleItem{}
	for _, r := range resp.Rules {
		byUID[r.RuleUID] = r
		if r.VPCID != "vpc-1" || r.AttachedENICount != 2 {
			t.Errorf("rule %s vpc=%q eni=%d want vpc-1/2", r.RuleUID, r.VPCID, r.AttachedENICount)
		}
	}
	pub := byUID["r-pub"]
	if pub.CIDR != "0.0.0.0/0" || !pub.IsPublic || pub.ExposureClass != "public_any" {
		t.Errorf("public rule = %+v", pub)
	}
	if pub.FromPort == nil || *pub.FromPort != 22 {
		t.Errorf("string port not parsed: %+v", pub.FromPort)
	}
	priv := byUID["r-priv"]
	if priv.CIDR != "" || priv.IsPublic || priv.ExposureClass != "rfc1918" {
		t.Errorf("private rule = %+v", priv)
	}
	if priv.FromPort == nil || *priv.FromPort != 443 {
		t.Errorf("int port not parsed: %+v", priv.FromPort)
	}
	peer := byUID["r-peer"]
	if peer.PeerKind != "security_group" || peer.PeerSecurityGroupID != "sg-peer" {
		t.Errorf("peer rule = %+v", peer)
	}
}

func TestListSGRulesFilters(t *testing.T) {
	t.Parallel()
	cases := []struct {
		target string
		want   int
	}{
		{"/api/v0/cloud/security-groups/rules?public_only=true", 2},
		{"/api/v0/cloud/security-groups/rules?is_public=false", 2},
		{"/api/v0/cloud/security-groups/rules?port=22", 2},
		{"/api/v0/cloud/security-groups/rules?direction=egress", 1},
		{"/api/v0/cloud/security-groups/rules?protocol=tcp", 3},
		{"/api/v0/cloud/security-groups/rules?exposure_class=rfc1918", 1},
		{"/api/v0/cloud/security-groups/rules?peer_kind=security_group", 1},
		{"/api/v0/cloud/security-groups/rules?vpc_id=vpc-1", 4},
		{"/api/v0/cloud/security-groups/rules?vpc_id=vpc-9", 0},
	}
	for _, tc := range cases {
		code, body, resp := serveSGRules(t, &sgRulesGraph{}, tc.target)
		if code != http.StatusOK || resp.Count != tc.want {
			t.Errorf("%s status=%d count=%d want %d body=%s", tc.target, code, resp.Count, tc.want, body)
		}
	}
}

func TestListSGRulesPaginationNoBogusCursor(t *testing.T) {
	t.Parallel()
	_, _, resp := serveSGRules(t, &sgRulesGraph{}, "/api/v0/cloud/security-groups/rules?limit=3&offset=3")
	if resp.Count != 1 || resp.NextOffset != nil || resp.NextCursor != "" {
		t.Fatalf("final page must not emit continuation: %+v", resp)
	}
	_, _, first := serveSGRules(t, &sgRulesGraph{}, "/api/v0/cloud/security-groups/rules?limit=2")
	if first.NextOffset == nil || first.NextCursor == "" {
		t.Fatalf("first page must emit continuation: %+v", first)
	}
}

func TestListSGRulesEmptyGrantZeroGraphCalls(t *testing.T) {
	t.Parallel()
	g := &sgRulesGraph{err: errors.New("must not be called")}
	h := &Handler{Neo4j: g, Profile: querycontract.ProfileLocalAuthoritative}
	mux := http.NewServeMux()
	h.Mount(mux)
	req := httptest.NewRequest(http.MethodGet, "/api/v0/cloud/security-groups/rules", nil)
	req = req.WithContext(auth.ContextWithAuthContext(req.Context(), auth.AuthContext{Mode: auth.AuthModeScoped}))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if g.calls != 0 {
		t.Fatalf("empty grant made %d graph calls, want 0", g.calls)
	}
}

func TestListSGRulesValidation(t *testing.T) {
	t.Parallel()
	for _, target := range []string{
		"/api/v0/cloud/security-groups/rules?direction=sideways",
		"/api/v0/cloud/security-groups/rules?port=99999",
		"/api/v0/cloud/security-groups/rules?exposure_class=nope",
		"/api/v0/cloud/security-groups/rules?limit=201",
	} {
		code, body, _ := serveSGRules(t, &sgRulesGraph{}, target)
		if code != http.StatusBadRequest {
			t.Errorf("%s status=%d want 400 body=%s", target, code, body)
		}
	}
}

func TestNetworkGroupsRedactsPrivateCIDR(t *testing.T) {
	t.Parallel()
	rows := []map[string]any{
		{"sg_uid": "sg1", "rule_uid": "r1", "direction": "ingress", "ip_protocol": "tcp", "from_port": "22", "to_port": "22", "cidr": "10.0.0.0/8", "endpoint_uid": "hash-secret", "endpoint_labels": []any{"CidrBlock"}},
		{"sg_uid": "sg1", "rule_uid": "r2", "direction": "ingress", "ip_protocol": "tcp", "from_port": int64(80), "to_port": int64(80), "cidr": "0.0.0.0/0", "endpoint_labels": []any{"CidrBlock"}},
	}
	got := indexSecurityGroupRules(rows, 1)["sg1"]
	if len(got) != 2 {
		t.Fatalf("rules=%d want 2", len(got))
	}
	if got[0].Endpoint != "" {
		t.Fatalf("private endpoint leaked: %q", got[0].Endpoint)
	}
	if got[0].FromPort == nil || *got[0].FromPort != 22 {
		t.Fatalf("string port = %v", got[0].FromPort)
	}
	if got[1].Endpoint != "0.0.0.0/0" {
		t.Fatalf("public endpoint = %q", got[1].Endpoint)
	}
}
