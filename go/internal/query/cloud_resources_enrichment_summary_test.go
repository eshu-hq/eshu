// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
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
		sqlText, args := buildCloudResourceSummaryQueryWithMatches(CloudResourceSummaryFilter{
			GroupBy:              "management_origin",
			Provider:             "aws",
			ServiceKind:          "rds",
			State:                "available",
			Query:                "prod",
			Limit:                101,
			AllScopes:            false,
			AllowedRepositoryIDs: []string{"repository:allowed"},
			AllowedScopeIDs:      []string{"scope:allowed"},
		}, cloudResourceFactMatches{
			overrideUIDs:   []string{"uid-1"},
			overrideOrigin: []string{"declared"},
		})
		for _, want := range []string{
			"FROM graph_node_owner AS owner",
			"LEFT JOIN unnest(",
			"scope.source_key = ANY(",
			"fact.scope_id = ANY(",
			"GROUP BY",
			"ORDER BY group_count DESC, group_key ASC",
		} {
			if !strings.Contains(sqlText, want) {
				t.Errorf("summary SQL missing %q:\n%s", want, sqlText)
			}
		}
		if len(args) < 6 {
			t.Fatalf("args len = %d, want bound grants and filters", len(args))
		}
		overrideSQL, overrideArgs := buildCloudResourceOriginOverridesQuery(false, []string{"repository:allowed"}, []string{"scope:allowed"})
		for _, want := range []string{
			"reducer_cloud_resource_identity",
			"scope.source_key = ANY(",
			"fact.scope_id = ANY(",
		} {
			if !strings.Contains(overrideSQL, want) {
				t.Errorf("override SQL missing %q:\n%s", want, overrideSQL)
			}
		}
		if len(overrideArgs) != 2 {
			t.Fatalf("overrideArgs len = %d, want 2", len(overrideArgs))
		}
	})
}
