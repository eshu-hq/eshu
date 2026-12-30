// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package maintenance

import (
	"context"
	"database/sql"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/backstop"
)

func TestLoadRelationshipBackstopConfig(t *testing.T) {
	t.Parallel()

	enabled, cfg, err := LoadRelationshipBackstopConfig(func(string) string { return "" })
	if err != nil {
		t.Fatalf("default config err = %v", err)
	}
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
	enabled, cfg, err = LoadRelationshipBackstopConfig(func(k string) string { return override[k] })
	if err != nil {
		t.Fatalf("overridden config err = %v", err)
	}
	if !enabled || cfg.ShardCount != 8 || cfg.WindowLimit != 32 || cfg.PollInterval != 15*time.Second || cfg.Workers != 4 || cfg.LeaseTTL != 90*time.Second {
		t.Fatalf("overridden config = (enabled=%t, %+v)", enabled, cfg)
	}

	disabled, _, err := LoadRelationshipBackstopConfig(func(k string) string {
		if k == relationshipBackstopEnabledEnv {
			return "false"
		}
		return ""
	})
	if err != nil {
		t.Fatalf("disabled config err = %v", err)
	}
	if disabled {
		t.Fatal("disabled config returned enabled = true")
	}

	for _, tc := range []struct {
		key string
		val string
	}{
		{relationshipBackstopEnabledEnv, "not-a-bool"},
		{relationshipBackstopEnabledEnv, "yes"},
		{relationshipBackstopShardCountEnv, "0"},
		{relationshipBackstopShardCountEnv, "-1"},
		{relationshipBackstopShardCountEnv, "bad"},
		{relationshipBackstopWindowLimitEnv, "0"},
		{relationshipBackstopWindowLimitEnv, "-2"},
		{relationshipBackstopWindowLimitEnv, "bad"},
		{relationshipBackstopPollIntervalEnv, "0s"},
		{relationshipBackstopPollIntervalEnv, "-1s"},
		{relationshipBackstopPollIntervalEnv, "bad"},
		{relationshipBackstopWorkersEnv, "0"},
		{relationshipBackstopWorkersEnv, "-3"},
		{relationshipBackstopWorkersEnv, "bad"},
		{relationshipBackstopLeaseTTLEnv, "0s"},
		{relationshipBackstopLeaseTTLEnv, "-1s"},
		{relationshipBackstopLeaseTTLEnv, "bad"},
	} {
		t.Run(tc.key+"="+tc.val, func(t *testing.T) {
			t.Parallel()
			_, _, err := LoadRelationshipBackstopConfig(func(k string) string {
				if k == tc.key {
					return tc.val
				}
				return ""
			})
			if err == nil || !strings.Contains(err.Error(), tc.key) {
				t.Fatalf("LoadRelationshipBackstopConfig(%s=%q) err = %v, want error naming %s", tc.key, tc.val, err, tc.key)
			}
		})
	}
	t.Run("nil_getenv_uses_defaults", func(t *testing.T) {
		t.Parallel()
		enabled, cfg, err := LoadRelationshipBackstopConfig(nil)
		if err != nil {
			t.Fatalf("LoadRelationshipBackstopConfig(nil) err = %v", err)
		}
		if !enabled || cfg.Owner == "" {
			t.Fatalf("LoadRelationshipBackstopConfig(nil) = (enabled=%v, owner=%q), want enabled=true non-empty owner", enabled, cfg.Owner)
		}
	})
}

func TestStartRelationshipMaintenanceBackstopLifecycle(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	wait := StartRelationshipMaintenanceBackstop(ctx, true, backstop.Config{Owner: "test"}, (*sql.DB)(nil), nil, logger, nil)
	wait()

	disabledWait := StartRelationshipMaintenanceBackstop(context.Background(), false, backstop.Config{}, &sql.DB{}, nil, logger, nil)
	disabledWait()
}
