// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graph

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"

	contractwrite "github.com/eshu-hq/eshu/go/internal/contract/graph/write"

	"github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/model"
	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/orphan"
	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/retire"
	"github.com/eshu-hq/eshu/go/internal/reducer/retirement/graphadapter"
	retirementrunner "github.com/eshu-hq/eshu/go/internal/reducer/retirement/runner"
	runtimecfg "github.com/eshu-hq/eshu/go/internal/runtime"
	"github.com/eshu-hq/eshu/go/internal/telemetry"

	"github.com/eshu-hq/eshu/go/internal/graph/readport"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloud"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	edgewriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer"
	cypherretirement "github.com/eshu-hq/eshu/go/internal/storage/cypher/retirement"
	sweeporphan "github.com/eshu-hq/eshu/go/internal/storage/cypher/sweep/orphan"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	taintstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/code/taint"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	pgretirement "github.com/eshu-hq/eshu/go/internal/storage/postgres/retirement"
	retirementstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/retirement/store"
)

// deployableUnitGapPostgres is the #8316 Postgres seam the sweep cycle uses
// after the graph commit: push-invalidate the fingerprint rows of swept
// repositories. *postgres.RelationshipStore is the production
// implementation. A nil seam disables the push invalidation, leaving the
// sweep exactly as before. Gap reconciliation lives in the bootstrap-index
// maintenance pass, never here: any sweep-cycle statement against
// admission_decisions parks a second waiter behind the fault-injection kill
// cell's exclusive lock, which its exact-equality census can never align
// (#8371).
type deployableUnitGapPostgres interface {
	InvalidateDeployableUnitReopenFingerprintsForRepos(ctx context.Context, repoIDs []string) (int64, error)
}

type graphOrphanSweeper struct {
	store        *sweeporphan.OrphanSweepStore
	fingerprints deployableUnitGapPostgres
}

// OrphanSweepRunnerFor constructs the graph orphan-node sweep runner when
// enabled by cfg, or returns nil when disabled.
func OrphanSweepRunnerFor(
	executor sourcecypher.Executor,
	reader readport.GraphQuery,
	leaseManager model.PartitionLeaseManager,
	cfg OrphanSweepConfig,
	fingerprints deployableUnitGapPostgres,
) *orphan.Runner {
	if !cfg.Enabled {
		return nil
	}
	store := sweeporphan.NewOrphanSweepStore(executor, reader)
	store.CountLimit = cfg.Runner.Policy.CountLimit
	return &orphan.Runner{
		Sweeper:      graphOrphanSweeper{store: store, fingerprints: fingerprints},
		LeaseManager: leaseManager,
		Config:       cfg.Runner,
	}
}

func (s graphOrphanSweeper) SweepOrphanNodes(
	ctx context.Context,
	policy orphan.Policy,
) (orphan.Result, error) {
	result, err := s.store.SweepOrphanNodes(ctx, sweeporphan.OrphanSweepPolicy{
		OrphanTTL:  policy.OrphanTTL,
		BatchLimit: policy.BatchLimit,
		CountLimit: policy.CountLimit,
		Labels:     policy.Labels,
	})
	if err != nil {
		return orphan.Result{}, err
	}
	out := orphan.Result{
		Counts:   result.Counts,
		Marked:   result.Marked,
		Deleted:  result.Deleted,
		Skipped:  result.Skipped,
		Duration: result.Duration,
	}
	if s.fingerprints == nil {
		return out, nil
	}
	// Push invalidation (#8316): the Repository nodes the cycle just
	// deleted lost every incident edge, so the fingerprint rows whose
	// repo_ids contain them go now, under the same sweep lease.
	if len(result.DeletedRepositoryIDs) > 0 {
		deleted, err := s.fingerprints.InvalidateDeployableUnitReopenFingerprintsForRepos(ctx, result.DeletedRepositoryIDs)
		if err != nil {
			return orphan.Result{}, fmt.Errorf("invalidate deployable unit reopen fingerprints for swept repositories: %w", err)
		}
		out.InvalidatedFingerprints += deleted
	}
	return out, nil
}

func (s graphOrphanSweeper) GraphOrphanNodeCounts(ctx context.Context) (map[string]int64, error) {
	return s.store.GraphOrphanNodeCounts(ctx)
}

type scopeRetireWriteRowsRunner interface {
	RunCypherWriteRows(ctx context.Context, cypher string, params map[string]any) ([]map[string]any, error)
}

type scopeRetireCypherAdapter struct {
	runner scopeRetireWriteRowsRunner
}

func (a scopeRetireCypherAdapter) Run(ctx context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	return a.runner.RunCypherWriteRows(ctx, cypher, params)
}

type neo4jScopeRetractor struct {
	runner scopeRetireWriteRowsRunner
}

func (r neo4jScopeRetractor) RetractScope(
	ctx context.Context,
	scopeID string,
	batchSize int,
) (retire.GraphResult, error) {
	res, err := cypherretirement.RetractStandaloneScope(ctx, scopeRetireCypherAdapter(r), scopeID, batchSize)
	if err != nil {
		return retire.GraphResult{}, err
	}
	return retire.GraphResult{
		RelationshipsDeleted: res.RelationshipsDeleted,
		NodesDeleted:         res.NodesDeleted,
		NodesDemoted:         res.NodesDemoted,
		StepCursor:           res.StepCursor,
	}, nil
}

type pgScopeRetireStoreAdapter struct {
	store postgres.ScopeRetirementStore
}

func (a pgScopeRetireStoreAdapter) ClaimNextPending(
	ctx context.Context,
	leaseOwner string,
	leaseTTL time.Duration,
) (*retire.PendingRetirement, error) {
	rec, err := a.store.ClaimNextPending(ctx, leaseOwner, leaseTTL)
	if err != nil || rec == nil {
		return nil, err
	}
	return &retire.PendingRetirement{
		RetirementID:  rec.RetirementID,
		ScopeID:       rec.ScopeID,
		ScopeIDHash:   rec.ScopeIDHash,
		CollectorKind: rec.CollectorKind,
		AttemptCount:  rec.AttemptCount,
	}, nil
}

func (a pgScopeRetireStoreAdapter) RecordGraphRetracted(
	ctx context.Context,
	retirementID, leaseOwner string,
	nodesDeleted, relsDeleted int64,
	cursor string,
) error {
	return a.store.RecordGraphRetracted(ctx, retirementID, leaseOwner, nodesDeleted, relsDeleted, cursor)
}

func (a pgScopeRetireStoreAdapter) PurgeStandaloneScope(
	ctx context.Context,
	retirementID, leaseOwner string,
) (retire.PurgeResult, error) {
	rec, err := a.store.PurgeStandaloneScope(ctx, retirementID, leaseOwner)
	if err != nil {
		if errors.Is(err, postgres.ErrScopeRetirementLiveWorkAdmitted) {
			return retire.PurgeResult{}, fmt.Errorf("%w: %w", retire.ErrLiveWorkAdmitted, err)
		}
		return retire.PurgeResult{}, err
	}
	return retire.PurgeResult{RowsDeleted: rec.RowsDeleted}, nil
}

func (a pgScopeRetireStoreAdapter) ScheduleRetry(
	ctx context.Context,
	retirementID, leaseOwner, errorClass string,
	backoff time.Duration,
) error {
	return a.store.ScheduleRetry(ctx, retirementID, leaseOwner, errorClass, backoff)
}

// ScopeRetirementRunnerFor constructs the standalone scope retirement runner
// when database supports transactions and graphWriteCandidate implements
// write-row Cypher execution.
func ScopeRetirementRunnerFor(
	database db.ExecQueryer,
	graphWriteCandidate any,
	gate retire.MaintenanceGate,
	logger *slog.Logger,
) *retire.Runner {
	beginner, ok := database.(db.Beginner)
	if !ok {
		return nil
	}
	wr, ok := graphWriteCandidate.(scopeRetireWriteRowsRunner)
	if !ok || wr == nil {
		if logger != nil {
			logger.Warn("standalone scope retirement runner disabled: graph write backend does not implement RunCypherWriteRows")
		}
		return nil
	}
	retractor := neo4jScopeRetractor{runner: wr}
	hostname, _ := os.Hostname()
	if hostname == "" {
		hostname = "reducer"
	}
	return &retire.Runner{
		Store:          pgScopeRetireStoreAdapter{store: postgres.NewScopeRetirementStore(database, beginner)},
		GraphRetractor: retractor,
		Config: retire.Config{
			LeaseOwner: fmt.Sprintf("scope-retire-runner:%s:%d", hostname, os.Getpid()),
		},
		Gate:   gate,
		Logger: logger,
	}
}

// repositoryRetirementRunnerEnabledEnv gates the repository retirement
// runner (#10822 S1). Registered in go/internal/env/registry/entries.go;
// keep the two in lockstep.
const repositoryRetirementRunnerEnabledEnv = "ESHU_REPOSITORY_RETIREMENT_RUNNER_ENABLED"

// loadRepositoryRetirementRunnerEnabled reads the runner switch (default
// true after the #10822 S5 cutover). A value that does not parse stops
// startup with an error naming the variable.
func loadRepositoryRetirementRunnerEnabled(getenv func(string) string) (bool, error) {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	raw := strings.TrimSpace(getenv(repositoryRetirementRunnerEnabledEnv))
	if raw == "" {
		return true, nil
	}
	enabled, err := strconv.ParseBool(raw)
	if err != nil {
		return false, fmt.Errorf("%s=%q: want a strconv.ParseBool value (true/false, 1/0, t/f spellings)",
			repositoryRetirementRunnerEnabledEnv, raw)
	}
	return enabled, nil
}

// repositoryRetirementGraphDepsFor assembles the graph writers the
// retirement graph stages drive. It builds nothing while the runner
// switch is off, so the default deployment stays free of the extra
// writer construction. The semantic writer is a fresh UNFENCED
// instance: the retirement retract writes no generation, so the
// generation-freshness fence the projection writer carries would only
// refuse a repo whose scopes are mid-purge.
func RepositoryRetirementGraphDepsFor(
	getenv func(string) string,
	database db.ExecQueryer,
	edgeWriter *edgewriter.EdgeWriter,
	executor sourcecypher.Executor,
	reader readport.GraphQuery,
	graphWriters CanonicalWriters,
	cypherExec contractwrite.Executor,
	semanticExecutor sourcecypher.Executor,
	graphBackend runtimecfg.GraphBackend,
	sharedEvidence string,
) (graphadapter.Deps, error) {
	enabled, err := loadRepositoryRetirementRunnerEnabled(getenv)
	if err != nil {
		return graphadapter.Deps{}, err
	}
	if !enabled {
		return graphadapter.Deps{}, nil
	}
	semanticWriter, err := SemanticEntityWriterForBackend(
		semanticExecutor, Neo4jBatchSize(getenv), nil)
	if err != nil {
		return graphadapter.Deps{}, fmt.Errorf("build retirement semantic entity writer: %w", err)
	}
	taintLedger := taintstore.NewCodeTaintEvidenceProjectedNodeStore(database)
	return graphadapter.Deps{
		EdgeWriter:         edgeWriter,
		Executor:           executor,
		Reader:             reader,
		SemanticWriter:     semanticWriter,
		TaintWriter:        graphWriters.CodeTaintEvidence,
		TaintLedger:        taintLedger,
		RuntimeDeclaration: graphWriters.RuntimeDeclaration,
		IncidentRouting:    graphWriters.IncidentRoutingEvidence,
		Provenance:         graphWriters.ProvenanceEdge,
		Platform:           cloud.NewInfrastructurePlatformMaterializer(cypherExec),
		SharedEvidence:     sharedEvidence,
	}, nil
}

// retirementClaimedPurger adapts the storage purger to the runner's
// purge seam: the runner package stays a leaf and never imports the
// parent postgres package.
type retirementClaimedPurger struct {
	purger retirementstore.RetirementPurger
}

func (a retirementClaimedPurger) PurgeClaimedRetirement(
	ctx context.Context, req retirementrunner.ClaimedPurgeRequest,
) (retirementrunner.ClaimedPurgeResult, error) {
	result, err := a.purger.PurgeClaimedRetirement(ctx, retirementstore.ClaimedPurgeRequest{
		RetirementID: req.RetirementID,
		LeaseOwner:   req.LeaseOwner,
		LeaseEpoch:   req.LeaseEpoch,
		ClaimUntil:   req.ClaimUntil,
	})
	if err != nil {
		return retirementrunner.ClaimedPurgeResult{}, err
	}
	out := retirementrunner.ClaimedPurgeResult{
		Completed:            result.Completed,
		GenerationsPurged:    result.GenerationsPurged,
		ScopesDeleted:        result.ScopesDeleted,
		TaintNodesPruned:     result.RowsDeleted["code_taint_evidence_projected_node"],
		InterprocEdgesPruned: result.RowsDeleted["code_interproc_projected_edge"],
		RowsDeleted:          result.RowsDeleted,
	}
	if result.Blocked != nil {
		out.BlockedReason = result.Blocked.Reason
		out.BlockedDetail = result.Blocked.Detail
		out.BlockingStatuses = result.Blocked.Statuses
		// A blocked attempt wrote nothing: report no prune ledger for it.
		out.TaintNodesPruned = 0
		out.InterprocEdgesPruned = 0
		out.RowsDeleted = nil
	}
	return out, nil
}

// repositoryRetirementRunnerFor builds the retirement runner over the
// claim store when the switch is on, and nil (no SQL issued) when it is
// off. Slice S4 wires [quiesce (2q), barrier (2b/2b'), graph retract
// (2c), census (2z), purge/finalize (2e)] plus the deterministic graph
// plan hash; the purge stage runs the lease-guarded single-transaction
// purge behind the takeover safety window and completes the tombstone.
// The switch defaults on after S5; set false only to pause claims.
func RepositoryRetirementRunnerFor(
	getenv func(string) string,
	database db.ExecQueryer,
	graphDeps graphadapter.Deps,
	instruments *telemetry.Instruments,
	gate retirementrunner.MaintenanceGate,
	logger *slog.Logger,
) (*retirementrunner.Runner, error) {
	enabled, err := loadRepositoryRetirementRunnerEnabled(getenv)
	if err != nil {
		return nil, err
	}
	if !enabled {
		return nil, nil
	}
	hostname, _ := os.Hostname()
	if hostname == "" {
		hostname = "reducer"
	}
	store := pgretirement.NewStore(database)
	barrierStore := retirementstore.NewRetirementBarrierStore(database)
	graphPort := graphadapter.New(graphDeps)
	beginner, ok := database.(db.Beginner)
	if !ok {
		return nil, fmt.Errorf("repository retirement runner purge stage requires a transactional database (db.Beginner)")
	}
	purger := retirementstore.NewRetirementPurger(database, beginner)
	purger.Instruments = instruments
	purger.Options.Logger = logger
	runner := &retirementrunner.Runner{
		Store:    store,
		PlanHash: retirementrunner.GraphPlanHash(),
		Stages: []retirementrunner.Stage{
			&retirementrunner.QuiesceStage{
				Store: store,
				Reassert: func(ctx context.Context, scopeIDs []string) (retirementrunner.QuiesceCounts, error) {
					counts, err := retirementstore.ReassertScopesQuiesced(ctx, database, scopeIDs)
					if err != nil {
						return retirementrunner.QuiesceCounts{}, err
					}
					return retirementrunner.QuiesceCounts{
						LiveGenerations:       counts.LiveGenerations,
						ActionableReducerRows: counts.ActionableReducerRows,
						LiveReducerLeases:     counts.LiveReducerLeases,
						LiveProjectorLeases:   counts.LiveProjectorLeases,
					}, nil
				},
				Instruments: instruments,
				Logger:      logger,
			},
			&retirementrunner.BarrierStage{
				Store: store,
				CountPreBarrierLeases: func(ctx context.Context, domains []string, barrier time.Time) (int64, retirementrunner.BlockingLease, error) {
					count, oldest, err := barrierStore.CountPreBarrierLeases(ctx, domains, barrier)
					if err != nil {
						return 0, retirementrunner.BlockingLease{}, err
					}
					return count, retirementrunner.BlockingLease{
						Domain:      oldest.Domain,
						PartitionID: oldest.PartitionID,
						LeaseOwner:  oldest.LeaseOwner,
						ClaimedAt:   oldest.ClaimedAt,
					}, nil
				},
				Instruments: instruments,
				Logger:      logger,
			},
			&retirementrunner.GraphRetractStage{
				Store:       store,
				Port:        graphPort,
				Instruments: instruments,
				Logger:      logger,
			},
			&retirementrunner.CensusStage{
				Store:       store,
				Port:        graphPort,
				Instruments: instruments,
				Logger:      logger,
			},
			&retirementrunner.PurgeStage{
				Purger:      retirementClaimedPurger{purger: purger},
				Instruments: instruments,
				Logger:      logger,
			},
		},
		Config: retirementrunner.Config{
			LeaseOwner: fmt.Sprintf("repository-retirement-runner:%s:%d", hostname, os.Getpid()),
		},
		Instruments: instruments,
		Logger:      logger,
	}
	if gate != nil {
		runner.Gate = gate
	}
	return runner, nil
}
