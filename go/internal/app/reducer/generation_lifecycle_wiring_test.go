// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"log/slog"
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	noopmetric "go.opentelemetry.io/otel/metric/noop"
	nooptrace "go.opentelemetry.io/otel/trace/noop"

	"github.com/eshu-hq/eshu/go/internal/app/reducer/maintenance"

	"github.com/eshu-hq/eshu/go/internal/reducer/engine"
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/worker"
	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/obligation"
	"github.com/eshu-hq/eshu/go/internal/reducer/workload/cross/repo"
	runtimeprofile "github.com/eshu-hq/eshu/go/internal/runtime/profile"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/activation"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	pgingestion "github.com/eshu-hq/eshu/go/internal/storage/postgres/ingestion"
	intentsstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/intents"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// activationWiringDB satisfies db.ExecQueryer and, when transactional is
// set, db.Beginner; it fails the test on any statement.
type activationWiringDB struct {
	t *testing.T
}

func (d activationWiringDB) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	d.t.Fatal("wiring must not query")
	return nil, nil
}

func (d activationWiringDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	d.t.Fatal("wiring must not exec")
	return nil, nil
}

type activationWiringTxDB struct{ activationWiringDB }

func (d activationWiringTxDB) Begin(context.Context) (db.Transaction, error) {
	d.t.Fatal("wiring must not begin")
	return nil, nil
}

func activationEnv(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func TestActivationObligationConsumerIsEnabledByDefault(t *testing.T) {
	t.Parallel()
	runner, err := maintenance.ActivationObligationRunnerFor(activationEnv(map[string]string{}),
		activationWiringTxDB{activationWiringDB{t}}, nil, nil, nil)
	if err != nil || runner == nil {
		t.Fatalf("unset %s: runner=%v err=%v, want enabled by default", activationObligationConsumerEnabledEnv, runner, err)
	}
	for _, value := range []string{"false", "0"} {
		runner, err := maintenance.ActivationObligationRunnerFor(activationEnv(map[string]string{
			activationObligationConsumerEnabledEnv: value,
		}), activationWiringTxDB{activationWiringDB{t}}, nil, nil, nil)
		if err != nil || runner != nil {
			t.Fatalf("%s=%q: runner=%v err=%v, want disabled", activationObligationConsumerEnabledEnv, value, runner, err)
		}
	}
	// Unparsable values fall back to the default (enabled), like the other
	// reducer maintenance knobs.
	runner, err = maintenance.ActivationObligationRunnerFor(activationEnv(map[string]string{
		activationObligationConsumerEnabledEnv: "not-a-bool",
	}), activationWiringTxDB{activationWiringDB{t}}, nil, nil, nil)
	if err != nil || runner == nil {
		t.Fatalf("%s=%q: runner=%v err=%v, want enabled by fallback default", activationObligationConsumerEnabledEnv, "not-a-bool", runner, err)
	}
}

func TestActivationObligationConsumerWiresTheTargetedMaintainer(t *testing.T) {
	t.Parallel()
	runner, err := maintenance.ActivationObligationRunnerFor(activationEnv(map[string]string{
		activationObligationConsumerEnabledEnv: "true",
	}), activationWiringTxDB{activationWiringDB{t}}, nil, nil, nil)
	if err != nil || runner == nil {
		t.Fatalf("enabled consumer: runner=%v err=%v", runner, err)
	}
	if _, ok := runner.Maintainer.(pgingestion.ActivationMaintainer); !ok {
		t.Fatalf("maintainer = %T, want the partition-scoped pgingestion.ActivationMaintainer", runner.Maintainer)
	}
	if _, ok := runner.Store.(activation.RunnerStore); !ok {
		t.Fatalf("store = %T, want activation.RunnerStore", runner.Store)
	}
	owner := runner.Config.Owner
	if !strings.HasPrefix(owner, "activation-obligation-consumer:") || !strings.Contains(owner, ":"+strconv.Itoa(os.Getpid())+":") {
		t.Fatalf("lease owner = %q, want a process-unique activation-obligation-consumer owner", owner)
	}
}

// TestActivationObligationConsumerKnobsFlowIntoConfig pins the #7638 item-2
// tuning knobs: valid durations and worker counts flow into the runner
// Config, while empty or unparsable values fall back to the owning package's
// defaults (lease 30m interim) without failing startup. A disabled consumer
// still yields no runner even when the knobs are set.
func TestActivationObligationConsumerKnobsFlowIntoConfig(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		env         map[string]string
		wantLease   time.Duration
		wantPoll    time.Duration
		wantWorkers int
		wantNil     bool
	}{
		{
			name:        "defaults when knobs unset",
			env:         map[string]string{activationObligationConsumerEnabledEnv: "true"},
			wantLease:   obligation.DefaultActivationLease,
			wantPoll:    obligation.DefaultActivationPollInterval,
			wantWorkers: obligation.DefaultActivationWorkers,
		},
		{
			name: "valid overrides flow into config",
			env: map[string]string{
				activationObligationConsumerEnabledEnv: "true",
				activationObligationLeaseEnv:           "5m",
				activationObligationPollIntervalEnv:    "30s",
				activationObligationWorkersEnv:         "4",
			},
			wantLease:   5 * time.Minute,
			wantPoll:    30 * time.Second,
			wantWorkers: 4,
		},
		{
			name: "invalid values fall back to defaults",
			env: map[string]string{
				activationObligationConsumerEnabledEnv: "true",
				activationObligationLeaseEnv:           "not-a-duration",
				activationObligationPollIntervalEnv:    "0",
				activationObligationWorkersEnv:         "-2",
			},
			wantLease:   obligation.DefaultActivationLease,
			wantPoll:    obligation.DefaultActivationPollInterval,
			wantWorkers: obligation.DefaultActivationWorkers,
		},
		{
			name: "empty values fall back to defaults",
			env: map[string]string{
				activationObligationConsumerEnabledEnv: "true",
				activationObligationLeaseEnv:           "",
				activationObligationPollIntervalEnv:    " ",
				activationObligationWorkersEnv:         "banana",
			},
			wantLease:   obligation.DefaultActivationLease,
			wantPoll:    obligation.DefaultActivationPollInterval,
			wantWorkers: obligation.DefaultActivationWorkers,
		},
		{
			name: "disabled consumer yields no runner even with knobs set",
			env: map[string]string{
				activationObligationConsumerEnabledEnv: "false",
				activationObligationLeaseEnv:           "5m",
				activationObligationPollIntervalEnv:    "30s",
				activationObligationWorkersEnv:         "4",
			},
			wantNil: true,
		},
	}
	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			runner, err := maintenance.ActivationObligationRunnerFor(activationEnv(tc.env),
				activationWiringTxDB{activationWiringDB{t}}, nil, nil, nil)
			if err != nil {
				t.Fatalf("runnerFor() error = %v, want nil", err)
			}
			if tc.wantNil {
				if runner != nil {
					t.Fatalf("disabled consumer: runner=%v, want nil", runner)
				}
				return
			}
			if runner == nil {
				t.Fatal("enabled consumer: runner is nil")
			}
			if runner.Config.Lease != tc.wantLease {
				t.Errorf("Lease = %v, want %v", runner.Config.Lease, tc.wantLease)
			}
			if runner.Config.PollInterval != tc.wantPoll {
				t.Errorf("PollInterval = %v, want %v", runner.Config.PollInterval, tc.wantPoll)
			}
			if runner.Config.Workers != tc.wantWorkers {
				t.Errorf("Workers = %v, want %v", runner.Config.Workers, tc.wantWorkers)
			}
		})
	}
}

func TestActivationObligationConsumerRefusesANonTransactionalDatabase(t *testing.T) {
	t.Parallel()
	runner, err := maintenance.ActivationObligationRunnerFor(activationEnv(map[string]string{
		activationObligationConsumerEnabledEnv: "true",
	}), activationWiringDB{t}, nil, nil, nil)
	if err == nil || runner != nil {
		t.Fatalf("non-transactional database: runner=%v err=%v, want a startup error", runner, err)
	}
}

// obligationConsumerDisabledGetenv wraps a test getenv so the activation
// obligation consumer stays off; do not wrap an enabling getenv. The
// consumer is on by default since the #7638 flip, and the shared builder
// fakes are not transactional, so builder tests that do not exercise the
// consumer pin it off to keep their blank-env defaults meaningful.
func obligationConsumerDisabledGetenv(getenv func(string) string) func(string) string {
	return func(key string) string {
		if key == activationObligationConsumerEnabledEnv || key == producerActivationConsumerEnabledEnv {
			return "false"
		}
		// The retirement runner defaults on since S5 and requires a
		// transactional database; wiring tests over fake DBs opt out.
		if key == repositoryRetirementRunnerEnabledEnv {
			return "false"
		}
		return getenv(key)
	}
}

// TestBuildReducerServiceStartsTheActivationObligationConsumerOnlyWhenEnabled
// pins the composition root: the Service carries the consumer only when the
// flag is explicitly true, and stays without one when it is explicitly false.
// A blank env means on-by-default since the #7638 flip, so the disabled case
// must pass "false", not "".
func TestBuildReducerServiceStartsTheActivationObligationConsumerOnlyWhenEnabled(t *testing.T) {
	t.Parallel()
	for _, enabled := range []bool{false, true} {
		db := txFakeReducerDB{fakeReducerDB: &fakeReducerDB{}}
		getenv := func(key string) string {
			if key == activationObligationConsumerEnabledEnv {
				if enabled {
					return "true"
				}
				return "false"
			}
			return ""
		}
		service, err := buildReducerService(context.Background(), db, stubGraphExecutor{}, stubCypherExecutor{},
			intentsstore.NewSharedIntentStore(db.fakeReducerDB), stubCypherReader{}, stubCypherReader{}, getenv, nil, nil, nil, nil)
		if err != nil {
			t.Fatalf("enabled=%t: buildReducerService() error = %v", enabled, err)
		}
		if got := service.ActivationObligationRunner != nil; got != enabled {
			t.Fatalf("enabled=%t: Service.ActivationObligationRunner set = %t", enabled, got)
		}
	}

	// Blank env means on-by-default since the #7638 flip: the service must
	// carry the consumer without any explicit flag. This is the case that
	// fails if buildReducerService ever drops the default-on wiring, since
	// the explicit cases above keep passing either way.
	db := txFakeReducerDB{fakeReducerDB: &fakeReducerDB{}}
	service, err := buildReducerService(context.Background(), db, stubGraphExecutor{}, stubCypherExecutor{},
		intentsstore.NewSharedIntentStore(db.fakeReducerDB), stubCypherReader{}, stubCypherReader{}, func(string) string { return "" }, nil, nil, nil, nil)
	if err != nil {
		t.Fatalf("blank env: buildReducerService() error = %v", err)
	}
	if service.ActivationObligationRunner == nil {
		t.Fatal("blank env: Service.ActivationObligationRunner is nil, want the default-on consumer")
	}
}

// txFakeReducerDB is fakeReducerDB with a Begin, the transactional shape the
// production SQLDB has; building the service never begins a transaction.
type txFakeReducerDB struct {
	*fakeReducerDB
}

func (txFakeReducerDB) Begin(context.Context) (db.Transaction, error) {
	return nil, errors.New("buildReducerService must not begin a transaction")
}

func TestLoadCrossRepoBackwardEvidenceMaxWait(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		raw  string
		want time.Duration
	}{
		{name: "unset defaults to 2h", raw: "", want: repo.DefaultBackwardEvidenceMaxWait},
		{name: "valid override", raw: "45m", want: 45 * time.Minute},
		{name: "invalid falls back to default", raw: "not-a-duration", want: repo.DefaultBackwardEvidenceMaxWait},
		{name: "non-positive falls back to default", raw: "0s", want: repo.DefaultBackwardEvidenceMaxWait},
	}
	for _, tc := range cases {
		got := maintenance.LoadCrossRepoBackwardEvidenceMaxWait(activationEnv(map[string]string{
			crossRepoBackwardEvidenceMaxWaitEnv: tc.raw,
		}))
		if got != tc.want {
			t.Fatalf("%s: maintenance.LoadCrossRepoBackwardEvidenceMaxWait(%q) = %v, want %v", tc.name, tc.raw, got, tc.want)
		}
	}
}

// TestBuildReducerServiceWiresActiveGenerationRebind guards #10106: the
// runtime rebinds a superseded Crossplane SATISFIED_BY intent onto its
// scope's active generation only when ActiveGeneration is wired. A nil
// lookup silently restores the dropped-replay behavior, so the production
// executor chain must reach a Runtime carrying both generation checks.
func TestBuildReducerServiceWiresActiveGenerationRebind(t *testing.T) {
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

	executor := service.Executor
	for {
		if unwrapped := unwrapTestExecutor(executor); unwrapped != executor {
			executor = unwrapped
			continue
		}
		wrapped, ok := executor.(*engine.Runtime)
		if !ok {
			t.Fatalf("service.Executor chain reaches %T, want *reducer.Runtime", executor)
		}
		if wrapped.GenerationCheck == nil {
			t.Fatal("Runtime.GenerationCheck = nil, want the Postgres freshness check")
		}
		if wrapped.ActiveGeneration == nil {
			t.Fatal("Runtime.ActiveGeneration = nil, want the Postgres active-generation lookup (#10106)")
		}
		return
	}
}

// TestNewCrossScopeCompletionStoreCarriesTheServiceLogger pins that the
// reducer's completion store receives the service logger, so the warning Fanout
// writes when its post-commit manifest-marker count fails (#10972) reaches the
// operator's log stream instead of the process default.
func TestNewCrossScopeCompletionStoreCarriesTheServiceLogger(t *testing.T) {
	t.Parallel()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	store := newCrossScopeCompletionStore(&fakeReducerDB{}, logger)
	if store == nil || store.Logger != logger {
		t.Fatalf("store = %+v, want the service logger attached", store)
	}
}

func TestBuildReducerServiceRejectsDisabledGenerationRetentionInProduction(t *testing.T) {
	t.Parallel()

	db := &fakeReducerTransactionalDB{}
	_, err := buildReducerService(
		context.Background(),
		db,
		stubGraphExecutor{},
		stubCypherExecutor{},
		intentsstore.NewSharedIntentStore(db),
		stubCypherReader{},
		stubCypherReader{},
		obligationConsumerDisabledGetenv(func(key string) string {
			if key == generationRetentionEnabledEnv {
				return "false"
			}
			return ""
		}),
		nil,
		nil,
		nil,
		nil,
	)
	if err == nil {
		t.Fatal("buildReducerService() error = nil, want production retention disable rejected")
	}
}

func TestBuildReducerServiceAllowsDisabledGenerationRetentionForLocalProfiles(t *testing.T) {
	t.Parallel()

	for _, profile := range []runtimeprofile.QueryProfile{
		runtimeprofile.ProfileLocalLightweight,
		runtimeprofile.ProfileLocalAuthoritative,
		runtimeprofile.ProfileLocalFullStack,
	} {
		profile := profile
		t.Run(string(profile), func(t *testing.T) {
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
				func(key string) string {
					switch key {
					case generationRetentionEnabledEnv:
						return "false"
					case queryProfileEnv:
						return string(profile)
					case activationObligationConsumerEnabledEnv, producerActivationConsumerEnabledEnv:
						return "false"
					default:
						return ""
					}
				},
				nil,
				nil,
				nil,
				nil,
			)
			if err != nil {
				t.Fatalf("buildReducerService() error = %v, want nil for explicit local disable", err)
			}
			if service.GenerationRetentionRunner != nil {
				t.Fatal("GenerationRetentionRunner = non-nil, want local disable honored")
			}
		})
	}
}

func TestBuildReducerServiceRejectsDisabledGenerationRetentionWithProductionProfile(t *testing.T) {
	t.Parallel()

	db := &fakeReducerTransactionalDB{}
	_, err := buildReducerService(
		context.Background(),
		db,
		stubGraphExecutor{},
		stubCypherExecutor{},
		intentsstore.NewSharedIntentStore(db),
		stubCypherReader{},
		stubCypherReader{},
		func(key string) string {
			switch key {
			case generationRetentionEnabledEnv:
				return "false"
			case queryProfileEnv:
				return string(runtimeprofile.ProfileProduction)
			case activationObligationConsumerEnabledEnv, producerActivationConsumerEnabledEnv:
				return "false"
			default:
				return ""
			}
		},
		nil,
		nil,
		nil,
		nil,
	)
	if err == nil {
		t.Fatal("buildReducerService() error = nil, want production profile rejected")
	}
}

func TestBuildReducerServiceRejectsDisabledGenerationRetentionWithInvalidProfile(t *testing.T) {
	t.Parallel()

	db := &fakeReducerTransactionalDB{}
	_, err := buildReducerService(
		context.Background(),
		db,
		stubGraphExecutor{},
		stubCypherExecutor{},
		intentsstore.NewSharedIntentStore(db),
		stubCypherReader{},
		stubCypherReader{},
		func(key string) string {
			switch key {
			case generationRetentionEnabledEnv:
				return "false"
			case queryProfileEnv:
				return "definitely-not-a-profile"
			case activationObligationConsumerEnabledEnv, producerActivationConsumerEnabledEnv:
				return "false"
			default:
				return ""
			}
		},
		nil,
		nil,
		nil,
		nil,
	)
	if err == nil {
		t.Fatal("buildReducerService() error = nil, want invalid profile rejected")
	}
}

type stubLSNFencedReader struct {
	calls int
}

func (s *stubLSNFencedReader) ReadAtOrAfterLSN(ctx context.Context, _ string, fn func(context.Context, db.Queryer) error) error {
	s.calls++
	return fn(ctx, nil)
}

func TestLSNFencedRoutingAdmitted(t *testing.T) {
	t.Parallel()

	env := staleWiringGetenv("lsn-fenced")
	if !lsnFencedRoutingAdmitted(env) {
		t.Fatal("lsnFencedRoutingAdmitted(lsn-fenced) = false, want true")
	}
	if err := maintenance.WinnersStaleAccessRoutingError(env); err != nil {
		t.Fatalf("maintenance.WinnersStaleAccessRoutingError(lsn-fenced) = %v, want nil", err)
	}
}

func TestOpenLSNFencedAccessAttemptsOpenWhenEnabled(t *testing.T) {
	t.Parallel()

	getenv := func(key string) string {
		switch key {
		case "ESHU_POSTGRES_READ_ROUTING":
			return "lsn-fenced"
		case "ESHU_POSTGRES_DSN":
			return "postgresql://127.0.0.1:1/eshu?connect_timeout=2"
		case "ESHU_POSTGRES_READ_DSN":
			return "postgresql://127.0.0.1:2/eshu?connect_timeout=2"
		case "ESHU_POSTGRES_READ_TOPOLOGY":
			return "standby"
		}
		return ""
	}
	meter := noopmetric.NewMeterProvider().Meter("lsn-fenced-wiring")
	tracer := nooptrace.NewTracerProvider().Tracer("lsn-fenced-wiring")
	access, _, err := openLSNFencedAccessIfEnabled(context.Background(), getenv, meter, tracer, nil)
	if err == nil {
		t.Fatal("lsn-fenced with closed-port DSN: error = nil, want open failure")
	}
	if access != nil {
		t.Fatal("lsn-fenced with closed-port DSN: opened access despite error")
	}
	if !strings.Contains(err.Error(), "writer identity unavailable") {
		t.Fatalf("lsn-fenced open error = %v, want bootstrap dial failure", err)
	}
}

func TestBuildReducerServiceWithLSNReaderWiresSupplyChainStoresAndKeepsPrimaryHandle(t *testing.T) {
	t.Parallel()

	database := &supplyChainReadinessWiringDB{}
	slot := newLSNFencedReaderSlot(database)
	stub := &stubLSNFencedReader{}
	slot.Set(stub)

	env := map[string]string{
		"ESHU_POSTGRES_READ_DSN":      "postgres://replica.invalid:1/eshu?sslmode=disable",
		"ESHU_POSTGRES_READ_TOPOLOGY": "standby",
		"ESHU_POSTGRES_READ_ROUTING":  "lsn-fenced",
	}
	service, err := buildReducerServiceWithLSNReader(
		context.Background(), database, stubGraphExecutor{}, stubCypherExecutor{},
		intentsstore.NewSharedIntentStore(database), stubCypherReader{}, stubCypherReader{},
		obligationConsumerDisabledGetenv(func(key string) string { return env[key] }),
		nil, nil, nil, nil, slot, nil,
	)
	if err != nil {
		t.Fatalf("buildReducerServiceWithLSNReader() error = %v", err)
	}
	wantDB := reflect.ValueOf(database).Pointer()
	wantSlot := reflect.ValueOf(slot).Pointer()
	handler := supplyChainImpactRegisteredHandler(t, service)

	// Primary handles remain intact on every store.
	for name, got := range map[string]reflect.Value{
		"impact fact loader":         wiringField(t, wiringField(t, handler, "FactLoader"), "database"),
		"authorized evidence loader": wiringField(t, wiringField(t, handler, "AuthorizedEvidenceLoader"), "database"),
		"fan-out store reads":        wiringField(t, wiringField(t, handler, "FanOut"), "Beginner"),
		"fan-out store statements":   wiringField(t, wiringField(t, handler, "FanOut"), "DB"),
	} {
		if wiringHandle(t, name, got) != wantDB {
			t.Errorf("%s does not keep primary database handle", name)
		}
	}

	// LSN-fenced reader slot is wired into FactStore, AuthorizedEvidenceLoader, and FanOut.
	for name, got := range map[string]reflect.Value{
		"impact fact loader lsnReader":         wiringField(t, wiringField(t, handler, "FactLoader"), "lsnReader"),
		"authorized evidence loader lsnReader": wiringField(t, wiringField(t, handler, "AuthorizedEvidenceLoader"), "lsnReader"),
		"fan-out store LSNReader":              wiringField(t, wiringField(t, handler, "FanOut"), "LSNReader"),
	} {
		if wiringHandle(t, name, got) != wantSlot {
			t.Errorf("%s does not hold the LSN-fenced reader slot", name)
		}
	}
}

type emptySQLDBConnector struct{}

func (emptySQLDBConnector) Connect(context.Context) (driver.Conn, error) { return emptySQLConn{}, nil }
func (emptySQLDBConnector) Driver() driver.Driver                        { return nil }

type emptySQLConn struct{}

func (emptySQLConn) Prepare(string) (driver.Stmt, error) { return nil, driver.ErrSkip }
func (emptySQLConn) Close() error                        { return nil }
func (emptySQLConn) Begin() (driver.Tx, error)           { return nil, driver.ErrSkip }
func (emptySQLConn) QueryContext(context.Context, string, []driver.NamedValue) (driver.Rows, error) {
	return emptySQLRows{}, nil
}

func (emptySQLConn) ExecContext(context.Context, string, []driver.NamedValue) (driver.Result, error) {
	return driver.RowsAffected(0), nil
}

type emptySQLRows struct{}

func (emptySQLRows) Columns() []string         { return []string{"v"} }
func (emptySQLRows) Close() error              { return nil }
func (emptySQLRows) Next([]driver.Value) error { return io.EOF }

func TestBuildObservedReducerServiceWithRoutingOffLeavesLSNReaderNil(t *testing.T) {
	t.Parallel()

	rawDB := sql.OpenDB(emptySQLDBConnector{})
	t.Cleanup(func() { _ = rawDB.Close() })

	meter := noopmetric.NewMeterProvider().Meter("lsn-fenced-wiring")
	instruments, err := telemetry.NewInstruments(meter)
	if err != nil {
		t.Fatalf("telemetry.NewInstruments() error = %v", err)
	}
	service, _, _, _, err := buildObservedReducerService(
		context.Background(),
		rawDB,
		stubGraphExecutor{},
		stubCypherExecutor{},
		stubCypherReader{},
		stubCypherReader{},
		obligationConsumerDisabledGetenv(func(string) string { return "" }),
		nooptrace.NewTracerProvider().Tracer("lsn-fenced-wiring"),
		instruments,
		meter,
		nil,
		nil,
	)
	if err != nil {
		t.Fatalf("buildObservedReducerService() error = %v", err)
	}
	handler := supplyChainImpactRegisteredHandler(t, service)
	for name, got := range map[string]reflect.Value{
		"impact fact loader lsnReader":         wiringField(t, wiringField(t, handler, "FactLoader"), "lsnReader"),
		"authorized evidence loader lsnReader": wiringField(t, wiringField(t, handler, "AuthorizedEvidenceLoader"), "lsnReader"),
		"fan-out store LSNReader":              wiringField(t, wiringField(t, handler, "FanOut"), "LSNReader"),
	} {
		if !got.IsNil() {
			t.Errorf("%s = %s (non-nil interface), want nil when ESHU_POSTGRES_READ_ROUTING=off", name, got.Elem().Type())
		}
	}
}

func TestProducerActivationConsumerIsEnabledByDefault(t *testing.T) {
	t.Parallel()
	runner, err := maintenance.ProducerActivationRunnerFor(activationEnv(map[string]string{}),
		activationWiringTxDB{activationWiringDB{t}}, nil, nil, nil)
	if err != nil || runner == nil {
		t.Fatalf("unset %s: runner=%v err=%v, want enabled by default", producerActivationConsumerEnabledEnv, runner, err)
	}
	runner, err = maintenance.ProducerActivationRunnerFor(nil,
		activationWiringTxDB{activationWiringDB{t}}, nil, nil, nil)
	if err != nil || runner == nil {
		t.Fatalf("nil getenv: runner=%v err=%v, want enabled by default", runner, err)
	}
	for _, value := range []string{"true", "1", "t", "yes", "y", "on", " YES ", "On"} {
		runner, err := maintenance.ProducerActivationRunnerFor(activationEnv(map[string]string{
			producerActivationConsumerEnabledEnv: value,
		}), activationWiringTxDB{activationWiringDB{t}}, nil, nil, nil)
		if err != nil || runner == nil {
			t.Fatalf("%s=%q: runner=%v err=%v, want enabled", producerActivationConsumerEnabledEnv, value, runner, err)
		}
	}
	for _, value := range []string{"false", "0", "f", "no", "n", "off", " OFF ", "No"} {
		runner, err := maintenance.ProducerActivationRunnerFor(activationEnv(map[string]string{
			producerActivationConsumerEnabledEnv: value,
		}), activationWiringTxDB{activationWiringDB{t}}, nil, nil, nil)
		if err != nil || runner != nil {
			t.Fatalf("%s=%q: runner=%v err=%v, want disabled", producerActivationConsumerEnabledEnv, value, runner, err)
		}
	}
	for _, fallback := range []string{"not-a-bool", "2"} {
		runner, err = maintenance.ProducerActivationRunnerFor(activationEnv(map[string]string{
			producerActivationConsumerEnabledEnv: fallback,
		}), activationWiringTxDB{activationWiringDB{t}}, nil, nil, nil)
		if err != nil || runner == nil {
			t.Fatalf("%s=%q: runner=%v err=%v, want fallback to enabled default without error", producerActivationConsumerEnabledEnv, fallback, runner, err)
		}
	}
}

func TestProducerActivationConsumerWiresThePostgresStore(t *testing.T) {
	t.Parallel()
	runner, err := maintenance.ProducerActivationRunnerFor(activationEnv(map[string]string{
		producerActivationConsumerEnabledEnv: "true",
	}), activationWiringTxDB{activationWiringDB{t}}, nil, nil, nil)
	if err != nil || runner == nil {
		t.Fatalf("enabled consumer: runner=%v err=%v", runner, err)
	}
	if _, ok := runner.Store.(pgingestion.ProducerActivationRunnerStore); !ok {
		t.Fatalf("store = %T, want pgingestion.ProducerActivationRunnerStore", runner.Store)
	}
	owner := runner.Config.Owner
	if !strings.HasPrefix(owner, "producer-activation-consumer:") || !strings.Contains(owner, ":"+strconv.Itoa(os.Getpid())+":") {
		t.Fatalf("lease owner = %q, want a process-unique producer-activation-consumer owner", owner)
	}
}

func TestProducerActivationConsumerRefusesANonTransactionalDatabase(t *testing.T) {
	t.Parallel()
	runner, err := maintenance.ProducerActivationRunnerFor(activationEnv(map[string]string{
		producerActivationConsumerEnabledEnv: "true",
	}), activationWiringDB{t}, nil, nil, nil)
	if err == nil || runner != nil {
		t.Fatalf("non-transactional database: runner=%v err=%v, want a startup error", runner, err)
	}
}

// TestBuildReducerServiceStartsTheProducerActivationConsumerOnlyWhenEnabled
// pins the composition root: the Service carries the consumer by default when
// unset and when explicitly true, and stays without one when explicitly false.
func TestBuildReducerServiceStartsTheProducerActivationConsumerOnlyWhenEnabled(t *testing.T) {
	t.Parallel()
	for _, enabled := range []bool{false, true} {
		db := txFakeReducerDB{fakeReducerDB: &fakeReducerDB{}}
		getenv := func(key string) string {
			if key == producerActivationConsumerEnabledEnv {
				if enabled {
					return "true"
				}
				return "false"
			}
			return ""
		}
		service, err := buildReducerService(context.Background(), db, stubGraphExecutor{}, stubCypherExecutor{},
			intentsstore.NewSharedIntentStore(db.fakeReducerDB), stubCypherReader{}, stubCypherReader{}, getenv, nil, nil, nil, nil)
		if err != nil {
			t.Fatalf("enabled=%t: buildReducerService() error = %v", enabled, err)
		}
		if got := service.ProducerActivationRunner != nil; got != enabled {
			t.Fatalf("enabled=%t: Service.ProducerActivationRunner set = %t", enabled, got)
		}
	}

	db := txFakeReducerDB{fakeReducerDB: &fakeReducerDB{}}
	service, err := buildReducerService(context.Background(), db, stubGraphExecutor{}, stubCypherExecutor{},
		intentsstore.NewSharedIntentStore(db.fakeReducerDB), stubCypherReader{}, stubCypherReader{}, func(string) string { return "" }, nil, nil, nil, nil)
	if err != nil {
		t.Fatalf("blank env: buildReducerService() error = %v", err)
	}
	if service.ProducerActivationRunner == nil {
		t.Fatal("blank env: Service.ProducerActivationRunner is nil, want default-on consumer")
	}
}

// TestBuildReducerServiceWiresSupersededGenerationDrain guards #7121: the
// shared projection runner only drains superseded-generation intents when its
// IntentReader implements the optional SupersededGenerationReader port. The
// runner discovers the port by type assertion, so a wrapper or a different
// reader silently disables the drain; this asserts the production wiring keeps
// it.
func TestBuildReducerServiceWiresSupersededGenerationDrain(t *testing.T) {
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
	if service.SharedProjectionRunner == nil {
		t.Fatal("SharedProjectionRunner = nil, want non-nil")
	}
	if _, ok := service.SharedProjectionRunner.IntentReader.(worker.SupersededGenerationReader); !ok {
		t.Fatalf("SharedProjectionRunner.IntentReader = %T, want a worker.SupersededGenerationReader", service.SharedProjectionRunner.IntentReader)
	}
}

// TestBuildReducerServiceWiresTheWinnersContract pins the #11117 wiring: the
// keyed winners maintainer requires the contract store (Run refuses to start
// without it), so a reducer built without one would fail at startup.
func TestBuildReducerServiceWiresTheWinnersContract(t *testing.T) {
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
	m := service.SupplyChainImpactWinnersMaintainer
	if m == nil || m.KeyedRebuilder == nil {
		t.Fatal("buildReducerService() winners maintainer or its keyed rebuilder = nil, want both wired")
	}
	if m.Contract == nil {
		t.Fatal("buildReducerService() winners maintainer Contract = nil, want the winners contract store")
	}
	if m.SupportsGate == nil {
		t.Fatal("buildReducerService() winners maintainer SupportsGate = nil: the maintainer's inputs read the supports table, so it must wait for its readiness (#10880 PR-C1)")
	}
}
