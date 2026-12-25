// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package derivedplanner

import (
	"fmt"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/coordinator/schedule"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// ResolveScanInterval decodes the optional scan_interval field from an
// instance configuration document, defaulting to reconcileInterval when unset
// and rejecting non-positive, sub-reconcile, or non-multiple durations.
func ResolveScanInterval(raw string, reconcileInterval time.Duration) (time.Duration, error) {
	if reconcileInterval <= 0 {
		reconcileInterval = schedule.DefaultReconcileInterval
	}
	parsed, set, err := schedule.ParseScanInterval(raw)
	if err != nil {
		return 0, fmt.Errorf("parse scan_interval: %w", err)
	}
	if !set {
		return reconcileInterval, nil
	}
	if parsed <= 0 {
		return 0, fmt.Errorf("%s must be positive, got %s", schedule.ScanIntervalConfigKey, parsed)
	}
	if parsed < reconcileInterval {
		return 0, fmt.Errorf("%s %s must not be shorter than reconcile interval %s",
			schedule.ScanIntervalConfigKey, parsed, reconcileInterval)
	}
	if parsed%reconcileInterval != 0 {
		return 0, fmt.Errorf("%s %s must be an integer multiple of reconcile interval %s",
			schedule.ScanIntervalConfigKey, parsed, reconcileInterval)
	}
	return parsed, nil
}

// ScheduledPlanKey returns the deterministic per-window plan key for one
// collector instance, preserving "bootstrap" for bootstrap instances and
// phase-staggered window keys for scheduled/continuous instances.
func ScheduledPlanKey(
	instance workflow.CollectorInstance,
	observedAt time.Time,
	interval, reconcileInterval time.Duration,
) string {
	if instance.Bootstrap {
		return "bootstrap"
	}
	prefix := strings.TrimSpace(string(instance.Mode))
	if prefix == "" {
		prefix = "schedule"
	}
	phase := schedule.InstancePhaseOffset(instance.InstanceID, interval, reconcileInterval)
	return schedule.DerivedTargetPlanKeyWithPhase(prefix, observedAt, interval, phase, schedule.PlanningModeRotating)
}
