// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	apptelemetry "github.com/eshu-hq/eshu/go/internal/app/reducer/telemetry"

	"github.com/eshu-hq/eshu/go/internal/contract/clock"
	runtimecfg "github.com/eshu-hq/eshu/go/internal/runtime"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/telemetry/snapshot"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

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
