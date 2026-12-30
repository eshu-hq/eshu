// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package maintenance

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/backstop"
)

func TestLoadRelationshipBackstopConfig(t *testing.T) {
	t.Parallel()

	enabled, cfg, err := LoadRelationshipBackstopConfig(nil)
	if err != nil {
		t.Fatalf("LoadRelationshipBackstopConfig(nil) error = %v", err)
	}
	if !enabled || cfg.ShardCount != backstop.DefaultShardCount || cfg.WindowLimit != backstop.DefaultWindowLimit || cfg.Workers != backstop.DefaultWorkers || cfg.PollInterval != backstop.DefaultPollInterval || cfg.LeaseTTL != backstop.DefaultLeaseTTL {
		t.Fatalf("unexpected defaults: enabled=%v cfg=%+v", enabled, cfg)
	}

	disabled, _, err := LoadRelationshipBackstopConfig(func(key string) string {
		if key == relationshipBackstopEnabledEnv {
			return "false"
		}
		return ""
	})
	if err != nil || disabled {
		t.Fatalf("disabled config = (%v, %v), want (false, nil)", disabled, err)
	}

	custom := map[string]string{
		relationshipBackstopEnabledEnv:      "true",
		relationshipBackstopShardCountEnv:   "4",
		relationshipBackstopWindowLimitEnv:  "250",
		relationshipBackstopWorkersEnv:      "3",
		relationshipBackstopPollIntervalEnv: "5s",
		relationshipBackstopLeaseTTLEnv:     "45s",
	}
	enabled, cfg, err = LoadRelationshipBackstopConfig(func(key string) string { return custom[key] })
	if err != nil || !enabled {
		t.Fatalf("custom config failed: enabled=%v err=%v", enabled, err)
	}
	if cfg.ShardCount != 4 || cfg.WindowLimit != 250 || cfg.Workers != 3 || cfg.PollInterval != 5*time.Second || cfg.LeaseTTL != 45*time.Second {
		t.Fatalf("unexpected custom config: %+v", cfg)
	}

	for _, env := range []map[string]string{
		{relationshipBackstopEnabledEnv: "not-a-bool"},
		{relationshipBackstopShardCountEnv: "0"},
		{relationshipBackstopWorkersEnv: "abc"},
		{relationshipBackstopPollIntervalEnv: "-1s"},
		{relationshipBackstopLeaseTTLEnv: "not-a-duration"},
	} {
		if _, _, err := LoadRelationshipBackstopConfig(func(key string) string { return env[key] }); err == nil {
			t.Fatalf("expected error for invalid env %v, got nil", env)
		} else if !strings.Contains(err.Error(), "ESHU_RELATIONSHIP_BACKSTOP_") {
			t.Fatalf("error %q does not identify env variable", err)
		}
	}
}

func TestStartRelationshipMaintenanceBackstopNoOpsWhenDisabledOrNilDB(t *testing.T) {
	t.Parallel()

	wait := StartRelationshipMaintenanceBackstop(context.Background(), false, backstop.Config{}, nil, nil, nil, nil)
	wait()
	wait = StartRelationshipMaintenanceBackstop(context.Background(), true, backstop.Config{}, nil, nil, nil, nil)
	wait()
}
