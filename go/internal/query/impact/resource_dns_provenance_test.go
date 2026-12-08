// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/testutil"
)

type dnsProvenanceFakeGraph struct {
	dnsByKey         map[string][]map[string]any
	reverseRowsByUID map[string][]map[string]any
	dnsTargetsByUID  map[string][]map[string]any
	cloudByUID       map[string]map[string]any
	workloadsByCloud map[string][]map[string]any
	instancesByID    map[string]map[string]any
	pathsByKey       map[string][]map[string]any
	ownerByUID       map[string][]map[string]any
	mu               sync.Mutex
	runCalls         []string
}

func (g *dnsProvenanceFakeGraph) RunSingle(ctx context.Context, cypher string, params map[string]any) (map[string]any, error) {
	rows, err := g.Run(ctx, cypher, params)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return rows[0], nil
}

func (g *dnsProvenanceFakeGraph) Run(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	g.mu.Lock()
	g.runCalls = append(g.runCalls, cypher)
	g.mu.Unlock()
	switch {
	case strings.Contains(cypher, "MATCH (d:DNSRecord {uid: $dns_id})"):
		id := querycontract.StringVal(params, "dns_id")
		return g.dnsTargetsByUID[id], nil
	case strings.Contains(cypher, "MATCH (d:DNSRecord"):
		for _, k := range []string{"selector", "normalized_selector", "start_id"} {
			v := querycontract.StringVal(params, k)
			if v != "" {
				if rows := g.dnsByKey[v]; len(rows) > 0 {
					return rows, nil
				}
			}
		}
		return nil, nil
	case strings.Contains(cypher, "MATCH (n:DNSRecord)"):
		if sel := querycontract.StringVal(params, "selector"); len(g.dnsByKey[sel]) > 0 {
			return g.dnsByKey[sel], nil
		}
		if norm := querycontract.StringVal(params, "normalized_selector"); len(g.dnsByKey[norm]) > 0 {
			return g.dnsByKey[norm], nil
		}
		return nil, nil
	case strings.Contains(cypher, "MATCH (n:CloudResource)"):
		sel := querycontract.StringVal(params, "selector")
		if row, ok := g.cloudByUID[sel]; ok {
			return []map[string]any{row}, nil
		}
		return nil, nil
	case strings.Contains(cypher, "AS label, n.id AS id"):
		startID := querycontract.StringVal(params, "start_id")
		if rows := g.dnsByKey[startID]; len(rows) > 0 {
			return rows, nil
		}
		if normID := querycontract.StringVal(params, "start_id_normalized"); normID != "" {
			if rows := g.dnsByKey[normID]; len(rows) > 0 {
				return rows, nil
			}
		}
		if row, ok := g.cloudByUID[startID]; ok {
			return []map[string]any{row}, nil
		}
		return nil, nil
	case strings.Contains(cypher, "UNWIND $uids AS u") && strings.Contains(cypher, "DNSRecord"):
		uids, _ := params["uids"].([]string)
		var out []map[string]any
		for _, uid := range uids {
			out = append(out, g.ownerByUID[uid]...)
		}
		return out, nil
	case strings.Contains(cypher, "$uids"):
		uids, _ := params["uids"].([]string)
		var out []map[string]any
		for _, uid := range uids {
			out = append(out, g.ownerByUID[uid]...)
		}
		return out, nil
	case strings.Contains(cypher, "UNWIND $cloud_uids"):
		uids, _ := params["cloud_uids"].([]string)
		var out []map[string]any
		for _, uid := range uids {
			out = append(out, g.reverseRowsByUID[uid]...)
		}
		return out, nil
	case strings.Contains(cypher, "MATCH (instance:WorkloadInstance)-[rel:USES]->"):
		resID := querycontract.StringVal(params, "resource_id")
		return g.workloadsByCloud[resID], nil
	case strings.Contains(cypher, "MATCH (instance:WorkloadInstance)-[:INSTANCE_OF]->"):
		ids, _ := params["instance_ids"].([]string)
		var out []map[string]any
		for _, id := range ids {
			if row, ok := g.instancesByID[id]; ok {
				out = append(out, row)
			}
		}
		return out, nil
	case strings.Contains(cypher, "MATCH path ="):
		resID := querycontract.StringVal(params, "resource_id")
		if resID == "" {
			resID = querycontract.StringVal(params, "start_id")
		}
		dir := "outgoing"
		if strings.Contains(cypher, "<-[rels*") {
			dir = "incoming"
		}
		if strings.Contains(cypher, "(repo:Repository)") && !strings.Contains(cypher, "<-[rels*") {
			return g.pathsByKey[resID+":trace"], nil
		}
		return g.pathsByKey[resID+":"+dir], nil
	default:
		return nil, nil
	}
}

func sampleDNSAndCloudFixture() *dnsProvenanceFakeGraph {
	dnsRowA := map[string]any{
		"label":                  "DNSRecord",
		"id":                     "dns:api-a",
		"uid":                    "dns:api-a",
		"name":                   "api.payments.example.com",
		"record_name":            "api.payments.example.com",
		"normalized_record_name": "api.payments.example.com",
		"record_type":            "A",
		"provider":               "aws",
		"hosted_zone_id":         "Z111",
		"hosted_zone_name":       "payments.example.com",
		"owning_repo_id":         "repo-iac",
		"repo_id":                "repo-iac",
		"labels":                 []any{"DNSRecord"},
		"resource_type":          "A",
	}
	dnsRowForeign := map[string]any{
		"label":                  "DNSRecord",
		"id":                     "dns:foreign",
		"uid":                    "dns:foreign",
		"name":                   "api.payments.example.com",
		"record_name":            "api.payments.example.com",
		"normalized_record_name": "api.payments.example.com",
		"record_type":            "AAAA",
		"provider":               "aws",
		"hosted_zone_id":         "Z999",
		"hosted_zone_name":       "foreign.example.com",
		"owning_repo_id":         "repo-foreign",
		"repo_id":                "repo-foreign",
		"labels":                 []any{"DNSRecord"},
		"resource_type":          "AAAA",
	}
	return &dnsProvenanceFakeGraph{
		dnsByKey: map[string][]map[string]any{
			"dns:api-a":                {dnsRowA},
			"api.payments.example.com": {dnsRowA},
			"dup.example.com": {
				dnsRowA,
				{
					"label":                  "DNSRecord",
					"id":                     "dns:api-a-aaaa",
					"uid":                    "dns:api-a-aaaa",
					"name":                   "dup.example.com",
					"record_name":            "dup.example.com",
					"normalized_record_name": "dup.example.com",
					"record_type":            "AAAA",
					"provider":               "aws",
					"hosted_zone_id":         "Z111",
					"hosted_zone_name":       "payments.example.com",
					"owning_repo_id":         "repo-iac",
					"repo_id":                "repo-iac",
					"labels":                 []any{"DNSRecord"},
					"resource_type":          "AAAA",
				},
			},
			"shared.example.com": {dnsRowA, dnsRowForeign},
			"dns:foreign":        {dnsRowForeign},
		},
		dnsTargetsByUID: map[string][]map[string]any{
			"dns:api-a": {
				{
					"uid":                       "dns:api-a",
					"id":                        "dns:api-a",
					"record_name":               "api.payments.example.com",
					"normalized_record_name":    "api.payments.example.com",
					"record_type":               "A",
					"provider":                  "aws",
					"account_id":                "111111111111",
					"region":                    "us-east-1",
					"hosted_zone_id":            "Z111",
					"hosted_zone_name":          "payments.example.com",
					"targets":                   []any{"payments-alb-123.us-east-1.elb.amazonaws.com"},
					"alias_target_dns_name":     "payments-alb-123.us-east-1.elb.amazonaws.com",
					"target_cloud_resource_uid": "cloud:alb-a",
					"zone_cloud_resource_uid":   "cloud:zone-a",
					"owning_repo_id":            "repo-iac",
					"edge_type":                 "ROUTES_TO",
					"cloud_uid":                 "cloud:alb-a",
					"cloud_id":                  "cloud:alb-a",
					"cloud_name":                "payments-alb",
					"cloud_resource_type":       "aws_lb",
					"cloud_provider":            "aws",
					"cloud_account_id":          "111111111111",
					"cloud_region":              "us-east-1",
					"cloud_environment":         "prod",
					"cloud_owning_repo_id":      "repo-iac",
				},
			},
		},
		cloudByUID: map[string]map[string]any{
			"cloud:alb-a": {
				"label":         "CloudResource",
				"id":            "cloud:alb-a",
				"uid":           "cloud:alb-a",
				"name":          "payments-alb",
				"labels":        []any{"CloudResource"},
				"resource_type": "aws_lb",
				"provider":      "aws",
				"environment":   "prod",
				"repo_id":       "repo-iac",
			},
			"cloud:ambiguous-prov": {
				"label":         "CloudResource",
				"id":            "cloud:ambiguous-prov",
				"uid":           "cloud:ambiguous-prov",
				"name":          "shared-alb",
				"labels":        []any{"CloudResource"},
				"resource_type": "aws_lb",
				"provider":      "aws",
				"environment":   "prod",
				"repo_id":       "repo-iac",
			},
		},
		reverseRowsByUID: map[string][]map[string]any{
			"cloud:alb-a": {
				{
					"role":             "provisioning",
					"resolution_path":  "applied_as_matches_state",
					"repo_id":          "repo-iac",
					"repo_name":        "infra-live",
					"cloud_uid":        "cloud:alb-a",
					"state_uid":        "tsr:alb-a",
					"state_address":    "aws_lb.payments",
					"tf_resource_name": "aws_lb.payments",
					"tf_file_path":     "envs/prod/lb.tf",
					"rel_type":         "APPLIED_AS",
					"rel_reason":       "matches_state",
				},
				{
					"role":            "build",
					"resolution_path": "runs_image_built_from",
					"repo_id":         "repo-app",
					"repo_name":       "payments-service",
					"cloud_uid":       "cloud:alb-a",
					"image_uid":       "img:payments-v1",
					"image_digest":    "sha256:abc",
					"image_ref":       "ghcr.io/eshu/payments:v1",
					"rel_type":        "RUNS_IMAGE",
					"rel_reason":      "built_from",
				},
				{
					"role":             "consuming_workload",
					"resolution_path":  "uses_workload_instance",
					"repo_id":          "repo-app",
					"repo_name":        "payments-service",
					"cloud_uid":        "cloud:alb-a",
					"instance_id":      "wi:payments-prod",
					"instance_name":    "payments-api-prod",
					"instance_env":     "prod",
					"instance_repo_id": "repo-app",
					"workload_id":      "wl:payments-api",
					"workload_name":    "payments-api",
					"rel_type":         "USES",
					"rel_reason":       "alb_ingress",
				},
				{
					"role":             "consuming_workload",
					"resolution_path":  "uses_workload_instance",
					"repo_id":          "repo-foreign",
					"repo_name":        "foreign-service",
					"cloud_uid":        "cloud:alb-a",
					"instance_id":      "wi:foreign-prod",
					"instance_name":    "foreign-api-prod",
					"instance_env":     "prod",
					"instance_repo_id": "repo-foreign",
					"workload_id":      "wl:foreign-api",
					"workload_name":    "foreign-api",
					"rel_type":         "USES",
					"rel_reason":       "shared_alb",
				},
			},
			"cloud:ambiguous-prov": {
				{
					"role":            "provisioning",
					"resolution_path": "applied_as_matches_state",
					"repo_id":         "repo-iac-1",
					"repo_name":       "infra-one",
					"cloud_uid":       "cloud:ambiguous-prov",
					"state_uid":       "tsr:1",
					"state_address":   "aws_lb.one",
					"rel_type":        "APPLIED_AS",
					"rel_reason":      "matches_state",
				},
				{
					"role":            "provisioning",
					"resolution_path": "applied_as_tracks_state",
					"repo_id":         "repo-iac-2",
					"repo_name":       "infra-two",
					"cloud_uid":       "cloud:ambiguous-prov",
					"state_uid":       "tsr:2",
					"state_address":   "aws_lb.two",
					"backend_uid":     "tfb:two",
					"rel_type":        "APPLIED_AS",
					"rel_reason":      "tracks_state",
				},
			},
		},
		workloadsByCloud: map[string][]map[string]any{
			"cloud:alb-a": {
				{"instance_id": "wi:payments-prod", "environment": "prod", "workload_id_raw": "wl:payments-api", "instance_name": "payments-api-prod", "relationship_type": "USES", "relationship_reason": "alb_ingress"},
			},
		},
		instancesByID: map[string]map[string]any{
			"wi:payments-prod": {
				"instance_id":      "wi:payments-prod",
				"workload_id":      "wl:payments-api",
				"workload_name":    "payments-api",
				"workload_repo_id": "repo-app",
			},
		},
		ownerByUID: map[string][]map[string]any{
			"dns:api-a":   {{"uid": "dns:api-a", "repo_id": "repo-iac"}},
			"dns:foreign": {{"uid": "dns:foreign", "repo_id": "repo-foreign"}},
			"cloud:alb-a": {{"uid": "cloud:alb-a", "repo_id": "repo-iac"}},
		},
	}
}

func TestInvestigateResourceResolvesDNSRecordAndProvenanceAndRedacts(t *testing.T) {
	t.Parallel()

	t.Run("positive_fqdn_normalized_lookup", func(t *testing.T) {
		t.Parallel()
		handler := &Handler{Neo4j: sampleDNSAndCloudFixture(), Profile: querycontract.ProfileLocalAuthoritative}
		rec := postImpact(t, handler, "/api/v0/impact/resource-investigation", `{"query":"API.Payments.example.com.","resource_type":"dns"}`, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		data := testutil.DecodeImpactEnvelopeData(t, rec)
		dnsMeta := querycontract.MapValue(data, "dns_metadata")
		if dnsMeta == nil || querycontract.StringVal(dnsMeta, "uid") != "dns:api-a" {
			t.Fatalf("expected dns_metadata for dns:api-a, got %#v", data)
		}
		if got := querycontract.MapSliceValue(data, "dns_targets"); len(got) != 1 || querycontract.StringVal(got[0], "uid") != "cloud:alb-a" {
			t.Fatalf("expected dns_targets pointing to cloud:alb-a, got %#v", got)
		}
		prov := querycontract.MapValue(data, "provisioning_repo")
		if querycontract.StringVal(prov, "status") != "exact" || querycontract.StringVal(prov, "repo_id") != "repo-iac" {
			t.Fatalf("provisioning_repo = %#v, want exact repo-iac", prov)
		}
		build := querycontract.MapValue(data, "build_repo")
		if querycontract.StringVal(build, "status") != "exact" || querycontract.StringVal(build, "repo_id") != "repo-app" {
			t.Fatalf("build_repo = %#v, want exact repo-app", build)
		}
		consuming := querycontract.MapSliceValue(data, "consuming_workloads")
		if len(consuming) != 2 {
			t.Fatalf("consuming_workloads = %#v, want 2 unscoped workloads", consuming)
		}
	})

	t.Run("ambiguous_fqdn_fails_closed", func(t *testing.T) {
		t.Parallel()
		handler := &Handler{Neo4j: sampleDNSAndCloudFixture(), Profile: querycontract.ProfileLocalAuthoritative}
		rec := postImpact(t, handler, "/api/v0/impact/resource-investigation", `{"query":"dup.example.com","resource_type":"dns"}`, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		data := testutil.DecodeImpactEnvelopeData(t, rec)
		res := querycontract.MapValue(data, "target_resolution")
		if querycontract.StringVal(res, "status") != "ambiguous" {
			t.Fatalf("status = %#v, want ambiguous", res)
		}
		if _, hasProv := data["provisioning_repo"]; hasProv {
			t.Fatalf("ambiguous resolution must fail closed without provisioning_repo: %#v", data["provisioning_repo"])
		}
	})

	t.Run("scoped_redacts_foreign_build_and_workload", func(t *testing.T) {
		t.Parallel()
		handler := &Handler{Neo4j: sampleDNSAndCloudFixture(), Profile: querycontract.ProfileLocalAuthoritative}
		scoped := testutil.ScopedTestAuthContext("tenant-a", []string{"repo-iac"})
		rec := postImpact(t, handler, "/api/v0/impact/resource-investigation", `{"query":"dns:api-a","resource_type":"dns"}`, &scoped)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		body := rec.Body.String()
		for _, secret := range []string{"repo-app", "repo-foreign", "payments-service", "foreign-service"} {
			if strings.Contains(body, secret) {
				t.Fatalf("scoped response leaked %q: %s", secret, body)
			}
		}
		data := testutil.DecodeImpactEnvelopeData(t, rec)
		prov := querycontract.MapValue(data, "provisioning_repo")
		if querycontract.StringVal(prov, "status") != "exact" || querycontract.StringVal(prov, "repo_id") != "repo-iac" {
			t.Fatalf("provisioning_repo = %#v, want exact repo-iac", prov)
		}
		build := querycontract.MapValue(data, "build_repo")
		if querycontract.StringVal(build, "status") != "unresolved" {
			t.Fatalf("build_repo = %#v, want unresolved when repo-app is outside grant", build)
		}
		if cw := querycontract.MapSliceValue(data, "consuming_workloads"); len(cw) != 0 {
			t.Fatalf("consuming_workloads = %#v, want empty for repo-iac-only grant", cw)
		}
	})
}

func TestTraceResourceToCodeResolvesDNSAndReverseProvenance(t *testing.T) {
	t.Parallel()

	t.Run("dns_fqdn_to_code_and_provenance", func(t *testing.T) {
		t.Parallel()
		handler := &Handler{Neo4j: sampleDNSAndCloudFixture(), Profile: querycontract.ProfileLocalAuthoritative}
		rec := postImpact(t, handler, traceRoute, `{"start":"API.Payments.example.com."}`, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		data := testutil.DecodeImpactEnvelopeData(t, rec)
		dnsMeta := querycontract.MapValue(data, "dns_metadata")
		if dnsMeta == nil || querycontract.StringVal(dnsMeta, "uid") != "dns:api-a" {
			t.Fatalf("expected dns_metadata for dns:api-a, got %#v", data)
		}
		if got := querycontract.MapSliceValue(data, "dns_targets"); len(got) != 1 || querycontract.StringVal(got[0], "uid") != "cloud:alb-a" {
			t.Fatalf("expected dns_targets for cloud:alb-a, got %#v", got)
		}
		prov := querycontract.MapValue(data, "provisioning_repo")
		if querycontract.StringVal(prov, "status") != "exact" || querycontract.StringVal(prov, "repo_id") != "repo-iac" {
			t.Fatalf("provisioning_repo = %#v, want exact repo-iac", prov)
		}
		build := querycontract.MapValue(data, "build_repo")
		if querycontract.StringVal(build, "status") != "exact" || querycontract.StringVal(build, "repo_id") != "repo-app" {
			t.Fatalf("build_repo = %#v, want exact repo-app", build)
		}
		consuming := querycontract.MapSliceValue(data, "consuming_workloads")
		if len(consuming) != 2 {
			t.Fatalf("consuming_workloads = %#v, want 2 workloads", consuming)
		}
		if paths := querycontract.MapSliceValue(data, "paths"); len(paths) < 2 {
			t.Fatalf("expected derived repository paths from DNS -> CloudResource provenance, got %#v", paths)
		}
	})

	t.Run("ambiguous_dns_fqdn_fails_closed_409", func(t *testing.T) {
		t.Parallel()
		handler := &Handler{Neo4j: sampleDNSAndCloudFixture(), Profile: querycontract.ProfileLocalAuthoritative}
		rec := postImpact(t, handler, traceRoute, `{"start":"dup.example.com"}`, nil)
		if rec.Code != http.StatusConflict {
			t.Fatalf("status = %d, want 409 Conflict on ambiguous DNS selector; body=%s", rec.Code, rec.Body.String())
		}
		var env map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &env)
		errObj := querycontract.MapValue(env, "error")
		if querycontract.StringVal(errObj, "code") != string(querycontract.ErrorCodeAmbiguous) {
			t.Fatalf("error.code = %q, want ambiguous", querycontract.StringVal(errObj, "code"))
		}
	})

	t.Run("ambiguous_provisioning_repo_fails_closed", func(t *testing.T) {
		t.Parallel()
		handler := &Handler{Neo4j: sampleDNSAndCloudFixture(), Profile: querycontract.ProfileLocalAuthoritative}
		rec := postImpact(t, handler, traceRoute, `{"start":"cloud:ambiguous-prov"}`, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		data := testutil.DecodeImpactEnvelopeData(t, rec)
		prov := querycontract.MapValue(data, "provisioning_repo")
		if querycontract.StringVal(prov, "status") != "ambiguous" {
			t.Fatalf("provisioning_repo = %#v, want status=ambiguous", prov)
		}
		if querycontract.StringVal(prov, "repo_id") != "" {
			t.Fatalf("ambiguous provisioning_repo must fail closed and omit top-level repo_id: %#v", prov)
		}
		if cands := querycontract.MapSliceValue(prov, "candidates"); len(cands) != 2 {
			t.Fatalf("expected 2 ambiguous candidates, got %#v", cands)
		}
	})

	t.Run("scoped_shared_fqdn_resolves_only_granted_tenant", func(t *testing.T) {
		t.Parallel()
		handler := &Handler{Neo4j: sampleDNSAndCloudFixture(), Profile: querycontract.ProfileLocalAuthoritative}
		scoped := testutil.ScopedTestAuthContext("tenant-a", []string{"repo-iac"})
		rec := postImpact(t, handler, traceRoute, `{"start":"shared.example.com"}`, &scoped)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (ungranted duplicate hidden); body=%s", rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), "repo-foreign") || strings.Contains(rec.Body.String(), "dns:foreign") {
			t.Fatalf("scoped trace leaked ungranted tenant: %s", rec.Body.String())
		}
	})

	t.Run("negative_ungranted_dns_is_unknown", func(t *testing.T) {
		t.Parallel()
		g := sampleDNSAndCloudFixture()
		handler := &Handler{Neo4j: g, Profile: querycontract.ProfileLocalAuthoritative}
		scoped := testutil.ScopedTestAuthContext("tenant-a", []string{"repo-iac"})
		rec := postImpact(t, handler, traceRoute, `{"start":"dns:foreign"}`, &scoped)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		data := testutil.DecodeImpactEnvelopeData(t, rec)
		if querycontract.IntVal(data, "count") != 0 {
			t.Fatalf("count = %d, want 0", querycontract.IntVal(data, "count"))
		}
		if strings.Contains(rec.Body.String(), "repo-foreign") {
			t.Fatalf("ungranted DNS trace leaked repo-foreign: %s", rec.Body.String())
		}
	})

	t.Run("empty_grant_zero_calls", func(t *testing.T) {
		t.Parallel()
		g := sampleDNSAndCloudFixture()
		handler := &Handler{Neo4j: g, Profile: querycontract.ProfileLocalAuthoritative}
		empty := auth.AuthContext{Mode: auth.AuthModeScoped}
		req := httptest.NewRequest(http.MethodPost, traceRoute, bytes.NewBufferString(`{"start":"dns:api-a"}`))
		req = req.WithContext(auth.ContextWithAuthContext(req.Context(), empty))
		rec := httptest.NewRecorder()
		handler.traceResourceToCode(rec, req)
		if len(g.runCalls) != 0 {
			t.Fatalf("expected 0 graph calls on empty grant, got %d", len(g.runCalls))
		}
	})
}

func TestDNSRecordSharedZoneCannotBypassExplicitOrUntaggedTenantOwnership(t *testing.T) {
	t.Parallel()

	g := sampleDNSAndCloudFixture()
	// Shared hosted zone owned by repo-iac; foreign explicit DNSRecord AND untagged foreign DNSRecord
	// both sit in the shared zone (simulated by ownerByUID returning repo-iac if IN_ZONE leaked,
	// or empty owner when IN_ZONE properly rejects).
	g.dnsByKey["shared-zone-explicit-b.example.com"] = []map[string]any{
		{
			"label":            "DNSRecord",
			"id":               "dns:zone-explicit-b",
			"uid":              "dns:zone-explicit-b",
			"name":             "shared-zone-explicit-b.example.com",
			"record_name":      "shared-zone-explicit-b.example.com",
			"record_type":      "A",
			"hosted_zone_id":   "Z111",
			"hosted_zone_name": "payments.example.com",
			"owning_repo_id":   "repo-foreign",
			"repo_id":          "repo-foreign",
			"labels":           []any{"DNSRecord"},
			"resource_type":    "A",
		},
	}
	g.dnsByKey["shared-zone-untagged-b.example.com"] = []map[string]any{
		{
			"label":            "DNSRecord",
			"id":               "dns:zone-untagged-b",
			"uid":              "dns:zone-untagged-b",
			"name":             "shared-zone-untagged-b.example.com",
			"record_name":      "shared-zone-untagged-b.example.com",
			"record_type":      "A",
			"hosted_zone_id":   "Z111",
			"hosted_zone_name": "payments.example.com",
			"owning_repo_id":   "",
			"repo_id":          "",
			"labels":           []any{"DNSRecord"},
			"resource_type":    "A",
		},
	}
	// Simulate a shared hosted zone admission bug if checker ever returned repo-iac for dns:zone-explicit-b!
	g.ownerByUID["dns:zone-explicit-b"] = []map[string]any{
		{"uid": "dns:zone-explicit-b", "repo_id": "repo-iac"},
		{"uid": "dns:zone-explicit-b", "repo_id": "repo-foreign"},
	}
	// Untagged record in shared zone has NO ROUTES_TO owner (IN_ZONE must not admit).
	g.ownerByUID["dns:zone-untagged-b"] = nil

	handler := &Handler{Neo4j: g, Profile: querycontract.ProfileLocalAuthoritative}
	scoped := testutil.ScopedTestAuthContext("tenant-a", []string{"repo-iac"})

	for _, sel := range []string{"shared-zone-explicit-b.example.com", "shared-zone-untagged-b.example.com"} {
		rec := postImpact(t, handler, "/api/v0/impact/resource-investigation", `{"query":"`+sel+`","resource_type":"dns"}`, &scoped)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s investigate status = %d, want 200", sel, rec.Code)
		}
		data := testutil.DecodeImpactEnvelopeData(t, rec)
		res := querycontract.MapValue(data, "target_resolution")
		if got := querycontract.StringVal(res, "status"); got != "no_match" {
			t.Fatalf("%s investigate target_resolution.status = %q, want no_match (body=%s)", sel, got, rec.Body.String())
		}

		trec := postImpact(t, handler, traceRoute, `{"start":"`+sel+`"}`, &scoped)
		if trec.Code != http.StatusOK {
			t.Fatalf("%s trace status = %d, want 200", sel, trec.Code)
		}
		tdata := testutil.DecodeImpactEnvelopeData(t, trec)
		if got := querycontract.IntVal(tdata, "count"); got != 0 {
			t.Fatalf("%s trace count = %d, want 0 (body=%s)", sel, got, trec.Body.String())
		}
	}
}

func TestInvestigateResourceRedactsUngrantedBuildRepoAndHandlesMultiBuiltFrom(t *testing.T) {
	t.Parallel()

	g := sampleDNSAndCloudFixture()
	g.cloudByUID["cloud:shared-build"] = map[string]any{
		"label":         "CloudResource",
		"id":            "cloud:shared-build",
		"uid":           "cloud:shared-build",
		"name":          "shared-build-alb",
		"labels":        []any{"CloudResource"},
		"resource_type": "aws_lb",
		"provider":      "aws",
		"environment":   "prod",
		"repo_id":       "repo-iac",
	}
	g.workloadsByCloud["cloud:shared-build"] = []map[string]any{
		{"instance_id": "wi:iac-prod", "environment": "prod", "workload_id_raw": "wl:iac-api", "instance_name": "iac-api-prod", "relationship_type": "USES", "relationship_reason": "alb_ingress"},
	}
	// Override Run slightly for multi-BUILT_FROM rows on wi:iac-prod.
	multiGraph := &multiBuildFixtureGraph{
		dnsProvenanceFakeGraph: g,
		instanceRowsByID: map[string][]map[string]any{
			"wi:iac-prod": {
				{
					"instance_id":      "wi:iac-prod",
					"workload_id":      "wl:iac-api",
					"workload_name":    "iac-api",
					"workload_repo_id": "repo-iac",
					"image_uid":        "img:secret",
					"image_digest":     "sha256:secret",
					"image_ref":        "ghcr.io/secret/app:v1",
					"build_repo_id":    "repo-secret-build",
					"build_repo_name":  "secret-build-repo",
				},
			},
		},
	}

	handler := &Handler{Neo4j: multiGraph, Profile: querycontract.ProfileLocalAuthoritative}
	scoped := testutil.ScopedTestAuthContext("tenant-a", []string{"repo-iac"})
	rec := postImpact(t, handler, "/api/v0/impact/resource-investigation", `{"query":"cloud:shared-build","resource_type":"cloud"}`, &scoped)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, secret := range []string{"repo-secret-build", "secret-build-repo", "img:secret", "ghcr.io/secret/app:v1"} {
		if strings.Contains(body, secret) {
			t.Fatalf("scoped response leaked ungranted build_repo metadata %q: %s", secret, body)
		}
	}
	data := testutil.DecodeImpactEnvelopeData(t, rec)
	workloads := querycontract.MapSliceValue(data, "workloads")
	if len(workloads) != 1 {
		t.Fatalf("workloads = %#v, want 1", workloads)
	}
	if _, has := workloads[0]["build_repo_id"]; has {
		t.Fatalf("ungranted build_repo_id must be withheld from workloads[0]: %#v", workloads[0])
	}
	if _, has := workloads[0]["build_repo_name"]; has {
		t.Fatalf("ungranted build_repo_name must be withheld from workloads[0]: %#v", workloads[0])
	}

	// Multiple BUILT_FROM repos on one WorkloadInstance (provided out of sorted order plus an ungranted repo)
	// must filter ungranted repos, sort deterministically, and surface ambiguity rather than last-row-wins.
	multiGraph.instanceRowsByID["wi:iac-prod"] = []map[string]any{
		{
			"instance_id":      "wi:iac-prod",
			"workload_id":      "wl:iac-api",
			"workload_name":    "iac-api",
			"workload_repo_id": "repo-iac",
			"image_uid":        "img:b",
			"image_digest":     "sha256:b",
			"image_ref":        "ghcr.io/acme/b:v2",
			"build_repo_id":    "repo-build-b",
			"build_repo_name":  "build-b",
		},
		{
			"instance_id":      "wi:iac-prod",
			"workload_id":      "wl:iac-api",
			"workload_name":    "iac-api",
			"workload_repo_id": "repo-iac",
			"image_uid":        "img:secret",
			"image_digest":     "sha256:secret",
			"image_ref":        "ghcr.io/secret/app:v1",
			"build_repo_id":    "repo-secret-build",
			"build_repo_name":  "secret-build-repo",
		},
		{
			"instance_id":      "wi:iac-prod",
			"workload_id":      "wl:iac-api",
			"workload_name":    "iac-api",
			"workload_repo_id": "repo-iac",
			"image_uid":        "img:a",
			"image_digest":     "sha256:a",
			"image_ref":        "ghcr.io/acme/a:v1",
			"build_repo_id":    "repo-build-a",
			"build_repo_name":  "build-a",
		},
	}
	multiScope := testutil.ScopedTestAuthContext("tenant-a", []string{"repo-iac", "repo-build-a", "repo-build-b"})
	mrec := postImpact(t, handler, "/api/v0/impact/resource-investigation", `{"query":"cloud:shared-build","resource_type":"cloud"}`, &multiScope)
	if mrec.Code != http.StatusOK {
		t.Fatalf("multi build status = %d, want 200; body=%s", mrec.Code, mrec.Body.String())
	}
	if strings.Contains(mrec.Body.String(), "repo-secret-build") {
		t.Fatalf("multi build leaked ungranted repo-secret-build: %s", mrec.Body.String())
	}
	mdata := testutil.DecodeImpactEnvelopeData(t, mrec)
	mWorkloads := querycontract.MapSliceValue(mdata, "workloads")
	if len(mWorkloads) != 1 || querycontract.StringVal(mWorkloads[0], "build_status") != "ambiguous" {
		t.Fatalf("expected ambiguous multi-BUILT_FROM workload status, got %#v", mWorkloads)
	}
	if _, has := mWorkloads[0]["build_repo_id"]; has {
		t.Fatalf("ambiguous multi-BUILT_FROM workload must not project arbitrary build_repo_id: %#v", mWorkloads[0])
	}
	cands := querycontract.MapSliceValue(mWorkloads[0], "build_candidates")
	if len(cands) != 2 || querycontract.StringVal(cands[0], "build_repo_id") != "repo-build-a" || querycontract.StringVal(cands[1], "build_repo_id") != "repo-build-b" {
		t.Fatalf("build_candidates = %#v, want deterministic [repo-build-a, repo-build-b]", cands)
	}
	buildRepo := querycontract.MapValue(mdata, "build_repo")
	if got := querycontract.StringVal(buildRepo, "status"); got != "ambiguous" {
		t.Fatalf("build_repo.status = %q, want ambiguous (%#v)", got, buildRepo)
	}
}

type multiBuildFixtureGraph struct {
	*dnsProvenanceFakeGraph
	instanceRowsByID map[string][]map[string]any
}

func (g *multiBuildFixtureGraph) Run(ctx context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	if strings.Contains(cypher, "MATCH (instance:WorkloadInstance)-[:INSTANCE_OF]->") {
		ids, _ := params["instance_ids"].([]string)
		var out []map[string]any
		for _, id := range ids {
			out = append(out, g.instanceRowsByID[id]...)
		}
		return out, nil
	}
	return g.dnsProvenanceFakeGraph.Run(ctx, cypher, params)
}

func TestDNSReverseProvenancePropagatesTruncationAndPreventsStarvation(t *testing.T) {
	t.Parallel()

	g := sampleDNSAndCloudFixture()
	// Add > limit consuming_workload rows plus 1 provisioning row on cloud:alb-a.
	manyRows := make([]map[string]any, 0, 12)
	for i := range 6 {
		manyRows = append(manyRows, map[string]any{
			"role":             "consuming_workload",
			"resolution_path":  "uses_workload_instance",
			"repo_id":          "repo-app",
			"repo_name":        "payments-service",
			"cloud_uid":        "cloud:alb-a",
			"instance_id":      "wi:w" + string(rune('a'+i)),
			"instance_name":    "inst",
			"instance_env":     "prod",
			"instance_repo_id": "repo-app",
			"workload_id":      "wl:w" + string(rune('a'+i)),
			"workload_name":    "wl",
			"rel_type":         "USES",
			"rel_reason":       "uses",
		})
	}
	manyRows = append(manyRows, g.reverseRowsByUID["cloud:alb-a"][0]) // provisioning row
	g.reverseRowsByUID["cloud:alb-a"] = manyRows

	handler := &Handler{Neo4j: g, Profile: querycontract.ProfileLocalAuthoritative}
	rec := postImpact(t, handler, "/api/v0/impact/resource-investigation", `{"query":"dns:api-a","resource_type":"dns","limit":3}`, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	data := testutil.DecodeImpactEnvelopeData(t, rec)
	if !querycontract.BoolVal(data, "truncated") {
		t.Fatalf("expected truncated=true when >limit reverse provenance rows exist: %#v", data)
	}
	prov := querycontract.MapValue(data, "provisioning_repo")
	if querycontract.StringVal(prov, "status") != "exact" || querycontract.StringVal(prov, "repo_id") != "repo-iac" {
		t.Fatalf("provisioning_repo starved or missing: %#v", prov)
	}

	trec := postImpact(t, handler, traceRoute, `{"start":"dns:api-a","limit":3}`, nil)
	if trec.Code != http.StatusOK {
		t.Fatalf("trace status = %d, want 200; body=%s", trec.Code, trec.Body.String())
	}
	tdata := testutil.DecodeImpactEnvelopeData(t, trec)
	if !querycontract.BoolVal(tdata, "truncated") {
		t.Fatalf("expected trace truncated=true when >limit reverse provenance rows exist: %#v", tdata)
	}
}
