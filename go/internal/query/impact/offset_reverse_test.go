// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/impact/ownership"
	"github.com/eshu-hq/eshu/go/internal/query/impact/reverse"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/testutil"
)

// paginationField reads one field of the decoded pagination block.
func paginationField(t *testing.T, data map[string]any, key string) any {
	t.Helper()
	meta, ok := data["pagination"].(map[string]any)
	if !ok {
		t.Fatalf("pagination = %#v, want an object", data["pagination"])
	}
	return meta[key]
}

// TestTraceResourceToCodeReversePathsCountInPagination pins that page-one
// reverse provenance paths are counted by pagination.returned: a DNSRecord
// start with no direct traversal rows still returns its derived repository
// paths, and count, len(paths), and pagination.returned agree.
func TestTraceResourceToCodeReversePathsCountInPagination(t *testing.T) {
	t.Parallel()

	handler := &Handler{Neo4j: sampleDNSAndCloudFixture(), Profile: querycontract.ProfileLocalAuthoritative}
	rec := postImpact(t, handler, traceRoute, `{"start":"dns:api-a"}`, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	data := testutil.DecodeImpactEnvelopeData(t, rec)
	paths := querycontract.MapSliceValue(data, "paths")
	if len(paths) != 3 {
		t.Fatalf("paths = %#v, want 3 reverse provenance paths", paths)
	}
	if got := data["count"]; fmt.Sprint(got) != "3" {
		t.Fatalf("count = %#v, want 3", got)
	}
	if got := paginationField(t, data, "returned"); fmt.Sprint(got) != "3" {
		t.Fatalf("pagination.returned = %#v, want 3 to match count", got)
	}
	if got := data["next_offset"]; got != nil {
		t.Fatalf("next_offset = %#v, want nil: no raw traversal rows remain", got)
	}
}

// cappedOwnershipGraph is the two-tenant backend whose ownership statements
// answer RowLimit rows, so every chunk reports the checker capped.
type cappedOwnershipGraph struct {
	*twoTenantGraph
}

func (g cappedOwnershipGraph) Run(ctx context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	rows, err := g.twoTenantGraph.Run(ctx, cypher, params)
	if err != nil || !strings.Contains(cypher, "$uids") {
		return rows, err
	}
	for len(rows) < ownership.RowLimit {
		rows = append(rows, map[string]any{"uid": "pad", "repo_id": "repo-pad"})
	}
	return rows, nil
}

func (g cappedOwnershipGraph) RunSingle(ctx context.Context, cypher string, params map[string]any) (map[string]any, error) {
	rows, err := g.Run(ctx, cypher, params)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return rows[0], nil
}

// TestScopedTraceResourceToCodeCappedLastPageHasNoContinuation pins that a
// capped ownership check on the last raw page reports truncated but names no
// next_offset: no raw traversal row remains, so a continuation would only
// return an empty page.
func TestScopedTraceResourceToCodeCappedLastPageHasNoContinuation(t *testing.T) {
	t.Parallel()

	a := tenantAAuth()
	g := cappedOwnershipGraph{&twoTenantGraph{tracePaths: traceFixturePaths()}}
	rec := postImpact(t, &Handler{Neo4j: g, Profile: querycontract.ProfileLocalAuthoritative}, traceRoute, `{"start":"cr-a","limit":20}`, &a)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	data := testutil.DecodeImpactEnvelopeData(t, rec)
	if got := data["truncated"]; got != true {
		t.Fatalf("truncated = %#v, want true for a capped ownership check", got)
	}
	if got := data["next_offset"]; got != nil {
		t.Fatalf("next_offset = %#v, want nil on the last raw page", got)
	}
	if got := paginationField(t, data, "has_more"); got != false {
		t.Fatalf("pagination.has_more = %#v, want false on the last raw page", got)
	}
}

// dnsManyWorkloadsFixture gives the DNS fixture's ALB n consuming workloads,
// more than the reverse provenance fetch ceiling.
func dnsManyWorkloadsFixture(n int) *dnsProvenanceFakeGraph {
	g := sampleDNSAndCloudFixture()
	rows := make([]map[string]any, 0, n+1)
	for i := range n {
		rows = append(rows, map[string]any{
			"role":             "consuming_workload",
			"resolution_path":  "uses_workload_instance",
			"repo_id":          "repo-app",
			"repo_name":        "payments-service",
			"cloud_uid":        "cloud:alb-a",
			"instance_id":      fmt.Sprintf("wi:%03d", i),
			"instance_name":    "inst",
			"instance_env":     "prod",
			"instance_repo_id": "repo-app",
			"workload_id":      fmt.Sprintf("wl:%03d", i),
			"workload_name":    fmt.Sprintf("wl-%03d", i),
			"rel_type":         "USES",
			"rel_reason":       "uses",
		})
	}
	rows = append(rows, g.reverseRowsByUID["cloud:alb-a"][0])
	g.reverseRowsByUID["cloud:alb-a"] = rows
	return g
}

// TestInvestigateDNSRecordOffsetPagination pins the DNSRecord branch of
// resource-investigation: consuming_workloads and dns_targets are paged with
// the workload section, and a walk by next_offset never reaches an empty
// dead-end page past the reverse provenance fetch ceiling.
func TestInvestigateDNSRecordOffsetPagination(t *testing.T) {
	t.Parallel()

	g := dnsManyWorkloadsFixture(250)
	handler := &Handler{Neo4j: g, Profile: querycontract.ProfileLocalAuthoritative}
	path := "/api/v0/impact/resource-investigation"
	offset, pages, seen := 0, 0, 0
	for {
		pages++
		if pages > 5 {
			t.Fatalf("offset walk did not terminate; last offset %d", offset)
		}
		rec := postImpact(t, handler, path, fmt.Sprintf(`{"query":"dns:api-a","resource_type":"dns","limit":100,"offset":%d}`, offset), nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("offset %d: status = %d, want 200; body=%s", offset, rec.Code, rec.Body.String())
		}
		data := testutil.DecodeImpactEnvelopeData(t, rec)
		workloads := fieldValues(t, data["workloads"], "workload_id")
		if len(workloads) == 0 {
			t.Fatalf("offset %d: a continuation led to an empty dead-end page", offset)
		}
		consuming := querycontract.MapSliceValue(data, "consuming_workloads")
		if len(consuming) != len(workloads) || querycontract.StringVal(consuming[0], "workload_id") != workloads[0] {
			t.Fatalf("offset %d: consuming_workloads (%d rows) not paged with workloads (%d rows)", offset, len(consuming), len(workloads))
		}
		if targets := querycontract.MapSliceValue(data, "dns_targets"); offset > 0 && len(targets) != 0 {
			t.Fatalf("offset %d: dns_targets = %#v, want paged past the single target", offset, targets)
		}
		seen += len(workloads)
		next, ok := data["next_offset"].(float64)
		if !ok {
			break
		}
		offset = int(next)
	}
	if seen != reverse.ProvenanceFetchCeiling {
		t.Fatalf("workloads across the walk = %d, want the fetch ceiling %d", seen, reverse.ProvenanceFetchCeiling)
	}

	rec := postImpact(t, handler, path, fmt.Sprintf(`{"query":"dns:api-a","resource_type":"dns","limit":50,"offset":%d}`, reverse.ProvenanceFetchCeiling-50), nil)
	data := testutil.DecodeImpactEnvelopeData(t, rec)
	if got := data["next_offset"]; got != nil {
		t.Fatalf("next_offset at the fetch ceiling = %#v, want nil", got)
	}
	if got := data["truncated"]; got != true {
		t.Fatalf("truncated at the fetch ceiling = %#v, want true", got)
	}
}
