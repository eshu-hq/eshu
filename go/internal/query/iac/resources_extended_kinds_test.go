// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iac

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

type stubModuleMetadataInventoryStore struct {
	stubIaCInventoryStore
	moduleMeta      map[ModuleMetadataKey]ModuleMetadata
	moduleMetaCalls int
}

func (s *stubModuleMetadataInventoryStore) LookupModuleMetadata(
	_ context.Context,
	_ []ModuleMetadataKey,
	_ querycontract.RepositoryAccessFilter,
) (map[ModuleMetadataKey]ModuleMetadata, error) {
	s.moduleMetaCalls++
	return s.moduleMeta, nil
}

func TestIaCResourcesModuleSurfacesSourceAndVersionFromGraphAndFileFacts(t *testing.T) {
	t.Parallel()

	graph := &stubIaCResourceGraph{rows: []map[string]any{
		{
			"id":            "mod-1",
			"name":          "vpc",
			"repo_id":       "repository:infra",
			"relative_path": "env/prod/main.tf",
			"line_number":   int64(12),
			"source":        "",
			"version":       "",
			"generation_id": "gen-1",
		},
		{
			"id":            "mod-2",
			"name":          "eks",
			"repo_id":       "repository:infra",
			"relative_path": "env/prod/eks.tf",
			"line_number":   int64(5),
			"source":        "terraform-aws-modules/eks/aws",
			"version":       "~> 20.0",
			"generation_id": "gen-1",
		},
	}}
	store := &stubModuleMetadataInventoryStore{
		stubIaCInventoryStore: stubIaCInventoryStore{
			candidates: []InventoryCandidate{
				{ID: "mod-1", Name: "vpc", GenerationID: "gen-1"},
				{ID: "mod-2", Name: "eks", GenerationID: "gen-1"},
			},
		},
		moduleMeta: map[ModuleMetadataKey]ModuleMetadata{
			{RepoID: "repository:infra", RelativePath: "env/prod/main.tf", Name: "vpc", LineNumber: 12}: {
				Source:  "terraform-aws-modules/vpc/aws",
				Version: "~> 5.1",
			},
		},
	}
	handler := &Handler{Graph: graph, Inventory: store}
	mux := http.NewServeMux()
	handler.Mount(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/iac/resources?kind=module&limit=10", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if got, want := w.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
	}
	if store.moduleMetaCalls != 1 {
		t.Fatalf("moduleMetaCalls = %d, want 1", store.moduleMetaCalls)
	}
	body := decodeIaCResourceList(t, w)
	if len(body.Resources) != 2 {
		t.Fatalf("resources len = %d, want 2", len(body.Resources))
	}
	if got := body.Resources[0]; got.Source != "terraform-aws-modules/vpc/aws" || got.Version != "~> 5.1" {
		t.Fatalf("mod-1 = %+v, want source/version from parsed_file_data fallback", got)
	}
	if got := body.Resources[1]; got.Source != "terraform-aws-modules/eks/aws" || got.Version != "~> 20.0" {
		t.Fatalf("mod-2 = %+v, want source/version from graph", got)
	}
}

func TestIaCResourcesAcceptsStateResourceAndBackendKinds(t *testing.T) {
	t.Parallel()

	t.Run("state-resource maps config_repo_id path address", func(t *testing.T) {
		t.Parallel()
		graph := &stubIaCResourceGraph{rows: []map[string]any{
			{
				"id":            "tsr-1",
				"name":          "module.app.aws_s3_bucket.assets",
				"resource_name": "assets",
				"type":          "aws_s3_bucket",
				"provider":      "aws",
				"repo_id":       "repository:infra-prod",
				"relative_path": "tfstate://s3/abc123",
				"line_number":   int64(1),
				"generation_id": "gen-state-1",
			},
		}}
		handler := newIaCResourceTestHandler(graph)
		mux := http.NewServeMux()
		handler.Mount(mux)

		req := httptest.NewRequest(http.MethodGet, "/api/v0/iac/resources?kind=state-resource&limit=10", nil)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		if got, want := w.Code, http.StatusOK; got != want {
			t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
		}
		if !strings.Contains(graph.lastCypher, "MATCH (n:TerraformStateResource)") {
			t.Fatalf("cypher missing TerraformStateResource anchor: %s", graph.lastCypher)
		}
		if !strings.Contains(graph.lastCypher, "n.config_repo_id") || !strings.Contains(graph.lastCypher, "n.path") || !strings.Contains(graph.lastCypher, "n.address") {
			t.Fatalf("cypher missing state-resource field mappings: %s", graph.lastCypher)
		}
		body := decodeIaCResourceList(t, w)
		if body.Kind != "state-resource" || len(body.Resources) != 1 {
			t.Fatalf("unexpected response: %+v", body)
		}
		got := body.Resources[0]
		if got.Name != "module.app.aws_s3_bucket.assets" || got.RepoID != "repository:infra-prod" || got.RelativePath != "tfstate://s3/abc123" || got.Module != "app" {
			t.Fatalf("state-resource row = %+v, want mapped name/repo_id/relative_path/module", got)
		}
	})

	t.Run("state-resource falls back to graph config_repo_id and MATCHES_STATE for repository filter and repo_id hydration", func(t *testing.T) {
		t.Parallel()
		allCandidates := []InventoryCandidate{
			{ID: "tsr-other", Name: "aws_s3_bucket.other", GenerationID: "gen-1"},
			{ID: "tsr-match-edge", Name: "aws_s3_bucket.matched", GenerationID: "gen-1"},
			{ID: "tsr-config-prop", Name: "aws_ecs_cluster.prod", GenerationID: "gen-1"},
		}
		store := &filteringStateInventoryStore{all: allCandidates}
		graph := &routingIaCGraph{runFn: func(cypher string, params map[string]any) ([]map[string]any, error) {
			if strings.Contains(cypher, "MATCHES_STATE") {
				return []map[string]any{
					{"uid": "tsr-match-edge", "repo_id": "repository:infra-prod"},
				}, nil
			}
			return []map[string]any{
				{
					"id": "tsr-other", "name": "aws_s3_bucket.other", "resource_name": "other",
					"type": "aws_s3_bucket", "provider": "aws", "repo_id": "repository:other-repo",
					"relative_path": "tfstate://s3/other", "generation_id": "gen-1",
				},
				{
					"id": "tsr-match-edge", "name": "aws_s3_bucket.matched", "resource_name": "matched",
					"type": "aws_s3_bucket", "provider": "aws", "repo_id": "",
					"relative_path": "tfstate://s3/matched", "generation_id": "gen-1",
				},
				{
					"id": "tsr-config-prop", "name": "aws_ecs_cluster.prod", "resource_name": "prod",
					"type": "aws_ecs_cluster", "provider": "aws", "repo_id": "repository:infra-prod",
					"relative_path": "tfstate://s3/prod", "generation_id": "gen-1",
				},
			}, nil
		}}
		handler := &Handler{Graph: graph, Inventory: store}
		mux := http.NewServeMux()
		handler.Mount(mux)

		req := httptest.NewRequest(http.MethodGet, "/api/v0/iac/resources?kind=state-resource&repository=repository:infra-prod&limit=10", nil)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		if got, want := w.Code, http.StatusOK; got != want {
			t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
		}
		body := decodeIaCResourceList(t, w)
		if len(body.Resources) != 2 {
			t.Fatalf("resources len = %d, want 2: %+v", len(body.Resources), body.Resources)
		}
		if body.Resources[0].ID != "tsr-match-edge" || body.Resources[0].RepoID != "repository:infra-prod" ||
			body.Resources[1].ID != "tsr-config-prop" || body.Resources[1].RepoID != "repository:infra-prod" {
			t.Fatalf("unexpected filtered state-resources: %+v", body.Resources)
		}

		// Scoped token without grant for repository:other-repo must fail closed cleanly.
		scopedReq := httptest.NewRequest(http.MethodGet, "/api/v0/iac/resources?kind=state-resource&repository=repository:other-repo&limit=10", nil)
		scopedReq = scopedReq.WithContext(auth.ContextWithAuthContext(scopedReq.Context(), auth.AuthContext{
			Mode:            auth.AuthModeScoped,
			TenantID:        "tenant-a",
			AllowedScopeIDs: []string{"repository:infra-prod"},
		}))
		scopedW := httptest.NewRecorder()
		mux.ServeHTTP(scopedW, scopedReq)
		if scopedW.Code != http.StatusOK {
			t.Fatalf("scoped status = %d, want 200; body = %s", scopedW.Code, scopedW.Body.String())
		}
		scopedBody := decodeIaCResourceList(t, scopedW)
		if len(scopedBody.Resources) != 0 {
			t.Fatalf("ungranted repository returned %d resources, want 0", len(scopedBody.Resources))
		}
	})

	t.Run("backend queries TerraformBackend", func(t *testing.T) {
		t.Parallel()
		graph := &stubIaCResourceGraph{rows: []map[string]any{
			iacResourceRepoNode("be-1", "s3", "s3", "terraform", "repository:infra-prod"),
		}}
		handler := newIaCResourceTestHandler(graph)
		mux := http.NewServeMux()
		handler.Mount(mux)

		req := httptest.NewRequest(http.MethodGet, "/api/v0/iac/resources?kind=backend&limit=10", nil)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		if got, want := w.Code, http.StatusOK; got != want {
			t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
		}
		if !strings.Contains(graph.lastCypher, "MATCH (n:TerraformBackend)") {
			t.Fatalf("cypher missing TerraformBackend anchor: %s", graph.lastCypher)
		}
		body := decodeIaCResourceList(t, w)
		if body.Kind != "backend" || len(body.Resources) != 1 {
			t.Fatalf("unexpected backend response: %+v", body)
		}
	})
}

func TestIaCInventoryStateResourceAndModuleSQLContracts(t *testing.T) {
	t.Parallel()

	for _, want := range []string{
		"generation.status = 'active'",
		"fact.fact_kind = 'terraform_state_resource'",
		"fact.is_tombstone = FALSE",
		"fact.payload->>'address'",
		"fact.payload->>'type'",
		"fact.payload->>'resource_type'",
		"fact.payload->>'config_repo_id'",
		"fact.payload->>'repo_id'",
		"split_part(item_type, '_', 1)",
		"DISTINCT ON",
		"boundary_addresses",
		"fact.scope_id = ANY",
	} {
		if !strings.Contains(stateResourceInventorySearchSQL, want) {
			t.Fatalf("stateResourceInventorySearchSQL missing %q:\n%s", want, stateResourceInventorySearchSQL)
		}
	}

	for _, want := range []string{
		"fact.fact_kind = 'file'",
		"parsed_file_data",
		"terraform_modules",
		"fact.payload->>'repo_id' = ANY",
		"fact.payload->>'relative_path' = ANY",
	} {
		if !strings.Contains(moduleMetadataLookupSQL, want) {
			t.Fatalf("moduleMetadataLookupSQL missing %q:\n%s", want, moduleMetadataLookupSQL)
		}
	}

	if !strings.Contains(currentInventoryCTE, "'TerraformBackend'") {
		t.Fatalf("currentInventoryCTE must include TerraformBackend:\n%s", currentInventoryCTE)
	}
}

type staticRowsDriver struct {
	cols []string
	rows [][]driver.Value
}

func (d staticRowsDriver) Open(string) (driver.Conn, error) {
	return staticRowsConn(d), nil
}

type staticRowsConn struct {
	cols []string
	rows [][]driver.Value
}

func (c staticRowsConn) Prepare(string) (driver.Stmt, error) { return nil, nil }
func (c staticRowsConn) Close() error                        { return nil }
func (c staticRowsConn) Begin() (driver.Tx, error)           { return nil, nil }
func (c staticRowsConn) CheckNamedValue(*driver.NamedValue) error {
	return nil
}

func (c staticRowsConn) QueryContext(_ context.Context, _ string, _ []driver.NamedValue) (driver.Rows, error) {
	return &staticDriverRows{cols: c.cols, rows: c.rows}, nil
}

type staticDriverRows struct {
	cols []string
	rows [][]driver.Value
	idx  int
}

func (r *staticDriverRows) Columns() []string { return r.cols }
func (r *staticDriverRows) Close() error      { return nil }
func (r *staticDriverRows) Next(dest []driver.Value) error {
	if r.idx >= len(r.rows) {
		return io.EOF
	}
	copy(dest, r.rows[r.idx])
	r.idx++
	return nil
}

func TestLookupModuleMetadataReturnsWrappedUnmarshalError(t *testing.T) {
	t.Parallel()

	db := sql.OpenDB(&staticConnector{cols: []string{"repo_id", "relative_path", "terraform_modules"}, rows: [][]driver.Value{
		{"repository:infra", "main.tf", []byte("{not-json")},
	}})
	t.Cleanup(func() { _ = db.Close() })

	store := NewPostgresIaCInventoryStore(db)
	_, err := store.LookupModuleMetadata(context.Background(), []ModuleMetadataKey{
		{RepoID: "repository:infra", RelativePath: "main.tf", Name: "vpc"},
	}, querycontract.RepositoryAccessFilter{AllScopes: true})
	if err == nil || !strings.Contains(err.Error(), "decode terraform module metadata") {
		t.Fatalf("LookupModuleMetadata malformed JSON err = %v, want wrapped decode error", err)
	}
}

type staticConnector struct {
	cols []string
	rows [][]driver.Value
}

func (c *staticConnector) Connect(context.Context) (driver.Conn, error) {
	return staticRowsConn{cols: c.cols, rows: c.rows}, nil
}

func (c *staticConnector) Driver() driver.Driver {
	return staticRowsDriver{cols: c.cols, rows: c.rows}
}

type filteringStateInventoryStore struct {
	all []InventoryCandidate
}

func (s *filteringStateInventoryStore) SearchActive(_ context.Context, search InventorySearch, _ querycontract.RepositoryAccessFilter) ([]InventoryCandidate, error) {
	if search.Repository != "" {
		// Mimic real tfstatev1.Resource payloads lacking payload repo_id.
		return nil, nil
	}
	var out []InventoryCandidate
	for _, c := range s.all {
		if search.AfterName != "" || search.AfterID != "" {
			if c.Name < search.AfterName || (c.Name == search.AfterName && c.ID <= search.AfterID) {
				continue
			}
		}
		out = append(out, c)
		if search.Limit > 0 && len(out) >= search.Limit {
			break
		}
	}
	return out, nil
}

func (s *filteringStateInventoryStore) Summary(_ context.Context, _ querycontract.RepositoryAccessFilter, _ int) (InventorySummary, error) {
	return newIaCInventorySummary(200), nil
}

type routingIaCGraph struct {
	runFn func(cypher string, params map[string]any) ([]map[string]any, error)
}

func (g *routingIaCGraph) Run(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	rows, err := g.runFn(cypher, params)
	if err != nil {
		return nil, err
	}
	if ids, ok := params["candidate_ids"].([]string); ok {
		allow := make(map[string]struct{}, len(ids))
		for _, id := range ids {
			allow[id] = struct{}{}
		}
		var filtered []map[string]any
		for _, row := range rows {
			if id, _ := row["id"].(string); id != "" {
				if _, ok := allow[id]; ok {
					filtered = append(filtered, row)
				}
			}
		}
		return filtered, nil
	}
	return rows, nil
}

func (g *routingIaCGraph) RunSingle(context.Context, string, map[string]any) (map[string]any, error) {
	return nil, errors.New("RunSingle not used by IaC resource list")
}

func TestIaCResourcesStateResourceScopedRepoIsolationAndDeterminism(t *testing.T) {
	t.Parallel()

	t.Run("state-scope-only token redacts ungranted config_repo_id and MATCHES_STATE repo_id", func(t *testing.T) {
		t.Parallel()

		var matchCypher string
		var matchParams map[string]any
		store := &stubIaCInventoryStore{
			candidates: []InventoryCandidate{
				{ID: "tsr-config-ungranted", Name: "aws_s3_bucket.config", GenerationID: "gen-1"},
				{ID: "tsr-edge-ungranted", Name: "aws_s3_bucket.edge", GenerationID: "gen-1"},
			},
		}
		graph := &routingIaCGraph{runFn: func(cypher string, params map[string]any) ([]map[string]any, error) {
			if strings.Contains(cypher, "MATCHES_STATE") {
				matchCypher = cypher
				matchParams = params
				return []map[string]any{
					{"uid": "tsr-config-ungranted", "repo_id": "repository:repo-B"},
					{"uid": "tsr-edge-ungranted", "repo_id": "repository:repo-B"},
				}, nil
			}
			return []map[string]any{
				{
					"id": "tsr-config-ungranted", "name": "aws_s3_bucket.config", "resource_name": "config",
					"type": "aws_s3_bucket", "provider": "aws", "repo_id": "repository:repo-B",
					"relative_path": "tfstate://s3/prod", "generation_id": "gen-1",
				},
				{
					"id": "tsr-edge-ungranted", "name": "aws_s3_bucket.edge", "resource_name": "edge",
					"type": "aws_s3_bucket", "provider": "aws", "repo_id": "",
					"relative_path": "tfstate://s3/prod", "generation_id": "gen-1",
				},
			}, nil
		}}

		handler := &Handler{Graph: graph, Inventory: store}
		mux := http.NewServeMux()
		handler.Mount(mux)

		req := httptest.NewRequest(http.MethodGet, "/api/v0/iac/resources?kind=state-resource&limit=10", nil)
		req = req.WithContext(auth.ContextWithAuthContext(req.Context(), auth.AuthContext{
			Mode:            auth.AuthModeScoped,
			TenantID:        "tenant-a",
			AllowedScopeIDs: []string{"terraform_state:s3/prod"},
		}))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		if got, want := w.Code, http.StatusOK; got != want {
			t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
		}
		body := decodeIaCResourceList(t, w)
		if len(body.Resources) != 2 {
			t.Fatalf("resources len = %d, want 2: %+v", len(body.Resources), body.Resources)
		}
		for _, res := range body.Resources {
			if res.RepoID != "" {
				t.Fatalf("state-scope-only token leaked ungranted repo_id %q on %s", res.RepoID, res.ID)
			}
		}
		if !strings.Contains(matchCypher, "c.repo_id IN $allowed_repo_ids") {
			t.Fatalf("scoped MATCHES_STATE query must filter c.repo_id IN $allowed_repo_ids: %s", matchCypher)
		}
		if !strings.Contains(matchCypher, "min(c.repo_id)") || !strings.Contains(matchCypher, "ORDER BY uid") {
			t.Fatalf("MATCHES_STATE query must aggregate min(c.repo_id) and ORDER BY uid: %s", matchCypher)
		}
		allowed, _ := matchParams["allowed_repo_ids"].([]string)
		if len(allowed) != 1 || allowed[0] != "terraform_state:s3/prod" {
			t.Fatalf("allowed_repo_ids = %#v, want [terraform_state:s3/prod]", matchParams["allowed_repo_ids"])
		}
	})

	t.Run("scoped token with granted repo-A gets repo-A and redacts ungranted repo-B and repo-0", func(t *testing.T) {
		t.Parallel()

		store := &stubIaCInventoryStore{
			candidates: []InventoryCandidate{
				{ID: "tsr-config-granted", Name: "aws_s3_bucket.a_granted", GenerationID: "gen-1"},
				{ID: "tsr-config-ungranted", Name: "aws_s3_bucket.b_ungranted", GenerationID: "gen-1"},
				{ID: "tsr-edge-mixed", Name: "aws_s3_bucket.c_mixed", GenerationID: "gen-1"},
			},
		}
		graph := &routingIaCGraph{runFn: func(cypher string, _ map[string]any) ([]map[string]any, error) {
			if strings.Contains(cypher, "MATCHES_STATE") {
				return []map[string]any{
					{"uid": "tsr-config-ungranted", "repo_id": "repository:repo-B"},
					{"uid": "tsr-edge-mixed", "repo_id": "repository:repo-0"},
					{"uid": "tsr-edge-mixed", "repo_id": "repository:repo-A"},
				}, nil
			}
			return []map[string]any{
				{
					"id": "tsr-config-granted", "name": "aws_s3_bucket.a_granted", "resource_name": "a_granted",
					"type": "aws_s3_bucket", "provider": "aws", "repo_id": "repository:repo-A",
					"relative_path": "tfstate://s3/prod", "generation_id": "gen-1",
				},
				{
					"id": "tsr-config-ungranted", "name": "aws_s3_bucket.b_ungranted", "resource_name": "b_ungranted",
					"type": "aws_s3_bucket", "provider": "aws", "repo_id": "repository:repo-B",
					"relative_path": "tfstate://s3/prod", "generation_id": "gen-1",
				},
				{
					"id": "tsr-edge-mixed", "name": "aws_s3_bucket.c_mixed", "resource_name": "c_mixed",
					"type": "aws_s3_bucket", "provider": "aws", "repo_id": "repository:repo-B",
					"relative_path": "tfstate://s3/prod", "generation_id": "gen-1",
				},
			}, nil
		}}

		handler := &Handler{Graph: graph, Inventory: store}
		mux := http.NewServeMux()
		handler.Mount(mux)

		req := httptest.NewRequest(http.MethodGet, "/api/v0/iac/resources?kind=state-resource&limit=10", nil)
		req = req.WithContext(auth.ContextWithAuthContext(req.Context(), auth.AuthContext{
			Mode:                 auth.AuthModeScoped,
			TenantID:             "tenant-a",
			AllowedScopeIDs:      []string{"terraform_state:s3/prod"},
			AllowedRepositoryIDs: []string{"repository:repo-A"},
		}))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		if got, want := w.Code, http.StatusOK; got != want {
			t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
		}
		body := decodeIaCResourceList(t, w)
		if len(body.Resources) != 3 {
			t.Fatalf("resources len = %d, want 3: %+v", len(body.Resources), body.Resources)
		}
		gotByID := make(map[string]string, len(body.Resources))
		for _, res := range body.Resources {
			gotByID[res.ID] = res.RepoID
		}
		if gotByID["tsr-config-granted"] != "repository:repo-A" {
			t.Fatalf("tsr-config-granted repo_id = %q, want repository:repo-A", gotByID["tsr-config-granted"])
		}
		if gotByID["tsr-config-ungranted"] != "" {
			t.Fatalf("tsr-config-ungranted repo_id = %q, want empty", gotByID["tsr-config-ungranted"])
		}
		if gotByID["tsr-edge-mixed"] != "repository:repo-A" {
			t.Fatalf("tsr-edge-mixed repo_id = %q, want repository:repo-A", gotByID["tsr-edge-mixed"])
		}
	})

	t.Run("multiple incoming MATCHES_STATE edges choose lexicographically smallest repo_id deterministically", func(t *testing.T) {
		t.Parallel()

		var matchCypher string
		store := &stubIaCInventoryStore{
			candidates: []InventoryCandidate{
				{ID: "tsr-1", Name: "aws_s3_bucket.one", GenerationID: "gen-1"},
				{ID: "tsr-2", Name: "aws_s3_bucket.two", GenerationID: "gen-1"},
			},
		}
		graph := &routingIaCGraph{runFn: func(cypher string, _ map[string]any) ([]map[string]any, error) {
			if strings.Contains(cypher, "MATCHES_STATE") {
				matchCypher = cypher
				return []map[string]any{
					{"uid": "tsr-1", "repo_id": "repository:repo-z"},
					{"uid": "tsr-1", "repo_id": "repository:repo-a"},
					{"uid": "tsr-2", "repo_id": "repository:repo-m"},
				}, nil
			}
			return []map[string]any{
				{
					"id": "tsr-1", "name": "aws_s3_bucket.one", "resource_name": "one",
					"type": "aws_s3_bucket", "provider": "aws", "repo_id": "",
					"relative_path": "tfstate://s3/prod", "generation_id": "gen-1",
				},
				{
					"id": "tsr-2", "name": "aws_s3_bucket.two", "resource_name": "two",
					"type": "aws_s3_bucket", "provider": "aws", "repo_id": "",
					"relative_path": "tfstate://s3/prod", "generation_id": "gen-1",
				},
			}, nil
		}}

		handler := &Handler{Graph: graph, Inventory: store}
		mux := http.NewServeMux()
		handler.Mount(mux)

		req := httptest.NewRequest(http.MethodGet, "/api/v0/iac/resources?kind=state-resource&limit=10", nil)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		if got, want := w.Code, http.StatusOK; got != want {
			t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
		}
		body := decodeIaCResourceList(t, w)
		if len(body.Resources) != 2 {
			t.Fatalf("resources len = %d, want 2: %+v", len(body.Resources), body.Resources)
		}
		if body.Resources[0].RepoID != "repository:repo-a" || body.Resources[1].RepoID != "repository:repo-m" {
			t.Fatalf("deterministic repo_ids = [%q, %q], want [repository:repo-a, repository:repo-m]",
				body.Resources[0].RepoID, body.Resources[1].RepoID)
		}
		if !strings.Contains(matchCypher, "min(c.repo_id)") || !strings.Contains(matchCypher, "ORDER BY uid") {
			t.Fatalf("MATCHES_STATE query must aggregate min(c.repo_id) and ORDER BY uid: %s", matchCypher)
		}
	})

	t.Run("scoped token fails closed on ungranted repository filter before Postgres search", func(t *testing.T) {
		t.Parallel()

		store := &stubIaCInventoryStore{
			candidates: []InventoryCandidate{
				{ID: "tsr-1", Name: "aws_s3_bucket.one", GenerationID: "gen-1"},
			},
		}
		graph := &routingIaCGraph{runFn: func(string, map[string]any) ([]map[string]any, error) {
			t.Fatal("graph should not be queried for ungranted repository filter")
			return nil, nil
		}}

		handler := &Handler{Graph: graph, Inventory: store}
		mux := http.NewServeMux()
		handler.Mount(mux)

		req := httptest.NewRequest(http.MethodGet, "/api/v0/iac/resources?kind=state-resource&repository=repository:repo-B&limit=10", nil)
		req = req.WithContext(auth.ContextWithAuthContext(req.Context(), auth.AuthContext{
			Mode:            auth.AuthModeScoped,
			TenantID:        "tenant-a",
			AllowedScopeIDs: []string{"terraform_state:s3/prod"},
		}))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		if got, want := w.Code, http.StatusOK; got != want {
			t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
		}
		body := decodeIaCResourceList(t, w)
		if len(body.Resources) != 0 {
			t.Fatalf("ungranted repository filter returned %d resources, want 0", len(body.Resources))
		}
	})
}

func TestIaCResourcesStateResourceRepoFallbackHitsBatchCapMarksTruncatedWithCursor(t *testing.T) {
	t.Parallel()

	const (
		batchSize  = resourcesMaxLimit + 1
		capRows    = maxStateResourceRepoFallbackBatches * batchSize // 25 * 201 = 5025
		totalRows  = capRows + 3
		targetRepo = "repository:infra-prod"
		otherRepo  = "repository:other-repo"
		earlyMatch = 5
		lateMatch  = capRows + 1 // sits in batch 26
	)

	makeFixtures := func(includeEarlyMatch bool) (*filteringStateInventoryStore, *routingIaCGraph, InventoryCandidate) {
		all := make([]InventoryCandidate, totalRows)
		repoByID := make(map[string]string, totalRows)
		for i := range totalRows {
			id := fmt.Sprintf("tsr-%05d", i)
			name := fmt.Sprintf("aws_s3_bucket.res_%05d", i)
			all[i] = InventoryCandidate{ID: id, Name: name, GenerationID: "gen-1"}
			switch {
			case includeEarlyMatch && i == earlyMatch:
				repoByID[id] = targetRepo
			case i == lateMatch:
				repoByID[id] = targetRepo
			default:
				repoByID[id] = otherRepo
			}
		}
		store := &filteringStateInventoryStore{all: all}
		graph := &routingIaCGraph{runFn: func(cypher string, params map[string]any) ([]map[string]any, error) {
			if strings.Contains(cypher, "MATCHES_STATE") {
				return nil, nil
			}
			ids, _ := params["candidate_ids"].([]string)
			rows := make([]map[string]any, 0, len(ids))
			for _, id := range ids {
				var idx int
				if _, err := fmt.Sscanf(id, "tsr-%05d", &idx); err != nil {
					return nil, err
				}
				c := all[idx]
				rows = append(rows, map[string]any{
					"id":            c.ID,
					"name":          c.Name,
					"resource_name": fmt.Sprintf("res_%05d", idx),
					"type":          "aws_s3_bucket",
					"provider":      "aws",
					"repo_id":       repoByID[c.ID],
					"relative_path": "tfstate://s3/prod",
					"generation_id": c.GenerationID,
				})
			}
			return rows, nil
		}}
		return store, graph, all[capRows-1]
	}

	for _, tc := range []struct {
		name              string
		includeEarlyMatch bool
		wantPage1Count    int
	}{
		{
			name:              "zero matches in first 25 batches still returns truncated=true and advances past 25th batch",
			includeEarlyMatch: false,
			wantPage1Count:    0,
		},
		{
			name:              "partial matches in first 25 batches return truncated=true and cursor advances past 25th batch",
			includeEarlyMatch: true,
			wantPage1Count:    1,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			store, graph, batch25Last := makeFixtures(tc.includeEarlyMatch)
			handler := &Handler{Graph: graph, Inventory: store}
			mux := http.NewServeMux()
			handler.Mount(mux)

			// Page 1: hits the 25-batch fallback scan cap before reaching lateMatch in batch 26.
			req1 := httptest.NewRequest(http.MethodGet, "/api/v0/iac/resources?kind=state-resource&repository="+url.QueryEscape(targetRepo)+"&limit=10", nil)
			w1 := httptest.NewRecorder()
			mux.ServeHTTP(w1, req1)
			if got, want := w1.Code, http.StatusOK; got != want {
				t.Fatalf("page1 status = %d, want %d; body = %s", got, want, w1.Body.String())
			}
			body1 := decodeIaCResourceList(t, w1)
			if body1.Count != tc.wantPage1Count || len(body1.Resources) != tc.wantPage1Count {
				t.Fatalf("page1 count/resources = %d/%d, want %d", body1.Count, len(body1.Resources), tc.wantPage1Count)
			}
			if !body1.Truncated {
				t.Fatalf("page1 truncated = false, want true when >%d state-resources hit 25-batch fallback cap", capRows)
			}
			afterName, _ := body1.NextCursor["after_name"].(string)
			afterID, _ := body1.NextCursor["after_id"].(string)
			if afterName != batch25Last.Name || afterID != batch25Last.ID {
				t.Fatalf("page1 next_cursor = %v, want after_name=%q after_id=%q", body1.NextCursor, batch25Last.Name, batch25Last.ID)
			}

			// Page 2: following next_cursor advances cleanly into batch 26 and returns lateMatch with truncated=false.
			page2URL := fmt.Sprintf(
				"/api/v0/iac/resources?kind=state-resource&repository=%s&limit=10&after_name=%s&after_id=%s",
				url.QueryEscape(targetRepo),
				url.QueryEscape(afterName),
				url.QueryEscape(afterID),
			)
			req2 := httptest.NewRequest(http.MethodGet, page2URL, nil)
			w2 := httptest.NewRecorder()
			mux.ServeHTTP(w2, req2)
			if got, want := w2.Code, http.StatusOK; got != want {
				t.Fatalf("page2 status = %d, want %d; body = %s", got, want, w2.Body.String())
			}
			body2 := decodeIaCResourceList(t, w2)
			if body2.Truncated {
				t.Fatalf("page2 truncated = true, want false after exhausting remaining batch-26 rows")
			}
			if len(body2.Resources) != 1 || body2.Resources[0].ID != fmt.Sprintf("tsr-%05d", lateMatch) {
				t.Fatalf("page2 resources = %+v, want [tsr-%05d]", body2.Resources, lateMatch)
			}
		})
	}
}
