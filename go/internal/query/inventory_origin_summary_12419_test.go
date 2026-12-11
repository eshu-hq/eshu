// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/correlation/cloudinventory"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
)

func TestCloudResourceSummaryGroupByProvider12419(t *testing.T) {
	t.Parallel()

	if !isValidCloudResourceSummaryGroupBy("provider") {
		t.Fatal("isValidCloudResourceSummaryGroupBy(\"provider\") = false, want true")
	}

	store := &stubEnrichedCloudResourceStore{
		summary: CloudResourceSummary{
			Total: 4,
			Groups: []CloudResourceSummaryGroup{
				{Key: "aws", Count: 2},
				{Key: "gcp", Count: 1},
				{Key: "cloudflare", Count: 1},
			},
		},
	}
	// Exercise the Postgres owner-ledger fallback for group_by=provider
	// (unscoped requests with Neo4j wired aggregate directly over :CloudResource).
	mux := newPagedCloudHandler(nil, store)
	req := httptest.NewRequest(http.MethodGet, "/api/v0/cloud/resources/summary?group_by=provider&limit=10", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if got, want := w.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
	}
	if store.summaryFilter.GroupBy != "provider" {
		t.Fatalf("summaryFilter.GroupBy = %q, want provider", store.summaryFilter.GroupBy)
	}
	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if got := body["group_by"]; got != "provider" {
		t.Fatalf("response group_by = %v, want provider", got)
	}

	summarySQL, _ := buildCloudResourceSummaryQueryWithMatches(CloudResourceSummaryFilter{
		GroupBy:   "provider",
		Limit:     10,
		AllScopes: true,
	}, cloudResourceFactMatches{})
	if !strings.Contains(summarySQL, "collector_kind") {
		t.Fatalf("summary SQL for group_by=provider missing collector_kind expression:\n%s", summarySQL)
	}
	if strings.Contains(summarySQL, "owner.winning_row->>'resource_type'), ''), 'unknown') AS group_key") {
		t.Fatalf("summary SQL for group_by=provider fell back to resource_type:\n%s", summarySQL)
	}

	repoBatchSQL, _ := buildCloudResourceOwningRepoSummaryBatchQuery(CloudResourceSummaryFilter{
		GroupBy:      "provider",
		OwningRepoID: "repository:infra",
		AllScopes:    true,
	}, cloudResourceFactMatches{}, "", "", 500)
	if !strings.Contains(repoBatchSQL, "collector_kind") || strings.Contains(repoBatchSQL, "owner.winning_row->>'resource_type'), ''), 'unknown') AS group_key") {
		t.Fatalf("owning_repo batch SQL for group_by=provider missing collector_kind grouping:\n%s", repoBatchSQL)
	}
}

func TestCloudResourceSummaryUsesSetBasedJoinNoCorrelatedSubPlanAndSingleQuery12419(t *testing.T) {
	t.Parallel()

	for _, groupBy := range []string{"resource_type", "provider", "account_id", "region", "management_origin"} {
		t.Run("group_by="+groupBy, func(t *testing.T) {
			t.Parallel()
			sqlText, _ := buildCloudResourceSummaryQueryWithMatches(CloudResourceSummaryFilter{
				GroupBy:   groupBy,
				Limit:     100,
				AllScopes: true,
			}, cloudResourceFactMatches{})
			if strings.Contains(sqlText, "COALESCE((SELECT TRUE") {
				t.Fatalf("summary SQL (%s) still uses un-decorrelatable correlated COALESCE((SELECT TRUE ...)) SubPlan:\n%s", groupBy, sqlText)
			}
			if !strings.Contains(sqlText, "active_generations") {
				t.Fatalf("summary SQL (%s) missing active_generations set-based CTE:\n%s", groupBy, sqlText)
			}
		})
	}

	// SummarizeCloudResources(group_by=management_origin) must execute in 1 SQL query
	// instead of running the 50-batch applyCloudResourceSummaryOriginOverrides loop.
	var calls []recordedSQLCall
	db := sql.OpenDB(&recordingSQLConnector{
		calls: &calls,
		respond: func(query string, _ []any) queuedSQLResult {
			if isStampGateProbe(query) {
				return stampGateQueuedResult(true)
			}
			return queuedSQLResult{
				cols: []string{"group_key", "group_count", "total_count"},
				rows: [][]driver.Value{
					{"applied", int64(12), int64(20)},
					{"observed", int64(8), int64(20)},
				},
			}
		},
	})
	t.Cleanup(func() { _ = db.Close() })

	store := NewPostgresCloudResourceListStore(db)
	summary, err := store.SummarizeCloudResources(context.Background(), CloudResourceSummaryFilter{
		GroupBy:   "management_origin",
		Limit:     10,
		AllScopes: true,
	})
	if err != nil {
		t.Fatalf("SummarizeCloudResources(management_origin): %v", err)
	}
	// #12438/#12444 add primary-key marker probes ahead of the summary
	// (stamp marker, plus the origin-inputs marker when stamps exist —
	// both answer from graph_node_owner_backfill_state, so both count as
	// probes); the grouped counts still execute as exactly 1 set-based
	// query.
	summaryCalls := 0
	for _, call := range calls {
		if !isStampGateProbe(call.query) {
			summaryCalls++
		}
	}
	if summaryCalls != 1 || len(calls) != summaryCalls+2 {
		t.Fatalf("SummarizeCloudResources(management_origin) executed %d SQL queries (%d non-probe), want dual marker probes + 1 set-based query", len(calls), summaryCalls)
	}
	if summary.Total != 20 || len(summary.Groups) != 2 || summary.Groups[0].Key != "applied" || summary.Groups[0].Count != 12 {
		t.Fatalf("summary = %+v, want total=20 applied=12 observed=8", summary)
	}
}

func TestCloudResourceOriginKeyspaceBridgeAndTFStateFallback12419(t *testing.T) {
	t.Parallel()

	const (
		arnAppliedByIdentity = "arn:aws:s3:::applied-via-identity-bridge"
		arnAppliedByState    = "arn:aws:ec2:us-east-1:123456789012:instance/i-stateonly"
		arnDeclaredWithState = "arn:aws:rds:us-east-1:123456789012:db:declared-db"
	)

	// Real keyspace mismatch: graph_node_owner uses payloadcore.CloudResourceUID (raw 64-char SHA-256 hex)
	// while reducer_cloud_resource_identity uses cloudinventory.ResolveProviderIdentity ("cloud_resource:<sha256>").
	ownerUIDIdentity := payloadcore.CloudResourceUID("123456789012", "us-east-1", "aws_s3_bucket", arnAppliedByIdentity)
	ownerUIDState := payloadcore.CloudResourceUID("123456789012", "us-east-1", "aws_ec2_instance", arnAppliedByState)
	ownerUIDDeclared := payloadcore.CloudResourceUID("123456789012", "us-east-1", "aws_rds_db_instance", arnDeclaredWithState)
	admissionUID := cloudinventory.ResolveProviderIdentity(cloudinventory.ProviderAWS, arnAppliedByIdentity).CloudResourceUID
	if ownerUIDIdentity == admissionUID {
		t.Fatalf("test fixture bug: ownerUID %q unexpectedly equals admissionUID %q", ownerUIDIdentity, admissionUID)
	}

	var calls []recordedSQLCall
	db := sql.OpenDB(&recordingSQLConnector{
		calls: &calls,
		respond: func(query string, _ []any) queuedSQLResult {
			if strings.Contains(query, "FROM graph_node_owner AS owner") {
				return queuedSQLResult{
					cols: []string{"uid", "resource_type", "source_fact_id", "arn", "owner_management_origin", "owner_owning_repo_id", "owner_state_address"},
					rows: [][]driver.Value{
						{ownerUIDIdentity, "aws_s3_bucket", "src-1", arnAppliedByIdentity, "", "", ""},
						{ownerUIDState, "aws_ec2_instance", "src-2", arnAppliedByState, "", "", ""},
						{ownerUIDDeclared, "aws_rds_db_instance", "src-3", arnDeclaredWithState, "", "", ""},
					},
				}
			}
			return queuedSQLResult{
				cols: []string{"row_kind", "match_key", "management_origin", "owning_repo_id", "terraform_state_address", "drift_config_scope_id", "state_backend_kind", "state_locator_hash", "attributes"},
				rows: [][]driver.Value{
					// Bridged via raw_identity (admissionUID != ownerUIDIdentity)
					{"identity_raw", arnAppliedByIdentity, "applied", "repository:infra-s3", "aws_s3_bucket.logs", "", "", "", []byte(`{}`)},
					// Identity still says observed (or absent), but active terraform_state_resource matches ARN -> must become "applied"
					{"identity_raw", arnAppliedByState, "observed", "", "", "", "", "", []byte(`{}`)},
					{"state_match", arnAppliedByState, "", "repository:infra-ec2", "aws_instance.web", "", "", "", []byte(`{}`)},
					// Declared identity + active state match -> must stay "declared"
					{"identity_raw", arnDeclaredWithState, "declared", "repository:infra-rds", "aws_db_instance.main", "", "", "", []byte(`{}`)},
					{"state_match", arnDeclaredWithState, "", "repository:infra-rds", "aws_db_instance.main", "", "", "", []byte(`{}`)},
				},
			}
		},
	})
	t.Cleanup(func() { _ = db.Close() })

	store := NewPostgresCloudResourceListStore(db)
	enriched, err := store.EnrichCloudResources(context.Background(), []CloudResourceListIdentity{
		{UID: ownerUIDIdentity, ResourceType: "aws_s3_bucket"},
		{UID: ownerUIDState, ResourceType: "aws_ec2_instance"},
		{UID: ownerUIDDeclared, ResourceType: "aws_rds_db_instance"},
	}, true, nil, nil)
	if err != nil {
		t.Fatalf("EnrichCloudResources: %v", err)
	}
	if len(calls) < 2 || !strings.Contains(calls[1].query, "raw_identity") {
		t.Fatalf("EnrichCloudResources facts query must bridge reducer_cloud_resource_identity via raw_identity; calls=%d", len(calls))
	}
	if got := enriched[ownerUIDIdentity].ManagementOrigin; got != "applied" {
		t.Fatalf("identity-bridged resource ManagementOrigin = %q, want applied", got)
	}
	if got := enriched[ownerUIDIdentity].OwningRepoID; got != "repository:infra-s3" {
		t.Fatalf("identity-bridged resource OwningRepoID = %q, want repository:infra-s3", got)
	}
	if got := enriched[ownerUIDState].ManagementOrigin; got != "applied" {
		t.Fatalf("tfstate-matched resource with stale observed identity ManagementOrigin = %q, want applied", got)
	}
	if got := enriched[ownerUIDDeclared].ManagementOrigin; got != "declared" {
		t.Fatalf("declared resource with tfstate match ManagementOrigin = %q, want declared", got)
	}
}

func TestListCloudResourceIdentitiesByOriginUsesSingleSetBasedSQL12419(t *testing.T) {
	t.Parallel()

	var calls []recordedSQLCall
	db := sql.OpenDB(&recordingSQLConnector{
		calls: &calls,
		respond: func(query string, _ []any) queuedSQLResult {
			if strings.Contains(query, "graph_node_owner_backfill_state") {
				// #12444: the list entry probes the dual stamped markers;
				// answer "no marker" so this test keeps pinning the legacy
				// single set-based list query.
				return queuedSQLResult{cols: []string{"exists"}, rows: [][]driver.Value{{false}}}
			}
			return queuedSQLResult{
				cols: []string{"uid", "resource_type"},
				rows: [][]driver.Value{
					{"uid-applied-1", "aws_ec2_instance"},
				},
			}
		},
	})
	t.Cleanup(func() { _ = db.Close() })

	store := NewPostgresCloudResourceListStore(db)
	page, err := store.ListCloudResourceIdentityPage(context.Background(), CloudResourceListPageFilter{
		ManagementOrigin: "applied",
		Limit:            51,
		AllScopes:        true,
	})
	if err != nil {
		t.Fatalf("ListCloudResourceIdentityPage(applied): %v", err)
	}
	// Exactly one set-based list query beyond the marker probe.
	listCalls := 0
	sqlText := ""
	for _, call := range calls {
		if strings.Contains(call.query, "graph_node_owner_backfill_state") {
			continue
		}
		listCalls++
		sqlText = call.query
	}
	if listCalls != 1 {
		t.Fatalf("ListCloudResourceIdentityPage(applied) executed %d list SQL queries, want 1 set-based query", listCalls)
	}
	if strings.Contains(sqlText, "COALESCE((SELECT TRUE") {
		t.Fatalf("origin list SQL must not use correlated COALESCE((SELECT TRUE ...)) SubPlan:\n%s", sqlText)
	}
	for _, want := range []string{"raw_identity", "terraform_state_resource", "reducer_cloud_resource_identity"} {
		if !strings.Contains(sqlText, want) {
			t.Fatalf("origin list SQL missing %q:\n%s", want, sqlText)
		}
	}
	if len(page.Identities) != 1 || page.Identities[0].UID != "uid-applied-1" || page.ScanTruncated {
		t.Fatalf("page = %+v, want 1 row and ScanTruncated=false", page)
	}
}
