// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package derivedplanner

import (
	"context"

	"github.com/eshu-hq/eshu/go/internal/workflow"
	"github.com/eshu-hq/eshu/go/internal/workflow/claimplane"
)

// ClaimPlane is the minimal versioned workflow.v1 client surface the core
// derived-target planner uses to discover durable collector instances, inspect
// non-terminal runs for open-run deduplication, and admit derived runs and
// work items. Claim tables, leases, heartbeats, fencing, and reaping stay in
// eshu-workflow (ADR-0001).
type ClaimPlane interface {
	ListCollectorInstances(ctx context.Context) ([]workflow.CollectorInstance, error)
	ListRuns(ctx context.Context, status workflow.RunStatus, limit int, cursor string) (claimplane.RunPage, error)
	CreateRun(ctx context.Context, run workflow.Run) error
	EnqueueWorkItemsAdmission(ctx context.Context, items []workflow.WorkItem) (int, error)
}

var _ ClaimPlane = (*claimplane.ClaimPlaneClient)(nil)
