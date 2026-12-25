// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package packageregistry

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/component"
	"github.com/eshu-hq/eshu/go/internal/derivedplanner"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

type fakeOwnedPackageReader struct {
	mu      sync.Mutex
	filters []workflow.OwnedPackageDependencyTargetFilter
	page    workflow.OwnedPackageDependencyTargetPage
	err     error
}

func (f *fakeOwnedPackageReader) ListOwnedPackageDependencyTargets(
	_ context.Context,
	filter workflow.OwnedPackageDependencyTargetFilter,
) (workflow.OwnedPackageDependencyTargetPage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.filters = append(f.filters, filter)
	return f.page, f.err
}

func packageRegistryInstance(cfg string) workflow.CollectorInstance {
	ts := time.Date(2026, time.December, 25, 11, 0, 0, 0, time.UTC)
	return workflow.CollectorInstance{
		InstanceID:     "pkgreg-1",
		CollectorKind:  scope.CollectorPackageRegistry,
		Mode:           workflow.CollectorModeContinuous,
		Enabled:        true,
		ClaimsEnabled:  true,
		Configuration:  cfg,
		LastObservedAt: ts,
		CreatedAt:      ts,
		UpdatedAt:      ts,
	}
}

func TestPlannerStaticOnlyAndComponentActivationEmitZeroDerivedItems(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)
	staticCfg := `{"targets":[{"provider":"npm","ecosystem":"npm","registry":"https://registry.npmjs.org","scope_id":"package-registry://npm/npm/lodash","packages":["lodash"],"package_limit":1,"version_limit":200,"visibility":"public","metadata_url":"https://registry.npmjs.org/lodash","document_format":"native"}]}`
	activationCfg := `{"schema_version":"eshu.component.instance.v1","component_id":"dev.eshu.collector.pkg","component_version":"0.1.0","manifest_digest":"sha256:abc","config_handle":"cfg-1","runtime":{"sdk_protocol":"` + component.CollectorSDKProtocolV1Alpha3 + `","adapter":"process"}}`

	for name, cfg := range map[string]string{
		"static targets only (derivation disabled)": staticCfg,
		"component activation":                      activationCfg,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			reader := &fakeOwnedPackageReader{}
			p := &Planner{OwnedPackageTargetReader: reader}
			plans, err := p.Plan(t.Context(), derivedplanner.PlanInput{
				Instance:          packageRegistryInstance(cfg),
				ObservedAt:        now,
				ReconcileInterval: 30 * time.Second,
			})
			if err != nil {
				t.Fatalf("Plan(%s) error = %v", name, err)
			}
			if len(plans) != 0 || len(reader.filters) != 0 {
				t.Fatalf("Plan(%s) = %d plans, %d reads; want 0 and 0", name, len(plans), len(reader.filters))
			}
		})
	}
}

func TestPlannerHybridDerivesOnlyNonStaticOwnedPackagesAndHonorsGradleAlias(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)
	hybridCfg := `{
		"derive_from_owned_packages": {
			"enabled": true,
			"ecosystems": ["npm", "maven"],
			"planning_mode": "single_pass",
			"target_limit": 2,
			"package_limit": 1,
			"version_limit": 50
		},
		"targets": [{
			"provider": "npm",
			"ecosystem": "npm",
			"registry": "https://registry.npmjs.org",
			"scope_id": "package-registry://npm/npm/lodash",
			"packages": ["lodash"],
			"package_limit": 1,
			"version_limit": 200,
			"visibility": "public",
			"metadata_url": "https://registry.npmjs.org/lodash",
			"document_format": "native"
		}]
	}`

	reader := &fakeOwnedPackageReader{
		page: workflow.OwnedPackageDependencyTargetPage{
			Targets: []workflow.OwnedPackageDependencyTarget{
				// Static target duplicate: MUST be excluded so TargetPlanner owns it.
				{Ecosystem: "npm", PackageName: "lodash"},
				// Derived npm target.
				{Ecosystem: "npm", PackageName: "express"},
				// Gradle alias folds to maven.
				{Ecosystem: "gradle", PackageName: "com.google.guava:guava"},
				// Over target_limit=2 -> skipped budget evidence.
				{Ecosystem: "npm", PackageName: "react"},
			},
			Window: workflow.OwnedPackageDependencyTargetWindow{
				Slot:         0,
				SlotCount:    1,
				TotalTargets: 4,
			},
		},
	}

	var logBuf bytes.Buffer
	p := &Planner{
		OwnedPackageTargetReader: reader,
		Logger:                   slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo})),
	}
	plans, err := p.Plan(t.Context(), derivedplanner.PlanInput{
		Instance:          packageRegistryInstance(hybridCfg),
		ObservedAt:        now,
		ReconcileInterval: 30 * time.Second,
	})
	if err != nil {
		t.Fatalf("Plan() error = %v", err)
	}
	if len(plans) != 1 {
		t.Fatalf("plans = %d, want 1", len(plans))
	}
	if !strings.Contains(plans[0].Run.RunID, ":derived:") {
		t.Fatalf("RunID = %q, want :derived: namespace", plans[0].Run.RunID)
	}
	if len(plans[0].Items) != 2 {
		t.Fatalf("items = %d, want 2 (express + maven guava, excluding static lodash and over-limit react)", len(plans[0].Items))
	}
	for _, item := range plans[0].Items {
		if strings.Contains(item.ScopeID, "lodash") {
			t.Fatalf("static target lodash was double-planned: %+v", item)
		}
	}
	if !strings.Contains(plans[0].Run.RequestedScopeSet, "skipped_targets") {
		t.Fatalf("RequestedScopeSet missing budget skip evidence: %s", plans[0].Run.RequestedScopeSet)
	}
	if len(reader.filters) != 1 || !reader.filters[0].ExpandPackageManagerAliases {
		t.Fatalf("filters = %+v, want ExpandPackageManagerAliases=true", reader.filters)
	}
	if err := plans[0].OnAdmitted(t.Context(), derivedplanner.AdmissionOutcome{InsertedWorkItems: 2}); err != nil {
		t.Fatalf("OnAdmitted() error = %v", err)
	}
	if !strings.Contains(logBuf.String(), "enqueued_work_items=2") {
		t.Fatalf("expected admission log, got %q", logBuf.String())
	}
}

func TestPlannerErrorsFailClosed(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)
	validDerived := `{"derive_from_owned_packages":{"enabled":true,"ecosystems":["npm"]}}`

	if _, err := (&Planner{}).Plan(t.Context(), derivedplanner.PlanInput{
		Instance:   packageRegistryInstance(validDerived),
		ObservedAt: now,
	}); err == nil {
		t.Fatal("expected error when OwnedPackageTargetReader is nil")
	}

	boom := errors.New("postgres down")
	_, err := (&Planner{OwnedPackageTargetReader: &fakeOwnedPackageReader{err: boom}}).Plan(t.Context(), derivedplanner.PlanInput{
		Instance:   packageRegistryInstance(validDerived),
		ObservedAt: now,
	})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want wrapped %v", err, boom)
	}
}
