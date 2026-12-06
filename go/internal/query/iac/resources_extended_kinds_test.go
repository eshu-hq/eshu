// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iac

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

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
		"fact.payload->>'config_repo_id'",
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
