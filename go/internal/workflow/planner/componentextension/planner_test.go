// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package componentextension

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/collector/scannercomponent"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow"
	"github.com/eshu-hq/eshu/go/internal/workflow/component"
	derivedplanner "github.com/eshu-hq/eshu/go/internal/workflow/planner"
)

func activationInstance(kind scope.CollectorKind, instanceID, componentID, host string) workflow.CollectorInstance {
	ts := time.Date(2026, time.December, 25, 11, 0, 0, 0, time.UTC)
	hostPart := ""
	if host != "" {
		hostPart = `,"host":` + host
	}
	cfg := `{"schema_version":"eshu.component.instance.v1","component_id":"` + componentID +
		`","component_version":"0.1.0","manifest_digest":"sha256:abc","config_handle":"cfg-1"` +
		hostPart + `,"runtime":{"sdk_protocol":"` + component.CollectorSDKProtocolV1Alpha3 + `","adapter":"process"}}`
	return workflow.CollectorInstance{
		InstanceID:     instanceID,
		CollectorKind:  kind,
		Mode:           workflow.CollectorModeContinuous,
		Enabled:        true,
		ClaimsEnabled:  true,
		Configuration:  cfg,
		LastObservedAt: ts,
		CreatedAt:      ts,
		UpdatedAt:      ts,
	}
}

func TestPlannerPlansGenericActivationsAndSkipsNonActivationsAndGoReachability(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)
	var logBuf bytes.Buffer
	p := &Planner{Logger: slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))}

	// Non-activation static config -> nil, nil.
	staticInst := workflow.CollectorInstance{
		InstanceID:    "jira-1",
		CollectorKind: scope.CollectorJira,
		Mode:          workflow.CollectorModeScheduled,
		Enabled:       true,
		ClaimsEnabled: true,
		Configuration: `{"targets":[{"scope_id":"jira:acme"}]}`,
	}
	if plans, err := p.Plan(t.Context(), derivedplanner.PlanInput{
		Instance:          staticInst,
		ObservedAt:        now,
		ReconcileInterval: 30 * time.Second,
	}); err != nil || len(plans) != 0 {
		t.Fatalf("static Plan() = (%d, %v), want (0, nil)", len(plans), err)
	}

	// Go reachability activation -> skipped (owned exclusively by derivedplanner/reachability).
	goReachInst := activationInstance(scope.CollectorScannerWorker, "go-reach-1", scannercomponent.IDGoReachability,
		`{"source_system":"scanner_worker","scope":{"kind":"scanner_worker","id":"scanner_worker:go-reach-1"}}`)
	if plans, err := p.Plan(t.Context(), derivedplanner.PlanInput{
		Instance:          goReachInst,
		ObservedAt:        now,
		ReconcileInterval: 30 * time.Second,
	}); err != nil || len(plans) != 0 {
		t.Fatalf("go-reachability Plan() = (%d, %v), want (0, nil)", len(plans), err)
	}

	// Terraform-state component activation -> emits 1 host-scoped work item.
	tfExtInst := activationInstance(scope.CollectorTerraformState, "tier2-tfstate-1", "dev.eshu.collector.terraform-state",
		`{"source_system":"terraform_state","scope":{"kind":"state_snapshot","id":"state_snapshot:s3:tier2-1"}}`)
	plans, err := p.Plan(t.Context(), derivedplanner.PlanInput{
		Instance:          tfExtInst,
		ObservedAt:        now,
		ReconcileInterval: 30 * time.Second,
	})
	if err != nil || len(plans) != 1 || len(plans[0].Items) != 1 {
		t.Fatalf("tfstate activation Plan() = (%+v, %v), want 1 plan with 1 item", plans, err)
	}
	if plans[0].Items[0].ScopeID != "state_snapshot:s3:tier2-1" {
		t.Fatalf("ScopeID = %q, want state_snapshot:s3:tier2-1", plans[0].Items[0].ScopeID)
	}
	if err := plans[0].OnAdmitted(t.Context(), derivedplanner.AdmissionOutcome{InsertedWorkItems: 1}); err != nil {
		t.Fatalf("OnAdmitted() error = %v", err)
	}
	if !strings.Contains(logBuf.String(), "enqueued_work_items=1") {
		t.Fatalf("expected admission log, got %q", logBuf.String())
	}

	// Malformed activation fails closed.
	badInst := tfExtInst
	badInst.Configuration = `{"schema_version":"eshu.component.instance.v1","component_id":""}`
	if _, err := p.Plan(t.Context(), derivedplanner.PlanInput{
		Instance:          badInst,
		ObservedAt:        now,
		ReconcileInterval: 30 * time.Second,
	}); err == nil {
		t.Fatal("expected error for malformed component activation")
	}
}

// A caller that leaves the reconcile interval unset gets the shared
// schedule default instead of a zero-width planning window: a generic
// activation still plans exactly one host-scoped work item.
func TestPlannerDefaultsReconcileIntervalWhenUnset(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)
	inst := activationInstance(scope.CollectorTerraformState, "tier2-tfstate-default-interval", "dev.eshu.collector.terraform-state",
		`{"source_system":"terraform_state","scope":{"kind":"state_snapshot","id":"state_snapshot:s3:tier2-default"}}`)
	plans, err := (&Planner{}).Plan(t.Context(), derivedplanner.PlanInput{
		Instance:   inst,
		ObservedAt: now,
	})
	if err != nil || len(plans) != 1 || len(plans[0].Items) != 1 {
		t.Fatalf("Plan(reconcile unset) = (%+v, %v), want 1 plan with 1 item", plans, err)
	}
	if plans[0].Items[0].ScopeID != "state_snapshot:s3:tier2-default" {
		t.Fatalf("ScopeID = %q, want state_snapshot:s3:tier2-default", plans[0].Items[0].ScopeID)
	}
}
