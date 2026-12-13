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
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// TestLiveNeo4jSecurityWave2RoutesProfileAndCorrectness proves all Wave 2
// security Cypher queries and HTTP handlers against a real Neo4j instance under
// production DDL using run-unique prefix isolation and t.Cleanup teardown:
// valid Cypher syntax, indexed anchors (zero AllNodesScan / NodeByLabelScan),
// single-row rollup for global null-region resources, scoped account_name
// isolation, ICMP rule classification, and per-type Cloudflare edge reads.
func TestLiveNeo4jSecurityWave2RoutesProfileAndCorrectness(t *testing.T) {
	live := openSecurityLiveClient(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	nonce := fmt.Sprintf("w2-%d", time.Now().UnixNano())
	p := nonce + ":"
	scopeGranted := "scope:" + nonce + ":granted"
	scopeOther := "scope:" + nonce + ":other"
	acct1 := "111" + nonce[max(0, len(nonce)-9):]
	acct2 := "222" + nonce[max(0, len(nonce)-9):]
	acct3 := "333" + nonce[max(0, len(nonce)-9):]
	cfAcct := "cf-" + nonce

	// Register LIFO cleanup after openSecurityLiveClient so teardown executes
	// before driver.Close and removes only this run's prefixed fixtures.
	t.Cleanup(func() {
		cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cleanCancel()
		cleanParams := map[string]any{"p": p}
		for _, stmt := range []string{
			`MATCH (n:CloudSecurityFinding) WHERE n.uid STARTS WITH $p DETACH DELETE n`,
			`MATCH (n:SecurityGroupRule) WHERE n.uid STARTS WITH $p DETACH DELETE n`,
			`MATCH (n:CloudResource) WHERE n.uid STARTS WITH $p DETACH DELETE n`,
			`MATCH (n:CidrBlock) WHERE n.test_nonce = $p DETACH DELETE n`,
		} {
			if err := live.execWrite(cleanCtx, stmt, cleanParams); err != nil {
				t.Errorf("cleanup %q failed: %v", stmt, err)
			}
		}
	})

	params := map[string]any{
		"p":             p,
		"scope_granted": scopeGranted,
		"scope_other":   scopeOther,
		"acct1":         acct1,
		"acct2":         acct2,
		"acct3":         acct3,
		"cf_acct":       cfAcct,
		"sg_uid":        p + "sg:icmp",
		"eni_uid":       p + "eni:1",
	}

	seedStatements := []string{
		`CREATE (:CloudResource {uid: $p + 'acct:org:1', resource_type: 'aws_organizations_account', resource_id: $acct1, account_id: $acct1, name: 'acme-prod', scope_id: $scope_granted})`,
		`CREATE (:CloudResource {uid: $p + 'acct:alias:2', resource_type: 'aws_account', resource_id: $acct2, account_id: $acct2, name: 'acme-qa-alias', scope_id: $scope_granted})`,
		`CREATE (:CloudResource {uid: $p + 'acct:secret:3', resource_type: 'aws_organizations_account', resource_id: $acct3, account_id: $acct3, name: 'secret-other-tenant', scope_id: $scope_other})`,
		`CREATE (b:CloudResource {uid: $p + 's3:global:logs', arn: 'arn:aws:s3:::acme-logs-' + $p, resource_id: 'acme-logs', resource_type: 'aws_s3_bucket', name: 'acme-logs', account_id: $acct1, scope_id: $scope_granted})
		 CREATE (f1:CloudSecurityFinding {uid: $p + 'f:s3:1', record_state: 'ACTIVE', source_service: 'securityhub', account_id: $acct1, region: 'us-east-1', severity_label: 'CRITICAL', severity_rank: 4, dedup_key: $p + 'dk:s3:1', scope_id: $scope_granted})
		 CREATE (f2:CloudSecurityFinding {uid: $p + 'f:s3:2', record_state: 'ACTIVE', source_service: 'inspector2', account_id: $acct1, region: 'us-west-2', severity_label: 'HIGH', severity_rank: 3, dedup_key: $p + 'dk:s3:2', scope_id: $scope_granted})
		 CREATE (f1)-[:AFFECTS]->(b)
		 CREATE (f2)-[:AFFECTS]->(b)`,
		`CREATE (sg:CloudResource {uid: $sg_uid, arn: 'arn:aws:ec2:us-east-1:' + $acct1 + ':security-group/sg-icmp', resource_id: 'sg-icmp', resource_type: 'aws_ec2_security_group', name: 'icmp-only', account_id: $acct1, region: 'us-east-1', scope_id: $scope_granted})
		 CREATE (rule:SecurityGroupRule {uid: $p + 'rule:icmp', direction: 'ingress', ip_protocol: 'icmp', from_port: -1, to_port: -1, is_internet: true})
		 MERGE (cidr:CidrBlock {cidr: '0.0.0.0/0'})
		 ON CREATE SET cidr.is_internet = true, cidr.test_nonce = $p
		 CREATE (eni:CloudResource {uid: $eni_uid, resource_id: 'eni-1', resource_type: 'aws_ec2_network_interface', scope_id: $scope_granted})
		 CREATE (host:CloudResource {uid: $p + 'host:1', resource_id: 'i-1', resource_type: 'aws_ec2_instance', name: 'web-1', scope_id: $scope_granted})
		 CREATE (sg)-[:ALLOWS_INGRESS]->(rule)-[:TO]->(cidr)
		 CREATE (eni)-[:AWS_ec2_network_interface_uses_security_group]->(sg)
		 CREATE (eni)-[:AWS_ec2_network_interface_attached_to_resource]->(host)`,
		`CREATE (:CloudResource {uid: $p + 'cf:dns:1', resource_id: 'dns-1', resource_type: 'cloudflare_dns_record', name: 'app.example.com', account_id: $cf_acct, state: 'proxied', proxied: true, origin_bypass_state: 'protected', origin_bypass_risk: false, scope_id: $scope_granted})`,
		`CREATE (:CloudResource {uid: $p + 'cf:zone:1', resource_id: 'z-1', resource_type: 'cloudflare_zone', name: 'example.com', account_id: $cf_acct, state: 'active', scope_id: $scope_granted})`,
		`CREATE (:CloudResource {uid: $p + 'cf:waf:1', resource_id: 'w-1', resource_type: 'cloudflare_waf_ruleset', name: 'managed-waf', account_id: $cf_acct, state: 'active', scope_id: $scope_granted})`,
		`CREATE (:CloudResource {uid: $p + 'cf:app:1', resource_id: 'a-1', resource_type: 'cloudflare_access_app', name: 'admin', account_id: $cf_acct, state: 'active', scope_id: $scope_granted})`,
	}
	for _, stmt := range seedStatements {
		if err := live.execWrite(ctx, stmt, params); err != nil {
			t.Fatalf("seed %q: %v", stmt[:min(40, len(stmt))], err)
		}
	}

	scopedCtx := auth.ContextWithAuthContext(ctx, auth.AuthContext{
		Mode:            auth.AuthModeScoped,
		AllowedScopeIDs: []string{scopeGranted},
	})
	access := querycontract.RepositoryAccessFilterFromContext(scopedCtx)

	type profileCase struct {
		name   string
		cypher string
		params map[string]any
	}
	qRem, pRem := buildRemediationResourcesRollupQuery(access, parsedRemediationResourcesQuery{Limit: 25})
	qAcct, pAcct := buildAccountNamesByIDQuery(access, []string{acct1, acct2, acct3})
	qSG, pSG := buildSecurityGroupsListQuery(access, parsedSecurityGroupsQuery{Limit: 25})
	qSGRules, pSGRules := buildSecurityGroupRulesQuery(access, []string{p + "sg:icmp"})
	qSGENIs, pSGENIs := buildSecurityGroupENIsQuery(access, []string{p + "sg:icmp"})
	qSGAttach, pSGAttach := buildSecurityGroupENIAttachmentsQuery(access, []string{p + "eni:1"})
	qCFDNS, pCFDNS := buildCloudflareDNSRecordsQuery(access, parsedCloudflareEdgeQuery{Limit: 25})
	qCFZone, pCFZone := buildCloudflareEdgeInventoryTypeQuery(access, cfAcct, "cloudflare_zone", 0, 25)

	cases := []profileCase{
		{"remediation_resources_rollup", qRem, pRem},
		{"account_names_scoped", qAcct, pAcct},
		{"security_groups_list", qSG, pSG},
		{"security_group_rules", qSGRules, pSGRules},
		{"security_group_enis", qSGENIs, pSGENIs},
		{"security_group_attachments", qSGAttach, pSGAttach},
		{"cloudflare_dns_records", qCFDNS, pCFDNS},
		{"cloudflare_zones", qCFZone, pCFZone},
	}

	for _, tc := range cases {
		ops, anchor, hits, _ := live.profile(ctx, t, tc.cypher, tc.params)
		if slices.Contains(ops, "AllNodesScan") || slices.Contains(ops, "NodeByLabelScan") {
			t.Fatalf("PROFILE %s used forbidden scan: ops=%v", tc.name, ops)
		}
		p50, maxDur := live.measure(ctx, t, tc.cypher, tc.params)
		t.Logf("PROFILE %-28s p50=%6.2fms max=%6.2fms dbHits=%-6d anchor=%s",
			tc.name, float64(p50)/float64(time.Millisecond), float64(maxDur)/float64(time.Millisecond), hits, anchor)
	}

	h := &Handler{Neo4j: live, Profile: querycontract.ProfileLocalAuthoritative}
	mux := http.NewServeMux()
	h.Mount(mux)

	// 1. Account names scoped isolation: acct3 (scope_other) must NOT leak.
	names := h.hydrateAccountNames(ctx, access, routeSecurityFindings, []string{acct1, acct2, acct3})
	if names[acct1] != "acme-prod" || names[acct2] != "acme-qa-alias" || names[acct3] != "" {
		t.Fatalf("scoped hydrateAccountNames = %#v, want acme-prod + acme-qa-alias and zero leak for %s", names, acct3)
	}

	// 2. Remediation resources rollup: global S3 bucket across 2 regions produces 1 row with 2 total findings.
	reqRem := httptest.NewRequest(http.MethodGet, "/api/v0/security/remediation/resources", nil).WithContext(scopedCtx)
	recRem := httptest.NewRecorder()
	mux.ServeHTTP(recRem, reqRem)
	if recRem.Code != http.StatusOK {
		t.Fatalf("remediation/resources status = %d; body=%s", recRem.Code, recRem.Body.String())
	}
	var remResp RemediationResourcesResponse
	if err := json.Unmarshal(recRem.Body.Bytes(), &remResp); err != nil {
		t.Fatalf("unmarshal remediation: %v", err)
	}
	if len(remResp.Resources) != 1 || remResp.Resources[0].TotalFindings != 2 || remResp.Resources[0].AccountName != "acme-prod" {
		t.Fatalf("global S3 rollup mismatch: %+v", remResp.Resources)
	}

	// 3. Security groups: ICMP -1/-1 must NOT have ssh or db_ports flags.
	reqSG := httptest.NewRequest(http.MethodGet, "/api/v0/security/network/security-groups", nil).WithContext(scopedCtx)
	recSG := httptest.NewRecorder()
	mux.ServeHTTP(recSG, reqSG)
	if recSG.Code != http.StatusOK {
		t.Fatalf("security-groups status = %d; body=%s", recSG.Code, recSG.Body.String())
	}
	var sgResp SecurityGroupsResponse
	if err := json.Unmarshal(recSG.Body.Bytes(), &sgResp); err != nil {
		t.Fatalf("unmarshal security-groups: %v", err)
	}
	if len(sgResp.SecurityGroups) != 1 {
		t.Fatalf("security_groups count = %d, want 1", len(sgResp.SecurityGroups))
	}
	flags := strings.Join(sgResp.SecurityGroups[0].RiskFlags, ",")
	if strings.Contains(flags, "ssh") || strings.Contains(flags, "db_ports") {
		t.Fatalf("ICMP-only SG falsely flagged: %v", sgResp.SecurityGroups[0].RiskFlags)
	}

	// 4. Cloudflare edge: returns 1 DNS record, 1 zone, 1 WAF ruleset, 1 Access app.
	reqCF := httptest.NewRequest(http.MethodGet, "/api/v0/security/edge/cloudflare?account_id="+cfAcct, nil).WithContext(scopedCtx)
	recCF := httptest.NewRecorder()
	mux.ServeHTTP(recCF, reqCF)
	if recCF.Code != http.StatusOK {
		t.Fatalf("edge/cloudflare status = %d; body=%s", recCF.Code, recCF.Body.String())
	}
	var cfResp CloudflareEdgeResponse
	if err := json.Unmarshal(recCF.Body.Bytes(), &cfResp); err != nil {
		t.Fatalf("unmarshal cloudflare: %v", err)
	}
	if len(cfResp.DNSRecords) != 1 || len(cfResp.Zones) != 1 || len(cfResp.WAFRulesets) != 1 || len(cfResp.AccessApps) != 1 {
		t.Fatalf("cloudflare edge counts mismatch: dns=%d zones=%d waf=%d apps=%d",
			len(cfResp.DNSRecords), len(cfResp.Zones), len(cfResp.WAFRulesets), len(cfResp.AccessApps))
	}
}
