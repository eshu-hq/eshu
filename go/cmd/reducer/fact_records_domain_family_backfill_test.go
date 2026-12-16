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
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill/domain/family"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestLoadFactRecordsDomainFamilyBackfillConfig(t *testing.T) {
	t.Parallel()

	defaults, err := loadFactRecordsDomainFamilyBackfillConfig(func(string) string { return "" })
	if err != nil {
		t.Fatalf("defaults: %v", err)
	}
	if !defaults.Enabled || defaults.FastPollInterval != 2*time.Second || defaults.IdlePollInterval != 5*time.Minute ||
		defaults.BatchesPerPass != 25 || defaults.PageSize != 1000 {
		t.Fatalf("defaults = %+v, want Enabled=true FastPoll=2s IdlePoll=5m Batches=25 Page=1000", defaults)
	}

	overrides := map[string]string{
		factRecordsDomainFamilyBackfillEnabledEnv:        "false",
		factRecordsDomainFamilyBackfillFastPollEnv:       "500ms",
		factRecordsDomainFamilyBackfillIdlePollEnv:       "2m",
		factRecordsDomainFamilyBackfillBatchesPerPassEnv: "10",
		factRecordsDomainFamilyBackfillPageSizeEnv:       "250",
	}
	cfg, err := loadFactRecordsDomainFamilyBackfillConfig(func(k string) string { return overrides[k] })
	if err != nil {
		t.Fatalf("overrides: %v", err)
	}
	if cfg.Enabled || cfg.FastPollInterval != 500*time.Millisecond || cfg.IdlePollInterval != 2*time.Minute ||
		cfg.BatchesPerPass != 10 || cfg.PageSize != 250 {
		t.Fatalf("overrides = %+v", cfg)
	}

	for _, tc := range []struct {
		key, val string
	}{
		{factRecordsDomainFamilyBackfillEnabledEnv, "maybe"},
		{factRecordsDomainFamilyBackfillFastPollEnv, "50ms"},
		{factRecordsDomainFamilyBackfillFastPollEnv, "bad"},
		{factRecordsDomainFamilyBackfillIdlePollEnv, "500ms"},
		{factRecordsDomainFamilyBackfillIdlePollEnv, "bad"},
		{factRecordsDomainFamilyBackfillBatchesPerPassEnv, "0"},
		{factRecordsDomainFamilyBackfillBatchesPerPassEnv, "-5"},
		{factRecordsDomainFamilyBackfillBatchesPerPassEnv, "abc"},
		{factRecordsDomainFamilyBackfillPageSizeEnv, "0"},
		{factRecordsDomainFamilyBackfillPageSizeEnv, "-1"},
		{factRecordsDomainFamilyBackfillPageSizeEnv, "xyz"},
	} {
		t.Run(tc.key+"="+tc.val, func(t *testing.T) {
			t.Parallel()
			_, err := loadFactRecordsDomainFamilyBackfillConfig(func(k string) string {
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

func TestFactRecordsDomainFamilyBackfillAdvisoryLockIDUnique(t *testing.T) {
	t.Parallel()

	for name, other := range map[string][2]int{
		"package_manifest":       {packageManifestBackfillAdvisoryLockClass, packageManifestBackfillAdvisoryLockID},
		"security_alert":         {securityAlertKeyBackfillAdvisoryLockClass, securityAlertKeyBackfillAdvisoryLockID},
		"argocd_scope":           {argoCDScopeIndexAdvisoryLockClass, argoCDScopeIndexAdvisoryLockID},
		"relationship_reference": {relationshipReferenceKeyBackfillAdvisoryLockClass, relationshipReferenceKeyBackfillAdvisoryLockID},
		"supports":               {supportsBackfillAdvisoryLockClass, supportsBackfillAdvisoryLockID},
		"stable_key_fill":        {supportsBackfillAdvisoryLockClass, stableKeyFillAdvisoryLockID},
		"key_presence":           {supportsBackfillAdvisoryLockClass, keyPresenceFillAdvisoryLockID},
		"owner_scope_fill":       {supportsBackfillAdvisoryLockClass, ownerScopeFillAdvisoryLockID},
		"partition_shadow":       {factRecordsPartitionShadowBackfillAdvisoryLockClass, factRecordsPartitionShadowBackfillAdvisoryLockID},
	} {
		if factRecordsDomainFamilyBackfillAdvisoryLockClass == other[0] &&
			factRecordsDomainFamilyBackfillAdvisoryLockID == other[1] {
			t.Fatalf("lock (%d,%d) collides with %s lock (%d,%d)",
				factRecordsDomainFamilyBackfillAdvisoryLockClass, factRecordsDomainFamilyBackfillAdvisoryLockID,
				name, other[0], other[1])
		}
	}
}

func TestFactRecordsDomainFamilyBackfillPollInterval(t *testing.T) {
	t.Parallel()

	cfg := factRecordsDomainFamilyBackfillConfig{
		Enabled:          true,
		FastPollInterval: 2 * time.Second,
		IdlePollInterval: 5 * time.Minute,
		BatchesPerPass:   25,
		PageSize:         1000,
	}
	for _, tc := range []struct {
		name   string
		ran    bool
		report postgres.FactRecordsDomainFamilyBackfillReport
		err    error
		want   time.Duration
	}{
		{
			name:   "active mid-sweep backfill",
			ran:    true,
			report: postgres.FactRecordsDomainFamilyBackfillReport{Ready: false, SweepComplete: false},
			want:   2 * time.Second,
		},
		{
			name:   "sweep complete pending clean verify sleeps idle",
			ran:    true,
			report: postgres.FactRecordsDomainFamilyBackfillReport{Ready: false, SweepComplete: true},
			want:   5 * time.Minute,
		},
		{
			name:   "ready idle",
			ran:    true,
			report: postgres.FactRecordsDomainFamilyBackfillReport{Ready: true, SweepComplete: true},
			want:   5 * time.Minute,
		},
		{
			name: "contended replica",
			ran:  false,
			want: 5 * time.Minute,
		},
		{
			name: "failed pass",
			ran:  true,
			err:  errors.New("boom"),
			want: 5 * time.Minute,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := factRecordsDomainFamilyBackfillPollInterval(cfg, tc.ran, tc.report, tc.err); got != tc.want {
				t.Fatalf("poll interval = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestStartFactRecordsDomainFamilyBackfillDisabledAndShutdownDrain(t *testing.T) {
	t.Parallel()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	ranDisabled := false
	waitDisabled := startFactRecordsDomainFamilyBackfill(context.Background(), factRecordsDomainFamilyBackfillConfig{Enabled: false}, func(context.Context) error {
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
	wait := startFactRecordsDomainFamilyBackfill(ctx, factRecordsDomainFamilyBackfillConfig{Enabled: true}, func(runCtx context.Context) error {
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

func TestFactRecordsDomainFamilyBackfillPassTelemetry(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst, err := telemetry.NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	ctx := context.Background()
	recordFactRecordsDomainFamilyBackfillPass(ctx, inst, false, postgres.FactRecordsDomainFamilyBackfillReport{}, nil, time.Second)
	recordFactRecordsDomainFamilyBackfillPass(ctx, inst, true, postgres.FactRecordsDomainFamilyBackfillReport{RowsUpdated: 12}, errors.New("db err"), time.Second)
	recordFactRecordsDomainFamilyBackfillPass(ctx, inst, true, postgres.FactRecordsDomainFamilyBackfillReport{RowsUpdated: 250, Ready: false}, nil, time.Second)
	recordFactRecordsDomainFamilyBackfillPass(ctx, inst, true, postgres.FactRecordsDomainFamilyBackfillReport{Ready: true, MarkedReady: true}, nil, time.Second)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	outcomes := map[string]int64{}
	var readyVal, rowsUpdated int64
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			switch m.Name {
			case "eshu_dp_fact_records_domain_family_backfill_passes_total":
				for _, dp := range m.Data.(metricdata.Sum[int64]).DataPoints {
					for _, attr := range dp.Attributes.ToSlice() {
						if string(attr.Key) == telemetry.MetricDimensionOutcome {
							outcomes[attr.Value.AsString()] += dp.Value
						}
					}
				}
			case "eshu_dp_fact_records_domain_family_backfill_ready":
				if pts := m.Data.(metricdata.Gauge[int64]).DataPoints; len(pts) > 0 {
					readyVal = pts[0].Value
				}
			case "eshu_dp_fact_records_domain_family_backfill_rows_updated_total":
				if pts := m.Data.(metricdata.Sum[int64]).DataPoints; len(pts) > 0 {
					rowsUpdated = pts[0].Value
				}
			}
		}
	}
	for _, outcome := range []string{
		telemetry.FactRecordsDomainFamilyBackfillOutcomeContended,
		telemetry.FactRecordsDomainFamilyBackfillOutcomeFailed,
		telemetry.FactRecordsDomainFamilyBackfillOutcomeIncomplete,
		telemetry.FactRecordsDomainFamilyBackfillOutcomeReady,
	} {
		if outcomes[outcome] != 1 {
			t.Errorf("outcome %s = %d, want 1", outcome, outcomes[outcome])
		}
	}
	if readyVal != 1 || rowsUpdated != 262 {
		t.Fatalf("ready=%d rowsUpdated=%d, want 1 / 262", readyVal, rowsUpdated)
	}
}

func TestMapDomainFamilyCTIDReport(t *testing.T) {
	t.Parallel()

	got := mapDomainFamilyCTIDReport(family.Report{
		RowsUpdated:   1000,
		BatchesRun:    2,
		SweepComplete: true,
		Ready:         true,
		AlreadyReady:  false,
		MarkedReady:   true,
		Cursor:        "ctid:(512,0)",
		SweepNumber:   2,
	})
	want := postgres.FactRecordsDomainFamilyBackfillReport{
		RowsUpdated:   1000,
		BatchesRun:    2,
		SweepComplete: true,
		Ready:         true,
		AlreadyReady:  false,
		MarkedReady:   true,
		CursorFactID:  "ctid:(512,0)",
		SweepNumber:   2,
	}
	if got != want {
		t.Fatalf("mapDomainFamilyCTIDReport = %+v, want %+v", got, want)
	}
}
