// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"database/sql"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/backstop"
)

func TestLoadRelationshipBackstopConfig(t *testing.T) {
	t.Parallel()

	enabled, cfg := loadRelationshipBackstopConfig(func(string) string { return "" })
	if !enabled {
		t.Fatal("default enabled = false, want true")
	}
	if cfg.ShardCount != backstop.DefaultShardCount ||
		cfg.WindowLimit != backstop.DefaultWindowLimit ||
		cfg.PollInterval != backstop.DefaultPollInterval ||
		cfg.Workers != backstop.DefaultWorkers ||
		cfg.LeaseTTL != backstop.DefaultLeaseTTL ||
		cfg.Owner == "" {
		t.Fatalf("default config = %+v", cfg)
	}

	override := map[string]string{
		relationshipBackstopEnabledEnv:      "true",
		relationshipBackstopShardCountEnv:   "8",
		relationshipBackstopWindowLimitEnv:  "32",
		relationshipBackstopPollIntervalEnv: "15s",
		relationshipBackstopWorkersEnv:      "4",
		relationshipBackstopLeaseTTLEnv:     "90s",
	}
	enabled, cfg = loadRelationshipBackstopConfig(func(k string) string { return override[k] })
	if !enabled || cfg.ShardCount != 8 || cfg.WindowLimit != 32 || cfg.PollInterval != 15*time.Second || cfg.Workers != 4 || cfg.LeaseTTL != 90*time.Second {
		t.Fatalf("overridden config = (enabled=%t, %+v)", enabled, cfg)
	}

	disabled, _ := loadRelationshipBackstopConfig(func(k string) string {
		if k == relationshipBackstopEnabledEnv {
			return "false"
		}
		return ""
	})
	if disabled {
		t.Fatal("disabled config returned enabled = true")
	}
}

func TestStartRelationshipMaintenanceBackstopLifecycle(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	wait := startRelationshipMaintenanceBackstop(ctx, func(string) string { return "" }, (*sql.DB)(nil), nil, logger)
	wait()

	disabledWait := startRelationshipMaintenanceBackstop(context.Background(), func(k string) string {
		if k == relationshipBackstopEnabledEnv {
			return "false"
		}
		return ""
	}, &sql.DB{}, nil, logger)
	disabledWait()
}
