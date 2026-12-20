// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

type fakeCloudResourceRelGraph struct {
	anchorByProp map[string][]map[string]any
	edgeRows     []map[string]any
	ruleEndRows  []map[string]any
	calls        []struct {
		cypher string
		params map[string]any
	}
}

func (f *fakeCloudResourceRelGraph) RunSingle(context.Context, string, map[string]any) (map[string]any, error) {
	return nil, nil
}

func (f *fakeCloudResourceRelGraph) Run(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	f.calls = append(f.calls, struct {
		cypher string
		params map[string]any
	}{cypher: cypher, params: params})

	switch {
	case strings.Contains(cypher, "UNWIND $rule_uids"):
		return f.ruleEndRows, nil
	case strings.Contains(cypher, "MATCH (n:CloudResource {uid: $id})"):
		return f.anchorByProp["uid"], nil
	case strings.Contains(cypher, "MATCH (n:CloudResource {arn: $id})"):
		return f.anchorByProp["arn"], nil
	case strings.Contains(cypher, "MATCH (n:CloudResource {resource_id: $id})"):
		return f.anchorByProp["resource_id"], nil
	default:
		limit, _ := params["limit"].(int)
		if limit > 0 && len(f.edgeRows) > limit {
			return f.edgeRows[:limit], nil
		}
		return f.edgeRows, nil
	}
}

func TestListCloudResourceRelationshipsSGAndIAMTraversal(t *testing.T) {
	t.Parallel()

	sgUID := "aws:111122223333:us-east-1:aws_ec2_security_group:sg-app"
	sgARN := "arn:aws:ec2:us-east-1:111122223333:security-group/sg-app"
	rulePrivUID := "rule:ingress:tcp:5432:priv"
	rulePubUID := "rule:ingress:tcp:443:pub"

	graph := &fakeCloudResourceRelGraph{
		anchorByProp: map[string][]map[string]any{
			"arn": {{
				"uid":           sgUID,
				"name":          "app-sg",
				"resource_type": "aws_ec2_security_group",
				"account_id":    "111122223333",
				"region":        "us-east-1",
				"arn":           sgARN,
			}},
		},
		edgeRows: []map[string]any{
			{
				"direction":          "inbound",
				"relationship_type":  "AWS_ec2_network_interface_uses_security_group",
				"peer_key":           "aws:111122223333:us-east-1:aws_ec2_network_interface:eni-1",
				"peer_uid":           "aws:111122223333:us-east-1:aws_ec2_network_interface:eni-1",
				"peer_name":          "eni-1",
				"peer_resource_type": "aws_ec2_network_interface",
				"peer_account_id":    "111122223333",
				"peer_region":        "us-east-1",
				"peer_labels":        []any{"CloudResource"},
				"evidence_source":    "reducer/aws-relationships",
			},
			{
				"direction":         "outbound",
				"relationship_type": "ALLOWS_INGRESS",
				"peer_key":          rulePrivUID,
				"peer_uid":          rulePrivUID,
				"peer_name":         "ingress:tcp:5432",
				"peer_labels":       []any{"SecurityGroupRule"},
				"rule_direction":    "ingress",
				"rule_ip_protocol":  "tcp",
				"rule_from_port":    int64(5432),
				"rule_to_port":      int64(5432),
				"rule_source_kind":  "cidr_ipv4",
				"rule_is_internet":  false,
				"evidence_source":   "reducer/secgroup",
			},
			{
				"direction":         "outbound",
				"relationship_type": "ALLOWS_INGRESS",
				"peer_key":          rulePubUID,
				"peer_uid":          rulePubUID,
				"peer_name":         "ingress:tcp:443",
				"peer_labels":       []any{"SecurityGroupRule"},
				"rule_direction":    "ingress",
				"rule_ip_protocol":  "tcp",
				"rule_from_port":    int64(443),
				"rule_to_port":      int64(443),
				"rule_source_kind":  "cidr_ipv4",
				"rule_is_internet":  true,
				"evidence_source":   "reducer/secgroup",
			},
		},
		ruleEndRows: []map[string]any{
			{
				"rule_uid":          rulePrivUID,
				"endpoint_labels":   []any{"CidrBlock"},
				"endpoint_uid":      "cidr:secret-sha256-private-10-0-0-0",
				"endpoint_cidr":     "10.0.0.0/8",
				"endpoint_addr_fam": "ipv4",
			},
			{
				"rule_uid":          rulePubUID,
				"endpoint_labels":   []any{"CidrBlock"},
				"endpoint_uid":      "cidr:pub-sha256-0-0-0-0",
				"endpoint_cidr":     "0.0.0.0/0",
				"endpoint_addr_fam": "ipv4",
			},
		},
	}

	mux := http.NewServeMux()
	handler := &InfraHandler{Neo4j: graph, Profile: ProfileProduction}
	handler.Mount(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/cloud/resources/"+url.PathEscape(sgARN)+"/relationships?direction=both&limit=10", nil)
	req.Header.Set("Accept", EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	rawBody := rec.Body.String()
	if strings.Contains(rawBody, "10.0.0.0/8") || strings.Contains(rawBody, "cidr:secret-sha256-private-10-0-0-0") {
		t.Fatalf("response leaked private CIDR or redacted CidrBlock.uid: %s", rawBody)
	}
	if !strings.Contains(rawBody, "0.0.0.0/0") || !strings.Contains(rawBody, querycontract.CIDRClassRFC1918) {
		t.Fatalf("response missing public CIDR or rfc1918 exposure_class: %s", rawBody)
	}

	var env ResponseEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	data := env.Data.(map[string]any)
	rels := data["relationships"].([]any)
	if len(rels) != 3 {
		t.Fatalf("relationships len = %d, want 3", len(rels))
	}
	// Inbound edge has peer as source and anchor as target.
	inbound := rels[0].(map[string]any)
	if inbound["direction"] != "inbound" {
		t.Fatalf("rels[0].direction = %v, want inbound", inbound["direction"])
	}
	if inbound["source"].(map[string]any)["uid"] != "aws:111122223333:us-east-1:aws_ec2_network_interface:eni-1" {
		t.Fatalf("inbound source unexpected: %+v", inbound["source"])
	}
	if inbound["target"].(map[string]any)["uid"] != sgUID {
		t.Fatalf("inbound target unexpected: %+v", inbound["target"])
	}
	// Outbound edge has anchor as source and SecurityGroupRule as target.
	outboundPriv := rels[1].(map[string]any)
	if outboundPriv["direction"] != "outbound" || outboundPriv["relationship_type"] != "ALLOWS_INGRESS" {
		t.Fatalf("rels[1] unexpected: %+v", outboundPriv)
	}
	if outboundPriv["source"].(map[string]any)["uid"] != sgUID {
		t.Fatalf("outbound source unexpected: %+v", outboundPriv["source"])
	}
}

func TestListCloudResourceRelationshipsIAMCanPerformAndPagination(t *testing.T) {
	t.Parallel()

	roleUID := "aws:111122223333:global:aws_iam_role:app-role"
	graph := &fakeCloudResourceRelGraph{
		anchorByProp: map[string][]map[string]any{
			"uid": {{
				"uid":           roleUID,
				"name":          "app-role",
				"resource_type": "aws_iam_role",
				"account_id":    "111122223333",
			}},
		},
		edgeRows: []map[string]any{
			{
				"direction":          "outbound",
				"relationship_type":  "CAN_PERFORM",
				"peer_key":           "bucket-a",
				"peer_uid":           "bucket-a",
				"peer_name":          "data-a",
				"peer_resource_type": "aws_s3_bucket",
				"peer_account_id":    "111122223333",
				"peer_labels":        []any{"CloudResource"},
				"actions":            []any{"s3:GetObject"},
				"action_count":       int64(1),
				"evaluation_scope":   "identity_policy",
			},
			{
				"direction":          "outbound",
				"relationship_type":  "CAN_PERFORM",
				"peer_key":           "bucket-b",
				"peer_uid":           "bucket-b",
				"peer_name":          "data-b",
				"peer_resource_type": "aws_s3_bucket",
				"peer_account_id":    "111122223333",
				"peer_labels":        []any{"CloudResource"},
				"actions":            []any{"s3:PutObject"},
				"action_count":       int64(1),
				"evaluation_scope":   "identity_policy",
			},
		},
	}

	mux := http.NewServeMux()
	handler := &InfraHandler{Neo4j: graph, Profile: ProfileProduction}
	handler.Mount(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/cloud/resources/"+url.PathEscape(roleUID)+"/relationships?direction=outbound&relationship_type=CAN_PERFORM&limit=1", nil)
	req.Header.Set("Accept", EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var env ResponseEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	data := env.Data.(map[string]any)
	if data["truncated"] != true || data["has_more"] != true {
		t.Fatalf("expected truncated/has_more=true, got %+v", data)
	}
	nextCursor, _ := data["next_cursor"].(string)
	if nextCursor == "" {
		t.Fatal("expected non-empty next_cursor")
	}

	// Using next_cursor with mismatched direction must fail with 400.
	badReq := httptest.NewRequest(http.MethodGet, "/api/v0/cloud/resources/"+url.PathEscape(roleUID)+"/relationships?direction=inbound&relationship_type=CAN_PERFORM&limit=1&cursor="+url.QueryEscape(nextCursor), nil)
	badRec := httptest.NewRecorder()
	mux.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("mismatched cursor status = %d, want 400; body=%s", badRec.Code, badRec.Body.String())
	}

	// Using next_cursor with matching filters passes cursor predicates to Cypher.
	page2Req := httptest.NewRequest(http.MethodGet, "/api/v0/cloud/resources/"+url.PathEscape(roleUID)+"/relationships?direction=outbound&relationship_type=CAN_PERFORM&limit=1&cursor="+url.QueryEscape(nextCursor), nil)
	page2Rec := httptest.NewRecorder()
	mux.ServeHTTP(page2Rec, page2Req)
	if page2Rec.Code != http.StatusOK {
		t.Fatalf("page2 status = %d, want 200; body=%s", page2Rec.Code, page2Rec.Body.String())
	}
	lastCall := graph.calls[len(graph.calls)-1]
	if lastCall.params["cursor_rel_type"] != "CAN_PERFORM" || lastCall.params["cursor_peer_key"] != "bucket-a" {
		t.Fatalf("page2 cursor params unexpected: %+v", lastCall.params)
	}
}

func TestListCloudResourceRelationshipsScopeIsolationAndEmptyGrant(t *testing.T) {
	t.Parallel()

	t.Run("empty grant short-circuits with 404 and zero Neo4j calls", func(t *testing.T) {
		graph := &fakeCloudResourceRelGraph{}
		mux := http.NewServeMux()
		(&InfraHandler{Neo4j: graph, Profile: ProfileProduction}).Mount(mux)

		req := httptest.NewRequest(http.MethodGet, "/api/v0/cloud/resources/sg-1/relationships", nil)
		req = req.WithContext(ContextWithAuthContext(req.Context(), AuthContext{
			Mode:     AuthModeScoped,
			TenantID: "tenant-empty",
		}))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404; body=%s", rec.Code, rec.Body.String())
		}
		if len(graph.calls) != 0 {
			t.Fatalf("graph calls = %d, want 0 for empty grant", len(graph.calls))
		}
	})

	t.Run("scoped caller binds r.scope_id and peer.scope_id", func(t *testing.T) {
		uid := "aws:111122223333:us-east-1:aws_ec2_security_group:sg-tenant-a"
		graph := &fakeCloudResourceRelGraph{
			anchorByProp: map[string][]map[string]any{
				"uid": {{"uid": uid, "name": "sg-a", "resource_type": "aws_ec2_security_group", "account_id": "111122223333"}},
			},
			edgeRows: []map[string]any{},
		}
		mux := http.NewServeMux()
		(&InfraHandler{Neo4j: graph, Profile: ProfileProduction}).Mount(mux)

		req := httptest.NewRequest(http.MethodGet, "/api/v0/cloud/resources/"+url.PathEscape(uid)+"/relationships", nil)
		req = req.WithContext(ContextWithAuthContext(req.Context(), AuthContext{
			Mode:            AuthModeScoped,
			TenantID:        "tenant-a",
			AllowedScopeIDs: []string{"aws:111122223333:us-east-1"},
		}))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		if len(graph.calls) < 2 {
			t.Fatalf("expected anchor + traversal calls, got %d", len(graph.calls))
		}
		traversalCypher := graph.calls[1].cypher
		if !strings.Contains(traversalCypher, "r.scope_id IN $allowed_scope_ids") || !strings.Contains(traversalCypher, "peer.scope_id IN $allowed_scope_ids") {
			t.Fatalf("scoped traversal cypher must bind r.scope_id and peer.scope_id:\n%s", traversalCypher)
		}
	})

	t.Run("validation rejects bad direction and limit over 200", func(t *testing.T) {
		graph := &fakeCloudResourceRelGraph{}
		mux := http.NewServeMux()
		(&InfraHandler{Neo4j: graph, Profile: ProfileProduction}).Mount(mux)

		for _, target := range []string{
			"/api/v0/cloud/resources/sg-1/relationships?direction=sideways",
			"/api/v0/cloud/resources/sg-1/relationships?limit=201",
			"/api/v0/cloud/resources/sg-1/relationships?limit=0",
		} {
			req := httptest.NewRequest(http.MethodGet, target, nil)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("%s status = %d, want 400; body=%s", target, rec.Code, rec.Body.String())
			}
		}
	})
}
