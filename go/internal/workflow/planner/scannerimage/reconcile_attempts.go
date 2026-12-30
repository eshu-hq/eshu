// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package scannerimage

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/scope"
	pgscanner "github.com/eshu-hq/eshu/go/internal/storage/postgres/scannerimage"
	"github.com/eshu-hq/eshu/go/internal/workflow"
	"github.com/eshu-hq/eshu/go/internal/workflow/claimplane"
)

const missingRunExpiryGrace = 15 * time.Minute

// RunStatusReader reads durable run status from workflow.v1 so derived-planner
// can reconcile scanner_image_target_attempts without querying core
// workflow_work_items tables. Satisfied by *claimplane.ClaimPlaneClient.
type RunStatusReader interface {
	GetRunStatus(ctx context.Context, runID string) (claimplane.RunStatusReport, error)
}

// ReconcileTick runs once per Service.ReconcileOnce tick before family
// planning — even when all scanner or producer instances are disabled or opted
// out — so scanner_authority_epochs immediately reflect disables and pending
// scanner_image_target_attempts never orphan.
func (p *Planner) ReconcileTick(
	ctx context.Context,
	allInstances []workflow.CollectorInstance,
	observedAt time.Time,
) error {
	if p.Policy.Mode == "" || p.Policy.Mode == ModeDisabled {
		return nil
	}
	if err := p.Policy.Validate(); err != nil {
		return err
	}
	if p.Store == nil {
		return fmt.Errorf("scanner image discovery requires store")
	}
	epochErr := p.Store.SyncInstanceAuthorityEpochs(
		ctx,
		p.Policy.RolePolicyRevision,
		p.Policy.DatabaseIdentity,
		instanceEpochStates(allInstances),
	)
	if epochErr != nil {
		epochErr = fmt.Errorf("sync scanner instance authority epochs: %w", epochErr)
	}
	reconcileErr := p.reconcilePendingAttempts(ctx, observedAt)
	return errors.Join(epochErr, reconcileErr)
}

func (p *Planner) reconcilePendingAttempts(ctx context.Context, observedAt time.Time) error {
	pending, err := p.Store.ListPendingAttempts(ctx, "", defaultDiscoveryPageLimit)
	if err != nil {
		return fmt.Errorf("list pending scanner attempts: %w", err)
	}
	if len(pending) == 0 {
		return nil
	}
	if observedAt.IsZero() {
		observedAt = time.Now().UTC()
	}
	runCache := make(map[string]claimplane.RunStatusReport)
	runMissing := make(map[string]bool)
	reconciled := 0

	for _, attempt := range pending {
		targetStatus := ""
		if attempt.HasScanResult {
			targetStatus = "completed"
		} else if p.RunStatus != nil {
			runID := strings.TrimSpace(attempt.RunID)
			if runID == "" {
				if p.Logger != nil {
					p.Logger.WarnContext(ctx, "scanner pending attempt missing durable run_id",
						"work_item_id", attempt.WorkItemID,
					)
				}
				continue
			}
			if !runMissing[runID] {
				if _, cached := runCache[runID]; !cached {
					report, err := p.RunStatus.GetRunStatus(ctx, runID)
					if err != nil {
						if errors.Is(err, workflow.ErrRunNotFound) {
							runMissing[runID] = true
						} else {
							return fmt.Errorf("read scanner attempt run status %q: %w", runID, err)
						}
					} else {
						runCache[runID] = report
					}
				}
			}
			if runMissing[runID] {
				if !attempt.CreatedAt.IsZero() && observedAt.Sub(attempt.CreatedAt) >= missingRunExpiryGrace {
					targetStatus = "expired"
				} else if p.Logger != nil {
					p.Logger.WarnContext(ctx, "scanner attempt run not found in claim plane within grace window",
						"run_id", runID,
						"work_item_id", attempt.WorkItemID,
					)
				}
			} else {
				report := runCache[runID]
				targetStatus = terminalAttemptStatusFromRun(report)
				if targetStatus == "" && (report.Run.Status == workflow.RunStatusComplete || report.Run.Status == workflow.RunStatusFailed) && p.Logger != nil {
					p.Logger.WarnContext(ctx, "terminal scanner run has unresolved scanner_worker progress",
						"run_id", runID,
						"run_status", string(report.Run.Status),
						"work_item_id", attempt.WorkItemID,
					)
				}
			}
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
			return fmt.Errorf("record scanner attempt status %q (%s): %w", attempt.WorkItemID, targetStatus, err)
		}
		if updated {
			reconciled++
		}
	}
	if reconciled > 0 && p.Logger != nil {
		p.Logger.InfoContext(ctx, "derived planner reconciled scanner image attempts",
			"pending_checked", len(pending),
			"reconciled", reconciled,
		)
	}
	return nil
}

func terminalAttemptStatusFromRun(report claimplane.RunStatusReport) string {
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

func instanceEpochStates(instances []workflow.CollectorInstance) []pgscanner.InstanceEpochState {
	out := make([]pgscanner.InstanceEpochState, 0, len(instances))
	seen := make(map[string]struct{}, len(instances))
	for _, inst := range instances {
		id := strings.TrimSpace(inst.InstanceID)
		if id == "" {
			continue
		}
		switch inst.CollectorKind {
		case scope.CollectorKubernetesLive, scope.CollectorAWS, scope.CollectorScannerWorker:
		default:
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, pgscanner.InstanceEpochState{
			InstanceID: id,
			Active:     inst.Enabled && inst.ClaimsEnabled,
		})
	}
	return out
}
