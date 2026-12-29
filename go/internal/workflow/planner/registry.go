// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package derivedplanner

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// TickReconciler runs once per Service.ReconcileOnce tick after
// ListCollectorInstances succeeds, even when every instance of a family is
// disabled or opted out.
type TickReconciler interface {
	ReconcileTick(ctx context.Context, allInstances []workflow.CollectorInstance, observedAt time.Time) error
}

// PlanInput carries the per-instance planning context into a FamilyPlanner.
type PlanInput struct {
	Instance          workflow.CollectorInstance
	SiblingInstances  []workflow.CollectorInstance
	AllInstances      []workflow.CollectorInstance
	ObservedAt        time.Time
	ReconcileInterval time.Duration
	OpenRuns          OpenRunIndex
}

// ScopeAdmissionOutcome classifies the claim-plane admission result for one
// scope that survived the open-run guard.
type ScopeAdmissionOutcome string

const (
	// ScopeAdmissionInserted means the claim plane newly inserted the work item
	// for this scope in this admission call.
	ScopeAdmissionInserted ScopeAdmissionOutcome = "inserted"
	// ScopeAdmissionAlreadyPresent means EnqueueWorkItemsAdmission returned
	// err == nil with inserted == 0 for a scope already owned by this same open
	// RunID in OpenRunIndex (idempotent replay after a crash or ambiguous
	// timeout between EnqueueWorkItems and OnAdmitted). Re-driving idempotent
	// post-admission commits recovers cleanly, including for bootstrap
	// instances whose plan key never rolls.
	ScopeAdmissionAlreadyPresent ScopeAdmissionOutcome = "already_present"
	// ScopeAdmissionConflictDropped means EnqueueWorkItemsAdmission returned
	// err == nil with inserted == 0 for a scope not already owned by this open
	// RunID (a rival run won the open-target conflict between ListRuns and
	// EnqueueWorkItems). Post-admission commits MUST NOT advance for this scope.
	ScopeAdmissionConflictDropped ScopeAdmissionOutcome = "conflict_dropped"
	// ScopeAdmissionAmbiguous means a multi-item bulk batch returned a partial
	// insert count (0 < inserted < len(batch)), so per-scope insert status
	// cannot be proven from the batch count alone. Post-admission commits MUST
	// NOT advance for ambiguous scopes.
	ScopeAdmissionAmbiguous ScopeAdmissionOutcome = "ambiguous"
)

// AdmissionOutcome reports what the engine admitted to the workflow.v1 claim
// plane for one PlannedRun. Post-admission callbacks inspect ScopeCommitted
// (backed by per-scope AdmittedScopes) so cursors, watermarks, refresh
// progress, and baseline plan rows only commit work that actually landed or
// replayed cleanly under the owning RunID.
type AdmissionOutcome struct {
	RunID                string
	RequestedItems       int
	AdmittedItems        []workflow.WorkItem
	AdmittedScopes       map[string]ScopeAdmissionOutcome
	InsertedScopes       map[string]struct{}
	AlreadyPresentScopes map[string]struct{}
	InsertedWorkItems    int
	SkippedByOpenGuard   bool
}

// ScopeCommitted reports whether scopeID has sufficient admission evidence to
// drive idempotent post-admission commits: true when newly inserted
// (ScopeAdmissionInserted) or replayed idempotently under the same already-open
// RunID (ScopeAdmissionAlreadyPresent); false when dropped by the open-run
// guard, conflict-dropped by a rival run, or ambiguous in a partial bulk batch.
func (o AdmissionOutcome) ScopeCommitted(scopeID string) bool {
	scopeID = strings.TrimSpace(scopeID)
	if scopeID == "" {
		return false
	}
	switch o.AdmittedScopes[scopeID] {
	case ScopeAdmissionInserted, ScopeAdmissionAlreadyPresent:
		return true
	default:
		return false
	}
}

// PlannedRun is one workflow run and its work items returned by a
// FamilyPlanner, paired with optional post-admission and no-work callbacks.
type PlannedRun struct {
	Run   workflow.Run
	Items []workflow.WorkItem
	// CommitTrackedScopes optionally names scope IDs whose post-admission
	// commits require exact per-scope admission evidence (for example NVD
	// baseline chunks, OSV delta replan scopes, and refresh-tracked rolling
	// windows). Surviving items in CommitTrackedScopes are enqueued
	// individually so EnqueueWorkItemsAdmission returns an exact 0-or-1
	// inserted count per scope; remaining bulk items are enqueued in a batch.
	CommitTrackedScopes map[string]struct{}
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
type FamilyPlanner interface {
	CollectorKind() scope.CollectorKind
	Plan(ctx context.Context, input PlanInput) ([]PlannedRun, error)
}

// ComponentActivationPlanner plans generic component-extension activation work
// items across all collector kinds (for example terraform_state, loki, tempo,
// pagerduty, scorecard, and vulnerability_intelligence host scopes).
type ComponentActivationPlanner interface {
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

// CompositeFamilyPlanner composes multiple disjoint FamilyPlanners sharing one
// CollectorKind (for example scanner_worker hosting both go-reachability and
// derived running-image discovery). Every member runs in registration order so
// one failing sub-planner does not suppress healthy sibling sub-planners.
type CompositeFamilyPlanner struct {
	kind     scope.CollectorKind
	planners []FamilyPlanner
}

// NewCompositeFamilyPlanner builds a validated composite planner for kind.
func NewCompositeFamilyPlanner(kind scope.CollectorKind, planners ...FamilyPlanner) (*CompositeFamilyPlanner, error) {
	trimmed := scope.CollectorKind(strings.TrimSpace(string(kind)))
	if trimmed == "" {
		return nil, fmt.Errorf("composite family planner requires non-empty collector kind")
	}
	valid := make([]FamilyPlanner, 0, len(planners))
	for _, p := range planners {
		if p == nil {
			return nil, fmt.Errorf("composite family planner for %q received nil sub-planner", trimmed)
		}
		if p.CollectorKind() != trimmed {
			return nil, fmt.Errorf("composite family planner for %q received mismatched sub-planner kind %q", trimmed, p.CollectorKind())
		}
		valid = append(valid, p)
	}
	if len(valid) == 0 {
		return nil, fmt.Errorf("composite family planner for %q requires at least one sub-planner", trimmed)
	}
	return &CompositeFamilyPlanner{kind: trimmed, planners: valid}, nil
}

// CollectorKind returns the composite planner's collector kind.
func (c *CompositeFamilyPlanner) CollectorKind() scope.CollectorKind {
	return c.kind
}

// Plan executes every member planner in order and joins any errors while
// returning all successfully produced plans.
func (c *CompositeFamilyPlanner) Plan(ctx context.Context, input PlanInput) ([]PlannedRun, error) {
	var all []PlannedRun
	var errs []error
	for _, p := range c.planners {
		plans, err := p.Plan(ctx, input)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		all = append(all, plans...)
	}
	return all, errors.Join(errs...)
}
