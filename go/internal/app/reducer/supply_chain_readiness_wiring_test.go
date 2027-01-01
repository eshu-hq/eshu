// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	factstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/store"

	appgraph "github.com/eshu-hq/eshu/go/internal/app/reducer/graph"
	"github.com/eshu-hq/eshu/go/internal/app/reducer/handlers"
	"github.com/eshu-hq/eshu/go/internal/contract/clock"
	contractwrite "github.com/eshu-hq/eshu/go/internal/contract/graph/write"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	"github.com/eshu-hq/eshu/go/internal/reducer/aws/endpoint/join"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/engine"
	"github.com/eshu-hq/eshu/go/internal/reducer/engine/cross/scope"
	"github.com/eshu-hq/eshu/go/internal/reducer/facts/load"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/graphmodel"
	"github.com/eshu-hq/eshu/go/internal/reducer/workload/instance"
	runtimecfg "github.com/eshu-hq/eshu/go/internal/runtime"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/infra/search"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	factimpact "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/impact"
	intentsstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/intents"
	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"
	producerreadiness "github.com/eshu-hq/eshu/go/internal/storage/postgres/readiness/producer"
	supplyfanout "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/fanout"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

func TestBuildReducerServiceWiresAdvisoryCatalogRollupMaintainerByDefault(t *testing.T) {
	t.Parallel()

	database := &fakeReducerTransactionalDB{}
	intentStore := intentsstore.NewSharedIntentStore(database)
	service, err := buildReducerService(
		context.Background(),
		database,
		stubGraphExecutor{},
		stubCypherExecutor{},
		intentStore,
		stubCypherReader{},
		stubCypherReader{},
		obligationConsumerDisabledGetenv(func(string) string { return "" }),
		nil,
		nil,
		nil,
		nil,
	)
	if err != nil {
		t.Fatalf("buildReducerService() error = %v", err)
	}
	m := service.AdvisoryCatalogRollupMaintainer
	if m == nil {
		t.Fatal("AdvisoryCatalogRollupMaintainer = nil, want enabled by default")
	}
	if m.Store == nil {
		t.Fatal("AdvisoryCatalogRollupMaintainer.Store = nil")
	}
	if m.LeaseManager != intentStore {
		t.Fatal("AdvisoryCatalogRollupMaintainer.LeaseManager is not the shared IntentStore")
	}
	if !strings.HasPrefix(m.LeaseOwner, "advisory-catalog-rollup-maintainer:") || strings.Count(m.LeaseOwner, ":") < 2 {
		t.Fatalf("LeaseOwner = %q, want advisory-catalog-rollup-maintainer:<host>:<pid>", m.LeaseOwner)
	}
}

func TestBuildReducerServiceDisablesAdvisoryCatalogRollupMaintainerOnKillSwitch(t *testing.T) {
	t.Parallel()

	database := &fakeReducerTransactionalDB{}
	intentStore := intentsstore.NewSharedIntentStore(database)
	service, err := buildReducerService(
		context.Background(),
		database,
		stubGraphExecutor{},
		stubCypherExecutor{},
		intentStore,
		stubCypherReader{},
		stubCypherReader{},
		obligationConsumerDisabledGetenv(func(key string) string {
			if key == "ESHU_ADVISORY_CATALOG_ROLLUP_MAINTAINER_ENABLED" {
				return "false"
			}
			return ""
		}),
		nil,
		nil,
		nil,
		nil,
	)
	if err != nil {
		t.Fatalf("buildReducerService() error = %v", err)
	}
	if service.AdvisoryCatalogRollupMaintainer != nil {
		t.Fatal("AdvisoryCatalogRollupMaintainer = non-nil, want nil when kill switch is false")
	}
}

// TestCICDCompletionOwedMarkerFencesOnTheWorkQueueLeaseOwner guards the #10972
// PR-4 wire: the completion-owed marker's UPDATE fences on lease_owner, so its
// owner must be the one the reducer work queue claims with. A mismatch matches
// zero rows, fails every changed ci_cd write and retries it forever. The owner
// is compared with the queue configureReducerQueue builds, not a constant.
func TestCICDCompletionOwedMarkerFencesOnTheWorkQueueLeaseOwner(t *testing.T) {
	t.Parallel()

	writer := handlers.NewCICDRunCorrelationWriter(beginnerDB{})
	if writer.Beginner == nil || writer.DB == nil {
		t.Fatal("ci_cd writer is missing its beginner or database with a beginner database")
	}
	marker, ok := writer.CompletionOwed.(reducerqueue.CICDCompletionOwedMarker)
	if !ok {
		t.Fatalf("CompletionOwed = %T, want reducerqueue.CICDCompletionOwedMarker", writer.CompletionOwed)
	}
	queue, err := configureReducerQueue(
		nil, runtimecfg.RetryPolicyConfig{}, nil, func(string) string { return "" },
		clock.System(), nil, nil,
	)
	if err != nil {
		t.Fatalf("configureReducerQueue: %v", err)
	}
	if marker.LeaseOwner == "" || marker.LeaseOwner != queue.LeaseOwner {
		t.Fatalf("completion-owed marker lease owner = %q, want the work queue's %q", marker.LeaseOwner, queue.LeaseOwner)
	}

	// Without a beginner the writer keeps the autocommit write: no verdict, no
	// marker, so every ack emits.
	bare := handlers.NewCICDRunCorrelationWriter(nil)
	if bare.Beginner != nil || bare.CompletionOwed != nil {
		t.Fatal("a database without a beginner must leave the writer's beginner and marker unset")
	}
}

// supplyChainReadinessWiringDB answers the queries one supply_chain_impact pass
// makes before the floor fires: the base scope-fact read, the shared
// active-evidence read, and the producer-quiescence probe.
type supplyChainReadinessWiringDB struct {
	fakeReducerDB
	probedProducerQuiescence bool
	readReadinessWait        bool
	// issuedFencingToken records that the pass asked the wired issuer for its
	// fencing token (#7142) before it loaded any evidence.
	issuedFencingToken bool
	// probedAttachmentReadiness records that the pass asked the wired #11105
	// attachment readiness store about its own scope generation.
	probedAttachmentReadiness bool
	// probedSupportsReadiness records that the pass asked the wired #11197
	// handler-entry gate (the finding-fact write-stop check since #12921).
	probedSupportsReadiness bool
}

func (f *supplyChainReadinessWiringDB) QueryContext(
	ctx context.Context,
	query string,
	args ...any,
) (db.Rows, error) {
	// The #11105 attachment sibling probe: no attachment work exists for the
	// generation, so the aggregate answers its all-zero row and the pass
	// proceeds to the floor.
	if strings.Contains(query, "AS newest_in_flight_workable_at") && len(args) == 3 &&
		args[2] == "sbom_attestation_attachment" {
		f.probedAttachmentReadiness = true
		return &crossScopeReadinessRows{rows: [][]any{{0, 0, 0, 0, 0, 0, 0, nil}}}, nil
	}
	// The #11197 handler-entry gate: the write-stop trigger reads armed, so
	// the pass proceeds to the floor.
	if strings.Contains(query, "FROM pg_trigger") {
		f.probedSupportsReadiness = true
		return &crossScopeReadinessRows{rows: [][]any{{true}}}, nil
	}
	// The fencing-token issuer (#7142): Handle draws the token from the
	// supply_chain_impact_fencing_token_seq sequence before the evidence load.
	if strings.Contains(query, "supply_chain_impact_fencing_token_seq") {
		f.issuedFencingToken = true
		return &crossScopeReadinessRows{rows: [][]any{{int64(1)}}}, nil
	}
	// The producer-scope quiescence probe. Identified by the projector-drain
	// fence, which no other reducer query carries. supply_chain_impact declares
	// two producer domains, so this answers for both collector kinds: each is
	// registered and neither is quiescent.
	if strings.Contains(query, "FROM fact_work_items AS projector_work") {
		f.probedProducerQuiescence = true
		return &crossScopeReadinessRows{rows: [][]any{
			{"oci_registry:ghcr.io/acme", false},
		}}, nil
	}
	// Advisory-gated publication is not in use here: no public advisory
	// authority is registered, so the expected-authorities count is zero and
	// the generation list is empty. Checked before the generic fact_records
	// branch below, whose substring the list query's joins do not carry but
	// the target CTEs might. Zero registrations keep the pass on static
	// evidence alone; a registered set with a broken witness fail-closes in
	// production and is covered by the live admission tests.
	if strings.Contains(query, "FROM scanner_advisory_public_registrations") {
		if strings.HasPrefix(strings.TrimSpace(query), "SELECT count(*)") {
			return &crossScopeReadinessRows{rows: [][]any{{0}}}, nil
		}
		return &crossScopeReadinessRows{}, nil
	}
	// Authorized scan targets are absent too: no local-namespace target
	// exists, and the current-target and receipt censuses are empty, so the
	// targets load completes with nothing to publish.
	if strings.Contains(query, "FROM scanner_image_targets WHERE authorization_namespace") {
		return &crossScopeReadinessRows{rows: [][]any{{false}}}, nil
	}
	if strings.Contains(query, "FROM authorized ORDER BY scan_scope_id") {
		return &crossScopeReadinessRows{}, nil
	}
	// The protected-policy engagement probe (#9299). No role policy is
	// installed in this scenario, so protection reads disengaged and the
	// handler keeps the plain static load exactly as before protection
	// existed; the armed floor below is unaffected.
	if strings.Contains(query, "FROM eshu_security.role_policy_state") {
		return &crossScopeReadinessRows{}, nil
	}
	// Protected static branches (lane-expanded with the derived-scope and
	// advisory-kind exclusion) answer empty like their legacy twins: the
	// pass carries no advisory or derived facts in this scenario.
	if strings.Contains(query, "fact.fact_kind NOT IN ('vulnerability.cve'") {
		return &crossScopeReadinessRows{}, nil
	}
	// The shared cross-scope active-evidence read resolves nothing: every
	// #8880 branch statement, the repository scope resolution, and the
	// canonical identity page answer empty. Checked before the generic fact_records branch below, which the
	// branch FROM clauses also match. Combined with the not-quiescent probe
	// answer above, that is the #5709 condition: an empty producer join whose
	// producers have not published yet.
	if query == factimpact.ScopeResolutionSQL ||
		strings.Contains(query, "FROM container_image_identity_current_support_facts_for(") {
		return &crossScopeReadinessRows{}, nil
	}
	for _, branch := range factimpact.Branches() {
		if query == branch.SQL {
			return &crossScopeReadinessRows{}, nil
		}
	}
	if strings.Contains(query, "FROM fact_records") {
		return &crossScopeReadinessRows{rows: [][]any{
			supplyChainReadinessConsumptionFactRow("scope-123", "generation-456"),
		}}, nil
	}
	// The readiness-wait ledger read (#6814). No wait stands, so the deferral
	// anchors at the claimed row exactly as before the ledger existed.
	if strings.Contains(query, "FROM reducer_readiness_waits") {
		f.readReadinessWait = true
		return &crossScopeReadinessRows{}, nil
	}
	// The fact-write-stop armed gate reads pg_trigger.tgenabled: report the
	// stop trigger armed so the pass reaches the producer-readiness probe.
	if strings.Contains(query, "FROM pg_trigger") {
		return &crossScopeReadinessRows{rows: [][]any{{true}}}, nil
	}
	return f.fakeReducerDB.QueryContext(ctx, query, args...)
}

// BeginReadOnlyRepeatableRead satisfies the snapshot seam shared reducer wiring
// requires. The transaction routes straight back to this fake.
func (f *supplyChainReadinessWiringDB) BeginReadOnlyRepeatableRead(
	context.Context,
) (db.Transaction, error) {
	return supplyChainReadinessTx{database: f}, nil
}

// Begin satisfies db.Beginner so the transaction-backed supply-chain impact
// writer (#6831) is wired and the domain registers. The transaction routes
// straight back to this fake.
func (f *supplyChainReadinessWiringDB) Begin(context.Context) (db.Transaction, error) {
	return supplyChainReadinessTx{database: f}, nil
}

// supplyChainReadinessTx is a pass-through transaction over the fake database.
type supplyChainReadinessTx struct {
	database *supplyChainReadinessWiringDB
}

func (t supplyChainReadinessTx) ExecContext(
	ctx context.Context,
	query string,
	args ...any,
) (sql.Result, error) {
	return t.database.ExecContext(ctx, query, args...)
}

func (t supplyChainReadinessTx) QueryContext(
	ctx context.Context,
	query string,
	args ...any,
) (db.Rows, error) {
	return t.database.QueryContext(ctx, query, args...)
}

func (supplyChainReadinessTx) Commit() error { return nil }

func (supplyChainReadinessTx) Rollback() error { return nil }

// supplyChainReadinessConsumptionFactRow builds one fact_records row in
// listFactsQuery column order for a package-consumption correlation carrying a
// repository ID. That repository ID is what puts a producer-reachable dimension
// in the pass's active-evidence filter and so arms the floor.
func supplyChainReadinessConsumptionFactRow(scopeID, generationID string) []any {
	payload, err := json.Marshal(map[string]any{
		"package_id":    "pkg:npm/example",
		"repository_id": "repo://example/api",
		"outcome":       "exact",
	})
	if err != nil {
		panic(err)
	}
	return []any{
		"fact-consumption-1",
		scopeID,
		generationID,
		"reducer_package_consumption_correlation",
		"reducer_package_consumption_correlation:pkg:npm/example:repo://example/api",
		"",
		"package_registry",
		int64(1),
		facts.SourceConfidenceReported,
		"eshu_reducer",
		"reducer_package_consumption_correlation:pkg:npm/example",
		"",
		"",
		time.Now().UTC(),
		false,
		payload,
	}
}

// TestBuildReducerServiceWiresCrossScopeProducerReadiness guards the two lines
// in buildReducerService that hand the #5709 readiness floor its store and its
// logger.
//
// Nothing else notices if they go. The handler treats a nil readiness seam as
// "no floor" on purpose, so a deployment that has not adopted it keeps working
// rather than stranding every consumer -- which means deleting the wiring makes
// the floor inert in production while every unit test stays green. The floor's
// own tests run against a hand-built handler, not against this literal.
//
// So this drives the real buildReducerService, executes a
// ci_cd_run_correlation intent, and asserts the deferral actually comes out.
// The fake database answers the producer-quiescence probe with a registered
// oci_registry scope that has NOT finished publishing, which is the exact
// condition the floor exists to catch.
func TestBuildReducerServiceWiresCrossScopeProducerReadiness(t *testing.T) {
	t.Parallel()

	database := &crossScopeReadinessWiringDB{}
	logged := &bytes.Buffer{}
	logger := slog.New(slog.NewTextHandler(logged, nil))
	service, err := buildReducerService(
		context.Background(), database, stubGraphExecutor{}, stubCypherExecutor{},
		intentsstore.NewSharedIntentStore(database), stubCypherReader{}, stubCypherReader{},
		obligationConsumerDisabledGetenv(func(string) string { return "" }), nil, nil, logger, nil,
	)
	if err != nil {
		t.Fatalf("buildReducerService() error = %v, want nil", err)
	}

	_, execErr := service.Executor.Execute(context.Background(), reducercontract.Intent{
		IntentID:       "cross-scope-readiness-wiring",
		Domain:         reducer.DomainCICDRunCorrelation,
		ScopeID:        "scope-123",
		GenerationID:   "generation-456",
		SourceSystem:   "github_actions",
		CycleStartedAt: time.Now().UTC(),
		EnqueuedAt:     time.Now().UTC(),
	})
	if execErr == nil {
		t.Fatal("execution error = nil, want a readiness deferral: the floor is not wired into buildReducerService")
	}

	var classified interface{ FailureClass() string }
	if !errors.As(execErr, &classified) {
		t.Fatalf("execution error = %v, want an error carrying a failure class", execErr)
	}
	if got := classified.FailureClass(); got != scope.ProducerNotReadyFailureClass {
		t.Fatalf(
			"failure class = %q, want %q",
			got, scope.ProducerNotReadyFailureClass,
		)
	}
	if !database.probedProducerQuiescence {
		t.Fatal("the producer-quiescence probe never ran: the readiness store is not wired")
	}
	// The deferral anchors its bound on the readiness-wait ledger (#6814), so
	// the pass must read the row and record its wait even on the first defer.
	if !database.readReadinessWait {
		t.Fatal("the readiness-wait ledger was never read: the #6814 anchor is not wired")
	}
	recorded := false
	for _, exec := range database.execs {
		if strings.Contains(exec.query, "reducer_readiness_waits") {
			recorded = true
			break
		}
	}
	if !recorded {
		t.Fatal("the deferral recorded no readiness wait: the #6814 anchor is not wired")
	}

	// The logger is wired separately and fails silently on its own. Without it
	// a deferral leaves no elapsed-versus-bound signal anywhere, because this
	// failure class freezes attempt_count and the queue row therefore cannot
	// say how long the consumer has been waiting.
	for _, want := range []string{
		"cross-scope consumer deferred",
		"elapsed_since_cycle_start",
		"max_wait",
	} {
		if !strings.Contains(logged.String(), want) {
			t.Fatalf("deferral log is missing %q; got:\n%s", want, logged.String())
		}
	}
}

// TestBuildReducerServiceWiresCrossScopeProducerReadinessForSupplyChainImpact
// is the same guard for the SECOND registered cross-scope consumer.
//
// supply_chain_impact sat in the cross-scope catalog ungated for the whole life
// of the floor's first release, and nothing failed, because the handler treats a
// nil readiness seam as "no floor" by design. Deleting the two lines that hand
// this handler its store and its logger therefore makes the floor inert in
// production while every unit test stays green.
//
// So this drives the real buildReducerService, executes a supply_chain_impact
// intent, and asserts the deferral comes back out. The fake database gives the
// pass one fact carrying a repository ID -- one of the three filter dimensions
// the active-evidence query can match a producer row on, which is what arms the
// floor -- and answers the producer-quiescence probe with a registered scope
// that has NOT finished publishing.
func TestBuildReducerServiceWiresCrossScopeProducerReadinessForSupplyChainImpact(t *testing.T) {
	// Not parallel: this test executes a supply_chain_impact intent through
	// the entry gate, whose write-stop watch is bound to this test's fake
	// database at service build (handlers.factWriteStopWatchFor).
	database := &supplyChainReadinessWiringDB{}
	logged := &bytes.Buffer{}
	logger := slog.New(slog.NewTextHandler(logged, nil))
	service, err := buildReducerService(
		context.Background(), database, stubGraphExecutor{}, stubCypherExecutor{},
		intentsstore.NewSharedIntentStore(database), stubCypherReader{}, stubCypherReader{},
		obligationConsumerDisabledGetenv(func(string) string { return "" }), nil, nil, logger, nil,
	)
	if err != nil {
		t.Fatalf("buildReducerService() error = %v, want nil", err)
	}

	_, execErr := service.Executor.Execute(context.Background(), reducercontract.Intent{
		IntentID:       "cross-scope-readiness-wiring-supply-chain",
		Domain:         reducer.DomainSupplyChainImpact,
		ScopeID:        "scope-123",
		GenerationID:   "generation-456",
		SourceSystem:   "osv",
		CycleStartedAt: time.Now().UTC(),
		EnqueuedAt:     time.Now().UTC(),
	})
	if execErr == nil {
		t.Fatal("execution error = nil, want a readiness deferral: the floor is not wired into the supply_chain_impact registration")
	}

	var classified interface{ FailureClass() string }
	if !errors.As(execErr, &classified) {
		t.Fatalf("execution error = %v, want an error carrying a failure class", execErr)
	}
	if got := classified.FailureClass(); got != scope.ProducerNotReadyFailureClass {
		t.Fatalf(
			"failure class = %q, want %q",
			got, scope.ProducerNotReadyFailureClass,
		)
	}
	if !database.probedProducerQuiescence {
		t.Fatal("the producer-quiescence probe never ran: the readiness store is not wired")
	}
	// #11197: the registration must hand the handler a fan-out port with the
	// handler-entry gate (the write-stop check since #12921), or the holder
	// reads run ungated with every logic test green.
	if !database.probedSupportsReadiness {
		t.Fatal("the write-stop probe never ran: the handler-entry gate is not wired")
	}
	// The registration must hand the handler the Postgres fencing-token issuer
	// (#7142); nothing else at this level pins that wiring.
	// #11105: the registration must hand the handler the attachment
	// readiness store; a nil port would let a pass run ahead of its own
	// retrying attachment with every logic test green.
	if !database.probedAttachmentReadiness {
		t.Fatal("the sbom attestation attachment probe never ran: the readiness store is not wired into the supply_chain_impact registration")
	}
	if !database.issuedFencingToken {
		t.Fatal("the fencing token was never issued: the issuer is not wired into the supply_chain_impact registration")
	}
	// The deferral anchors its bound on the readiness-wait ledger (#6814), so
	// the pass must read the row and record its wait even on the first defer.
	if !database.readReadinessWait {
		t.Fatal("the readiness-wait ledger was never read: the #6814 anchor is not wired")
	}
	recorded := false
	for _, exec := range database.execs {
		if strings.Contains(exec.query, "reducer_readiness_waits") {
			recorded = true
			break
		}
	}
	if !recorded {
		t.Fatal("the deferral recorded no readiness wait: the #6814 anchor is not wired")
	}

	// The logger is wired separately and fails silently on its own. Without it
	// a deferral leaves no elapsed-versus-bound signal anywhere, because this
	// failure class freezes attempt_count and the queue row therefore cannot
	// say how long the consumer has been waiting.
	for _, want := range []string{
		"cross-scope consumer deferred",
		"elapsed_since_cycle_start",
		"max_wait",
	} {
		if !strings.Contains(logged.String(), want) {
			t.Fatalf("deferral log is missing %q; got:\n%s", want, logged.String())
		}
	}
}

// crossScopeReadinessWiringDB answers the handful of queries one
// ci_cd_run_correlation pass makes, with the two answers this test turns on:
// one ci.artifact fact carrying a digest (so the pass has something to look up,
// which is what arms the floor), and a producer scope that is registered but not
// quiescent (so the floor defers).
type crossScopeReadinessWiringDB struct {
	fakeReducerDB
	probedProducerQuiescence bool
	readReadinessWait        bool
}

func (f *crossScopeReadinessWiringDB) QueryContext(
	ctx context.Context,
	query string,
	args ...any,
) (db.Rows, error) {
	// The producer-scope quiescence probe. Identified by the projector-drain
	// fence, which no other reducer query carries.
	if strings.Contains(query, "FROM fact_work_items AS projector_work") {
		f.probedProducerQuiescence = true
		return &crossScopeReadinessRows{rows: [][]any{
			{"oci_registry:ghcr.io/acme", false},
		}}, nil
	}
	// The cross-scope identity read-back resolves nothing. Combined with the
	// not-quiescent probe answer above, that is the #5709 condition: an empty
	// join whose producer has not published yet.
	if strings.Contains(query, "container_image_identity_current_support_facts_for") {
		return &crossScopeReadinessRows{}, nil
	}
	if strings.Contains(query, "FROM fact_records") {
		return &crossScopeReadinessRows{rows: [][]any{
			crossScopeReadinessArtifactFactRow("scope-123", "generation-456"),
		}}, nil
	}
	// The readiness-wait ledger read (#6814). No wait stands, so the deferral
	// anchors at the claimed row exactly as before the ledger existed.
	if strings.Contains(query, "FROM reducer_readiness_waits") {
		f.readReadinessWait = true
		return &crossScopeReadinessRows{}, nil
	}
	return f.fakeReducerDB.QueryContext(ctx, query, args...)
}

// BeginReadOnlyRepeatableRead satisfies the snapshot seam the identity
// read-back requires. The transaction routes straight back to this fake.
func (f *crossScopeReadinessWiringDB) BeginReadOnlyRepeatableRead(
	context.Context,
) (db.Transaction, error) {
	return crossScopeReadinessTx{database: f}, nil
}

// crossScopeReadinessTx is a pass-through transaction over the fake database.
type crossScopeReadinessTx struct {
	database *crossScopeReadinessWiringDB
}

func (t crossScopeReadinessTx) ExecContext(
	ctx context.Context,
	query string,
	args ...any,
) (sql.Result, error) {
	return t.database.ExecContext(ctx, query, args...)
}

func (t crossScopeReadinessTx) QueryContext(
	ctx context.Context,
	query string,
	args ...any,
) (db.Rows, error) {
	return t.database.QueryContext(ctx, query, args...)
}

func (crossScopeReadinessTx) Commit() error { return nil }

func (crossScopeReadinessTx) Rollback() error { return nil }

// crossScopeReadinessArtifactFactRow builds one fact_records row in
// listFactsQuery column order for a ci.artifact fact carrying a digest.
func crossScopeReadinessArtifactFactRow(scopeID, generationID string) []any {
	payload, err := json.Marshal(map[string]any{
		"provider":        "github_actions",
		"run_id":          "run-1",
		"run_attempt":     "1",
		"artifact_type":   "container_image",
		"artifact_digest": "sha256:" + strings.Repeat("a", 64),
	})
	if err != nil {
		panic(err)
	}
	return []any{
		"fact-artifact-1",
		scopeID,
		generationID,
		facts.CICDArtifactFactKind,
		"github_actions/run-1/1/artifact",
		"",
		"ci_cd_run",
		int64(1),
		facts.SourceConfidenceReported,
		"github_actions",
		"github_actions/run-1/1/artifact",
		"",
		"",
		time.Now().UTC(),
		false,
		payload,
	}
}

// crossScopeReadinessRows is a minimal db.Rows over pre-built values.
type crossScopeReadinessRows struct {
	rows  [][]any
	index int
}

func (r *crossScopeReadinessRows) Next() bool {
	if r.index >= len(r.rows) {
		return false
	}
	r.index++
	return true
}

func (r *crossScopeReadinessRows) Scan(dest ...any) error {
	row := r.rows[r.index-1]
	if len(dest) != len(row) {
		return errors.New("scan destination count does not match the fixture row width")
	}
	for i := range dest {
		if err := crossScopeReadinessAssign(dest[i], row[i]); err != nil {
			return err
		}
	}
	return nil
}

func (r *crossScopeReadinessRows) Err() error { return nil }

func (r *crossScopeReadinessRows) Close() error { return nil }

// crossScopeReadinessAssign copies one fixture value into one scan target.
func crossScopeReadinessAssign(dest, value any) error {
	switch target := dest.(type) {
	case *string:
		v, ok := value.(string)
		if !ok {
			return errors.New("fixture value is not a string")
		}
		*target = v
	case *bool:
		v, ok := value.(bool)
		if !ok {
			return errors.New("fixture value is not a bool")
		}
		*target = v
	case *int64:
		v, ok := value.(int64)
		if !ok {
			return errors.New("fixture value is not an int64")
		}
		*target = v
	case *int:
		v, ok := value.(int)
		if !ok {
			return errors.New("fixture value is not an int")
		}
		*target = v
	case *time.Time:
		v, ok := value.(time.Time)
		if !ok {
			return errors.New("fixture value is not a time.Time")
		}
		*target = v
	case *sql.NullTime:
		if value == nil {
			*target = sql.NullTime{}
			return nil
		}
		v, ok := value.(time.Time)
		if !ok {
			return errors.New("fixture value is not a time.Time")
		}
		*target = sql.NullTime{Time: v, Valid: true}
	case *[]byte:
		v, ok := value.([]byte)
		if !ok {
			return errors.New("fixture value is not a []byte")
		}
		*target = v
	default:
		return errors.New("unsupported scan target")
	}
	return nil
}

// TestBuildReducerCrossScopeHandlersWiresAWSAndProvenance guards the direct
// #12221 helper builders and handlers.BuildCrossScopeHandlers wiring in
// cross_scope_readiness_wiring.go and wiring_handlers.go.
func TestBuildReducerCrossScopeHandlersWiresAWSAndProvenance(t *testing.T) {
	t.Parallel()

	database := &fakeReducerDB{}
	if got := handlers.AWSRelationshipCrossScopeTargetsFor(database); got == nil {
		t.Fatal("handlers.AWSRelationshipCrossScopeTargetsFor(database) = nil, want non-nil store")
	}
	if got := handlers.GlobalExposureTargetsFor(nil); got != nil {
		t.Fatalf("handlers.GlobalExposureTargetsFor(nil) = %v, want nil", got)
	}
	if got := handlers.GlobalExposureTargetsFor(database); got == nil {
		t.Fatal("handlers.GlobalExposureTargetsFor(database) = nil, want non-nil GlobalExposureTargetLoader")
	}
	if got := handlers.CloudflareWAFFor(nil); got != nil {
		t.Fatalf("handlers.CloudflareWAFFor(nil) = %v, want nil", got)
	}
	if got := handlers.CloudflareWAFFor(database); got == nil {
		t.Fatal("handlers.CloudflareWAFFor(database) = nil, want non-nil CloudflareWAFLoader")
	}
	if got := handlers.ECSBindingTfstateLookupFor(nil); got != nil {
		t.Fatalf("handlers.ECSBindingTfstateLookupFor(nil) = %v, want nil", got)
	}
	if got := handlers.ECSBindingTfstateLookupFor(database); got == nil {
		t.Fatal("handlers.ECSBindingTfstateLookupFor(database) = nil, want non-nil ECSTfstateStore")
	}
	if got := handlers.ProvenanceWorkloadsFor(nil); got != nil {
		t.Fatalf("handlers.ProvenanceWorkloadsFor(nil) = %v, want nil", got)
	}
	if got := handlers.ProvenanceWorkloadsFor(stubCypherReader{}); got == nil {
		t.Fatal("handlers.ProvenanceWorkloadsFor(reader) = nil, want non-nil GraphProvenanceWorkloadLookup")
	}
	if got := handlers.ProvenanceInstanceWriterFor(nil, nil); got != nil {
		t.Fatalf("handlers.ProvenanceInstanceWriterFor(nil, nil) = %v, want nil", got)
	}
	if got := handlers.ProvenanceInstanceWriterFor(stubCypherExecutor{}, stubCypherReader{}); got == nil {
		t.Fatal("handlers.ProvenanceInstanceWriterFor(exec, reader) = nil, want non-nil CypherProvenanceInstanceWriter")
	}

	nilGraphHandlers := handlers.BuildCrossScopeHandlers(database, nil, nil, slog.Default())
	if nilGraphHandlers.AWSRelationshipCrossScopeTargets == nil {
		t.Fatal("AWSRelationshipCrossScopeTargets = nil even when database is present")
	}
	if nilGraphHandlers.GlobalExposureTargets == nil {
		t.Fatal("GlobalExposureTargets = nil even when database is present")
	}
	if nilGraphHandlers.CloudflareWAF == nil {
		t.Fatal("CloudflareWAF = nil even when database is present")
	}
	if nilGraphHandlers.ProvenanceWorkloads != nil {
		t.Fatalf("ProvenanceWorkloads = %v with nil graphReader, want nil", nilGraphHandlers.ProvenanceWorkloads)
	}
	if nilGraphHandlers.ProvenanceInstanceWriter != nil {
		t.Fatalf("ProvenanceInstanceWriter = %v with nil cypherExec, want nil", nilGraphHandlers.ProvenanceInstanceWriter)
	}

	wired := handlers.BuildCrossScopeHandlers(database, stubCypherReader{}, stubCypherExecutor{}, slog.Default())
	if wired.AWSRelationshipCrossScopeTargets == nil {
		t.Fatal("AWSRelationshipCrossScopeTargets = nil, want wired store")
	}
	// #12977: the observability coverage handlers share the sibling-scope
	// store so cloudwatch-slice alarms resolve cross-service targets.
	if wired.ObservabilityCoverageCrossScopeTargets == nil {
		t.Fatal("ObservabilityCoverageCrossScopeTargets = nil, want wired store")
	}
	if wired.GlobalExposureTargets == nil {
		t.Fatal("GlobalExposureTargets = nil, want wired GlobalExposureTargetLoader")
	}
	if wired.CloudflareWAF == nil {
		t.Fatal("CloudflareWAF = nil, want wired CloudflareWAFLoader")
	}
	if wired.ProvenanceWorkloads == nil {
		t.Fatal("ProvenanceWorkloads = nil, want wired lookup")
	}
	if wired.ProvenanceInstanceWriter == nil {
		t.Fatal("ProvenanceInstanceWriter = nil, want wired writer")
	}
}

// TestBuildReducerServiceWiresAWSRelationshipSiblingAndECSTfstate exercises
// real buildReducerService wiring for DomainAWSRelationshipMaterialization's
// cross-scope sibling target store and DomainWorkloadCloudRelationshipMaterialization's
// ECS tfstate lookup and provenance lookups/writer.
func TestBuildReducerServiceWiresAWSRelationshipSiblingAndECSTfstate(t *testing.T) {
	t.Parallel()

	database := &awsECSWiringDB{}
	ecsUID := join.CloudResourceUID("123456789012", "us-east-1", "aws_ecs_service", "orders-service")
	reader := &recordingCypherReader{provenanceCloudUID: ecsUID}
	exec := &recordingCypherExecutor{}
	logger := slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))
	service, err := buildReducerService(
		context.Background(), database, stubGraphExecutor{}, exec,
		intentsstore.NewSharedIntentStore(database), reader, reader,
		obligationConsumerDisabledGetenv(func(string) string { return "" }), nil, nil, logger, nil,
	)
	if err != nil {
		t.Fatalf("buildReducerService() error = %v, want nil", err)
	}

	if _, err := service.Executor.Execute(context.Background(), reducercontract.Intent{
		IntentID:       "aws-sibling-wiring-check",
		Domain:         reducer.DomainAWSRelationshipMaterialization,
		ScopeID:        "aws:123456789012:us-east-1:ec2",
		GenerationID:   "generation-456",
		EntityKeys:     []string{"aws_resource_materialization:aws:123456789012:us-east-1:ec2"},
		SourceSystem:   "aws",
		CycleStartedAt: time.Now().UTC(),
		EnqueuedAt:     time.Now().UTC(),
	}); err != nil {
		t.Fatalf("AWSRelationship Execute() error = %v", err)
	}
	if !database.queriedAWSSiblingScopes {
		t.Fatal("AWS relationship handler did not probe cross-scope siblings: AWSRelationshipCrossScopeTargets not wired in buildReducerService")
	}

	if _, err := service.Executor.Execute(context.Background(), reducercontract.Intent{
		IntentID:       "ecs-tfstate-wiring-check",
		Domain:         reducer.DomainWorkloadCloudRelationshipMaterialization,
		ScopeID:        "aws:123456789012:us-east-1:ecs",
		GenerationID:   "generation-456",
		EntityKeys:     []string{"aws_resource_materialization:aws:123456789012:us-east-1:ecs"},
		SourceSystem:   "aws",
		CycleStartedAt: time.Now().UTC(),
		EnqueuedAt:     time.Now().UTC(),
	}); err != nil {
		t.Fatalf("WorkloadCloudRelationship Execute() error = %v", err)
	}
	if !database.queriedECSTfstate {
		t.Fatal("workload cloud handler did not query terraform_state_resource: ECSBindingTfstateLookup not wired in buildReducerService")
	}
	if !reader.sawQuerySubstring("RUNS_IMAGE") || !reader.sawQuerySubstring("MATCHES_STATE") {
		t.Fatal("workload cloud handler did not execute provenance Cypher lookups: ProvenanceWorkloads not wired in buildReducerService")
	}
	if !exec.sawQuerySubstring("MERGE (i:WorkloadInstance") {
		t.Fatal("workload cloud handler did not write provenance WorkloadInstance: ProvenanceInstanceWriter not wired in buildReducerService")
	}
}

// TestBuildReducerServiceWiresGlobalExposureTargetsAndCloudflareWAF proves
// buildReducerService populates the explicit GlobalExposureTargets and
// CloudflareWAF typed loaders onto DomainAWSRelationshipMaterialization so
// regional ELBv2 scopes join aws-global CloudFront distributions and active
// Cloudflare WAF rulesets without runtime `any` type assertions.
func TestBuildReducerServiceWiresGlobalExposureTargetsAndCloudflareWAF(t *testing.T) {
	t.Parallel()

	database := &globalExposureWiringDB{}
	reader := &recordingCypherReader{}
	graphExec := &recordingGraphExecutor{}
	logger := slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))
	service, err := buildReducerService(
		context.Background(), database, graphExec, stubCypherExecutor{},
		intentsstore.NewSharedIntentStore(database), reader, reader,
		obligationConsumerDisabledGetenv(func(string) string { return "" }), nil, nil, logger, nil,
	)
	if err != nil {
		t.Fatalf("buildReducerService() error = %v, want nil", err)
	}

	if _, err := service.Executor.Execute(context.Background(), reducercontract.Intent{
		IntentID:       "aws-global-exposure-wiring-check",
		Domain:         reducer.DomainAWSRelationshipMaterialization,
		ScopeID:        "aws:123456789012:us-east-1:elbv2",
		GenerationID:   "generation-456",
		EntityKeys:     []string{"aws_resource_materialization:aws:123456789012:us-east-1:elbv2"},
		SourceSystem:   "aws",
		CycleStartedAt: time.Now().UTC(),
		EnqueuedAt:     time.Now().UTC(),
	}); err != nil {
		t.Fatalf("AWSRelationship Execute() error = %v", err)
	}
	if !database.queriedGlobalExposure {
		t.Fatal("AWS relationship handler did not query aws-global exposure targets: GlobalExposureTargets not wired in buildReducerService")
	}
	if !database.queriedCloudflareScopes || !database.queriedCloudflareRulesets {
		t.Fatalf("AWS relationship handler did not query Cloudflare WAF (scopes=%v rulesets=%v): CloudflareWAF not wired in buildReducerService",
			database.queriedCloudflareScopes, database.queriedCloudflareRulesets)
	}
	if !graphExec.sawQuerySubstring("EXPOSED_VIA") {
		t.Fatal("AWS relationship handler did not write EXPOSED_VIA edge from aws-global CloudFront + Cloudflare WAF join")
	}

	// Execute a second AWS relationship intent through the same wired service to
	// prove Phase 2 runs again (re-querying aws-global targets) while the 30s
	// per-store TTL cache prevents repeating the Cloudflare DB scan.
	if _, err := service.Executor.Execute(context.Background(), reducercontract.Intent{
		IntentID:       "aws-global-exposure-wiring-check-2",
		Domain:         reducer.DomainAWSRelationshipMaterialization,
		ScopeID:        "aws:123456789012:us-east-1:elbv2-b",
		GenerationID:   "generation-456",
		EntityKeys:     []string{"aws_resource_materialization:aws:123456789012:us-east-1:elbv2-b"},
		SourceSystem:   "aws",
		CycleStartedAt: time.Now().UTC(),
		EnqueuedAt:     time.Now().UTC(),
	}); err != nil {
		t.Fatalf("second AWSRelationship Execute() error = %v", err)
	}
	if database.globalExposureQueries != 2 {
		t.Fatalf("expected second AWS intent to re-query aws-global targets (count=%d), want 2", database.globalExposureQueries)
	}
	if database.cloudflareScopeQueries != 1 || database.cloudflareRulesetQueries != 1 {
		t.Fatalf("expected second AWS intent to hit Cloudflare WAF cache (scopeQueries=%d rulesetQueries=%d), want 1/1",
			database.cloudflareScopeQueries, database.cloudflareRulesetQueries)
	}
}

type globalExposureWiringDB struct {
	fakeReducerDB
	queriedGlobalExposure     bool
	queriedCloudflareScopes   bool
	queriedCloudflareRulesets bool
	globalExposureQueries     int
	cloudflareScopeQueries    int
	cloudflareRulesetQueries  int
}

func (f *globalExposureWiringDB) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	if strings.Contains(query, "split_part(scope.scope_id, ':', 3) = $2") {
		if len(args) > 1 && args[1] == "aws-global" {
			return &crossScopeReadinessRows{rows: [][]any{
				{"aws:123456789012:aws-global:cloudfront", "gen-cf-1", true, true, false},
			}}, nil
		}
		return &crossScopeReadinessRows{}, nil
	}
	if strings.Contains(query, "aws_cloudfront_distribution") {
		f.queriedGlobalExposure = true
		f.globalExposureQueries++
		return &crossScopeReadinessRows{rows: [][]any{globalCloudFrontWiringRow()}}, nil
	}
	if strings.Contains(query, "scope.source_system = 'cloudflare'") {
		f.queriedCloudflareScopes = true
		f.cloudflareScopeQueries++
		return &crossScopeReadinessRows{rows: [][]any{{"cloudflare:cf-acct-1", "gen-cf-waf-1"}}}, nil
	}
	if strings.Contains(query, "FROM active_cloudflare_scopes") {
		f.queriedCloudflareRulesets = true
		f.cloudflareRulesetQueries++
		return &crossScopeReadinessRows{rows: [][]any{cloudflareWAFWiringRow()}}, nil
	}
	if strings.Contains(query, "FROM graph_projection_phase_state") {
		return &crossScopeReadinessRows{rows: [][]any{{true}}}, nil
	}
	if strings.Contains(query, "FROM projected_source_edges") {
		return &crossScopeReadinessRows{}, nil
	}
	if strings.Contains(query, "FROM reducer_readiness_waits") {
		return &crossScopeReadinessRows{}, nil
	}
	if strings.Contains(query, "FROM fact_records") {
		scopeID := "aws:123456789012:us-east-1:elbv2"
		if len(args) > 0 {
			if s, ok := args[0].(string); ok && s != "" {
				scopeID = s
			}
		}
		return &crossScopeReadinessRows{rows: elbv2WiringFactRows(scopeID, "generation-456")}, nil
	}
	return f.fakeReducerDB.QueryContext(ctx, query, args...)
}

func elbv2WiringFactRows(scopeID, generationID string) [][]any {
	const (
		acct   = "123456789012"
		region = "us-east-1"
		albARN = "arn:aws:elasticloadbalancing:us-east-1:123456789012:loadbalancer/app/wire-alb/1"
		lisARN = "arn:aws:elasticloadbalancing:us-east-1:123456789012:listener/app/wire-alb/1/l1"
		tgARN  = "arn:aws:elasticloadbalancing:us-east-1:123456789012:targetgroup/wire-tg/1"
		instID = "i-0123456789abcdef0"
		ec2ARN = "arn:aws:ec2:us-east-1:123456789012:instance/i-0123456789abcdef0"
	)
	now := time.Now().UTC()
	resRow := func(id, rType, rID, arn string, attrs map[string]any) []any {
		p := map[string]any{"account_id": acct, "region": region, "resource_type": rType, "resource_id": rID, "arn": arn}
		if attrs != nil {
			p["attributes"] = attrs
		}
		raw, _ := json.Marshal(p)
		return []any{id, scopeID, generationID, string(cloud.AWSResourceFactKind), id, "1.0.0", "aws", int64(1), facts.SourceConfidenceObserved, "aws", id, "", "", now, false, raw}
	}
	relRow := func(id, relType, src, dst, dstType string) []any {
		raw, _ := json.Marshal(map[string]any{
			"account_id": acct, "region": region, "relationship_type": relType,
			"source_resource_id": src, "source_arn": src, "target_resource_id": dst, "target_arn": dst, "target_type": dstType,
		})
		return []any{id, scopeID, generationID, string(cloud.AWSRelationshipFactKind), id, "1.0.0", "aws", int64(1), facts.SourceConfidenceObserved, "aws", id, "", "", now, false, raw}
	}
	return [][]any{
		resRow("f-alb", "aws_elbv2_load_balancer", albARN, albARN, map[string]any{"scheme": "internet-facing", "type": "application", "dns_name": "wire-alb.us-east-1.elb.amazonaws.com"}),
		resRow("f-lis", "aws_elbv2_listener", lisARN, lisARN, map[string]any{"port": 443, "protocol": "HTTPS"}),
		resRow("f-tg", "aws_elbv2_target_group", tgARN, tgARN, nil),
		resRow("f-ec2", "aws_ec2_instance", instID, ec2ARN, nil),
		relRow("r-1", "elbv2_load_balancer_has_listener", albARN, lisARN, "aws_elbv2_listener"),
		relRow("r-2", "elbv2_listener_routes_to_target_group", lisARN, tgARN, "aws_elbv2_target_group"),
		relRow("r-3", "elbv2_target_group_targets_instance", tgARN, ec2ARN, "aws_ec2_instance"),
	}
}

func globalCloudFrontWiringRow() []any {
	const cfARN = "arn:aws:cloudfront::123456789012:distribution/EWIRE1"
	raw, _ := json.Marshal(map[string]any{
		"account_id": "123456789012", "region": "aws-global", "resource_type": "aws_cloudfront_distribution",
		"resource_id": cfARN, "arn": cfARN,
		"attributes": map[string]any{
			"enabled": true,
			"aliases": []any{"wire.example.com"},
			"origins": []any{map[string]any{"id": "alb", "domain_name": "wire-alb.us-east-1.elb.amazonaws.com", "custom_header_names": []any{"X-Origin"}}},
		},
	})
	now := time.Now().UTC()
	return []any{"f-cf-wire", "aws:123456789012:aws-global:cloudfront", "gen-cf-1", string(cloud.AWSResourceFactKind), "f-cf-wire", "1.0.0", "aws", int64(1), facts.SourceConfidenceObserved, "aws", cfARN, "", "", now, false, raw}
}

func cloudflareWAFWiringRow() []any {
	raw, _ := json.Marshal(map[string]any{
		"account_id": "cf-acct-1", "ruleset_id": "rs-wire", "name": "Wire WAF", "kind": "zone",
		"phase": "http_request_firewall_managed", "zone_name": "wire.example.com", "enabled": true,
		"managed_ruleset_refs": []any{"cf_managed"},
	})
	now := time.Now().UTC()
	return []any{"f-cf-waf-wire", "cloudflare:cf-acct-1", "gen-cf-waf-1", "cloudflare_waf_ruleset", "f-cf-waf-wire", "1.0.0", "cloudflare", int64(1), facts.SourceConfidenceObserved, "cloudflare", "rs-wire", "", "", now, false, raw}
}

type awsECSWiringDB struct {
	fakeReducerDB
	queriedAWSSiblingScopes bool
	queriedECSTfstate       bool
}

func (f *awsECSWiringDB) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	if strings.Contains(query, "starts_with(scope.scope_id, 'aws:'") {
		f.queriedAWSSiblingScopes = true
		return &crossScopeReadinessRows{}, nil
	}
	if strings.Contains(query, "FROM graph_projection_phase_state") {
		return &crossScopeReadinessRows{rows: [][]any{{true}}}, nil
	}
	if strings.Contains(query, "FROM projected_source_edges") {
		return &crossScopeReadinessRows{}, nil
	}
	if strings.Contains(query, "fact.fact_kind = 'terraform_state_resource'") {
		f.queriedECSTfstate = true
		return &crossScopeReadinessRows{}, nil
	}
	if strings.Contains(query, "WITH c1 AS MATERIALIZED") || strings.Contains(query, "fact.fact_kind = 'terraform_config_resource'") {
		return &crossScopeReadinessRows{}, nil
	}
	if strings.Contains(query, "FROM fact_records") {
		scopeID := ""
		if len(args) > 0 {
			if s, ok := args[0].(string); ok {
				scopeID = s
			}
		}
		if strings.HasSuffix(scopeID, ":ec2") {
			return &crossScopeReadinessRows{rows: awsRelationshipWiringFactRows(scopeID, "generation-456")}, nil
		}
		if strings.HasSuffix(scopeID, ":ecs") {
			return &crossScopeReadinessRows{rows: awsECSWiringFactRows(scopeID, "generation-456")}, nil
		}
		return &crossScopeReadinessRows{}, nil
	}
	if strings.Contains(query, "FROM reducer_readiness_waits") {
		return &crossScopeReadinessRows{}, nil
	}
	return f.fakeReducerDB.QueryContext(ctx, query, args...)
}

func awsRelationshipWiringFactRows(scopeID, generationID string) [][]any {
	resPayload, _ := json.Marshal(map[string]any{
		"account_id":    "123456789012",
		"region":        "us-east-1",
		"resource_type": "aws_instance",
		"resource_id":   "i-0123456789abcdef0",
		"arn":           "arn:aws:ec2:us-east-1:123456789012:instance/i-0123456789abcdef0",
	})
	relPayload, _ := json.Marshal(map[string]any{
		"account_id":         "123456789012",
		"region":             "us-east-1",
		"relationship_type":  "USES_ROLE",
		"source_resource_id": "i-0123456789abcdef0",
		"source_arn":         "arn:aws:ec2:us-east-1:123456789012:instance/i-0123456789abcdef0",
		"target_resource_id": "role-app",
		"target_arn":         "arn:aws:iam::123456789012:role/app",
		"target_type":        "aws_iam_role",
	})
	now := time.Now().UTC()
	return [][]any{
		{
			"fact-res-1", scopeID, generationID, string(cloud.AWSResourceFactKind),
			"aws/123456789012/us-east-1/aws_instance/i-0123456789abcdef0", "", "aws",
			int64(1), facts.SourceConfidenceObserved, "aws", "fact-res-1", "", "", now, false, resPayload,
		},
		{
			"fact-rel-1", scopeID, generationID, string(cloud.AWSRelationshipFactKind),
			"aws/123456789012/us-east-1/uses_role/1", "", "aws",
			int64(1), facts.SourceConfidenceObserved, "aws", "fact-rel-1", "", "", now, false, relPayload,
		},
	}
}

func awsECSWiringFactRows(scopeID, generationID string) [][]any {
	clusterARN := "arn:aws:ecs:us-east-1:123456789012:cluster/prod"
	ecsPayload, _ := json.Marshal(map[string]any{
		"account_id":    "123456789012",
		"region":        "us-east-1",
		"resource_type": "aws_ecs_service",
		"resource_id":   "orders-service",
		"name":          "orders-service",
		"arn":           "arn:aws:ecs:us-east-1:123456789012:service/prod/orders-service",
		"tags":          map[string]any{"environment": "prod"},
		"attributes": map[string]any{
			"cluster_arn": clusterARN,
		},
	})
	taskPayload, _ := json.Marshal(map[string]any{
		"account_id":    "123456789012",
		"region":        "us-east-1",
		"resource_type": "aws_ecs_task",
		"resource_id":   "task-1",
		"arn":           "arn:aws:ecs:us-east-1:123456789012:task/prod/task-1",
		"state":         "RUNNING",
		"attributes": map[string]any{
			"cluster_arn": clusterARN,
			"group":       "service:orders-service",
			"containers": []map[string]any{
				{
					"name":         "orders",
					"image":        "123456789012.dkr.ecr.us-east-1.amazonaws.com/orders:v1",
					"image_digest": "sha256:" + strings.Repeat("b", 64),
				},
			},
		},
	})
	now := time.Now().UTC()
	return [][]any{
		{
			"fact-ecs-1", scopeID, generationID, string(cloud.AWSResourceFactKind),
			"aws/123456789012/us-east-1/aws_ecs_service/orders-service", "", "aws",
			int64(1), facts.SourceConfidenceObserved, "aws", "fact-ecs-1", "", "", now, false, ecsPayload,
		},
		{
			"fact-task-1", scopeID, generationID, string(cloud.AWSResourceFactKind),
			"aws/123456789012/us-east-1/aws_ecs_task/task-1", "", "aws",
			int64(1), facts.SourceConfidenceObserved, "aws", "fact-task-1", "", "", now, false, taskPayload,
		},
	}
}

type recordingCypherReader struct {
	mu                 sync.Mutex
	queries            []string
	provenanceCloudUID string
}

func (r *recordingCypherReader) QueryCypherExists(_ context.Context, cypher string, _ map[string]any) (bool, error) {
	r.record(cypher)
	return false, nil
}

func (r *recordingCypherReader) Run(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
	r.record(cypher)
	if strings.Contains(cypher, "RUNS_IMAGE") && r.provenanceCloudUID != "" {
		return []map[string]any{{
			"target_cloud_uid":   r.provenanceCloudUID,
			"res_workload_id":    "workload:repository:r_orders:orders",
			"res_workload_name":  "orders",
			"res_workload_kind":  "service",
			"res_classification": "backend",
			"res_repo_id":        "repository:r_orders",
		}}, nil
	}
	return nil, nil
}

func (r *recordingCypherReader) RunSingle(_ context.Context, cypher string, _ map[string]any) (map[string]any, error) {
	r.record(cypher)
	return nil, nil
}

func (r *recordingCypherReader) record(cypher string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.queries = append(r.queries, cypher)
}

func (r *recordingCypherReader) sawQuerySubstring(sub string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, q := range r.queries {
		if strings.Contains(q, sub) {
			return true
		}
	}
	return false
}

type recordingCypherExecutor struct {
	mu      sync.Mutex
	queries []string
}

func (e *recordingCypherExecutor) Execute(_ context.Context, stmt contractwrite.Statement) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.queries = append(e.queries, stmt.Cypher)
	return nil
}

func (e *recordingCypherExecutor) sawQuerySubstring(sub string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, q := range e.queries {
		if strings.Contains(q, sub) {
			return true
		}
	}
	return false
}

type recordingGraphExecutor struct {
	mu      sync.Mutex
	queries []string
}

func (e *recordingGraphExecutor) Execute(_ context.Context, stmt sourcecypher.Statement) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.queries = append(e.queries, stmt.Cypher)
	return nil
}

func (e *recordingGraphExecutor) sawQuerySubstring(sub string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, q := range e.queries {
		if strings.Contains(q, sub) {
			return true
		}
	}
	return false
}

var (
	_ instance.ProvenanceWorkloadLookup = handlers.ProvenanceWorkloadsFor(stubCypherReader{})
	_ instance.ProvenanceInstanceWriter = handlers.ProvenanceInstanceWriterFor(stubCypherExecutor{}, stubCypherReader{})
)

// TestBuildReducerSupplyChainSecurityHandlersWiresTheImpactProducerReadiness
// guards the #8827 wire. A nil securityalert.ImpactProducerReadiness means "no
// fence": every handler logic test stays green while production silently
// goes back to spending a counting attempt on a wait for supply_chain_impact.
func TestBuildReducerSupplyChainSecurityHandlersWiresTheImpactProducerReadiness(t *testing.T) {
	t.Parallel()

	handlers := handlers.BuildSupplyChainSecurityHandlers(nil, factstore.FactStore{}, nil, appgraph.EndpointPresenceWirings{}, nil)
	if handlers.SecurityAlertImpactProducerReadiness == nil {
		t.Fatal("SecurityAlertImpactProducerReadiness is nil: the reconciliation impact fence would ship inert")
	}
	if _, ok := handlers.SecurityAlertImpactProducerReadiness.(producerreadiness.ImpactStore); !ok {
		t.Fatalf("SecurityAlertImpactProducerReadiness = %T, want producerreadiness.ImpactStore", handlers.SecurityAlertImpactProducerReadiness)
	}
}

// TestReducerFactStoreOffersTheSecurityAlertPartitionRead guards the #12962
// wire. The reconciliation handler type-asserts its factload.FactLoader to the
// indexed partition read; a fact store that stops offering it keeps every
// handler test green while each partition silently goes back to reading the
// whole generation's trigger kinds.
func TestReducerFactStoreOffersTheSecurityAlertPartitionRead(t *testing.T) {
	t.Parallel()

	var loader load.FactLoader = newReducerFactStore(nil, nil, nil, nil)
	if _, ok := loader.(interface {
		ListSecurityAlertPartitionFacts(context.Context, string, string, []string) ([]facts.Envelope, error)
	}); !ok {
		t.Fatalf("reducer fact store %T does not offer ListSecurityAlertPartitionFacts", loader)
	}
}

// TestNewSupplyChainGraphProjectorWritesThroughTheReducerExecutor proves the
// production constructors main.go wires bind the #12258 graph projector to
// the canonical graph writer, which executes on the reducer Neo4j executor,
// and that the same writer serves the advisory group impact edges.
func TestNewSupplyChainGraphProjectorWritesThroughTheReducerExecutor(t *testing.T) {
	t.Parallel()

	rec := &infraSearchKeyRecorder{}
	writers := appgraph.NewCanonicalWriters(rec, nil, 0, nil, nil, search.On)
	if writers.SupplyChain == nil {
		t.Fatal("canonical graph writers carry no supply-chain writer")
	}
	inst := &telemetry.Instruments{}
	projector := handlers.NewSupplyChainGraphProjector(writers, inst)
	if projector.Writer != writers.SupplyChain || projector.Instruments != inst {
		t.Fatalf("projector = %+v, want the canonical supply-chain writer and the instruments", projector)
	}
	_, err := projector.Writer.WriteCICDGraph(context.Background(), graphmodel.Write{
		Family: graphmodel.FamilyCICD, ScopeID: "s", GenerationID: "g",
		Nodes: []graphmodel.Node{{Label: graphmodel.LabelCIRun, ID: "ci_run:p:1:1", Fence: graphmodel.Fence{Token: 1, ObservedAt: time.Unix(1, 0)}}},
	})
	if err != nil || len(rec.calls) == 0 {
		t.Fatalf("write err = %v, executed %d statements, want the reducer executor to run them", err, len(rec.calls))
	}
}

// beginnerDB is an ExecQueryer that also begins transactions, like the reducer's
// instrumented database.
type beginnerDB struct{ db.ExecQueryer }

func (beginnerDB) Begin(context.Context) (db.Transaction, error) { return nil, sql.ErrConnDone }

// TestSupplyChainImpactFanOutIsWiredBesideTheWriterWithTheQueueLeaseOwner guards
// the #9695 wire in the reducer entrypoint: the fan-out exists exactly when the
// writer does, it is the Postgres store, and it fences its own-item update on the
// lease owner the work queue acknowledges with.
func TestSupplyChainImpactFanOutIsWiredBesideTheWriterWithTheQueueLeaseOwner(t *testing.T) {
	t.Parallel()

	database := beginnerDB{}
	scHandlers := handlers.BuildSupplyChainSecurityHandlers(database, factstore.FactStore{}, nil, appgraph.EndpointPresenceWirings{}, nil)
	if scHandlers.SupplyChainImpactWriter == nil {
		t.Fatal("SupplyChainImpactWriter is nil with a beginner database")
	}
	store, ok := scHandlers.SupplyChainImpactFanOut.(supplyfanout.SupplyChainImpactFanOutStore)
	if !ok {
		t.Fatalf("SupplyChainImpactFanOut = %T, want supplyfanout.SupplyChainImpactFanOutStore", scHandlers.SupplyChainImpactFanOut)
	}
	if store.LeaseOwner != reducerWorkQueueLeaseOwner {
		t.Fatalf("fan-out lease owner = %q, want the work queue's %q", store.LeaseOwner, reducerWorkQueueLeaseOwner)
	}
	if store.Beginner == nil || store.DB == nil {
		t.Fatal("fan-out store is missing its beginner or database")
	}
	// Without a beginner the writer is nil and so is the fan-out: the domain is
	// not registered at all.
	bare := handlers.BuildSupplyChainSecurityHandlers(nil, factstore.FactStore{}, nil, appgraph.EndpointPresenceWirings{}, nil)
	if bare.SupplyChainImpactWriter != nil || bare.SupplyChainImpactFanOut != nil {
		t.Fatal("a database without a beginner must leave both the writer and the fan-out nil")
	}
}

// TestSupplyChainImpactLoadsClaimsAndFanOutShareOneHandle is the #10972 D4b
// precondition. The two-read in-flight narrowing is sound only when the impact
// pass's evidence loads, its writer, the queue's claims, and the fan-out's
// claim reads all run on one primary: a claim seen by one read is then visible
// to every later read. This drives the real buildReducerService with a read
// replica configured (ESHU_POSTGRES_READ_DSN, standby topology, lsn-fenced
// routing) and asserts every one of those components holds the single primary
// database handle the entrypoint passed in.
func TestSupplyChainImpactLoadsClaimsAndFanOutShareOneHandle(t *testing.T) {
	t.Parallel()

	database := &supplyChainReadinessWiringDB{}
	replica := map[string]string{
		"ESHU_POSTGRES_READ_DSN":      "postgres://replica.invalid:1/eshu?sslmode=disable",
		"ESHU_POSTGRES_READ_TOPOLOGY": "standby",
		"ESHU_POSTGRES_READ_ROUTING":  "lsn-fenced",
	}
	service, err := buildReducerService(
		context.Background(), database, stubGraphExecutor{}, stubCypherExecutor{},
		intentsstore.NewSharedIntentStore(database), stubCypherReader{}, stubCypherReader{},
		obligationConsumerDisabledGetenv(func(key string) string { return replica[key] }), nil, nil, nil, nil,
	)
	if err != nil {
		t.Fatalf("buildReducerService() error = %v", err)
	}
	want := reflect.ValueOf(database).Pointer()
	handler := supplyChainImpactRegisteredHandler(t, service)

	for name, got := range map[string]reflect.Value{
		"impact fact loader":         wiringField(t, wiringField(t, handler, "FactLoader"), "database"),
		"authorized evidence loader": wiringField(t, wiringField(t, handler, "AuthorizedEvidenceLoader"), "database"),
		"impact writer":              wiringField(t, wiringField(t, wiringField(t, handler, "Writer"), "DB"), "Beginner"),
		"fan-out store reads":        wiringField(t, wiringField(t, handler, "FanOut"), "Beginner"),
		"fan-out store statements":   wiringField(t, wiringField(t, handler, "FanOut"), "DB"),
		"asset dirty triggers":       wiringField(t, wiringField(t, handler, "AssetDirtyTriggers"), "DB"),
		"catalog asset index":        wiringField(t, wiringField(t, handler, "CatalogAssetIndex"), "DB"),
		"group projection queue":     wiringField(t, wiringField(t, wiringField(t, handler, "GroupProjectionEnqueuer"), "queue"), "database"),
		"work queue claims":          wiringField(t, reflect.ValueOf(service.WorkSource), "database"),
	} {
		if wiringHandle(t, name, got) != want {
			t.Errorf("%s does not hold the entrypoint's database handle", name)
		}
	}
	assetTriggers := wiringField(t, handler, "AssetDirtyTriggers")
	if assetTriggers.IsNil() {
		t.Fatal("SupplyChainImpactHandler.AssetDirtyTriggers is nil after buildReducerService")
	}
	if gotType, wantType := assetTriggers.Elem().Type(), reflect.TypeOf(supplyfanout.SupplyChainImpactAssetDirtyTriggerStore{}); gotType != wantType {
		t.Fatalf("AssetDirtyTriggers = %s, want %s", gotType, wantType)
	}
	port := wiringField(t, handler, "FanOut").Elem()
	if !port.Type().Implements(reflect.TypeOf((*supplychaincore.InFlightClaimReader)(nil)).Elem()) {
		t.Fatalf("fan-out port %s does not serve the claim reads", port.Type())
	}
}

// supplyChainImpactRegisteredHandler walks the service's executor chain to the
// reducer runtime and returns the registered supply_chain_impact handler as a
// read-only reflected value (the registry is unexported).
func supplyChainImpactRegisteredHandler(t *testing.T, service engine.Service) reflect.Value {
	t.Helper()
	executor := service.Executor
	for {
		unwrapped := unwrapTestExecutor(executor)
		if unwrapped == executor {
			break
		}
		executor = unwrapped
	}
	runtime, ok := executor.(*engine.Runtime)
	if !ok {
		t.Fatalf("service.Executor chain reaches %T, want *reducer.Runtime", executor)
	}
	defs := reflect.ValueOf(runtime).Elem().FieldByName("registry").FieldByName("defs")
	def := defs.MapIndex(reflect.ValueOf(reducer.DomainSupplyChainImpact))
	if !def.IsValid() {
		t.Fatal("supply_chain_impact is not registered")
	}
	handler := def.FieldByName("Handler").Elem()
	if handler.Type() != reflect.TypeOf(supplychaincore.SupplyChainImpactHandler{}) {
		t.Fatalf("registered handler is %s, want supplychaincore.SupplyChainImpactHandler", handler.Type())
	}
	return handler
}

// wiringField returns the named field of v after unwrapping interfaces and pointers.
func wiringField(t *testing.T, v reflect.Value, name string) reflect.Value {
	t.Helper()
	for v.IsValid() && (v.Kind() == reflect.Interface || v.Kind() == reflect.Pointer) {
		if v.IsNil() {
			t.Fatalf("nil %s before field %q", v.Type(), name)
		}
		v = v.Elem()
	}
	if !v.IsValid() || v.Kind() != reflect.Struct {
		t.Fatalf("cannot read field %q of %v", name, v)
	}
	f := v.FieldByName(name)
	if !f.IsValid() {
		t.Fatalf("%s has no field %q", v.Type(), name)
	}
	return f
}

// wiringHandle returns the address of the database handle v holds: an interface
// whose dynamic value is the fake database pointer.
func wiringHandle(t *testing.T, name string, v reflect.Value) uintptr {
	t.Helper()
	for v.Kind() == reflect.Interface {
		if v.IsNil() {
			t.Fatalf("%s: nil handle", name)
		}
		v = v.Elem()
	}
	if v.Kind() != reflect.Pointer {
		t.Fatalf("%s: handle is %s, want a pointer", name, v.Type())
	}
	return v.Pointer()
}
