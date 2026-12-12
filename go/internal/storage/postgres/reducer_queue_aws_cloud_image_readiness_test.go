// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	"github.com/eshu-hq/eshu/go/internal/reducer/awscloud"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/gpphase"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

const (
	awsCloudImageReadinessTestScope     = "aws:123456789012:us-east-1:lambda"
	awsCloudImageReadinessTestEntityKey = "aws_resource_materialization:" + awsCloudImageReadinessTestScope
)

type awsCloudImageReadinessQueueDB struct {
	now          time.Time
	phaseReady   bool
	status       string
	attemptCount int
}

func (database *awsCloudImageReadinessQueueDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return fakeResult{}, nil
}

func (database *awsCloudImageReadinessQueueDB) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	if !strings.Contains(query, "FROM fact_work_items") || !strings.Contains(query, "FROM claimed") {
		return nil, fmt.Errorf("unexpected query: %s", query)
	}
	hasReadinessGate := queryHasBoundedReadinessRequirement(
		query,
		string(reducer.DomainAWSCloudImageMaterialization),
		string(gpphase.KeyspaceCloudResourceUID),
		string(gpphase.PhaseCanonicalNodesCommitted),
	) && queryHasPayloadReadinessLookup(query, "fact_work_items", "readiness_req", "readiness_phase")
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
		"reducer-aws-cloud-image-1",
		awsCloudImageReadinessTestScope,
		"gen-aws-1",
		string(reducer.DomainAWSCloudImageMaterialization),
		database.attemptCount + 1,
		int64(0),
		database.now.Add(-time.Minute),
		database.now.Add(-time.Minute),
		database.now.Add(-time.Minute),
		[]byte(fmt.Sprintf(
			`{"entity_key":%q,"reason":"aws runtime resource facts observed","fact_id":"fact-aws-resource-1","source_system":"aws"}`,
			awsCloudImageReadinessTestEntityKey,
		)),
	}}}, nil
}

func TestReducerQueueClaimQueryGatesAWSCloudImageOnCloudResourceReadiness(t *testing.T) {
	t.Parallel()

	wantRow := "('aws_cloud_image_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'payload_entity_key', '')"
	if !strings.Contains(claimReducerWorkQuery, wantRow) {
		t.Fatalf("claim query missing AWS cloud-image readiness requirement %s:\n%s", wantRow, claimReducerWorkQuery)
	}
	if !queryHasPayloadReadinessLookup(claimReducerWorkQuery, "fact_work_items", "readiness_req", "readiness_phase") {
		t.Fatalf("claim query missing AWS cloud-image payload readiness lookup:\n%s", claimReducerWorkQuery)
	}
}

func TestReducerQueueBatchClaimQueryGatesAWSCloudImageOnCloudResourceReadiness(t *testing.T) {
	t.Parallel()

	wantRow := "('aws_cloud_image_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'payload_entity_key', '')"
	if !strings.Contains(claimReducerWorkBatchQuery, wantRow) {
		t.Fatalf("batch claim query missing AWS cloud-image readiness requirement %s:\n%s", wantRow, claimReducerWorkBatchQuery)
	}
	if !queryHasRankOnceRepresentativeReadinessGate(claimReducerWorkBatchQuery, "w", "readiness_req", "readiness_phase") {
		t.Fatalf("batch claim query missing AWS cloud-image representative readiness lookup:\n%s", claimReducerWorkBatchQuery)
	}
}

func TestReducerConflictBlockageReportsAWSCloudImageReadiness(t *testing.T) {
	t.Parallel()

	if !strings.Contains(reducerConflictBlockageQuery, "aws_cloud_image_materialization") {
		t.Fatalf("blockage query missing aws_cloud_image_materialization readiness domain:\n%s", reducerConflictBlockageQuery)
	}
}

// TestReducerQueueClaimWaitsForAWSCloudImageReadinessBehavior is the hermetic
// RED->GREEN regression for #11903: aws_cloud_image_materialization must stay
// unclaimed until its cloud_resource_uid/canonical_nodes_committed phase row is
// ready for payload->>'entity_key'.
func TestReducerQueueClaimWaitsForAWSCloudImageReadinessBehavior(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC)
	database := &awsCloudImageReadinessQueueDB{
		now:        now,
		phaseReady: false,
		status:     "pending",
	}
	queue := ReducerQueue{
		database:      database,
		LeaseOwner:    "test-owner",
		LeaseDuration: time.Minute,
		Now:           func() time.Time { return now },
	}

	intent, claimed, err := queue.Claim(context.Background())
	if err != nil {
		t.Fatalf("Claim() error = %v", err)
	}
	if claimed {
		t.Fatalf("Claim() claimed %q before cloud_resource_uid readiness, want unclaimed waiting work", intent.IntentID)
	}

	database.phaseReady = true
	intent, claimed, err = queue.Claim(context.Background())
	if err != nil {
		t.Fatalf("Claim() after readiness error = %v", err)
	}
	if !claimed {
		t.Fatal("Claim() after readiness claimed = false, want true")
	}
	if got, want := intent.Domain, reducer.DomainAWSCloudImageMaterialization; got != want {
		t.Fatalf("claimed domain = %q, want %q", got, want)
	}
	if got, want := intent.EntityKeys, []string{awsCloudImageReadinessTestEntityKey}; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("claimed entity keys = %v, want %v", got, want)
	}
}

type awsCloudImageNodesNotReadyTestError struct{}

func (awsCloudImageNodesNotReadyTestError) Error() string {
	return "canonical cloud resource nodes not committed"
}

func (awsCloudImageNodesNotReadyTestError) Retryable() bool { return true }

func (awsCloudImageNodesNotReadyTestError) FailureClass() string {
	return awscloud.AWSCloudImageNodesNotReadyFailureClass
}

// TestReducerQueueFailDefersAWSCloudImageReadinessPastAttemptBudget confirms
// aws_cloud_image_nodes_not_ready remains non-counting as defense in depth even
// after the claim-time gate is enrolled (#11903).
func TestReducerQueueFailDefersAWSCloudImageReadinessPastAttemptBudget(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 1, 12, 5, 0, 0, time.UTC)
	database := &fakeBeginnerExecQueryer{}
	queue := ReducerQueue{
		database:      database,
		LeaseOwner:    "reducer-1",
		LeaseDuration: time.Minute,
		RetryDelay:    2 * time.Minute,
		MaxAttempts:   3,
		Now:           func() time.Time { return now },
	}

	intent := reducercontract.Intent{
		IntentID:     "intent-aws-cloud-image-1",
		ScopeID:      awsCloudImageReadinessTestScope,
		GenerationID: "gen-aws-1",
		AttemptCount: 42,
	}
	if err := queue.Fail(context.Background(), intent, awsCloudImageNodesNotReadyTestError{}); err != nil {
		t.Fatalf("Fail() error = %v, want nil", err)
	}

	if got, want := len(database.queries), 2; got != want {
		t.Fatalf("query count = %d, want %d", got, want)
	}
	if got := database.queries[0].query; !strings.Contains(got, "status = 'retrying'") {
		t.Fatalf("expected non-counting retry UPDATE, got:\n%s", got)
	}
	if got, want := database.queries[0].args[1], awscloud.AWSCloudImageNodesNotReadyFailureClass; got != want {
		t.Fatalf("failure_class arg = %v, want %v", got, want)
	}
	for name, query := range map[string]string{
		"single": claimReducerWorkQuery,
		"batch":  claimReducerWorkBatchQuery,
	} {
		wantPred := "work.failure_class = '" + awscloud.AWSCloudImageNodesNotReadyFailureClass + "'"
		if !strings.Contains(query, wantPred) {
			t.Fatalf("%s claim query missing non-counting predicate %q", name, wantPred)
		}
	}
}
