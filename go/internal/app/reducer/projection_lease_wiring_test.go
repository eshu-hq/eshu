// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/app/reducer/maintenance"
	"github.com/eshu-hq/eshu/go/internal/contract/clock"

	"github.com/eshu-hq/eshu/go/internal/reducer/code/call/projection"
	"github.com/eshu-hq/eshu/go/internal/reducer/code/dependency"
	worker "github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/worker"
	runtimecfg "github.com/eshu-hq/eshu/go/internal/runtime"
	reachabilitystore "github.com/eshu-hq/eshu/go/internal/storage/postgres/code/reachability"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	intentsstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/intents"
	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const codeCallProjectionLeaseOwnerHelperEnv = "ESHU_TEST_CODE_CALL_PROJECTION_LEASE_OWNER_HELPER"

func TestCodeCallProjectionLeaseOwnerDiffersAcrossProcessBoots(t *testing.T) {
	if os.Getenv(codeCallProjectionLeaseOwnerHelperEnv) == "1" {
		fmt.Println(loadCodeCallProjectionConfig(func(string) string { return "" }).LeaseOwner)
		return
	}

	first := codeCallProjectionLeaseOwnerFromHelperProcess(t)
	second := codeCallProjectionLeaseOwnerFromHelperProcess(t)
	if first == second {
		t.Fatalf("code-call projection lease owner reused across process boots: %q", first)
	}
	firstParts := strings.Split(first, ":")
	secondParts := strings.Split(second, ":")
	firstNonce := firstParts[len(firstParts)-1]
	secondNonce := secondParts[len(secondParts)-1]
	if firstNonce == secondNonce {
		t.Fatalf("code-call projection boot nonce reused across process boots: %q", firstNonce)
	}
}

func codeCallProjectionLeaseOwnerFromHelperProcess(t *testing.T) string {
	t.Helper()
	command := exec.Command(os.Args[0], "-test.run=^TestCodeCallProjectionLeaseOwnerDiffersAcrossProcessBoots$")
	command.Env = append(os.Environ(), codeCallProjectionLeaseOwnerHelperEnv+"=1")
	var output bytes.Buffer
	command.Stdout = &output
	command.Stderr = &output
	if err := command.Run(); err != nil {
		t.Fatalf("code-call projection lease owner helper process: %v: %s", err, output.String())
	}
	for _, line := range strings.Split(output.String(), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, projection.DefaultLeaseOwnerPrefix+":") {
			return line
		}
	}
	t.Fatalf("code-call projection lease owner helper output omitted owner: %q", output.String())
	return ""
}

// TestCodeReachabilityProjectionIdleTuningDefaults pins the #10870 idle
// defaults: a 30s backoff cap (the intent-completion-driven pickup bound), a
// 15m full-query audit (every other transition bound), and the probe enabled.
func TestCodeReachabilityProjectionIdleTuningDefaults(t *testing.T) {
	t.Parallel()

	maxPoll, audit, disabled := loadCodeReachabilityProjectionIdleTuning(activationEnv(map[string]string{}))
	if maxPoll != 30*time.Second {
		t.Fatalf("maxPollInterval = %v, want 30s", maxPoll)
	}
	if audit != 15*time.Minute {
		t.Fatalf("auditInterval = %v, want 15m", audit)
	}
	if disabled {
		t.Fatal("idleProbeDisabled = true, want false (probe enabled by default)")
	}
}

// TestCodeReachabilityProjectionIdleTuningFlowsFromEnv pins the three #10870
// knobs flowing from the environment, with unparsable values falling back to
// the package defaults without failing startup.
func TestCodeReachabilityProjectionIdleTuningFlowsFromEnv(t *testing.T) {
	t.Parallel()

	maxPoll, audit, disabled := loadCodeReachabilityProjectionIdleTuning(activationEnv(map[string]string{
		codeReachabilityProjectionMaxPollIntervalEnv: "45s",
		codeReachabilityProjectionAuditIntervalEnv:   "5m",
		codeReachabilityProjectionIdleProbeEnv:       "false",
	}))
	if maxPoll != 45*time.Second {
		t.Fatalf("maxPollInterval = %v, want 45s", maxPoll)
	}
	if audit != 5*time.Minute {
		t.Fatalf("auditInterval = %v, want 5m", audit)
	}
	if !disabled {
		t.Fatal("idleProbeDisabled = false, want true (kill-switch false disables the probe)")
	}

	maxPoll, audit, disabled = loadCodeReachabilityProjectionIdleTuning(activationEnv(map[string]string{
		codeReachabilityProjectionMaxPollIntervalEnv: "not-a-duration",
		codeReachabilityProjectionAuditIntervalEnv:   "-3m",
		codeReachabilityProjectionIdleProbeEnv:       "maybe",
	}))
	if maxPoll != 30*time.Second {
		t.Fatalf("maxPollInterval = %v, want 30s fallback", maxPoll)
	}
	if audit != 15*time.Minute {
		t.Fatalf("auditInterval = %v, want 15m fallback", audit)
	}
	if disabled {
		t.Fatal("idleProbeDisabled = true, want false fallback (probe stays enabled)")
	}
}

// TestCodeReachabilityProjectionRunnerWiresIdleTuning proves the For
// function carries the shared poll config plus the #10870 idle knobs and
// instruments into the runner.
func TestCodeReachabilityProjectionRunnerWiresIdleTuning(t *testing.T) {
	t.Parallel()

	db := activationWiringDB{t: t}
	sharedCfg := worker.RunnerConfig{
		PollInterval: 500 * time.Millisecond,
		BatchLimit:   10,
	}
	runner := codeReachabilityProjectionRunnerFor(db, sharedCfg, 4,
		activationEnv(map[string]string{
			codeReachabilityProjectionMaxPollIntervalEnv: "45s",
			codeReachabilityProjectionAuditIntervalEnv:   "5m",
		}),
		&telemetry.Instruments{},
		nil)
	if runner == nil {
		t.Fatal("codeReachabilityProjectionRunnerFor returned nil")
	}
	if got := runner.Config.PollInterval; got != 500*time.Millisecond {
		t.Fatalf("PollInterval = %v, want the shared 500ms", got)
	}
	if got := runner.Config.MaxPollInterval; got != 45*time.Second {
		t.Fatalf("MaxPollInterval = %v, want 45s", got)
	}
	if got := runner.Config.AuditInterval; got != 5*time.Minute {
		t.Fatalf("AuditInterval = %v, want 5m", got)
	}
	if runner.Config.DisableIdleProbe {
		t.Fatal("DisableIdleProbe = true, want false by default")
	}
	if runner.Instruments == nil {
		t.Fatal("Instruments = nil, want the shared instruments")
	}
	if runner.InputLoader == nil || runner.RowWriter == nil {
		t.Fatal("InputLoader/RowWriter must both be the Postgres store")
	}
}

func TestCodeReachabilityProjectionRunnerWiresDeltaLoadObserver(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
	instruments, err := telemetry.NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}

	runner := codeReachabilityProjectionRunnerFor(
		activationWiringDB{t: t},
		worker.RunnerConfig{PollInterval: time.Second, BatchLimit: 5},
		2,
		activationEnv(map[string]string{}),
		instruments,
		nil,
	)
	store, ok := runner.InputLoader.(*reachabilitystore.CodeReachabilityStore)
	if !ok {
		t.Fatalf("InputLoader = %T, want *reachabilitystore.CodeReachabilityStore", runner.InputLoader)
	}
	if store.DeltaLoadObserver == nil {
		t.Fatal("DeltaLoadObserver = nil, want instruments.RecordCodeReachabilityDeltaLoad wired")
	}
	store.DeltaLoadObserver(context.Background(), reachabilitystore.DeltaLoadOutcomeLoaded)
	store.DeltaLoadObserver(context.Background(), reachabilitystore.DeltaLoadOutcomeBaseUnavailable)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	got := map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "eshu_dp_code_reachability_delta_loads_total" {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("metric data = %T, want Sum[int64]", m.Data)
			}
			for _, dp := range sum.DataPoints {
				for _, attr := range dp.Attributes.ToSlice() {
					if string(attr.Key) == "outcome" {
						got[attr.Value.AsString()] += dp.Value
					}
				}
			}
		}
	}
	if got["loaded"] != 1 || got["base_unavailable"] != 1 {
		t.Fatalf("eshu_dp_code_reachability_delta_loads_total = %v, want loaded=1 base_unavailable=1", got)
	}
}

func TestBuildReducerServiceWiresCodeValueFlowStaleCleanup(t *testing.T) {
	t.Parallel()

	db := &fakeReducerTransactionalDB{}
	service, err := buildReducerService(
		context.Background(),
		db,
		stubGraphExecutor{},
		stubCypherExecutor{},
		intentsstore.NewSharedIntentStore(db),
		stubCypherReader{},
		stubCypherReader{},
		obligationConsumerDisabledGetenv(func(string) string { return "" }),
		nil,
		nil,
		nil,
		nil,
	)
	if err != nil {
		t.Fatalf("buildReducerService() error = %v, want nil", err)
	}
	if service.CodeValueFlowStaleCleanupRunner == nil {
		t.Fatal("buildReducerService() code value-flow stale cleanup runner = nil, want non-nil")
	}
	if service.CodeValueFlowStaleCleanupRunner.LeaseManager == nil {
		t.Fatal("buildReducerService() code value-flow stale cleanup lease manager = nil, want non-nil")
	}
	if got := service.CodeValueFlowStaleCleanupRunner.Config.LeaseOwner; !strings.HasPrefix(got, "code-value-flow-stale-cleanup-runner:") {
		t.Fatalf("buildReducerService() code value-flow stale cleanup lease owner = %q, want per-process owner", got)
	}
	if got := service.CodeValueFlowStaleCleanupRunner.Config.DeleteBatchLimit; got <= 0 {
		t.Fatalf("buildReducerService() code value-flow stale cleanup delete batch limit = %d, want positive", got)
	}
}

const repoDependencyLeaseOwnerHelperEnv = "ESHU_TEST_REPO_DEPENDENCY_LEASE_OWNER_HELPER"

func TestRepoDependencyLeaseOwnerDiffersAcrossProcessBoots(t *testing.T) {
	if os.Getenv(repoDependencyLeaseOwnerHelperEnv) == "1" {
		fmt.Println(loadRepoDependencyProjectionConfig(
			func(string) string { return "" }, runtimecfg.GraphBackendNeo4j,
		).LeaseOwner)
		return
	}

	first := repoDependencyLeaseOwnerFromHelperProcess(t)
	second := repoDependencyLeaseOwnerFromHelperProcess(t)
	if first == second {
		t.Fatalf("lease owner reused across process boots: %q", first)
	}
	if !strings.HasPrefix(first, defaultRepoDependencyProjectionLeaseOwner+":") ||
		!strings.HasPrefix(second, defaultRepoDependencyProjectionLeaseOwner+":") {
		t.Fatalf("lease owner prefixes = %q / %q, want configured default prefix", first, second)
	}
}

func repoDependencyLeaseOwnerFromHelperProcess(t *testing.T) string {
	t.Helper()
	command := exec.Command(os.Args[0], "-test.run=^TestRepoDependencyLeaseOwnerDiffersAcrossProcessBoots$")
	command.Env = append(os.Environ(), repoDependencyLeaseOwnerHelperEnv+"=1")
	var stdout bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stdout
	if err := command.Run(); err != nil {
		t.Fatalf("lease owner helper process: %v: %s", err, stdout.String())
	}
	for _, line := range strings.Split(stdout.String(), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, defaultRepoDependencyProjectionLeaseOwner+":") {
			return line
		}
	}
	t.Fatalf("lease owner helper output omitted owner: %q", stdout.String())
	return ""
}

// replayFreshnessWiringDB answers only the generation-freshness read: the
// scope's active generation is "gen-active" and the queried generation is a
// superseded, older one.
type replayFreshnessWiringDB struct{ freshnessQueries int }

func (d *replayFreshnessWiringDB) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	if !strings.Contains(query, "FROM ingestion_scopes AS scope") {
		return nil, sql.ErrNoRows
	}
	d.freshnessQueries++
	return &replayFreshnessWiringRows{}, nil
}

func (*replayFreshnessWiringDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, sql.ErrConnDone
}

type replayFreshnessWiringRows struct{ read bool }

func (r *replayFreshnessWiringRows) Next() bool {
	if r.read {
		return false
	}
	r.read = true
	return true
}

func (*replayFreshnessWiringRows) Scan(dest ...any) error {
	*dest[0].(*sql.NullString) = sql.NullString{String: "gen-active", Valid: true}
	*dest[1].(*sql.NullString) = sql.NullString{String: "superseded", Valid: true}
	*dest[2].(*bool) = false
	return nil
}

func (*replayFreshnessWiringRows) Err() error   { return nil }
func (*replayFreshnessWiringRows) Close() error { return nil }

// TestNewRepoDependencyProjectionRunnerWiresGenerationFreshness guards the
// composition root for #7670: without the freshness seam the runner replays
// every accepted generation, and one retired by recover-generations
// quarantines the lane every cycle.
func TestNewRepoDependencyProjectionRunnerWiresGenerationFreshness(t *testing.T) {
	t.Parallel()

	database := &replayFreshnessWiringDB{}
	runner := newRepoDependencyProjectionRunner(
		intentsstore.NewSharedIntentStore(database), database, nil, reducerqueue.ReducerQueue{},
		nil, nil, nil, dependency.RepoDependencyProjectionRunnerConfig{}, nil, nil, nil,
	)
	if runner.GenerationFreshness == nil {
		t.Fatal("RepoDependencyProjectionRunner.GenerationFreshness is nil, want the Postgres freshness check")
	}
	current, err := runner.GenerationFreshness(context.Background(), "scope-1", "gen-retired")
	if err != nil {
		t.Fatalf("GenerationFreshness() error = %v, want nil", err)
	}
	if current {
		t.Fatal("GenerationFreshness(gen-retired) = true, want false for a superseded generation")
	}
	if database.freshnessQueries != 1 {
		t.Fatalf("freshness queries = %d, want 1", database.freshnessQueries)
	}
}

const sharedProjectionLeaseOwnerHelperEnv = "ESHU_TEST_SHARED_PROJECTION_LEASE_OWNER_HELPER"

func TestBuildReducerServiceWiresSharedProjectionLeaseOwner(t *testing.T) {
	t.Parallel()

	db := &fakeReducerTransactionalDB{}
	service, err := buildReducerService(
		context.Background(),
		db,
		stubGraphExecutor{},
		stubCypherExecutor{},
		intentsstore.NewSharedIntentStore(db),
		stubCypherReader{},
		stubCypherReader{},
		obligationConsumerDisabledGetenv(func(name string) string {
			if name == sharedProjectionLeaseOwnerEnv {
				return "shared-wiring-test"
			}
			return ""
		}),
		nil,
		nil,
		nil,
		nil,
	)
	if err != nil {
		t.Fatalf("buildReducerService() error = %v, want nil", err)
	}
	if got := service.SharedProjectionRunner.Config.LeaseOwner; !strings.HasPrefix(got, "shared-wiring-test:") {
		t.Fatalf("buildReducerService() shared projection lease owner = %q, want configured prefix plus process identity", got)
	}
}

func TestLoadSharedProjectionLeaseOwnerUsesStableProcessIdentity(t *testing.T) {
	t.Parallel()

	getenv := func(name string) string {
		if name == sharedProjectionLeaseOwnerEnv {
			return "operator-prefix"
		}
		return ""
	}
	first := loadSharedProjectionLeaseOwner(getenv)
	second := loadSharedProjectionLeaseOwner(getenv)
	if first != second {
		t.Fatalf("shared projection lease owner changed within one process boot: %q != %q", first, second)
	}
	if first == "operator-prefix" || !strings.HasPrefix(first, "operator-prefix:") {
		t.Fatalf("shared projection lease owner = %q, want operator prefix plus per-process identity", first)
	}
	parts := strings.Split(first, ":")
	if len(parts) < 4 || strings.TrimSpace(parts[len(parts)-3]) == "" ||
		strings.TrimSpace(parts[len(parts)-2]) == "" || strings.TrimSpace(parts[len(parts)-1]) == "" {
		t.Fatalf("shared projection lease owner = %q, want non-empty hostname, pid, and boot nonce suffix", first)
	}
	if parts[len(parts)-2] != strconv.Itoa(os.Getpid()) {
		t.Fatalf("shared projection lease owner = %q, want current process pid before boot nonce", first)
	}
	if len(parts[len(parts)-1]) < 16 {
		t.Fatalf("shared projection lease owner = %q, want boot-unique nonce", first)
	}
}

func TestSharedProjectionLeaseOwnerDiffersAcrossProcessBoots(t *testing.T) {
	if os.Getenv(sharedProjectionLeaseOwnerHelperEnv) == "1" {
		fmt.Println(loadSharedProjectionLeaseOwner(func(string) string { return "" }))
		return
	}

	first := sharedProjectionLeaseOwnerFromHelperProcess(t)
	second := sharedProjectionLeaseOwnerFromHelperProcess(t)
	if first == second {
		t.Fatalf("shared projection lease owner reused across process boots: %q", first)
	}
	if !strings.HasPrefix(first, worker.DefaultLeaseOwnerPrefix+":") ||
		!strings.HasPrefix(second, worker.DefaultLeaseOwnerPrefix+":") {
		t.Fatalf("shared projection lease owner prefixes = %q / %q, want configured default prefix", first, second)
	}
	firstParts := strings.Split(first, ":")
	secondParts := strings.Split(second, ":")
	firstNonce := firstParts[len(firstParts)-1]
	secondNonce := secondParts[len(secondParts)-1]
	if firstNonce == secondNonce {
		t.Fatalf("shared projection boot nonce reused across process boots: %q", firstNonce)
	}
}

func TestProjectionLeaseOwnerBootNonceIsIndependentOfProcessID(t *testing.T) {
	first := maintenance.NewProjectionLeaseOwnerBootNonce()
	second := maintenance.NewProjectionLeaseOwnerBootNonce()
	if first == second {
		t.Fatalf("projection lease owner boot nonce generator reused %q within one process", first)
	}
}

func sharedProjectionLeaseOwnerFromHelperProcess(t *testing.T) string {
	t.Helper()
	command := exec.Command(os.Args[0], "-test.run=^TestSharedProjectionLeaseOwnerDiffersAcrossProcessBoots$")
	command.Env = append(os.Environ(), sharedProjectionLeaseOwnerHelperEnv+"=1")
	var output bytes.Buffer
	command.Stdout = &output
	command.Stderr = &output
	if err := command.Run(); err != nil {
		t.Fatalf("shared projection lease owner helper process: %v: %s", err, output.String())
	}
	for _, line := range strings.Split(output.String(), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, worker.DefaultLeaseOwnerPrefix+":") {
			return line
		}
	}
	t.Fatalf("shared projection lease owner helper output omitted owner: %q", output.String())
	return ""
}

// TestIdentityCacheWaitBoundIsOneHeartbeatOfTheQueueLease pins the real wiring,
// not a constant against its own definition (#7805). The bound on how long a
// caller waits inside the identity epoch cache is the reducer's heartbeat
// interval. The work queue the reducer actually builds (configureReducerQueue)
// must carry a lease whose half is exactly reducerHeartbeatInterval, the value
// handed to the cache and the value the service heartbeats at. If someone
// changes the queue's lease without the heartbeat, or the reverse, this fails.
func TestIdentityCacheWaitBoundIsOneHeartbeatOfTheQueueLease(t *testing.T) {
	t.Parallel()

	queue, err := configureReducerQueue(
		nil,
		runtimecfg.RetryPolicyConfig{},
		nil,
		func(string) string { return "" },
		clock.System(),
		nil,
		nil,
	)
	if err != nil {
		t.Fatalf("configureReducerQueue: %v", err)
	}
	if got, want := queue.LeaseDuration/2, reducerHeartbeatInterval; got != want {
		t.Fatalf("queue lease / 2 = %v, want reducerHeartbeatInterval %v: the cache bound and the service heartbeat must derive from the queue's own lease", got, want)
	}
}

func TestIdentityCacheMaxBytes(t *testing.T) {
	t.Parallel()

	// Unset → default (0 = use default)
	if got := identityCacheMaxBytes(func(string) string { return "" }); got != 0 {
		t.Fatalf("identityCacheMaxBytes(unset) = %d, want 0 (use default)", got)
	}

	// Negative → disable
	if got := identityCacheMaxBytes(func(string) string { return "-1" }); got != -1 {
		t.Fatalf("identityCacheMaxBytes(-1) = %d, want -1 (disable)", got)
	}

	// Zero → use default
	if got := identityCacheMaxBytes(func(string) string { return "0" }); got != 0 {
		t.Fatalf("identityCacheMaxBytes(0) = %d, want 0 (use default)", got)
	}

	// Positive override
	if got := identityCacheMaxBytes(func(string) string { return "1048576" }); got != 1048576 {
		t.Fatalf("identityCacheMaxBytes(1048576) = %d, want 1048576", got)
	}

	// Invalid → use default
	if got := identityCacheMaxBytes(func(string) string { return "not-a-number" }); got != 0 {
		t.Fatalf("identityCacheMaxBytes(invalid) = %d, want 0 (use default)", got)
	}
}

func TestBuildReducerServiceWiresIdentityCacheEnvDisable(t *testing.T) {
	t.Parallel()

	// ESHU_IDENTITY_CACHE_MAX_BYTES=-1 → cache disabled, service still builds.
	_, err := buildReducerService(
		context.Background(),
		&fakeReducerTransactionalDB{},
		stubGraphExecutor{},
		stubCypherExecutor{},
		intentsstore.NewSharedIntentStore(&fakeReducerTransactionalDB{}),
		stubCypherReader{},
		stubCypherReader{},
		obligationConsumerDisabledGetenv(func(key string) string {
			if key == "ESHU_IDENTITY_CACHE_MAX_BYTES" {
				return "-1"
			}
			return ""
		}),
		nil, nil, nil, nil,
	)
	if err != nil {
		t.Fatalf("buildReducerService() error = %v, want nil (cache disabled via env)", err)
	}
}
