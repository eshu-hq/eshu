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
	calls        int
	err          error
	vpcID        string
	vpcUID       string
	sgListCypher string
	sgListParams map[string]any
}

func (g *sgRulesGraph) Run(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	g.calls++
	if g.err != nil {
		return nil, g.err
	}
	switch {
	case strings.Contains(cypher, "count(eni)"):
		return []map[string]any{{"sg_uid": "sg-uid-1", "eni_count": int64(2)}}, nil
	case strings.Contains(cypher, "SecurityGroupRule"):
		return []map[string]any{
			{"sg_uid": "sg-uid-1", "rel_type": "ALLOWS_INGRESS", "rule_uid": "r-pub", "direction": "ingress", "ip_protocol": "tcp", "from_port": "22", "to_port": "22", "source_kind": "cidr", "rule_is_internet": true, "endpoint_labels": []any{"CidrBlock"}, "cidr": "0.0.0.0/0", "cidr_is_internet": true, "endpoint_uid": "hash-uid-secret"},
			{"sg_uid": "sg-uid-1", "rel_type": "ALLOWS_INGRESS", "rule_uid": "r-priv", "direction": "ingress", "ip_protocol": "tcp", "from_port": int64(443), "to_port": int64(443), "source_kind": "cidr", "endpoint_labels": []any{"CidrBlock"}, "cidr": "10.1.0.0/16", "endpoint_uid": "hash-uid-secret"},
			{"sg_uid": "sg-uid-1", "rel_type": "ALLOWS_EGRESS", "rule_uid": "r-eg", "direction": "egress", "ip_protocol": "-1", "from_port": int64(-1), "to_port": int64(-1), "endpoint_labels": []any{"CidrBlock"}, "cidr": "0.0.0.0/0", "cidr_is_internet": true},
			{"sg_uid": "sg-uid-1", "rel_type": "ALLOWS_INGRESS", "rule_uid": "r-peer", "direction": "ingress", "ip_protocol": "tcp", "from_port": int64(8080), "to_port": int64(8080), "endpoint_labels": []any{"CloudResource"}, "endpoint_resource_id": "sg-peer", "endpoint_name": "peer-sg"},
		}, nil
	case strings.Contains(cypher, "UNWIND") && strings.Contains(cypher, "AWS_ec2_security_group_in_vpc"):
		vpcID, vpcUID := g.vpcID, g.vpcUID
		if vpcID == "" {
			vpcID, vpcUID = "vpc-1", "vpc-uid-1"
		}
		return []map[string]any{{"sg_uid": "sg-uid-1", "vpc_id": vpcID, "vpc_uid": vpcUID}}, nil
	default:
		g.sgListCypher = cypher
		g.sgListParams = params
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
		{"/api/v0/cloud/security-groups/rules?exposure_class=unknown", 0},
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
	_, _, first := serveSGRules(t, &sgRulesGraph{}, "/api/v0/cloud/security-groups/rules?limit=2")
	if first.NextCursor == "" || first.Pagination.NextArgs["cursor"] != first.NextCursor {
		t.Fatalf("first page must emit keyset continuation: %+v", first)
	}
	_, _, second := serveSGRules(t, &sgRulesGraph{}, "/api/v0/cloud/security-groups/rules?limit=2&cursor="+first.NextCursor)
	if second.Count != 2 || second.NextCursor != "" {
		t.Fatalf("final page must not emit continuation: %+v", second)
	}
	seen := map[string]bool{}
	for _, r := range append(first.Rules, second.Rules...) {
		if seen[r.RuleUID] {
			t.Fatalf("duplicate rule across keyset pages: %s", r.RuleUID)
		}
		seen[r.RuleUID] = true
	}
	if len(seen) != 4 {
		t.Fatalf("keyset pages covered %d rules want 4", len(seen))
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
		"/api/v0/cloud/security-groups/rules?exposure_class=rfc1918&cidr_scope=public_any",
		"/api/v0/cloud/security-groups/rules?offset=1",
		"/api/v0/cloud/security-groups/rules?offset=",
		"/api/v0/cloud/security-groups/rules?cursor=",
		"/api/v0/cloud/security-groups/rules?cursor=not-a-cursor",
		"/api/v0/cloud/security-groups/rules?offset=1&cursor=abc",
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

// sgRulesCapGraph returns a secondary stage at the fetch cap.
type sgRulesCapGraph struct{ calls int }

func (g *sgRulesCapGraph) Run(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
	g.calls++
	switch {
	case strings.Contains(cypher, "AWS_ec2_security_group_in_vpc") && strings.Contains(cypher, "UNWIND"):
		rows := make([]map[string]any, maxSecurityGroupSecondaryFetchLimit)
		for i := range rows {
			rows[i] = map[string]any{"sg_uid": "sg-uid-1", "vpc_id": "vpc-1", "vpc_uid": "vpc-uid-1"}
		}
		return rows, nil
	case strings.Contains(cypher, "count(eni)"):
		return []map[string]any{{"sg_uid": "sg-uid-1", "eni_count": int64(1)}}, nil
	case strings.Contains(cypher, "SecurityGroupRule"):
		return []map[string]any{{"sg_uid": "sg-uid-1", "rel_type": "ALLOWS_INGRESS", "rule_uid": "r-1", "direction": "ingress", "ip_protocol": "tcp", "endpoint_labels": []any{"CidrBlock"}, "cidr": "0.0.0.0/0"}}, nil
	default:
		return []map[string]any{{"uid": "sg-uid-1", "resource_id": "sg-1", "name": "web", "account_id": "1111", "region": "us-east-1"}}, nil
	}
}

func (g *sgRulesCapGraph) RunSingle(ctx context.Context, cypher string, params map[string]any) (map[string]any, error) {
	rows, err := g.Run(ctx, cypher, params)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return rows[0], nil
}

func TestListSGRulesSecondaryCapScanTruncatedOnly(t *testing.T) {
	t.Parallel()
	g := &sgRulesCapGraph{}
	h := &Handler{Neo4j: g, Profile: querycontract.ProfileLocalAuthoritative}
	mux := http.NewServeMux()
	h.Mount(mux)
	req := httptest.NewRequest(http.MethodGet, "/api/v0/cloud/security-groups/rules", nil)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, body)
	}
	var env struct {
		Data SGRulesResponse `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &env); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !env.Data.Truncated || env.Data.NextCursor != "" || string(env.Data.Pagination.TotalCountAccuracy) != "lower_bound" {
		t.Fatalf("scan-truncated-only page = %+v body=%s", env.Data, body)
	}
	if !strings.Contains(body, "security_group_rules_secondary_fetch_cap") || !strings.Contains(body, "security group VPC hydration") {
		t.Fatalf("missing secondary-cap omission: %s", body)
	}
}

func TestSGRulesScopedPredicatesAndPushdown(t *testing.T) {
	t.Parallel()
	access := scopedAccessFilter("scope-1")
	qList, pList := buildSGRulesSGListQuery(access, parsedSGRulesQuery{Limit: 50})
	if !strings.Contains(qList, "sg.scope_id IN $allowed_scope_ids") || pList["allowed_scope_ids"] == nil {
		t.Fatalf("scoped sg list missing predicate: %s", qList)
	}
	pqVPC := parsedSGRulesQuery{Limit: 50}
	pqVPC.Filters.VPCID = "vpc-123"
	qVPCList, pVPCList := buildSGRulesSGListQuery(access, pqVPC)
	if !strings.Contains(qVPCList, "(vpc:CloudResource {resource_id: $vpc_id})<-[:AWS_ec2_security_group_in_vpc]-(sg:CloudResource") ||
		strings.Contains(qVPCList, "{uid: $vpc_id}") ||
		!strings.Contains(qVPCList, "vpc.scope_id IN $allowed_scope_ids") ||
		!strings.Contains(qVPCList, "sg.scope_id IN $allowed_scope_ids") || pVPCList["vpc_id"] != "vpc-123" {
		t.Fatalf("vpc-anchored scoped sg list wrong: %s params=%v", qVPCList, pVPCList)
	}
	pqVPCUID := parsedSGRulesQuery{Limit: 50}
	pqVPCUID.Filters.VPCID = "cloud:aws:vpc:vpc-123"
	qVPCUIDList, pVPCUIDList := buildSGRulesSGListQuery(access, pqVPCUID)
	if !strings.Contains(qVPCUIDList, "(vpc:CloudResource {uid: $vpc_id})<-[:AWS_ec2_security_group_in_vpc]-(sg:CloudResource") ||
		strings.Contains(qVPCUIDList, "{resource_id: $vpc_id}") ||
		!strings.Contains(qVPCUIDList, "vpc.scope_id IN $allowed_scope_ids") ||
		!strings.Contains(qVPCUIDList, "sg.scope_id IN $allowed_scope_ids") || pVPCUIDList["vpc_id"] != "cloud:aws:vpc:vpc-123" {
		t.Fatalf("vpc-uid-anchored scoped sg list wrong: %s params=%v", qVPCUIDList, pVPCUIDList)
	}
	qRules, _ := buildSecurityGroupRulesQueryForDirection(access, []string{"sg1"}, "egress")
	if !strings.Contains(qRules, "[allow:ALLOWS_EGRESS]") || strings.Contains(qRules, "ALLOWS_INGRESS") ||
		!strings.Contains(qRules, "ep.scope_id IN $allowed_scope_ids") {
		t.Fatalf("direction pushdown/scoped rules wrong: %s", qRules)
	}
	qRulesIn, _ := buildSecurityGroupRulesQueryForDirection(access, []string{"sg1"}, "ingress")
	if !strings.Contains(qRulesIn, "[allow:ALLOWS_INGRESS]") || strings.Contains(qRulesIn, "ALLOWS_EGRESS") {
		t.Fatalf("ingress pushdown wrong: %s", qRulesIn)
	}
	qVPC, _ := buildSGVPCQuery(access, []string{"sg1"})
	if !strings.Contains(qVPC, "vpc.scope_id IN $allowed_scope_ids") {
		t.Fatalf("scoped vpc hydration missing predicate: %s", qVPC)
	}
	qENI, _ := buildSGENICountQuery(access, []string{"sg1"})
	if !strings.Contains(qENI, "eni.scope_id IN $allowed_scope_ids") {
		t.Fatalf("scoped eni count missing predicate: %s", qENI)
	}
}

func TestListSGRulesLightweightProfile501(t *testing.T) {
	t.Parallel()
	g := &sgRulesGraph{}
	h := &Handler{Neo4j: g, Profile: querycontract.ProfileLocalLightweight}
	mux := http.NewServeMux()
	h.Mount(mux)
	req := httptest.NewRequest(http.MethodGet, "/api/v0/cloud/security-groups/rules", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotImplemented || g.calls != 0 {
		t.Fatalf("status=%d calls=%d want 501/0 body=%s", rec.Code, g.calls, rec.Body.String())
	}
}

func TestDecodeSGRulesEmptyCIDRLabelFirstAndPrefixList(t *testing.T) {
	t.Parallel()
	sgRows := []map[string]any{{"uid": "sg1", "resource_id": "sg-1", "name": "web", "account_id": "1", "region": "us-east-1"}}
	ruleRows := []map[string]any{
		{"sg_uid": "sg1", "rule_uid": "r-empty-cidr", "direction": "ingress", "ip_protocol": "tcp", "endpoint_labels": []any{"CidrBlock"}, "cidr": "", "rule_is_internet": true, "endpoint_uid": "hash-secret"},
		{"sg_uid": "sg1", "rule_uid": "r-pl", "direction": "ingress", "ip_protocol": "tcp", "endpoint_labels": []any{"PrefixList"}, "prefix_list_id": "pl-123"},
	}
	items := decodeSGRules(sgRows, ruleRows, nil, nil)
	if len(items) != 2 {
		t.Fatalf("items=%d want 2", len(items))
	}
	byUID := map[string]SGRuleItem{}
	for _, it := range items {
		byUID[it.RuleUID] = it
	}
	if got := byUID["r-empty-cidr"]; got.PeerKind != "cidr" || !got.IsInternet || got.PeerSecurityGroupID != "" {
		t.Fatalf("empty-cidr CidrBlock decoded wrong: %+v", got)
	}
	if got := byUID["r-pl"]; got.PeerKind != "prefix_list" || got.PeerPrefixListID != "pl-123" || got.CIDRScope != "" || got.ExposureClass != "" {
		t.Fatalf("prefix list decoded wrong: %+v", got)
	}
}

func TestIndexSecurityGroupRulesEmptyCIDRLabelFirst(t *testing.T) {
	t.Parallel()
	rows := []map[string]any{
		{"sg_uid": "sg1", "rule_uid": "r1", "direction": "ingress", "ip_protocol": "tcp", "cidr": "", "endpoint_uid": "hash-secret", "endpoint_labels": []any{"CidrBlock"}, "rule_is_internet": true},
	}
	got := indexSecurityGroupRules(rows, 1)["sg1"]
	if len(got) != 1 || got[0].EndpointType != "cidr_block" || got[0].Endpoint != "" || !got[0].IsInternet {
		t.Fatalf("empty-cidr CidrBlock indexed wrong: %+v", got)
	}
}

func TestListSGRulesVPCIDMatchesCloudUID(t *testing.T) {
	t.Parallel()
	cases := []struct {
		target       string
		wantAnchor   string
		forbidAnchor string
		wantVPCParam string
		wantCount    int
	}{
		{
			target:       "/api/v0/cloud/security-groups/rules?vpc_id=cloud:aws:vpc:vpc-123",
			wantAnchor:   "(vpc:CloudResource {uid: $vpc_id})<-[:AWS_ec2_security_group_in_vpc]-(sg:CloudResource",
			forbidAnchor: "{resource_id: $vpc_id}",
			wantVPCParam: "cloud:aws:vpc:vpc-123",
			wantCount:    4,
		},
		{
			target:       "/api/v0/cloud/security-groups/rules?vpc_id=vpc-123",
			wantAnchor:   "(vpc:CloudResource {resource_id: $vpc_id})<-[:AWS_ec2_security_group_in_vpc]-(sg:CloudResource",
			forbidAnchor: "{uid: $vpc_id}",
			wantVPCParam: "vpc-123",
			wantCount:    4,
		},
		{
			target:       "/api/v0/cloud/security-groups/rules?vpc_id=cloud:aws:vpc:other",
			wantAnchor:   "(vpc:CloudResource {uid: $vpc_id})<-[:AWS_ec2_security_group_in_vpc]-(sg:CloudResource",
			forbidAnchor: "{resource_id: $vpc_id}",
			wantVPCParam: "cloud:aws:vpc:other",
			wantCount:    0,
		},
	}
	for _, tc := range cases {
		g := &sgRulesGraph{vpcID: "vpc-123", vpcUID: "cloud:aws:vpc:vpc-123"}
		code, body, resp := serveSGRules(t, g, tc.target)
		if code != http.StatusOK || resp.Count != tc.wantCount {
			t.Errorf("%s status=%d count=%d want 200/%d body=%s", tc.target, code, resp.Count, tc.wantCount, body)
		}
		if !strings.Contains(g.sgListCypher, tc.wantAnchor) || strings.Contains(g.sgListCypher, tc.forbidAnchor) {
			t.Errorf("%s sgListCypher=%q want anchor %q without %q", tc.target, g.sgListCypher, tc.wantAnchor, tc.forbidAnchor)
		}
		if g.sgListParams["vpc_id"] != tc.wantVPCParam {
			t.Errorf("%s sgListParams[vpc_id]=%v want %q", tc.target, g.sgListParams["vpc_id"], tc.wantVPCParam)
		}
	}
}
