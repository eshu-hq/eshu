// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/testutil/content"
	"github.com/eshu-hq/eshu/go/internal/query/testutil/graph"
)

func storyDeployedInfraTestGraph(failDeployedInfra error) graph.FakeGraphReader {
	return graph.FakeGraphReader{
		RunSingleFn: func(_ context.Context, cypher string, params map[string]any) (map[string]any, error) {
			if strings.Contains(cypher, "MATCH (r:Repository)") && strings.Contains(cypher, "LIMIT 2") {
				repoID := querycontract.StringVal(params, "repo_id")
				if repoID == "repo-a" || repoID == "repo-b" {
					return map[string]any{"id": repoID, "name": repoID}, nil
				}
			}
			return map[string]any{"id": "repo-a", "name": "repo-a"}, nil
		},
		RunFn: func(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
			if failDeployedInfra != nil && (strings.Contains(cypher, "MATCHES_STATE") || strings.Contains(cypher, "ROUTES_TO")) {
				return nil, failDeployedInfra
			}
			switch {
			case strings.Contains(cypher, "MATCHES_STATE"):
				return []map[string]any{
					{
						"cloud_uid":        "cloud:alb-a",
						"cloud_name":       "payments-alb",
						"cloud_provider":   "aws",
						"cloud_account":    "111111111111",
						"cloud_region":     "us-east-1",
						"cloud_type":       "aws_lb",
						"cloud_env":        "prod",
						"cloud_owner_repo": "repo-a",
						"state_uid":        "tsr:alb-a",
						"state_address":    "aws_lb.payments",
						"state_type":       "aws_lb",
						"state_provider":   "aws",
						"state_env":        "prod",
						"tf_resource_name": "payments",
						"backend_uid":      "tfb:prod",
						"tf_resource_path": "infra/lb.tf",
					},
				}, nil
			case strings.Contains(cypher, "c.owning_repo_id = $repo_id"):
				return nil, nil
			case strings.Contains(cypher, "<-[:BUILT_FROM]-"):
				return []map[string]any{
					{
						"cloud_uid":        "cloud:cross-tenant",
						"cloud_name":       "foreign-ecs",
						"cloud_provider":   "aws",
						"cloud_account":    "222222222222",
						"cloud_region":     "us-east-1",
						"cloud_type":       "aws_ecs_service",
						"cloud_env":        "prod",
						"cloud_owner_repo": "repo-b",
						"instance_repo_id": "repo-b",
						"image_uid":        "img:shared",
						"instance_uid":     "wi:foreign",
						"hop_type":         "image_runtime_build",
					},
				}, nil
			case strings.Contains(cypher, "ROUTES_TO|IN_ZONE"):
				return []map[string]any{
					{
						"dns_uid":              "dns:api-a",
						"dns_name":             "api.payments.example.com",
						"dns_normalized":       "api.payments.example.com",
						"dns_record_type":      "A",
						"dns_provider":         "aws",
						"dns_account_id":       "111111111111",
						"dns_hosted_zone_id":   "Z123",
						"dns_hosted_zone_name": "payments.example.com",
						"dns_owner_repo":       "repo-a",
						"hop_type":             "dns_routes_to",
						"linked_cloud_uid":     "cloud:alb-a",
					},
					{
						"dns_uid":              "dns:foreign",
						"dns_name":             "foreign.example.com",
						"dns_normalized":       "foreign.example.com",
						"dns_record_type":      "A",
						"dns_provider":         "aws",
						"dns_account_id":       "222222222222",
						"dns_hosted_zone_id":   "Z999",
						"dns_hosted_zone_name": "foreign.example.com",
						"dns_owner_repo":       "repo-b",
						"hop_type":             "dns_routes_to",
						"linked_cloud_uid":     "cloud:cross-tenant",
					},
				}, nil
			default:
				return nil, nil
			}
		},
	}
}

func TestGetRepositoryStorySurfacesDeployedInfrastructureHandlesAndNoPostgresOnlyBoundary(t *testing.T) {
	t.Parallel()

	for _, detail := range []string{"full", "handles"} {
		t.Run("detail_"+detail, func(t *testing.T) {
			t.Parallel()
			handler := &Handler{
				Neo4j:   storyDeployedInfraTestGraph(nil),
				Content: content.FakePortContentStore{},
			}
			req := httptest.NewRequest(http.MethodGet, "/api/v0/repositories/repo-a/story?evidence_detail="+detail, nil)
			req.SetPathValue("repo_id", "repo-a")
			req = req.WithContext(auth.ContextWithAuthContext(req.Context(), auth.AuthContext{
				Mode:                 auth.AuthModeScoped,
				AllowedRepositoryIDs: []string{"repo-a"},
			}))
			rec := httptest.NewRecorder()

			handler.getRepositoryStory(rec, req)

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
			}
			var body map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			data := querycontract.MapValue(body, "data")
			if data == nil {
				data = body
			}
			if _, hasBoundaries := data["evidence_boundaries"]; hasBoundaries {
				t.Fatalf("evidence_boundaries must be omitted now that live graph edges exist, got %#v", data["evidence_boundaries"])
			}
			di := querycontract.MapValue(data, "deployed_infrastructure")
			if di == nil {
				t.Fatalf("expected deployed_infrastructure block in repository story, got %#v", data)
			}
			if got, want := querycontract.StringVal(di, "drilldown_tool"), "trace_repo_to_infrastructure"; got != want {
				t.Fatalf("drilldown_tool = %q, want %q", got, want)
			}
			if got, want := querycontract.StringVal(di, "drilldown_path"), "/api/v0/repositories/repo-a/deployed-infrastructure"; got != want {
				t.Fatalf("drilldown_path = %q, want %q", got, want)
			}
			if got := querycontract.IntVal(di, "total_items"); got != 3 {
				t.Fatalf("total_items = %d, want 3 (repo-a cloud + tfstate + dns only; cross-tenant redacted)", got)
			}
			for _, listKey := range []string{"cloud_resources", "terraform_state_resources", "dns_records"} {
				rows := querycontract.MapSliceValue(di, listKey)
				if len(rows) != 1 {
					t.Fatalf("%s = %#v, want 1 redacted handle row", listKey, rows)
				}
				if strings.Contains(fmt.Sprint(rows), "cross-tenant") || strings.Contains(fmt.Sprint(rows), "foreign") {
					t.Fatalf("%s leaked cross-tenant node: %#v", listKey, rows)
				}
			}
			foundSection := false
			for _, sec := range querycontract.MapSliceValue(data, "story_sections") {
				if querycontract.StringVal(sec, "title") == "deployed_infrastructure" {
					foundSection = true
				}
			}
			if !foundSection {
				t.Fatalf("story_sections missing deployed_infrastructure section: %#v", data["story_sections"])
			}
		})
	}
}

func TestGetRepositoryStoryPropagatesDeployedInfraAvailabilityError(t *testing.T) {
	t.Parallel()

	handler := &Handler{
		Neo4j:   storyDeployedInfraTestGraph(fmt.Errorf("neo4j down: %w", querycontract.ErrGraphUnavailable)),
		Content: content.FakePortContentStore{},
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v0/repositories/repo-a/story", nil)
	req.SetPathValue("repo_id", "repo-a")
	rec := httptest.NewRecorder()

	handler.getRepositoryStory(rec, req)

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503 when ErrGraphUnavailable propagates; body = %s", rec.Code, rec.Body.String())
	}
	_ = errors.New("unused sentinel")
}
