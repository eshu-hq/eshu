// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package scannerimage

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/scope"
	pgscanner "github.com/eshu-hq/eshu/go/internal/storage/postgres/scannerimage"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// RunStatusReader reads durable run status from workflow.v1 so derived-planner
// can reconcile scanner_image_target_attempts without querying core
// workflow_work_items tables. Satisfied by *workflow.ClaimPlaneClient.
type RunStatusReader interface {
	GetRunStatus(ctx context.Context, runID string) (workflow.RunStatusReport, error)
}

func (p *Planner) reconcilePendingAttempts(ctx context.Context, scannerInstanceID string) error {
	pending, err := p.Store.ListPendingAttempts(ctx, scannerInstanceID, defaultDiscoveryPageLimit)
	if err != nil {
		return fmt.Errorf("list pending scanner attempts for %q: %w", scannerInstanceID, err)
	}
	if len(pending) == 0 {
		return nil
	}
	runCache := make(map[string]workflow.RunStatusReport)
	runMissing := make(map[string]bool)
	reconciled := 0

	for _, attempt := range pending {
		targetStatus := ""
		if attempt.HasScanResult {
			targetStatus = "completed"
		} else if p.RunStatus != nil {
			runID, _, ok := strings.Cut(attempt.WorkItemID, ":item:")
			if !ok || strings.TrimSpace(runID) == "" {
				continue
			}
			if runMissing[runID] {
				continue
			}
			report, cached := runCache[runID]
			if !cached {
				var err error
				report, err = p.RunStatus.GetRunStatus(ctx, runID)
				if err != nil {
					if errors.Is(err, workflow.ErrRunNotFound) {
						runMissing[runID] = true
						if p.Logger != nil {
							p.Logger.WarnContext(ctx, "scanner attempt run not found in claim plane",
								"collector_instance_id", scannerInstanceID,
								"run_id", runID,
							)
						}
						continue
					}
					return fmt.Errorf("read scanner attempt run status %q for %q: %w", runID, scannerInstanceID, err)
				}
				runCache[runID] = report
			}
			targetStatus = terminalAttemptStatusFromRun(report)
		}
		if targetStatus == "" {
			continue
		}
		updated, err := p.Store.RecordAttemptStatus(
			ctx,
			attempt.WorkItemID,
			targetStatus,
			p.Policy.RolePolicyRevision,
			p.Policy.DatabaseIdentity,
		)
		if err != nil {
			return fmt.Errorf("record scanner attempt status %q (%s) for %q: %w",
				attempt.WorkItemID, targetStatus, scannerInstanceID, err)
		}
		if updated {
			reconciled++
		}
	}
	if reconciled > 0 && p.Logger != nil {
		p.Logger.InfoContext(ctx, "derived planner reconciled scanner image attempts",
			"collector_instance_id", scannerInstanceID,
			"pending_checked", len(pending),
			"reconciled", reconciled,
		)
	}
	return nil
}

func terminalAttemptStatusFromRun(report workflow.RunStatusReport) string {
	if report.Run.Status != workflow.RunStatusComplete && report.Run.Status != workflow.RunStatusFailed {
		return ""
	}
	var completed, failed, pending, claimed int
	for _, progress := range report.Progress {
		if progress.CollectorKind != scope.CollectorScannerWorker {
			continue
		}
		completed += progress.CompletedWorkItems
		failed += progress.FailedTerminalItems
		pending += progress.PendingWorkItems
		claimed += progress.ClaimedWorkItems
	}
	if pending > 0 || claimed > 0 {
		return ""
	}
	if failed == 0 && completed > 0 {
		return "completed"
	}
	if failed > 0 {
		return "failed_terminal"
	}
	if report.Run.Status == workflow.RunStatusFailed {
		return "failed_terminal"
	}
	return ""
}

func instanceEpochStates(instances []workflow.CollectorInstance, current workflow.CollectorInstance) []pgscanner.InstanceEpochState {
	out := make([]pgscanner.InstanceEpochState, 0, len(instances)+1)
	seen := make(map[string]struct{}, len(instances)+1)
	appendIfRelevant := func(inst workflow.CollectorInstance) {
		id := strings.TrimSpace(inst.InstanceID)
		if id == "" {
			return
		}
		switch inst.CollectorKind {
		case scope.CollectorKubernetesLive, scope.CollectorAWS, scope.CollectorScannerWorker:
		default:
			return
		}
		if _, dup := seen[id]; dup {
			return
		}
		seen[id] = struct{}{}
		out = append(out, pgscanner.InstanceEpochState{
			InstanceID: id,
			Active:     inst.Enabled && inst.ClaimsEnabled,
		})
	}
	for _, inst := range instances {
		appendIfRelevant(inst)
	}
	appendIfRelevant(current)
	return out
}
