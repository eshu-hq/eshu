// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestLoadRelationshipReferenceKeyBackfillConfig(t *testing.T) {
	t.Parallel()

	defaults, err := loadRelationshipReferenceKeyBackfillConfig(func(string) string { return "" })
	if err != nil {
		t.Fatalf("defaults: %v", err)
	}
	if !defaults.Enabled || defaults.FastPollInterval != 2*time.Second || defaults.IdlePollInterval != 5*time.Minute ||
		defaults.BatchesPerPass != 25 || defaults.PageSize != 500 {
		t.Fatalf("defaults = %+v, want Enabled=true FastPoll=2s IdlePoll=5m Batches=25 Page=500", defaults)
	}

	overrides := map[string]string{
		relationshipReferenceKeyBackfillEnabledEnv:        "false",
		relationshipReferenceKeyBackfillFastPollEnv:       "500ms",
		relationshipReferenceKeyBackfillIdlePollEnv:       "2m",
		relationshipReferenceKeyBackfillBatchesPerPassEnv: "10",
		relationshipReferenceKeyBackfillPageSizeEnv:       "100",
	}
	cfg, err := loadRelationshipReferenceKeyBackfillConfig(func(k string) string { return overrides[k] })
	if err != nil {
		t.Fatalf("overrides: %v", err)
	}
	if cfg.Enabled || cfg.FastPollInterval != 500*time.Millisecond || cfg.IdlePollInterval != 2*time.Minute ||
		cfg.BatchesPerPass != 10 || cfg.PageSize != 100 {
		t.Fatalf("overrides = %+v", cfg)
	}

	for _, tc := range []struct {
		key, val string
	}{
		{relationshipReferenceKeyBackfillEnabledEnv, "maybe"},
		{relationshipReferenceKeyBackfillFastPollEnv, "50ms"},
		{relationshipReferenceKeyBackfillFastPollEnv, "bad"},
		{relationshipReferenceKeyBackfillIdlePollEnv, "500ms"},
		{relationshipReferenceKeyBackfillIdlePollEnv, "bad"},
		{relationshipReferenceKeyBackfillBatchesPerPassEnv, "0"},
		{relationshipReferenceKeyBackfillBatchesPerPassEnv, "-5"},
		{relationshipReferenceKeyBackfillBatchesPerPassEnv, "abc"},
		{relationshipReferenceKeyBackfillPageSizeEnv, "0"},
		{relationshipReferenceKeyBackfillPageSizeEnv, "-1"},
		{relationshipReferenceKeyBackfillPageSizeEnv, "xyz"},
	} {
		t.Run(tc.key+"="+tc.val, func(t *testing.T) {
			t.Parallel()
			_, err := loadRelationshipReferenceKeyBackfillConfig(func(k string) string {
				if k == tc.key {
					return tc.val
				}
				return ""
			})
			if err == nil {
				t.Fatalf("expected error for %s=%q", tc.key, tc.val)
			}
		})
	}
}

func TestRelationshipReferenceKeyBackfillAdvisoryLockIDUnique(t *testing.T) {
	t.Parallel()

	for name, other := range map[string][2]int{
		"package_manifest": {packageManifestBackfillAdvisoryLockClass, packageManifestBackfillAdvisoryLockID},
		"security_alert":   {securityAlertKeyBackfillAdvisoryLockClass, securityAlertKeyBackfillAdvisoryLockID},
		"argocd_scope":     {argoCDScopeIndexAdvisoryLockClass, argoCDScopeIndexAdvisoryLockID},
		"supports":         {supportsBackfillAdvisoryLockClass, supportsBackfillAdvisoryLockID},
		"stable_key_fill":  {supportsBackfillAdvisoryLockClass, stableKeyFillAdvisoryLockID},
		"key_presence":     {supportsBackfillAdvisoryLockClass, keyPresenceFillAdvisoryLockID},
	} {
		if relationshipReferenceKeyBackfillAdvisoryLockClass == other[0] &&
			relationshipReferenceKeyBackfillAdvisoryLockID == other[1] {
			t.Fatalf("lock (%d,%d) collides with %s lock (%d,%d)",
				relationshipReferenceKeyBackfillAdvisoryLockClass, relationshipReferenceKeyBackfillAdvisoryLockID,
				name, other[0], other[1])
		}
	}
}

func TestRelationshipReferenceKeyBackfillPollInterval(t *testing.T) {
	t.Parallel()

	cfg := relationshipReferenceKeyBackfillConfig{
		Enabled:          true,
		FastPollInterval: 2 * time.Second,
		IdlePollInterval: 5 * time.Minute,
		BatchesPerPass:   25,
		PageSize:         500,
	}
	for _, tc := range []struct {
		name  string
		ran   bool
		ready bool
		err   error
		want  time.Duration
	}{
		{name: "active backfill", ran: true, ready: false, want: 2 * time.Second},
		{name: "ready idle", ran: true, ready: true, want: 5 * time.Minute},
		{name: "contended replica", ran: false, ready: false, want: 5 * time.Minute},
		{name: "failed pass", ran: true, ready: false, err: errors.New("boom"), want: 5 * time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := relationshipReferenceKeyBackfillPollInterval(cfg, tc.ran, tc.ready, tc.err); got != tc.want {
				t.Fatalf("poll interval = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestStartRelationshipReferenceKeyBackfillDisabledAndShutdownDrain(t *testing.T) {
	t.Parallel()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	ranDisabled := false
	waitDisabled := startRelationshipReferenceKeyBackfill(context.Background(), relationshipReferenceKeyBackfillConfig{Enabled: false}, func(context.Context) error {
		ranDisabled = true
		return nil
	}, logger)
	waitDisabled()
	if ranDisabled {
		t.Fatal("disabled backfill must not start")
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started := make(chan struct{})
	release := make(chan struct{})
	wait := startRelationshipReferenceKeyBackfill(ctx, relationshipReferenceKeyBackfillConfig{Enabled: true}, func(runCtx context.Context) error {
		close(started)
		<-runCtx.Done()
		<-release
		return runCtx.Err()
	}, logger)

	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("backfill did not start")
	}
	cancel()
	waited := make(chan struct{})
	go func() {
		wait()
		close(waited)
	}()
	select {
	case <-waited:
		t.Fatal("wait returned before runner drained")
	case <-time.After(20 * time.Millisecond):
	}
	close(release)
	select {
	case <-waited:
	case <-time.After(time.Second):
		t.Fatal("wait did not return after runner exited")
	}
}

func TestRelationshipReferenceKeyBackfillPassTelemetry(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst, err := telemetry.NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	ctx := context.Background()
	for _, pass := range []struct {
		ran    bool
		report postgres.RelationshipReferenceCandidateKeyBackfillReport
		err    error
	}{
		{ran: false},
		{ran: true, err: errors.New("db error")},
		{ran: true, report: postgres.RelationshipReferenceCandidateKeyBackfillReport{Ready: false, Completed: false}},
		{ran: true, report: postgres.RelationshipReferenceCandidateKeyBackfillReport{Ready: false, Completed: true, OrphansRemaining: 3}},
		{ran: true, report: postgres.RelationshipReferenceCandidateKeyBackfillReport{Ready: true, Completed: true, OrphansRemaining: 0, MarkedReady: true}},
	} {
		recordRelationshipReferenceKeyBackfillPass(ctx, inst, pass.ran, pass.report, pass.err, time.Second)
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	got := map[string]int64{}
	var readyVal, orphansVal int64
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			switch m.Name {
			case "eshu_dp_relationship_reference_key_backfill_passes_total":
				for _, dp := range m.Data.(metricdata.Sum[int64]).DataPoints {
					for _, attr := range dp.Attributes.ToSlice() {
						if string(attr.Key) == telemetry.MetricDimensionOutcome {
							got[attr.Value.AsString()] += dp.Value
						}
					}
				}
			case "eshu_dp_relationship_reference_key_backfill_ready":
				readyVal = m.Data.(metricdata.Gauge[int64]).DataPoints[0].Value
			case "eshu_dp_relationship_reference_key_backfill_orphans":
				orphansVal = m.Data.(metricdata.Gauge[int64]).DataPoints[0].Value
			}
		}
	}
	for outcome, want := range map[string]int64{
		telemetry.RelationshipReferenceKeyBackfillOutcomeContended:  1,
		telemetry.RelationshipReferenceKeyBackfillOutcomeFailed:     1,
		telemetry.RelationshipReferenceKeyBackfillOutcomeIncomplete: 2,
		telemetry.RelationshipReferenceKeyBackfillOutcomeReady:      1,
	} {
		if got[outcome] != want {
			t.Errorf("outcome %s = %d, want %d", outcome, got[outcome], want)
		}
	}
	if readyVal != 1 || orphansVal != 0 {
		t.Errorf("ready=%d orphans=%d, want 1/0", readyVal, orphansVal)
	}
}
