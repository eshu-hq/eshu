// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package derivedplanner

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// PlanInput carries the per-instance planning context into a FamilyPlanner.
type PlanInput struct {
	Instance          workflow.CollectorInstance
	ObservedAt        time.Time
	ReconcileInterval time.Duration
	OpenRuns          OpenRunIndex
}

// AdmissionOutcome reports what the engine admitted to the workflow.v1 claim
// plane for one PlannedRun. Post-admission callbacks inspect AdmittedScopes
// and InsertedWorkItems so cursors, watermarks, refresh progress, and baseline
// plan rows only commit work that actually survived admission.
type AdmissionOutcome struct {
	RunID              string
	RequestedItems     int
	AdmittedItems      []workflow.WorkItem
	AdmittedScopes     map[string]struct{}
	InsertedWorkItems  int
	SkippedByOpenGuard bool
}

// PlannedRun is one workflow run and its work items returned by a
// FamilyPlanner, paired with optional post-admission and no-work callbacks.
type PlannedRun struct {
	Run   workflow.Run
	Items []workflow.WorkItem
	// OnAdmitted runs strictly after the open-run guard and claim-plane
	// CreateRun + EnqueueWorkItemsAdmission succeed (or with
	// SkippedByOpenGuard=true and empty AdmittedScopes when the open-run guard
	// dropped every item). It is NEVER called when ClaimPlane returns an error.
	OnAdmitted func(ctx context.Context, outcome AdmissionOutcome) error
	// OnNoWork runs when the planner emitted zero items for this tick (for
	// example advancing an empty owned-package virtual slot or stamping a quiet
	// OSV delta poll).
	OnNoWork func(ctx context.Context) error
}

// FamilyPlanner plans derived-target workflow runs for one collector kind.
// Future derived families (Go reachability, package_registry, security_alert,
// terraform_state, component_extension) implement this interface and register
// in Registry without changing Service.
type FamilyPlanner interface {
	CollectorKind() scope.CollectorKind
	Plan(ctx context.Context, input PlanInput) ([]PlannedRun, error)
}

// Registry maps each registered scope.CollectorKind to its FamilyPlanner.
type Registry struct {
	planners map[scope.CollectorKind]FamilyPlanner
	order    []scope.CollectorKind
}

// NewRegistry validates and indexes a set of FamilyPlanners by CollectorKind.
// Nil planners, blank kinds, and duplicate collector kinds fail loudly.
func NewRegistry(planners ...FamilyPlanner) (*Registry, error) {
	reg := &Registry{
		planners: make(map[scope.CollectorKind]FamilyPlanner, len(planners)),
		order:    make([]scope.CollectorKind, 0, len(planners)),
	}
	for _, planner := range planners {
		if planner == nil {
			return nil, fmt.Errorf("derived planner registry: nil family planner")
		}
		kind := scope.CollectorKind(strings.TrimSpace(string(planner.CollectorKind())))
		if kind == "" {
			return nil, fmt.Errorf("derived planner registry: family planner returned empty collector kind")
		}
		if _, exists := reg.planners[kind]; exists {
			return nil, fmt.Errorf("derived planner registry: duplicate collector kind %q", kind)
		}
		reg.planners[kind] = planner
		reg.order = append(reg.order, kind)
	}
	slices.Sort(reg.order)
	return reg, nil
}

// Lookup returns the registered FamilyPlanner for kind, if any.
func (r *Registry) Lookup(kind scope.CollectorKind) (FamilyPlanner, bool) {
	if r == nil {
		return nil, false
	}
	planner, ok := r.planners[kind]
	return planner, ok
}

// Kinds returns the registered collector kinds in deterministic sorted order.
func (r *Registry) Kinds() []scope.CollectorKind {
	if r == nil {
		return nil
	}
	return slices.Clone(r.order)
}
