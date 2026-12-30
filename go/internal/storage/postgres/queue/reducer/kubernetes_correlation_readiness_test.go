// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	kubernetescorrelation "github.com/eshu-hq/eshu/go/internal/reducer/kubernetes/correlation"
	kubernetestopology "github.com/eshu-hq/eshu/go/internal/reducer/kubernetes/topology"
)

// kubernetesCorrelationReadinessQueueDB is a fake reducer-queue backend that
// returns one pending kubernetes_correlation_materialization intent only when the
// KubernetesWorkload canonical-nodes readiness gate is satisfied. It proves the
// durable SQL gate (not just the in-handler ReadinessLookup) holds RUNS_IMAGE edge
// work until the #388 node slice's KubernetesWorkload nodes commit on the
// kubernetes_workload_uid keyspace — a different keyspace than the AWS/COVERS
// cloud_resource_uid gate, so it requires its own clause.
type kubernetesCorrelationReadinessQueueDB struct {
	// domain is the gated reducer domain; empty means
	// kubernetes_correlation_materialization.
	domain       reducercontract.Domain
	now          time.Time
	phaseReady   bool
	status       string
	attemptCount int
	claimQueries int
}

func (database *kubernetesCorrelationReadinessQueueDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return fakeResult{}, nil
}

func (database *kubernetesCorrelationReadinessQueueDB) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	if !strings.Contains(query, "FROM fact_work_items") || !strings.Contains(query, "FROM claimed") {
		return nil, fmt.Errorf("unexpected query: %s", query)
	}
	database.claimQueries++
	domain := database.domain
	if domain == "" {
		domain = reducer.DomainKubernetesCorrelationMaterialization
	}

	// The claim gate must fence the kubernetes edge domain on the workload-uid
	// keyspace, not the cloud_resource_uid keyspace the AWS/COVERS edges use.
	if !strings.Contains(query, string(domain)) {
		return nil, fmt.Errorf("claim query missing %s readiness gate:\n%s", domain, query)
	}
	if !strings.Contains(query, "kubernetes_workload_uid") {
		return nil, fmt.Errorf("claim query missing kubernetes_workload_uid keyspace gate:\n%s", query)
	}

	hasReadinessGate := queryHasBoundedReadinessRequirement(
		query,
		string(domain),
		"kubernetes_workload_uid",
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
		"reducer-k8s-edge-1",
		"k8s:prod-us-east-1",
		"gen-k8s-1",
		string(domain),
		database.attemptCount + 1,
		int64(0),
		database.now.Add(-time.Minute),
		database.now.Add(-time.Minute),
		database.now.Add(-time.Minute),
		[]byte(`{"entity_key":"kubernetes_workload_materialization:k8s:prod-us-east-1","reason":"kubernetes live workload facts observed","fact_id":"fact-pod-1","source_system":"kubernetes"}`),
	}}}, nil
}

func kubernetesCorrelationReadinessQueue(database *kubernetesCorrelationReadinessQueueDB, now time.Time) ReducerQueue {
	return ReducerQueue{
		database:      database,
		LeaseOwner:    "test-owner",
		LeaseDuration: time.Minute,
		Now:           func() time.Time { return now },
	}
}

func TestReducerQueueClaimWaitsForKubernetesWorkloadReadinessBehavior(t *testing.T) {
	t.Parallel()
	assertKubernetesWorkloadReadinessGatesClaim(t, reducer.DomainKubernetesCorrelationMaterialization)
}

// TestReducerQueueClaimWaitsForKubernetesTopologyReadiness proves the durable
// claim gate holds kubernetes_topology_materialization work until the
// KubernetesWorkload nodes of the same generation commit (#12231): the
// topology edges anchor on those workload nodes.
func TestReducerQueueClaimWaitsForKubernetesTopologyReadiness(t *testing.T) {
	t.Parallel()
	assertKubernetesWorkloadReadinessGatesClaim(t, reducer.DomainKubernetesTopologyMaterialization)
}

func assertKubernetesWorkloadReadinessGatesClaim(t *testing.T, domain reducercontract.Domain) {
	t.Helper()

	now := time.Date(2026, time.June, 1, 11, 10, 0, 0, time.UTC)
	database := &kubernetesCorrelationReadinessQueueDB{
		domain:     domain,
		now:        now,
		phaseReady: false,
		status:     "pending",
	}
	queue := kubernetesCorrelationReadinessQueue(database, now)

	intent, claimed, err := queue.Claim(context.Background())
	if err != nil {
		t.Fatalf("Claim() error = %v", err)
	}
	if claimed {
		t.Fatalf("Claim() claimed %q before workload-node readiness, want unclaimed waiting work", intent.IntentID)
	}

	database.phaseReady = true
	intent, claimed, err = queue.Claim(context.Background())
	if err != nil {
		t.Fatalf("Claim() after readiness error = %v", err)
	}
	if !claimed {
		t.Fatal("Claim() after readiness claimed = false, want true")
	}
	if got, want := intent.Domain, domain; got != want {
		t.Fatalf("claimed domain = %q, want %q", got, want)
	}
	if got, want := intent.EntityKeys, []string{"kubernetes_workload_materialization:k8s:prod-us-east-1"}; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("claimed entity keys = %v, want %v", got, want)
	}
}

// kubernetesCorrelationNodesNotReadyTestError stands in for the handler's
// kubernetesCorrelationNodesNotReadyError: a Retryable readiness-gate miss that
// self-classifies with the kubernetes-correlation not-ready failure class. The
// queue must defer it without consuming the retry budget (issue #4142 item 3), so
// an in-handler readiness miss can never dead-letter a still-pending edge intent
// that the succeeded-only reopen path would not reopen.
type kubernetesCorrelationNodesNotReadyTestError struct{}

func (kubernetesCorrelationNodesNotReadyTestError) Error() string {
	return "canonical kubernetes workload nodes not committed"
}

func (kubernetesCorrelationNodesNotReadyTestError) Retryable() bool { return true }

func (kubernetesCorrelationNodesNotReadyTestError) FailureClass() string {
	return kubernetescorrelation.KubernetesCorrelationNodesNotReadyFailureClass
}

// TestReducerQueueFailDefersKubernetesCorrelationReadinessPastAttemptBudget proves
// the Go retry classifier treats a kubernetes-correlation readiness miss as
// non-counting: even at an attempt count far past MaxAttempts, Fail re-queues the
// row as retrying rather than dead-lettering it. Mirrors the secrets/IAM endpoint
// readiness contract.
func TestReducerQueueFailDefersKubernetesCorrelationReadinessPastAttemptBudget(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.June, 2, 11, 0, 0, 0, time.UTC)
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
		IntentID:     "intent-k8s-edge-1",
		ScopeID:      "scope-1",
		GenerationID: "gen-2",
		AttemptCount: 42,
	}

	if err := queue.Fail(context.Background(), intent, kubernetesCorrelationNodesNotReadyTestError{}); err != nil {
		t.Fatalf("Fail() error = %v, want nil", err)
	}

	// #10879 phase 1 reports the terminal match count through
	// QueryContext, so the retry statement lands in queries while the
	// wait-row park stays an exec. The park then re-checks satisfaction,
	// so the Fail issues two queries and one exec in total.
	if got, want := len(database.queries), 2; got != want {
		t.Fatalf("query count = %d, want %d", got, want)
	}
	if got := database.queries[1].query; got != WaitingSatisfiedQuery {
		t.Fatalf("second query is not the park satisfaction re-check:\n%s", got)
	}
	if got, want := len(database.execs), 1; got != want {
		t.Fatalf("exec count = %d, want %d", got, want)
	}

	query := database.queries[0].query
	for _, want := range []string{
		"UPDATE fact_work_items",
		"status = 'retrying'",
		"next_attempt_at = $5",
		"visible_at = $5",
		"failure_class = $2",
	} {
		if !strings.Contains(query, want) {
			t.Fatalf("deferred retry query missing %q:\n%s", want, query)
		}
	}
	if got, want := database.queries[0].args[1], kubernetescorrelation.KubernetesCorrelationNodesNotReadyFailureClass; got != want {
		t.Fatalf("failure class = %v, want %v", got, want)
	}
	// #10876: a parked readiness wait returns on the 10-minute backstop, not
	// on the exponential backoff: the wait row carries the waits-for and the
	// provider wake (or the audit) reopens it, so the backoff only bounds a
	// wait the map does not park.
	if got, want := database.queries[0].args[4], now.Add(WaitingBackstopDelay); got != want {
		t.Fatalf("next attempt = %v, want %v", got, want)
	}
	// The park writes exactly one wait row for the deferred intent.
	if got := database.execs[0].query; !strings.Contains(got, "INSERT INTO reducer_waiting_items") {
		t.Fatalf("exec is not the wait-row park: %s", got)
	}
}

// TestReducerQueueClaimDoesNotCountKubernetesCorrelationReadinessDefers asserts the
// single-claim attempt-count CASE leaves a kubernetes-correlation readiness defer's
// attempt count unchanged, so a row that briefly re-enters the in-handler readiness
// gate does not erode its retry budget on claim.
func TestReducerQueueClaimDoesNotCountKubernetesCorrelationReadinessDefers(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.June, 2, 12, 0, 0, 0, time.UTC)
	database := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{rows: nil},
		},
	}
	queue := ReducerQueue{
		database:      database,
		LeaseOwner:    "test-owner",
		LeaseDuration: 30 * time.Second,
		Now:           func() time.Time { return now },
	}

	if _, claimed, err := queue.Claim(context.Background()); err != nil {
		t.Fatalf("Claim() error = %v", err)
	} else if claimed {
		t.Fatal("Claim() claimed = true, want false from empty rows")
	}

	assertKubernetesCorrelationReadinessClaimDoesNotCountAttempt(t, database.queries[0].query)
}

// TestClaimBatchDoesNotCountKubernetesCorrelationReadinessDefers asserts the batch
// claim query carries the same non-counting attempt-count CASE, since both claim
// paths must agree on which readiness classes are exempt from the retry budget.
func TestClaimBatchDoesNotCountKubernetesCorrelationReadinessDefers(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.June, 2, 12, 0, 0, 0, time.UTC)
	database := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{rows: nil},
		},
	}
	queue := ReducerQueue{
		database:      database,
		LeaseOwner:    "test",
		LeaseDuration: time.Minute,
		Now:           func() time.Time { return now },
	}

	if _, err := queue.ClaimBatch(context.Background(), 5); err != nil {
		t.Fatalf("ClaimBatch() error = %v", err)
	}

	assertKubernetesCorrelationReadinessClaimDoesNotCountAttempt(t, database.queries[0].query)
}

func assertKubernetesCorrelationReadinessClaimDoesNotCountAttempt(t *testing.T, query string) {
	t.Helper()

	for _, want := range []string{
		"attempt_count = CASE",
		"work.status = 'retrying'",
		"work.failure_class = 'kubernetes_correlation_nodes_not_ready'",
		"THEN work.attempt_count",
		"ELSE work.attempt_count + 1",
	} {
		if !strings.Contains(query, want) {
			t.Fatalf("claim query missing non-counting defer attempt predicate %q:\n%s", want, query)
		}
	}
}

// kubernetesTopologyNodesNotReadyTestError stands in for the topology
// handler's readiness miss: Retryable and self-classified with the
// kubernetes-topology not-ready failure class.
type kubernetesTopologyNodesNotReadyTestError struct{}

func (kubernetesTopologyNodesNotReadyTestError) Error() string {
	return "kubernetes workload nodes not committed"
}

func (kubernetesTopologyNodesNotReadyTestError) Retryable() bool { return true }

func (kubernetesTopologyNodesNotReadyTestError) FailureClass() string {
	return kubernetestopology.NodesNotReadyFailureClass
}

// TestReducerQueueFailDefersKubernetesTopologyReadinessPastAttemptBudget proves
// a kubernetes-topology readiness miss is non-counting: far past MaxAttempts,
// Fail re-queues it as retrying and parks a wait row instead of
// dead-lettering it (#12231).
func TestReducerQueueFailDefersKubernetesTopologyReadinessPastAttemptBudget(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.June, 2, 11, 0, 0, 0, time.UTC)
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
		IntentID:     "intent-k8s-topology-1",
		ScopeID:      "scope-1",
		GenerationID: "gen-2",
		AttemptCount: 42,
	}

	if err := queue.Fail(context.Background(), intent, kubernetesTopologyNodesNotReadyTestError{}); err != nil {
		t.Fatalf("Fail() error = %v, want nil", err)
	}
	if got, want := len(database.queries), 2; got != want {
		t.Fatalf("query count = %d, want %d", got, want)
	}
	if query := database.queries[0].query; !strings.Contains(query, "status = 'retrying'") {
		t.Fatalf("deferred retry query does not re-queue as retrying:\n%s", query)
	}
	if got, want := database.queries[0].args[1], kubernetestopology.NodesNotReadyFailureClass; got != want {
		t.Fatalf("failure class = %v, want %v", got, want)
	}
	if got, want := database.queries[0].args[4], now.Add(WaitingBackstopDelay); got != want {
		t.Fatalf("next attempt = %v, want %v", got, want)
	}
	if got, want := len(database.execs), 1; got != want {
		t.Fatalf("exec count = %d, want %d", got, want)
	}
	if got := database.execs[0].query; !strings.Contains(got, "INSERT INTO reducer_waiting_items") {
		t.Fatalf("exec is not the wait-row park: %s", got)
	}
}

// TestClaimDoesNotCountKubernetesTopologyReadinessDefers asserts both claim
// paths leave a kubernetes-topology readiness defer's attempt count unchanged.
func TestClaimDoesNotCountKubernetesTopologyReadinessDefers(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.June, 2, 12, 0, 0, 0, time.UTC)
	single := &fakeExecQueryer{queryResponses: []queueFakeRows{{rows: nil}}}
	batch := &fakeExecQueryer{queryResponses: []queueFakeRows{{rows: nil}}}
	newQueue := func(database *fakeExecQueryer) ReducerQueue {
		return ReducerQueue{database: database, LeaseOwner: "test", LeaseDuration: time.Minute, Now: func() time.Time { return now }}
	}
	if _, _, err := newQueue(single).Claim(context.Background()); err != nil {
		t.Fatalf("Claim() error = %v", err)
	}
	if _, err := newQueue(batch).ClaimBatch(context.Background(), 5); err != nil {
		t.Fatalf("ClaimBatch() error = %v", err)
	}
	for _, query := range []string{single.queries[0].query, batch.queries[0].query} {
		want := "work.failure_class = '" + kubernetestopology.NodesNotReadyFailureClass + "'"
		if !strings.Contains(query, want) {
			t.Fatalf("claim query missing non-counting defer predicate %q:\n%s", want, query)
		}
	}
}
