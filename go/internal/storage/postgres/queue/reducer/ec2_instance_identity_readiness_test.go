// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer_test

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"

	"github.com/eshu-hq/eshu/go/internal/reducer"
)

// ec2InstanceIdentityReadinessQueueDB proves the durable reducer queue gate
// keeps EC2 instance identity (#5448 ami_id) node-property updates waiting
// until the EC2 instance CloudResource nodes for the same scope generation
// have committed. Before this enrollment,
// ec2_instance_identity_materialization was absent from
// reducerClaimReadinessRequirementsSQL's VALUES list, so the claim gate's
// NOT EXISTS predicate was vacuously satisfied for this domain — it could
// claim work immediately, before the EC2 instance node phase committed, with
// only the in-handler ReadinessLookup (a defense-in-depth check, not the
// load-bearing fence) standing between a claim and a premature write attempt.
type ec2InstanceIdentityReadinessQueueDB struct {
	now          time.Time
	phaseReady   bool
	status       string
	attemptCount int
}

func (database *ec2InstanceIdentityReadinessQueueDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return fakeResult{}, nil
}

func (database *ec2InstanceIdentityReadinessQueueDB) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	if !strings.Contains(query, "FROM fact_work_items") || !strings.Contains(query, "FROM claimed") {
		return nil, fmt.Errorf("unexpected query: %s", query)
	}
	if !strings.Contains(query, "ec2_instance_identity_materialization") {
		return nil, fmt.Errorf("claim query missing ec2 instance identity readiness gate:\n%s", query)
	}
	hasReadinessGate := queryHasBoundedReadinessRequirement(
		query,
		string(reducer.DomainEC2InstanceIdentityMaterialization),
		"cloud_resource_uid",
		"canonical_nodes_committed",
	) && queryHasPayloadReadinessLookup(query, "w", "readiness_req", "readiness_phase")
	if hasReadinessGate && !database.phaseReady {
		return &queueFakeRows{}, nil
	}

	status := strings.TrimSpace(database.status)
	if status == "" {
		status = "pending"
	}
	if status != "pending" && status != "retrying" {
		return &queueFakeRows{}, nil
	}

	return &queueFakeRows{rows: [][]any{{
		"reducer-ec2-instance-identity-1",
		"aws:123456789012:us-east-1:ec2",
		"gen-aws-1",
		string(reducer.DomainEC2InstanceIdentityMaterialization),
		database.attemptCount + 1,
		int64(0),
		database.now.Add(-time.Minute),
		database.now.Add(-time.Minute),
		database.now.Add(-time.Minute),
		[]byte(`{"entity_key":"ec2_instance_node_materialization:aws:123456789012:us-east-1:ec2","reason":"aws resource facts observed for ec2 instance identity projection","fact_id":"fact-aws-resource-1","source_system":"aws"}`),
	}}}, nil
}

func TestReducerQueueBatchClaimQueryGatesEC2InstanceIdentityOnInstanceNodeReadiness(t *testing.T) {
	t.Parallel()

	if !queryHasBoundedReadinessRequirement(
		reducerqueue.ClaimReducerWorkBatchQuery,
		string(reducer.DomainEC2InstanceIdentityMaterialization),
		"cloud_resource_uid",
		"canonical_nodes_committed",
	) {
		t.Fatalf("batch claim query missing EC2 instance identity readiness requirement:\n%s", reducerqueue.ClaimReducerWorkBatchQuery)
	}
	// #10565 step 1: the readiness gate lives inline in base over the
	// active scan (work alias "w") as readiness_ok.
	if !queryHasRankOnceRepresentativeReadinessGate(reducerqueue.ClaimReducerWorkBatchQuery, "w", "readiness_req", "readiness_phase") {
		t.Fatalf("batch claim query missing EC2 instance identity representative readiness lookup:\n%s", reducerqueue.ClaimReducerWorkBatchQuery)
	}
}

// TestReducerQueueClaimWaitsForEC2InstanceIdentityReadinessBehavior is the
// fail-before/pass-after proof: with phaseReady=false the claim query's
// bounded readiness gate (exercised via the real reducerqueue.ReducerQueue.Claim path, not
// a hand-rolled predicate) returns no claimable row, and only after the EC2
// instance node phase becomes ready does the claim succeed. RED before the
// requirements-SQL enrollment (the domain claimed on the very first attempt
// regardless of db.phaseReady, because the NOT EXISTS predicate had no
// requirement row to check against), GREEN after.
func TestReducerQueueClaimWaitsForEC2InstanceIdentityReadinessBehavior(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.July, 24, 14, 0, 0, 0, time.UTC)
	database := &ec2InstanceIdentityReadinessQueueDB{
		now:        now,
		phaseReady: false,
		status:     "pending",
	}
	queue := reducerqueue.NewReducerQueue(database, "test-owner", time.Minute)
	queue.Now = func() time.Time { return now }

	intent, claimed, err := queue.Claim(context.Background())
	if err != nil {
		t.Fatalf("Claim() error = %v", err)
	}
	if claimed {
		t.Fatalf("Claim() claimed %q before canonical readiness, want unclaimed waiting work", intent.IntentID)
	}

	database.phaseReady = true
	intent, claimed, err = queue.Claim(context.Background())
	if err != nil {
		t.Fatalf("Claim() after readiness error = %v", err)
	}
	if !claimed {
		t.Fatal("Claim() after readiness claimed = false, want true")
	}
	if got, want := intent.Domain, reducer.DomainEC2InstanceIdentityMaterialization; got != want {
		t.Fatalf("claimed domain = %q, want %q", got, want)
	}
	if got, want := intent.EntityKeys, []string{"ec2_instance_node_materialization:aws:123456789012:us-east-1:ec2"}; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("claimed entity keys = %v, want %v", got, want)
	}
}

func TestReducerConflictBlockageReportsEC2InstanceIdentityReadiness(t *testing.T) {
	t.Parallel()

	if !strings.Contains(reducerConflictBlockageQuery, "ec2_instance_identity_materialization") {
		t.Fatalf("blockage query missing ec2 instance identity readiness domain:\n%s", reducerConflictBlockageQuery)
	}
}
