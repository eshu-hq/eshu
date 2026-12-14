// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iac

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// postureGraph records every read and answers posture, footprint, and rogue
// queries from fixed rows.
type postureGraph struct {
	groups       []map[string]any
	footprint    map[string]any
	rogueRows    []map[string]any
	accountNames []map[string]any
	rogueTot     int
	cyphers      []string
	params       []map[string]any
	err          error
}

func (g *postureGraph) Run(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	g.cyphers = append(g.cyphers, cypher)
	g.params = append(g.params, params)
	if g.err != nil {
		return nil, g.err
	}
	if strings.Contains(cypher, "aws_organizations_account") {
		return g.accountNames, nil
	}
	if strings.Contains(cypher, "AS iac_managed") {
		return g.groups, nil
	}
	limit, _ := params["limit"].(int)
	offset, _ := params["offset"].(int)
	rows := g.rogueRows
	if offset >= len(rows) {
		return nil, nil
	}
	rows = rows[offset:]
	if len(rows) > limit {
		rows = rows[:limit]
	}
	return rows, nil
}

func (g *postureGraph) RunSingle(_ context.Context, cypher string, params map[string]any) (map[string]any, error) {
	g.cyphers = append(g.cyphers, cypher)
	g.params = append(g.params, params)
	if g.err != nil {
		return nil, g.err
	}
	if strings.Contains(cypher, "total_count") {
		return map[string]any{"total_count": int64(g.rogueTot)}, nil
	}
	return g.footprint, nil
}

func postureGroup(provider, account, rt string, total, tf, k8s, cp, iac int) map[string]any {
	return map[string]any{
		"provider": provider, "account_id": account, "resource_type": rt,
		"total": int64(total), "terraform_managed": int64(tf), "kubernetes_managed": int64(k8s),
		"crossplane_managed": int64(cp), "iac_managed": int64(iac),
	}
}

func serveReplatforming(t *testing.T, h *Handler, target string, authCtx *auth.AuthContext) (int, querycontract.ResponseEnvelope) {
	t.Helper()
	mux := http.NewServeMux()
	h.Mount(mux)
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	if authCtx != nil {
		req = req.WithContext(auth.ContextWithAuthContext(req.Context(), *authCtx))
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	var env querycontract.ResponseEnvelope
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("unmarshal: %v; body=%s", err, rec.Body.String())
		}
	}
	return rec.Code, env
}

func dataMap(t *testing.T, env querycontract.ResponseEnvelope) map[string]any {
	t.Helper()
	data, ok := env.Data.(map[string]any)
	if !ok {
		t.Fatalf("envelope data = %#v, want object", env.Data)
	}
	return data
}

func TestReplatformingPostureAggregatesAndSeparatesEphemeral(t *testing.T) {
	t.Parallel()

	g := &postureGraph{
		groups: []map[string]any{
			postureGroup("aws", "111", "aws_s3_bucket", 10, 6, 0, 0, 6),
			postureGroup("aws", "111", "aws_ec2_network_interface", 8, 0, 0, 0, 0),
			postureGroup("aws", "222", "aws_dynamodb_table", 4, 1, 0, 1, 2),
			postureGroup("aws", "222", "aws_ec2_instance", 6, 2, 3, 0, 5),
		},
		footprint: map[string]any{"terraform_state_resources": int64(9), "workloads": int64(3)},
		accountNames: []map[string]any{
			{"account_id": "111", "account_name": "demo-prod", "priority": int64(0)},
		},
	}
	h := &Handler{Graph: g, Profile: querycontract.ProfileProduction}

	status, env := serveReplatforming(t, h, "/api/v0/replatforming/posture?target_cloud=azure", nil)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	data := dataMap(t, env)
	if data["analysis_status"] != "replatforming_posture" || data["target_cloud"] != "azure" || data["include_ephemeral"] != false {
		t.Fatalf("header fields = %v %v %v", data["analysis_status"], data["target_cloud"], data["include_ephemeral"])
	}
	summary := data["summary"].(map[string]any)
	want := map[string]float64{
		"total_cloud_resources": 20, "managed_by_iac": 13, "managed_by_terraform": 9,
		"managed_by_kubernetes": 3, "managed_by_crossplane": 1,
		"rogue_actionable_count": 7, "rogue_ephemeral_count": 8, "iac_coverage_percent": 65,
	}
	for key, value := range want {
		if summary[key] != value {
			t.Fatalf("summary[%s] = %v, want %v (summary=%v)", key, summary[key], value, summary)
		}
	}
	footprint := data["iac_footprint"].(map[string]any)
	if footprint["terraform_state_resources"] != float64(9) || footprint["workloads"] != float64(3) || footprint["crossplane_xrds"] != float64(0) {
		t.Fatalf("iac_footprint = %v", footprint)
	}
	byType := data["by_resource_type"].([]any)
	if len(byType) != 3 {
		t.Fatalf("by_resource_type = %d rows, want 3 (ephemeral excluded): %v", len(byType), byType)
	}
	first := byType[0].(map[string]any)
	if first["resource_type"] != "aws_s3_bucket" || first["rogue_count"] != float64(4) ||
		first["target_equivalent"] != "Blob Storage container" || first["portability_tier"] != "managed_equivalent" {
		t.Fatalf("by_resource_type[0] = %v", first)
	}
	readiness := data["migration_readiness"].(map[string]any)
	deep := readiness["deep_coupling"].(map[string]any)
	if deep["total"] != float64(4) || deep["rogue"] != float64(2) || deep["iac_managed"] != float64(2) {
		t.Fatalf("deep_coupling = %v", deep)
	}
	if readiness["codify_first_blockers"] != float64(7) {
		t.Fatalf("codify_first_blockers = %v, want 7", readiness["codify_first_blockers"])
	}
	if len(readiness["codify_first_blocker_types"].([]any)) != 3 {
		t.Fatalf("codify_first_blocker_types = %v", readiness["codify_first_blocker_types"])
	}
	byAccount := data["by_account"].([]any)
	acct := byAccount[0].(map[string]any)
	if acct["account_id"] != "111" || acct["account_name"] != "demo-prod" || acct["total"] != float64(10) || acct["rogue_ephemeral"] != float64(8) || acct["iac_coverage_percent"] != float64(60) {
		t.Fatalf("by_account[0] = %v", acct)
	}
	if env.Truth == nil || env.Truth.Basis != querycontract.TruthBasisAuthoritativeGraph {
		t.Fatalf("truth = %+v", env.Truth)
	}

	_, env = serveReplatforming(t, h, "/api/v0/replatforming/posture?include_ephemeral=true", nil)
	summary = dataMap(t, env)["summary"].(map[string]any)
	if summary["total_cloud_resources"] != float64(28) || summary["rogue_ephemeral_count"] != float64(8) || summary["rogue_actionable_count"] != float64(7) {
		t.Fatalf("include_ephemeral summary = %v", summary)
	}
	if len(dataMap(t, env)["by_resource_type"].([]any)) != 4 {
		t.Fatal("include_ephemeral=true must list the ephemeral type")
	}
}

func TestReplatformingPostureCypherBindsFiltersAndManagement(t *testing.T) {
	t.Parallel()

	g := &postureGraph{footprint: map[string]any{}}
	h := &Handler{Graph: g, Profile: querycontract.ProfileProduction}
	status, _ := serveReplatforming(t, h, "/api/v0/replatforming/posture?provider=aws&account_id=111", nil)
	if status != http.StatusOK {
		t.Fatalf("status = %d", status)
	}
	cypher := g.cyphers[0]
	for _, want := range []string{
		"MATCH (r:CloudResource)", "= $provider", "coalesce(r.account_id, '') = $account_id",
		"EXISTS { MATCH (:TerraformStateResource)-[:APPLIED_AS]->(r) }",
		"EXISTS { MATCH (:KubernetesNode)-[:BACKED_BY|EXPOSED_VIA|READS_REMOTE_SECRET]->(r) }",
		"EXISTS { MATCH (:KubernetesExternalSecret)-[:BACKED_BY|EXPOSED_VIA|READS_REMOTE_SECRET]->(r) }",
		"coalesce(r.managed_by, '') = 'crossplane'", "LIMIT $group_limit",
	} {
		if !strings.Contains(cypher, want) {
			t.Fatalf("posture cypher missing %q:\n%s", want, cypher)
		}
	}
	if strings.Contains(cypher, "allowed_scope_ids") {
		t.Fatalf("unscoped posture cypher must not bind grants:\n%s", cypher)
	}
	if g.params[0]["provider"] != "aws" || g.params[0]["account_id"] != "111" || g.params[0]["group_limit"] != replatformingPostureGroupCap+1 {
		t.Fatalf("posture params = %v", g.params[0])
	}
	if !strings.Contains(g.cyphers[1], "COUNT { MATCH (n:TerraformStateResource) } AS terraform_state_resources") {
		t.Fatalf("footprint cypher = %s", g.cyphers[1])
	}
}

func TestReplatformingRoutesScopedGrantBindsCloudAndIaCScope(t *testing.T) {
	t.Parallel()

	g := &postureGraph{footprint: map[string]any{}}
	h := &Handler{Graph: g, Profile: querycontract.ProfileProduction}
	authCtx := iacGrantScopedAuthContext([]string{iacGrantTestGrantedScope})
	if status, _ := serveReplatforming(t, h, "/api/v0/replatforming/posture", &authCtx); status != http.StatusOK {
		t.Fatalf("posture status = %d", status)
	}
	if status, _ := serveReplatforming(t, h, "/api/v0/replatforming/rogue-resources", &authCtx); status != http.StatusOK {
		t.Fatalf("rogue status = %d", status)
	}
	if len(g.cyphers) != 4 {
		t.Fatalf("reads = %d, want 4", len(g.cyphers))
	}
	for i, cypher := range g.cyphers {
		if i == 1 {
			if !strings.Contains(cypher, "WHERE n.repo_id IN $allowed_repository_ids OR n.scope_id IN $allowed_scope_ids") {
				t.Fatalf("footprint cypher missing IaC grant predicate:\n%s", cypher)
			}
		} else if !strings.Contains(cypher, "r.scope_id IN $allowed_scope_ids") {
			t.Fatalf("read %d missing CloudResource grant predicate:\n%s", i, cypher)
		}
		scopes, _ := g.params[i]["allowed_scope_ids"].([]string)
		if !slices.Equal(scopes, []string{iacGrantTestGrantedScope}) {
			t.Fatalf("read %d allowed_scope_ids = %v", i, g.params[i]["allowed_scope_ids"])
		}
	}
}

func TestReplatformingRoutesEmptyGrantReadsNothing(t *testing.T) {
	t.Parallel()

	g := &postureGraph{err: errors.New("graph must not be read")}
	h := &Handler{Graph: g, Profile: querycontract.ProfileProduction}
	authCtx := iacGrantScopedAuthContext(nil)
	for _, path := range []string{"/api/v0/replatforming/posture", "/api/v0/replatforming/rogue-resources"} {
		status, env := serveReplatforming(t, h, path, &authCtx)
		if status != http.StatusOK {
			t.Fatalf("%s status = %d, want 200", path, status)
		}
		if env.Truth == nil || env.Truth.Basis != querycontract.TruthBasisNoBackendRead {
			t.Fatalf("%s truth = %+v, want no_backend_read", path, env.Truth)
		}
	}
	if len(g.cyphers) != 0 {
		t.Fatalf("empty grant issued %d graph reads", len(g.cyphers))
	}
}

func TestReplatformingRoutesRejectInvalidParams(t *testing.T) {
	t.Parallel()

	h := &Handler{Graph: &postureGraph{}, Profile: querycontract.ProfileProduction}
	for _, path := range []string{
		"/api/v0/replatforming/posture?target_cloud=aws",
		"/api/v0/replatforming/posture?include_ephemeral=yes",
		"/api/v0/replatforming/rogue-resources?target_cloud=oracle",
		"/api/v0/replatforming/rogue-resources?limit=0",
		"/api/v0/replatforming/rogue-resources?limit=201",
		"/api/v0/replatforming/rogue-resources?limit=ten",
		"/api/v0/replatforming/rogue-resources?offset=-1",
		"/api/v0/replatforming/rogue-resources?offset=10001",
	} {
		if status, _ := serveReplatforming(t, h, path, nil); status != http.StatusBadRequest {
			t.Fatalf("%s status = %d, want 400", path, status)
		}
	}
	if status, _ := serveReplatforming(t, h, "/api/v0/replatforming/rogue-resources?limit=200&offset=10000", nil); status != http.StatusOK {
		t.Fatalf("boundary limit/offset status = %d, want 200", status)
	}
}

func TestReplatformingRoutesNeedGraph(t *testing.T) {
	t.Parallel()

	h := &Handler{Profile: querycontract.ProfileProduction}
	for _, path := range []string{"/api/v0/replatforming/posture", "/api/v0/replatforming/rogue-resources"} {
		if status, _ := serveReplatforming(t, h, path, nil); status != http.StatusServiceUnavailable {
			t.Fatalf("%s status = %d, want 503", path, status)
		}
	}
	failing := &Handler{Graph: &postureGraph{err: errors.New("boom")}, Profile: querycontract.ProfileProduction}
	if status, _ := serveReplatforming(t, failing, "/api/v0/replatforming/posture", nil); status != http.StatusInternalServerError {
		t.Fatalf("graph failure status = %d, want 500", status)
	}
	unsupported := &Handler{Graph: &postureGraph{}, Profile: querycontract.ProfileLocalLightweight}
	if status, _ := serveReplatforming(t, unsupported, "/api/v0/replatforming/rogue-resources", nil); status != http.StatusNotImplemented {
		t.Fatalf("lightweight status = %d, want 501", status)
	}
}

func TestReplatformingRogueResourcesPagesAndClassifies(t *testing.T) {
	t.Parallel()

	rows := []map[string]any{
		{"uid": "u1", "name": "logs", "resource_id": "b1", "resource_type": "aws_s3_bucket", "provider": "aws", "account_id": "111", "region": "us-east-1", "arn": "arn:aws:s3:::logs"},
		{"uid": "u2", "name": "orders", "resource_id": "t1", "resource_type": "aws_dynamodb_table", "provider": "aws", "account_id": "111", "region": "us-east-1"},
		{"uid": "u3", "name": "web", "resource_id": "i-1", "resource_type": "aws_ec2_instance", "provider": "aws", "account_id": "222", "region": "us-west-2"},
	}
	g := &postureGraph{rogueRows: rows, rogueTot: 3}
	h := &Handler{Graph: g, Profile: querycontract.ProfileProduction}

	status, env := serveReplatforming(t, h, "/api/v0/replatforming/rogue-resources?limit=2&target_cloud=kubernetes&resource_type=aws_s3_bucket&q=Logs", nil)
	if status != http.StatusOK {
		t.Fatalf("status = %d", status)
	}
	data := dataMap(t, env)
	if data["count"] != float64(2) || data["total_count"] != float64(3) || data["truncated"] != true || data["next_offset"] != float64(2) {
		t.Fatalf("page metadata = %v", data)
	}
	first := data["resources"].([]any)[0].(map[string]any)
	if first["uid"] != "u1" || first["arn"] != "arn:aws:s3:::logs" || first["ephemeral"] != false ||
		first["target_equivalent"] != "S3-compatible object store (MinIO or Rook-Ceph)" || first["migration_effort"] != "medium" {
		t.Fatalf("resources[0] = %v", first)
	}
	count, page := g.cyphers[0], g.cyphers[1]
	for _, cypher := range []string{count, page} {
		for _, want := range []string{
			"NOT EXISTS { MATCH (:TerraformStateResource)-[:APPLIED_AS]->(r) }",
			"NOT (EXISTS { MATCH (:KubernetesNode)-[:BACKED_BY|EXPOSED_VIA|READS_REMOTE_SECRET]->(r) }",
			"NOT coalesce(r.resource_type, '') IN $ephemeral_types",
			"r.resource_type = $resource_type", "CONTAINS $q",
		} {
			if !strings.Contains(cypher, want) {
				t.Fatalf("rogue cypher missing %q:\n%s", want, cypher)
			}
		}
	}
	if !strings.Contains(page, "ORDER BY account_key, type_key, name_key, uid_key\nSKIP $offset\nLIMIT $limit") {
		t.Fatalf("rogue page cypher ordering = %s", page)
	}
	if g.params[1]["limit"] != 3 || g.params[1]["offset"] != 0 || g.params[1]["q"] != "logs" {
		t.Fatalf("rogue page params = %v", g.params[1])
	}
	if _, ok := g.params[0]["limit"]; ok {
		t.Fatal("count read must not carry page limit")
	}
	ephemeral, _ := g.params[0]["ephemeral_types"].([]string)
	if !slices.Contains(ephemeral, "aws_ecs_task") {
		t.Fatalf("ephemeral_types = %v", g.params[0]["ephemeral_types"])
	}

	g2 := &postureGraph{rogueRows: rows, rogueTot: 3}
	h2 := &Handler{Graph: g2, Profile: querycontract.ProfileProduction}
	_, env = serveReplatforming(t, h2, "/api/v0/replatforming/rogue-resources?offset=2&include_ephemeral=true", nil)
	data = dataMap(t, env)
	if data["count"] != float64(1) || data["truncated"] != false {
		t.Fatalf("last page = %v", data)
	}
	if _, ok := data["next_offset"]; ok {
		t.Fatal("terminal page must omit next_offset")
	}
	if strings.Contains(g2.cyphers[0], "$ephemeral_types") {
		t.Fatalf("include_ephemeral=true must not filter ephemeral types:\n%s", g2.cyphers[0])
	}
}

// TestReplatformingRogueResourcesNextOffsetRespectsCap proves a truncated page
// at the offset cap omits next_offset and next_args, since the follow-up
// request would be rejected with 400.
func TestReplatformingRogueResourcesNextOffsetRespectsCap(t *testing.T) {
	t.Parallel()

	rows := make([]map[string]any, 10300)
	for i := range rows {
		rows[i] = map[string]any{"uid": "u", "resource_type": "aws_s3_bucket"}
	}
	h := &Handler{Graph: &postureGraph{rogueRows: rows, rogueTot: len(rows)}, Profile: querycontract.ProfileProduction}
	_, env := serveReplatforming(t, h, "/api/v0/replatforming/rogue-resources?offset=10000&limit=200", nil)
	data := dataMap(t, env)
	if data["truncated"] != true {
		t.Fatalf("truncated = %v, want true", data["truncated"])
	}
	if _, ok := data["next_offset"]; ok {
		t.Fatalf("next_offset = %v, want omitted past the offset cap", data["next_offset"])
	}
	if next := data["pagination"].(map[string]any)["next_args"]; next != nil {
		t.Fatalf("pagination.next_args = %v, want omitted past the offset cap", next)
	}

	_, env = serveReplatforming(t, h, "/api/v0/replatforming/rogue-resources?offset=9800&limit=200", nil)
	if got := dataMap(t, env)["next_offset"]; got != float64(10000) {
		t.Fatalf("next_offset at the cap = %v, want 10000", got)
	}
}

func TestReplatformingAccountNameHydrationScopedAndRogue(t *testing.T) {
	t.Parallel()

	g := &postureGraph{
		rogueRows: []map[string]any{
			{
				"uid": "cloud:aws:1", "name": "legacy-bucket", "resource_id": "legacy-bucket",
				"resource_type": "aws_s3_bucket", "provider": "aws", "account_id": "111", "region": "us-east-1",
			},
		},
		rogueTot: 1,
		accountNames: []map[string]any{
			{"account_id": "111", "account_name": "demo-prod", "priority": int64(0)},
		},
	}
	h := &Handler{Graph: g, Profile: querycontract.ProfileProduction}
	scoped := iacGrantScopedAuthContext([]string{iacGrantTestGrantedScope})

	status, env := serveReplatforming(t, h, "/api/v0/replatforming/rogue-resources?limit=10", &scoped)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	items := dataMap(t, env)["resources"].([]any)
	first := items[0].(map[string]any)
	if first["account_name"] != "demo-prod" {
		t.Fatalf("account_name = %v, want demo-prod", first["account_name"])
	}
	foundScopedNameQuery := false
	for _, c := range g.cyphers {
		if strings.Contains(c, "aws_organizations_account") && strings.Contains(c, "a.scope_id IN $allowed_scope_ids") {
			foundScopedNameQuery = true
		}
	}
	if !foundScopedNameQuery {
		t.Fatalf("expected scoped account_name hydration query with allowed_scope_ids; cyphers=%v", g.cyphers)
	}
}
