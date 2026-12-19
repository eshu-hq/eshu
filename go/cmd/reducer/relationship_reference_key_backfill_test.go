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
		"package_manifest":    {packageManifestBackfillAdvisoryLockClass, packageManifestBackfillAdvisoryLockID},
		"security_alert":      {securityAlertKeyBackfillAdvisoryLockClass, securityAlertKeyBackfillAdvisoryLockID},
		"argocd_scope":        {argoCDScopeIndexAdvisoryLockClass, argoCDScopeIndexAdvisoryLockID},
		"supports_backfill":   {supportsBackfillAdvisoryLockClass, supportsBackfillAdvisoryLockID},
		"asset_index":         {supportsBackfillAdvisoryLockClass, assetIndexBackfillLockID},
		"legacy_vuln_retract": {supportsBackfillAdvisoryLockClass, legacyVulnIntelRetractAdvisoryLockID},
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

func collectRelationshipReferenceKeyBackfillMetrics(t *testing.T, ctx context.Context, reader *sdkmetric.ManualReader) (map[string]int64, int64, int64, bool) {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	got := map[string]int64{}
	var readyVal, orphansVal int64
	var sawOrphans bool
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
				if pts := m.Data.(metricdata.Gauge[int64]).DataPoints; len(pts) > 0 {
					readyVal = pts[0].Value
				}
			case "eshu_dp_relationship_reference_key_backfill_orphans":
				if pts := m.Data.(metricdata.Gauge[int64]).DataPoints; len(pts) > 0 {
					orphansVal = pts[0].Value
					sawOrphans = true
				}
			}
		}
	}
	return got, readyVal, orphansVal, sawOrphans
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
		// Reachable Pass 3 verifying state: incomplete pass observing non-zero lingering orphans.
		{ran: true, report: postgres.RelationshipReferenceCandidateKeyBackfillReport{Ready: false, Completed: false, OrphansRemaining: 3}},
	} {
		recordRelationshipReferenceKeyBackfillPass(ctx, inst, pass.ran, pass.report, pass.err, time.Second)
	}

	_, readyMid, orphansMid, sawOrphansMid := collectRelationshipReferenceKeyBackfillMetrics(t, ctx, reader)
	if !sawOrphansMid || readyMid != 0 || orphansMid != 3 {
		t.Fatalf("mid-backfill gauges: sawOrphans=%v ready=%d orphans=%d, want true/0/3", sawOrphansMid, readyMid, orphansMid)
	}

	// Final ready pass stamps ready=1 and resets orphans gauge to 0.
	recordRelationshipReferenceKeyBackfillPass(
		ctx, inst, true,
		postgres.RelationshipReferenceCandidateKeyBackfillReport{Ready: true, Completed: true, OrphansRemaining: 0, MarkedReady: true},
		nil, time.Second,
	)

	got, readyVal, orphansVal, sawOrphans := collectRelationshipReferenceKeyBackfillMetrics(t, ctx, reader)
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
	if !sawOrphans || readyVal != 1 || orphansVal != 0 {
		t.Errorf("final gauges: sawOrphans=%v ready=%d orphans=%d, want true/1/0", sawOrphans, readyVal, orphansVal)
	}

	// Post-ready marker revocation that yields before re-stamping emits outcome="revoked"
	// and drops the ready gauge back to 0.
	recordRelationshipReferenceKeyBackfillPass(
		ctx, inst, true,
		postgres.RelationshipReferenceCandidateKeyBackfillReport{Ready: false, Completed: false, MarkerRevoked: true},
		nil, time.Second,
	)
	gotRev, readyRev, _, _ := collectRelationshipReferenceKeyBackfillMetrics(t, ctx, reader)
	if gotRev[telemetry.RelationshipReferenceKeyBackfillOutcomeRevoked] != 1 || readyRev != 0 {
		t.Fatalf("revoked incomplete pass: revoked=%d ready=%d, want 1/0", gotRev[telemetry.RelationshipReferenceKeyBackfillOutcomeRevoked], readyRev)
	}

	// Post-ready marker revocation that finishes Pass 1..4 and re-stamps in one pass still
	// emits outcome="revoked" while setting ready=1 and orphans=0.
	recordRelationshipReferenceKeyBackfillPass(
		ctx, inst, true,
		postgres.RelationshipReferenceCandidateKeyBackfillReport{Ready: true, Completed: true, MarkerRevoked: true, MarkedReady: true, OrphansRemaining: 0},
		nil, time.Second,
	)
	gotRevDone, readyRevDone, orphansRevDone, _ := collectRelationshipReferenceKeyBackfillMetrics(t, ctx, reader)
	if gotRevDone[telemetry.RelationshipReferenceKeyBackfillOutcomeRevoked] != 2 || readyRevDone != 1 || orphansRevDone != 0 {
		t.Fatalf("revoked+restamped pass: revoked=%d ready=%d orphans=%d, want 2/1/0",
			gotRevDone[telemetry.RelationshipReferenceKeyBackfillOutcomeRevoked], readyRevDone, orphansRevDone)
	}
}
