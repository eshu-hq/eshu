// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/metric/noop"

	derivedvuln "github.com/eshu-hq/eshu/go/internal/derivedplanner/vulnerability"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

func TestLoadPlannerConfig(t *testing.T) {
	t.Parallel()

	envMap := func(values map[string]string) func(string) string {
		return func(key string) string { return values[key] }
	}

	t.Run("valid minimal config uses default 30s interval", func(t *testing.T) {
		t.Parallel()
		cfg, err := loadPlannerConfig(envMap(map[string]string{
			"ESHU_WORKFLOW_CLAIM_PLANE_URL": "http://127.0.0.1:8090/",
		}))
		if err != nil {
			t.Fatalf("loadPlannerConfig() error = %v", err)
		}
		if cfg.ClaimPlaneURL != "http://127.0.0.1:8090" {
			t.Fatalf("ClaimPlaneURL = %q, want http://127.0.0.1:8090", cfg.ClaimPlaneURL)
		}
		if cfg.ReconcileInterval != 30*time.Second {
			t.Fatalf("ReconcileInterval = %s, want 30s", cfg.ReconcileInterval)
		}
	})

	t.Run("custom reconcile interval parsed", func(t *testing.T) {
		t.Parallel()
		cfg, err := loadPlannerConfig(envMap(map[string]string{
			"ESHU_WORKFLOW_CLAIM_PLANE_URL":                "https://workflow.internal:8443",
			"ESHU_WORKFLOW_COORDINATOR_RECONCILE_INTERVAL": "45s",
		}))
		if err != nil {
			t.Fatalf("loadPlannerConfig() error = %v", err)
		}
		if cfg.ReconcileInterval != 45*time.Second {
			t.Fatalf("ReconcileInterval = %s, want 45s", cfg.ReconcileInterval)
		}
	})

	for _, tc := range []struct {
		name   string
		env    map[string]string
		secret string
	}{
		{name: "missing URL", env: map[string]string{}},
		{name: "credentials rejected without echoing secret", env: map[string]string{"ESHU_WORKFLOW_CLAIM_PLANE_URL": "http://user:supersecret@localhost:8090"}, secret: "supersecret"},
		{name: "path rejected", env: map[string]string{"ESHU_WORKFLOW_CLAIM_PLANE_URL": "http://localhost:8090/v1"}},
		{name: "query rejected", env: map[string]string{"ESHU_WORKFLOW_CLAIM_PLANE_URL": "http://localhost:8090?a=1"}},
		{name: "fragment rejected", env: map[string]string{"ESHU_WORKFLOW_CLAIM_PLANE_URL": "http://localhost:8090#frag"}},
		{name: "non-http scheme rejected", env: map[string]string{"ESHU_WORKFLOW_CLAIM_PLANE_URL": "ftp://localhost:8090"}},
		{name: "non-positive interval rejected", env: map[string]string{"ESHU_WORKFLOW_CLAIM_PLANE_URL": "http://localhost:8090", "ESHU_WORKFLOW_COORDINATOR_RECONCILE_INTERVAL": "0s"}},
		{name: "bad duration rejected", env: map[string]string{"ESHU_WORKFLOW_CLAIM_PLANE_URL": "http://localhost:8090", "ESHU_WORKFLOW_COORDINATOR_RECONCILE_INTERVAL": "not-a-duration"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := loadPlannerConfig(envMap(tc.env))
			if err == nil {
				t.Fatalf("loadPlannerConfig(%s) succeeded, want error", tc.name)
			}
			if tc.secret != "" && strings.Contains(err.Error(), tc.secret) {
				t.Fatalf("error echoed secret %q: %v", tc.secret, err)
			}
		})
	}
}

func TestBuildVulnerabilityAdaptersAndObserver(t *testing.T) {
	t.Parallel()

	p := &derivedvuln.Planner{}
	buildVulnerabilityAdapters(nil, p)
	if p.OwnedPackageTargetReader == nil ||
		p.SlotProgressAdvancer == nil ||
		p.OSPackageAdvisoryTargetReader == nil ||
		p.SBOMComponentAdvisoryTargetReader == nil ||
		p.FindingCVEIDReader == nil ||
		p.NVDWindowCursorReader == nil ||
		p.GHSAWindowCursorReader == nil ||
		p.TargetRefreshProgressStore == nil ||
		p.OSVDeltaChangedNameReader == nil ||
		p.OSVDeltaStoredNameReader == nil ||
		p.OSVDeltaOwnedNameResolver == nil ||
		p.OSVDeltaReplanStore == nil ||
		p.NVDBaselineCheckpointReader == nil ||
		p.NVDBaselinePlanStore == nil ||
		p.NVDBaselineControlReader == nil ||
		p.NVDBaselineTripLatchStore == nil ||
		p.NVDBaselineTripSampler == nil ||
		p.NVDBaselineDrainStore == nil ||
		p.NVDBaselineTickMemory == nil {
		t.Fatal("buildVulnerabilityAdapters left one or more required ports nil")
	}

	if obs := claimPlaneRequestObserver(nil); obs != nil {
		t.Fatal("claimPlaneRequestObserver(nil) != nil")
	}
	inst, err := telemetry.NewInstruments(noop.NewMeterProvider().Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	obs := claimPlaneRequestObserver(inst)
	if obs == nil {
		t.Fatal("claimPlaneRequestObserver(valid) == nil")
	}
	obs(context.Background(), "ListRuns", workflow.ClaimPlaneOutcomeOK, 5*time.Millisecond)
}
