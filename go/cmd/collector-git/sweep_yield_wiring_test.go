// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"log/slog"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/collector/githost"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

// TestBuildCollectorServiceWiresSweepYield fails when collector-git's
// native sweep cannot yield to a queued webhook trigger (#8123): the
// native selector behind the priority selector probes the same
// trigger store the webhook selector claims from.
func TestBuildCollectorServiceWiresSweepYield(t *testing.T) {
	t.Parallel()

	logger := slog.New(slog.DiscardHandler)
	env := map[string]string{
		"ESHU_WEBHOOK_TRIGGER_HANDOFF_ENABLED":         "true",
		"ESHU_WEBHOOK_TRIGGER_SWEEP_MAX_YIELDS":        "3",
		"ESHU_WEBHOOK_TRIGGER_SWEEP_YIELD_CHECK_REPOS": "9",
	}
	service, err := buildCollectorService(postgres.SQLDB{}, func(key string) string { return env[key] }, nil, nil, logger)
	if err != nil {
		t.Fatalf("buildCollectorService() error = %v", err)
	}
	priority := service.Source.(*githost.GitSource).Selector.(githost.PriorityRepositorySelector)
	webhookSelector := priority.Selectors[0].(githost.WebhookTriggerRepositorySelector)
	nativeSelector := priority.Selectors[1].(*githost.NativeRepositorySelector)
	if nativeSelector.SweepYieldProbe == nil {
		t.Fatal("native selector SweepYieldProbe = nil, want the trigger store")
	}
	if probe, ok := nativeSelector.SweepYieldProbe.(githost.WebhookTriggerStore); !ok || probe != webhookSelector.Store {
		t.Fatalf("SweepYieldProbe = %T, want the webhook selector's store", nativeSelector.SweepYieldProbe)
	}
	if nativeSelector.SweepYieldMaxPerSweep != 3 || nativeSelector.SweepYieldCheckEvery != 9 {
		t.Fatalf("sweep yield bounds = (max %d, check %d), want (3, 9)",
			nativeSelector.SweepYieldMaxPerSweep, nativeSelector.SweepYieldCheckEvery)
	}
}
