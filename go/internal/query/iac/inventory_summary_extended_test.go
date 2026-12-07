// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iac

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestIaCReadModelLabelsIncludeTerraformBackend(t *testing.T) {
	t.Parallel()

	if !slices.Contains(iacReadModelLabels, resourceKindLabels[resourceKindBackend]) {
		t.Fatalf("iacReadModelLabels = %v, want to include %q so list.go TerraformBackend CASE is reachable",
			iacReadModelLabels, resourceKindLabels[resourceKindBackend])
	}
}

func TestIaCResourcesExtendedKindFacetsIncludeBackendAndStateResource(t *testing.T) {
	t.Parallel()

	t.Run("kind=backend&include_facets=true surfaces backend and state-resource totals", func(t *testing.T) {
		t.Parallel()

		// Stub DB where ReadModelReady returns false (CTE path) and the summary query
		// receives facet rows including backend and state-resource.
		var seenSQL []string
		db := sql.OpenDB(&recordingExtendedConnector{
			onQuery: func(q string) ([]string, [][]driver.Value) {
				seenSQL = append(seenSQL, q)
				if strings.Contains(q, "infra_resource_entity_backfill_markers") {
					return []string{"ready"}, [][]driver.Value{{false}}
				}
				if strings.Contains(q, "FROM current_iac") && strings.Contains(q, "ORDER BY current_iac.entity_name") {
					return []string{"entity_id", "entity_name", "generation_id"}, [][]driver.Value{
						{"be-1", "s3", "gen-1"},
					}
				}
				return []string{"dimension", "kind", "value", "item_count", "facet_rank"}, [][]driver.Value{
					{"kind", "resource", "resource", int64(2), int64(1)},
					{"kind", "backend", "backend", int64(1), int64(1)},
					{"kind", "state-resource", "state-resource", int64(3), int64(1)},
					{"type", "backend", "s3", int64(1), int64(1)},
					{"type", "state-resource", "aws_s3_bucket", int64(3), int64(1)},
				}
			},
		})
		t.Cleanup(func() { _ = db.Close() })

		graph := &stubIaCResourceGraph{rows: []map[string]any{
			{
				"id": "be-1", "name": "s3", "type": "s3", "provider": "terraform",
				"repo_id": "repository:infra", "generation_id": "gen-1",
			},
		}}
		handler := &Handler{Graph: graph, Inventory: NewPostgresIaCInventoryStore(db)}
		mux := http.NewServeMux()
		handler.Mount(mux)

		req := httptest.NewRequest(http.MethodGet, "/api/v0/iac/resources?kind=backend&include_facets=true&limit=10", nil)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		if got, want := w.Code, http.StatusOK; got != want {
			t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
		}
		var resp struct {
			Summary InventorySummary `json:"summary"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		if resp.Summary.Total != 6 || resp.Summary.ByKind[resourceKindBackend] != 1 || resp.Summary.ByKind[resourceKindStateResource] != 3 {
			t.Fatalf("summary = %+v, want total=6 backend=1 state-resource=3", resp.Summary)
		}
		sawBackendSummarySQL := false
		for _, q := range seenSQL {
			if strings.Contains(q, "WHEN 'TerraformBackend' THEN 'backend'") && strings.Contains(q, "terraform_state_resource") {
				sawBackendSummarySQL = true
			}
		}
		if !sawBackendSummarySQL {
			t.Fatalf("expected extended summary SQL covering TerraformBackend and terraform_state_resource; saw queries:\n%s", strings.Join(seenSQL, "\n---\n"))
		}
	})

	t.Run("default kind=resource&include_facets=true preserves legacy three-kind summary contract", func(t *testing.T) {
		t.Parallel()

		var seenSQL []string
		db := sql.OpenDB(&recordingExtendedConnector{
			onQuery: func(q string) ([]string, [][]driver.Value) {
				seenSQL = append(seenSQL, q)
				if strings.Contains(q, "infra_resource_entity_backfill_markers") {
					return []string{"ready"}, [][]driver.Value{{false}}
				}
				if strings.Contains(q, "FROM current_iac") && strings.Contains(q, "ORDER BY current_iac.entity_name") {
					return []string{"entity_id", "entity_name", "generation_id"}, [][]driver.Value{
						{"res-1", "aws_s3_bucket.app", "generation-active"},
					}
				}
				return []string{"dimension", "kind", "value", "item_count", "facet_rank"}, [][]driver.Value{
					{"kind", "resource", "resource", int64(1), int64(1)},
				}
			},
		})
		t.Cleanup(func() { _ = db.Close() })

		graph := &stubIaCResourceGraph{rows: []map[string]any{
			iacResourceRepoNode("res-1", "aws_s3_bucket.app", "aws_s3_bucket", "aws", "repository:infra"),
		}}
		handler := &Handler{Graph: graph, Inventory: NewPostgresIaCInventoryStore(db)}
		mux := http.NewServeMux()
		handler.Mount(mux)

		req := httptest.NewRequest(http.MethodGet, "/api/v0/iac/resources?limit=10&include_facets=true", nil)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		if got, want := w.Code, http.StatusOK; got != want {
			t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
		}
		for _, q := range seenSQL {
			if strings.Contains(q, "terraform_state_resource") {
				t.Fatalf("default kind=resource summary must not query terraform_state_resource:\n%s", q)
			}
		}
	})

	t.Run("kind=backend&include_facets=true on ready read-model path uses infra_resource_entities with TerraformBackend and merges state-resource facets", func(t *testing.T) {
		t.Parallel()

		var seenSQL []string
		db := sql.OpenDB(&recordingExtendedConnector{
			onQuery: func(q string) ([]string, [][]driver.Value) {
				seenSQL = append(seenSQL, q)
				if strings.Contains(q, "infra_resource_entity_backfill_markers") {
					return []string{"ready"}, [][]driver.Value{{true}}
				}
				if strings.Contains(q, "SELECT entity_id, entity_name, generation_id") {
					return []string{"entity_id", "entity_name", "generation_id"}, [][]driver.Value{
						{"be-1", "s3", ""},
					}
				}
				if strings.Contains(q, "FROM infra_resource_entities") {
					return []string{"dimension", "kind", "value", "item_count", "facet_rank"}, [][]driver.Value{
						{"kind", "resource", "resource", int64(2), int64(1)},
						{"kind", "backend", "backend", int64(1), int64(1)},
						{"type", "backend", "s3", int64(1), int64(1)},
						{"module", "", "ecs", int64(2), int64(1)},
						{"repository", "", "repository:infra", int64(3), int64(1)},
					}
				}
				return []string{"dimension", "kind", "value", "item_count", "facet_rank"}, [][]driver.Value{
					{"kind", "state-resource", "state-resource", int64(4), int64(1)},
					{"type", "state-resource", "aws_ecs_cluster", int64(4), int64(1)},
					{"module", "", "ecs", int64(3), int64(1)},
					{"repository", "", "repository:infra", int64(1), int64(1)},
				}
			},
		})
		t.Cleanup(func() { _ = db.Close() })

		graph := &stubIaCResourceGraph{rows: []map[string]any{
			{
				"id": "be-1", "name": "s3", "type": "s3", "provider": "terraform",
				"repo_id": "repository:infra", "generation_id": "gen-1",
			},
		}}
		handler := &Handler{Graph: graph, Inventory: NewPostgresIaCInventoryStore(db)}
		mux := http.NewServeMux()
		handler.Mount(mux)

		req := httptest.NewRequest(http.MethodGet, "/api/v0/iac/resources?kind=backend&include_facets=true&limit=10", nil)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		if got, want := w.Code, http.StatusOK; got != want {
			t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
		}
		var resp struct {
			Summary InventorySummary `json:"summary"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		if resp.Summary.Total != 7 || resp.Summary.ByKind[resourceKindBackend] != 1 || resp.Summary.ByKind[resourceKindStateResource] != 4 {
			t.Fatalf("summary = %+v, want total=7 backend=1 state-resource=4", resp.Summary)
		}
		if len(resp.Summary.Modules) != 1 || resp.Summary.Modules[0].Value != "ecs" || resp.Summary.Modules[0].Count != 5 {
			t.Fatalf("merged modules = %+v, want [{ecs 5}]", resp.Summary.Modules)
		}
		if len(resp.Summary.Repositories) != 1 || resp.Summary.Repositories[0].Value != "repository:infra" || resp.Summary.Repositories[0].Count != 4 {
			t.Fatalf("merged repositories = %+v, want [{repository:infra 4}]", resp.Summary.Repositories)
		}
		sawTableSummary := false
		for _, q := range seenSQL {
			if strings.Contains(q, "FROM infra_resource_entities") && strings.Contains(q, "WHEN 'TerraformBackend' THEN 'backend'") {
				sawTableSummary = true
			}
		}
		if !sawTableSummary {
			t.Fatalf("expected read-model table summary with TerraformBackend mapping")
		}
	})

	t.Run("extended summary SQL enforces scoped grants and redacts ungranted state-resource repo facets", func(t *testing.T) {
		t.Parallel()
		for _, want := range []string{
			"WHEN 'TerraformBackend' THEN 'backend'",
			"fact.fact_kind = 'terraform_state_resource'",
			"fact.scope_id = ANY($3::text[])",
			"WHEN NOT $1::boolean OR repo_id = ANY($2::text[]) THEN repo_id",
		} {
			if !strings.Contains(inventoryExtendedSummarySQL, want) {
				t.Fatalf("inventoryExtendedSummarySQL missing %q", want)
			}
		}
	})
}

type recordingExtendedConnector struct {
	onQuery func(string) ([]string, [][]driver.Value)
}

func (c *recordingExtendedConnector) Connect(context.Context) (driver.Conn, error) {
	return &recordingExtendedConn{onQuery: c.onQuery}, nil
}

func (c *recordingExtendedConnector) Driver() driver.Driver { return nil }

type recordingExtendedConn struct {
	onQuery func(string) ([]string, [][]driver.Value)
}

func (c *recordingExtendedConn) Prepare(string) (driver.Stmt, error) { return nil, nil }
func (c *recordingExtendedConn) Close() error                        { return nil }
func (c *recordingExtendedConn) Begin() (driver.Tx, error)           { return nil, nil }
func (c *recordingExtendedConn) CheckNamedValue(*driver.NamedValue) error {
	return nil
}

func (c *recordingExtendedConn) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	cols, rows := c.onQuery(query)
	return &staticDriverRows{cols: cols, rows: rows}, nil
}
