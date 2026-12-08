// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// TestListCloudSecurityFindingsResourceFilterRejectsUnrelatedJSONSubstrings
// proves the JSON fallback branch checks structured resource identifiers
// (resource_uid, resource_arn, resource_id) rather than returning false-positive
// matches on serialized JSON keys or resource_type names.
func TestListCloudSecurityFindingsResourceFilterRejectsUnrelatedJSONSubstrings(t *testing.T) {
	t.Parallel()

	unrelatedJSON := `[{"resource_type":"aws_ec2_instance","resource_arn":"arn:aws:ec2:us-east-1:111122223333:instance/i-other","resource_id":"i-other"}]`
	matchingJSON := `[{"resource_type":"aws_ec2_instance","resource_arn":"arn:aws:ec2:us-east-1:111122223333:instance/i-target99","resource_id":"i-target99"}]`

	unrelatedRow := map[string]any{
		"uid":                     "cloud_security_finding:unrelated",
		"provider":                "aws",
		"source_service":          "guardduty",
		"account_id":              "111122223333",
		"region":                  "us-east-1",
		"finding_id":              "gd-unrelated",
		"dedup_key":               "dk-unrelated",
		"finding_type":            "Recon:EC2/Portscan",
		"severity_label":          "HIGH",
		"severity_rank":           int64(4),
		"record_state":            "ACTIVE",
		"affected_resources_json": unrelatedJSON,
	}
	matchingRow := map[string]any{
		"uid":                     "cloud_security_finding:matching",
		"provider":                "aws",
		"source_service":          "guardduty",
		"account_id":              "111122223333",
		"region":                  "us-east-1",
		"finding_id":              "gd-matching",
		"dedup_key":               "dk-matching",
		"finding_type":            "Recon:EC2/Portscan",
		"severity_label":          "CRITICAL",
		"severity_rank":           int64(5),
		"record_state":            "ACTIVE",
		"affected_resources_json": matchingJSON,
	}

	graph := &scriptedSecurityGraph{
		run: func(cypher string, _ map[string]any) ([]map[string]any, error) {
			if strings.Contains(cypher, "coalesce(f.affected_resources_json, '') CONTAINS $resource") {
				return []map[string]any{unrelatedRow, matchingRow}, nil
			}
			return nil, nil
		},
	}

	h := &Handler{Neo4j: graph, Profile: querycontract.ProfileLocalAuthoritative}
	mux := http.NewServeMux()
	h.Mount(mux)

	// Substring matching only a JSON key name or resource_type must return 0 findings.
	for _, bogus := range []string{"resource_arn", "aws_ec2_instance"} {
		req := httptest.NewRequest(http.MethodGet, "/api/v0/security/findings?resource="+bogus, nil)
		req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("resource=%q status = %d, want 200", bogus, rec.Code)
		}
		var env struct {
			Data SecurityFindingsResponse `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("resource=%q unmarshal: %v", bogus, err)
		}
		if len(env.Data.Findings) != 0 {
			t.Fatalf("resource=%q falsely matched %d findings via JSON key/resource_type substring", bogus, len(env.Data.Findings))
		}
	}

	// Real resource_id substring must match only the target finding.
	req := httptest.NewRequest(http.MethodGet, "/api/v0/security/findings?resource=i-target99", nil)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var env struct {
		Data SecurityFindingsResponse `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(env.Data.Findings) != 1 || env.Data.Findings[0].UID != "cloud_security_finding:matching" {
		t.Fatalf("resource=i-target99 findings = %+v, want only matching", env.Data.Findings)
	}

	// Worst-case offset=100000 + limit=200 + resource filter must cap resource_fetch_limit.
	var capturedFetchLimit int
	boundedGraph := &scriptedSecurityGraph{
		run: func(_ string, params map[string]any) ([]map[string]any, error) {
			if fl, ok := params["resource_fetch_limit"].(int); ok && fl > capturedFetchLimit {
				capturedFetchLimit = fl
			}
			return nil, nil
		},
	}
	bh := &Handler{Neo4j: boundedGraph, Profile: querycontract.ProfileLocalAuthoritative}
	bmux := http.NewServeMux()
	bh.Mount(bmux)
	reqBounded := httptest.NewRequest(http.MethodGet, "/api/v0/security/findings?resource=i-target99&offset=100000&limit=200", nil)
	reqBounded.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	recBounded := httptest.NewRecorder()
	bmux.ServeHTTP(recBounded, reqBounded)
	if recBounded.Code != http.StatusOK {
		t.Fatalf("worst-case offset status = %d, want 200", recBounded.Code)
	}
	if capturedFetchLimit <= 0 || capturedFetchLimit > maxResourceFetchLimit {
		t.Fatalf("resource_fetch_limit = %d, want 1..%d", capturedFetchLimit, maxResourceFetchLimit)
	}
}
