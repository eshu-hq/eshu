// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

func ssmHostInventoryEnvelopeRow(t *testing.T, factID, kind string, payload map[string]any) []byte {
	t.Helper()
	row := map[string]any{
		"fact_id":       factID,
		"fact_kind":     kind,
		"scope_id":      "scope-1",
		"generation_id": "gen-2",
		"is_tombstone":  false,
		"payload":       payload,
	}
	encoded, err := json.Marshal(row)
	if err != nil {
		t.Fatalf("marshal ssm host envelope row: %v", err)
	}
	return encoded
}

func TestSSMHostInventoryHandlerListsHosts(t *testing.T) {
	t.Parallel()

	appPayload := map[string]any{
		"partition": "aws", "account_id": "000000000001", "region": "us-east-1", "instance_id": "i-1",
		"resource_type": "AWS::EC2::Instance", "source_type": "AWS:Application", "schema_version": "1.0.0",
		"capture_time": "2026-10-29T22:31:19Z", "name": "alpha", "version": "1.0",
	}
	platPayload := map[string]any{
		"partition": "aws", "account_id": "000000000001", "region": "us-east-1", "instance_id": "i-1",
		"resource_type": "AWS::EC2::Instance", "source_type": "ssm_inventory",
		"platform_type": "Linux", "platform_name": "ExampleLinux",
		"capture_time": "2026-10-29T22:31:19Z", "observation_time": "2026-10-29T22:33:02Z",
	}
	db := openContentReaderTestDB(t, []contentReaderQueryResult{{
		columns: []string{"envelope"},
		rows: [][]driver.Value{
			{ssmHostInventoryEnvelopeRow(t, "a1", "aws_ssm_host_application", appPayload)},
			{ssmHostInventoryEnvelopeRow(t, "p1", "aws_ssm_host_platform", platPayload)},
		},
		queryContains: []string{
			"FROM fact_records",
			"aws_ssm_host_application",
			"aws_ssm_host_platform",
		},
	}})
	graph := ssmCommittedGraph(
		[]map[string]any{ssmReadAppNode("uid-app-1", "2026-10-29T22:31:19Z", "alpha")},
		[]map[string]any{ssmReadPlatformNode("uid-plat-1", "ssm_inventory", "2026-10-29T22:33:02Z")},
	)
	handler := &SSMHostInventoryHandler{
		Content: NewContentReader(db),
		Graph:   graph,
		Profile: ProfileProduction,
		Bounds:  ssmReadBounds,
		Now:     func() time.Time { return ssmReadNow },
	}
	mux := http.NewServeMux()
	handler.Mount(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/cloud/ssm-host-inventory?limit=10", nil)
	req.Header.Set("Accept", EnvelopeMIMEType)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", w.Code, w.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	data, _ := body["data"].(map[string]any)
	hosts, _ := data["hosts"].([]any)
	if len(hosts) != 1 {
		t.Fatalf("hosts = %d, want 1: %s", len(hosts), w.Body.String())
	}
	host, _ := hosts[0].(map[string]any)
	if host["status"] != "successful" {
		t.Fatalf("status = %v, want successful: %s", host["status"], w.Body.String())
	}
	if host["instance_id"] != "i-1" {
		t.Fatalf("instance_id = %v, want i-1", host["instance_id"])
	}
}

func TestSSMHostInventoryHandlerRejectsUnknownStatus(t *testing.T) {
	t.Parallel()

	handler := &SSMHostInventoryHandler{Bounds: ssmReadBounds}
	mux := http.NewServeMux()
	handler.Mount(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/cloud/ssm-host-inventory?status=haunted", nil)
	req.Header.Set("Accept", EnvelopeMIMEType)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 for an unknown status filter", w.Code)
	}
}

func TestSSMHostInventoryHandlerRefusesWithoutBounds(t *testing.T) {
	t.Parallel()

	handler := &SSMHostInventoryHandler{Profile: ProfileProduction}
	mux := http.NewServeMux()
	handler.Mount(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/cloud/ssm-host-inventory", nil)
	req.Header.Set("Accept", EnvelopeMIMEType)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503 fail-closed without freshness bounds", w.Code)
	}
}

func TestSSMHostInventoryHandlerResponseCarriesNoFindings(t *testing.T) {
	t.Parallel()

	db := openContentReaderTestDB(t, []contentReaderQueryResult{{
		columns: []string{"envelope"},
		rows:    [][]driver.Value{},
	}})
	graph := ssmCommittedGraph(
		[]map[string]any{ssmReadAppNode("uid-app-1", "2026-10-29T22:31:19Z", "alpha")},
		nil,
	)
	handler := &SSMHostInventoryHandler{
		Content: NewContentReader(db),
		Graph:   graph,
		Profile: ProfileProduction,
		Bounds:  ssmReadBounds,
		Now:     func() time.Time { return ssmReadNow },
	}
	mux := http.NewServeMux()
	handler.Mount(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/cloud/ssm-host-inventory", nil)
	req.Header.Set("Accept", EnvelopeMIMEType)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", w.Code, w.Body.String())
	}
	for _, key := range []string{`"vulnerability"`, `"os_package"`, `"supply_chain_impact"`, `"purl"`, `"image_digest"`} {
		if strings.Contains(w.Body.String(), key) {
			t.Fatalf("response carries %s: observations must never synthesize findings", key)
		}
	}
}

func TestSSMHostInventoryPlatformFiltersAndSummarizeHostInventory(t *testing.T) {
	t.Parallel()

	platUbuntuEOL := ssmReadPlatformNode("uid-plat-ubuntu", "ssm_inventory", "2026-10-29T22:33:02Z")
	platUbuntuEOL["platform_name"] = "Ubuntu"
	platUbuntuEOL["platform_version"] = "20.04.6"

	platAL2023 := ssmReadPlatformNode("uid-plat-al2023", "ssm_inventory", "2026-10-29T22:33:02Z")
	platAL2023["instance_id"] = "i-2"
	platAL2023["platform_name"] = "Amazon Linux"
	platAL2023["platform_version"] = "2023"

	app2 := ssmReadAppNode("uid-app-2", "2026-10-29T22:31:19Z", "beta")
	app2["instance_id"] = "i-2"

	mkHandler := func() *SSMHostInventoryHandler {
		db := openContentReaderTestDB(t, []contentReaderQueryResult{{
			columns: []string{"envelope"},
			rows:    [][]driver.Value{},
		}})
		graph := ssmCommittedGraph(
			[]map[string]any{ssmReadAppNode("uid-app-1", "2026-10-29T22:31:19Z", "alpha"), app2},
			[]map[string]any{platUbuntuEOL, platAL2023},
		)
		return &SSMHostInventoryHandler{
			Content: NewContentReader(db),
			Graph:   graph,
			Profile: ProfileProduction,
			Bounds:  ssmReadBounds,
			Now:     func() time.Time { return ssmReadNow },
		}
	}

	t.Run("platform_name, platform_version, and eol_only filter list response", func(t *testing.T) {
		t.Parallel()
		mux := http.NewServeMux()
		mkHandler().Mount(mux)
		req := httptest.NewRequest(http.MethodGet, "/api/v0/cloud/ssm-host-inventory?platform_name=ubuntu&platform_version=20.04&eol_only=true&limit=10", nil)
		req.Header.Set("Accept", EnvelopeMIMEType)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
		}
		var env struct {
			Data struct {
				Hosts []map[string]any `json:"hosts"`
			} `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if len(env.Data.Hosts) != 1 || env.Data.Hosts[0]["instance_id"] != "i-1" || env.Data.Hosts[0]["eol_status"] != "eol" {
			t.Fatalf("unexpected filtered hosts: %+v", env.Data.Hosts)
		}
	})

	t.Run("summary aggregates EOL counts and group_by platform_name", func(t *testing.T) {
		t.Parallel()
		mux := http.NewServeMux()
		mkHandler().Mount(mux)
		req := httptest.NewRequest(http.MethodGet, "/api/v0/cloud/ssm-host-inventory/summary?group_by=platform_name&limit=10", nil)
		req.Header.Set("Accept", EnvelopeMIMEType)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
		}
		var env struct {
			Data ssmHostInventorySummary `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if env.Data.TotalHosts != 2 || env.Data.EOLHosts != 1 || env.Data.SupportedHosts != 1 || len(env.Data.Groups) != 2 {
			t.Fatalf("unexpected summary: %+v", env.Data)
		}
	})

	t.Run("summary rejects invalid group_by and invalid eol_only", func(t *testing.T) {
		t.Parallel()
		mux := http.NewServeMux()
		(&SSMHostInventoryHandler{Profile: ProfileProduction, Bounds: ssmReadBounds}).Mount(mux)
		for _, u := range []string{
			"/api/v0/cloud/ssm-host-inventory?eol_only=notbool",
			"/api/v0/cloud/ssm-host-inventory/summary?group_by=bogus",
			"/api/v0/cloud/ssm-host-inventory/summary?limit=999",
		} {
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, u, nil))
			if w.Code != http.StatusBadRequest {
				t.Fatalf("%s status=%d want 400", u, w.Code)
			}
		}
	})

	t.Run("summary skips application SQL and committed app Cypher reads", func(t *testing.T) {
		t.Parallel()
		sqlText, _ := buildSSMHostActiveFactsSQL(ssmHostInventoryFilter{SkipApplications: true, Limit: 10})
		if strings.Contains(sqlText, "aws_ssm_host_application") {
			t.Fatalf("SkipApplications SQL must not query aws_ssm_host_application:\n%s", sqlText)
		}
		if !strings.Contains(sqlText, "fact_records.fact_kind = 'aws_ssm_host_platform'") {
			t.Fatalf("SkipApplications SQL missing platform predicate:\n%s", sqlText)
		}
		recGraph := &recordingSSMGraph{inner: ssmCommittedGraph(
			[]map[string]any{ssmReadAppNode("uid-app-1", "2026-10-29T22:31:19Z", "alpha")},
			[]map[string]any{platUbuntuEOL},
		)}
		db := openContentReaderTestDB(t, []contentReaderQueryResult{{
			columns: []string{"envelope"},
			rows:    [][]driver.Value{},
		}})
		summary, err := SummarizeSSMHostInventory(
			context.Background(), recGraph, NewContentReader(db),
			ssmHostInventoryFilter{AllScopes: true}, "platform_name", 10, ssmReadBounds, ssmReadNow,
		)
		if err != nil {
			t.Fatalf("SummarizeSSMHostInventory err = %v", err)
		}
		if summary.TotalHosts != 1 || summary.EOLHosts != 1 {
			t.Fatalf("unexpected summary = %+v", summary)
		}
		for _, q := range recGraph.queries {
			if q == ssmCommitNodesAppsCypher {
				t.Fatalf("SummarizeSSMHostInventory must not run ssmCommitNodesAppsCypher")
			}
		}
	})

	t.Run("eol_only filters before host paging so filtered pages are full and cursors stable", func(t *testing.T) {
		t.Parallel()
		// i-1 is non-EOL AL2023 (sorts before i-2); i-2 is EOL Ubuntu 20.04; i-3 is EOL Ubuntu 18.04.
		platAL2023First := ssmReadPlatformNode("uid-plat-1", "ssm_inventory", "2026-10-29T22:33:02Z")
		platAL2023First["instance_id"] = "i-1"
		platAL2023First["platform_name"] = "Amazon Linux"
		platAL2023First["platform_version"] = "2023"

		platEOLSecond := ssmReadPlatformNode("uid-plat-2", "ssm_inventory", "2026-10-29T22:33:02Z")
		platEOLSecond["instance_id"] = "i-2"
		platEOLSecond["platform_name"] = "Ubuntu"
		platEOLSecond["platform_version"] = "20.04"

		platEOLThird := ssmReadPlatformNode("uid-plat-3", "ssm_inventory", "2026-10-29T22:33:02Z")
		platEOLThird["instance_id"] = "i-3"
		platEOLThird["platform_name"] = "Ubuntu"
		platEOLThird["platform_version"] = "18.04"

		mkPageHandler := func() *SSMHostInventoryHandler {
			db := openContentReaderTestDB(t, []contentReaderQueryResult{{
				columns: []string{"envelope"},
				rows:    [][]driver.Value{},
			}})
			return &SSMHostInventoryHandler{
				Graph:   ssmCommittedGraph(nil, []map[string]any{platAL2023First, platEOLSecond, platEOLThird}),
				Content: NewContentReader(db),
				Bounds:  ssmReadBounds,
				Now:     func() time.Time { return ssmReadNow },
				Profile: ProfileProduction,
			}
		}

		// Page 1 (limit=1&eol_only=true) must skip non-EOL i-1 and return i-2 with next_cursor="1".
		mux1 := http.NewServeMux()
		mkPageHandler().Mount(mux1)
		req1 := httptest.NewRequest(http.MethodGet, "/api/v0/cloud/ssm-host-inventory?eol_only=true&limit=1", nil)
		req1.Header.Set("Accept", EnvelopeMIMEType)
		w1 := httptest.NewRecorder()
		mux1.ServeHTTP(w1, req1)
		if w1.Code != http.StatusOK {
			t.Fatalf("page 1 status=%d body=%s", w1.Code, w1.Body.String())
		}
		var env1 struct {
			Data struct {
				Hosts      []ssmHostView `json:"hosts"`
				NextCursor string        `json:"next_cursor"`
			} `json:"data"`
		}
		if err := json.Unmarshal(w1.Body.Bytes(), &env1); err != nil {
			t.Fatalf("decode page 1: %v", err)
		}
		if len(env1.Data.Hosts) != 1 || env1.Data.Hosts[0].InstanceID != "i-2" || env1.Data.NextCursor != "1" {
			t.Fatalf("page 1 = %+v, want [i-2] with next_cursor=1", env1.Data)
		}

		// Page 2 (cursor=1&eol_only=true&limit=1) must return i-3 with empty next_cursor.
		mux2 := http.NewServeMux()
		mkPageHandler().Mount(mux2)
		req2 := httptest.NewRequest(http.MethodGet, "/api/v0/cloud/ssm-host-inventory?eol_only=true&limit=1&cursor=1", nil)
		req2.Header.Set("Accept", EnvelopeMIMEType)
		w2 := httptest.NewRecorder()
		mux2.ServeHTTP(w2, req2)
		if w2.Code != http.StatusOK {
			t.Fatalf("page 2 status=%d body=%s", w2.Code, w2.Body.String())
		}
		var env2 struct {
			Data struct {
				Hosts      []ssmHostView `json:"hosts"`
				NextCursor string        `json:"next_cursor"`
			} `json:"data"`
		}
		if err := json.Unmarshal(w2.Body.Bytes(), &env2); err != nil {
			t.Fatalf("decode page 2: %v", err)
		}
		if len(env2.Data.Hosts) != 1 || env2.Data.Hosts[0].InstanceID != "i-3" || env2.Data.NextCursor != "" {
			t.Fatalf("page 2 = %+v, want [i-3] with empty next_cursor", env2.Data)
		}
	})

	t.Run("summary enforces 4 KiB byte budget via binary search with truth.truncated", func(t *testing.T) {
		t.Parallel()
		plats := make([]map[string]any, 120)
		for i := range plats {
			p := ssmReadPlatformNode(fmt.Sprintf("uid-plat-%03d", i), "ssm_inventory", "2026-10-29T22:33:02Z")
			p["instance_id"] = fmt.Sprintf("i-%03d", i)
			p["platform_name"] = fmt.Sprintf("Ubuntu-%03d-%s", i, strings.Repeat("x", 48))
			p["platform_version"] = "20.04"
			plats[i] = p
		}
		db := openContentReaderTestDB(t, []contentReaderQueryResult{{
			columns: []string{"envelope"},
			rows:    [][]driver.Value{},
		}})
		h := &SSMHostInventoryHandler{
			Content: NewContentReader(db),
			Graph:   ssmCommittedGraph(nil, plats),
			Profile: ProfileProduction,
			Bounds:  ssmReadBounds,
			Now:     func() time.Time { return ssmReadNow },
		}
		mux := http.NewServeMux()
		h.Mount(mux)
		req := httptest.NewRequest(http.MethodGet, "/api/v0/cloud/ssm-host-inventory/summary?group_by=platform_name&limit=200", nil)
		req.Header.Set("Accept", EnvelopeMIMEType)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
		}
		if w.Body.Len() > ssmHostInventoryMaxSummaryResponseBytes {
			t.Fatalf("summary response %d bytes exceeds %d ceiling", w.Body.Len(), ssmHostInventoryMaxSummaryResponseBytes)
		}
		var env struct {
			Data  ssmHostInventorySummary      `json:"data"`
			Truth *querycontract.TruthEnvelope `json:"truth"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if !env.Data.Truncated || env.Truth == nil || !env.Truth.Truncated || len(env.Data.Groups) >= len(plats) {
			t.Fatalf("expected truncated summary, got data.truncated=%v truth=%+v groups=%d", env.Data.Truncated, env.Truth, len(env.Data.Groups))
		}
	})
}

type recordingSSMGraph struct {
	inner   GraphQuery
	queries []string
}

func (g *recordingSSMGraph) Run(ctx context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	g.queries = append(g.queries, cypher)
	return g.inner.Run(ctx, cypher, params)
}

func (g *recordingSSMGraph) RunSingle(ctx context.Context, cypher string, params map[string]any) (map[string]any, error) {
	g.queries = append(g.queries, cypher)
	return g.inner.RunSingle(ctx, cypher, params)
}

func TestSSMHostInventoryPaginationAndSummaryOffset(t *testing.T) {
	t.Parallel()

	plat1 := ssmReadPlatformNode("uid-plat-1", "ssm_inventory", "2026-10-29T22:33:02Z")
	plat1["instance_id"] = "i-1"
	plat1["platform_name"] = "Ubuntu"
	plat1["platform_version"] = "20.04"

	plat2 := ssmReadPlatformNode("uid-plat-2", "ssm_inventory", "2026-10-29T22:33:02Z")
	plat2["instance_id"] = "i-2"
	plat2["platform_name"] = "Amazon Linux"
	plat2["platform_version"] = "2023"

	plat3 := ssmReadPlatformNode("uid-plat-3", "ssm_inventory", "2026-10-29T22:33:02Z")
	plat3["instance_id"] = "i-3"
	plat3["platform_name"] = "Debian"
	plat3["platform_version"] = "12"

	mkHandler := func() *SSMHostInventoryHandler {
		db := openContentReaderTestDB(t, []contentReaderQueryResult{{
			columns: []string{"envelope"},
			rows:    [][]driver.Value{},
		}})
		return &SSMHostInventoryHandler{
			Content: NewContentReader(db),
			Graph:   ssmCommittedGraph(nil, []map[string]any{plat1, plat2, plat3}),
			Profile: ProfileProduction,
			Bounds:  ssmReadBounds,
			Now:     func() time.Time { return ssmReadNow },
		}
	}

	t.Run("list emits count limit truncated and cursor pagination metadata", func(t *testing.T) {
		t.Parallel()
		mux := http.NewServeMux()
		mkHandler().Mount(mux)
		req := httptest.NewRequest(http.MethodGet, "/api/v0/cloud/ssm-host-inventory?limit=2", nil)
		req.Header.Set("Accept", EnvelopeMIMEType)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
		}
		var env ResponseEnvelope
		if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		data := env.Data.(map[string]any)
		if data["count"] != float64(2) || data["limit"] != float64(2) || data["truncated"] != true || data["next_cursor"] != "2" {
			t.Fatalf("unexpected list data: %#v", data)
		}
		pm, ok := data["pagination"].(map[string]any)
		if !ok || pm["mode"] != "cursor" || pm["has_more"] != true || pm["suggested_rollup_tool"] != "count_ssm_host_inventory" {
			t.Fatalf("pagination = %#v", data["pagination"])
		}
		nextArgs, _ := pm["next_args"].(map[string]any)
		if nextArgs["cursor"] != "2" {
			t.Fatalf("pagination.next_args = %#v, want cursor=2", nextArgs)
		}
	})

	t.Run("summary supports offset pagination and rejects invalid offset", func(t *testing.T) {
		t.Parallel()
		mux := http.NewServeMux()
		mkHandler().Mount(mux)

		for _, bad := range []string{"-1", "10001", "abc"} {
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v0/cloud/ssm-host-inventory/summary?offset="+bad, nil))
			if w.Code != http.StatusBadRequest {
				t.Fatalf("offset=%s status=%d, want 400", bad, w.Code)
			}
		}

		req := httptest.NewRequest(http.MethodGet, "/api/v0/cloud/ssm-host-inventory/summary?group_by=platform_name&limit=1&offset=1", nil)
		req.Header.Set("Accept", EnvelopeMIMEType)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
		}
		var env ResponseEnvelope
		if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		data := env.Data.(map[string]any)
		if data["count"] != float64(1) || data["total_groups"] != float64(3) || data["offset"] != float64(1) || data["next_offset"] != float64(2) {
			t.Fatalf("unexpected summary data: %#v", data)
		}
		pm := data["pagination"].(map[string]any)
		if pm["mode"] != "offset" || pm["total_count"] != float64(3) || pm["total_count_accuracy"] != "exact" || pm["has_more"] != true {
			t.Fatalf("pagination = %#v", pm)
		}
		nextArgs := pm["next_args"].(map[string]any)
		if nextArgs["offset"] != float64(2) {
			t.Fatalf("pagination.next_args = %#v, want offset=2", nextArgs)
		}
	})
}
