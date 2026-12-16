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

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/partitionbackfill"
)

func TestLoadFactRecordsPartitionShadowBackfillConfig(t *testing.T) {
	t.Parallel()

	defaults, err := loadFactRecordsPartitionShadowBackfillConfig(func(string) string { return "" })
	if err != nil {
		t.Fatalf("defaults: %v", err)
	}
	if defaults.Enabled || defaults.FastPollInterval != 2*time.Second || defaults.IdlePollInterval != 5*time.Minute ||
		defaults.MaxBatches != 25 || defaults.BatchSize != 1000 || defaults.DeltaBatchSize != 1000 {
		t.Fatalf("defaults = %+v, want Enabled=false FastPoll=2s IdlePoll=5m MaxBatches=25 Batch=1000 DeltaBatch=1000", defaults)
	}

	overrides := map[string]string{
		factRecordsPartitionShadowBackfillEnabledEnv:        "true",
		factRecordsPartitionShadowBackfillFastPollEnv:       "500ms",
		factRecordsPartitionShadowBackfillIdlePollEnv:       "2m",
		factRecordsPartitionShadowBackfillMaxBatchesEnv:     "10",
		factRecordsPartitionShadowBackfillBatchSizeEnv:      "250",
		factRecordsPartitionShadowBackfillDeltaBatchSizeEnv: "50",
	}
	cfg, err := loadFactRecordsPartitionShadowBackfillConfig(func(k string) string { return overrides[k] })
	if err != nil {
		t.Fatalf("overrides: %v", err)
	}
	if !cfg.Enabled || cfg.FastPollInterval != 500*time.Millisecond || cfg.IdlePollInterval != 2*time.Minute ||
		cfg.MaxBatches != 10 || cfg.BatchSize != 250 || cfg.DeltaBatchSize != 50 {
		t.Fatalf("overrides = %+v", cfg)
	}

	for _, tc := range []struct {
		key, val string
	}{
		{factRecordsPartitionShadowBackfillEnabledEnv, "maybe"},
		{factRecordsPartitionShadowBackfillFastPollEnv, "50ms"},
		{factRecordsPartitionShadowBackfillFastPollEnv, "bad"},
		{factRecordsPartitionShadowBackfillIdlePollEnv, "500ms"},
		{factRecordsPartitionShadowBackfillIdlePollEnv, "bad"},
		{factRecordsPartitionShadowBackfillMaxBatchesEnv, "0"},
		{factRecordsPartitionShadowBackfillMaxBatchesEnv, "-5"},
		{factRecordsPartitionShadowBackfillMaxBatchesEnv, "abc"},
		{factRecordsPartitionShadowBackfillBatchSizeEnv, "0"},
		{factRecordsPartitionShadowBackfillBatchSizeEnv, "-1"},
		{factRecordsPartitionShadowBackfillBatchSizeEnv, "xyz"},
		{factRecordsPartitionShadowBackfillDeltaBatchSizeEnv, "0"},
		{factRecordsPartitionShadowBackfillDeltaBatchSizeEnv, "-3"},
		{factRecordsPartitionShadowBackfillDeltaBatchSizeEnv, "xyz"},
	} {
		t.Run(tc.key+"="+tc.val, func(t *testing.T) {
			t.Parallel()
			_, err := loadFactRecordsPartitionShadowBackfillConfig(func(k string) string {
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

func TestFactRecordsPartitionShadowBackfillAdvisoryLockIDUnique(t *testing.T) {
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
		"domain_family":          {factRecordsDomainFamilyBackfillAdvisoryLockClass, factRecordsDomainFamilyBackfillAdvisoryLockID},
	} {
		if factRecordsPartitionShadowBackfillAdvisoryLockClass == other[0] &&
			factRecordsPartitionShadowBackfillAdvisoryLockID == other[1] {
			t.Fatalf("lock (%d,%d) collides with %s lock (%d,%d)",
				factRecordsPartitionShadowBackfillAdvisoryLockClass, factRecordsPartitionShadowBackfillAdvisoryLockID,
				name, other[0], other[1])
		}
	}
	if factRecordsPartitionShadowBackfillAdvisoryLockClass != 5318 || factRecordsPartitionShadowBackfillAdvisoryLockID != 11945 {
		t.Fatalf("lock = (%d,%d), want (5318,11945) pinned by the live proof",
			factRecordsPartitionShadowBackfillAdvisoryLockClass, factRecordsPartitionShadowBackfillAdvisoryLockID)
	}
}

func TestFactRecordsPartitionShadowBackfillPollInterval(t *testing.T) {
	t.Parallel()

	cfg := factRecordsPartitionShadowBackfillConfig{
		Enabled:          true,
		FastPollInterval: 2 * time.Second,
		IdlePollInterval: 5 * time.Minute,
		MaxBatches:       25,
		BatchSize:        1000,
		DeltaBatchSize:   1000,
	}
	for _, tc := range []struct {
		name   string
		ran    bool
		report partitionbackfill.Report
		err    error
		want   time.Duration
	}{
		{
			name:   "active unfinished backfill",
			ran:    true,
			report: partitionbackfill.Report{Ready: false, Phase: "copy"},
			want:   2 * time.Second,
		},
		{
			name:   "ready idle",
			ran:    true,
			report: partitionbackfill.Report{Ready: true},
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
			if got := factRecordsPartitionShadowBackfillPollInterval(cfg, tc.ran, tc.report, tc.err); got != tc.want {
				t.Fatalf("poll interval = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestStartFactRecordsPartitionShadowBackfillDisabledAndShutdownDrain(t *testing.T) {
	t.Parallel()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	ranDisabled := false
	waitDisabled := startFactRecordsPartitionShadowBackfill(context.Background(), factRecordsPartitionShadowBackfillConfig{Enabled: false}, func(context.Context) error {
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
	wait := startFactRecordsPartitionShadowBackfill(ctx, factRecordsPartitionShadowBackfillConfig{Enabled: true}, func(runCtx context.Context) error {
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
		t.Fatal("wait did not return after runner drained")
	}
}
