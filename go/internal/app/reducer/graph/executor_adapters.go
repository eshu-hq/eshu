// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graph

import (
	"context"
	"fmt"
	"log/slog"

	contractwrite "github.com/eshu-hq/eshu/go/internal/contract/graph/write"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	"github.com/eshu-hq/eshu/go/internal/reducer/workload/legacy/retire"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// The legacy workload retirement handler type-asserts the reducer's Cypher
// executor to retire.Writer at startup. Pin that at compile time so a signature
// change fails the build instead of silently disabling execute (it would answer
// 503 at runtime).
var _ retire.Writer = reducerCypherExecutor{}

// CypherRunner is the narrow interface shared by both executor adapters.
type CypherRunner interface {
	RunCypher(ctx context.Context, cypher string, params map[string]any) error
	RunCypherGroup(ctx context.Context, stmts []sourcecypher.Statement) error
}

// cypherCountedWriteRunner is the optional capability a cypherRunner can add
// to execute mutating statements that report sourcecypher.MatchedCountColumn
// (#10938). It is intentionally NOT folded into cypherRunner: widening
// cypherRunner would force every fake and adapter that only ever writes
// without reading counts to implement a read primitive it has no use for.
// neo4jSessionRunner (neo4j_wiring.go) implements this interface by
// collecting the statement's RETURN row, so the counted-write seam is real
// in production on both Bolt-speaking backends.
type cypherCountedWriteRunner interface {
	RunCypherCountedWrite(ctx context.Context, cypher string, params map[string]any) (int64, error)
	RunCypherCountedWriteGroup(ctx context.Context, stmts []sourcecypher.Statement) ([]int64, error)
}

// cypherProber is the narrow read-only capability
// cypherRunnerStatementExecutor.ExecuteProbe needs from its wrapped runner
// (#5998 rationale retract probe guard). It is intentionally NOT folded into
// cypherRunner: widening cypherRunner would force every fake and adapter that
// only ever writes (never probes) to implement a read primitive it has no use
// for. neo4jSessionRunner (neo4j_wiring.go) already satisfies this interface
// via QueryCypherExists, built for the pre-existing node.Checker
// pre-flight check, so no new session-layer code is needed -- only the
// adapter-layer forward below.
type cypherProber interface {
	QueryCypherExists(ctx context.Context, cypher string, params map[string]any) (bool, error)
}

// reducerNeo4jExecutor adapts a cypherRunner to the sourcecypher.Executor
// interface used by EdgeWriter. retry is a PERSISTENT
// *sourcecypher.RetryingExecutor constructed once at startup (see
// newReducerNeo4jExecutor / openReducerNeo4jAdapters) -- not rebuilt per
// call the way the now-removed executeReducerCypherWithRetry did. This
// hoist (#5048) is what lets go/cmd/reducer's ifafaultinjection-tagged
// wrapIfaFaultExecutor arm a below-the-seam fault decorator on retry.Inner:
// arming a fresh, per-call RetryingExecutor would have had nothing to reach.
type reducerNeo4jExecutor struct {
	session CypherRunner
	retry   *sourcecypher.RetryingExecutor
}

// RetryingExecutorFrom unwraps an optional InstrumentedExecutor and returns
// the reducer's persistent *sourcecypher.RetryingExecutor when inner is a
// reducerNeo4jExecutor, or nil otherwise. Used by the ifafaultinjection build
// to arm a below-the-seam fault decorator on retry.Inner (#5048).
func RetryingExecutorFrom(inner sourcecypher.Executor) *sourcecypher.RetryingExecutor {
	target := inner
	if instrumented, ok := target.(*sourcecypher.InstrumentedExecutor); ok {
		target = instrumented.Inner
	}
	rne, ok := target.(reducerNeo4jExecutor)
	if !ok {
		return nil
	}
	return rne.retry
}

// reducerNeo4jExecutor carries the #10938 counted-write seam: without these
// forwards the whole production chain bottoms out here and every code-call
// batch fails closed, so a future edit that removes one fails the build
// (see the compile-time assertions below) rather than silently wedging the
// lane. RetryingExecutor owns all retries; each forward is one inner call.
var _ sourcecypher.CountedWriteExecutor = reducerNeo4jExecutor{}

var _ sourcecypher.CountedWriteGroupExecutor = reducerNeo4jExecutor{}

// newReducerNeo4jExecutor builds a reducerNeo4jExecutor around session with
// its own persistent RetryingExecutor. instruments may be nil (no retry
// counter recorded, matching the pre-#5048 default -- see the doc on
// openReducerNeo4jAdapters for why that default silently dropped
// Neo4jDeadlockRetries and is now wired here).
func NewReducerNeo4jExecutor(session CypherRunner, instruments *telemetry.Instruments) reducerNeo4jExecutor {
	return reducerNeo4jExecutor{
		session: session,
		retry: &sourcecypher.RetryingExecutor{
			Inner:       cypherRunnerStatementExecutor{runner: session},
			Instruments: instruments,
		},
	}
}

func (e reducerNeo4jExecutor) Execute(ctx context.Context, stmt sourcecypher.Statement) error {
	return e.retry.Execute(ctx, stmt)
}

// ExecuteGroup runs all statements in one graph transaction through the same
// persistent retry seam as Execute. RetryingExecutor may repeat an atomic group
// after a retryable immediate transient/connectivity failure. A commit-ambiguous
// failure is not retried in place by RetryingExecutor. The still-pending
// repo-dependency acceptance unit may be replayed later after backoff; its
// source-scoped retract and deterministic MERGE upserts are idempotent.
// Malformed connectivity failures become safe terminal errors. Commit-time
// UNIQUE retry is narrower and requires every statement to be MERGE-shaped.
func (e reducerNeo4jExecutor) ExecuteGroup(ctx context.Context, stmts []sourcecypher.Statement) error {
	return e.retry.ExecuteGroup(ctx, stmts)
}

// ExecuteProbe forwards to the same persistent RetryingExecutor object as
// Execute and ExecuteGroup (#5998) -- the same object matters because the
// ifafaultinjection build swaps retry.Inner, though that seam deliberately
// does not retry probes (see RetryingExecutor.ExecuteProbe). Without this forward, the reducer's real executor
// chain never satisfies sourcecypher.ProbeExecutor at this layer: every
// wrapper above it (the backpressure gates, RetryingExecutor itself) already
// forwards the capability when present, but reducerNeo4jExecutor is the
// production Executor buildReducerService actually constructs, so a missing
// forward here makes the whole probe guard permanently report "unsupported"
// and silently fall back to the unconditional DELETE it exists to skip.
func (e reducerNeo4jExecutor) ExecuteProbe(ctx context.Context, stmt sourcecypher.Statement) (bool, error) {
	return e.retry.ExecuteProbe(ctx, stmt)
}

// ExecuteCountedWrite forwards to the same persistent RetryingExecutor
// object as Execute and ExecuteGroup (#10938) -- same object, same reason:
// the counted-write seam must survive from EdgeWriter down to the session
// runner, and reducerNeo4jExecutor is the layer where the production chain
// would otherwise bottom out with ErrCountedWriteUnsupported and wedge every
// code-call batch in retry-then-dead-letter. RetryingExecutor owns retries;
// a runner without the seam fails closed there (never silent completion).
func (e reducerNeo4jExecutor) ExecuteCountedWrite(ctx context.Context, stmt sourcecypher.Statement) (int64, error) {
	return e.retry.ExecuteCountedWrite(ctx, stmt)
}

// ExecuteCountedWriteGroup forwards to the same persistent RetryingExecutor
// object (#10938), same rationale as ExecuteCountedWrite: the group path is
// the one executeCodeCallCountedStatements prefers, and the counts align
// with stmts only when the whole group commits, which is exactly what the
// retry seam guarantees.
func (e reducerNeo4jExecutor) ExecuteCountedWriteGroup(ctx context.Context, stmts []sourcecypher.Statement) ([]int64, error) {
	return e.retry.ExecuteCountedWriteGroup(ctx, stmts)
}

// reducerCypherExecutor adapts a cypherRunner to the contractwrite.Executor
// interface used by WorkloadMaterializer. retry is a PERSISTENT
// *sourcecypher.RetryingExecutor constructed once at startup; see
// reducerNeo4jExecutor's doc for why persistence matters (#5048).
type reducerCypherExecutor struct {
	retry *sourcecypher.RetryingExecutor
}

// newReducerCypherExecutor builds a reducerCypherExecutor around session
// with its own persistent RetryingExecutor. instruments may be nil.
func NewReducerCypherExecutor(session CypherRunner, instruments *telemetry.Instruments) reducerCypherExecutor {
	return reducerCypherExecutor{
		retry: &sourcecypher.RetryingExecutor{
			Inner:       cypherRunnerStatementExecutor{runner: session},
			Instruments: instruments,
		},
	}
}

// newProbedWorkloadMaterializer builds the workload materializer with the
// deployment-source target probe (#6184) wired through the same executor the
// materializer writes through. The backpressure gate forwards the probe when
// the wrapped chain supports it; a probe failure fails the pass closed with a
// retryable, budget-counting error (#6759), never an unverified write.
func NewProbedWorkloadMaterializer(exec contractwrite.Executor, logger *slog.Logger, instruments *telemetry.Instruments, siblingLookup reducer.WorkloadSiblingLookup) *reducer.WorkloadMaterializer {
	m := reducer.NewWorkloadMaterializer(exec)
	m.SiblingLookup = siblingLookup
	if prober, ok := exec.(reducer.GraphExistenceProber); ok {
		m.DeploymentSourceProber = prober
		m.Logger = logger
		m.Instruments = instruments
	}
	return m
}

// ExecuteCypher runs one materializer statement. This chain has no
// sourcecypher.InstrumentedExecutor, so it applies the schema-derived
// oversized-index-key guard itself (#7058) before the retry seam.
func (e reducerCypherExecutor) ExecuteCypher(ctx context.Context, cypher string, params map[string]any) error {
	stmt, skip := sourcecypher.GuardStatementIndexKeys(ctx, sourcecypher.Statement{
		Operation:  sourcecypher.OperationCanonicalUpsert,
		Cypher:     cypher,
		Parameters: params,
	}, e.retry.Instruments)
	if skip {
		return nil
	}
	return e.retry.Execute(ctx, stmt)
}

// Execute runs one contract statement for the Layer 0 materializer path.
func (e reducerCypherExecutor) Execute(ctx context.Context, stmt contractwrite.Statement) error {
	guarded, skip := sourcecypher.GuardStatementIndexKeys(ctx, sourcecypher.Statement(stmt), e.retry.Instruments)
	if skip {
		return nil
	}
	return e.retry.Execute(ctx, guarded)
}

// ExecuteGroup runs contract statements in one graph transaction. Like
// Execute it applies the schema-derived oversized-index-key guard itself
// (#7058) before the retry seam: sourcecypher.Statement aliases
// contractwrite.Statement, so the group needs no copy, only the guard sweep
// and the all-skipped early return.
func (e reducerCypherExecutor) ExecuteGroup(ctx context.Context, stmts []contractwrite.Statement) error {
	group := sourcecypher.GuardStatementsIndexKeys(ctx, stmts, e.retry.Instruments)
	if len(group) == 0 {
		return nil
	}
	return e.retry.ExecuteGroup(ctx, group)
}

// ExecuteProbe forwards the contract probe to the same persistent
// RetryingExecutor as Execute and ExecuteGroup, so the materializer chain
// satisfies contractwrite.ProbeExecutor wherever the inner supports it.
func (e reducerCypherExecutor) ExecuteProbe(ctx context.Context, stmt contractwrite.Statement) (bool, error) {
	return e.retry.ExecuteProbe(ctx, sourcecypher.Statement(stmt))
}

// ExecuteCypherCountingRelationshipDeletes runs one statement exactly as
// ExecuteCypher does and returns the relationships its committed attempts
// deleted, read from the Bolt write summary the runner reports through
// sourcecypher.ReportWriteCounts. It satisfies retract.CountingExecutor
// (internal/reducer/workload/retract) so the #7285 stale
// repository-edge retract can record what it removed. Every counter entry is
// forwarded to a collector already on ctx, so an outer collector still sees
// the statement.
func (e reducerCypherExecutor) ExecuteCypherCountingRelationshipDeletes(
	ctx context.Context,
	cypher string,
	params map[string]any,
) (int64, error) {
	outer := sourcecypher.WriteCountsCollectorFromContext(ctx)
	collector := sourcecypher.NewWriteCountsCollector()
	err := e.ExecuteCypher(sourcecypher.WithWriteCountsCollector(ctx, collector), cypher, params)
	var deleted int64
	for _, entry := range collector.Entries() {
		deleted += entry.Counters.RelationshipsDeleted
		outer.Add(entry)
	}
	return deleted, err
}

// ExecuteCypherCountingNodeDeletes runs one statement exactly as ExecuteCypher
// does, through the persistent retrying executor, and returns the nodes its
// committed attempts deleted, read from the Bolt write summary the runner
// reports through sourcecypher.ReportWriteCounts. It satisfies retire.Writer
// (internal/reducer/workload/legacy/retire) so the legacy Workload retirement
// can report what it removed. Every counter entry is forwarded to a collector
// already on ctx, so an outer collector still sees the statement.
func (e reducerCypherExecutor) ExecuteCypherCountingNodeDeletes(
	ctx context.Context,
	cypher string,
	params map[string]any,
) (int64, error) {
	outer := sourcecypher.WriteCountsCollectorFromContext(ctx)
	collector := sourcecypher.NewWriteCountsCollector()
	err := e.ExecuteCypher(sourcecypher.WithWriteCountsCollector(ctx, collector), cypher, params)
	var deleted int64
	for _, entry := range collector.Entries() {
		deleted += entry.Counters.NodesDeleted
		outer.Add(entry)
	}
	return deleted, err
}

// ProbeGraphExists forwards the deployment-source target probe (#6184) to
// the same persistent RetryingExecutor as ExecuteCypher, satisfying
// reducer.GraphExistenceProber. Like reducerNeo4jExecutor.ExecuteProbe above,
// the forward is what makes the capability real in production: without it the
// materializer's assertion misses and the guard silently stays legacy.
func (e reducerCypherExecutor) ProbeGraphExists(ctx context.Context, cypher string, params map[string]any) (bool, error) {
	return e.retry.ExecuteProbe(ctx, sourcecypher.Statement{
		Operation:  sourcecypher.OperationCanonicalProbe,
		Cypher:     cypher,
		Parameters: params,
	})
}

// ExecuteCypherGroup runs materializer statements in one graph transaction.
// It delegates to ExecuteGroup, the single guarded group path (#7058).
func (e reducerCypherExecutor) ExecuteCypherGroup(
	ctx context.Context,
	statements []contractwrite.Statement,
) error {
	return e.ExecuteGroup(ctx, statements)
}

// cypherRunnerStatementExecutor adapts a cypherRunner's RunCypher method to
// sourcecypher.Executor. It is the value both reducerNeo4jExecutor and
// reducerCypherExecutor install as their persistent RetryingExecutor's Inner
// (see newReducerNeo4jExecutor / newReducerCypherExecutor), and the exact
// seam go/cmd/reducer's ifafaultinjection-tagged wrapIfaFaultExecutor
// replaces with an armed decorator for the executor-retry fault lane
// (#5048): RetryingExecutor.Execute calls retry.Inner.Execute on every
// attempt, so swapping retry.Inner is how a scripted fault reaches the
// retry loop from below rather than short-circuiting above it.
type cypherRunnerStatementExecutor struct {
	runner CypherRunner
}

func (e cypherRunnerStatementExecutor) Execute(ctx context.Context, stmt sourcecypher.Statement) error {
	return e.runner.RunCypher(ctx, stmt.Cypher, stmt.Parameters)
}

func (e cypherRunnerStatementExecutor) ExecuteGroup(ctx context.Context, stmts []sourcecypher.Statement) error {
	return e.runner.RunCypherGroup(ctx, stmts)
}

// ExecuteProbe type-asserts the wrapped runner against cypherProber and, when
// supported, delegates to QueryCypherExists (#5998). cypherRunner itself has
// no read primitive (see cypherProber's doc comment for why it stays
// separate), so this is the one seam that must type-assert rather than call
// through an interface method directly. When the runner does not implement
// cypherProber, this returns an error rather than a bare "not found" -- the
// caller's fail-safe guard (RetractEdges' probe-then-delete guard) MUST run
// the paired DELETE unconditionally on an unknown answer, never skip it.
func (e cypherRunnerStatementExecutor) ExecuteProbe(ctx context.Context, stmt sourcecypher.Statement) (bool, error) {
	prober, ok := e.runner.(cypherProber)
	if !ok {
		return false, fmt.Errorf("cypher runner %T does not support ExecuteProbe (no QueryCypherExists)", e.runner)
	}
	return prober.QueryCypherExists(ctx, stmt.Cypher, stmt.Parameters)
}

// ExecuteCountedWrite type-asserts the wrapped runner against
// cypherCountedWriteRunner and, when supported, delegates to
// RunCypherCountedWrite (#10938). When the runner lacks the capability this
// fails closed with an unsupported error the code-call writer maps to a
// counting error — an unverified batch never completes silently.
func (e cypherRunnerStatementExecutor) ExecuteCountedWrite(ctx context.Context, stmt sourcecypher.Statement) (int64, error) {
	cw, ok := e.runner.(cypherCountedWriteRunner)
	if !ok {
		return 0, fmt.Errorf("cypher runner %T does not support counted writes: %w", e.runner, sourcecypher.ErrCountedWriteUnsupported)
	}
	return cw.RunCypherCountedWrite(ctx, stmt.Cypher, stmt.Parameters)
}

// ExecuteCountedWriteGroup type-asserts the wrapped runner against
// cypherCountedWriteRunner and, when supported, delegates to
// RunCypherCountedWriteGroup (#10938), with the same fail-closed mapping as
// ExecuteCountedWrite.
func (e cypherRunnerStatementExecutor) ExecuteCountedWriteGroup(ctx context.Context, stmts []sourcecypher.Statement) ([]int64, error) {
	cw, ok := e.runner.(cypherCountedWriteRunner)
	if !ok {
		return nil, fmt.Errorf("cypher runner %T does not support counted writes: %w", e.runner, sourcecypher.ErrCountedWriteUnsupported)
	}
	return cw.RunCypherCountedWriteGroup(ctx, stmts)
}
