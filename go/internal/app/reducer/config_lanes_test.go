// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	appgraph "github.com/eshu-hq/eshu/go/internal/app/reducer/graph"
	"github.com/eshu-hq/eshu/go/internal/app/reducer/handlers"
	"github.com/eshu-hq/eshu/go/internal/app/reducer/maintenance"
	apptelemetry "github.com/eshu-hq/eshu/go/internal/app/reducer/telemetry"
	"github.com/eshu-hq/eshu/go/internal/contract/clock"
	"github.com/eshu-hq/eshu/go/internal/graph/anchor"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	worker "github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/worker"
	runtimecfg "github.com/eshu-hq/eshu/go/internal/runtime"
	runtimeprofile "github.com/eshu-hq/eshu/go/internal/runtime/profile"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	intentsstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/intents"
	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/telemetry/snapshot"
)

func TestLoadReducerQueueConfigUsesDefaults(t *testing.T) {
	t.Parallel()

	cfg, err := loadReducerQueueConfig(func(string) string { return "" })
	if err != nil {
		t.Fatalf("loadReducerQueueConfig() error = %v, want nil", err)
	}

	if got, want := cfg.RetryDelay, 30*time.Second; got != want {
		t.Fatalf("retryDelay = %v, want %v", got, want)
	}
	if got, want := cfg.MaxAttempts, 3; got != want {
		t.Fatalf("maxAttempts = %d, want %d", got, want)
	}
}

func TestLoadReducerQueueConfigReadsEnvOverrides(t *testing.T) {
	t.Parallel()

	cfg, err := loadReducerQueueConfig(func(name string) string {
		switch name {
		case reducerRetryDelayEnv:
			return "2m"
		case reducerMaxAttemptsEnv:
			return "5"
		default:
			return ""
		}
	})
	if err != nil {
		t.Fatalf("loadReducerQueueConfig() error = %v, want nil", err)
	}

	if got, want := cfg.RetryDelay, 2*time.Minute; got != want {
		t.Fatalf("retryDelay = %v, want %v", got, want)
	}
	if got, want := cfg.MaxAttempts, 5; got != want {
		t.Fatalf("maxAttempts = %d, want %d", got, want)
	}
}

func TestLoadReducerWorkerCount_EnvOverride(t *testing.T) {
	t.Parallel()
	got := loadReducerWorkerCount(func(k string) string {
		if k == reducerWorkersEnv {
			return "6"
		}
		return ""
	}, runtimecfg.GraphBackendNeo4j)
	if got != 6 {
		t.Fatalf("got %d, want 6", got)
	}
}

func TestLoadReducerWorkerCount_Neo4jDefaultCap(t *testing.T) {
	t.Parallel()
	got := loadReducerWorkerCount(func(string) string { return "" }, runtimecfg.GraphBackendNeo4j)
	if got < 1 || got > 4 {
		t.Fatalf("got %d, want 1-4", got)
	}
}

func TestLoadReducerWorkerCount_InvalidEnv(t *testing.T) {
	t.Parallel()
	got := loadReducerWorkerCount(func(k string) string {
		if k == reducerWorkersEnv {
			return "not-a-number"
		}
		return ""
	}, runtimecfg.GraphBackendNeo4j)
	if got < 1 || got > 4 {
		t.Fatalf("got %d, want 1-4 for Neo4j fallback", got)
	}
}

func TestRepoDependencyWorkersDoNotInheritMainReducerWorkers(t *testing.T) {
	t.Parallel()

	cfg := loadRepoDependencyProjectionConfig(func(name string) string {
		if name == reducerWorkersEnv {
			return "4"
		}
		return ""
	}, runtimecfg.GraphBackendNeo4j)
	if got := cfg.Workers; got != 1 {
		t.Fatalf("repo dependency workers = %d, want default 1 when only %s is set", got, reducerWorkersEnv)
	}
}

func TestLoadReducerBatchClaimSize_EnvOverride(t *testing.T) {
	t.Parallel()

	got := loadReducerBatchClaimSize(func(k string) string {
		if k == reducerBatchClaimEnv {
			return "6"
		}
		return ""
	}, 2, runtimecfg.GraphBackendNeo4j)
	if got != 6 {
		t.Fatalf("got %d, want 6", got)
	}
}

func TestLoadReducerBatchClaimSize_Neo4jDefault(t *testing.T) {
	t.Parallel()

	got := loadReducerBatchClaimSize(func(string) string { return "" }, 3, runtimecfg.GraphBackendNeo4j)
	if got != 12 {
		t.Fatalf("got %d, want 12", got)
	}
}

func TestLoadReducerBatchPrefetchDepth_EnvOverride(t *testing.T) {
	t.Parallel()

	got := loadReducerBatchPrefetchDepth(func(k string) string {
		if k == reducerBatchPrefetchDepthEnv {
			return "3"
		}
		return ""
	}, 8, 32)
	if got != 3 {
		t.Fatalf("got %d, want 3", got)
	}
}

func TestLoadReducerBatchPrefetchDepth_UnsetDefaultsToWorkers(t *testing.T) {
	t.Parallel()

	if got := loadReducerBatchPrefetchDepth(func(string) string { return "" }, 8, 32); got != 8 {
		t.Fatalf("got %d, want worker count 8", got)
	}
}

func TestLoadReducerBatchPrefetchDepth_DefaultCappedByClaimSize(t *testing.T) {
	t.Parallel()

	if got := loadReducerBatchPrefetchDepth(func(string) string { return "" }, 8, 2); got != 2 {
		t.Fatalf("got %d, want claim size 2", got)
	}
}

func TestLoadReducerBatchPrefetchDepth_ExplicitZeroDisables(t *testing.T) {
	t.Parallel()

	got := loadReducerBatchPrefetchDepth(func(k string) string {
		if k == reducerBatchPrefetchDepthEnv {
			return "0"
		}
		return ""
	}, 8, 32)
	if got != 0 {
		t.Fatalf("got %d, want 0 (explicit opt-out keeps idle-only claiming)", got)
	}
}

func TestLoadReducerBatchPrefetchDepth_InvalidEnvFallsBackToDefault(t *testing.T) {
	t.Parallel()

	for _, raw := range []string{"nope", "-2"} {
		got := loadReducerBatchPrefetchDepth(func(string) string { return raw }, 8, 32)
		if got != 8 {
			t.Fatalf("got %d for %q, want worker count 8", got, raw)
		}
	}
}

func TestLoadReducerBatchPrefetchDepth_EnvOverrideCappedByClaimSize(t *testing.T) {
	t.Parallel()

	got := loadReducerBatchPrefetchDepth(func(k string) string {
		if k == reducerBatchPrefetchDepthEnv {
			return "64"
		}
		return ""
	}, 2, 3)
	if got != 3 {
		t.Fatalf("got %d, want 3 (one ClaimBatch call never hands out more than it asked for)", got)
	}
}

func TestLoadReducerBatchClaimSize_InvalidEnvFallsBackToBackendDefault(t *testing.T) {
	t.Parallel()

	got := loadReducerBatchClaimSize(func(k string) string {
		if k == reducerBatchClaimEnv {
			return "nope"
		}
		return ""
	}, 2, runtimecfg.GraphBackendNeo4j)
	if got != 8 {
		t.Fatalf("got %d, want 8 for Neo4j fallback", got)
	}
}

func TestLoadReducerClaimDomain_DefaultsToAllDomains(t *testing.T) {
	t.Parallel()

	got, err := loadReducerClaimDomain(func(string) string { return "" })
	if err != nil {
		t.Fatalf("loadReducerClaimDomain() error = %v, want nil", err)
	}
	if got != "" {
		t.Fatalf("loadReducerClaimDomain() = %q, want empty domain filter", got)
	}
}

func TestLoadReducerClaimDomain_ParsesKnownDomain(t *testing.T) {
	t.Parallel()

	got, err := loadReducerClaimDomain(func(k string) string {
		if k == reducerClaimDomainEnv {
			return string(reducer.DomainSQLRelationshipMaterialization)
		}
		return ""
	})
	if err != nil {
		t.Fatalf("loadReducerClaimDomain() error = %v, want nil", err)
	}
	if got != reducer.DomainSQLRelationshipMaterialization {
		t.Fatalf("loadReducerClaimDomain() = %q, want %q", got, reducer.DomainSQLRelationshipMaterialization)
	}
}

func TestLoadReducerClaimDomain_RejectsUnknownDomain(t *testing.T) {
	t.Parallel()

	_, err := loadReducerClaimDomain(func(k string) string {
		if k == reducerClaimDomainEnv {
			return "not_a_domain"
		}
		return ""
	})
	if err == nil {
		t.Fatal("loadReducerClaimDomain() error = nil, want validation error")
	}
}

func TestLoadReducerClaimDomains_ParsesPluralKnownDomains(t *testing.T) {
	t.Parallel()

	got, err := loadReducerClaimDomains(func(k string) string {
		if k == reducerClaimDomainsEnv {
			return strings.Join([]string{
				string(reducer.DomainSQLRelationshipMaterialization),
				string(reducer.DomainInheritanceMaterialization),
			}, ",")
		}
		return ""
	})
	if err != nil {
		t.Fatalf("loadReducerClaimDomains() error = %v, want nil", err)
	}
	want := []reducercontract.Domain{
		reducer.DomainSQLRelationshipMaterialization,
		reducer.DomainInheritanceMaterialization,
	}
	if !slices.Equal(got, want) {
		t.Fatalf("loadReducerClaimDomains() = %#v, want %#v", got, want)
	}
}

func TestLoadReducerClaimDomains_KeepsLegacySingleDomain(t *testing.T) {
	t.Parallel()

	got, err := loadReducerClaimDomains(func(k string) string {
		if k == reducerClaimDomainEnv {
			return string(reducer.DomainSQLRelationshipMaterialization)
		}
		return ""
	})
	if err != nil {
		t.Fatalf("loadReducerClaimDomains() error = %v, want nil", err)
	}
	want := []reducercontract.Domain{reducer.DomainSQLRelationshipMaterialization}
	if !slices.Equal(got, want) {
		t.Fatalf("loadReducerClaimDomains() = %#v, want %#v", got, want)
	}
}

func TestLoadReducerClaimDomains_RejectsAmbiguousLegacyAndPlural(t *testing.T) {
	t.Parallel()

	_, err := loadReducerClaimDomains(func(k string) string {
		switch k {
		case reducerClaimDomainEnv:
			return string(reducer.DomainSQLRelationshipMaterialization)
		case reducerClaimDomainsEnv:
			return string(reducer.DomainInheritanceMaterialization)
		default:
			return ""
		}
	})
	if err == nil {
		t.Fatal("loadReducerClaimDomains() error = nil, want ambiguity error")
	}
}

func TestLoadReducerClaimDomains_RejectsUnknownPluralDomain(t *testing.T) {
	t.Parallel()

	_, err := loadReducerClaimDomains(func(k string) string {
		if k == reducerClaimDomainsEnv {
			return "not_a_domain"
		}
		return ""
	})
	if err == nil {
		t.Fatal("loadReducerClaimDomains() error = nil, want validation error")
	}
}

func TestLoadReducerClaimDomain_RejectsPluralDomainsWithClearLegacyMessage(t *testing.T) {
	t.Parallel()

	_, err := loadReducerClaimDomain(func(k string) string {
		if k == reducerClaimDomainsEnv {
			return strings.Join([]string{
				string(reducer.DomainSQLRelationshipMaterialization),
				string(reducer.DomainInheritanceMaterialization),
			}, ",")
		}
		return ""
	})
	if err == nil {
		t.Fatal("loadReducerClaimDomain() error = nil, want multiple-domain validation error")
	}
	for _, want := range []string{
		reducerClaimDomainEnv,
		"supports exactly one reducer domain",
		reducerClaimDomainsEnv,
	} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("loadReducerClaimDomain() error = %q, want substring %q", err.Error(), want)
		}
	}
}

func TestLoadReducerClaimDomains_ReportsLegacySourceForEmptyDomain(t *testing.T) {
	t.Parallel()

	_, err := loadReducerClaimDomains(func(k string) string {
		if k == reducerClaimDomainEnv {
			return string(reducer.DomainSQLRelationshipMaterialization) + ","
		}
		return ""
	})
	if err == nil {
		t.Fatal("loadReducerClaimDomains() error = nil, want empty-domain validation error")
	}
	if !strings.Contains(err.Error(), reducerClaimDomainEnv) {
		t.Fatalf("loadReducerClaimDomains() error = %q, want legacy env name", err.Error())
	}
	if strings.Contains(err.Error(), reducerClaimDomainsEnv) {
		t.Fatalf("loadReducerClaimDomains() error = %q, did not want plural env name", err.Error())
	}
}

func TestLoadReducerProjectorDrainGate_DisabledForNeo4j(t *testing.T) {
	t.Parallel()

	got, err := loadReducerProjectorDrainGate(func(k string) string {
		switch k {
		case queryProfileEnv:
			return string(runtimeprofile.ProfileLocalAuthoritative)
		default:
			return ""
		}
	}, runtimecfg.GraphBackendNeo4j)
	if err != nil {
		t.Fatalf("loadReducerProjectorDrainGate() error = %v, want nil", err)
	}
	if got {
		t.Fatal("loadReducerProjectorDrainGate() = true, want false")
	}
}

func TestLoadReducerProjectorDrainGate_DisabledWithoutLocalAuthoritativeProfile(t *testing.T) {
	t.Parallel()

	got, err := loadReducerProjectorDrainGate(func(string) string { return "" }, runtimecfg.GraphBackendNeo4j)
	if err != nil {
		t.Fatalf("loadReducerProjectorDrainGate() error = %v, want nil", err)
	}
	if got {
		t.Fatal("loadReducerProjectorDrainGate() = true, want false")
	}
}

func TestLoadReducerProjectorDrainGate_InvalidProfile(t *testing.T) {
	t.Parallel()

	_, err := loadReducerProjectorDrainGate(func(k string) string {
		if k == queryProfileEnv {
			return "definitely-not-a-profile"
		}
		return ""
	}, runtimecfg.GraphBackendNeo4j)
	if err == nil {
		t.Fatal("loadReducerProjectorDrainGate() error = nil, want non-nil")
	}
}

func TestParsePriorConfigDepth(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		raw  string
		want int
	}{
		{name: "empty returns zero (loader uses default)", raw: "", want: 0},
		{name: "whitespace-only returns zero", raw: "   ", want: 0},
		{name: "valid positive integer", raw: "5", want: 5},
		{name: "default value passes through explicitly", raw: "10", want: 10},
		{name: "whitespace trimmed around integer", raw: "  20  ", want: 20},
		{name: "non-numeric returns zero", raw: "abc", want: 0},
		{name: "negative returns zero", raw: "-3", want: 0},
		{name: "zero returns zero (explicit use-default sentinel)", raw: "0", want: 0},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := handlers.ParsePriorConfigDepth(tc.raw, nil)
			if got != tc.want {
				t.Fatalf("handlers.ParsePriorConfigDepth(%q, nil) = %d, want %d", tc.raw, got, tc.want)
			}
		})
	}
}

func TestParsePriorConfigDepthWarnsOnInvalidValue(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelWarn}))

	got := handlers.ParsePriorConfigDepth("abc", logger)
	if got != 0 {
		t.Fatalf("handlers.ParsePriorConfigDepth(%q, logger) = %d, want 0", "abc", got)
	}
	output := buf.String()
	if !strings.Contains(output, `"raw":"abc"`) {
		t.Fatalf("log output missing raw value: %s", output)
	}
	if !strings.Contains(output, `"failure_class":"env_parse"`) {
		t.Fatalf("log output missing failure_class: %s", output)
	}
}

func TestParsePriorConfigDepthNilLoggerDoesNotPanic(t *testing.T) {
	t.Parallel()

	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("handlers.ParsePriorConfigDepth(invalid, nil) panicked: %v", r)
		}
	}()

	if got := handlers.ParsePriorConfigDepth("abc", nil); got != 0 {
		t.Fatalf("got = %d, want 0", got)
	}
}

func TestParsePriorConfigDepthZeroDoesNotWarn(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelWarn}))

	got := handlers.ParsePriorConfigDepth("0", logger)
	if got != 0 {
		t.Fatalf("handlers.ParsePriorConfigDepth(\"0\", logger) = %d, want 0", got)
	}
	if buf.Len() != 0 {
		t.Fatalf("expected no WARN log for \"0\" (documented use-default sentinel); got: %s", buf.String())
	}
}

func funnelGetenv(value string) func(string) string {
	return func(k string) string {
		if k == reducerBatchClaimFunnelEnabledEnv {
			return value
		}
		return ""
	}
}

func TestConfigureReducerQueueCarriesFunnelEnabled(t *testing.T) {
	t.Parallel()

	queue, err := configureReducerQueue(
		nil,
		runtimecfg.RetryPolicyConfig{},
		nil,
		funnelGetenv("true"),
		clock.System(),
		nil,
		nil,
	)
	if err != nil {
		t.Fatalf("configureReducerQueue: %v", err)
	}
	if !queue.FunnelTelemetryEnabled {
		t.Fatal("queue.FunnelTelemetryEnabled = false with the flag true: the env-to-queue hop is broken and the flag silently never enables")
	}
}

func TestConfigureReducerQueueFunnelDefaultsOff(t *testing.T) {
	t.Parallel()

	queue, err := configureReducerQueue(
		nil,
		runtimecfg.RetryPolicyConfig{},
		nil,
		funnelGetenv(""),
		clock.System(),
		nil,
		nil,
	)
	if err != nil {
		t.Fatalf("configureReducerQueue: %v", err)
	}
	if queue.FunnelTelemetryEnabled {
		t.Fatal("queue.FunnelTelemetryEnabled = true with the flag unset, want default off (#10565 ACCEPT-(b))")
	}
}

func TestConfigureReducerQueueRejectsBadFunnelValue(t *testing.T) {
	t.Parallel()

	_, err := configureReducerQueue(
		nil,
		runtimecfg.RetryPolicyConfig{},
		nil,
		funnelGetenv("yes-please"),
		clock.System(),
		nil,
		nil,
	)
	if err == nil {
		t.Fatal("configureReducerQueue error = nil with an unparsable flag, want startup error")
	}
	if !strings.Contains(err.Error(), reducerBatchClaimFunnelEnabledEnv) {
		t.Fatalf("error %q does not name %s", err, reducerBatchClaimFunnelEnabledEnv)
	}
}

func TestLoadReducerBatchClaimFunnelEnabledDefaultsOff(t *testing.T) {
	t.Parallel()

	got, err := loadReducerBatchClaimFunnelEnabled(func(string) string { return "" })
	if err != nil {
		t.Fatalf("loadReducerBatchClaimFunnelEnabled() error = %v", err)
	}
	if got {
		t.Fatal("loadReducerBatchClaimFunnelEnabled() = true, want false (default off)")
	}
}

func TestLoadReducerBatchClaimFunnelEnabledReadsTrue(t *testing.T) {
	t.Parallel()

	got, err := loadReducerBatchClaimFunnelEnabled(func(k string) string {
		if k == reducerBatchClaimFunnelEnabledEnv {
			return "true"
		}
		return ""
	})
	if err != nil {
		t.Fatalf("loadReducerBatchClaimFunnelEnabled() error = %v", err)
	}
	if !got {
		t.Fatal("loadReducerBatchClaimFunnelEnabled() = false, want true")
	}
}

func TestLoadReducerBatchClaimFunnelEnabledRejectsUnparsable(t *testing.T) {
	t.Parallel()

	_, err := loadReducerBatchClaimFunnelEnabled(func(k string) string {
		if k == reducerBatchClaimFunnelEnabledEnv {
			return "yes-please"
		}
		return ""
	})
	if err == nil {
		t.Fatal("loadReducerBatchClaimFunnelEnabled() error = nil, want startup error")
	}
	if !strings.Contains(err.Error(), reducerBatchClaimFunnelEnabledEnv) {
		t.Fatalf("error %q does not name %s", err, reducerBatchClaimFunnelEnabledEnv)
	}
}

type fakeFunnelQueryDB struct {
	counts []int64
	calls  *atomic.Int64
}

type fakeFunnelQueryRows struct {
	row  []int64
	read bool
}

func (r *fakeFunnelQueryRows) Next() bool {
	if r.read {
		return false
	}
	r.read = true
	return true
}

func (r *fakeFunnelQueryRows) Scan(dest ...any) error {
	for i := range dest {
		if ptr, ok := dest[i].(*int64); ok {
			*ptr = r.row[i]
		}
	}
	return nil
}

func (r *fakeFunnelQueryRows) Close() error { return nil }
func (r *fakeFunnelQueryRows) Err() error   { return nil }

func (f fakeFunnelQueryDB) QueryContext(_ context.Context, _ string, _ ...any) (db.Rows, error) {
	if f.calls != nil {
		f.calls.Add(1)
	}
	return &fakeFunnelQueryRows{row: f.counts}, nil
}

func (f fakeFunnelQueryDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, nil
}

type notifyingFunnelSampler struct {
	inner apptelemetry.BatchClaimFunnelSampler
	done  chan struct{}
}

func (n notifyingFunnelSampler) SampleClaimBatchFunnel(ctx context.Context) (reducerqueue.ClaimBatchFunnelSample, error) {
	sample, err := n.inner.SampleClaimBatchFunnel(ctx)
	select {
	case n.done <- struct{}{}:
	default:
	}
	return sample, err
}

type failingFunnelSampler struct {
	err error
}

func (f failingFunnelSampler) SampleClaimBatchFunnel(context.Context) (reducerqueue.ClaimBatchFunnelSample, error) {
	return reducerqueue.ClaimBatchFunnelSample{}, f.err
}

type notifyingLogHandler struct {
	done chan struct{}
}

func (h notifyingLogHandler) Enabled(context.Context, slog.Level) bool { return true }
func (h notifyingLogHandler) WithAttrs([]slog.Attr) slog.Handler       { return h }
func (h notifyingLogHandler) WithGroup(string) slog.Handler            { return h }
func (h notifyingLogHandler) Handle(context.Context, slog.Record) error {
	select {
	case h.done <- struct{}{}:
	default:
	}
	return nil
}

// TestBatchClaimFunnelRefresherRegistersOnlyWhenEnabled proves the #12919 PR 2
// wiring gate: the snapshot.Refresher registers the reducer_batch_claim_funnel
// source iff ESHU_REDUCER_BATCH_CLAIM_FUNNEL_ENABLED=true and executes
// SampleClaimBatchFunnel asynchronously off the hot ClaimBatch path.
func TestBatchClaimFunnelRefresherRegistersOnlyWhenEnabled(t *testing.T) {
	t.Parallel()

	t.Run("disabled_registers_nothing", func(t *testing.T) {
		t.Parallel()
		reader := sdkmetric.NewManualReader()
		provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
		t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
		meter := provider.Meter("funnel-refresher-off")
		instruments, err := telemetry.NewInstruments(meter)
		if err != nil {
			t.Fatalf("NewInstruments: %v", err)
		}
		var calls atomic.Int64
		queue, err := configureReducerQueue(
			fakeFunnelQueryDB{counts: []int64{10, 1, 1, 8, 8}, calls: &calls},
			runtimecfg.RetryPolicyConfig{},
			nil,
			funnelGetenv("false"),
			clock.System(),
			instruments,
			nil,
		)
		if err != nil {
			t.Fatalf("configureReducerQueue: %v", err)
		}
		sampler := apptelemetry.BatchClaimFunnelSamplerFrom(queue)
		if sampler != nil {
			t.Fatalf("apptelemetry.BatchClaimFunnelSamplerFrom(disabled) = %T, want nil", sampler)
		}
		refresher, err := snapshot.New(snapshot.Config{Interval: time.Hour, Timeout: time.Second, Meter: meter})
		if err != nil {
			t.Fatalf("snapshot.New: %v", err)
		}
		if err := apptelemetry.RegisterBatchClaimFunnelSampler(refresher, sampler); err != nil {
			t.Fatalf("apptelemetry.RegisterBatchClaimFunnelSampler(nil): %v", err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		wait := apptelemetry.StartPostgresGaugeRefresher(ctx, refresher)
		cancel()
		wait()
		if got := calls.Load(); got != 0 {
			t.Fatalf("disabled funnel refresher issued %d queries, want 0", got)
		}
	})

	t.Run("enabled_executes_async_sample", func(t *testing.T) {
		t.Parallel()
		reader := sdkmetric.NewManualReader()
		provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
		t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
		meter := provider.Meter("funnel-refresher-on")
		instruments, err := telemetry.NewInstruments(meter)
		if err != nil {
			t.Fatalf("NewInstruments: %v", err)
		}
		var calls atomic.Int64
		queue, err := configureReducerQueue(
			fakeFunnelQueryDB{counts: []int64{12, 2, 1, 9, 8}, calls: &calls},
			runtimecfg.RetryPolicyConfig{},
			nil,
			funnelGetenv("true"),
			clock.System(),
			instruments,
			nil,
		)
		if err != nil {
			t.Fatalf("configureReducerQueue: %v", err)
		}
		sampler := apptelemetry.BatchClaimFunnelSamplerFrom(queue)
		if sampler == nil {
			t.Fatal("apptelemetry.BatchClaimFunnelSamplerFrom(enabled) = nil, want ReducerQueue sampler")
		}
		refresher, err := snapshot.New(snapshot.Config{Interval: time.Hour, Timeout: time.Second, Meter: meter})
		if err != nil {
			t.Fatalf("snapshot.New: %v", err)
		}
		done := make(chan struct{}, 1)
		if err := apptelemetry.RegisterBatchClaimFunnelSampler(refresher, notifyingFunnelSampler{inner: sampler, done: done}); err != nil {
			t.Fatalf("apptelemetry.RegisterBatchClaimFunnelSampler: %v", err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		wait := apptelemetry.StartPostgresGaugeRefresher(ctx, refresher)
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			cancel()
			wait()
			t.Fatal("async funnel snapshot refresher never called SampleClaimBatchFunnel")
		}
		cancel()
		wait()

		if got := calls.Load(); got < 1 {
			t.Fatalf("enabled funnel refresher issued %d queries, want >= 1", got)
		}
		var rm metricdata.ResourceMetrics
		if err := reader.Collect(context.Background(), &rm); err != nil {
			t.Fatalf("Collect: %v", err)
		}
		var sawRefresh, sawCandidates, sawReps bool
		drops := map[string]int64{}
		for _, sm := range rm.ScopeMetrics {
			for _, m := range sm.Metrics {
				switch data := m.Data.(type) {
				case metricdata.Sum[int64]:
					if m.Name == "eshu_dp_gauge_snapshot_refreshes_total" {
						for _, dp := range data.DataPoints {
							g, _ := dp.Attributes.Value("gauge")
							o, _ := dp.Attributes.Value("outcome")
							if g.AsString() == apptelemetry.GaugeBatchClaimFunnel && o.AsString() == snapshot.OutcomeSuccess && dp.Value >= 1 {
								sawRefresh = true
							}
						}
					}
					if m.Name == "eshu_dp_reducer_batch_claim_drops_total" {
						for _, dp := range data.DataPoints {
							r, _ := dp.Attributes.Value("reason")
							drops[r.AsString()] = dp.Value
						}
					}
				case metricdata.Histogram[int64]:
					if m.Name == "eshu_dp_reducer_batch_claim_candidates" && len(data.DataPoints) == 1 && data.DataPoints[0].Sum == 12 {
						sawCandidates = true
					}
					if m.Name == "eshu_dp_reducer_batch_claim_representatives" && len(data.DataPoints) == 1 && data.DataPoints[0].Sum == 8 {
						sawReps = true
					}
				}
			}
		}
		if !sawRefresh {
			t.Fatal("missing eshu_dp_gauge_snapshot_refreshes_total{gauge=reducer_batch_claim_funnel,outcome=success}")
		}
		if !sawCandidates || !sawReps {
			t.Fatalf("missing funnel histograms: candidates=%v representatives=%v", sawCandidates, sawReps)
		}
		if drops[telemetry.BatchClaimDropNotReady] != 2 || drops[telemetry.BatchClaimDropNotRepresentative] != 1 || drops[telemetry.BatchClaimDropLiveLeaseFence] != 1 || len(drops) != 3 {
			t.Fatalf("drops = %v, want not_ready=2 not_representative=1 live_lease_fence=1", drops)
		}
	})

	t.Run("nil_refresher_errors_and_sampler_error_records_refresh_error", func(t *testing.T) {
		t.Parallel()
		logged := make(chan struct{}, 1)
		sampler := failingFunnelSampler{err: errors.New("boom")}
		if err := apptelemetry.RegisterBatchClaimFunnelSampler(nil, sampler); err == nil {
			t.Fatal("apptelemetry.RegisterBatchClaimFunnelSampler(nil, non-nil) error = nil, want error")
		}
		reader := sdkmetric.NewManualReader()
		provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
		t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
		refresher, err := snapshot.New(snapshot.Config{
			Interval: time.Hour,
			Timeout:  time.Second,
			Meter:    provider.Meter("funnel-refresher-err"),
			Logger:   slog.New(notifyingLogHandler{done: logged}),
		})
		if err != nil {
			t.Fatalf("snapshot.New: %v", err)
		}
		if err := apptelemetry.RegisterBatchClaimFunnelSampler(refresher, sampler); err != nil {
			t.Fatalf("apptelemetry.RegisterBatchClaimFunnelSampler: %v", err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		wait := apptelemetry.StartPostgresGaugeRefresher(ctx, refresher)
		select {
		case <-logged:
		case <-time.After(3 * time.Second):
			cancel()
			wait()
			t.Fatal("failing funnel sampler never logged refresh failure")
		}
		cancel()
		wait()
		var rm metricdata.ResourceMetrics
		if err := reader.Collect(context.Background(), &rm); err != nil {
			t.Fatalf("Collect: %v", err)
		}
		sawErr := false
		for _, sm := range rm.ScopeMetrics {
			for _, m := range sm.Metrics {
				if sum, ok := m.Data.(metricdata.Sum[int64]); ok && m.Name == "eshu_dp_gauge_snapshot_refreshes_total" {
					for _, dp := range sum.DataPoints {
						g, _ := dp.Attributes.Value("gauge")
						o, _ := dp.Attributes.Value("outcome")
						if g.AsString() == apptelemetry.GaugeBatchClaimFunnel && o.AsString() == snapshot.OutcomeError && dp.Value >= 1 {
							sawErr = true
						}
					}
				}
			}
		}
		if !sawErr {
			t.Fatal("missing eshu_dp_gauge_snapshot_refreshes_total{gauge=reducer_batch_claim_funnel,outcome=error}")
		}
	})
}

// loadReducerClaimDomain parses a single reducer claim domain from the
// environment. Test-only: production wiring reads the plural
// loadReducerClaimDomains, so the singular contract lives with its tests.
func loadReducerClaimDomain(getenv func(string) string) (reducercontract.Domain, error) {
	domains, err := maintenance.LoadClaimDomains(getenv)
	if err != nil {
		return "", err
	}
	if len(domains) == 0 {
		return "", nil
	}
	if len(domains) > 1 {
		return "", fmt.Errorf("%s supports exactly one reducer domain; set %s for multiple domains and wire the plural claim-domain configuration", maintenance.ReducerClaimDomainEnv, maintenance.ReducerClaimDomainsEnv)
	}
	return domains[0], nil
}

func TestLoadCodeCallProjectionConfigReadsAcceptanceScanLimit(t *testing.T) {
	t.Parallel()

	cfg := loadCodeCallProjectionConfig(func(k string) string {
		switch k {
		case codeCallProjectionBatchLimitEnv:
			return "250"
		case codeCallProjectionAcceptanceScanLimitEnv:
			return "20000"
		case codeCallProjectionPartitionCountEnv:
			return "16"
		case codeCallProjectionWorkersEnv:
			return "4"
		default:
			return ""
		}
	})

	if got, want := cfg.BatchLimit, 250; got != want {
		t.Fatalf("BatchLimit = %d, want %d", got, want)
	}
	if got, want := cfg.AcceptanceScanLimit, 20_000; got != want {
		t.Fatalf("AcceptanceScanLimit = %d, want %d", got, want)
	}
	if got, want := cfg.PartitionCount, 16; got != want {
		t.Fatalf("PartitionCount = %d, want %d", got, want)
	}
	if got, want := cfg.Workers, 4; got != want {
		t.Fatalf("Workers = %d, want %d", got, want)
	}
}

func TestLoadCodeCallProjectionConfigDefaultsAcceptanceScanLimit(t *testing.T) {
	t.Parallel()

	cfg := loadCodeCallProjectionConfig(func(string) string { return "" })

	if got, want := cfg.AcceptanceScanLimit, defaultCodeCallProjectionAcceptanceScanLimit; got != want {
		t.Fatalf("AcceptanceScanLimit = %d, want %d", got, want)
	}
	if got, want := cfg.PartitionCount, 8; got != want {
		t.Fatalf("PartitionCount = %d, want %d", got, want)
	}
	if got, want := cfg.Workers, 4; got != want {
		t.Fatalf("Workers = %d, want %d", got, want)
	}
}

func TestLoadCodeCallProjectionConfigUsesStableProcessLeaseOwner(t *testing.T) {
	t.Parallel()

	getenv := func(name string) string {
		if name == codeCallProjectionLeaseOwnerEnv {
			return "operator-code-call"
		}
		return ""
	}
	first := loadCodeCallProjectionConfig(getenv).LeaseOwner
	second := loadCodeCallProjectionConfig(getenv).LeaseOwner
	if first != second {
		t.Fatalf("code-call projection lease owner changed within one process boot: %q != %q", first, second)
	}
	if first == "operator-code-call" || !strings.HasPrefix(first, "operator-code-call:") {
		t.Fatalf("code-call projection lease owner = %q, want operator prefix plus process identity", first)
	}
	parts := strings.Split(first, ":")
	if len(parts) < 4 || parts[len(parts)-2] != strconv.Itoa(os.Getpid()) {
		t.Fatalf("code-call projection lease owner = %q, want hostname, current pid, and boot nonce suffix", first)
	}
	if len(parts[len(parts)-1]) < 16 {
		t.Fatalf("code-call projection lease owner = %q, want boot-unique nonce", first)
	}
}

func TestLoadCodeCallEdgeWriterTuningDefaultsToMeasuredLargeRepoBatch(t *testing.T) {
	t.Parallel()

	batchSize, groupBatchSize := loadCodeCallEdgeWriterTuning(func(string) string { return "" })

	if got, want := batchSize, 1000; got != want {
		t.Fatalf("batchSize = %d, want %d", got, want)
	}
	if got, want := groupBatchSize, defaultCodeCallEdgeGroupBatchSize; got != want {
		t.Fatalf("groupBatchSize = %d, want %d", got, want)
	}
}

func TestLoadReducerHandlerTimeoutDefaultsToZero(t *testing.T) {
	t.Parallel()

	if got, err := loadReducerHandlerTimeout(func(string) string { return "" }); err != nil || got != 0 {
		t.Fatalf("loadReducerHandlerTimeout() = %v, %v; want 0, nil (no bound configured)", got, err)
	}
	if got, err := loadReducerHandlerTimeout(nil); err != nil || got != 0 {
		t.Fatalf("loadReducerHandlerTimeout(nil) = %v, %v; want 0, nil", got, err)
	}
}

func TestLoadReducerHandlerTimeoutReadsDuration(t *testing.T) {
	t.Parallel()

	getenv := func(name string) string {
		if name == reducerHandlerTimeoutEnv {
			return "10m"
		}
		return ""
	}
	if got, err := loadReducerHandlerTimeout(getenv); err != nil || got != 10*time.Minute {
		t.Fatalf("loadReducerHandlerTimeout() = %v, %v; want %v, nil", got, err, 10*time.Minute)
	}
}

func TestLoadReducerHandlerTimeoutRejectsBadValues(t *testing.T) {
	t.Parallel()

	for _, raw := range []string{"not-a-duration", "-5m", "10mm"} {
		getenv := func(string) string { return raw }
		if got, err := loadReducerHandlerTimeout(getenv); err == nil {
			t.Fatalf("loadReducerHandlerTimeout(%q) = %v, want error", raw, got)
		}
	}
}

// TestLoadReducerHandlerTimeoutZeroDisables pins the explicit opt-out: "0s"
// parses to no bound. It is distinct from empty (never configured) so an
// operator can loudly disable the bound instead of leaving it unset.
func TestLoadReducerHandlerTimeoutZeroDisables(t *testing.T) {
	t.Parallel()

	for _, raw := range []string{"0s", "0m", "0h"} {
		getenv := func(string) string { return raw }
		if got, err := loadReducerHandlerTimeout(getenv); err != nil || got != 0 {
			t.Fatalf("loadReducerHandlerTimeout(%q) = %v, %v; want 0, nil (explicitly disabled)", raw, got, err)
		}
	}
}

func TestLoadReducerHandlerTimeoutOverridesParsesDomains(t *testing.T) {
	t.Parallel()

	getenv := func(name string) string {
		if name == reducerHandlerTimeoutOverridesEnv {
			return "workload_materialization=10m, service_catalog_correlation=5m"
		}
		return ""
	}
	overrides, err := loadReducerHandlerTimeoutOverrides(getenv)
	if err != nil {
		t.Fatalf("loadReducerHandlerTimeoutOverrides() error = %v, want nil", err)
	}
	if got, want := overrides[reducer.DomainWorkloadMaterialization], 10*time.Minute; got != want {
		t.Fatalf("override workload_materialization = %v, want %v", got, want)
	}
	if got, want := overrides[reducer.DomainServiceCatalogCorrelation], 5*time.Minute; got != want {
		t.Fatalf("override service_catalog_correlation = %v, want %v", got, want)
	}
}

// TestLoadReducerHandlerTimeoutOverridesAcceptsZeroExemption pins #10945
// review: an explicit domain=0s exempts that domain from a default bound
// (HandlerTimeoutFor returns a present 0 as-is), so the loader must store
// 0 rather than fail startup.
func TestLoadReducerHandlerTimeoutOverridesAcceptsZeroExemption(t *testing.T) {
	t.Parallel()

	getenv := func(name string) string {
		if name == reducerHandlerTimeoutOverridesEnv {
			return "workload_materialization=0s"
		}
		return ""
	}
	overrides, err := loadReducerHandlerTimeoutOverrides(getenv)
	if err != nil {
		t.Fatalf("loadReducerHandlerTimeoutOverrides() error = %v, want nil", err)
	}
	bound, ok := overrides[reducer.DomainWorkloadMaterialization]
	if !ok {
		t.Fatalf("overrides = %v, want workload_materialization present", overrides)
	}
	if bound != 0 {
		t.Fatalf("override workload_materialization = %v, want 0 (exempt)", bound)
	}
}

// TestHandlerTimeoutsEnforced pins the startup-log branch: only a positive
// default or a positive override counts as enforced. An all-zero
// configuration (including pure-0s exemption maps) must log disabled.
func TestHandlerTimeoutsEnforced(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name      string
		def       time.Duration
		overrides map[reducercontract.Domain]time.Duration
		want      bool
	}{
		{"unset", 0, nil, false},
		{"all-zero overrides", 0, map[reducercontract.Domain]time.Duration{reducer.DomainWorkloadMaterialization: 0}, false},
		{"positive default", 5 * time.Minute, nil, true},
		{"positive override", 0, map[reducercontract.Domain]time.Duration{reducer.DomainWorkloadMaterialization: 5 * time.Minute}, true},
		{"mixed zero and positive", 0, map[reducercontract.Domain]time.Duration{reducer.DomainWorkloadMaterialization: 0, reducer.DomainServiceCatalogCorrelation: time.Minute}, true},
	} {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := handlerTimeoutsEnforced(tt.def, tt.overrides); got != tt.want {
				t.Fatalf("handlerTimeoutsEnforced(%v, %v) = %v, want %v", tt.def, tt.overrides, got, tt.want)
			}
		})
	}
}

func TestLoadReducerHandlerTimeoutOverridesEmpty(t *testing.T) {
	t.Parallel()

	overrides, err := loadReducerHandlerTimeoutOverrides(func(string) string { return "" })
	if err != nil {
		t.Fatalf("loadReducerHandlerTimeoutOverrides() error = %v, want nil", err)
	}
	if len(overrides) != 0 {
		t.Fatalf("overrides = %v, want empty", overrides)
	}
}

func TestLoadReducerHandlerTimeoutOverridesRejectsBadEntries(t *testing.T) {
	t.Parallel()

	for _, raw := range []string{
		"no-equals-here",
		"not_a_domain=5m",
		"workload_materialization=forever",
		"workload_materialization=-5m",
		"workload_materialization=5m,",
		"workload_materialization=5m,workload_materialization=10m",
	} {
		getenv := func(string) string { return raw }
		if overrides, err := loadReducerHandlerTimeoutOverrides(getenv); err == nil {
			t.Fatalf("loadReducerHandlerTimeoutOverrides(%q) = %v, want error", raw, overrides)
		}
	}
}

func TestIDAnchorCensusConfig(t *testing.T) {
	cfg := loadIDAnchorCensusConfig(func(string) string { return "" })
	if !cfg.Enabled || cfg.PollInterval != time.Hour || cfg.Timeout != 2*time.Minute {
		t.Fatalf("defaults = %+v, want enabled, 1h, 2m", cfg)
	}
	env := map[string]string{
		idAnchorCensusEnabledEnv: "false", idAnchorCensusPollIntervalEnv: "15m", idAnchorCensusTimeoutEnv: "30s",
	}
	cfg = loadIDAnchorCensusConfig(func(k string) string { return env[k] })
	if cfg.Enabled || cfg.PollInterval != 15*time.Minute || cfg.Timeout != 30*time.Second {
		t.Fatalf("overrides = %+v", cfg)
	}
}

// The labeled anchor is a Neo4j statement, so the census runs only there.
func TestIDAnchorCensusStartsOnlyOnNeo4j(t *testing.T) {
	cfg := idAnchorCensusConfig{Enabled: true, PollInterval: time.Hour, Timeout: time.Second}
	tests := []struct {
		name    string
		cfg     idAnchorCensusConfig
		backend runtimecfg.GraphBackend
		want    bool
	}{
		{"neo4j enabled", cfg, runtimecfg.GraphBackendNeo4j, true},
		{"non-neo4j", cfg, runtimecfg.GraphBackend("other"), false},
		{"neo4j disabled", idAnchorCensusConfig{}, runtimecfg.GraphBackendNeo4j, false},
	}
	for _, tc := range tests {
		if got := idAnchorCensusShouldRun(tc.cfg, tc.backend); got != tc.want {
			t.Errorf("%s: shouldRun = %t, want %t", tc.name, got, tc.want)
		}
	}
}

// censusReader answers the census statement and counts reads.
type censusReader struct {
	reads  atomic.Int64
	cypher atomic.Value
}

func (r *censusReader) Run(context.Context, string, map[string]any) ([]map[string]any, error) {
	return nil, nil
}

func (r *censusReader) RunSingle(_ context.Context, cypher string, _ map[string]any) (map[string]any, error) {
	r.reads.Add(1)
	r.cypher.Store(cypher)
	return map[string]any{"id_bearing": int64(4), "via_id": int64(1), "via_uid_only": int64(3), "residual": int64(0)}, nil
}

func TestStartIDAnchorCensusRunsTheStatementOnNeo4jAndStopsOnCancel(t *testing.T) {
	logs := &bytes.Buffer{}
	logger := slog.New(slog.NewTextHandler(logs, nil))
	reader := &censusReader{}
	ctx, cancel := context.WithCancel(context.Background())
	cfg := idAnchorCensusConfig{Enabled: true, PollInterval: time.Hour, Timeout: time.Second}
	wait := startIDAnchorCensus(ctx, cfg, runtimecfg.GraphBackendNeo4j, reader, nil, logger)
	deadline := time.After(2 * time.Second)
	for reader.reads.Load() == 0 {
		select {
		case <-deadline:
			t.Fatal("the startup census pass did not run")
		case <-time.After(5 * time.Millisecond):
		}
	}
	cancel()
	done := make(chan struct{})
	go func() { wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("shutdown wait did not return after cancel")
	}
	if got, _ := reader.cypher.Load().(string); got != anchor.CensusCypher {
		t.Errorf("reader ran %q, want the census statement", got)
	}
	if !strings.Contains(logs.String(), "first_pass=true") {
		t.Errorf("startup pass was not logged:\n%s", logs.String())
	}
}

func TestStartIDAnchorCensusDoesNotReadWhenNotApplicable(t *testing.T) {
	cfg := idAnchorCensusConfig{Enabled: true, PollInterval: time.Hour, Timeout: time.Second}
	for name, tc := range map[string]struct {
		cfg     idAnchorCensusConfig
		backend runtimecfg.GraphBackend
	}{
		"non-neo4j": {cfg, runtimecfg.GraphBackend("other")},
		"disabled":  {idAnchorCensusConfig{}, runtimecfg.GraphBackendNeo4j},
	} {
		logs := &bytes.Buffer{}
		reader := &censusReader{}
		wait := startIDAnchorCensus(context.Background(), tc.cfg, tc.backend, reader, nil, slog.New(slog.NewTextHandler(logs, nil)))
		wait()
		time.Sleep(20 * time.Millisecond)
		if reader.reads.Load() != 0 {
			t.Errorf("%s: the census read the graph", name)
		}
		if !strings.Contains(logs.String(), "id anchor census not started") {
			t.Errorf("%s: no log line says why:\n%s", name, logs.String())
		}
	}
}

func TestIDAnchorCensusReaderPrefersTheRawRunnerOverTheCaptureDecorator(t *testing.T) {
	raw := &censusReader{}
	decorated := &censusReader{}
	got := idAnchorCensusReader(rawReaderAdapter{raw}, decorated)
	if _, err := got.RunSingle(context.Background(), "q", nil); err != nil {
		t.Fatal(err)
	}
	if raw.reads.Load() != 1 || decorated.reads.Load() != 0 {
		t.Fatalf("raw reads=%d decorated reads=%d, want the raw runner only (a decorated read would be recorded in the differential capture)", raw.reads.Load(), decorated.reads.Load())
	}
	if idAnchorCensusReader(nil, nil) != nil {
		t.Error("no reader configured must yield nil, not a typed-nil interface")
	}
}

// rawReaderAdapter lets a censusReader stand in for the raw session runner,
// which is both a CypherReader and a row reader.
type rawReaderAdapter struct{ *censusReader }

func (rawReaderAdapter) QueryCypherExists(context.Context, string, map[string]any) (bool, error) {
	return false, nil
}

func TestGenerationRetentionBatchCooldownAndLeaseConfig(t *testing.T) {
	t.Parallel()

	defaults := maintenance.LoadGenerationRetentionConfig(func(string) string { return "" })
	require.Equal(t, 5*time.Second, defaults.Runner.BatchCooldown)
	require.Equal(t, 5*time.Minute, defaults.Runner.LeaseTTL)
	require.True(t, strings.HasPrefix(defaults.Runner.LeaseOwner, "generation-retention-runner:"))
	require.NoError(t, maintenance.ValidateGenerationRetentionConfig(func(string) string { return "" }, defaults))

	zeroEnv := func(key string) string {
		if key == generationRetentionBatchCooldownEnv {
			return "0"
		}
		return ""
	}
	zeroCfg := maintenance.LoadGenerationRetentionConfig(zeroEnv)
	require.Zero(t, zeroCfg.Runner.BatchCooldown)
	require.NoError(t, maintenance.ValidateGenerationRetentionConfig(zeroEnv, zeroCfg))

	overrideEnv := map[string]string{
		generationRetentionBatchCooldownEnv: "12s",
		generationRetentionLeaseOwnerEnv:    "retention-lane",
		generationRetentionLeaseTTLEnv:      "8m",
	}
	overrideGetenv := func(key string) string { return overrideEnv[key] }
	overrideCfg := maintenance.LoadGenerationRetentionConfig(overrideGetenv)
	require.Equal(t, 12*time.Second, overrideCfg.Runner.BatchCooldown)
	require.Equal(t, 8*time.Minute, overrideCfg.Runner.LeaseTTL)
	require.True(t, strings.HasPrefix(overrideCfg.Runner.LeaseOwner, "retention-lane:"))
	require.NoError(t, maintenance.ValidateGenerationRetentionConfig(overrideGetenv, overrideCfg))

	for _, bad := range []string{"-1s", "5", "nope"} {
		badEnv := func(key string) string {
			if key == generationRetentionBatchCooldownEnv {
				return bad
			}
			return ""
		}
		badCfg := maintenance.LoadGenerationRetentionConfig(badEnv)
		require.ErrorContains(t, maintenance.ValidateGenerationRetentionConfig(badEnv, badCfg), generationRetentionBatchCooldownEnv, "bad cooldown %q", bad)
	}
}

func TestBuildReducerServiceWiresRetentionLeaseAndCooldown(t *testing.T) {
	t.Parallel()

	db := &fakeReducerTransactionalDB{}
	intentStore := intentsstore.NewSharedIntentStore(db)
	service, err := buildReducerService(
		context.Background(),
		db,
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
	require.NoError(t, err)
	require.NotNil(t, service.GenerationRetentionRunner)
	require.Equal(t, intentStore, service.GenerationRetentionRunner.LeaseManager)
	require.Equal(t, 5*time.Second, service.GenerationRetentionRunner.Config.BatchCooldown)
	require.Equal(t, 5*time.Minute, service.GenerationRetentionRunner.Config.LeaseTTL)
	require.True(t, strings.HasPrefix(service.GenerationRetentionRunner.Config.LeaseOwner, "generation-retention-runner:"))
}

func TestBuildReducerServiceDisablesGeneralMaintenanceOnDomainRestrictedLane(t *testing.T) {
	t.Parallel()

	env := map[string]string{
		reducerClaimDomainsEnv:            string(reducer.DomainSupplyChainImpact),
		reducerMaintenanceEnabledEnv:      "false",
		queryProfileEnv:                   string(runtimeprofile.ProfileProduction),
		statusSummaryWriterEnabledEnv:     "true",
		generationRetentionEnabledEnv:     "false",
		changedSinceLinkEnabledEnv:        "true",
		poisonLivenessAutoRetryEnabledEnv: "true",
	}
	getenv := func(key string) string { return env[key] }

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))
	db := &fakeReducerBeginnerDB{}
	intentStore := intentsstore.NewSharedIntentStore(db)
	service, err := buildReducerService(
		context.Background(),
		db,
		stubGraphExecutor{},
		stubCypherExecutor{},
		intentStore,
		stubCypherReader{},
		stubCypherReader{},
		getenv,
		nil,
		nil,
		logger,
		nil,
	)
	require.NoError(t, err)

	logOutput := logBuf.String()
	require.Contains(t, logOutput, "level=WARN")
	require.Contains(t, logOutput, "reducer general maintenance side runners disabled")
	require.Contains(t, logOutput, "generation retention")
	require.Contains(t, logOutput, "liveness sweep")
	require.Contains(t, logOutput, "poison recovery")
	require.Contains(t, logOutput, "status-summary maintenance")
	require.Contains(t, logOutput, "ESHU_REDUCER_MAINTENANCE_ENABLED=true")

	// General maintenance side runners must all be disabled on this lane.
	require.Nil(t, service.GenerationRetentionRunner)
	require.Nil(t, service.ChangedSinceLinkRunner)
	require.Nil(t, service.InfraInventoryReconcileRunner)
	require.Nil(t, service.ConfigArtifactWalkerRunner)
	require.Nil(t, service.GenerationLivenessRunner)
	require.Nil(t, service.PoisonLivenessRunner)
	require.Nil(t, service.GraphOrphanSweepRunner)
	require.Nil(t, service.CodeValueFlowStaleCleanupRunner)
	require.Nil(t, service.SearchVectorBuildRunner)
	require.Nil(t, service.SharedProjectionRunner)
	require.Nil(t, service.CodeCallProjectionRunner)
	require.Nil(t, service.RepoDependencyProjectionRunner)
	require.Nil(t, service.CodeReachabilityProjectionRunner)
	require.Nil(t, service.GraphProjectionPhaseRepairer)
	require.Nil(t, service.CollectorEvidenceSummaryMaintainer)
	require.Nil(t, service.CrossScopeCompletionRunner)
	require.Nil(t, service.ActivationObligationRunner)
	require.Nil(t, service.ProducerActivationRunner)

	// Vulnerability-lane maintainers stay enabled by default.
	require.NotNil(t, service.SupplyChainImpactWinnersMaintainer)
	require.NotNil(t, service.AdvisoryCatalogRollupMaintainer)

	// Status summary writer must also stay nil when maintenance is disabled.
	maintEnabled, err := maintenance.LoadReducerMaintenanceEnabled(getenv)
	require.NoError(t, err)
	withSummary, err := handlers.WithStatusSummaryWriter(service, maintEnabled, getenv, db, nil, nil, nil)
	require.NoError(t, err)
	require.Nil(t, withSummary.StatusSummaryWriter)
}

func TestBuildReducerServiceRejectsDisabledMaintenanceWithoutClaimDomainsInProduction(t *testing.T) {
	t.Parallel()

	for _, profile := range []string{"", string(runtimeprofile.ProfileProduction)} {
		profile := profile
		t.Run("profile_"+profile, func(t *testing.T) {
			t.Parallel()
			env := map[string]string{
				reducerMaintenanceEnabledEnv:           "false",
				queryProfileEnv:                        profile,
				activationObligationConsumerEnabledEnv: "false",
				producerActivationConsumerEnabledEnv:   "false",
			}
			db := &fakeReducerTransactionalDB{}
			_, err := buildReducerService(
				context.Background(),
				db,
				stubGraphExecutor{},
				stubCypherExecutor{},
				intentsstore.NewSharedIntentStore(db),
				stubCypherReader{},
				stubCypherReader{},
				func(key string) string { return env[key] },
				nil,
				nil,
				nil,
				nil,
			)
			require.Error(t, err)
			require.ErrorContains(t, err, reducerMaintenanceEnabledEnv)
			require.ErrorContains(t, err, reducerClaimDomainsEnv)
		})
	}

	t.Run("invalid boolean fails closed", func(t *testing.T) {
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
				if key == reducerMaintenanceEnabledEnv {
					return "not-a-bool"
				}
				return ""
			}),
			nil,
			nil,
			nil,
			nil,
		)
		require.ErrorContains(t, err, reducerMaintenanceEnabledEnv)
	})

	t.Run("allowed on explicit local profile without claim domains", func(t *testing.T) {
		t.Parallel()
		env := map[string]string{
			reducerMaintenanceEnabledEnv: "false",
			queryProfileEnv:              string(runtimeprofile.ProfileLocalAuthoritative),
		}
		db := &fakeReducerTransactionalDB{}
		service, err := buildReducerService(
			context.Background(),
			db,
			stubGraphExecutor{},
			stubCypherExecutor{},
			intentsstore.NewSharedIntentStore(db),
			stubCypherReader{},
			stubCypherReader{},
			func(key string) string { return env[key] },
			nil,
			nil,
			nil,
			nil,
		)
		require.NoError(t, err)
		require.Nil(t, service.GenerationRetentionRunner)
		require.Nil(t, service.SharedProjectionRunner)
	})
}

func TestBuildReducerServiceWinnersAndRollupLaneOptOuts(t *testing.T) {
	t.Parallel()

	env := map[string]string{
		supplyChainImpactWinnersEnabledEnv:     "false",
		advisoryCatalogRollupEnabledEnv:        "false",
		activationObligationConsumerEnabledEnv: "false",
		producerActivationConsumerEnabledEnv:   "false",
	}
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))
	db := &fakeReducerTransactionalDB{}
	service, err := buildReducerService(
		context.Background(),
		db,
		stubGraphExecutor{},
		stubCypherExecutor{},
		intentsstore.NewSharedIntentStore(db),
		stubCypherReader{},
		stubCypherReader{},
		func(key string) string { return env[key] },
		nil,
		nil,
		logger,
		nil,
	)
	require.NoError(t, err)
	require.Nil(t, service.SupplyChainImpactWinnersMaintainer)
	require.Nil(t, service.AdvisoryCatalogRollupMaintainer)
	// General maintenance runners stay active on the general lane.
	require.NotNil(t, service.GenerationRetentionRunner)
	require.NotNil(t, service.SharedProjectionRunner)
	require.NotNil(t, service.GraphOrphanSweepRunner)

	logOutput := logBuf.String()
	require.Contains(t, logOutput, "level=WARN")
	require.Contains(t, logOutput, "ESHU_SUPPLY_CHAIN_IMPACT_WINNERS_ENABLED=false")
	require.Contains(t, logOutput, "supply-chain impact winners reconciliation and stale-access rebuild are stopped on this lane")
	require.Contains(t, logOutput, "ESHU_SUPPLY_CHAIN_IMPACT_WINNERS_ENABLED=true")
	require.Contains(t, logOutput, "ESHU_ADVISORY_CATALOG_ROLLUP_ENABLED=false")
	require.Contains(t, logOutput, "advisory catalog rollup reconciliation is stopped on this lane")
	require.Contains(t, logOutput, "ESHU_ADVISORY_CATALOG_ROLLUP_ENABLED=true")
}

func TestLoadRepoDependencyProjectionConfigBoundsWorkers(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		raw     string
		backend runtimecfg.GraphBackend
		want    int
	}{
		{name: "empty Neo4j defaults to unscaled one", backend: runtimecfg.GraphBackendNeo4j, want: 1},
		{name: "one", raw: "1", backend: runtimecfg.GraphBackendNeo4j, want: 1},
		{name: "two", raw: "2", backend: runtimecfg.GraphBackendNeo4j, want: 2},
		{name: "four", raw: "4", backend: runtimecfg.GraphBackendNeo4j, want: 4},
		{name: "invalid Neo4j falls back to unscaled one", raw: "3", backend: runtimecfg.GraphBackendNeo4j, want: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cfg := loadRepoDependencyProjectionConfig(func(name string) string {
				if name == repoDependencyProjectionWorkersEnv {
					return tc.raw
				}
				return ""
			}, tc.backend)
			if got := cfg.Workers; got != tc.want {
				t.Fatalf("repo dependency workers = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestLoadRepoDependencyProjectionConfigSafetyBudgets(t *testing.T) {
	t.Parallel()

	defaults := loadRepoDependencyProjectionConfig(
		func(string) string { return "" },
		runtimecfg.GraphBackendNeo4j,
	)
	if got, want := defaults.LeaseTTL, 5*time.Minute; got != want {
		t.Fatalf("default repo dependency lease TTL = %v, want %v", got, want)
	}
	if got, want := defaults.CycleTimeout, 45*time.Second; got != want {
		t.Fatalf("default repo dependency cycle timeout = %v, want %v", got, want)
	}
	if got, want := defaults.GraphQuiescenceBudget, defaultRepoDependencyGraphQuiescenceBudget; got != want {
		t.Fatalf("default graph quiescence budget = %v, want %v", got, want)
	}

	overrides := loadRepoDependencyProjectionConfig(func(name string) string {
		switch name {
		case repoDependencyProjectionLeaseTTLEnv:
			return "6m"
		case repoDependencyProjectionCycleTimeoutEnv:
			return "1m"
		case appgraph.CanonicalWriteTimeoutEnv:
			return "2m"
		default:
			return ""
		}
	}, runtimecfg.GraphBackendNeo4j)
	if got, want := overrides.LeaseTTL, 6*time.Minute; got != want {
		t.Fatalf("overridden repo dependency lease TTL = %v, want %v", got, want)
	}
	if got, want := overrides.CycleTimeout, time.Minute; got != want {
		t.Fatalf("overridden repo dependency cycle timeout = %v, want %v", got, want)
	}
	if got, want := overrides.GraphQuiescenceBudget, 2*time.Minute; got != want {
		t.Fatalf("overridden graph quiescence budget = %v, want %v", got, want)
	}
}

func TestLoadRepoDependencyProjectionConfigUsesPerProcessLeaseOwner(t *testing.T) {
	t.Parallel()

	cfg := loadRepoDependencyProjectionConfig(func(name string) string {
		if name == repoDependencyProjectionLeaseOwnerEnv {
			return "operator-prefix"
		}
		return ""
	}, runtimecfg.GraphBackendNeo4j)
	if cfg.LeaseOwner == "operator-prefix" || !strings.HasPrefix(cfg.LeaseOwner, "operator-prefix:") {
		t.Fatalf("repo dependency lease owner = %q, want operator prefix plus per-process identity", cfg.LeaseOwner)
	}
	parts := strings.Split(cfg.LeaseOwner, ":")
	if len(parts) < 4 || strings.TrimSpace(parts[len(parts)-3]) == "" ||
		strings.TrimSpace(parts[len(parts)-2]) == "" || strings.TrimSpace(parts[len(parts)-1]) == "" {
		t.Fatalf("repo dependency lease owner = %q, want non-empty hostname, pid, and boot nonce suffix", cfg.LeaseOwner)
	}
	if parts[len(parts)-2] != strconv.Itoa(os.Getpid()) {
		t.Fatalf("repo dependency lease owner = %q, want current process pid before boot nonce", cfg.LeaseOwner)
	}
	if len(parts[len(parts)-1]) < 16 {
		t.Fatalf("repo dependency lease owner = %q, want boot-unique nonce", cfg.LeaseOwner)
	}
}

func TestLoadRepoDependencyProjectionConfigLeaseOwnerStableWithinBoot(t *testing.T) {
	t.Parallel()

	first := loadRepoDependencyProjectionConfig(
		func(string) string { return "" }, runtimecfg.GraphBackendNeo4j,
	).LeaseOwner
	second := loadRepoDependencyProjectionConfig(
		func(string) string { return "" }, runtimecfg.GraphBackendNeo4j,
	).LeaseOwner
	if first != second {
		t.Fatalf("repo dependency lease owner changed within one process boot: %q != %q", first, second)
	}
}

func TestLoadRepoDependencyProjectionConfigDefaultLeaseOwnerIsPerProcess(t *testing.T) {
	t.Parallel()

	cfg := loadRepoDependencyProjectionConfig(
		func(string) string { return "" }, runtimecfg.GraphBackendNeo4j,
	)
	if cfg.LeaseOwner == defaultRepoDependencyProjectionLeaseOwner ||
		!strings.HasPrefix(cfg.LeaseOwner, defaultRepoDependencyProjectionLeaseOwner+":") {
		t.Fatalf(
			"repo dependency lease owner = %q, want %q prefix plus per-process identity",
			cfg.LeaseOwner,
			defaultRepoDependencyProjectionLeaseOwner,
		)
	}
}

func TestLoadReducerWorkerCountExplicitZeroEnablesMaintenanceOnly(t *testing.T) {
	t.Parallel()

	for _, backend := range []runtimecfg.GraphBackend{
		runtimecfg.GraphBackendNeo4j,
		runtimecfg.GraphBackendNeo4j,
	} {
		for _, raw := range []string{"0", " 0 "} {
			got := loadReducerWorkerCount(func(k string) string {
				if k == reducerWorkersEnv {
					return raw
				}
				return ""
			}, backend)
			require.Equal(t, 0, got, "backend=%s raw=%q", backend, raw)
		}

		for _, invalid := range []string{"", "-1", "-5", "not-a-number"} {
			got := loadReducerWorkerCount(func(k string) string {
				if k == reducerWorkersEnv {
					return invalid
				}
				return ""
			}, backend)
			require.GreaterOrEqual(t, got, 1, "backend=%s raw=%q should fall back to positive worker default", backend, invalid)
		}
	}
}

func TestLoadReducerBatchPrefetchDepthReturnsZeroWhenWorkersZero(t *testing.T) {
	t.Parallel()

	for _, raw := range []string{"", "0", "8", "64"} {
		got := loadReducerBatchPrefetchDepth(func(k string) string {
			if k == reducerBatchPrefetchDepthEnv {
				return raw
			}
			return ""
		}, 0, 16)
		require.Equal(t, 0, got, "raw=%q with workers=0 must return 0", raw)
	}
}

func TestCodeReachabilityProjectionRunnerForHandlesZeroWorkersSafely(t *testing.T) {
	t.Parallel()

	db := &fakeReducerDB{}
	runner := codeReachabilityProjectionRunnerFor(db, worker.LoadConfig(func(string) string { return "" }), 0, func(string) string { return "" }, nil, nil)
	require.NotNil(t, runner)
	require.Equal(t, 0, runner.Config.Concurrency)
}

func TestBuildReducerServiceRejectsInvalidMaintenanceOnlyConfigurations(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name         string
		env          map[string]string
		wantContains []string
	}{
		{
			name: "workers=0 with maintenance disabled in production",
			env: map[string]string{
				reducerWorkersEnv:            "0",
				reducerMaintenanceEnabledEnv: "false",
				queryProfileEnv:              string(runtimeprofile.ProfileProduction),
			},
			wantContains: []string{reducerWorkersEnv, reducerMaintenanceEnabledEnv},
		},
		{
			name: "workers=0 with maintenance disabled even on local profile",
			env: map[string]string{
				reducerWorkersEnv:            "0",
				reducerMaintenanceEnabledEnv: "false",
				queryProfileEnv:              string(runtimeprofile.ProfileLocalAuthoritative),
			},
			wantContains: []string{reducerWorkersEnv, reducerMaintenanceEnabledEnv},
		},
		{
			name: "workers=0 with plural claim domains set",
			env: map[string]string{
				reducerWorkersEnv:            "0",
				reducerMaintenanceEnabledEnv: "true",
				reducerClaimDomainsEnv:       string(reducer.DomainSupplyChainImpact),
			},
			wantContains: []string{reducerWorkersEnv, reducerClaimDomainsEnv},
		},
		{
			name: "workers=0 with legacy singular claim domain set",
			env: map[string]string{
				reducerWorkersEnv:            "0",
				reducerMaintenanceEnabledEnv: "true",
				reducerClaimDomainEnv:        string(reducer.DomainSupplyChainImpact),
			},
			wantContains: []string{reducerWorkersEnv, reducerClaimDomainEnv},
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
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
				obligationConsumerDisabledGetenv(func(key string) string { return tc.env[key] }),
				nil,
				nil,
				nil,
				nil,
			)
			require.Error(t, err)
			for _, sub := range tc.wantContains {
				require.ErrorContains(t, err, sub)
			}
		})
	}
}

func TestCanonicalWorkerLanesParseAndWireWithoutMaintenance(t *testing.T) {
	t.Parallel()

	lanes := reducer.CanonicalWorkerLanes()
	require.Len(t, lanes, 4)

	for _, lane := range lanes {
		lane := lane
		t.Run(lane.Name, func(t *testing.T) {
			t.Parallel()

			joined := strings.Join(reducerDomainStrings(lane.Domains), ",")
			env := map[string]string{
				reducerWorkersEnv:                  "4",
				reducerClaimDomainsEnv:             joined,
				reducerMaintenanceEnabledEnv:       "false",
				supplyChainImpactWinnersEnabledEnv: "false",
				advisoryCatalogRollupEnabledEnv:    "false",
				"ESHU_SECRET_LINES_REPAIR_ENABLED": "false",
				queryProfileEnv:                    string(runtimeprofile.ProfileProduction),
			}
			getenv := func(key string) string { return env[key] }

			parsed, err := loadReducerClaimDomains(getenv)
			require.NoError(t, err)
			require.True(t, slices.Equal(parsed, lane.Domains))

			repairCfg, err := loadSecretLinesRepairConfig(getenv)
			require.NoError(t, err)
			require.False(t, repairCfg.Enabled)

			// Disabled secret-lines repair must return nil pool without dialing Postgres.
			lockPool, err := openSecretLinesLockPool(context.Background(), repairCfg, getenv)
			require.NoError(t, err)
			require.Nil(t, lockPool)

			db := &fakeReducerBeginnerDB{}
			service, err := buildReducerService(
				context.Background(),
				db,
				stubGraphExecutor{},
				stubCypherExecutor{},
				intentsstore.NewSharedIntentStore(db),
				stubCypherReader{},
				stubCypherReader{},
				getenv,
				nil,
				nil,
				nil,
				nil,
			)
			require.NoError(t, err)
			require.False(t, service.MaintenanceOnly)
			require.Equal(t, 4, service.Workers)

			queue, ok := service.WorkSource.(reducerqueue.ReducerQueue)
			require.True(t, ok)
			require.True(t, slices.Equal(queue.ClaimDomains, lane.Domains))

			// All maintenance, winners, rollup, and status summary runners must be nil.
			require.Nil(t, service.SupplyChainImpactWinnersMaintainer)
			require.Nil(t, service.AdvisoryCatalogRollupMaintainer)
			require.Nil(t, service.GenerationRetentionRunner)
			require.Nil(t, service.SharedProjectionRunner)
			require.Nil(t, service.CodeCallProjectionRunner)
			require.Nil(t, service.RepoDependencyProjectionRunner)
			require.Nil(t, service.CodeReachabilityProjectionRunner)
			require.Nil(t, service.CollectorEvidenceSummaryMaintainer)
			require.Nil(t, service.CrossScopeCompletionRunner)
			require.Nil(t, service.GraphOrphanSweepRunner)

			maintEnabled, err := maintenance.LoadReducerMaintenanceEnabled(getenv)
			require.NoError(t, err)
			withSummary, err := handlers.WithStatusSummaryWriter(service, maintEnabled, getenv, db, nil, nil, nil)
			require.NoError(t, err)
			require.Nil(t, withSummary.StatusSummaryWriter)
		})
	}
}

func TestMaintenanceOnlyLaneWiresMaintenanceRunnersWithZeroWorkers(t *testing.T) {
	t.Parallel()

	env := map[string]string{
		reducerWorkersEnv:                      "0",
		reducerMaintenanceEnabledEnv:           "true",
		supplyChainImpactWinnersEnabledEnv:     "true",
		advisoryCatalogRollupEnabledEnv:        "true",
		"ESHU_SECRET_LINES_REPAIR_ENABLED":     "true",
		activationObligationConsumerEnabledEnv: "false",
		producerActivationConsumerEnabledEnv:   "false",
	}
	getenv := func(key string) string { return env[key] }

	repairCfg, err := loadSecretLinesRepairConfig(getenv)
	require.NoError(t, err)
	require.True(t, repairCfg.Enabled)

	db := &fakeReducerTransactionalDB{}
	service, err := buildReducerService(
		context.Background(),
		db,
		stubGraphExecutor{},
		stubCypherExecutor{},
		intentsstore.NewSharedIntentStore(db),
		stubCypherReader{},
		stubCypherReader{},
		getenv,
		nil,
		nil,
		nil,
		nil,
	)
	require.NoError(t, err)
	require.True(t, service.MaintenanceOnly)
	require.Equal(t, 0, service.Workers)
	require.Equal(t, 0, service.BatchPrefetchDepth)

	// Maintenance, winners, rollup, and projection runners must all be wired.
	require.NotNil(t, service.SupplyChainImpactWinnersMaintainer)
	require.NotNil(t, service.AdvisoryCatalogRollupMaintainer)
	require.NotNil(t, service.GenerationRetentionRunner)
	require.NotNil(t, service.SharedProjectionRunner)
	require.NotNil(t, service.CodeCallProjectionRunner)
	require.NotNil(t, service.RepoDependencyProjectionRunner)
	require.NotNil(t, service.CodeReachabilityProjectionRunner)
	require.NotNil(t, service.CollectorEvidenceSummaryMaintainer)
	require.NotNil(t, service.CrossScopeCompletionRunner)
	require.NotNil(t, service.GraphOrphanSweepRunner)

	// #12925: the collector evidence maintainer runs incremental refreshes
	// between full resweeps only when the refresher and both watermark
	// lookups are wired; without them every cycle is a full fact scan.
	evidenceMaintainer := service.CollectorEvidenceSummaryMaintainer
	require.NotNil(t, evidenceMaintainer.Rebuilder)
	require.NotNil(t, evidenceMaintainer.Refresher)
	require.NotNil(t, evidenceMaintainer.Freshness)
	require.NotNil(t, evidenceMaintainer.FullFreshness)
}

func TestParseWorkerLaneDomainsAcceptsCanonicalDomains(t *testing.T) {
	t.Parallel()

	lanes := reducer.CanonicalWorkerLanes()
	require.NotEmpty(t, lanes)
	for _, lane := range lanes {
		require.NotEmpty(t, lane.Name)
		require.NotEmpty(t, lane.Domains)
	}
}
