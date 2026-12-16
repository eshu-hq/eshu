// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/ec2instance"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	cypherec2 "github.com/eshu-hq/eshu/go/internal/storage/cypher/cloud/aws/ec2"
)

type stubEnrichedCloudResourceStore struct {
	stubCloudResourceListStore
	enrichment      map[string]CloudResourceEnrichment
	enrichmentErr   error
	enrichmentCalls int
	summary         CloudResourceSummary
	summaryErr      error
	summaryCalls    int
	summaryFilter   CloudResourceSummaryFilter
}

func (s *stubEnrichedCloudResourceStore) EnrichCloudResources(
	_ context.Context,
	_ []CloudResourceListIdentity,
	_ bool,
	_ []string,
	_ []string,
) (map[string]CloudResourceEnrichment, error) {
	s.enrichmentCalls++
	if s.enrichmentErr != nil {
		return nil, s.enrichmentErr
	}
	return s.enrichment, nil
}

func (s *stubEnrichedCloudResourceStore) SummarizeCloudResources(
	_ context.Context,
	filter CloudResourceSummaryFilter,
) (CloudResourceSummary, error) {
	s.summaryCalls++
	s.summaryFilter = filter
	if s.summaryErr != nil {
		return CloudResourceSummary{}, s.summaryErr
	}
	return s.summary, nil
}

func TestListCloudResourcesExtendedFiltersAndEnrichment(t *testing.T) {
	t.Parallel()

	store := &stubEnrichedCloudResourceStore{
		stubCloudResourceListStore: stubCloudResourceListStore{
			rows: []CloudResourceListIdentity{
				{UID: "ec2-1", ResourceType: "aws_ec2_instance"},
			},
		},
		enrichment: map[string]CloudResourceEnrichment{
			"ec2-1": {
				ManagementOrigin:      "declared",
				OwningRepoID:          "repository:infra-prod",
				TerraformStateAddress: "module.web.aws_instance.app",
				Attributes: map[string]any{
					"instance_type": "m6i.large",
					"vpc_id":        "vpc-123",
					"ami_id":        "ami-0abc123",
					"subnet_id":     "subnet-456",
				},
			},
		},
	}
	row := cloudRow("ec2-1", "aws_ec2_instance", "web-01")
	row["service_kind"] = "ec2"
	row["state"] = "running"
	graph := &stubCloudGraphQuery{rows: []map[string]any{row}}
	mux := newPagedCloudHandler(graph, store)

	req := httptest.NewRequest(http.MethodGet,
		"/api/v0/cloud/resources?provider=aws&resource_type=aws_ec2_instance&service_kind=ec2&state=running&management_origin=declared&owning_repo_id=repository:infra-prod&q=web&limit=10",
		nil,
	)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if got, want := w.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
	}
	if store.filter.ServiceKind != "ec2" || store.filter.State != "running" ||
		store.filter.ManagementOrigin != "declared" || store.filter.OwningRepoID != "repository:infra-prod" ||
		store.filter.Query != "web" {
		t.Fatalf("unexpected filter forwarded to store: %+v", store.filter)
	}
	if store.enrichmentCalls != 1 {
		t.Fatalf("enrichmentCalls = %d, want 1", store.enrichmentCalls)
	}

	body := decodeCloudBody(t, w)
	resources := body["resources"].([]any)
	first := resources[0].(map[string]any)
	if got, want := first["service_kind"], "ec2"; got != want {
		t.Fatalf("service_kind = %v, want %v", got, want)
	}
	if got, want := first["management_origin"], "declared"; got != want {
		t.Fatalf("management_origin = %v, want %v", got, want)
	}
	if got, want := first["owning_repo_id"], "repository:infra-prod"; got != want {
		t.Fatalf("owning_repo_id = %v, want %v", got, want)
	}
	if got, want := first["terraform_state_address"], "module.web.aws_instance.app"; got != want {
		t.Fatalf("terraform_state_address = %v, want %v", got, want)
	}
	attrs, ok := first["attributes"].(map[string]any)
	if !ok {
		t.Fatalf("attributes missing: %#v", first)
	}
	wantAttrs := map[string]any{
		"instance_type": "m6i.large",
		"vpc_id":        "vpc-123",
		"ami_id":        "ami-0abc123",
		"subnet_id":     "subnet-456",
	}
	if !reflect.DeepEqual(attrs, wantAttrs) {
		t.Fatalf("attributes = %#v, want %#v", attrs, wantAttrs)
	}
	scope := body["scope"].(map[string]any)
	for k, want := range map[string]string{
		"service_kind":      "ec2",
		"state":             "running",
		"management_origin": "declared",
		"owning_repo_id":    "repository:infra-prod",
		"q":                 "web",
	} {
		if got := scope[k]; got != want {
			t.Fatalf("scope[%q] = %v, want %q", k, got, want)
		}
	}
}

func TestExtractAllowlistedCloudResourceAttributesStrictNonSecretAllowlist(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name         string
		resourceType string
		raw          map[string]any
		want         map[string]any
	}{
		{
			name:         "ec2 allows only instance_type vpc_id ami_id subnet_id",
			resourceType: "aws_ec2_instance",
			raw: map[string]any{
				"instance_type": "t3.medium",
				"vpc_id":        "vpc-1",
				"ami_id":        "ami-1",
				"subnet_id":     "subnet-1",
				"user_data":     "secret-script",
				"environment":   map[string]any{"SECRET": "nope"},
				"role_arn":      "arn:aws:iam::123:role/admin",
			},
			want: map[string]any{
				"instance_type": "t3.medium",
				"vpc_id":        "vpc-1",
				"ami_id":        "ami-1",
				"subnet_id":     "subnet-1",
			},
		},
		{
			name:         "rds allows engine engine_version vpc_id multi_az",
			resourceType: "aws_rds_db_instance",
			raw: map[string]any{
				"engine":              "postgres",
				"engine_version":      "16.3",
				"vpc_id":              "vpc-2",
				"multi_az":            true,
				"kms_key_id":          "arn:aws:kms:secret",
				"monitoring_role_arn": "arn:aws:iam::123:role/mon",
			},
			want: map[string]any{
				"engine":         "postgres",
				"engine_version": "16.3",
				"vpc_id":         "vpc-2",
				"multi_az":       true,
			},
		},
		{
			name:         "s3 derives block_public_access_all and encryption safely",
			resourceType: "aws_s3_bucket",
			raw: map[string]any{
				"versioning_status":             "Enabled",
				"block_public_acls":             true,
				"ignore_public_acls":            true,
				"block_public_policy":           true,
				"restrict_public_buckets":       true,
				"default_encryption_algorithms": []any{"AES256"},
				"kms_master_key_ids":            []any{"arn:aws:kms:secret"},
			},
			want: map[string]any{
				"versioning_status":       "Enabled",
				"block_public_access_all": true,
				"encryption":              "AES256",
			},
		},
		{
			name:         "ecs allows cluster_arn launch_type task_definition_arn",
			resourceType: "aws_ecs_service",
			raw: map[string]any{
				"cluster_arn":         "arn:aws:ecs:us-east-1:123:cluster/prod",
				"launch_type":         "FARGATE",
				"task_definition_arn": "arn:aws:ecs:us-east-1:123:task-definition/api:12",
				"execution_role_arn":  "arn:aws:iam::123:role/exec",
				"network_interfaces":  []any{"eni-1"},
			},
			want: map[string]any{
				"cluster_arn":         "arn:aws:ecs:us-east-1:123:cluster/prod",
				"launch_type":         "FARGATE",
				"task_definition_arn": "arn:aws:ecs:us-east-1:123:task-definition/api:12",
			},
		},
		{
			name:         "ecs alias ecs.task allows cluster_arn launch_type task_definition_arn",
			resourceType: "ecs.task",
			raw: map[string]any{
				"cluster_arn":         "arn:aws:ecs:us-east-1:123:cluster/prod",
				"launch_type":         "FARGATE",
				"task_definition_arn": "arn:aws:ecs:us-east-1:123:task-definition/worker:4",
			},
			want: map[string]any{
				"cluster_arn":         "arn:aws:ecs:us-east-1:123:cluster/prod",
				"launch_type":         "FARGATE",
				"task_definition_arn": "arn:aws:ecs:us-east-1:123:task-definition/worker:4",
			},
		},
		{
			name:         "lambda extracts vpc_id from vpc_config and drops environment/secrets",
			resourceType: "aws_lambda_function",
			raw: map[string]any{
				"runtime":      "python3.12",
				"package_type": "Image",
				"image_uri":    "123.dkr.ecr.us-east-1.amazonaws.com/fn:v1",
				"vpc_config": map[string]any{
					"vpc_id":             "vpc-lambda",
					"security_group_ids": []any{"sg-1"},
				},
				"environment": map[string]any{"API_KEY": "secret"},
				"role_arn":    "arn:aws:iam::123:role/fn",
			},
			want: map[string]any{
				"runtime":      "python3.12",
				"package_type": "Image",
				"vpc_id":       "vpc-lambda",
				"image_uri":    "123.dkr.ecr.us-east-1.amazonaws.com/fn:v1",
			},
		},
		{
			name:         "ec2 instance allows display_name platform architecture and AMI metadata while dropping secrets",
			resourceType: "aws_ec2_instance",
			raw: map[string]any{
				"instance_type":          "m6i.large",
				"vpc_id":                 "vpc-123",
				"ami_id":                 "ami-0123456789abcdef0",
				"subnet_id":              "subnet-123",
				"display_name":           "payments-worker-01",
				"launch_template_id":     "lt-0123456789abcdef0",
				"autoscaling_group_name": "asg-payments",
				"platform":               "linux",
				"platform_details":       "Linux/UNIX",
				"architecture":           "x86_64",
				"ami_name":               "al2023-ami-2023.6",
				"ami_description":        "Amazon Linux 2023",
				"ami_creation_date":      "2026-10-01T00:00:00.000Z",
				"ami_owner_id":           "123456789012",
				"ami_platform_details":   "Linux/UNIX",
				"user_data":              "#!/bin/bash echo secret",
				"tags":                   map[string]any{"Secret": "drop"},
			},
			want: map[string]any{
				"instance_type":          "m6i.large",
				"vpc_id":                 "vpc-123",
				"ami_id":                 "ami-0123456789abcdef0",
				"subnet_id":              "subnet-123",
				"display_name":           "payments-worker-01",
				"launch_template_id":     "lt-0123456789abcdef0",
				"autoscaling_group_name": "asg-payments",
				"platform":               "linux",
				"platform_details":       "Linux/UNIX",
				"architecture":           "x86_64",
				"ami_name":               "al2023-ami-2023.6",
				"ami_description":        "Amazon Linux 2023",
				"ami_creation_date":      "2026-10-01T00:00:00.000Z",
				"ami_owner_id":           "123456789012",
				"ami_platform_details":   "Linux/UNIX",
			},
		},
		{
			name:         "aws_ami and aws_ec2_ami allow AMI metadata and drop unlisted keys",
			resourceType: "aws_ami",
			raw: map[string]any{
				"display_name":         "golden-al2023",
				"platform":             "linux",
				"platform_details":     "Linux/UNIX",
				"architecture":         "arm64",
				"ami_name":             "golden-al2023",
				"ami_description":      "Hardened base image",
				"ami_creation_date":    "2026-11-01T00:00:00.000Z",
				"ami_owner_id":         "123456789012",
				"ami_platform_details": "Linux/UNIX",
				"kms_key_id":           "arn:aws:kms:us-east-1:123456789012:key/secret",
			},
			want: map[string]any{
				"display_name":         "golden-al2023",
				"platform":             "linux",
				"platform_details":     "Linux/UNIX",
				"architecture":         "arm64",
				"ami_name":             "golden-al2023",
				"ami_description":      "Hardened base image",
				"ami_creation_date":    "2026-11-01T00:00:00.000Z",
				"ami_owner_id":         "123456789012",
				"ami_platform_details": "Linux/UNIX",
			},
		},
		{
			name:         "lambda short alias lambda.function allows runtime package_type vpc_id image_uri",
			resourceType: "lambda.function",
			raw: map[string]any{
				"runtime":      "go1.x",
				"package_type": "Zip",
				"vpc_id":       "vpc-short",
				"image_uri":    "123.dkr.ecr.us-east-1.amazonaws.com/short:v2",
				"environment":  map[string]any{"TOKEN": "secret"},
			},
			want: map[string]any{
				"runtime":      "go1.x",
				"package_type": "Zip",
				"vpc_id":       "vpc-short",
				"image_uri":    "123.dkr.ecr.us-east-1.amazonaws.com/short:v2",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := extractAllowlistedCloudResourceAttributes(tc.resourceType, tc.raw)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("extractAllowlistedCloudResourceAttributes(%q) = %#v, want %#v", tc.resourceType, got, tc.want)
			}
		})
	}
	t.Run("mergeGraphCloudResourceAttributes supports lambda.function alias", func(t *testing.T) {
		t.Parallel()
		merged := mergeGraphCloudResourceAttributes("lambda.function", map[string]any{
			"running_image_ref": "123.dkr.ecr.us-east-1.amazonaws.com/fn:live",
		}, map[string]any{"runtime": "python3.12"})
		want := map[string]any{
			"runtime":   "python3.12",
			"image_uri": "123.dkr.ecr.us-east-1.amazonaws.com/fn:live",
		}
		if !reflect.DeepEqual(merged, want) {
			t.Fatalf("mergeGraphCloudResourceAttributes(lambda.function) = %#v, want %#v", merged, want)
		}
	})
	t.Run("mergeGraphCloudResourceAttributes merges EC2 identity fields from graph", func(t *testing.T) {
		t.Parallel()
		merged := mergeGraphCloudResourceAttributes("aws_ec2_instance", map[string]any{
			"ami_id":                 "ami-0123456789abcdef0",
			"display_name":           "asg-web-01",
			"launch_template_id":     "lt-0123456789abcdef0",
			"autoscaling_group_name": "asg-web",
		}, nil)
		want := map[string]any{
			"ami_id":                 "ami-0123456789abcdef0",
			"display_name":           "asg-web-01",
			"launch_template_id":     "lt-0123456789abcdef0",
			"autoscaling_group_name": "asg-web",
		}
		if !reflect.DeepEqual(merged, want) {
			t.Fatalf("mergeGraphCloudResourceAttributes(aws_ec2_instance) = %#v, want %#v", merged, want)
		}
	})
}

func TestSummarizeCloudResourcesRouteAndScopedGrants(t *testing.T) {
	t.Parallel()

	t.Run("happy path with group_by and filters", func(t *testing.T) {
		t.Parallel()
		store := &stubEnrichedCloudResourceStore{
			summary: CloudResourceSummary{
				Total: 7,
				Groups: []CloudResourceSummaryGroup{
					{Key: "aws_s3_bucket", Count: 5},
					{Key: "aws_ec2_instance", Count: 2},
				},
			},
		}
		mux := newPagedCloudHandler(&stubCloudGraphQuery{}, store)
		req := httptest.NewRequest(http.MethodGet,
			"/api/v0/cloud/resources/summary?group_by=resource_type&provider=aws&region=us-east-1&management_origin=observed&limit=50",
			nil,
		)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		if got, want := w.Code, http.StatusOK; got != want {
			t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
		}
		if store.summaryCalls != 1 {
			t.Fatalf("summaryCalls = %d, want 1", store.summaryCalls)
		}
		if store.summaryFilter.GroupBy != "resource_type" || store.summaryFilter.Provider != "aws" ||
			store.summaryFilter.Region != "us-east-1" || store.summaryFilter.ManagementOrigin != "observed" {
			t.Fatalf("unexpected summary filter: %+v", store.summaryFilter)
		}
		var body map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode summary response: %v", err)
		}
		if got, want := int(body["total"].(float64)), 7; got != want {
			t.Fatalf("total = %d, want %d", got, want)
		}
		if got, want := body["group_by"], "resource_type"; got != want {
			t.Fatalf("group_by = %v, want %v", got, want)
		}
		groups := body["groups"].([]any)
		if len(groups) != 2 {
			t.Fatalf("groups len = %d, want 2", len(groups))
		}
	})

	t.Run("invalid group_by returns 400 before store call", func(t *testing.T) {
		t.Parallel()
		store := &stubEnrichedCloudResourceStore{}
		mux := newPagedCloudHandler(&stubCloudGraphQuery{}, store)
		req := httptest.NewRequest(http.MethodGet, "/api/v0/cloud/resources/summary?group_by=bogus", nil)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		if got, want := w.Code, http.StatusBadRequest; got != want {
			t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
		}
		if store.summaryCalls != 0 {
			t.Fatalf("invalid group_by reached store: calls=%d", store.summaryCalls)
		}
	})

	t.Run("empty scoped grant short circuits without hitting store", func(t *testing.T) {
		t.Parallel()
		store := &stubEnrichedCloudResourceStore{}
		mux := newPagedCloudHandler(&stubCloudGraphQuery{}, store)
		req := httptest.NewRequest(http.MethodGet, "/api/v0/cloud/resources/summary?group_by=account_id", nil)
		req = req.WithContext(ContextWithAuthContext(req.Context(), AuthContext{
			Mode:     AuthModeScoped,
			TenantID: "tenant-empty",
		}))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		if got, want := w.Code, http.StatusOK; got != want {
			t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
		}
		if store.summaryCalls != 0 {
			t.Fatalf("empty scoped grant hit store: calls=%d", store.summaryCalls)
		}
	})

	t.Run("summary SQL enforces tenant authorization before grouping", func(t *testing.T) {
		t.Parallel()
		kindFreeSQL, kindFreeArgs := buildCloudResourceSummaryQueryWithMatches(CloudResourceSummaryFilter{
			GroupBy:              "resource_type",
			Provider:             "aws",
			ServiceKind:          "rds",
			State:                "available",
			Query:                "prod",
			Limit:                101,
			AllScopes:            false,
			AllowedRepositoryIDs: []string{"repository:allowed"},
			AllowedScopeIDs:      []string{"scope:allowed"},
		}, cloudResourceFactMatches{})
		for _, want := range []string{
			"WITH active_generations AS NOT MATERIALIZED",
			"FROM graph_node_owner AS owner",
			"scope.source_key = ANY(",
			"scope.scope_id = ANY(",
			"GROUP BY",
			"ORDER BY group_count DESC, group_key ASC",
		} {
			if !strings.Contains(kindFreeSQL, want) {
				t.Errorf("kind-free summary SQL missing %q:\n%s", want, kindFreeSQL)
			}
		}
		if strings.Contains(strings.ToLower(kindFreeSQL), "unnest(") {
			t.Errorf("summary SQL must not use LEFT JOIN unnest(...):\n%s", kindFreeSQL)
		}
		if strings.Contains(kindFreeSQL, "fact_kind") {
			t.Errorf("non-origin summary SQL must remain kind-free for pinnedKindFree:\n%s", kindFreeSQL)
		}
		if len(kindFreeArgs) < 6 {
			t.Fatalf("args len = %d, want bound grants and filters", len(kindFreeArgs))
		}

		originSQL, originArgs := buildCloudResourceSummaryQueryWithMatches(CloudResourceSummaryFilter{
			GroupBy:              "management_origin",
			Provider:             "aws",
			ServiceKind:          "rds",
			State:                "available",
			Query:                "prod",
			Limit:                101,
			AllScopes:            false,
			AllowedRepositoryIDs: []string{"repository:allowed"},
			AllowedScopeIDs:      []string{"scope:allowed"},
		}, cloudResourceFactMatches{})
		for _, want := range []string{
			"WITH active_generations AS NOT MATERIALIZED",
			"reducer_cloud_resource_identity",
			"terraform_state_resource",
			"scope.source_key = ANY(",
			"scope.scope_id = ANY(",
			"GROUP BY",
		} {
			if !strings.Contains(originSQL, want) {
				t.Errorf("origin summary SQL missing %q:\n%s", want, originSQL)
			}
		}
		if len(originArgs) < 6 {
			t.Fatalf("originArgs len = %d, want bound grants and filters", len(originArgs))
		}
	})
}

func TestCloudResourceOwningRepoScopedIsolationF7(t *testing.T) {
	t.Parallel()

	t.Run("cloud-scope-only token omits ungranted owning_repo_id from enrichment and graph", func(t *testing.T) {
		t.Parallel()

		store := &stubEnrichedCloudResourceStore{
			stubCloudResourceListStore: stubCloudResourceListStore{
				rows: []CloudResourceListIdentity{
					{UID: "ec2-secret", ResourceType: "aws_ec2_instance"},
				},
			},
			enrichment: map[string]CloudResourceEnrichment{
				"ec2-secret": {
					ManagementOrigin:      "applied",
					OwningRepoID:          "repository:other-secret",
					TerraformStateAddress: "aws_instance.secret",
				},
			},
		}
		row := cloudRow("ec2-secret", "aws_ec2_instance", "secret-box")
		row["owning_repo_id"] = "repository:other-secret"
		graph := &stubCloudGraphQuery{rows: []map[string]any{row}}
		mux := newPagedCloudHandler(graph, store)

		req := httptest.NewRequest(http.MethodGet, "/api/v0/cloud/resources?limit=10", nil)
		req = req.WithContext(ContextWithAuthContext(req.Context(), AuthContext{
			Mode:            AuthModeScoped,
			TenantID:        "tenant-cloud-only",
			AllowedScopeIDs: []string{"aws:123456789012:us-east-1:ec2"},
		}))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		if got, want := w.Code, http.StatusOK; got != want {
			t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
		}
		body := decodeCloudBody(t, w)
		resources := body["resources"].([]any)
		if len(resources) != 1 {
			t.Fatalf("resources len = %d, want 1", len(resources))
		}
		first := resources[0].(map[string]any)
		if got, exists := first["owning_repo_id"]; exists && got != "" {
			t.Fatalf("cloud-scope-only token leaked ungranted owning_repo_id=%v", got)
		}
	})

	t.Run("scoped token with granted repo surfaces granted owning_repo_id and suppresses ungranted", func(t *testing.T) {
		t.Parallel()

		store := &stubEnrichedCloudResourceStore{
			stubCloudResourceListStore: stubCloudResourceListStore{
				rows: []CloudResourceListIdentity{
					{UID: "ec2-allowed", ResourceType: "aws_ec2_instance"},
					{UID: "ec2-ungranted", ResourceType: "aws_s3_bucket"},
				},
			},
			enrichment: map[string]CloudResourceEnrichment{
				"ec2-allowed":   {ManagementOrigin: "declared", OwningRepoID: "repository:allowed"},
				"ec2-ungranted": {ManagementOrigin: "declared", OwningRepoID: "repository:ungranted"},
			},
		}
		graph := &stubCloudGraphQuery{rows: []map[string]any{
			cloudRow("ec2-allowed", "aws_ec2_instance", "allowed"),
			cloudRow("ec2-ungranted", "aws_s3_bucket", "ungranted"),
		}}
		mux := newPagedCloudHandler(graph, store)

		req := httptest.NewRequest(http.MethodGet, "/api/v0/cloud/resources?limit=10", nil)
		req = req.WithContext(ContextWithAuthContext(req.Context(), AuthContext{
			Mode:                 AuthModeScoped,
			TenantID:             "tenant-repo-only",
			AllowedRepositoryIDs: []string{"repository:allowed"},
			AllowedScopeIDs:      []string{"aws:123456789012:us-east-1:ec2"},
		}))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		if got, want := w.Code, http.StatusOK; got != want {
			t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
		}
		body := decodeCloudBody(t, w)
		resources := body["resources"].([]any)
		if got := resources[0].(map[string]any)["owning_repo_id"]; got != "repository:allowed" {
			t.Fatalf("granted row owning_repo_id = %v, want repository:allowed", got)
		}
		if got, exists := resources[1].(map[string]any)["owning_repo_id"]; exists && got != "" {
			t.Fatalf("ungranted row owning_repo_id = %v, want omitted", got)
		}
	})

	t.Run("ungranted owning_repo_id query filter enforces allowed_repository_ids in SQL", func(t *testing.T) {
		t.Parallel()
		sqlText, _ := buildCloudResourceIdentityListQueryWithMatches(CloudResourceListPageFilter{
			OwningRepoID:         "repository:ungranted",
			Limit:                11,
			AllScopes:            false,
			AllowedRepositoryIDs: []string{"repository:allowed"},
			AllowedScopeIDs:      []string{"aws:123456789012:us-east-1:ec2"},
		}, cloudResourceFactMatches{})
		if !strings.Contains(sqlText, "= ANY(") || !strings.Contains(sqlText, "owning_repo_id") {
			t.Fatalf("expected scoped owning_repo_id guard in SQL:\n%s", sqlText)
		}
	})
}

func TestEnrichCloudResourcesReturnsWrappedJSONUnmarshalErrorF6(t *testing.T) {
	t.Parallel()

	db := sql.OpenDB(&queuedSQLConnector{
		responses: []queuedSQLResult{
			{
				cols: []string{"uid", "resource_type", "source_fact_id", "arn", "owner_management_origin", "owner_owning_repo_id", "owner_state_address"},
				rows: [][]driver.Value{
					{"ec2-1", "aws_ec2_instance", "fact-src-1", "arn:aws:ec2:us-east-1:123:instance/i-1", "observed", "", ""},
				},
			},
			{
				cols: []string{"row_kind", "match_key", "management_origin", "owning_repo_id", "terraform_state_address", "drift_config_scope_id", "state_backend_kind", "state_locator_hash", "attributes"},
				rows: [][]driver.Value{
					{"source_fact", "fact-src-1", "", "", "", "", "", "", []byte("{not-json")},
				},
			},
		},
	})
	t.Cleanup(func() { _ = db.Close() })

	store := NewPostgresCloudResourceListStore(db)
	_, err := store.EnrichCloudResources(context.Background(), []CloudResourceListIdentity{
		{UID: "ec2-1", ResourceType: "aws_ec2_instance"},
	}, true, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "decode cloud resource attributes") {
		t.Fatalf("EnrichCloudResources malformed attributes err = %v, want wrapped decode error", err)
	}
}

func TestHydrateCloudResourceOwnershipFromWorkloadUsesAndMatchesStateF3(t *testing.T) {
	t.Parallel()

	store := &stubEnrichedCloudResourceStore{
		stubCloudResourceListStore: stubCloudResourceListStore{
			rows: []CloudResourceListIdentity{
				{UID: "ec2-uses", ResourceType: "aws_ec2_instance"},
				{UID: "s3-state", ResourceType: "aws_s3_bucket"},
			},
		},
		enrichment: map[string]CloudResourceEnrichment{
			"ec2-uses": {ManagementOrigin: "observed"},
			"s3-state": {ManagementOrigin: "applied", TerraformStateAddress: "aws_s3_bucket.assets"},
		},
	}
	graph := &routingCloudGraphQuery{runFn: func(cypher string, params map[string]any) ([]map[string]any, error) {
		switch {
		case strings.Contains(cypher, "MATCH (wi:WorkloadInstance)-[:USES]->(n:CloudResource)"):
			return []map[string]any{
				{"uid": "ec2-uses", "repo_id": "repository:app-service"},
			}, nil
		case strings.Contains(cypher, "MATCH (c:TerraformResource)-[:MATCHES_STATE]->(s:TerraformStateResource)"):
			return []map[string]any{
				{"address": "aws_s3_bucket.assets", "repo_id": "repository:infra-tf"},
			}, nil
		default:
			return []map[string]any{
				cloudRow("ec2-uses", "aws_ec2_instance", "app-ec2"),
				cloudRow("s3-state", "aws_s3_bucket", "assets-bucket"),
			}, nil
		}
	}}
	mux := newPagedCloudHandler(graph, store)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/cloud/resources?limit=10", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if got, want := w.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
	}
	body := decodeCloudBody(t, w)
	resources := body["resources"].([]any)
	if len(resources) != 2 {
		t.Fatalf("resources len = %d, want 2", len(resources))
	}
	if got := resources[0].(map[string]any)["owning_repo_id"]; got != "repository:app-service" {
		t.Fatalf("ec2-uses owning_repo_id = %v, want repository:app-service", got)
	}
	if got := resources[1].(map[string]any)["owning_repo_id"]; got != "repository:infra-tf" {
		t.Fatalf("s3-state owning_repo_id = %v, want repository:infra-tf", got)
	}
}

type queuedSQLResult struct {
	cols []string
	rows [][]driver.Value
}

type queuedSQLConnector struct {
	responses []queuedSQLResult
}

func (c *queuedSQLConnector) Connect(context.Context) (driver.Conn, error) {
	return &queuedSQLConn{responses: c.responses}, nil
}

func (c *queuedSQLConnector) Driver() driver.Driver { return nil }

type queuedSQLConn struct {
	responses []queuedSQLResult
	idx       int
}

func (c *queuedSQLConn) Prepare(string) (driver.Stmt, error) { return nil, nil }
func (c *queuedSQLConn) Close() error                        { return nil }
func (c *queuedSQLConn) Begin() (driver.Tx, error)           { return nil, nil }
func (c *queuedSQLConn) CheckNamedValue(*driver.NamedValue) error {
	return nil
}

func (c *queuedSQLConn) QueryContext(_ context.Context, _ string, _ []driver.NamedValue) (driver.Rows, error) {
	if c.idx >= len(c.responses) {
		return &queuedSQLRows{}, nil
	}
	res := c.responses[c.idx]
	c.idx++
	return &queuedSQLRows{cols: res.cols, rows: res.rows}, nil
}

type queuedSQLRows struct {
	cols []string
	rows [][]driver.Value
	idx  int
}

func (r *queuedSQLRows) Columns() []string { return r.cols }
func (r *queuedSQLRows) Close() error      { return nil }
func (r *queuedSQLRows) Next(dest []driver.Value) error {
	if r.idx >= len(r.rows) {
		return io.EOF
	}
	copy(dest, r.rows[r.idx])
	r.idx++
	return nil
}

type routingCloudGraphQuery struct {
	runFn func(cypher string, params map[string]any) ([]map[string]any, error)
}

func (g *routingCloudGraphQuery) Run(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	return g.runFn(cypher, params)
}

func (g *routingCloudGraphQuery) RunSingle(context.Context, string, map[string]any) (map[string]any, error) {
	return nil, errors.New("RunSingle not used by cloud resources")
}

func TestSummarizeCloudResourcesOffsetAndPagination(t *testing.T) {
	t.Parallel()

	t.Run("rejects invalid offset", func(t *testing.T) {
		t.Parallel()
		store := &stubEnrichedCloudResourceStore{}
		mux := newPagedCloudHandler(&stubCloudGraphQuery{}, store)
		for _, raw := range []string{"-1", "10001", "abc"} {
			req := httptest.NewRequest(http.MethodGet, "/api/v0/cloud/resources/summary?offset="+raw, nil)
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, req)
			if got, want := w.Code, http.StatusBadRequest; got != want {
				t.Fatalf("offset=%s status=%d, want %d; body=%s", raw, got, want, w.Body.String())
			}
		}
	})

	t.Run("postgres summary forwards offset and emits next_offset and pagination", func(t *testing.T) {
		t.Parallel()
		store := &stubEnrichedCloudResourceStore{
			summary: CloudResourceSummary{
				Total:     12,
				Truncated: true,
				Groups: []CloudResourceSummaryGroup{
					{Key: "aws_ec2_instance", Count: 4},
					{Key: "aws_rds_instance", Count: 3},
				},
			},
		}
		mux := newPagedCloudHandler(&stubCloudGraphQuery{}, store)
		req := httptest.NewRequest(http.MethodGet,
			"/api/v0/cloud/resources/summary?group_by=management_origin&limit=2&offset=2",
			nil,
		)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if got, want := w.Code, http.StatusOK; got != want {
			t.Fatalf("status=%d, want %d; body=%s", got, want, w.Body.String())
		}
		if store.summaryFilter.Offset != 2 || store.summaryFilter.Limit != 2 {
			t.Fatalf("summaryFilter = %+v, want Offset=2 Limit=2", store.summaryFilter)
		}
		body := decodeCloudBody(t, w)
		if body["offset"] != float64(2) || body["next_offset"] != float64(4) {
			t.Fatalf("offset/next_offset = %v/%v, want 2/4", body["offset"], body["next_offset"])
		}
		pm, ok := body["pagination"].(map[string]any)
		if !ok || pm["mode"] != "offset" || pm["has_more"] != true || pm["returned"] != float64(2) {
			t.Fatalf("pagination = %#v", body["pagination"])
		}
		nextArgs, _ := pm["next_args"].(map[string]any)
		if nextArgs["offset"] != float64(4) {
			t.Fatalf("pagination.next_args = %#v, want offset=4", nextArgs)
		}
	})

	t.Run("neo4j direct summary slices by offset with exact total_count", func(t *testing.T) {
		t.Parallel()
		graph := &stubCloudGraphQuery{rows: []map[string]any{
			{"key": "aws_s3_bucket", "count": int64(10)},
			{"key": "aws_ec2_instance", "count": int64(5)},
			{"key": "aws_rds_instance", "count": int64(2)},
		}}
		mux := newPagedCloudHandler(graph, &stubEnrichedCloudResourceStore{})
		req := httptest.NewRequest(http.MethodGet,
			"/api/v0/cloud/resources/summary?group_by=resource_type&limit=1&offset=1",
			nil,
		)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if got, want := w.Code, http.StatusOK; got != want {
			t.Fatalf("status=%d, want %d; body=%s", got, want, w.Body.String())
		}
		body := decodeCloudBody(t, w)
		if body["total"] != float64(17) || body["count"] != float64(1) || body["offset"] != float64(1) || body["next_offset"] != float64(2) {
			t.Fatalf("unexpected neo4j summary body: %#v", body)
		}
		groups := body["groups"].([]any)
		if groups[0].(map[string]any)["key"] != "aws_ec2_instance" {
			t.Fatalf("groups[0] = %#v, want aws_ec2_instance", groups[0])
		}
		pm := body["pagination"].(map[string]any)
		if pm["total_count"] != float64(3) || pm["total_count_accuracy"] != "exact" || pm["has_more"] != true {
			t.Fatalf("pagination = %#v", pm)
		}
	})

	t.Run("summary SQL appends OFFSET only when Offset > 0", func(t *testing.T) {
		t.Parallel()
		sqlZero, _ := buildCloudResourceSummaryQueryWithMatches(CloudResourceSummaryFilter{
			GroupBy:   "resource_type",
			Limit:     11,
			AllScopes: true,
		}, cloudResourceFactMatches{})
		if strings.Contains(sqlZero, "OFFSET $") {
			t.Fatalf("zero-offset SQL must not carry OFFSET $:\n%s", sqlZero)
		}
		sqlPaged, argsPaged := buildCloudResourceSummaryQueryWithMatches(CloudResourceSummaryFilter{
			GroupBy:   "resource_type",
			Limit:     11,
			Offset:    20,
			AllScopes: true,
		}, cloudResourceFactMatches{})
		if !strings.Contains(sqlPaged, "LIMIT $1 OFFSET $2") {
			t.Fatalf("paged summary SQL missing LIMIT $1 OFFSET $2:\n%s", sqlPaged)
		}
		if len(argsPaged) != 2 || argsPaged[1] != 20 {
			t.Fatalf("paged args = %#v, want [11 20]", argsPaged)
		}
	})
}

type replayEC2Executor struct {
	stmts []sourcecypher.Statement
}

func (e *replayEC2Executor) Execute(_ context.Context, stmt sourcecypher.Statement) error {
	e.stmts = append(e.stmts, stmt)
	return nil
}

type replayEC2ExistenceReader struct{}

func (replayEC2ExistenceReader) Run(_ context.Context, _ string, params map[string]any) ([]map[string]any, error) {
	candidates, _ := params["candidate_uids"].([]any)
	out := make([]map[string]any, 0, len(candidates))
	for _, c := range candidates {
		if uid, ok := c.(string); ok && uid != "" {
			out = append(out, map[string]any{"existing_uid": uid})
		}
	}
	return out, nil
}

// TestEC2IdentityProducerToConsumerReplayConvergence pins the producer-to-consumer
// chain from the external collector's aws_ec2_instance aws_resource envelope shape
// (eshu-hq/eshu-collector-aws-cloud@f0ed66293bd92e5aba10d056ab592a9150272a46, PR #125)
// across duplicate and re-ingested observations through reducer row extraction,
// EC2InstanceIdentityNodeWriter Cypher batching, and query attribute hydration.
func TestEC2IdentityProducerToConsumerReplayConvergence(t *testing.T) {
	t.Parallel()

	t1 := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	t2 := t1.Add(5 * time.Minute)
	makeCollectorEnvelope := func(factID string, observedAt time.Time, displayName, ltID, asgName string) facts.Envelope {
		return facts.Envelope{
			FactID:     factID,
			FactKind:   cloud.AWSResourceFactKind,
			ObservedAt: observedAt,
			Payload: map[string]any{
				"account_id":          "123456789012",
				"region":              "us-east-1",
				"service_kind":        "ec2",
				"resource_type":       "aws_ec2_instance",
				"resource_id":         "i-0abc1234def567890",
				"arn":                 "arn:aws:ec2:us-east-1:123456789012:instance/i-0abc1234def567890",
				"name":                "i-0abc1234def567890",
				"state":               "running",
				"correlation_anchors": []string{"i-0abc1234def567890", "arn:aws:ec2:us-east-1:123456789012:instance/i-0abc1234def567890"},
				"attributes": map[string]any{
					"ami_id":                 "ami-0123456789abcdef0",
					"platform_details":       "Linux/UNIX",
					"architecture":           "x86_64",
					"display_name":           displayName,
					"launch_template_id":     ltID,
					"autoscaling_group_name": asgName,
				},
			},
		}
	}

	// Duplicate delivery + newer re-ingest in out-of-order slice order must converge to the latest observation.
	batch := []facts.Envelope{
		makeCollectorEnvelope("fact-2", t2, "asg-web-prod", "lt-0123456789abcdef0", "asg-web"),
		makeCollectorEnvelope("fact-1", t1, "asg-web-stale", "lt-00000000000000001", "asg-stale"),
		makeCollectorEnvelope("fact-2-dup", t2, "asg-web-prod", "lt-0123456789abcdef0", "asg-web"),
	}

	runReplay := func() map[string]any {
		rows, quarantined, err := ec2instance.ExtractEC2InstanceIdentityNodeRows(batch)
		if err != nil || len(quarantined) != 0 || len(rows) != 1 {
			t.Fatalf("ExtractEC2InstanceIdentityNodeRows = rows:%d quarantined:%d err:%v", len(rows), len(quarantined), err)
		}
		exec := &replayEC2Executor{}
		writer := cypherec2.NewEC2InstanceIdentityNodeWriter(exec, replayEC2ExistenceReader{}, 50)
		if err := writer.WriteEC2InstanceIdentityNodes(context.Background(), rows, "aws:123456789012:us-east-1:ec2", "gen-2", "reducer/ec2-instance-identity"); err != nil {
			t.Fatalf("WriteEC2InstanceIdentityNodes() error = %v", err)
		}
		if len(exec.stmts) != 1 {
			t.Fatalf("writer statements = %d, want 1", len(exec.stmts))
		}
		writtenRows := exec.stmts[0].Parameters["rows"].([]map[string]any)
		if len(writtenRows) != 1 {
			t.Fatalf("written rows = %d, want 1", len(writtenRows))
		}
		// Consumer query hydration from graph row + allowlisted raw attributes.
		rawAttrs := batch[0].Payload["attributes"].(map[string]any)
		fromGraph := mergeGraphCloudResourceAttributes("aws_ec2_instance", writtenRows[0], nil)
		fromFact := extractAllowlistedCloudResourceAttributes("aws_ec2_instance", rawAttrs)
		for _, k := range []string{"ami_id", "display_name", "launch_template_id", "autoscaling_group_name"} {
			if fromGraph[k] != fromFact[k] {
				t.Fatalf("graph vs fact mismatch on %q: graph=%v fact=%v", k, fromGraph[k], fromFact[k])
			}
		}
		return fromGraph
	}

	first := runReplay()
	second := runReplay()
	want := map[string]any{
		"ami_id":                 "ami-0123456789abcdef0",
		"display_name":           "asg-web-prod",
		"launch_template_id":     "lt-0123456789abcdef0",
		"autoscaling_group_name": "asg-web",
	}
	if !reflect.DeepEqual(first, want) || !reflect.DeepEqual(first, second) {
		t.Fatalf("producer-consumer replay mismatch: first=%#v second=%#v want=%#v", first, second, want)
	}
}
