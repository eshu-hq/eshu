// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build live_nornicdb_answer_truth

package security

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// TestLiveNeo4jSGRulesProfileAndCorrectness proves the security-group rules
// queries and handler against real Neo4j: indexed anchors (zero
// AllNodesScan/NodeByLabelScan), string-port parsing, VPC edge hydration,
// ENI counts, private CIDR redaction, and scoped isolation.
func TestLiveNeo4jSGRulesProfileAndCorrectness(t *testing.T) {
	live := openSecurityLiveClient(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	nonce := fmt.Sprintf("sgr-%d", time.Now().UnixNano())
	p := nonce + ":"
	scopeGranted := "scope:" + nonce + ":granted"
	scopeOther := "scope:" + nonce + ":other"
	acct := "111" + nonce[max(0, len(nonce)-9):]

	t.Cleanup(func() {
		cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cleanCancel()
		for _, stmt := range []string{
			`MATCH (n:SecurityGroupRule) WHERE n.uid STARTS WITH $p DETACH DELETE n`,
			`MATCH (n:CloudResource) WHERE n.uid STARTS WITH $p DETACH DELETE n`,
			`MATCH (n:CidrBlock) WHERE n.test_nonce = $p DETACH DELETE n`,
			`MATCH (n:PrefixList) WHERE n.test_nonce = $p DETACH DELETE n`,
		} {
			if err := live.execWrite(cleanCtx, stmt, map[string]any{"p": p}); err != nil {
				t.Errorf("cleanup %q failed: %v", stmt, err)
			}
		}
	})

	params := map[string]any{"p": p, "scope_granted": scopeGranted, "scope_other": scopeOther, "acct": acct}
	seed := `CREATE (vpc:CloudResource {uid: $p + 'vpc:1', resource_id: 'vpc-live-1', resource_type: 'aws_ec2_vpc', scope_id: $scope_granted})
	 CREATE (sg:CloudResource {uid: $p + 'sg:1', resource_id: 'sg-live-1', resource_type: 'aws_ec2_security_group', name: 'web-live', account_id: $acct, region: 'us-east-1', scope_id: $scope_granted})
	 CREATE (pub:SecurityGroupRule {uid: $p + 'rule:pub', direction: 'ingress', ip_protocol: 'tcp', from_port: '22', to_port: '22', is_internet: true})
	 CREATE (priv:SecurityGroupRule {uid: $p + 'rule:priv', direction: 'ingress', ip_protocol: 'tcp', from_port: 443, to_port: 443})
	 CREATE (pubCidr:CidrBlock {uid: $p + 'cidr:pub-hash', cidr: '0.0.0.0/0', is_internet: true, test_nonce: $p})
	 CREATE (privCidr:CidrBlock {uid: $p + 'cidr:priv-hash-secret', cidr: '10.9.0.0/16', test_nonce: $p})
	 CREATE (eni:CloudResource {uid: $p + 'eni:1', resource_id: 'eni-live-1', resource_type: 'aws_ec2_network_interface', scope_id: $scope_granted})
	 CREATE (sg)-[:AWS_ec2_security_group_in_vpc]->(vpc)
	 CREATE (sg)-[:ALLOWS_INGRESS]->(pub)-[:TO]->(pubCidr)
	 CREATE (sg)-[:ALLOWS_INGRESS]->(priv)-[:TO]->(privCidr)
	 CREATE (eni)-[:AWS_ec2_network_interface_uses_security_group]->(sg)
	 CREATE (other:CloudResource {uid: $p + 'sg:other', resource_id: 'sg-other', resource_type: 'aws_ec2_security_group', name: 'other-tenant', account_id: $acct, region: 'us-east-1', scope_id: $scope_other})
	 CREATE (peer:CloudResource {uid: $p + 'sg:peer', resource_id: 'sg-peer-live', resource_type: 'aws_ec2_security_group', name: 'peer-live', account_id: $acct, region: 'us-east-1', scope_id: $scope_granted})
	 CREATE (rPeer:SecurityGroupRule {uid: $p + 'rule:peer', direction: 'ingress', ip_protocol: 'tcp', from_port: 8080, to_port: 8080})
	 CREATE (rCross:SecurityGroupRule {uid: $p + 'rule:cross', direction: 'ingress', ip_protocol: 'tcp', from_port: 9090, to_port: 9090})
	 CREATE (rPl:SecurityGroupRule {uid: $p + 'rule:pl', direction: 'ingress', ip_protocol: 'tcp', from_port: 443, to_port: 443})
	 CREATE (pl:PrefixList {prefix_list_id: 'pl-live-1', test_nonce: $p})
	 CREATE (rEg:SecurityGroupRule {uid: $p + 'rule:eg', direction: 'egress', ip_protocol: '-1', from_port: -1, to_port: -1})
	 CREATE (otherVpc:CloudResource {uid: $p + 'vpc:other', resource_id: 'vpc-other-tenant', resource_type: 'aws_ec2_vpc', scope_id: $scope_other})
	 CREATE (otherEni:CloudResource {uid: $p + 'eni:other', resource_id: 'eni-other-tenant', resource_type: 'aws_ec2_network_interface', scope_id: $scope_other})
	 CREATE (sg)-[:ALLOWS_INGRESS]->(rPeer)-[:TO]->(peer)
	 CREATE (sg)-[:ALLOWS_INGRESS]->(rCross)-[:TO]->(other)
	 CREATE (sg)-[:ALLOWS_INGRESS]->(rPl)-[:TO]->(pl)
	 CREATE (sg)-[:ALLOWS_EGRESS]->(rEg)-[:TO]->(pubCidr)
	 CREATE (sg)-[:AWS_ec2_security_group_in_vpc]->(otherVpc)
	 CREATE (otherEni)-[:AWS_ec2_network_interface_uses_security_group]->(sg)`
	if err := live.execWrite(ctx, seed, params); err != nil {
		t.Fatalf("seed: %v", err)
	}

	scopedCtx := auth.ContextWithAuthContext(ctx, auth.AuthContext{Mode: auth.AuthModeScoped, AllowedScopeIDs: []string{scopeGranted}})
	access := querycontract.RepositoryAccessFilterFromContext(scopedCtx)

	qList, pList := buildSGRulesSGListQuery(access, parsedSGRulesQuery{Limit: 50})
	ops, anchor, hits, _ := live.profile(ctx, t, qList, pList)
	t.Logf("PROFILE sg_list ops=%v anchor=%s hits=%d", ops, anchor, hits)
	assertIndexedPlan(t, "sg_list", ops)

	pqVPC := parsedSGRulesQuery{Limit: 50}
	pqVPC.Filters.VPCID = "vpc-live-1"
	qVPCList, pVPCList := buildSGRulesSGListQuery(access, pqVPC)
	ops, anchor, hits, _ = live.profile(ctx, t, qVPCList, pVPCList)
	t.Logf("PROFILE sg_list_vpc ops=%v anchor=%s hits=%d", ops, anchor, hits)
	assertIndexedPlan(t, "sg_list_vpc", ops)

	qRules, pRules := buildSecurityGroupRulesQuery(access, []string{p + "sg:1"})
	ops, anchor, hits, _ = live.profile(ctx, t, qRules, pRules)
	t.Logf("PROFILE sg_rules ops=%v anchor=%s hits=%d", ops, anchor, hits)
	assertIndexedPlan(t, "sg_rules", ops)

	qVPC, pVPC := buildSGVPCQuery(access, []string{p + "sg:1"})
	ops, anchor, hits, _ = live.profile(ctx, t, qVPC, pVPC)
	t.Logf("PROFILE sg_vpc ops=%v anchor=%s hits=%d", ops, anchor, hits)
	assertIndexedPlan(t, "sg_vpc", ops)

	qENI, pENI := buildSGENICountQuery(access, []string{p + "sg:1"})
	ops, anchor, hits, _ = live.profile(ctx, t, qENI, pENI)
	t.Logf("PROFILE sg_eni_count ops=%v anchor=%s hits=%d", ops, anchor, hits)
	assertIndexedPlan(t, "sg_eni_count", ops)

	h := &Handler{Neo4j: live, Profile: querycontract.ProfileLocalAuthoritative}
	mux := http.NewServeMux()
	h.Mount(mux)
	req := httptest.NewRequest(http.MethodGet, "/api/v0/cloud/security-groups/rules?vpc_id=vpc-live-1", nil)
	req = req.WithContext(scopedCtx)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, leak := range []string{"10.9.0.0/16", "priv-hash-secret", "other-tenant", "sg-other", "vpc-other-tenant", "eni-other-tenant", p + "rule:cross"} {
		if strings.Contains(body, leak) {
			t.Fatalf("leaked %q in response: %s", leak, body)
		}
	}
	var env struct {
		Data SGRulesResponse `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &env); err != nil {
		t.Fatalf("decode: %v body=%s", err, body)
	}
	if env.Data.Count != 5 {
		t.Fatalf("count=%d want 5 body=%s", env.Data.Count, body)
	}
	for _, r := range env.Data.Rules {
		if r.VPCID != "vpc-live-1" || r.AttachedENICount != 1 {
			t.Errorf("rule %s vpc=%q eni=%d want vpc-live-1/1", r.RuleUID, r.VPCID, r.AttachedENICount)
		}
		if r.RuleUID == p+"rule:pub" && (r.FromPort == nil || *r.FromPort != 22 || !r.IsPublic) {
			t.Errorf("public string-port rule = %+v", r)
		}
		if r.RuleUID == p+"rule:peer" && (r.PeerKind != "security_group" || r.PeerSecurityGroupID != "sg-peer-live") {
			t.Errorf("authorized peer rule = %+v", r)
		}
		if r.RuleUID == p+"rule:pl" && (r.PeerKind != "prefix_list" || r.PeerPrefixListID != "pl-live-1") {
			t.Errorf("prefix list rule = %+v", r)
		}
		if r.RuleUID == p+"rule:eg" && (r.Direction != "egress" || r.Protocol != "-1") {
			t.Errorf("egress -1 rule = %+v", r)
		}
	}
}
