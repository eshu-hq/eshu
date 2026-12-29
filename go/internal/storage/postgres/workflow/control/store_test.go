// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package control

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

func TestWorkflowControlStoreCreateRunExecutesInsert(t *testing.T) {
	t.Parallel()

	db := &fake.ExecQueryer{}
	store := NewWorkflowControlStore(db)
	now := time.Date(2026, time.April, 20, 14, 0, 0, 0, time.UTC)
	run := workflow.Run{
		RunID:       "run-1",
		TriggerKind: workflow.TriggerKindBootstrap,
		Status:      workflow.RunStatusCollectionPending,
		CreatedAt:   now,
		UpdatedAt:   now,
	}

	if err := store.CreateRun(context.Background(), run); err != nil {
		t.Fatalf("CreateRun() error = %v, want nil", err)
	}
	if got, want := len(db.Execs), 1; got != want {
		t.Fatalf("exec count = %d, want %d", got, want)
	}
	if !strings.Contains(db.Execs[0].Query, "INSERT INTO workflow_runs") {
		t.Fatalf("query missing workflow_runs insert: %s", db.Execs[0].Query)
	}
	if strings.Contains(db.Execs[0].Query, "status = EXCLUDED.status") {
		t.Fatalf("query regresses existing workflow status on conflict: %s", db.Execs[0].Query)
	}
}

func TestWorkflowControlStoreEnqueueWorkItemsExecutesBatchInsert(t *testing.T) {
	t.Parallel()

	db := &fake.ExecQueryer{}
	store := NewWorkflowControlStore(db)
	now := time.Date(2026, time.April, 20, 14, 0, 0, 0, time.UTC)
	items := []workflow.WorkItem{
		{
			WorkItemID:          "item-1",
			RunID:               "run-1",
			CollectorKind:       scope.CollectorGit,
			CollectorInstanceID: "collector-git-default",
			SourceSystem:        "git",
			ScopeID:             "scope-1",
			AcceptanceUnitID:    "repository:scope-1",
			SourceRunID:         "source-run-1",
			GenerationID:        "generation-1",
			Status:              workflow.WorkItemStatusPending,
			CreatedAt:           now,
			UpdatedAt:           now,
		},
		{
			WorkItemID:          "item-2",
			RunID:               "run-1",
			CollectorKind:       scope.CollectorGit,
			CollectorInstanceID: "collector-git-default",
			SourceSystem:        "git",
			ScopeID:             "scope-2",
			AcceptanceUnitID:    "repository:scope-2",
			SourceRunID:         "source-run-2",
			GenerationID:        "generation-2",
			Status:              workflow.WorkItemStatusPending,
			CreatedAt:           now,
			UpdatedAt:           now,
		},
	}

	if err := store.EnqueueWorkItems(context.Background(), items); err != nil {
		t.Fatalf("EnqueueWorkItems() error = %v, want nil", err)
	}
	if got, want := len(db.Execs), 1; got != want {
		t.Fatalf("exec count = %d, want %d", got, want)
	}
	if !strings.Contains(db.Execs[0].Query, "INSERT INTO workflow_work_items") {
		t.Fatalf("query missing workflow_work_items insert: %s", db.Execs[0].Query)
	}
	if !strings.Contains(db.Execs[0].Query, "ON CONFLICT DO NOTHING") {
		t.Fatalf("query must ignore all workflow work item uniqueness conflicts: %s", db.Execs[0].Query)
	}
	for _, want := range []string{"source_system", "acceptance_unit_id", "source_run_id"} {
		if !strings.Contains(db.Execs[0].Query, want) {
			t.Fatalf("query missing workflow identity column %q: %s", want, db.Execs[0].Query)
		}
	}
}

func TestWorkflowControlStoreGuardedRunSkipsOpenScheduledTarget(t *testing.T) {
	t.Parallel()

	db := &fakeBeginnerExecQueryer{
		ExecQueryer: fake.ExecQueryer{
			QueryResponses: []fake.Rows{
				{Data: [][]any{{false}}},
				{Data: nil},
			},
		},
	}
	store := NewWorkflowControlStore(db)
	now := time.Date(2026, time.May, 21, 12, 0, 0, 0, time.UTC)
	run := workflow.Run{
		RunID:              "aws:collector-aws:schedule:continuous-20260521T120000Z",
		TriggerKind:        workflow.TriggerKindSchedule,
		Status:             workflow.RunStatusCollectionPending,
		RequestedScopeSet:  "[]",
		RequestedCollector: string(scope.CollectorAWS),
		CreatedAt:          now,
		UpdatedAt:          now,
	}
	item := workflow.WorkItem{
		WorkItemID:          "aws:collector-aws:gen-2",
		RunID:               run.RunID,
		CollectorKind:       scope.CollectorAWS,
		CollectorInstanceID: "collector-aws",
		SourceSystem:        string(scope.CollectorAWS),
		ScopeID:             "aws:123456789012:us-east-1:lambda",
		AcceptanceUnitID:    `{"account_id":"123456789012","region":"us-east-1","service_kind":"lambda"}`,
		SourceRunID:         "gen-2",
		GenerationID:        "gen-2",
		Status:              workflow.WorkItemStatusPending,
		CreatedAt:           now,
		UpdatedAt:           now,
	}

	admission, err := store.CreateRunWithWorkItemsIfNoOpenTargets(context.Background(), run, []workflow.WorkItem{item})
	if err != nil {
		t.Fatalf("CreateRunWithWorkItemsIfNoOpenTargets() error = %v, want nil", err)
	}
	if got, want := admission.InsertedWorkItems, 0; got != want {
		t.Fatalf("inserted = %d, want %d", got, want)
	}
	for _, exec := range db.Execs {
		if strings.Contains(exec.Query, "INSERT INTO workflow_runs") || strings.Contains(exec.Query, "INSERT INTO workflow_work_items") {
			t.Fatalf("guarded schedule inserted while target was open: %s", exec.Query)
		}
	}
	if !db.committed {
		t.Fatal("guarded schedule did not commit skipped transaction")
	}
}

func TestWorkflowControlStoreGuardedRunCreatesEligibleScheduledTarget(t *testing.T) {
	t.Parallel()

	db := &fakeBeginnerExecQueryer{
		ExecQueryer: fake.ExecQueryer{
			QueryResponses: []fake.Rows{
				{Data: [][]any{{false}}},
				{Data: [][]any{{0}}},
				// The batch insert returns the accepted scope.
				{Data: [][]any{{"aws:123456789012:us-east-1:lambda"}}},
			},
		},
	}
	store := NewWorkflowControlStore(db)
	now := time.Date(2026, time.May, 21, 12, 0, 0, 0, time.UTC)
	run := workflow.Run{
		RunID:              "aws:collector-aws:schedule:continuous-20260521T120000Z",
		TriggerKind:        workflow.TriggerKindSchedule,
		Status:             workflow.RunStatusCollectionPending,
		RequestedScopeSet:  "[]",
		RequestedCollector: string(scope.CollectorAWS),
		CreatedAt:          now,
		UpdatedAt:          now,
	}
	item := workflow.WorkItem{
		WorkItemID:          "aws:collector-aws:gen-2",
		RunID:               run.RunID,
		CollectorKind:       scope.CollectorAWS,
		CollectorInstanceID: "collector-aws",
		SourceSystem:        string(scope.CollectorAWS),
		ScopeID:             "aws:123456789012:us-east-1:lambda",
		AcceptanceUnitID:    `{"account_id":"123456789012","region":"us-east-1","service_kind":"lambda"}`,
		SourceRunID:         "gen-2",
		GenerationID:        "gen-2",
		Status:              workflow.WorkItemStatusPending,
		CreatedAt:           now,
		UpdatedAt:           now,
	}

	admission, err := store.CreateRunWithWorkItemsIfNoOpenTargets(context.Background(), run, []workflow.WorkItem{item})
	if err != nil {
		t.Fatalf("CreateRunWithWorkItemsIfNoOpenTargets() error = %v, want nil", err)
	}
	if got, want := admission.InsertedWorkItems, 1; got != want {
		t.Fatalf("inserted = %d, want %d", got, want)
	}
	if len(admission.InsertedScopeIDs) != 1 || admission.InsertedScopeIDs[0] != item.ScopeID {
		t.Fatalf("InsertedScopeIDs = %v, want [%q] (#10149)", admission.InsertedScopeIDs, item.ScopeID)
	}
	var insertedRun bool
	var insertedItem bool
	for _, exec := range db.Execs {
		insertedRun = insertedRun || strings.Contains(exec.Query, "INSERT INTO workflow_runs")
	}
	// The work-item batch insert is a query (INSERT ... RETURNING
	// scope_id), not an exec (#10149).
	for _, query := range db.Queries {
		insertedItem = insertedItem || strings.Contains(query.Query, "INSERT INTO workflow_work_items")
	}
	if !insertedRun {
		t.Fatal("guarded schedule did not insert workflow run")
	}
	if !insertedItem {
		t.Fatal("guarded schedule did not insert workflow work item")
	}
	if !db.committed {
		t.Fatal("guarded schedule did not commit transaction")
	}
}

func TestWorkflowControlStoreGuardedRunRetriesDeadlockTransaction(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.May, 21, 12, 0, 0, 0, time.UTC)
	run := workflow.Run{
		RunID:              "aws:collector-aws:schedule:continuous-20260521T120000Z",
		TriggerKind:        workflow.TriggerKindSchedule,
		Status:             workflow.RunStatusCollectionPending,
		RequestedScopeSet:  "[]",
		RequestedCollector: string(scope.CollectorAWS),
		CreatedAt:          now,
		UpdatedAt:          now,
	}
	item := awsScheduledWorkItem(run.RunID, "lambda", now)
	firstTx := &fake.Tx{ExecQueryer: fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			{Data: [][]any{{false}}},
			{Data: [][]any{{0}}},
		},
		ExecErrors: []error{nil, &pgconn.PgError{Code: "40P01", Message: "deadlock detected"}},
	}}
	secondTx := &fake.Tx{ExecQueryer: fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			{Data: [][]any{{false}}},
			{Data: [][]any{{0}}},
			// The retried batch insert returns the accepted scope.
			{Data: [][]any{{"aws:123456789012:us-east-1:lambda"}}},
		},
	}}
	db := &fakeTransactionalDB{Beginner: fake.Beginner{Txs: []*fake.Tx{firstTx, secondTx}}}
	store := NewWorkflowControlStore(db)

	admission, err := store.CreateRunWithWorkItemsIfNoOpenTargets(context.Background(), run, []workflow.WorkItem{item})
	if err != nil {
		t.Fatalf("CreateRunWithWorkItemsIfNoOpenTargets() error = %v, want retry success", err)
	}
	if got, want := admission.InsertedWorkItems, 1; got != want {
		t.Fatalf("inserted = %d, want %d", got, want)
	}
	if got, want := db.BeginCalls, 2; got != want {
		t.Fatalf("begin calls = %d, want %d", got, want)
	}
	if !firstTx.RolledBack {
		t.Fatal("first transaction rolledBack = false, want true after deadlock")
	}
	if !secondTx.Committed {
		t.Fatal("second transaction committed = false, want true")
	}
}

func TestWorkflowControlStoreGuardedRunRetryLimitUsesExactAttemptCount(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.May, 21, 12, 0, 0, 0, time.UTC)
	run := workflow.Run{
		RunID:              "aws:collector-aws:schedule:continuous-20260521T120000Z",
		TriggerKind:        workflow.TriggerKindSchedule,
		Status:             workflow.RunStatusCollectionPending,
		RequestedScopeSet:  "[]",
		RequestedCollector: string(scope.CollectorAWS),
		CreatedAt:          now,
		UpdatedAt:          now,
	}
	item := awsScheduledWorkItem(run.RunID, "lambda", now)
	txs := make([]*fake.Tx, 0, workflowGuardedRunCreateMaxAttempts)
	for range workflowGuardedRunCreateMaxAttempts {
		txs = append(txs, &fake.Tx{ExecQueryer: fake.ExecQueryer{
			QueryResponses: []fake.Rows{
				{Data: [][]any{{false}}},
				{Data: [][]any{{0}}},
			},
			ExecErrors: []error{nil, &pgconn.PgError{Code: "40P01", Message: "deadlock detected"}},
		}})
	}
	db := &fakeTransactionalDB{Beginner: fake.Beginner{Txs: txs}}
	store := NewWorkflowControlStore(db)

	admission, err := store.CreateRunWithWorkItemsIfNoOpenTargets(context.Background(), run, []workflow.WorkItem{item})
	if err == nil {
		t.Fatal("CreateRunWithWorkItemsIfNoOpenTargets() error = nil, want final deadlock")
	}
	if got, want := admission.InsertedWorkItems, 0; got != want {
		t.Fatalf("inserted = %d, want %d", got, want)
	}
	if got, want := db.BeginCalls, workflowGuardedRunCreateMaxAttempts; got != want {
		t.Fatalf("begin calls = %d, want exact max attempts %d", got, want)
	}
}

func TestWorkflowControlStoreGuardedRunComputesEligibleTargetsInOneQuery(t *testing.T) {
	t.Parallel()

	db := &fakeBeginnerExecQueryer{
		ExecQueryer: fake.ExecQueryer{
			QueryResponses: []fake.Rows{
				{Data: [][]any{{false}}},
				{Data: [][]any{{0}, {1}}},
				// The batch insert returns both accepted scopes (#10149).
				{Data: [][]any{{"aws:123456789012:us-east-1:lambda"}, {"aws:123456789012:us-east-1:s3"}}},
				// The post-commit statistics gate (#9871) reads pg_stat; the
				// table already carries statistics here, so no ANALYZE runs.
				{Data: [][]any{{true, false}}},
			},
			// Exec order: planning lock, run insert. The work-item batch
			// insert is a query (INSERT ... RETURNING scope_id) served
			// above; it accepts both rows, so the guard reports 2 (#4586:
			// the count is rows the database accepted, not targets
			// planned).
			ExecResults: []sql.Result{
				fake.Result{},
				fake.Result{},
			},
		},
	}
	store := NewWorkflowControlStore(db)
	now := time.Date(2026, time.May, 21, 12, 0, 0, 0, time.UTC)
	run := workflow.Run{
		RunID:              "aws:collector-aws:schedule:continuous-20260521T120000Z",
		TriggerKind:        workflow.TriggerKindSchedule,
		Status:             workflow.RunStatusCollectionPending,
		RequestedScopeSet:  "[]",
		RequestedCollector: string(scope.CollectorAWS),
		CreatedAt:          now,
		UpdatedAt:          now,
	}
	items := []workflow.WorkItem{
		awsScheduledWorkItem(run.RunID, "lambda", now),
		awsScheduledWorkItem(run.RunID, "s3", now),
	}

	admission, err := store.CreateRunWithWorkItemsIfNoOpenTargets(context.Background(), run, items)
	if err != nil {
		t.Fatalf("CreateRunWithWorkItemsIfNoOpenTargets() error = %v, want nil", err)
	}
	if got, want := admission.InsertedWorkItems, 2; got != want {
		t.Fatalf("inserted = %d, want %d", got, want)
	}
	if len(admission.InsertedScopeIDs) != 2 || admission.InsertedScopeIDs[0] != items[0].ScopeID || admission.InsertedScopeIDs[1] != items[1].ScopeID {
		t.Fatalf("InsertedScopeIDs = %v, want the two accepted scopes in order (#10149)", admission.InsertedScopeIDs)
	}

	var eligibilityQueries int
	for _, query := range db.Queries {
		if strings.Contains(query.Query, "planned_targets") {
			eligibilityQueries++
			if strings.Count(query.Query, "NOT EXISTS") != 2 {
				t.Fatalf("eligibility query must check open target and same-run target in one set:\n%s", query.Query)
			}
			if strings.Count(query.Query, "VALUES") != 1 {
				t.Fatalf("eligibility query must use one VALUES relation, got:\n%s", query.Query)
			}
		}
	}
	if got, want := eligibilityQueries, 1; got != want {
		t.Fatalf("eligibility query count = %d, want %d; queries = %#v", got, want, db.Queries)
	}
	if got, want := len(db.Queries), 4; got != want {
		t.Fatalf("query count = %d, want terminal-run + set eligibility + batch insert RETURNING + post-commit statistics gate", got)
	}
	// The statistics gate (#9871) runs after the commit, never inside the
	// advisory-locked transaction: it is a catalog read, not a third
	// eligibility read, and an ANALYZE failure there must not abort the
	// admission.
	if gate := db.Queries[3].Query; !strings.Contains(gate, "pg_stat_all_tables") {
		t.Fatalf("fourth query = %q, want the post-commit statistics gate on pg_stat_all_tables", gate)
	}
}

func TestWorkflowControlStoreGuardedRunLocksCollectorInstanceOnceForTargetBatch(t *testing.T) {
	t.Parallel()

	db := &fakeBeginnerExecQueryer{
		ExecQueryer: fake.ExecQueryer{
			QueryResponses: []fake.Rows{
				{Data: [][]any{{false}}},
				{Data: [][]any{{0}, {1}}},
				// The batch insert returns both accepted scopes (#10149).
				{Data: [][]any{{"aws:123456789012:us-east-1:lambda"}, {"aws:123456789012:us-east-1:s3"}}},
				// The post-commit statistics gate (#9871) sees a warm table
				// and stays silent, so the lock count below is unaffected.
				{Data: [][]any{{true, false}}},
			},
		},
	}
	store := NewWorkflowControlStore(db)
	now := time.Date(2026, time.May, 21, 12, 0, 0, 0, time.UTC)
	run := workflow.Run{
		RunID:              "aws:collector-aws:schedule:continuous-20260521T120000Z",
		TriggerKind:        workflow.TriggerKindSchedule,
		Status:             workflow.RunStatusCollectionPending,
		RequestedScopeSet:  "[]",
		RequestedCollector: string(scope.CollectorAWS),
		CreatedAt:          now,
		UpdatedAt:          now,
	}
	items := []workflow.WorkItem{
		awsScheduledWorkItem(run.RunID, "lambda", now),
		awsScheduledWorkItem(run.RunID, "s3", now),
	}

	if _, err := store.CreateRunWithWorkItemsIfNoOpenTargets(context.Background(), run, items); err != nil {
		t.Fatalf("CreateRunWithWorkItemsIfNoOpenTargets() error = %v, want nil", err)
	}

	var lockExecs int
	for _, exec := range db.Execs {
		if strings.Contains(exec.Query, "pg_advisory_xact_lock") {
			lockExecs++
		}
	}
	if got, want := lockExecs, 1; got != want {
		t.Fatalf("advisory lock exec count = %d, want one collector-instance planning lock", got)
	}
}

func TestWorkflowControlStoreGuardedRunSkipsSameRunTargetReplay(t *testing.T) {
	t.Parallel()

	db := &fakeBeginnerExecQueryer{
		ExecQueryer: fake.ExecQueryer{
			QueryResponses: []fake.Rows{
				{Data: [][]any{{false}}},
				{Data: nil},
			},
		},
	}
	store := NewWorkflowControlStore(db)
	now := time.Date(2026, time.May, 21, 12, 0, 0, 0, time.UTC)
	run := workflow.Run{
		RunID:              "terraform_state:remote-e2e-terraform-state:schedule:continuous-20260521T120000Z",
		TriggerKind:        workflow.TriggerKindSchedule,
		Status:             workflow.RunStatusCollectionPending,
		RequestedScopeSet:  "[]",
		RequestedCollector: string(scope.CollectorTerraformState),
		CreatedAt:          now,
		UpdatedAt:          now,
	}
	item := workflow.WorkItem{
		WorkItemID:          "terraform-state:remote-e2e-terraform-state:gen-2",
		RunID:               run.RunID,
		CollectorKind:       scope.CollectorTerraformState,
		CollectorInstanceID: "remote-e2e-terraform-state",
		SourceSystem:        string(scope.CollectorTerraformState),
		ScopeID:             "terraform_state:s3:bucket/key.tfstate",
		AcceptanceUnitID:    `{"backend":"s3","bucket":"bucket","key":"key.tfstate"}`,
		SourceRunID:         "gen-2",
		GenerationID:        "gen-2",
		Status:              workflow.WorkItemStatusPending,
		CreatedAt:           now,
		UpdatedAt:           now,
	}

	admission, err := store.CreateRunWithWorkItemsIfNoOpenTargets(context.Background(), run, []workflow.WorkItem{item})
	if err != nil {
		t.Fatalf("CreateRunWithWorkItemsIfNoOpenTargets() error = %v, want nil", err)
	}
	if got, want := admission.InsertedWorkItems, 0; got != want {
		t.Fatalf("inserted = %d, want %d", got, want)
	}
	for _, exec := range db.Execs {
		if strings.Contains(exec.Query, "INSERT INTO workflow_runs") || strings.Contains(exec.Query, "INSERT INTO workflow_work_items") {
			t.Fatalf("guarded schedule inserted duplicate target for same run: %s", exec.Query)
		}
	}
	if !db.committed {
		t.Fatal("guarded schedule did not commit skipped transaction")
	}
}
