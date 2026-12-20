// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

func TestRelationshipVerbCatalogRegistersStaticCloudVerbs(t *testing.T) {
	t.Parallel()

	wantStatic := []struct {
		verb        string
		sourceLabel string
	}{
		{verb: "ALLOWS_INGRESS", sourceLabel: "CloudResource"},
		{verb: "ALLOWS_EGRESS", sourceLabel: "CloudResource"},
		{verb: "TO", sourceLabel: "SecurityGroupRule"},
		{verb: "CAN_PERFORM", sourceLabel: "CloudResource"},
		{verb: "CAN_PERFORM_BROAD", sourceLabel: "CloudResource"},
		{verb: "CAN_ASSUME", sourceLabel: "CloudResource"},
		{verb: "CAN_ESCALATE_TO", sourceLabel: "CloudResource"},
		{verb: "CAN_REACH_LATERALLY", sourceLabel: "CloudResource"},
		{verb: "USES_PROFILE", sourceLabel: "CloudResource"},
		{verb: "HAS_ROLE", sourceLabel: "CloudResource"},
	}

	for _, tc := range wantStatic {
		entry, ok := relationshipVerbByName[tc.verb]
		if !ok {
			t.Fatalf("static cloud verb %q missing from relationshipVerbByName", tc.verb)
		}
		if entry.sourceLabel != tc.sourceLabel || entry.sourceProperty != "uid" {
			t.Fatalf("%s anchor = (%s, %s), want (%s, uid)", tc.verb, entry.sourceLabel, entry.sourceProperty, tc.sourceLabel)
		}
		if !entry.edgeScopeAttributable {
			t.Fatalf("%s must have edgeScopeAttributable=true", tc.verb)
		}
		if querycontract.RelationshipVerbTargetAttributable(tc.verb) {
			t.Fatalf("%s must be target-unattributable in querycontract", tc.verb)
		}
	}

	if _, ok := relationshipVerbByName["EXPOSED_VIA"]; ok {
		t.Fatal("EXPOSED_VIA must be excluded from relationshipVerbCatalog in v1")
	}
}

func TestGetRelationshipEdgesAcceptsCloudStaticAndDynamicAWSVerbs(t *testing.T) {
	t.Parallel()

	scopedAuth := AuthContext{
		Mode:            AuthModeScoped,
		TenantID:        "tenant-a",
		AllowedScopeIDs: []string{"aws:111122223333:us-east-1"},
	}

	t.Run("static cloud verbs case-insensitive", func(t *testing.T) {
		for _, input := range []string{"allows_ingress", "ALLOWS_EGRESS", "to", "can_perform", "CAN_ASSUME"} {
			canonical := strings.ToUpper(input)
			reader := &fakeRelationshipsGraphReader{
				edgesByVerb: map[string][]map[string]any{
					canonical: {
						{"source_id": "sg-1", "source_name": "app-sg", "target_id": "rule-1", "target_name": "ingress:tcp:443"},
					},
				},
			}
			handler := &InfraHandler{Neo4j: reader, Profile: ProfileProduction}
			body, _ := json.Marshal(map[string]any{"verb": input})
			req := httptest.NewRequest(http.MethodPost, "/api/v0/relationships/edges", bytes.NewReader(body))
			req = req.WithContext(ContextWithAuthContext(req.Context(), scopedAuth))
			req.Header.Set("Accept", EnvelopeMIMEType)
			rec := httptest.NewRecorder()

			handler.getRelationshipEdges(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("%s status = %d, want 200; body=%s", input, rec.Code, rec.Body.String())
			}
			if !strings.Contains(reader.lastCypher, "r.scope_id IN $allowed_scope_ids") {
				t.Fatalf("%s scoped cypher must bind r.scope_id: %s", input, reader.lastCypher)
			}
		}
	})

	t.Run("dynamic AWS_* verb accepted and NOT added to static catalog", func(t *testing.T) {
		const canonicalVerb = "AWS_ec2_network_interface_uses_security_group"
		if _, inStatic := relationshipVerbByName[strings.ToUpper(canonicalVerb)]; inStatic {
			t.Fatalf("%s must not be in static relationshipVerbCatalog", canonicalVerb)
		}

		reader := &recordingDynamicEdgeReader{
			rows: []map[string]any{
				{
					"source_id":         "eni-1",
					"source_name":       "eni-1",
					"target_id":         "sg-1",
					"target_name":       "app-sg",
					"source_node_label": "CloudResource",
					"target_node_label": "CloudResource",
				},
			},
		}
		handler := &InfraHandler{Neo4j: reader, Profile: ProfileProduction}
		body, _ := json.Marshal(map[string]any{"verb": strings.ToLower(canonicalVerb)})
		req := httptest.NewRequest(http.MethodPost, "/api/v0/relationships/edges", bytes.NewReader(body))
		req = req.WithContext(ContextWithAuthContext(req.Context(), scopedAuth))
		req.Header.Set("Accept", EnvelopeMIMEType)
		rec := httptest.NewRecorder()

		handler.getRelationshipEdges(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		if !strings.Contains(reader.lastCypher, "MATCH (s:CloudResource)-[r:"+canonicalVerb+"]->(t)") {
			t.Fatalf("cypher did not anchor on CloudResource with canonical verb: %s", reader.lastCypher)
		}
		if !strings.Contains(reader.lastCypher, "r.scope_id IN $allowed_scope_ids") {
			t.Fatalf("dynamic AWS_* verb scoped cypher must bind r.scope_id: %s", reader.lastCypher)
		}
		var env ResponseEnvelope
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		data := env.Data.(map[string]any)
		if got := data["verb"]; got != canonicalVerb {
			t.Fatalf("verb = %v, want %q", got, canonicalVerb)
		}
	})

	t.Run("unknown AWS_* verb and EXPOSED_VIA return 400", func(t *testing.T) {
		handler := &InfraHandler{Neo4j: &recordingDynamicEdgeReader{}, Profile: ProfileProduction}
		for _, badVerb := range []string{"AWS_does_not_exist", "EXPOSED_VIA"} {
			body, _ := json.Marshal(map[string]any{"verb": badVerb})
			req := httptest.NewRequest(http.MethodPost, "/api/v0/relationships/edges", bytes.NewReader(body))
			rec := httptest.NewRecorder()
			handler.getRelationshipEdges(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("%s status = %d, want 400; body=%s", badVerb, rec.Code, rec.Body.String())
			}
		}
	})

	t.Run("TO edge redacts private CidrBlock uid and raw cidr while preserving public cidr", func(t *testing.T) {
		reader := &recordingDynamicEdgeReader{
			rows: []map[string]any{
				{
					"source_id":         "rule:priv",
					"source_name":       "ingress:tcp:5432",
					"target_id":         "cidr:secret-hash-10-0-0-0",
					"target_name":       "cidr:secret-hash-10-0-0-0",
					"target_node_label": "CidrBlock",
					"target_cidr":       "10.0.0.0/8",
				},
				{
					"source_id":         "rule:pub",
					"source_name":       "ingress:tcp:443",
					"target_id":         "cidr:public-hash",
					"target_name":       "cidr:public-hash",
					"target_node_label": "CidrBlock",
					"target_cidr":       "0.0.0.0/0",
				},
			},
		}
		handler := &InfraHandler{Neo4j: reader, Profile: ProfileProduction}
		body, _ := json.Marshal(map[string]any{"verb": "TO"})
		req := httptest.NewRequest(http.MethodPost, "/api/v0/relationships/edges", bytes.NewReader(body))
		req.Header.Set("Accept", EnvelopeMIMEType)
		rec := httptest.NewRecorder()
		handler.getRelationshipEdges(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), "10.0.0.0/8") || strings.Contains(rec.Body.String(), "cidr:secret-hash-10-0-0-0") {
			t.Fatalf("response leaked private CIDR or CidrBlock.uid: %s", rec.Body.String())
		}
		var env ResponseEnvelope
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		edges := env.Data.(map[string]any)["edges"].([]any)
		priv := edges[0].(map[string]any)
		if priv["target_id"] != "" || priv["target_name"] != querycontract.CIDRClassRFC1918 {
			t.Fatalf("private cidr edge = %+v, want redacted target_id='' and target_name=rfc1918", priv)
		}
		pub := edges[1].(map[string]any)
		if pub["target_name"] != "0.0.0.0/0" {
			t.Fatalf("public cidr edge = %+v, want target_name=0.0.0.0/0", pub)
		}
	})
	t.Run("TO limit=1 pagination uses leak-safe cursor target key without leaking CidrBlock uid or CIDR", func(t *testing.T) {
		entry := relationshipVerbByName["TO"]
		targetExpr := targetCursorKeyExpr(entry)
		if !strings.Contains(targetExpr, "'CidrBlock' IN labels(t)") || !strings.Contains(targetExpr, "elementId(r)") {
			t.Fatalf("TO targetCursorKeyExpr must guard CidrBlock with elementId(r), got: %s", targetExpr)
		}

		allRows := []map[string]any{
			{
				"cursor_source_key": "rule:priv-multi",
				"cursor_target_key": "cidr:ipv4:5:db:101",
				"source_id":         "rule:priv-multi",
				"source_name":       "ingress:tcp:5432",
				"target_id":         "cidr:secret-hash-10-10",
				"target_name":       "cidr:secret-hash-10-10",
				"target_node_label": "CidrBlock",
				"target_cidr":       "10.10.0.0/16",
			},
			{
				"cursor_source_key": "rule:priv-multi",
				"cursor_target_key": "cidr:ipv4:5:db:102",
				"source_id":         "rule:priv-multi",
				"source_name":       "ingress:tcp:5432",
				"target_id":         "cidr:secret-hash-10-20",
				"target_name":       "cidr:secret-hash-10-20",
				"target_node_label": "CidrBlock",
				"target_cidr":       "10.20.0.0/16",
			},
		}
		reader := &cursorSimulatingTOEdgeReader{rows: allRows}
		handler := &InfraHandler{Neo4j: reader, Profile: ProfileProduction}

		body1, _ := json.Marshal(map[string]any{"verb": "TO", "limit": 1})
		req1 := httptest.NewRequest(http.MethodPost, "/api/v0/relationships/edges", bytes.NewReader(body1))
		req1.Header.Set("Accept", EnvelopeMIMEType)
		rec1 := httptest.NewRecorder()
		handler.getRelationshipEdges(rec1, req1)
		if rec1.Code != http.StatusOK {
			t.Fatalf("page 1 status = %d, want 200; body=%s", rec1.Code, rec1.Body.String())
		}
		var env1 ResponseEnvelope
		if err := json.Unmarshal(rec1.Body.Bytes(), &env1); err != nil {
			t.Fatalf("unmarshal page 1: %v", err)
		}
		data1 := env1.Data.(map[string]any)
		nextCursor, _ := data1["next_cursor"].(string)
		if data1["truncated"] != true || nextCursor == "" {
			t.Fatalf("page 1 expected truncated=true and non-empty next_cursor: %+v", data1)
		}
		decodedCursor, err := base64.RawURLEncoding.DecodeString(nextCursor)
		if err != nil {
			t.Fatalf("decode next_cursor: %v", err)
		}
		cursorJSON := string(decodedCursor)
		for _, forbidden := range []string{"cidr:secret-hash-10-10", "cidr:secret-hash-10-20", "10.10.0.0/16", "10.20.0.0/16"} {
			if strings.Contains(cursorJSON, forbidden) {
				t.Fatalf("next_cursor leaked %q: %s", forbidden, cursorJSON)
			}
		}

		body2, _ := json.Marshal(map[string]any{"verb": "TO", "limit": 1, "cursor": nextCursor})
		req2 := httptest.NewRequest(http.MethodPost, "/api/v0/relationships/edges", bytes.NewReader(body2))
		req2.Header.Set("Accept", EnvelopeMIMEType)
		rec2 := httptest.NewRecorder()
		handler.getRelationshipEdges(rec2, req2)
		if rec2.Code != http.StatusOK {
			t.Fatalf("page 2 status = %d, want 200; body=%s", rec2.Code, rec2.Body.String())
		}
		var env2 ResponseEnvelope
		if err := json.Unmarshal(rec2.Body.Bytes(), &env2); err != nil {
			t.Fatalf("unmarshal page 2: %v", err)
		}
		data2 := env2.Data.(map[string]any)
		edges2 := data2["edges"].([]any)
		if data2["truncated"] != false || len(edges2) != 1 {
			t.Fatalf("page 2 expected truncated=false and 1 edge, got %+v", data2)
		}
		if strings.Contains(rec2.Body.String(), "10.20.0.0/16") || strings.Contains(rec2.Body.String(), "cidr:secret-hash-10-20") {
			t.Fatalf("page 2 leaked private CIDR or uid: %s", rec2.Body.String())
		}
	})
}

type cursorSimulatingTOEdgeReader struct {
	rows []map[string]any
}

func (r *cursorSimulatingTOEdgeReader) RunSingle(_ context.Context, _ string, _ map[string]any) (map[string]any, error) {
	return nil, nil
}

func (r *cursorSimulatingTOEdgeReader) Run(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	cursorSrc, _ := params["cursor_source"].(string)
	cursorTgt, _ := params["cursor_target"].(string)
	hasCursor := strings.Contains(cypher, "$cursor_target")
	limit, _ := params["limit"].(int)

	out := make([]map[string]any, 0, len(r.rows))
	for _, row := range r.rows {
		src := StringVal(row, "cursor_source_key")
		tgt := StringVal(row, "cursor_target_key")
		if hasCursor && (src < cursorSrc || (src == cursorSrc && tgt <= cursorTgt)) {
			continue
		}
		out = append(out, row)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

type recordingDynamicEdgeReader struct {
	rows       []map[string]any
	lastCypher string
	lastParams map[string]any
}

func (r *recordingDynamicEdgeReader) RunSingle(_ context.Context, _ string, _ map[string]any) (map[string]any, error) {
	return nil, nil
}

func (r *recordingDynamicEdgeReader) Run(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	r.lastCypher = cypher
	r.lastParams = params
	return r.rows, nil
}
