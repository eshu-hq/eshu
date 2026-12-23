// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"log/slog"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// newCoordinatorTerraformBackendFacts builds the workflow-coordinator
// Terraform-state planner's backend-facts overlay with the service's
// backend-caller label (#10102). It is the single construction site the
// service runner uses, so the planner's canonical backend discovery reads
// report caller=workflow-coordinator.
func newCoordinatorTerraformBackendFacts(database db.ExecQueryer, instruments *telemetry.Instruments, logger *slog.Logger) postgres.TerraformDriftOverlay {
	return postgres.TerraformDriftOverlay{
		Store:  postgres.NewFactStore(database).WithInstruments(instruments).WithLogger(logger),
		Caller: postgres.TerraformBackendCallerWorkflowCoordinator,
	}
}
