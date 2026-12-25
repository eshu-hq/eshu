// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"slices"
	"testing"

	"go.opentelemetry.io/otel/metric/noop"
	tracenoop "go.opentelemetry.io/otel/trace/noop"

	derivedpkgreg "github.com/eshu-hq/eshu/go/internal/derivedplanner/packageregistry"
	derivedsecalert "github.com/eshu-hq/eshu/go/internal/derivedplanner/securityalert"
	derivedtfstate "github.com/eshu-hq/eshu/go/internal/derivedplanner/tfstate"
	derivedvuln "github.com/eshu-hq/eshu/go/internal/derivedplanner/vulnerability"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

func TestParsePlannerFlags(t *testing.T) {
	t.Parallel()

	enabled, err := parsePlannerFlags(nil)
	if err != nil || enabled {
		t.Fatalf("parsePlannerFlags(nil) = (%v, %v), want (false, nil)", enabled, err)
	}
	enabled, err = parsePlannerFlags([]string{"--enable-security-alert-org"})
	if err != nil || !enabled {
		t.Fatalf("parsePlannerFlags(--enable-security-alert-org) = (%v, %v), want (true, nil)", enabled, err)
	}
	if _, err := parsePlannerFlags([]string{"--unknown-flag"}); err == nil {
		t.Fatal("parsePlannerFlags(--unknown-flag) succeeded, want error")
	}
}

func TestBuildPlannerRegistryPhase3FamiliesAndDefaultOffSecurityAlert(t *testing.T) {
	t.Parallel()

	meter := noop.NewMeterProvider().Meter("test")
	instruments, err := telemetry.NewInstruments(meter)
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	vulnMetrics, err := derivedvuln.NewMetrics(meter)
	if err != nil {
		t.Fatalf("NewMetrics() error = %v", err)
	}
	tracer := tracenoop.NewTracerProvider().Tracer("test")

	// Default: security_alert org planning is OFF; scanner_image is deferred (unwired).
	regDefault, err := buildPlannerRegistry(nil, plannerConfig{}, tracer, instruments, vulnMetrics, nil)
	if err != nil {
		t.Fatalf("buildPlannerRegistry(default) error = %v", err)
	}
	wantDefault := []scope.CollectorKind{
		scope.CollectorPackageRegistry,
		scope.CollectorScannerWorker,
		scope.CollectorTerraformState,
		scope.CollectorVulnerabilityIntelligence,
	}
	if !slices.Equal(regDefault.Kinds(), wantDefault) {
		t.Fatalf("default Kinds() = %v, want %v", regDefault.Kinds(), wantDefault)
	}

	// Opt-in flag enables security_alert org planning.
	regOptIn, err := buildPlannerRegistry(nil, plannerConfig{EnableSecurityAlertOrg: true}, tracer, instruments, vulnMetrics, nil)
	if err != nil {
		t.Fatalf("buildPlannerRegistry(opt-in) error = %v", err)
	}
	wantOptIn := []scope.CollectorKind{
		scope.CollectorPackageRegistry,
		scope.CollectorScannerWorker,
		scope.CollectorSecurityAlert,
		scope.CollectorTerraformState,
		scope.CollectorVulnerabilityIntelligence,
	}
	if !slices.Equal(regOptIn.Kinds(), wantOptIn) {
		t.Fatalf("opt-in Kinds() = %v, want %v", regOptIn.Kinds(), wantOptIn)
	}

	// Adapter builders wire non-nil core-only dependencies and tolerate nil planner.
	pkgReg := &derivedpkgreg.Planner{}
	buildPackageRegistryAdapters(nil, pkgReg)
	buildPackageRegistryAdapters(nil, nil)
	if pkgReg.OwnedPackageTargetReader == nil {
		t.Fatal("expected non-nil OwnedPackageTargetReader")
	}

	tfp := &derivedtfstate.Planner{}
	buildTerraformStateAdapters(nil, tfp, instruments, nil)
	buildTerraformStateAdapters(nil, nil, instruments, nil)
	if tfp.GitReadiness == nil || tfp.BackendFacts == nil {
		t.Fatal("expected non-nil tfstate GitReadiness and BackendFacts")
	}

	sap := &derivedsecalert.Planner{}
	buildSecurityAlertAdapters(nil, sap, tracer, instruments, nil)
	buildSecurityAlertAdapters(nil, nil, tracer, instruments, nil)
	if sap.WorkPlanner.ShardScopes == nil {
		t.Fatal("expected non-nil securityalert ShardScopes")
	}
}
