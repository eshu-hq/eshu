// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build live_nornicdb_answer_truth

package query

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"

	"github.com/eshu-hq/eshu/go/internal/graph"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// TestCloudResourceRelationshipsAndCloudVerbsNeo4jLive proves #12361 against a
// live Neo4j 5.26 instance under production schema DDL:
//   - PROFILE asserts indexed seeks (zero AllNodesScan / NodeByLabelScan) on
//     CloudResource anchor lookups (uid, arn, resource_id), 1-hop relationship
//     traversals, SecurityGroupRule TO hydration, and cloud-verb edge slices.
//   - HTTP handler proves SG ingress + private CIDR/uid redaction, IAM
//     CAN_PERFORM/CAN_PERFORM_BROAD keyset pagination, scoped 404-masking and
//     cross-tenant isolation, and list_relationship_edges for ALLOWS_INGRESS,
//     TO, CAN_PERFORM, and dynamic AWS_* verbs.
func TestCloudResourceRelationshipsAndCloudVerbsNeo4jLive(t *testing.T) {
	live := openCloudRelNeo4jLive(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	ensureCloudRelSchema(ctx, t, live)

	nonce := fmt.Sprintf("c12361-%d", time.Now().UnixNano())
	p := nonce + ":"
	scopeA := "scope:" + nonce + ":a"
	scopeB := "scope:" + nonce + ":b"
	acctA := "111122223333"
	acctB := "999988887777"

	sgUID := p + "sg:app"
	sgARN := "arn:aws:ec2:us-east-1:" + acctA + ":security-group/" + nonce + "-app"
	sgResID := nonce + "-sg-app"
	eniUID := p + "eni:1"
	rulePrivUID := p + "rule:priv"
	rulePubUID := p + "rule:pub"
	cidrPrivUID := p + "cidr:priv-secret-hash"
	cidrPriv2UID := p + "cidr:priv-secret-hash-2"
	cidrPubUID := p + "cidr:pub-open-hash"
	roleUID := p + "role:app"
	bucketUID := p + "s3:data"
	bucketOtherUID := p + "s3:other-tenant"
	wildcardUID := p + "wild:s3"
	sgTiedUID := p + "sg:tied"
	sgOtherUID := p + "sg:other"
	ruleOtherUID := p + "rule:other"

	t.Cleanup(func() {
		cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cleanCancel()
		params := map[string]any{"p": p}
		for _, stmt := range []string{
			`MATCH (n:SecurityGroupRule) WHERE n.uid STARTS WITH $p DETACH DELETE n`,
			`MATCH (n:CidrBlock) WHERE n.uid STARTS WITH $p DETACH DELETE n`,
			`MATCH (n:IAMWildcardScope) WHERE n.uid STARTS WITH $p DETACH DELETE n`,
			`MATCH (n:CloudResource) WHERE n.uid STARTS WITH $p DETACH DELETE n`,
		} {
			live.mustWrite(cleanCtx, t, stmt, params)
		}
	})

	live.mustWrite(ctx, t, `
		CREATE (sg:CloudResource {uid: $sg_uid, id: $sg_uid, arn: $sg_arn, resource_id: $sg_rid, name: 'app-sg', resource_type: 'aws_ec2_security_group', account_id: $acct_a, region: 'us-east-1', scope_id: $scope_a})
		CREATE (eni:CloudResource {uid: $eni_uid, id: $eni_uid, resource_id: $p + 'eni-1', name: 'app-eni', resource_type: 'aws_ec2_network_interface', account_id: $acct_a, region: 'us-east-1', scope_id: $scope_a})
		CREATE (rpriv:SecurityGroupRule {uid: $rpriv_uid, id: $rpriv_uid, name: 'ingress:tcp:5432', direction: 'ingress', ip_protocol: 'tcp', from_port: 5432, to_port: 5432, source_kind: 'cidr_ipv4', is_internet: false})
		CREATE (rpub:SecurityGroupRule {uid: $rpub_uid, id: $rpub_uid, name: 'ingress:tcp:443', direction: 'ingress', ip_protocol: 'tcp', from_port: 443, to_port: 443, source_kind: 'cidr_ipv4', is_internet: true})
		CREATE (cpriv:CidrBlock {uid: $cpriv_uid, id: $cpriv_uid, cidr: '10.20.0.0/16', address_family: 'ipv4', is_internet: false})
		CREATE (cpriv2:CidrBlock {uid: $cpriv2_uid, id: $cpriv2_uid, cidr: '10.30.0.0/16', address_family: 'ipv4', is_internet: false})
		CREATE (cpub:CidrBlock {uid: $cpub_uid, id: $cpub_uid, cidr: '0.0.0.0/0', address_family: 'ipv4', is_internet: true})
		CREATE (role:CloudResource {uid: $role_uid, id: $role_uid, name: 'app-role', resource_type: 'aws_iam_role', account_id: $acct_a, scope_id: $scope_a})
		CREATE (bucket:CloudResource {uid: $bucket_uid, id: $bucket_uid, name: 'app-bucket', resource_type: 'aws_s3_bucket', account_id: $acct_a, scope_id: $scope_a})
		CREATE (bucketOther:CloudResource {uid: $bucket_other_uid, id: $bucket_other_uid, name: 'other-bucket', resource_type: 'aws_s3_bucket', account_id: $acct_b, scope_id: $scope_b})
		CREATE (wild:IAMWildcardScope {uid: $wild_uid, id: $wild_uid, account_id: $acct_a, scope_kind: 'service_wildcard', service: 's3', resource_pattern: 'arn:aws:s3:::*', scope_id: $scope_a})
		CREATE (sgTied:CloudResource {uid: $sg_tied_uid, id: $sg_tied_uid, name: 'tied-sg', resource_type: 'aws_ec2_security_group', account_id: $acct_a, region: 'us-east-1', scope_id: $scope_a})
		CREATE (sgOther:CloudResource {uid: $sg_other_uid, id: $sg_other_uid, name: 'other-sg', resource_type: 'aws_ec2_security_group', account_id: $acct_b, region: 'us-east-1', scope_id: $scope_b})
		CREATE (rOther:SecurityGroupRule {uid: $r_other_uid, id: $r_other_uid, name: 'ingress:tcp:22', direction: 'ingress', ip_protocol: 'tcp', from_port: 22, to_port: 22, source_kind: 'cidr_ipv4', is_internet: false})
		CREATE (eni)-[:AWS_ec2_network_interface_uses_security_group {scope_id: $scope_a, evidence_source: 'reducer/aws-relationships'}]->(sg)
		CREATE (sg)-[:ALLOWS_INGRESS {scope_id: $scope_a, evidence_source: 'reducer/secgroup'}]->(rpriv)
		CREATE (sg)-[:ALLOWS_INGRESS {scope_id: $scope_a, evidence_source: 'reducer/secgroup'}]->(rpub)
		CREATE (rpriv)-[:TO {scope_id: $scope_a, evidence_source: 'reducer/secgroup'}]->(cpriv)
		CREATE (rpriv)-[:TO {scope_id: $scope_a, evidence_source: 'reducer/secgroup'}]->(cpriv2)
		CREATE (rpriv)-[:TO {scope_id: $scope_a, evidence_source: 'reducer/secgroup'}]->(sgOther)
		CREATE (rpub)-[:TO {scope_id: $scope_a, evidence_source: 'reducer/secgroup'}]->(cpub)
		CREATE (sgTied)-[:TO {scope_id: $scope_a, evidence_source: 'reducer/secgroup'}]->(cpriv)
		CREATE (sgTied)-[:TO {scope_id: $scope_a, evidence_source: 'reducer/secgroup'}]->(cpriv2)
		CREATE (role)-[:CAN_PERFORM {actions: ['s3:GetObject'], action_count: 1, evaluation_scope: 'identity_policy', scope_id: $scope_a, evidence_source: 'reducer/iam-can-perform'}]->(bucket)
		CREATE (role)-[:CAN_PERFORM {actions: ['s3:GetObject'], action_count: 1, evaluation_scope: 'identity_policy', scope_id: $scope_a, evidence_source: 'reducer/iam-can-perform'}]->(bucketOther)
		CREATE (role)-[:CAN_PERFORM_BROAD {actions: ['s3:*'], action_count: 1, wildcard_tier: 'service_full', scope_id: $scope_a, evidence_source: 'reducer/iam-broad-grant'}]->(wild)
		CREATE (sgOther)-[:ALLOWS_INGRESS {scope_id: $scope_b, evidence_source: 'reducer/secgroup'}]->(rOther)
	`, map[string]any{
		"p":                p,
		"sg_uid":           sgUID,
		"sg_arn":           sgARN,
		"sg_rid":           sgResID,
		"eni_uid":          eniUID,
		"rpriv_uid":        rulePrivUID,
		"rpub_uid":         rulePubUID,
		"cpriv_uid":        cidrPrivUID,
		"cpriv2_uid":       cidrPriv2UID,
		"cpub_uid":         cidrPubUID,
		"role_uid":         roleUID,
		"bucket_uid":       bucketUID,
		"bucket_other_uid": bucketOtherUID,
		"wild_uid":         wildcardUID,
		"sg_tied_uid":      sgTiedUID,
		"sg_other_uid":     sgOtherUID,
		"r_other_uid":      ruleOtherUID,
		"acct_a":           acctA,
		"acct_b":           acctB,
		"scope_a":          scopeA,
		"scope_b":          scopeB,
	})

	scopedCtxA := ContextWithAuthContext(ctx, AuthContext{
		Mode:            AuthModeScoped,
		TenantID:        "tenant-a",
		AllowedScopeIDs: []string{scopeA},
	})
	accessA := querycontract.RepositoryAccessFilterFromContext(scopedCtxA)

	// 1. PROFILE all traversal and cloud-verb edge queries: zero AllNodesScan / NodeByLabelScan.
	type profileCheck struct {
		name   string
		cypher string
		params map[string]any
	}
	qAnchorUID, pAnchorUID := buildCloudResourceRelAnchorQuery("uid", sgUID, "", accessA)
	qAnchorARN, pAnchorARN := buildCloudResourceRelAnchorQuery("arn", sgARN, "", accessA)
	qAnchorRID, pAnchorRID := buildCloudResourceRelAnchorQuery("resource_id", sgResID, acctA, accessA)
	qRelBoth, pRelBoth := buildCloudResourceRelationshipsQuery(sgUID, cloudResourceRelFilter{ID: sgUID, Direction: "both", Limit: 50}, nil, accessA)
	qRuleEps, pRuleEps := buildCloudResourceRuleEndpointsQuery([]string{rulePrivUID, rulePubUID}, accessA)

	dynEntry, ok := resolveRelationshipVerbEntry("AWS_ec2_network_interface_uses_security_group")
	if !ok {
		t.Fatal("resolveRelationshipVerbEntry failed for dynamic AWS verb")
	}
	checks := []profileCheck{
		{"anchor_uid", qAnchorUID, pAnchorUID},
		{"anchor_arn", qAnchorARN, pAnchorARN},
		{"anchor_resource_id", qAnchorRID, pAnchorRID},
		{"relationships_both_scoped", qRelBoth, pRelBoth},
		{"rule_endpoints_scoped", qRuleEps, pRuleEps},
		{"edges_allows_ingress", relationshipEdgesCypher(relationshipVerbByName["ALLOWS_INGRESS"], accessA), accessA.GraphParams(map[string]any{"limit": 51})},
		{"edges_to", relationshipEdgesCypher(relationshipVerbByName["TO"], accessA), accessA.GraphParams(map[string]any{"limit": 51})},
		{"edges_can_perform", relationshipEdgesCypher(relationshipVerbByName["CAN_PERFORM"], accessA), accessA.GraphParams(map[string]any{"limit": 51})},
		{"edges_dynamic_aws", relationshipEdgesCypher(dynEntry, accessA), accessA.GraphParams(map[string]any{"limit": 51})},
	}
	for _, tc := range checks {
		ops := live.profileOps(ctx, t, tc.cypher, tc.params)
		if slices.Contains(ops, "AllNodesScan") || slices.Contains(ops, "NodeByLabelScan") {
			t.Fatalf("PROFILE %s used forbidden scan: ops=%v\ncypher:\n%s", tc.name, ops, tc.cypher)
		}
		t.Logf("PROFILE %-26s ops=%v", tc.name, ops)
	}

	mux := http.NewServeMux()
	(&InfraHandler{Neo4j: live.reader, Profile: ProfileProduction}).Mount(mux)

	// 2. SG traversal by URL-escaped ARN under Tenant A grant + private CIDR redaction.
	reqSG := httptest.NewRequest(http.MethodGet, "/api/v0/cloud/resources/"+url.PathEscape(sgARN)+"/relationships?direction=both&limit=50", nil).WithContext(scopedCtxA)
	reqSG.Header.Set("Accept", EnvelopeMIMEType)
	recSG := httptest.NewRecorder()
	mux.ServeHTTP(recSG, reqSG)
	if recSG.Code != http.StatusOK {
		t.Fatalf("SG relationships status = %d, want 200; body=%s", recSG.Code, recSG.Body.String())
	}
	bodySG := recSG.Body.String()
	for _, forbidden := range []string{"10.20.0.0/16", "10.30.0.0/16", cidrPrivUID, cidrPriv2UID, sgOtherUID} {
		if strings.Contains(bodySG, forbidden) {
			t.Fatalf("SG response leaked %q: %s", forbidden, bodySG)
		}
	}
	if !strings.Contains(bodySG, "0.0.0.0/0") || !strings.Contains(bodySG, querycontract.CIDRClassRFC1918) {
		t.Fatalf("SG response missing public CIDR or rfc1918 class: %s", bodySG)
	}
	var envSG ResponseEnvelope
	if err := json.Unmarshal(recSG.Body.Bytes(), &envSG); err != nil {
		t.Fatalf("unmarshal SG: %v", err)
	}
	if got := len(envSG.Data.(map[string]any)["relationships"].([]any)); got != 3 {
		t.Fatalf("SG relationships len = %d, want 3 (1 inbound ENI + 2 outbound ALLOWS_INGRESS)", got)
	}

	// 3. IAM role keyset pagination (limit=1 across CAN_PERFORM + CAN_PERFORM_BROAD).
	reqRole1 := httptest.NewRequest(http.MethodGet, "/api/v0/cloud/resources/"+url.PathEscape(roleUID)+"/relationships?direction=outbound&limit=1", nil).WithContext(scopedCtxA)
	reqRole1.Header.Set("Accept", EnvelopeMIMEType)
	recRole1 := httptest.NewRecorder()
	mux.ServeHTTP(recRole1, reqRole1)
	if recRole1.Code != http.StatusOK {
		t.Fatalf("role page 1 status = %d; body=%s", recRole1.Code, recRole1.Body.String())
	}
	var envR1 ResponseEnvelope
	_ = json.Unmarshal(recRole1.Body.Bytes(), &envR1)
	dataR1 := envR1.Data.(map[string]any)
	cursor1, _ := dataR1["next_cursor"].(string)
	if dataR1["truncated"] != true || cursor1 == "" {
		t.Fatalf("role page 1 expected truncated+next_cursor: %+v", dataR1)
	}
	reqRole2 := httptest.NewRequest(http.MethodGet, "/api/v0/cloud/resources/"+url.PathEscape(roleUID)+"/relationships?direction=outbound&limit=1&cursor="+url.QueryEscape(cursor1), nil).WithContext(scopedCtxA)
	reqRole2.Header.Set("Accept", EnvelopeMIMEType)
	recRole2 := httptest.NewRecorder()
	mux.ServeHTTP(recRole2, reqRole2)
	if recRole2.Code != http.StatusOK {
		t.Fatalf("role page 2 status = %d; body=%s", recRole2.Code, recRole2.Body.String())
	}
	var envR2 ResponseEnvelope
	_ = json.Unmarshal(recRole2.Body.Bytes(), &envR2)
	dataR2 := envR2.Data.(map[string]any)
	if dataR2["truncated"] != false || len(dataR2["relationships"].([]any)) != 1 {
		t.Fatalf("role page 2 unexpected: %+v", dataR2)
	}
	if strings.Contains(recRole1.Body.String(), bucketOtherUID) || strings.Contains(recRole2.Body.String(), bucketOtherUID) {
		t.Fatalf("role traversal leaked cross-tenant bucket %s", bucketOtherUID)
	}

	// 3b. Same-key tied private CidrBlock peers (limit=1) paginate without drops or cursor leaks.
	tiedCount := 0
	var tiedCursor string
	for page := 1; page <= 3; page++ {
		target := "/api/v0/cloud/resources/" + url.PathEscape(sgTiedUID) + "/relationships?direction=outbound&limit=1"
		if tiedCursor != "" {
			target += "&cursor=" + url.QueryEscape(tiedCursor)
		}
		req := httptest.NewRequest(http.MethodGet, target, nil).WithContext(scopedCtxA)
		req.Header.Set("Accept", EnvelopeMIMEType)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("tied page %d status = %d; body=%s", page, rec.Code, rec.Body.String())
		}
		var env ResponseEnvelope
		_ = json.Unmarshal(rec.Body.Bytes(), &env)
		data := env.Data.(map[string]any)
		tiedCount += len(data["relationships"].([]any))
		next, _ := data["next_cursor"].(string)
		if next != "" {
			raw, err := base64.RawURLEncoding.DecodeString(next)
			if err != nil {
				t.Fatalf("decode tied cursor: %v", err)
			}
			for _, forbidden := range []string{"10.20.0.0/16", "10.30.0.0/16", cidrPrivUID, cidrPriv2UID} {
				if strings.Contains(string(raw), forbidden) {
					t.Fatalf("tied cursor leaked %q: %s", forbidden, string(raw))
				}
			}
		}
		tiedCursor = next
		if data["truncated"] != true {
			break
		}
	}
	if tiedCount != 2 {
		t.Fatalf("tied private CidrBlock pagination returned %d rows, want 2", tiedCount)
	}

	// 4. Scoped 404-masking: Tenant A cannot see Tenant B's SG or cross-linked bucket anchor.
	for _, crossTenantUID := range []string{sgOtherUID, bucketOtherUID} {
		reqOther := httptest.NewRequest(http.MethodGet, "/api/v0/cloud/resources/"+url.PathEscape(crossTenantUID)+"/relationships", nil).WithContext(scopedCtxA)
		recOther := httptest.NewRecorder()
		mux.ServeHTTP(recOther, reqOther)
		if recOther.Code != http.StatusNotFound {
			t.Fatalf("out-of-grant anchor %s status = %d, want 404; body=%s", crossTenantUID, recOther.Code, recOther.Body.String())
		}
	}

	// 5. list_relationship_edges for ALLOWS_INGRESS, TO, CAN_PERFORM, and dynamic AWS_* under Tenant A scope.
	for _, tc := range []struct {
		verb      string
		wantCount int
	}{
		{"allows_ingress", 2},
		{"to", 3},
		{"can_perform", 1},
		{"aws_ec2_network_interface_uses_security_group", 1},
	} {
		payload, _ := json.Marshal(map[string]any{"verb": tc.verb, "limit": 50})
		req := httptest.NewRequest(http.MethodPost, "/api/v0/relationships/edges", bytes.NewReader(payload)).WithContext(scopedCtxA)
		req.Header.Set("Accept", EnvelopeMIMEType)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("edges(%s) status = %d, want 200; body=%s", tc.verb, rec.Code, rec.Body.String())
		}
		for _, forbidden := range []string{sgOtherUID, bucketOtherUID, "10.20.0.0/16", "10.30.0.0/16", cidrPrivUID, cidrPriv2UID} {
			if strings.Contains(rec.Body.String(), forbidden) {
				t.Fatalf("edges(%s) leaked %q: %s", tc.verb, forbidden, rec.Body.String())
			}
		}
		var env ResponseEnvelope
		_ = json.Unmarshal(rec.Body.Bytes(), &env)
		edges := env.Data.(map[string]any)["edges"].([]any)
		if len(edges) != tc.wantCount {
			t.Fatalf("edges(%s) len = %d, want %d; body=%s", tc.verb, len(edges), tc.wantCount, rec.Body.String())
		}
	}

	// 5b. TO limit=1 pagination against live Neo4j: all 3 authorized TO edges, zero CIDR/uid leaks in cursor.
	toEdgesTotal := 0
	var toCursor string
	for page := 1; page <= 4; page++ {
		bodyMap := map[string]any{"verb": "TO", "limit": 1}
		if toCursor != "" {
			bodyMap["cursor"] = toCursor
		}
		payload, _ := json.Marshal(bodyMap)
		req := httptest.NewRequest(http.MethodPost, "/api/v0/relationships/edges", bytes.NewReader(payload)).WithContext(scopedCtxA)
		req.Header.Set("Accept", EnvelopeMIMEType)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("TO page %d status = %d; body=%s", page, rec.Code, rec.Body.String())
		}
		var env ResponseEnvelope
		_ = json.Unmarshal(rec.Body.Bytes(), &env)
		data := env.Data.(map[string]any)
		toEdgesTotal += len(data["edges"].([]any))
		next, _ := data["next_cursor"].(string)
		if next != "" {
			raw, err := base64.RawURLEncoding.DecodeString(next)
			if err != nil {
				t.Fatalf("decode TO cursor: %v", err)
			}
			for _, forbidden := range []string{"10.20.0.0/16", "10.30.0.0/16", cidrPrivUID, cidrPriv2UID, sgOtherUID} {
				if strings.Contains(string(raw), forbidden) {
					t.Fatalf("TO cursor leaked %q: %s", forbidden, string(raw))
				}
			}
		}
		toCursor = next
		if data["truncated"] != true {
			break
		}
	}
	if toEdgesTotal != 3 {
		t.Fatalf("TO limit=1 pagination returned %d edges, want 3", toEdgesTotal)
	}
}

type cloudRelNeo4jLive struct {
	driver   neo4jdriver.DriverWithContext
	database string
	reader   *Neo4jReader
}

func openCloudRelNeo4jLive(t *testing.T) *cloudRelNeo4jLive {
	t.Helper()
	if backend := strings.TrimSpace(os.Getenv("ESHU_LIVE_GRAPH_BACKEND")); backend != "" && backend != "neo4j" {
		t.Fatalf("cloud resource relationships live proof requires neo4j backend, got %q", backend)
	}
	uri := strings.TrimSpace(os.Getenv("ESHU_NEO4J_URI"))
	if uri == "" {
		t.Fatal("ESHU_NEO4J_URI is required")
	}
	auth := neo4jdriver.NoAuth()
	if user := strings.TrimSpace(os.Getenv("ESHU_NEO4J_USERNAME")); user != "" {
		auth = neo4jdriver.BasicAuth(user, os.Getenv("ESHU_NEO4J_PASSWORD"), "")
	}
	database := strings.TrimSpace(os.Getenv("ESHU_NEO4J_DATABASE"))
	if database == "" {
		database = strings.TrimSpace(os.Getenv("ESHU_LIVE_GRAPH_DATABASE"))
	}
	if database == "" {
		database = "neo4j"
	}
	driver, err := neo4jdriver.NewDriverWithContext(uri, auth)
	if err != nil {
		t.Fatalf("open Neo4j driver: %v", err)
	}
	t.Cleanup(func() { _ = driver.Close(context.Background()) })
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := driver.VerifyConnectivity(ctx); err != nil {
		t.Fatalf("verify Neo4j connectivity: %v", err)
	}
	return &cloudRelNeo4jLive{driver: driver, database: database, reader: NewNeo4jReader(driver, database)}
}

func ensureCloudRelSchema(ctx context.Context, t *testing.T, live *cloudRelNeo4jLive) {
	t.Helper()
	stmts, err := graph.SchemaStatementsForBackend("neo4j")
	if err != nil {
		t.Fatalf("SchemaStatementsForBackend(neo4j): %v", err)
	}
	for _, stmt := range stmts {
		if strings.Contains(stmt, "CloudResource") ||
			strings.Contains(stmt, "SecurityGroupRule") ||
			strings.Contains(stmt, "CidrBlock") ||
			strings.Contains(stmt, "PrefixList") ||
			strings.Contains(stmt, "IAMWildcardScope") {
			live.mustWrite(ctx, t, stmt, nil)
		}
	}
	live.mustWrite(ctx, t, "CALL db.awaitIndexes(300)", nil)
}

func (l *cloudRelNeo4jLive) mustWrite(ctx context.Context, t *testing.T, cypher string, params map[string]any) {
	t.Helper()
	session := l.driver.NewSession(ctx, neo4jdriver.SessionConfig{AccessMode: neo4jdriver.AccessModeWrite, DatabaseName: l.database})
	defer func() { _ = session.Close(context.Background()) }()
	res, err := session.Run(ctx, cypher, params, neo4jdriver.WithTxTimeout(30*time.Second))
	if err != nil {
		t.Fatalf("write cypher failed: %v\n%s", err, cypher)
	}
	if _, err := res.Consume(ctx); err != nil {
		t.Fatalf("consume write cypher failed: %v\n%s", err, cypher)
	}
}

func (l *cloudRelNeo4jLive) profileOps(ctx context.Context, t *testing.T, cypher string, params map[string]any) []string {
	t.Helper()
	session := l.driver.NewSession(ctx, neo4jdriver.SessionConfig{AccessMode: neo4jdriver.AccessModeRead, DatabaseName: l.database})
	defer func() { _ = session.Close(context.Background()) }()
	res, err := session.Run(ctx, "PROFILE "+cypher, params, neo4jdriver.WithTxTimeout(30*time.Second))
	if err != nil {
		t.Fatalf("PROFILE failed: %v\n%s", err, cypher)
	}
	summary, err := res.Consume(ctx)
	if err != nil {
		t.Fatalf("PROFILE consume failed: %v\n%s", err, cypher)
	}
	var ops []string
	var walk func(neo4jdriver.ProfiledPlan)
	walk = func(plan neo4jdriver.ProfiledPlan) {
		if plan == nil {
			return
		}
		op, _, _ := strings.Cut(plan.Operator(), "@")
		ops = append(ops, op)
		for _, child := range plan.Children() {
			walk(child)
		}
	}
	walk(summary.Profile())
	return ops
}
