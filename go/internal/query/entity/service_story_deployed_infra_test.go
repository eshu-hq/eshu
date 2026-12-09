// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package entity

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/kubernetes"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/service"
	"github.com/eshu-hq/eshu/go/internal/query/testutil/graph"
)

func TestBuildServiceStoryEnvelopeSurfacesDeployedInfrastructureHandlesAndRedactsCrossTenant(t *testing.T) {
	t.Parallel()

	reader := graph.FakeGraphReader{
		RunSingleFn: func(_ context.Context, cypher string, params map[string]any) (map[string]any, error) {
			if strings.Contains(cypher, "Workload") {
				return map[string]any{
					"id":        "workload:payments-api",
					"name":      "payments-api",
					"kind":      "service",
					"repo_id":   "repo-a",
					"repo_name": "repo-a",
				}, nil
			}
			if strings.Contains(cypher, "MATCH (r:Repository)") {
				return map[string]any{"id": "repo-a", "name": "repo-a"}, nil
			}
			return nil, nil
		},
		RunFn: func(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
			switch {
			case strings.Contains(cypher, "w.name = $service_name"):
				return []map[string]any{
					{
						"id":      "workload:payments-api",
						"name":    "payments-api",
						"kind":    "service",
						"repo_id": "repo-a",
					},
				}, nil
			case strings.Contains(cypher, "DEFINES"):
				return []map[string]any{{"repo_id": "repo-a"}}, nil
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
			case strings.Contains(cypher, "<-[:BUILT_FROM]-"):
				return []map[string]any{
					{
						"cloud_uid":        "cloud:foreign",
						"cloud_name":       "foreign-db",
						"cloud_provider":   "aws",
						"cloud_account":    "222222222222",
						"cloud_region":     "us-east-1",
						"cloud_type":       "aws_db_instance",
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
						"linked_cloud_uid":     "cloud:foreign",
					},
				}, nil
			default:
				return nil, nil
			}
		},
	}

	handler := &Handler{Neo4j: reader, Profile: querycontract.ProfileProduction}
	ctx := auth.ContextWithAuthContext(context.Background(), auth.AuthContext{
		Mode:                 auth.AuthModeScoped,
		AllowedRepositoryIDs: []string{"repo-a"},
	})
	data, _, status, errEnv := handler.BuildServiceStoryEnvelope(ctx, service.WorkloadSelector{ServiceName: "payments-api"}, "service_story")
	if status != http.StatusOK || errEnv != nil {
		t.Fatalf("status=%d errEnv=%#v", status, errEnv)
	}
	if _, hasBoundaries := data["evidence_boundaries"]; hasBoundaries {
		t.Fatalf("evidence_boundaries must stay omitted on get_service_story, got %#v", data["evidence_boundaries"])
	}
	di := querycontract.MapValue(data, "deployed_infrastructure")
	if di == nil {
		t.Fatalf("expected deployed_infrastructure summary on service story, got %#v", data)
	}
	if got := querycontract.IntVal(di, "total_items"); got != 3 {
		t.Fatalf("total_items = %d, want 3 (scoped repo-a only)", got)
	}
	if got, want := querycontract.StringVal(di, "drilldown_tool"), "trace_repo_to_infrastructure"; got != want {
		t.Fatalf("drilldown_tool = %q, want %q", got, want)
	}
	for _, listKey := range []string{"cloud_resources", "terraform_state_resources", "dns_records"} {
		if rows := querycontract.MapSliceValue(di, listKey); len(rows) != 1 {
			t.Fatalf("%s = %#v, want 1 row", listKey, rows)
		}
	}

	querycontract.ApplyStoryEvidenceDetail(data, querycontract.ContextEvidenceDetailHandles)
	if diAfter := querycontract.MapValue(data, "deployed_infrastructure"); diAfter == nil || querycontract.IntVal(diAfter, "total_items") != 3 {
		t.Fatalf("handles view lost deployed_infrastructure: %#v", diAfter)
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
}

type storyLiveStore struct {
	rows []kubernetes.ResourceRow
	err  error
}

func (s storyLiveStore) ListLiveObjects(context.Context, kubernetes.ResourceFilter) ([]kubernetes.ResourceRow, error) {
	return nil, errors.New("not used")
}

func (s storyLiveStore) SummarizeLiveObjects(context.Context, kubernetes.ResourceSummaryFilter) (kubernetes.ResourceSummary, error) {
	return kubernetes.ResourceSummary{}, errors.New("not used")
}

func (s storyLiveStore) LookupLiveObjects(context.Context, kubernetes.LiveObjectLookup) ([]kubernetes.ResourceRow, error) {
	return s.rows, s.err
}

type storyLiveBinder struct{ repos *[]string }

func (b storyLiveBinder) BindRepoLiveObjects(_ context.Context, repoID string, _ kubernetes.ResourceGrant, _ int) (kubernetes.RepoBinding, error) {
	*b.repos = append(*b.repos, repoID)
	return kubernetes.RepoBinding{Keys: []kubernetes.ObjectKey{{ClusterID: "prod", ObjectID: "uid-deploy"}}}, nil
}

func storyWorkloadReader() graph.FakeGraphReader {
	return graph.FakeGraphReader{
		RunSingleFn: func(_ context.Context, cypher string, _ map[string]any) (map[string]any, error) {
			if strings.Contains(cypher, "Workload") {
				return map[string]any{"id": "workload:payments-api", "name": "payments-api", "kind": "service", "repo_id": "repo-a", "repo_name": "repo-a"}, nil
			}
			if strings.Contains(cypher, "MATCH (r:Repository)") {
				return map[string]any{"id": "repo-a", "name": "repo-a"}, nil
			}
			return nil, nil
		},
		RunFn: func(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
			if strings.Contains(cypher, "w.name = $service_name") {
				return []map[string]any{{"id": "workload:payments-api", "name": "payments-api", "kind": "service", "repo_id": "repo-a"}}, nil
			}
			if strings.Contains(cypher, "DEFINES") {
				return []map[string]any{{"repo_id": "repo-a"}}, nil
			}
			return nil, nil
		},
	}
}

func TestBuildServiceStoryEnvelopeAttachesLiveKubernetesObjects(t *testing.T) {
	t.Parallel()
	var repos []string
	handler := &Handler{
		Neo4j:   storyWorkloadReader(),
		Profile: querycontract.ProfileProduction,
		LiveKubernetes: kubernetes.LiveEnricher{
			Store:  storyLiveStore{rows: []kubernetes.ResourceRow{{ObjectID: "uid-deploy", ClusterID: "prod", Kind: "Deployment", Name: "payments-api"}}},
			Binder: storyLiveBinder{repos: &repos},
		},
	}
	data, _, status, errEnv := handler.BuildServiceStoryEnvelope(context.Background(), service.WorkloadSelector{ServiceName: "payments-api"}, "service_story")
	if status != http.StatusOK || errEnv != nil {
		t.Fatalf("status=%d errEnv=%#v", status, errEnv)
	}
	if len(repos) != 1 || repos[0] != "repo-a" {
		t.Fatalf("binding repos = %v, want [repo-a] (one binding read per story)", repos)
	}
	live, ok := data["live_kubernetes"].(map[string]any)
	if !ok {
		t.Fatalf("service story missing live_kubernetes: keys=%v", mapKeys(data))
	}
	if got := querycontract.StringVal(live, "status"); got != string(kubernetes.LiveSectionAttached) {
		t.Fatalf("live_kubernetes.status = %q, want attached", got)
	}
	objects, _ := live["objects"].([]kubernetes.ResourceRow)
	if len(objects) != 1 || objects[0].ObjectID != "uid-deploy" {
		t.Fatalf("live_kubernetes.objects = %#v, want the bound Deployment", live["objects"])
	}
	querycontract.ApplyStoryEvidenceDetail(data, querycontract.ContextEvidenceDetailHandles)
	if _, ok := data["live_kubernetes"]; !ok {
		t.Fatal("handles view dropped live_kubernetes")
	}
}

func TestBuildServiceStoryEnvelopeKeepsStoryWhenLiveKubernetesReadFails(t *testing.T) {
	t.Parallel()
	var repos []string
	handler := &Handler{
		Neo4j:   storyWorkloadReader(),
		Profile: querycontract.ProfileProduction,
		LiveKubernetes: kubernetes.LiveEnricher{
			Store:  storyLiveStore{err: errors.New("live read model down")},
			Binder: storyLiveBinder{repos: &repos},
		},
	}
	data, _, status, errEnv := handler.BuildServiceStoryEnvelope(context.Background(), service.WorkloadSelector{ServiceName: "payments-api"}, "service_story")
	if status != http.StatusOK || errEnv != nil {
		t.Fatalf("status=%d errEnv=%#v, want the story served despite the live read failure", status, errEnv)
	}
	live, _ := data["live_kubernetes"].(map[string]any)
	if got := querycontract.StringVal(live, "status"); got != string(kubernetes.LiveSectionReadFailed) {
		t.Fatalf("live_kubernetes.status = %q, want read_failed", got)
	}
}

func TestBuildServiceStoryEnvelopeOmitsLiveKubernetesWithoutBoundObjects(t *testing.T) {
	t.Parallel()
	handler := &Handler{Neo4j: storyWorkloadReader(), Profile: querycontract.ProfileProduction}
	data, _, status, errEnv := handler.BuildServiceStoryEnvelope(context.Background(), service.WorkloadSelector{ServiceName: "payments-api"}, "service_story")
	if status != http.StatusOK || errEnv != nil {
		t.Fatalf("status=%d errEnv=%#v", status, errEnv)
	}
	if _, ok := data["live_kubernetes"]; ok {
		t.Fatalf("live_kubernetes = %#v, want omitted when the enricher is not wired", data["live_kubernetes"])
	}
}
