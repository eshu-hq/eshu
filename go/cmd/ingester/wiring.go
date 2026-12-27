// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/collector"
	"github.com/eshu-hq/eshu/go/internal/collector/githost"
	"github.com/eshu-hq/eshu/go/internal/collector/githost/preparse"
	"github.com/eshu-hq/eshu/go/internal/collector/githost/rest"
	"github.com/eshu-hq/eshu/go/internal/collector/gitsatellite"
	"github.com/eshu-hq/eshu/go/internal/content"
	"github.com/eshu-hq/eshu/go/internal/cpubudget"
	"github.com/eshu-hq/eshu/go/internal/projector"
	"github.com/eshu-hq/eshu/go/internal/projector/failure"
	"github.com/eshu-hq/eshu/go/internal/projector/runtime"
	"github.com/eshu-hq/eshu/go/internal/reduceradmission"
	"github.com/eshu-hq/eshu/go/internal/repomembership"
	runtimecfg "github.com/eshu-hq/eshu/go/internal/runtime"
	storagenornicdb "github.com/eshu-hq/eshu/go/internal/storage/nornicdb"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	linksfreshnessstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/freshness/links"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/gomodules"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/maintenance"
	membershipstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/membership"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/webhook"
	"github.com/eshu-hq/eshu/go/internal/telemetry"

	"go.opentelemetry.io/otel/trace"
)

const (
	ingesterCollectorPollInterval        = time.Second
	ingesterConnectionTimeout            = 10 * time.Second
	defaultNornicDBCanonicalWriteTimeout = storagenornicdb.DefaultCanonicalWriteTimeout
	defaultNornicDBPhaseGroupStatements  = storagenornicdb.DefaultPhaseGroupStatements
	// Entity statements carry the heaviest canonical payloads on the current
	// self-repo dogfood lane, so NornicDB needs a lower grouped-transaction cap
	// here than on lighter canonical phases.
	defaultNornicDBEntityPhaseStatements = storagenornicdb.DefaultEntityPhaseStatements
	// File upserts are lighter than entity rows but huge repos can emit many
	// 500-row file statements. Keep this phase narrow without lowering the
	// global non-entity phase-group cap.
	defaultNornicDBFilePhaseStatements           = storagenornicdb.DefaultFilePhaseStatements
	defaultNornicDBStructuralEdgePhaseStatements = storagenornicdb.DefaultStructuralEdgePhaseStatements
	// Some repos carry thousands of static/vendor files. Keep NornicDB file
	// upsert row payloads bounded separately from the grouped-statement cap so
	// one huge file statement cannot dominate a Bolt transaction.
	defaultNornicDBFileBatchSize = storagenornicdb.DefaultFileBatchSize
	// Long-running labels such as Variable need cumulative visibility before
	// the whole entities phase completes, otherwise tuning waits on hour-scale
	// dogfood runs.
	defaultNornicDBEntityLabelSummaryExecutions = storagenornicdb.DefaultEntityLabelSummaryExecutions
	// Normal NornicDB entity upserts stay bounded to 100 rows so we do not send
	// 500-row canonical entity statements through the slower Bolt path.
	defaultNornicDBEntityBatchSize = storagenornicdb.DefaultEntityBatchSize
	// Function entities remain the heaviest row shape inside the broader entity
	// phase, so they get a narrower row cap than other entity labels.
	// Function rows are the highest-cost entity family on the self-repo dogfood
	// lane. The first narrowed 10-row default lowered per-statement cost, but it
	// fragmented the lane too much; 15 rows keeps Function chunks bounded while
	// still reaching Variable at the healthier ~20s band.
	defaultNornicDBFunctionEntityBatchSize = storagenornicdb.DefaultFunctionEntityBatchSize
	// Struct entities were the next heavy family on the self-repo dogfood lane
	// once Function rows were narrowed, so they get the next smaller row cap.
	defaultNornicDBStructEntityBatchSize = storagenornicdb.DefaultStructEntityBatchSize
	// Variable is high-cardinality but not row-heavy after file-scoped entity
	// batching. The 2026-04-27 php-large-repo-b ladder improved from
	// 196.7s at 10 rows to 102.8s at 100 rows with no retries, no singleton
	// fallbacks, and max grouped execution under one second.
	defaultNornicDBVariableEntityBatchSize = storagenornicdb.DefaultVariableEntityBatchSize
	// K8sResource rows can cluster heavily in one Helm/Kustomize YAML file.
	// File-scoped inline containment preserves NornicDB row binding correctness,
	// and full-corpus timing showed even five same-file rows can exceed the
	// 15s write budget under concurrent K8s-heavy projection.
	defaultNornicDBK8sResourceEntityBatchSize = storagenornicdb.DefaultK8sResourceEntityBatchSize
	// Function entity statements remain the slowest grouped transaction shape
	// on the self-repo dogfood lane. Ten-statement groups still drifted into
	// the high-30s seconds, so NornicDB now keeps that family on the same
	// conservative grouped cap as Variable for the built-in default lane.
	defaultNornicDBFunctionEntityPhaseStatements = storagenornicdb.DefaultFunctionEntityPhaseStatements
	// Struct entity statements were the next slowest family after Function, but
	// still lighter than Function rows, so they keep a slightly looser cap.
	defaultNornicDBStructEntityPhaseStatements = storagenornicdb.DefaultStructEntityPhaseStatements
	// Variable entities hit the first post-Function repo-scale timeout at the
	// broader entity phase limit, so they need the same conservative grouped
	// statement cap as Function for the current dogfood lane.
	defaultNornicDBVariableEntityPhaseStatements = storagenornicdb.DefaultVariableEntityPhaseStatements
	// K8sResource rows are individually small, but Helm/Kustomize repos create
	// dense same-label bursts. Keep grouped execution to one statement at a
	// time so NornicDB proves correctness before we widen this hot family.
	defaultNornicDBK8sResourceEntityPhaseStatements = storagenornicdb.DefaultK8sResourceEntityPhaseStatements
	// nornicDBEntityPhaseConcurrencyCap is the hard upper bound for the
	// ESHU_NORNICDB_ENTITY_PHASE_CONCURRENCY env override and for the
	// CPU-derived default. Each worker holds one Bolt session against
	// NornicDB while a grouped chunk runs, so the cap also bounds peak Bolt
	// session demand from the canonical entity path.
	nornicDBEntityPhaseConcurrencyCap             = storagenornicdb.EntityPhaseConcurrencyCap
	canonicalWriteTimeoutEnv                      = "ESHU_CANONICAL_WRITE_TIMEOUT"
	nornicDBCanonicalGroupedWritesEnv             = "ESHU_NORNICDB_CANONICAL_GROUPED_WRITES"
	nornicDBPhaseGroupStatementsEnv               = "ESHU_NORNICDB_PHASE_GROUP_STATEMENTS"
	nornicDBFilePhaseGroupStatementsEnv           = "ESHU_NORNICDB_FILE_PHASE_GROUP_STATEMENTS"
	nornicDBStructuralEdgePhaseGroupStatementsEnv = "ESHU_NORNICDB_STRUCTURAL_EDGE_PHASE_GROUP_STATEMENTS"
	nornicDBFileBatchSizeEnv                      = "ESHU_NORNICDB_FILE_BATCH_SIZE"
	nornicDBEntityPhaseStatementsEnv              = "ESHU_NORNICDB_ENTITY_PHASE_GROUP_STATEMENTS"
	nornicDBEntityBatchSizeEnv                    = "ESHU_NORNICDB_ENTITY_BATCH_SIZE"
	nornicDBEntityLabelBatchSizesEnv              = "ESHU_NORNICDB_ENTITY_LABEL_BATCH_SIZES"
	nornicDBEntityLabelPhaseGroupStatementsEnv    = "ESHU_NORNICDB_ENTITY_LABEL_PHASE_GROUP_STATEMENTS"
	nornicDBBatchedEntityContainmentEnv           = "ESHU_NORNICDB_BATCHED_ENTITY_CONTAINMENT"
	nornicDBEntityPhaseConcurrencyEnv             = "ESHU_NORNICDB_ENTITY_PHASE_CONCURRENCY"
)

func buildIngesterService(
	database db.ExecQueryer,
	canonicalWriter runtime.CanonicalWriter,
	getenv func(string) string,
	getwd func() (string, error),
	environ func() []string,
	tracer trace.Tracer,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) (compositeRunner, error) {
	collectorSvc, err := buildIngesterCollectorService(database, getenv, getwd, environ, tracer, instruments, logger)
	if err != nil {
		return compositeRunner{}, fmt.Errorf("build ingester collector: %w", err)
	}

	projectorSvc, err := buildIngesterProjectorService(database, canonicalWriter, getenv, tracer, instruments, logger)
	if err != nil {
		return compositeRunner{}, fmt.Errorf("build ingester projector: %w", err)
	}

	return newCompositeRunner(logger, collectorSvc, projectorSvc), nil
}

func buildIngesterCollectorService(
	database db.ExecQueryer,
	getenv func(string) string,
	getwd func() (string, error),
	environ func() []string,
	tracer trace.Tracer,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) (collector.Service, error) {
	config, err := githost.LoadRepoSyncConfig("ingester", getenv)
	if err != nil {
		return collector.Service{}, err
	}
	discoveryOptions, err := githost.LoadDiscoveryOptionsFromEnv(getenv)
	if err != nil {
		return collector.Service{}, err
	}
	committer := newIngesterIngestionStore(database, instruments, logger)
	// The ingester runs the corpus-wide deferred relationship backfill as a
	// separate batch phase, so per-commit backfill would be duplicate work
	// (#4451, § T8).
	committer.SkipRelationshipBackfill = true

	scheduledSyncConfig, err := collector.LoadScheduledSyncConfig(getenv)
	if err != nil {
		return collector.Service{}, err
	}

	// committer doubles as the delta-baseline resolver: it reads the last
	// projected commit per scope from scope_generations so git delta syncs
	// baseline on a durable commit instead of the local working-copy HEAD
	// (epic #2340).
	// Every git selector reads the fleet reindex watermark once per cycle, so
	// POST /api/v0/admin/reindex forces a full re-parse of each scope whose
	// newest activated full predates it (#7620). They also read the
	// per-repository watermarks a repository-scoped request records.
	reindexWatermark := reindexWatermarkReader{store: maintenancestore.NewStatusRequestStore(database)}
	repositoryReindex := maintenancestore.NewRepositoryReindexStore(database)
	snapshotOptions := githost.SatelliteOptions{
		BinaryPath:       gitsatellite.ResolveBinaryPath(getenv),
		ReposDir:         config.ReposDir,
		SCIP:             githost.LoadSnapshotSCIPConfig(getenv),
		ParseWorkers:     config.ParseWorkers,
		DiscoveryOptions: discoveryOptions,
		EmitDataflow:     githost.LoadEmitDataflowGate(getenv),
		GitlabHost:       config.GitlabHost,
	}
	// One configuration source for the pre-parse identity both selectors
	// compare and stamp (#7978 follow-up, ruling a9-143.3): built from the
	// satellite options GitSource forwards, so the identity cannot drift from
	// it. The ingester is the deployed sync runtime, so without this the
	// skipped parse and the identity stamp never run in a deployment.
	preparseSource := func() preparse.Config { return githost.PreparseConfigFor(snapshotOptions, config, nil, nil) }
	// One GitHub discovery failure counter per process, shared by both
	// selectors so a retryable mint failure on the webhook sync path is capped
	// the same way as a listing failure (#8084).
	discoveryFailures := &rest.Failures{}
	nativeSelector := &githost.NativeRepositorySelector{
		DiscoveryFailures:          discoveryFailures,
		Config:                     config,
		Logger:                     logger,
		BaselineResolver:           committer,
		Instruments:                instruments,
		ReindexWatermark:           reindexWatermark,
		RepositoryReindexWatermark: repositoryReindex,
		Preparse:                   preparseSource,
		// Only the native selector sees a full githubOrg listing, so only it
		// records repository selection observations (#7625).
		SelectionObserver: repomembership.Observer{
			Store:       membershipstore.NewObservationStore(database),
			Instruments: instruments,
			Logger:      logger,
		},
	}
	// #10882 schedule leg: while the git source is slowed, repo
	// selection stretches its per-repo minimum resync interval. A
	// stretch without verdict thresholds fails startup in the wire
	// call; unset leaves every-cycle selection untouched.
	selectionStore := postgres.NewWorkflowControlStore(database)
	selectionStore.Instruments = instruments
	if err := nativeSelector.WireSelectionBackpressure(selectionStore, getenv); err != nil {
		return collector.Service{}, err
	}
	selector := githost.RepositorySelector(nativeSelector)
	handoffConfig := githost.LoadWebhookTriggerHandoffConfig("ingester", getenv)
	if !scheduledSyncConfig.Enabled && !handoffConfig.Enabled {
		return collector.Service{}, errors.New("ESHU_REPO_SCHEDULED_SYNC_ENABLED=false requires ESHU_WEBHOOK_TRIGGER_HANDOFF_ENABLED=true")
	}
	if handoffConfig.Enabled {
		triggerStore := webhookstore.NewWebhookTriggerStore(database)
		// With scheduled sync also on, the native sweep yields to a
		// queued trigger at a repository boundary (#8123): the same
		// store answers the read-only probe, and the trigger is
		// claimed next cycle instead of after the sweep tail.
		if scheduledSyncConfig.Enabled {
			nativeSelector.SweepYieldProbe = triggerStore
			nativeSelector.SweepYieldMaxPerSweep = handoffConfig.SweepMaxYields
			nativeSelector.SweepYieldCheckEvery = handoffConfig.SweepYieldCheckEvery
		}
		webhookSelector := githost.WebhookTriggerRepositorySelector{
			Config:                     config,
			Store:                      triggerStore,
			DiscoveryFailures:          discoveryFailures,
			Owner:                      handoffConfig.Owner,
			ClaimLimit:                 handoffConfig.ClaimLimit,
			ClaimLeaseWindow:           handoffConfig.ClaimLeaseWindow,
			MaxClaimAttempts:           handoffConfig.MaxClaimAttempts,
			Logger:                     logger,
			BaselineResolver:           committer,
			Instruments:                instruments,
			ReindexWatermark:           reindexWatermark,
			RepositoryReindexWatermark: repositoryReindex,
			Preparse:                   preparseSource,
		}
		if scheduledSyncConfig.Enabled {
			selector = githost.PriorityRepositorySelector{Selectors: []githost.RepositorySelector{
				webhookSelector,
				nativeSelector,
			}}
		} else {
			selector = webhookSelector
		}
	}

	return collector.Service{
		Source: &githost.GitSource{
			Component:              "ingester",
			Selector:               selector,
			SnapshotOptions:        snapshotOptions,
			SnapshotWorkers:        config.SnapshotWorkers,
			LargeRepoThreshold:     config.LargeRepoThreshold,
			LargeRepoMaxConcurrent: config.LargeRepoMaxConcurrent,
			StreamBuffer:           config.StreamBuffer,
			Tracer:                 tracer,
			Instruments:            instruments,
			Logger:                 logger,
		},
		Committer:    committer,
		DeadLetters:  postgres.NewCollectorGenerationDeadLetterStore(database),
		PollInterval: ingesterCollectorPollInterval,
		// Option 2A (#11942 Stage 2B): decouple the monolithic ingester drain
		// sweep from collector.Service.AfterBatchDrained. Incremental fan-in runs
		// in reducer via obligation.Runner, producer.Runner, symmetric
		// completion wake, and backstop.Runner (startRelationshipMaintenanceBackstop);
		// bootstrap-index preserves RunDeferredRelationshipMaintenance untouched.
		AfterBatchDrained:      nil,
		AfterEmptyBatchDrained: false,
		Tracer:                 tracer,
		Instruments:            instruments,
		Logger:                 logger,
	}, nil
}

func buildIngesterProjectorService(
	database db.ExecQueryer,
	canonicalWriter runtime.CanonicalWriter,
	getenv func(string) string,
	tracer trace.Tracer,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) (projector.Service, error) {
	projectorQueue := postgres.NewProjectorQueue(database, "ingester", 5*time.Minute)
	reducerWriter, err := ingesterAdmissionIntentWriter(database, getenv, instruments, logger)
	if err != nil {
		return projector.Service{}, err
	}
	retryInjector, err := loadIngesterRetryInjector(getenv)
	if err != nil {
		return projector.Service{}, err
	}
	retryPolicy, err := loadIngesterRetryPolicy(getenv)
	if err != nil {
		return projector.Service{}, err
	}
	projectorQueue.RetryDelay, projectorQueue.MaxAttempts = retryPolicy.RetryDelay, retryPolicy.MaxAttempts
	// #10671: admission-timeout waits retry against their own finite
	// budget instead of the shared projection attempt budget. Unset
	// keeps the queue default; explicit 0/negative fails startup in the
	// loader above (no disable mode, per #10485).
	admissionMaxAttempts, err := loadIngesterProjectorAdmissionMaxAttempts(getenv)
	if err != nil {
		return projector.Service{}, err
	}
	projectorQueue.AdmissionMaxAttempts = admissionMaxAttempts
	// Exponential backoff + jitter (#4450): without these, same-instant
	// failures reconverge on one visible_at and self-reinforce into a retry
	// storm. See runtime.RetryPolicyConfig's doc comment for the formula.
	projectorQueue.MaxRetryDelay = retryPolicy.MaxRetryDelay
	projectorQueue.JitterFraction = retryPolicy.JitterFraction
	projectorQueue.Instruments = instruments
	goEvidenceStore := newIngesterGoEvidenceFencer(database, instruments)
	projectorQueue.GoEvidenceFencer = goEvidenceStore
	projectorQueue.GoStaleEvidenceFencer = newIngesterGoStaleEvidenceFencer(goEvidenceStore, instruments)
	// #7127 PR-3b: with ESHU_CHANGED_SINCE_LINK_ENABLED on, Ack journals the
	// activation it commits into the changed-since ledger, gated so it never
	// waits on the reducer's journal pass. Off (the default) Ack sends no
	// ledger SQL. The reducer parses the same switch with the same function.
	projectorQueue.ChangedSinceJournalEnabled = linksfreshnessstore.Enabled(getenv)
	// ConfigStateDriftTrigger (issue #5593): a terraform_state_snapshot scope
	// generation that activates here -- from collector-terraform-state facts
	// committed through the normal ingestion boundary and drained by this
	// same projector service -- gets a config_state_drift reducer intent
	// immediately, instead of waiting for the next bootstrap-index Phase 3.5
	// sweep. Reuses reducerWriter (the same admission-aware
	// ReducerIntentWriter the projector runtime itself enqueues through) so
	// this trigger observes the same graph-write-pressure backpressure as
	// every other reducer intent. MUST NOT be copied to
	// cmd/bootstrap-index/wiring.go -- see
	// postgres.ProjectorQueue.ConfigStateDriftTrigger's doc comment for why.
	// This type has no redrive/retry of its own -- see
	// ConfigStateDriftRuntimeTrigger's doc comment
	// (internal/storage/postgres/drift_runtime_trigger.go) for why a bounded
	// redrive for the "no config repo owns this backend" rejection was
	// built, reviewed, and removed, and why the race it would have covered
	// self-heals on the next terraform apply instead.
	projectorQueue.ConfigStateDriftTrigger = newIngesterConfigStateDriftTrigger(reducerWriter, database, instruments)
	runner, err := buildIngesterProjectorRuntime(database, canonicalWriter, reducerWriter, retryInjector, getenv, tracer, instruments, logger)
	if err != nil {
		return projector.Service{}, err
	}

	sourcePacer, err := ingesterSourcePacer(database, getenv, instruments, logger)
	if err != nil {
		return projector.Service{}, err
	}
	svc := projector.Service{
		SourcePacer:         sourcePacer,                                                   // #10882 F8: a slowed source's claim is released before any write
		AdmissionPrechecker: reduceradmission.AdmissionPrecheckerFromWriter(reducerWriter), // #11435: fail fast before LoadProjectionFacts under global admission deferral
		PollInterval:        time.Second,
		WorkSource:          projectorQueue,
		FactStore:           postgres.NewFactStore(database).WithInstruments(instruments).WithLogger(logger),
		Runner:              runner,
		WorkSink:            projectorQueue,
		Heartbeater:         projectorQueue,
		// #7319: the fence runs before every projection and inside Ack.
		DeltaBaselineFence: projectorQueue,
		// #7389: the write marker runs after LoadFacts, before the first write.
		WriteMarker:           projectorQueue,
		HeartbeatInterval:     projectorHeartbeatInterval(projectorQueue.LeaseDuration),
		Tracer:                tracer,
		Instruments:           instruments,
		Logger:                logger,
		Workers:               projectorWorkerCount(getenv),
		FactCounter:           postgres.NewFactStore(database),
		LargeGenThreshold:     largeGenThreshold(getenv),
		LargeGenMaxConcurrent: largeGenMaxConcurrent(getenv),
	}
	svc.InitLargeGenSemaphore()
	if err := configureIngesterProjectorWorkWake(&svc, getenv, instruments, logger); err != nil {
		return projector.Service{}, err
	}
	return svc, nil
}

func projectorWorkerCount(getenv func(string) string) int {
	if raw := strings.TrimSpace(getenv("ESHU_PROJECTOR_WORKERS")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			return n
		}
	}
	if strings.TrimSpace(getenv("ESHU_QUERY_PROFILE")) == "local_authoritative" &&
		strings.TrimSpace(getenv("ESHU_GRAPH_BACKEND")) == string(runtimecfg.GraphBackendNornicDB) {
		return cpubudget.UsableCPUs()
	}
	n := cpubudget.UsableCPUs()
	if n > 8 {
		n = 8
	}
	if n < 1 {
		n = 1
	}
	return n
}

func largeGenThreshold(getenv func(string) string) int {
	if raw := strings.TrimSpace(getenv("ESHU_LARGE_GEN_THRESHOLD")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			return n
		}
	}
	return 10000
}

func largeGenMaxConcurrent(getenv func(string) string) int {
	if raw := strings.TrimSpace(getenv("ESHU_LARGE_GEN_MAX_CONCURRENT")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			return n
		}
	}
	if strings.TrimSpace(getenv("ESHU_QUERY_PROFILE")) == "local_authoritative" {
		return 4
	}
	return 2
}

func buildIngesterProjectorRuntime(
	database db.ExecQueryer,
	canonicalWriter runtime.CanonicalWriter,
	intentWriter runtime.ReducerIntentWriter,
	retryInjector failure.RetryInjector,
	getenv func(string) string,
	tracer trace.Tracer,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) (runtime.Runtime, error) {
	contentConfig, err := content.LoadWriterConfig(getenv)
	if err != nil {
		return runtime.Runtime{}, err
	}
	// Config-artifact derive (#8155): last step of every content Write; nil skips, refused checks stay live.
	// Bounded startup context so the encoding/fence checks fail fast on a wedged database.
	checkCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	configArtifactDeriver, err := postgres.NewConfigArtifactWriteDeriver(checkCtx, database, getenv, logger)
	if err != nil {
		return runtime.Runtime{}, err
	}
	contentWriter := postgres.NewContentWriter(database).
		WithLogger(logger).
		WithInstruments(instruments).
		WithEntityBatchSize(contentConfig.EntityBatchSize).
		WithConfigArtifactDeriver(configArtifactDeriver).
		WithConfigArtifactTracer(tracer)

	return runtime.Runtime{
		CanonicalWriter:               canonicalWriter,
		ContentWriter:                 contentWriter,
		IntentWriter:                  intentWriter,
		PhasePublisher:                postgres.NewGraphProjectionPhaseStateStore(database),
		RepairQueue:                   postgres.NewGraphProjectionPhaseRepairQueueStore(database),
		RetryInjector:                 retryInjector,
		PackageRegistryIdentityLocker: packageRegistryIdentityLocker(database),
		ContentBeforeCanonical:        ingesterContentBeforeCanonical(getenv),
		Tracer:                        tracer,
		Instruments:                   instruments,
		Logger:                        logger,
	}, nil
}

func newIngesterGoEvidenceFencer(database db.ExecQueryer, instruments *telemetry.Instruments) gomodules.Store {
	return gomodules.NewStore(database).
		WithHolderReopener(postgres.ReopenSupplyChainImpactHolderInTransaction).
		WithGoEvidenceLockObserver(func(ctx context.Context, wait time.Duration, timedOut bool) {
			instruments.RecordGoFenceAdvisoryLockWait(ctx, wait, timedOut)
		})
}
