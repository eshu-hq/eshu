// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/observer"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"

	appgraph "github.com/eshu-hq/eshu/go/internal/app/reducer/graph"
	"github.com/eshu-hq/eshu/go/internal/app/reducer/handlers"
	"github.com/eshu-hq/eshu/go/internal/app/reducer/maintenance"
	apptelemetry "github.com/eshu-hq/eshu/go/internal/app/reducer/telemetry"
	"github.com/eshu-hq/eshu/go/internal/graph/readport"
	"github.com/eshu-hq/eshu/go/internal/reducer/code/call/projection"
	maintgate "github.com/eshu-hq/eshu/go/internal/reducer/maintenance/gate"
	"github.com/eshu-hq/eshu/go/internal/reducer/workload/instance"
	runtimecfg "github.com/eshu-hq/eshu/go/internal/runtime"
	runtimeprofile "github.com/eshu-hq/eshu/go/internal/runtime/profile"
	searchembedruntime "github.com/eshu-hq/eshu/go/internal/search/engine"
	linkstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/freshness/links"
	intentsstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/intents"
	supplyevidence "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/evidence"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// TestBuildReducerServiceThreadsMaintGateIntoSideRunners pins #12922
// Wave 48B: the one shared *maintgate.Gate reaches all six heavy
// service-side scan runners, so a dropped assignment cannot silently
// ungate a loop again.
func TestBuildReducerServiceThreadsMaintGateIntoSideRunners(t *testing.T) {
	t.Parallel()

	database := &fakeReducerTransactionalDB{}
	gate := maintgate.New(maintgate.Config{
		Probe: func(context.Context) (supplyevidence.StableKeyFillPauseState, error) {
			return supplyevidence.StableKeyFillPauseState{}, nil
		},
	})
	env := map[string]string{
		linkstore.EnabledEnv:                "true",
		searchembedruntime.EnvLocalEmbedder: "hash",
	}
	service, err := buildReducerServiceWithLSNReader(
		context.Background(), database, stubGraphExecutor{}, stubCypherExecutor{},
		intentsstore.NewSharedIntentStore(database), stubCypherReader{}, stubCypherReader{},
		obligationConsumerDisabledGetenv(func(key string) string { return env[key] }),
		nil, nil, nil, nil, nil, gate,
	)
	if err != nil {
		t.Fatalf("buildReducerServiceWithLSNReader() error = %v", err)
	}
	if service.ChangedSinceLinkRunner == nil || service.ChangedSinceLinkRunner.Gate != gate {
		t.Errorf("ChangedSinceLinkRunner gate = %v, want the shared gate", service.ChangedSinceLinkRunner)
	}
	if service.InfraInventoryReconcileRunner == nil || service.InfraInventoryReconcileRunner.Gate != gate {
		t.Errorf("InfraInventoryReconcileRunner gate not threaded: %+v", service.InfraInventoryReconcileRunner)
	}
	if service.ConfigArtifactWalkerRunner == nil || service.ConfigArtifactWalkerRunner.Gate != gate {
		t.Errorf("ConfigArtifactWalkerRunner gate not threaded: %+v", service.ConfigArtifactWalkerRunner)
	}
	if service.GraphOrphanSweepRunner == nil || service.GraphOrphanSweepRunner.Gate != gate {
		t.Errorf("GraphOrphanSweepRunner gate not threaded: %+v", service.GraphOrphanSweepRunner)
	}
	if service.CodeValueFlowStaleCleanupRunner == nil || service.CodeValueFlowStaleCleanupRunner.Gate != gate {
		t.Errorf("CodeValueFlowStaleCleanupRunner gate not threaded: %+v", service.CodeValueFlowStaleCleanupRunner)
	}
	if service.SearchVectorBuildRunner == nil || service.SearchVectorBuildRunner.Gate != gate {
		t.Errorf("SearchVectorBuildRunner gate not threaded: %+v", service.SearchVectorBuildRunner)
	}
	if service.CollectorEvidenceSummaryMaintainer == nil || service.CollectorEvidenceSummaryMaintainer.Gate != gate {
		t.Errorf("CollectorEvidenceSummaryMaintainer gate not threaded: %+v", service.CollectorEvidenceSummaryMaintainer)
	}
}

// TestBuildReducerServiceNilGateLeavesSideRunnersUngated pins the nil
// half of the contract: with no gate the runners stay literally ungated
// (a nil interface, not a typed-nil *Gate).
func TestBuildReducerServiceNilGateLeavesSideRunnersUngated(t *testing.T) {
	t.Parallel()

	database := &fakeReducerTransactionalDB{}
	env := map[string]string{
		linkstore.EnabledEnv:                "true",
		searchembedruntime.EnvLocalEmbedder: "hash",
	}
	service, err := buildReducerServiceWithLSNReader(
		context.Background(), database, stubGraphExecutor{}, stubCypherExecutor{},
		intentsstore.NewSharedIntentStore(database), stubCypherReader{}, stubCypherReader{},
		obligationConsumerDisabledGetenv(func(key string) string { return env[key] }),
		nil, nil, nil, nil, nil, nil,
	)
	if err != nil {
		t.Fatalf("buildReducerServiceWithLSNReader() error = %v", err)
	}
	if service.ChangedSinceLinkRunner == nil || service.ChangedSinceLinkRunner.Gate != nil {
		t.Errorf("ChangedSinceLinkRunner gate want nil: %+v", service.ChangedSinceLinkRunner)
	}
	if service.InfraInventoryReconcileRunner == nil || service.InfraInventoryReconcileRunner.Gate != nil {
		t.Errorf("InfraInventoryReconcileRunner gate want nil: %+v", service.InfraInventoryReconcileRunner)
	}
	if service.ConfigArtifactWalkerRunner == nil || service.ConfigArtifactWalkerRunner.Gate != nil {
		t.Errorf("ConfigArtifactWalkerRunner gate want nil: %+v", service.ConfigArtifactWalkerRunner)
	}
	if service.GraphOrphanSweepRunner == nil || service.GraphOrphanSweepRunner.Gate != nil {
		t.Errorf("GraphOrphanSweepRunner gate want nil: %+v", service.GraphOrphanSweepRunner)
	}
	if service.CodeValueFlowStaleCleanupRunner == nil || service.CodeValueFlowStaleCleanupRunner.Gate != nil {
		t.Errorf("CodeValueFlowStaleCleanupRunner gate want nil: %+v", service.CodeValueFlowStaleCleanupRunner)
	}
	if service.SearchVectorBuildRunner == nil || service.SearchVectorBuildRunner.Gate != nil {
		t.Errorf("SearchVectorBuildRunner gate want nil: %+v", service.SearchVectorBuildRunner)
	}
	if service.CollectorEvidenceSummaryMaintainer == nil || service.CollectorEvidenceSummaryMaintainer.Gate != nil {
		t.Errorf("CollectorEvidenceSummaryMaintainer gate want nil: %+v", service.CollectorEvidenceSummaryMaintainer)
	}
}

// TestSharedMaintGate15LoopContentionZeroDeadlockOrStarvation proves all 15
// reducer maintenance loops contending on one shared MaxConcurrent=2 gate stay
// bounded to at most 2 concurrent passes with zero deadlocks and zero starvation.
func TestSharedMaintGate15LoopContentionZeroDeadlockOrStarvation(t *testing.T) {
	t.Parallel()

	loops := []string{
		"package_manifest_backfill",
		"argocd_manifest_scope_index",
		"relationship_maintenance_backstop",
		"search_document_sweeper",
		"config_state_drift_catchup_sweeper",
		"secret_lines_repair",
		"cloud_resource_origin_backfill",
		"changed_since_link",
		"infra_inventory_reconcile",
		"config_artifact_walker",
		"graph_orphan_sweep",
		"code_value_flow_stale_cleanup",
		"search_vector_build",
		"collector_evidence_summary",
		"iac_reachability",
	}
	gate := maintgate.New(maintgate.Config{
		MaxConcurrent: 2,
		Probe: func(context.Context) (supplyevidence.StableKeyFillPauseState, error) {
			return supplyevidence.StableKeyFillPauseState{}, nil
		},
	})

	const passesPerLoop = 5
	var inFlight, maxObserved, pauses atomic.Int32
	var wg sync.WaitGroup
	start := make(chan struct{})
	for _, loop := range loops {
		wg.Add(1)
		go func(loopName string) {
			defer wg.Done()
			<-start
			done := 0
			for done < passesPerLoop {
				release, reason, err := gate.Acquire(context.Background(), loopName)
				if err != nil {
					t.Errorf("%s: Acquire() error = %v", loopName, err)
					return
				}
				if reason != "" {
					if reason != maintgate.PauseReasonConcurrencyLimit {
						t.Errorf("%s: unexpected pause reason %q", loopName, reason)
						return
					}
					pauses.Add(1)
					runtime.Gosched()
					continue
				}
				func() {
					defer release()
					cur := inFlight.Add(1)
					for {
						prev := maxObserved.Load()
						if cur <= prev || maxObserved.CompareAndSwap(prev, cur) {
							break
						}
					}
					runtime.Gosched()
					inFlight.Add(-1)
				}()
				done++
			}
		}(loop)
	}
	close(start)
	wg.Wait()

	if got := inFlight.Load(); got != 0 {
		t.Fatalf("final inFlight = %d, want 0 (leaked slot)", got)
	}
	if got := maxObserved.Load(); got > 2 {
		t.Fatalf("peak concurrency = %d, want <= 2", got)
	}
	if got := pauses.Load(); got == 0 {
		t.Fatal("observed 0 concurrency_limit pauses across 15 contending loops; contention was not exercised")
	}
}

// fakeDrainReader is a scripted readport.GraphQuery proving the drained
// reducer seams decode graph rows exactly as they did through package query.
// query.GraphQuery is an alias of readport.GraphQuery, so a fake built
// against the contract also satisfies every pre-drain signature.
type fakeDrainReader struct {
	rows       []map[string]any
	err        error
	lastCypher string
	lastParams map[string]any
}

var _ readport.GraphQuery = (*fakeDrainReader)(nil)

func (f *fakeDrainReader) Run(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	f.lastCypher = cypher
	f.lastParams = params
	if f.err != nil {
		return nil, f.err
	}
	return f.rows, nil
}

func (f *fakeDrainReader) RunSingle(_ context.Context, cypher string, params map[string]any) (map[string]any, error) {
	f.lastCypher = cypher
	f.lastParams = params
	if f.err != nil {
		return nil, f.err
	}
	if len(f.rows) == 0 {
		return nil, nil
	}
	return f.rows[0], nil
}

func drainEnv(vars map[string]string) func(string) string {
	return func(key string) string { return vars[key] }
}

// TestDrainECSBindingLookupDecodesRows covers ecs_binding_lookups.go: the
// querycontract-backed reader trims environments, drops blank legs, and
// sorts the per-workload environment lists.
func TestDrainECSBindingLookupDecodesRows(t *testing.T) {
	reader := &fakeDrainReader{rows: []map[string]any{
		{"name": "web", "environment": " prod "},
		{"name": "web", "environment": "prod"},
		{"name": "web", "environment": "staging"},
		{"name": "", "environment": "prod"},
		{"name": "api", "environment": ""},
	}}
	got, err := appgraph.Neo4jECSBindingInstanceLookup{Reader: reader}.ListECSBindingInstanceEnvironments(
		context.Background(), []string{"web", "api"})
	if err != nil {
		t.Fatalf("ListECSBindingInstanceEnvironments() error = %v", err)
	}
	want := map[string][]string{"web": {"prod", "staging"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ListECSBindingInstanceEnvironments() = %v, want %v", got, want)
	}
	nilLookup := appgraph.Neo4jECSBindingInstanceLookup{}
	got, err = nilLookup.ListECSBindingInstanceEnvironments(context.Background(), []string{"web"})
	if err != nil || len(got) != 0 {
		t.Fatalf("nil reader = %v, %v; want empty map, nil", got, err)
	}
}

// TestDrainECSBindingLookupPropagatesErrors covers the error leg of the same
// seam: a failing graph read surfaces instead of an empty map.
func TestDrainECSBindingLookupPropagatesErrors(t *testing.T) {
	boom := errors.New("graph down")
	lookup := appgraph.Neo4jECSBindingInstanceLookup{Reader: &fakeDrainReader{err: boom}}
	if _, err := lookup.ListECSBindingInstanceEnvironments(
		context.Background(), []string{"web"}); !errors.Is(err, boom) {
		t.Fatalf("ListECSBindingInstanceEnvironments() error = %v, want %v", err, boom)
	}
}

// TestDrainWorkloadDependencyLookupDecodesRows covers
// workload_dependency_lookup.go: blank repo ids are skipped on every leg.
func TestDrainWorkloadDependencyLookupDecodesRows(t *testing.T) {
	ctx := context.Background()
	reader := &fakeDrainReader{rows: []map[string]any{
		{"source_repo_id": "s1", "target_repo_id": "t1"},
		{"source_repo_id": "", "target_repo_id": "t2"},
	}}
	edges, err := appgraph.Neo4jWorkloadDependencyLookup{Reader: reader}.ListRepoDependencyEdges(ctx, []string{"s1"})
	if err != nil || len(edges) != 1 || edges[0].SourceRepoID != "s1" || edges[0].TargetRepoID != "t1" {
		t.Fatalf("ListRepoDependencyEdges() = %+v, %v; want one s1->t1 edge", edges, err)
	}
	workloads, err := appgraph.Neo4jWorkloadDependencyLookup{Reader: &fakeDrainReader{rows: []map[string]any{
		{"repo_id": "r1", "workload_id": "w1"},
		{"repo_id": "r1", "workload_id": ""},
	}}}.ListRepoWorkloads(ctx, []string{"r1"})
	if err != nil || len(workloads) != 1 || workloads[0].WorkloadID != "w1" {
		t.Fatalf("ListRepoWorkloads() = %+v, %v; want one r1/w1 row", workloads, err)
	}
	retract, err := appgraph.Neo4jWorkloadDependencyLookup{Reader: &fakeDrainReader{rows: []map[string]any{
		{"repo_id": "r9"},
		{"repo_id": ""},
	}}}.ListWorkloadDependencyEdges(ctx, []string{"r9"}, "evidence")
	if err != nil || len(retract) != 1 || retract[0].RepoID != "r9" {
		t.Fatalf("ListWorkloadDependencyEdges() = %+v, %v; want one r9 row", retract, err)
	}
	nilDep := appgraph.Neo4jWorkloadDependencyLookup{}
	if _, err := nilDep.ListRepoDependencyEdges(ctx, []string{"s1"}); err != nil {
		t.Fatalf("nil reader ListRepoDependencyEdges() error = %v, want nil", err)
	}
}

// TestDrainWorkloadInstanceRetractionLookupDecodesRows covers
// workload_instance_retraction_lookup.go: rows decode repo/instance pairs and
// incomplete rows are dropped.
func TestDrainWorkloadInstanceRetractionLookupDecodesRows(t *testing.T) {
	reader := &fakeDrainReader{rows: []map[string]any{
		{"repo_id": "r1", "instance_id": "i1"},
		{"repo_id": "r1", "instance_id": ""},
	}}
	got, err := appgraph.Neo4jWorkloadInstanceRetractionLookup{Reader: reader}.ListWorkloadInstances(
		context.Background(), []string{"r1"}, "evidence")
	if err != nil || len(got) != 1 || got[0].RepoID != "r1" || got[0].InstanceID != "i1" {
		t.Fatalf("ListWorkloadInstances() = %+v, %v; want one r1/i1 row", got, err)
	}
	nilRetract := appgraph.Neo4jWorkloadInstanceRetractionLookup{}
	if _, err := nilRetract.ListWorkloadInstances(context.Background(), []string{"r1"}, "evidence"); err != nil {
		t.Fatalf("nil reader ListWorkloadInstances() error = %v, want nil", err)
	}
}

// TestDrainWorkloadSiblingLookupDecodesRows covers
// workload_sibling_lookup.go: siblings with any blank field are skipped.
func TestDrainWorkloadSiblingLookupDecodesRows(t *testing.T) {
	reader := &fakeDrainReader{rows: []map[string]any{
		{"id": "w1", "name": "web", "repo_id": "r1"},
		{"id": "w2", "name": "", "repo_id": "r2"},
	}}
	got, err := appgraph.Neo4jWorkloadSiblingLookup{Reader: reader}.ListWorkloadSiblings(
		context.Background(), []string{"web"})
	if err != nil || len(got) != 1 || got[0].ID != "w1" || got[0].RepoID != "r1" {
		t.Fatalf("ListWorkloadSiblings() = %+v, %v; want one w1 row", got, err)
	}
	nilSibling := appgraph.Neo4jWorkloadSiblingLookup{}
	if _, err := nilSibling.ListWorkloadSiblings(context.Background(), []string{"web"}); err != nil {
		t.Fatalf("nil reader ListWorkloadSiblings() error = %v, want nil", err)
	}
}

// TestDrainProjectorDrainGateProfiles covers config.go: the projector drain
// gate still resolves through the querycontract profile vocabulary.
func TestDrainProjectorDrainGateProfiles(t *testing.T) {
	for name, tc := range map[string]struct {
		profile string
		backend runtimecfg.GraphBackend
		want    bool
		wantErr bool
	}{
		"neo4j lightweight skips":   {profile: "local_lightweight", backend: runtimecfg.GraphBackendNeo4j},
		"neo4j authoritative skips": {profile: "local_authoritative", backend: runtimecfg.GraphBackendNeo4j},
		"unknown profile fails":     {profile: "bogus", backend: runtimecfg.GraphBackendNeo4j, wantErr: true},
		"contract profile identical": {
			profile: string(runtimeprofile.ProfileLocalAuthoritative),
			backend: runtimecfg.GraphBackendNeo4j,
			want:    false,
		},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := loadReducerProjectorDrainGate(
				drainEnv(map[string]string{queryProfileEnv: tc.profile}), tc.backend)
			if tc.wantErr != (err != nil) {
				t.Fatalf("loadReducerProjectorDrainGate(%q) error = %v, wantErr %v", tc.profile, err, tc.wantErr)
			}
			if !tc.wantErr && got != tc.want {
				t.Fatalf("loadReducerProjectorDrainGate(%q, %q) = %v, want %v", tc.profile, tc.backend, got, tc.want)
			}
		})
	}
}

// TestDrainValidateGenerationRetentionProfiles covers
// generation_retention_wiring.go: disabled retention still requires an
// explicit local profile, parsed from the querycontract vocabulary.
func TestDrainValidateGenerationRetentionProfiles(t *testing.T) {
	t.Run("enabled skips profile check", func(t *testing.T) {
		cfg := maintenance.GenerationRetentionConfig{Enabled: true}
		if err := maintenance.ValidateGenerationRetentionConfig(drainEnv(nil), cfg); err != nil {
			t.Fatalf("maintenance.ValidateGenerationRetentionConfig() error = %v, want nil", err)
		}
	})
	for name, tc := range map[string]struct {
		profile string
		wantErr bool
	}{
		"authoritative passes": {profile: "local_authoritative"},
		"lightweight passes":   {profile: "local_lightweight"},
		"full stack passes":    {profile: "local_full_stack"},
		"unknown fails":        {profile: "remote", wantErr: true},
	} {
		t.Run(name, func(t *testing.T) {
			err := maintenance.ValidateGenerationRetentionConfig(
				drainEnv(map[string]string{queryProfileEnv: tc.profile}), maintenance.GenerationRetentionConfig{})
			if tc.wantErr != (err != nil) {
				t.Fatalf("maintenance.ValidateGenerationRetentionConfig(%q) error = %v, wantErr %v", tc.profile, err, tc.wantErr)
			}
		})
	}
}

// TestDrainWorkloadInstanceExistenceWiring covers
// cross_scope_readiness_wiring.go: the wired lookup answers from the
// contract-typed reader.
func TestDrainWorkloadInstanceExistenceWiring(t *testing.T) {
	reader := &fakeDrainReader{rows: []map[string]any{
		{"ready_workload_id": "w1", "ready_environment": "prod"},
		{"ready_workload_id": "", "ready_environment": "prod"},
	}}
	lookup := handlers.WorkloadInstanceExistenceFor(reader)
	graphLookup, ok := lookup.(instance.GraphExistenceLookup)
	if !ok {
		t.Fatalf("handlers.WorkloadInstanceExistenceFor() type = %T, want workloadinstance.GraphExistenceLookup", lookup)
	}
	got, err := graphLookup.ExistingAnchors(context.Background(), []instance.Anchor{
		{WorkloadID: "w1", Environment: "prod"},
	})
	if err != nil {
		t.Fatalf("ExistingAnchors() error = %v", err)
	}
	if _, ok := got[instance.Anchor{WorkloadID: "w1", Environment: "prod"}]; !ok || len(got) != 1 {
		t.Fatalf("ExistingAnchors() = %v, want exactly the w1/prod anchor", got)
	}
}

// TestDrainIdAnchorCensusReaderFallback covers run.go: the census prefers the
// raw port, falls back to the contract-typed decorated reader, and reports
// nil when neither is configured.
func TestDrainIdAnchorCensusReaderFallback(t *testing.T) {
	reader := &fakeDrainReader{rows: []map[string]any{{"n": 1}}}
	if got := idAnchorCensusReader(nil, reader); got == nil {
		t.Fatal("idAnchorCensusReader(nil, reader) = nil, want the decorated reader")
	} else if row, err := got.RunSingle(context.Background(), "RETURN 1 AS n", nil); err != nil || row["n"] != 1 {
		t.Fatalf("fallback RunSingle() = %v, %v; want {n:1}, nil", row, err)
	}
	if got := idAnchorCensusReader(nil, nil); got != nil {
		t.Fatalf("idAnchorCensusReader(nil, nil) = %v, want nil", got)
	}
}

// TestDrainRegisterGraphBackedGaugesNil covers provenance_gauge_wiring.go:
// with no read port and no orphan observer the gauge registration is a nil
// no-op, unchanged by the contract-typed parameter.
func TestDrainRegisterGraphBackedGaugesNil(t *testing.T) {
	got, err := apptelemetry.RegisterGraphBackedGauges(nil, nil, nil, nil, drainEnv(nil), nil)
	if err != nil || got != nil {
		t.Fatalf("apptelemetry.RegisterGraphBackedGauges(nil...) = %v, %v; want nil, nil", got, err)
	}
}

// TestDrainSearchVectorBuildRunnerDisabled covers
// search_vector_build_wiring.go: without an embedder configured the builder
// stays off, so the semanticsearch default-config path is never reached.
func TestDrainSearchVectorBuildRunnerDisabled(t *testing.T) {
	runner, err := maintenance.SearchVectorBuildRunnerFor(nil, drainEnv(nil), nil, nil)
	if err != nil || runner != nil {
		t.Fatalf("maintenance.SearchVectorBuildRunnerFor(disabled) = %v, %v; want nil, nil", runner, err)
	}
}

// TestDrainSearchVectorBuildRunnerWiresDefaults covers the enabled leg of the
// same file: the runner carries the semanticsearch default hybrid config
// fields the old query forwarder used to supply.
func TestDrainSearchVectorBuildRunnerWiresDefaults(t *testing.T) {
	getenv := drainEnv(map[string]string{searchembedruntime.EnvLocalEmbedder: "hash"})
	runner, err := maintenance.SearchVectorBuildRunnerFor(nil, getenv, nil, nil)
	if err != nil {
		t.Fatalf("maintenance.SearchVectorBuildRunnerFor() error = %v", err)
	}
	if runner == nil {
		t.Fatal("maintenance.SearchVectorBuildRunnerFor() = nil, want a runner for the hash embedder")
	}
	embeddingConfig, err := searchembedruntime.ConfigFromEnv(getenv, nil)
	if err != nil {
		t.Fatalf("ConfigFromEnv() error = %v", err)
	}
	if runner.Config.ProviderProfileID != embeddingConfig.ProviderProfileID ||
		runner.Config.SourceClass != embeddingConfig.SourceClass ||
		runner.Config.EmbeddingModelID != embeddingConfig.EmbeddingModelID ||
		runner.Config.VectorIndexVersion != embeddingConfig.VectorIndexVersion {
		t.Fatalf("runner config = %+v, want identity fields of %+v", runner.Config, embeddingConfig)
	}
}

func TestOpenReducerQueueObserverRoutesStandbyAndFallsBackToPrimary(t *testing.T) {
	t.Parallel()

	primary := sql.OpenDB(emptySQLDBConnector{})
	t.Cleanup(func() { _ = primary.Close() })

	t.Run("falls back to primary when no standby configured", func(t *testing.T) {
		t.Parallel()
		queueObserver, gaugeDB, closeFn, err := apptelemetry.OpenReducerQueueObserver(
			context.Background(),
			func(key string) string {
				if key == "ESHU_POSTGRES_DSN" {
					return "postgres://primary.example:5432/eshu?sslmode=disable"
				}
				return ""
			},
			primary,
			nil,
		)
		if err != nil {
			t.Fatalf("apptelemetry.OpenReducerQueueObserver() error = %v, want nil", err)
		}
		defer func() { _ = closeFn() }()
		if queueObserver == nil {
			t.Fatal("observer = nil, want *observer.QueueObserverStore")
		}
		if gaugeDB != primary {
			t.Fatalf("gaugeDB = %p, want primary %p fallback", gaugeDB, primary)
		}
	})

	t.Run("routes gauge observer to distinct standby reader while leaving primary untouched", func(t *testing.T) {
		t.Parallel()
		var queueObserver *observer.QueueObserverStore
		var gaugeDB *sql.DB
		var closeFn func() error
		var err error
		queueObserver, gaugeDB, closeFn, err = apptelemetry.OpenReducerQueueObserver(
			context.Background(),
			func(key string) string {
				switch key {
				case "ESHU_POSTGRES_DSN":
					return "postgres://primary.example:5432/eshu?sslmode=disable"
				case "ESHU_POSTGRES_READ_DSN":
					return "postgres://standby.example:5432/eshu?sslmode=disable"
				case "ESHU_POSTGRES_READ_TOPOLOGY":
					return "standby"
				default:
					return ""
				}
			},
			primary,
			nil,
		)
		if err != nil {
			t.Fatalf("apptelemetry.OpenReducerQueueObserver(standby) error = %v, want nil", err)
		}
		defer func() { _ = closeFn() }()
		if queueObserver == nil {
			t.Fatal("observer = nil, want *observer.QueueObserverStore")
		}
		if gaugeDB == nil || gaugeDB == primary {
			t.Fatalf("gaugeDB = %p, want distinct standby *sql.DB (primary=%p)", gaugeDB, primary)
		}
	})
}

func TestRegisterReducerObservableGaugesWiresStandbyAndClosesOnRefresherStop(t *testing.T) {
	t.Parallel()

	primary := sql.OpenDB(emptySQLDBConnector{})
	t.Cleanup(func() { _ = primary.Close() })

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })

	instruments, err := telemetry.NewInstruments(provider.Meter("reducer-test"))
	if err != nil {
		t.Fatalf("telemetry.NewInstruments() error = %v", err)
	}

	activeWorkers := new(atomic.Int64)
	graphRefresher, postgresRefresher, err := registerReducerObservableGauges(
		context.Background(),
		instruments,
		provider.Meter("reducer-test"),
		primary,
		activeWorkers,
		nil,
		nil,
		func(key string) string {
			switch key {
			case "ESHU_POSTGRES_DSN":
				return "postgres://primary.example:5432/eshu?sslmode=disable"
			case "ESHU_POSTGRES_READ_DSN":
				return "postgres://standby.example:5432/eshu?sslmode=disable"
			case "ESHU_POSTGRES_READ_TOPOLOGY":
				return "standby"
			case "ESHU_POSTGRES_GAUGE_REFRESH_INTERVAL":
				return "10s"
			case "ESHU_POSTGRES_GAUGE_REFRESH_TIMEOUT":
				return "50ms"
			default:
				return ""
			}
		},
		nil,
	)
	if err != nil {
		t.Fatalf("registerReducerObservableGauges() error = %v", err)
	}
	if postgresRefresher == nil {
		t.Fatal("postgresRefresher = nil, want non-nil refresher")
	}
	if !apptelemetry.HasPostgresGaugeCloser(postgresRefresher) {
		t.Fatal("expected standby closer attached to postgresRefresher")
	}

	ctx, cancel := context.WithCancel(context.Background())
	waitGraph := apptelemetry.StartGraphGaugeRefresher(ctx, graphRefresher)
	waitPostgres := apptelemetry.StartPostgresGaugeRefresher(ctx, postgresRefresher)
	cancel()
	waitGraph()
	waitPostgres()

	if apptelemetry.HasPostgresGaugeCloser(postgresRefresher) {
		t.Fatal("expected standby closer to be invoked and removed when waitPostgres() finished")
	}
}

// TestCanonicalQuiescenceCheckerNamesItsBlockers pins the #7133 wiring: the
// code-call runner names blocking scopes only through an optional type
// assertion, so if the production checker stopped implementing the describer
// port the lane-blocked log would silently lose its scope ids.
func TestCanonicalQuiescenceCheckerNamesItsBlockers(t *testing.T) {
	t.Parallel()

	var checker projection.CanonicalCodeQuiescenceChecker = observer.NewReducerGraphDrain(nil)
	if _, ok := checker.(projection.CanonicalCodeQuiescenceDescriber); !ok {
		t.Fatal("observer.ReducerGraphDrain does not implement projection.CanonicalCodeQuiescenceDescriber")
	}
}

// TestBuildReducerServiceWiresTheQueueRetryBudget guards the #8826 wiring: the
// Service decides deferred versus failed for an expected wait from
// RetryMaxAttempts, so it must equal the budget the queue dead-letters at.
// Dropping the assignment in buildReducerService leaves the field zero, which
// reads as the default of 3 and silently ignores an operator's
// ESHU_REDUCER_MAX_ATTEMPTS; the value 5 here fails that regression.
func TestBuildReducerServiceWiresTheQueueRetryBudget(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		env  map[string]string
		want int
	}{
		"configured": {env: map[string]string{"ESHU_REDUCER_MAX_ATTEMPTS": "5"}, want: 5},
		"default":    {env: map[string]string{}, want: 3},
	} {
		db := txFakeReducerDB{fakeReducerDB: &fakeReducerDB{}}
		service, err := buildReducerService(context.Background(), db, stubGraphExecutor{}, stubCypherExecutor{},
			intentsstore.NewSharedIntentStore(db.fakeReducerDB), stubCypherReader{}, stubCypherReader{},
			func(key string) string { return tc.env[key] }, nil, nil, nil, nil)
		if err != nil {
			t.Fatalf("%s: buildReducerService() error = %v", name, err)
		}
		if service.RetryMaxAttempts != tc.want {
			t.Fatalf("%s: Service.RetryMaxAttempts = %d, want %d", name, service.RetryMaxAttempts, tc.want)
		}
	}
}

func TestBuildReducerServiceWorkWakeLeavesUntypedNilWhenDisabledOrEmptyDSN(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		env  map[string]string
	}{
		{
			name: "empty_dsn",
			env:  map[string]string{},
		},
		{
			name: "explicitly_disabled_with_dsn",
			env: map[string]string{
				"ESHU_POSTGRES_DSN":      "postgres://eshu:eshu@127.0.0.1:5432/eshu?sslmode=disable",
				"ESHU_WORK_WAKE_ENABLED": "false",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			database := &fakeReducerTransactionalDB{}
			service, err := buildReducerService(
				context.Background(),
				database,
				stubGraphExecutor{},
				stubCypherExecutor{},
				intentsstore.NewSharedIntentStore(database),
				stubCypherReader{},
				stubCypherReader{},
				obligationConsumerDisabledGetenv(func(key string) string { return tc.env[key] }),
				nil,
				nil,
				nil,
				nil,
			)
			if err != nil {
				t.Fatalf("buildReducerService() error = %v, want nil", err)
			}
			if service.WorkWake != nil {
				t.Fatalf("service.WorkWake = %#v (%T), want untyped nil", service.WorkWake, service.WorkWake)
			}
			if service.FallbackPollInterval != 0 {
				t.Fatalf("service.FallbackPollInterval = %v, want 0", service.FallbackPollInterval)
			}
		})
	}
}

func TestBuildReducerServiceWorkWakeWiredWhenEnabledWithDSN(t *testing.T) {
	t.Parallel()

	env := map[string]string{
		"ESHU_POSTGRES_DSN":      "postgres://eshu:eshu@127.0.0.1:5432/eshu?sslmode=disable",
		"ESHU_WORK_WAKE_ENABLED": "true",
	}
	database := &fakeReducerTransactionalDB{}
	service, err := buildReducerService(
		context.Background(),
		database,
		stubGraphExecutor{},
		stubCypherExecutor{},
		intentsstore.NewSharedIntentStore(database),
		stubCypherReader{},
		stubCypherReader{},
		obligationConsumerDisabledGetenv(func(key string) string { return env[key] }),
		nil,
		nil,
		nil,
		nil,
	)
	if err != nil {
		t.Fatalf("buildReducerService() error = %v, want nil", err)
	}
	if service.WorkWake == nil {
		t.Fatal("service.WorkWake = nil, want non-nil listener")
	}
	if service.FallbackPollInterval != 3*time.Second {
		t.Fatalf("service.FallbackPollInterval = %v, want 3s", service.FallbackPollInterval)
	}
}

// TestInvariantViolationReporterWired pins the #12388 wiring for the reducer
// binary: every non-test Go file in this package that builds telemetry
// instruments must install the production invariant violation reporter after
// the build, because the telemetry package itself cannot import
// go/internal/contract/invariant (leaf ban). A run path that drops or reorders the
// line logs violations without counting them on
// eshu_dp_runtime_invariant_violations_total.
func TestInvariantViolationReporterWired(t *testing.T) {
	t.Parallel()

	_, filename, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller() failed")
	}
	dir := filepath.Dir(filename)
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir(%s): %v", dir, err)
	}
	const (
		buildInstruments = "telemetry.NewInstruments("
		installReporter  = "invariant.SetViolationReporter(telemetry.InvariantReporter("
	)
	checked := 0
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("ReadFile(%s): %v", name, err)
		}
		body := string(data)
		build := strings.Index(body, buildInstruments)
		if build < 0 {
			continue
		}
		checked++
		install := strings.Index(body, installReporter)
		switch {
		case install < 0:
			t.Errorf("%s builds telemetry instruments without installing the invariant violation reporter", name)
		case install < build:
			t.Errorf("%s installs the invariant reporter before building instruments; violations would miss the registry", name)
		}
	}
	if checked == 0 {
		t.Fatal("no package file builds telemetry instruments; the check looked at nothing")
	}
}
