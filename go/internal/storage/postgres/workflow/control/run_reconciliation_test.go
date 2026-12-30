// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package control

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	gpphase "github.com/eshu-hq/eshu/go/internal/reducer/intents/readiness"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
	"github.com/eshu-hq/eshu/go/internal/workflow"
	"github.com/jackc/pgx/v5/pgconn"
)

// TestWorkflowReducerDeadLetterPhaseBridgeMatchesCollectorContractDeadLetterDomains
// guards the #4459 lockstep requirement between
// workflowReducerDeadLetterPhaseBridgeSQL (this package) and every
// PhaseRequirement.DeadLetterDomain registered in
// go/internal/workflow/collector_contract.go: every bridged domain named by a
// collector contract MUST appear in the SQL bridge as the EXACT
// (domain, keyspace, phase) tuple the contract requires — not merely the
// domain name. A keyspace or phase typo/drift on either side must fail this
// test: if the bridge names the right domain but the wrong keyspace or
// phase, listWorkflowCollectorTerminalDeadLetterCountsQuery would silently
// stop attributing that domain's terminal dead-letters to the required
// phase, re-opening the exact #4459 wedge this bridge exists to close, with
// no test failure to catch it (Copilot review finding on PR #4518). This
// test enumerates the collector kinds with a registered
// PhaseRequirement.DeadLetterDomain today (CollectorGit); add a kind here
// when a new bridged domain is registered.
func TestWorkflowReducerDeadLetterPhaseBridgeMatchesCollectorContractDeadLetterDomains(t *testing.T) {
	t.Parallel()

	type bridgedRequirement struct {
		domain   string
		keyspace string
		phase    string
	}

	var bridged []bridgedRequirement
	for _, kind := range []scope.CollectorKind{scope.CollectorGit} {
		for _, requirement := range workflow.RequiredPhasesForCollector(kind) {
			if requirement.DeadLetterDomain == "" {
				continue
			}
			bridged = append(bridged, bridgedRequirement{
				domain:   string(requirement.DeadLetterDomain),
				keyspace: string(requirement.Keyspace),
				phase:    string(requirement.PhaseName),
			})
		}
	}
	if len(bridged) == 0 {
		t.Fatal("no bridged DeadLetterDomain found on CollectorGit; update this test's collector-kind list if the contract changed")
	}
	for _, want := range bridged {
		// Match the FULL three-value tuple, not just the leading domain: a
		// domain name that also happens to equal its own phase name (true
		// for both bridged domains today) would otherwise let a keyspace or
		// phase typo on either side substring-match a different column and
		// produce a false green (see the earlier version of this test,
		// caught in review by injecting a domain-column typo — this
		// stronger check also catches a keyspace/phase-column typo the same
		// way).
		wantTuple := "('" + want.domain + "', '" + want.keyspace + "', '" + want.phase + "')"
		if !strings.Contains(workflowReducerDeadLetterPhaseBridgeSQL, wantTuple) {
			t.Fatalf(
				"collector_contract.go requires DeadLetterDomain %q to publish (keyspace=%q, phase=%q) but workflowReducerDeadLetterPhaseBridgeSQL does not contain the exact tuple %s:\n%s",
				want.domain, want.keyspace, want.phase, wantTuple, workflowReducerDeadLetterPhaseBridgeSQL,
			)
		}
	}
}

func TestWorkflowControlStoreReconcileWorkflowRunsUpdatesRunAndCompleteness(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.April, 20, 21, 0, 0, 0, time.UTC)
	db := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			{
				Data: [][]any{{
					"run-1",
					string(workflow.TriggerKindBootstrap),
					string(workflow.RunStatusReducerConverging),
					"[]",
					sql.NullString{},
					now.Add(-time.Minute),
					now.Add(-time.Minute),
					sql.NullTime{},
				}},
			},
			{
				Data: [][]any{{
					string(scope.CollectorGit),
					1,
					0,
					0,
					1,
					0,
					0,
				}},
			},
			{
				Data: [][]any{
					{
						string(scope.CollectorGit),
						string(gpphase.KeyspaceCodeEntitiesUID),
						string(gpphase.PhaseCanonicalNodesCommitted),
						1,
					},
					{
						string(scope.CollectorGit),
						string(gpphase.KeyspaceCodeEntitiesUID),
						string(gpphase.PhaseSemanticNodesCommitted),
						1,
					},
					{
						string(scope.CollectorGit),
						string(gpphase.KeyspaceDeployableUnitUID),
						string(gpphase.PhaseDeployableUnitCorrelation),
						1,
					},
					{
						string(scope.CollectorGit),
						string(gpphase.KeyspaceServiceUID),
						string(gpphase.PhaseCanonicalNodesCommitted),
						1,
					},
					{
						string(scope.CollectorGit),
						string(gpphase.KeyspaceServiceUID),
						string(gpphase.PhaseDeploymentMapping),
						1,
					},
					{
						string(scope.CollectorGit),
						string(gpphase.KeyspaceServiceUID),
						string(gpphase.PhaseWorkloadMaterialization),
						1,
					},
				},
			},
			// No terminal reducer dead-letters for this scope generation.
			{Data: nil},
		},
	}
	store := NewWorkflowControlStore(db)

	reconciled, err := store.ReconcileWorkflowRuns(context.Background(), now)
	if err != nil {
		t.Fatalf("ReconcileWorkflowRuns() error = %v, want nil", err)
	}
	if got, want := reconciled, 1; got != want {
		t.Fatalf("reconciled = %d, want %d", got, want)
	}
	if got, want := len(db.Execs), 7; got != want {
		t.Fatalf("exec count = %d, want %d", got, want)
	}
	if !strings.Contains(db.Execs[0].Query, "UPDATE workflow_runs") {
		t.Fatalf("first exec missing workflow_runs update: %s", db.Execs[0].Query)
	}
	if !strings.Contains(db.Execs[1].Query, "INSERT INTO workflow_run_completeness") {
		t.Fatalf("second exec missing workflow_run_completeness upsert: %s", db.Execs[1].Query)
	}
	if got, want := db.Execs[1].Args[2], string(gpphase.KeyspaceCodeEntitiesUID); got != want {
		t.Fatalf("first completeness keyspace arg = %v, want %q", got, want)
	}
}

func TestWorkflowControlStoreReconcileWorkflowRunsJoinsExactPhaseStateTuple(t *testing.T) {
	t.Parallel()

	query := listWorkflowCollectorPhaseCountsQuery
	for _, want := range []string{
		"phase.scope_id = item.scope_id",
		"phase.acceptance_unit_id = item.acceptance_unit_id",
		"phase.source_run_id = item.source_run_id",
		"phase.generation_id = item.generation_id",
	} {
		if !strings.Contains(query, want) {
			t.Fatalf("phase-count query missing exact identity predicate %q:\n%s", want, query)
		}
	}
}

func TestWorkflowControlStoreReconcileWorkflowRunsCompletesAWSWithoutPhaseRows(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.May, 21, 13, 35, 0, 0, time.UTC)
	db := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			{
				Data: [][]any{{
					"aws-run",
					string(workflow.TriggerKindSchedule),
					string(workflow.RunStatusReducerConverging),
					"[]",
					sql.NullString{String: string(scope.CollectorAWS), Valid: true},
					now.Add(-time.Minute),
					now.Add(-time.Minute),
					sql.NullTime{},
				}},
			},
			{
				Data: [][]any{{
					string(scope.CollectorAWS),
					19,
					0,
					0,
					19,
					0,
					0,
				}},
			},
			{
				Data: nil,
			},
			{Data: nil},
		},
	}
	store := NewWorkflowControlStore(db)

	reconciled, err := store.ReconcileWorkflowRuns(context.Background(), now)
	if err != nil {
		t.Fatalf("ReconcileWorkflowRuns() error = %v, want nil", err)
	}
	if got, want := reconciled, 1; got != want {
		t.Fatalf("reconciled = %d, want %d", got, want)
	}
	if got, want := len(db.Execs), 1; got != want {
		t.Fatalf("exec count = %d, want only workflow_runs update", got)
	}
	if got, want := db.Execs[0].Args[1], string(workflow.RunStatusComplete); got != want {
		t.Fatalf("updated status arg = %v, want %q", got, want)
	}
	if got, want := db.Execs[0].Args[3], true; got != want {
		t.Fatalf("finished flag arg = %v, want %v", got, want)
	}
}

func TestWorkflowControlStoreReconcileWorkflowRunsReturnsZeroWhenNoRunsNeedWork(t *testing.T) {
	t.Parallel()

	db := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{{Data: nil}},
	}
	store := NewWorkflowControlStore(db)

	reconciled, err := store.ReconcileWorkflowRuns(context.Background(), time.Date(2026, time.April, 20, 21, 5, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("ReconcileWorkflowRuns() error = %v, want nil", err)
	}
	if got, want := reconciled, 0; got != want {
		t.Fatalf("reconciled = %d, want %d", got, want)
	}
}

func TestWorkflowControlStoreReconcileWorkflowRunsUsesTransactionWhenAvailable(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.April, 20, 21, 10, 0, 0, time.UTC)
	tx := &fake.Tx{
		ExecQueryer: fake.ExecQueryer{QueryResponses: []fake.Rows{
			{
				Data: [][]any{{
					string(scope.CollectorGit),
					1,
					0,
					0,
					1,
					0,
					0,
				}},
			},
			{
				Data: [][]any{
					{
						string(scope.CollectorGit),
						string(gpphase.KeyspaceCodeEntitiesUID),
						string(gpphase.PhaseCanonicalNodesCommitted),
						1,
					},
					{
						string(scope.CollectorGit),
						string(gpphase.KeyspaceCodeEntitiesUID),
						string(gpphase.PhaseSemanticNodesCommitted),
						1,
					},
					{
						string(scope.CollectorGit),
						string(gpphase.KeyspaceDeployableUnitUID),
						string(gpphase.PhaseDeployableUnitCorrelation),
						1,
					},
					{
						string(scope.CollectorGit),
						string(gpphase.KeyspaceServiceUID),
						string(gpphase.PhaseCanonicalNodesCommitted),
						1,
					},
					{
						string(scope.CollectorGit),
						string(gpphase.KeyspaceServiceUID),
						string(gpphase.PhaseDeploymentMapping),
						1,
					},
					{
						string(scope.CollectorGit),
						string(gpphase.KeyspaceServiceUID),
						string(gpphase.PhaseWorkloadMaterialization),
						1,
					},
				},
			},
			// No terminal reducer dead-letters for this scope generation.
			{Data: nil},
		}},
	}
	db := &fakeTransactionalDB{
		Beginner: fake.Beginner{Txs: []*fake.Tx{tx}},
		ExecQueryer: fake.ExecQueryer{QueryResponses: []fake.Rows{
			{
				Data: [][]any{{
					"run-transactional",
					string(workflow.TriggerKindBootstrap),
					string(workflow.RunStatusReducerConverging),
					"[]",
					sql.NullString{},
					now.Add(-time.Minute),
					now.Add(-time.Minute),
					sql.NullTime{},
				}},
			},
		}},
	}
	store := NewWorkflowControlStore(db)

	reconciled, err := store.ReconcileWorkflowRuns(context.Background(), now)
	if err != nil {
		t.Fatalf("ReconcileWorkflowRuns() error = %v, want nil", err)
	}
	if got, want := reconciled, 1; got != want {
		t.Fatalf("reconciled = %d, want %d", got, want)
	}
	if got, want := db.BeginCalls, 1; got != want {
		t.Fatalf("begin calls = %d, want %d", got, want)
	}
	if !tx.Committed {
		t.Fatal("transaction committed = false, want true")
	}
	if tx.RolledBack {
		t.Fatal("transaction rolled back after successful commit, want false")
	}
	if got, want := len(tx.Execs), 7; got != want {
		t.Fatalf("transaction exec count = %d, want %d", got, want)
	}
	if !strings.Contains(tx.Execs[0].Query, "UPDATE workflow_runs") {
		t.Fatalf("first tx exec missing workflow_runs update: %s", tx.Execs[0].Query)
	}
	if !strings.Contains(tx.Execs[1].Query, "INSERT INTO workflow_run_completeness") {
		t.Fatalf("second tx exec missing workflow_run_completeness upsert: %s", tx.Execs[1].Query)
	}
	if got, want := tx.Execs[1].Args[2], string(gpphase.KeyspaceCodeEntitiesUID); got != want {
		t.Fatalf("first transactional completeness keyspace arg = %v, want %q", got, want)
	}
}

func TestWorkflowControlStoreReconcileWorkflowRunsRetriesDeadlockTransaction(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.May, 18, 16, 30, 0, 0, time.UTC)
	firstTx := workflowRunReconciliationTx()
	firstTx.ExecErrors = []error{&pgconn.PgError{Code: "40P01", Message: "deadlock detected"}}
	secondTx := workflowRunReconciliationTx()
	db := &fakeTransactionalDB{
		Beginner: fake.Beginner{Txs: []*fake.Tx{firstTx, secondTx}},
		ExecQueryer: fake.ExecQueryer{QueryResponses: []fake.Rows{
			{
				Data: [][]any{{
					"run-deadlock",
					string(workflow.TriggerKindSchedule),
					string(workflow.RunStatusReducerConverging),
					"[]",
					sql.NullString{},
					now.Add(-time.Minute),
					now.Add(-time.Minute),
					sql.NullTime{},
				}},
			},
		}},
	}
	store := NewWorkflowControlStore(db)

	reconciled, err := store.ReconcileWorkflowRuns(context.Background(), now)
	if err != nil {
		t.Fatalf("ReconcileWorkflowRuns() error = %v, want retry success", err)
	}
	if got, want := reconciled, 1; got != want {
		t.Fatalf("reconciled = %d, want %d", got, want)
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

func workflowRunReconciliationTx() *fake.Tx {
	return &fake.Tx{
		ExecQueryer: fake.ExecQueryer{QueryResponses: []fake.Rows{
			{
				Data: [][]any{{
					string(scope.CollectorGit),
					1,
					0,
					0,
					1,
					0,
					0,
				}},
			},
			{
				Data: [][]any{
					{
						string(scope.CollectorGit),
						string(gpphase.KeyspaceCodeEntitiesUID),
						string(gpphase.PhaseCanonicalNodesCommitted),
						1,
					},
					{
						string(scope.CollectorGit),
						string(gpphase.KeyspaceCodeEntitiesUID),
						string(gpphase.PhaseSemanticNodesCommitted),
						1,
					},
					{
						string(scope.CollectorGit),
						string(gpphase.KeyspaceDeployableUnitUID),
						string(gpphase.PhaseDeployableUnitCorrelation),
						1,
					},
					{
						string(scope.CollectorGit),
						string(gpphase.KeyspaceServiceUID),
						string(gpphase.PhaseCanonicalNodesCommitted),
						1,
					},
					{
						string(scope.CollectorGit),
						string(gpphase.KeyspaceServiceUID),
						string(gpphase.PhaseDeploymentMapping),
						1,
					},
					{
						string(scope.CollectorGit),
						string(gpphase.KeyspaceServiceUID),
						string(gpphase.PhaseWorkloadMaterialization),
						1,
					},
				},
			},
			// No terminal reducer dead-letters for this scope generation.
			{Data: nil},
		}},
	}
}
