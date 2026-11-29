// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"github.com/eshu-hq/eshu/go/internal/coordinator"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// The production store must advance owned-target slot progress (#9776): an
// instance that turns slot_progress on is refused at run time against a store
// that cannot, so this assertion keeps the wiring honest at compile time.
var _ coordinator.SlotProgressStore = (*postgres.WorkflowControlStore)(nil)

// The production store must also record the NVD baseline per-year plan rows
// (#10828): an admission that carries baseline chunks is refused at run time
// against a store that cannot, so this assertion keeps that wiring honest at
// compile time too.
var _ coordinator.BaselinePlanStore = (*postgres.WorkflowControlStore)(nil)

// The production store must repair the collector_instances projection
// (#11715): the coordinator finds the repairer by type assertion, so a dropped
// method would silently stop the repair and leave the satellite
// collector-failure reader refusing rows. This assertion fails the build
// instead.
var _ coordinator.CollectorInstanceProjectionRepairer = (*postgres.WorkflowControlStore)(nil)

// newWorkflowControlStore constructs the workflow coordinator's
// WorkflowControlStore and wires the shared meter-provider instruments and
// the per-component quota lookup (#8471) onto it. Extracted from run() so
// the wiring itself — not just the store construction — is directly
// unit-testable: a dropped Instruments assignment here would otherwise leave
// ReconcileWorkflowRuns correctly failing and logging a terminal reducer
// dead-letter block (#4459) while its documented
// eshu_dp_workflow_run_terminal_dead_letter_blocks_total metric silently
// never emits on the production path, with no test to catch the regression.
// A nil lookup keeps every claim on the plain statement, exactly as before;
// the lookup itself is built from the component manifest declarations with
// the operator override applied per field (component.Quota.Resolve).
func newWorkflowControlStore(database db.ExecQueryer, instruments *telemetry.Instruments, lookup workflow.QuotaLookup) *postgres.WorkflowControlStore {
	store := postgres.NewWorkflowControlStore(database)
	store.Instruments = instruments
	store.QuotaLookup = lookup
	return store
}
