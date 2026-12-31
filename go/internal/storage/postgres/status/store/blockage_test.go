// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

func TestReducerQueueBlockagesReportAWSRelationshipReadinessWait(t *testing.T) {
	t.Parallel()

	queryer := &fakeQueryer{responses: []fakeRows{{rows: nil}}}
	if _, err := listReducerConflictBlockages(
		context.Background(),
		queryer,
		time.Date(2026, time.May, 31, 10, 30, 0, 0, time.UTC),
	); err != nil {
		t.Fatalf("listReducerConflictBlockages() error = %v", err)
	}
	if len(queryer.queries) != 1 {
		t.Fatalf("queries = %d, want 1", len(queryer.queries))
	}

	query := queryer.queries[0]
	for _, want := range []string{
		"active_fact_work_items AS (",
		"FROM fact_work_items AS work",
		"FROM ingestion_scopes AS scope",
		"WHERE generation.generation_id = scope.active_generation_id",
		"work.stage IN ('reducer', 'projector')",
		"work.status IN ('pending', 'retrying', 'failed', 'dead_letter')",
		"stale_generation.ingested_at < scope_state.active_ingested_at",
		"stale_generation.generation_id < scope_state.present_active_generation_id",
		"FROM active_fact_work_items",
		"readiness_blocked AS (",
		"JOIN reducer_claim_readiness_requirements AS readiness_req",
		"readiness_phase.acceptance_unit_id = CASE readiness_req.acceptance_unit_source",
		"readiness_phase.keyspace = readiness_req.keyspace",
		"readiness_phase.phase = readiness_req.phase",
		"'readiness' AS conflict_domain",
		"readiness_req.keyspace || ':' || readiness_req.phase || ':'",
	} {
		if !strings.Contains(query, want) {
			t.Fatalf("blockage query missing AWS relationship readiness diagnostic %q:\n%s", want, query)
		}
	}
	if !queryHasBoundedReadinessRequirement(
		query,
		string(reducer.DomainAWSRelationshipMaterialization),
		"cloud_resource_uid",
		"canonical_nodes_committed",
	) {
		t.Fatalf("blockage query missing AWS relationship readiness requirement:\n%s", query)
	}
}

func TestReducerQueueBlockagesReportIAMPermissionReadinessWait(t *testing.T) {
	t.Parallel()

	queryer := &fakeQueryer{responses: []fakeRows{{rows: nil}}}
	if _, err := listReducerConflictBlockages(
		context.Background(),
		queryer,
		time.Date(2026, time.June, 6, 10, 30, 0, 0, time.UTC),
	); err != nil {
		t.Fatalf("listReducerConflictBlockages() error = %v", err)
	}
	if len(queryer.queries) != 1 {
		t.Fatalf("queries = %d, want 1", len(queryer.queries))
	}

	query := queryer.queries[0]
	for _, domain := range []reducercontract.Domain{
		reducer.DomainIAMEscalationMaterialization,
		reducer.DomainIAMCanPerformMaterialization,
	} {
		if !queryHasBoundedReadinessRequirement(query, string(domain), "cloud_resource_uid", "canonical_nodes_committed") {
			t.Fatalf("blockage query missing IAM permission readiness requirement for %q:\n%s", domain, query)
		}
	}
	if !strings.Contains(query, "readiness_req.keyspace || ':' || readiness_req.phase || ':'") {
		t.Fatalf("blockage query missing bounded readiness conflict key expression:\n%s", query)
	}
}

func TestReducerQueueBlockagesExposeDistinctDomainBlockedCount(t *testing.T) {
	t.Parallel()

	queryer := &fakeQueryer{responses: []fakeRows{{rows: nil}}}
	if _, err := listReducerConflictBlockages(
		context.Background(),
		queryer,
		time.Date(2026, time.June, 6, 10, 35, 0, 0, time.UTC),
	); err != nil {
		t.Fatalf("listReducerConflictBlockages() error = %v", err)
	}
	if len(queryer.queries) != 1 {
		t.Fatalf("queries = %d, want 1", len(queryer.queries))
	}

	query := queryer.queries[0]
	for _, want := range []string{
		"work_item_id",
		"COUNT(DISTINCT work_item_id) AS domain_blocked_count",
		"JOIN domain_blocked USING (domain)",
	} {
		if !strings.Contains(query, want) {
			t.Fatalf("blockage query missing distinct domain blocked count %q:\n%s", want, query)
		}
	}
}

// queryHasBoundedReadinessRequirement reports whether the claim query enrolls
// domain in the materialized readiness gate. Since #11941 the gate collapses
// per-keyspace requirements into domain_readiness_gates, and since #12918 the
// claim composes only reducer_claim_readiness_domains, so enrollment is the
// domain row in that CTE; keyspace and phase stay in the signature for the
// per-domain callers that still name the requirement they mean.
func queryHasBoundedReadinessRequirement(query, domain, keyspace, phase string) bool {
	claimShape := strings.Contains(query, "reducer_claim_readiness_domains(") &&
		strings.Contains(query, "('"+domain+"', '"+keyspace+"',")
	blockageShape := strings.Contains(query, "reducer_claim_readiness_requirements(") &&
		strings.Contains(query, "('"+domain+"', '"+keyspace+"', '"+phase+"'")
	return claimShape || blockageShape
}
