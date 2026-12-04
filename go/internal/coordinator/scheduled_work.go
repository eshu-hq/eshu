// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coordinator

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/coordinator/schedule"
	"github.com/eshu-hq/eshu/go/internal/coordinator/vulnerability"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// minScanInterval is the floor for a per-instance scan interval. It matches the
// sub-second rejection the issue asks for; the effective floor is usually the
// global reconcile interval, enforced by validateScanInterval.
const minScanInterval = time.Second

// validateScanInterval rejects a configured scan_interval the coordinator cannot
// honor. The reconcile ticker fires at the global interval, so a per-instance
// bucket narrower than that would be visited less often than it promises and
// would mint a fresh plan key on most visits, and a bucket that is not an
// integer multiple of it would be planned at uneven spacing. Unset passes: the
// instance then uses the global interval.
func validateScanInterval(raw string, reconcileInterval time.Duration) error {
	interval, set, err := schedule.ParseScanInterval(raw)
	if err != nil {
		return err
	}
	if !set {
		return nil
	}
	if interval < minScanInterval {
		return fmt.Errorf("%s %s must be at least %s", schedule.ScanIntervalConfigKey, interval, minScanInterval)
	}
	if reconcileInterval <= 0 {
		reconcileInterval = schedule.DefaultReconcileInterval
	}
	if interval < reconcileInterval {
		return fmt.Errorf(
			"%s %s must not be shorter than the reconcile interval %s",
			schedule.ScanIntervalConfigKey, interval, reconcileInterval,
		)
	}
	// Ticks arrive every reconcile interval, so a bucket that is an integer
	// multiple of it holds exactly that many ticks and consecutive buckets
	// are planned exactly one interval apart. A 45s bucket over a 30s ticker
	// instead puts consecutive ticks in consecutive buckets every other
	// cycle, so scans would recur 30s apart forever.
	if interval%reconcileInterval != 0 {
		return fmt.Errorf(
			"%s %s must be an integer multiple of the reconcile interval %s",
			schedule.ScanIntervalConfigKey, interval, reconcileInterval,
		)
	}
	return nil
}

// reconcileInterval returns the effective coordinator reconcile cadence,
// defaulting to [schedule.DefaultReconcileInterval] when unset.
func (s Service) reconcileInterval() time.Duration {
	if s.Config.ReconcileInterval > 0 {
		return s.Config.ReconcileInterval
	}
	return schedule.DefaultReconcileInterval
}

// instanceSchedulePhase returns the deterministic per-instance phase offset
// inside [0, interval), quantized to the coordinator's reconcile cadence
// (#12028). Bootstrap instances keep phase 0 alongside their fixed plan key.
func (s Service) instanceSchedulePhase(instance workflow.CollectorInstance, interval time.Duration) time.Duration {
	if instance.Bootstrap {
		return 0
	}
	return schedule.InstancePhaseOffset(instance.InstanceID, interval, s.reconcileInterval())
}

// scanInterval returns the scheduled-scan bucket width for one collector
// instance: its configured scan_interval when set, else the global reconcile
// interval. It returns the decode error rather than falling back, so a
// malformed value surfaces at the reconcile that reads it instead of quietly
// re-planning on the global cadence. Config.Validate rejects the same values
// at startup for every desired instance.
//
// Bootstrap instances always get the global interval. Their plan key is the
// fixed "bootstrap", so a wider bucket would not slow their planning; it
// would only hold one page of derived targets for the whole override while
// the bootstrap run is non-terminal. Ignoring the field here keeps the plan
// key and the rotation on the same clock for them too.
func (s Service) scanInterval(instance workflow.CollectorInstance) (time.Duration, error) {
	global := s.reconcileInterval()
	if instance.Bootstrap {
		return global, nil
	}
	interval, set, err := schedule.ParseScanInterval(instance.Configuration)
	if err != nil {
		return 0, err
	}
	if !set {
		return global, nil
	}
	return interval, nil
}

// scheduledPlanKey is the shared plan key for every periodic scheduled
// planner. Bootstrap instances plan under one fixed key. Otherwise the key is
// the instance mode plus the wall clock truncated to the instance's scan
// interval with its deterministic per-instance phase offset (#12028), so a
// repeat reconcile inside one bucket reproduces the same run and work-item
// identifiers while peer instances sharing a wider scan_interval roll over on
// staggered reconcile ticks. Derived-target rotation helpers consume the same
// phase so a rotating instance's page and plan key always change together.
func (s Service) scheduledPlanKey(instance workflow.CollectorInstance, observedAt time.Time, interval time.Duration) string {
	if instance.Bootstrap {
		return "bootstrap"
	}
	prefix := strings.TrimSpace(string(instance.Mode))
	if prefix == "" {
		prefix = "schedule"
	}
	return schedule.DerivedTargetPlanKeyWithPhase(prefix, observedAt, interval, s.instanceSchedulePhase(instance, interval), schedule.PlanningModeRotating)
}

func (s Service) createWorkflowWorkIfNoOpenTargets(
	ctx context.Context,
	instance workflow.CollectorInstance,
	run workflow.Run,
	items []workflow.WorkItem,
) (int, error) {
	admitted, err := s.createWorkflowWork(ctx, instance, run, items, nil)
	return admitted.inserted, err
}

// createWorkflowWork is the shared admission step. A non-nil advance moves the
// owned-package slot progress in the same transaction as the admission, or in
// an advance-only transaction when no work item reaches the store (#9776).
func (s Service) createWorkflowWork(
	ctx context.Context,
	instance workflow.CollectorInstance,
	run workflow.Run,
	items []workflow.WorkItem,
	advance *workflow.OwnedTargetSlotAdvance,
) (workAdmission, error) {
	authorizedItems, denied, err := s.authorizeWorkflowWorkItems(ctx, run, items)
	if err != nil {
		return workAdmission{}, err
	}
	if denied > 0 && s.Logger != nil {
		s.Logger.Info(
			"workflow coordinator skipped workflow work by tenant grant",
			"collector_kind", instance.CollectorKind,
			"trigger_kind", run.TriggerKind,
			"planned_work_items", len(items),
			"authorized_work_items", len(authorizedItems),
			"denied_work_items", denied,
			"reason", "tenant_scope_missing_or_stale_policy",
		)
	}
	if len(authorizedItems) == 0 {
		// A pick that yields no admitted work still owes its slots an advance,
		// or the same slots are oldest at every tick (#9776).
		result, err := s.advanceSlotsWithoutWork(ctx, advance)
		return workAdmission{advance: result, noWork: true}, err
	}
	if denied > 0 {
		run = filterWorkflowRunRequestedScopeSet(run, authorizedItems)
	}
	// The NVD baseline per-year plan rows are written by the store in the same
	// transaction as the work items, for the baseline chunks the insert accepts
	// (#10828). Deriving the plans here, from the authorized items, gives the
	// in-tree instance and a vulnerability activation one shared path: a chunk
	// a tenant grant denied never reaches the store, so it never gets a row.
	plans := vulnerability.NVDBaselinePlans(authorizedItems)
	admission, result, err := s.admitWorkflowWork(ctx, run, authorizedItems, advance, plans)
	if err != nil {
		return workAdmission{}, err
	}
	if len(plans) > 0 && s.Logger != nil {
		s.Logger.Info(
			"workflow coordinator admitted NVD baseline chunks",
			"collector_kind", instance.CollectorKind,
			"collector_instance_id", instance.InstanceID,
			"trigger_kind", run.TriggerKind,
			"baseline_plans", len(plans),
			"baseline_plans_recorded", admission.BaselinePlansRecorded,
			"baseline_plans_not_inserted", len(plans)-admission.BaselinePlansRecorded,
		)
	}
	// The two shortfalls are different events and are logged as such. A target
	// the open-target guard dropped is already being collected by an open run,
	// which is the benign skip that makes a second coordinator safe. A row the
	// guard admitted and the store then refused is work nobody will collect, so
	// it is a warning, not a duplicate notice (#4586).
	if admission.EligibleTargets < len(authorizedItems) && s.Logger != nil {
		s.Logger.Info(
			"workflow coordinator skipped duplicate workflow work",
			"collector_kind", instance.CollectorKind,
			"collector_instance_id", instance.InstanceID,
			"trigger_kind", run.TriggerKind,
			"planned_work_items", len(authorizedItems),
			"enqueued_work_items", admission.InsertedWorkItems,
			"skipped_work_items", len(authorizedItems)-admission.EligibleTargets,
			"reason", "target_already_planned",
		)
	}
	if admission.InsertedWorkItems < admission.EligibleTargets && s.Logger != nil {
		s.Logger.Warn(
			"workflow coordinator lost admitted workflow work at insert",
			"collector_kind", instance.CollectorKind,
			"collector_instance_id", instance.InstanceID,
			"trigger_kind", run.TriggerKind,
			"planned_work_items", len(authorizedItems),
			"admitted_work_items", admission.EligibleTargets,
			"enqueued_work_items", admission.InsertedWorkItems,
			"dropped_work_items", admission.EligibleTargets-admission.InsertedWorkItems,
			"reason", "insert_conflict_dropped_row",
		)
	}
	// The replan commit gates its mapped branch on the admission's
	// authorization decision (eshu-hq/eshu#10083), so one grant flap between
	// this read and the commit cannot admit-then-not-commit or vice versa.
	authorizedReplanScopes := make(map[string]struct{})
	for _, item := range replanItems(authorizedItems) {
		authorizedReplanScopes[item.ScopeID] = struct{}{}
	}
	// The replan commit joins its survivors to the inserted set alongside
	// the authorized set (eshu-hq/eshu#10149): a scope the open-target
	// guard or the insert dropped stays pending instead of committing as
	// drained. The (int, error) wrapper below keeps returning
	// admitted.inserted, so the satellite callers are untouched. The
	// refresh and publication progress recorders join the same way
	// (eshu-hq/eshu#10417): only an inserted scope paces.
	var insertedScopes map[string]struct{}
	var insertedReplanScopes map[string]struct{}
	for _, scopeID := range admission.InsertedScopeIDs {
		if insertedScopes == nil {
			insertedScopes = make(map[string]struct{})
		}
		insertedScopes[scopeID] = struct{}{}
		if !strings.Contains(scopeID, "/_replan/") {
			continue
		}
		if insertedReplanScopes == nil {
			insertedReplanScopes = make(map[string]struct{})
		}
		insertedReplanScopes[scopeID] = struct{}{}
	}
	return workAdmission{inserted: admission.InsertedWorkItems, advance: result, authorizedReplanScopes: authorizedReplanScopes, insertedReplanScopes: insertedReplanScopes, insertedScopes: insertedScopes}, nil
}

// filterInsertedScopeIDs returns the planned scope ids that survived
// admission, in planned order (eshu-hq/eshu#10417). A scope the open-target
// guard or the insert dropped is absent from the admitted set and stays due.
// An empty admitted set — the no-work path or a count-only backend —
// records nothing, never the planned set: recording planned reintroduces
// the stall this filter exists to close.
func filterInsertedScopeIDs(planned []string, admitted workAdmission) []string {
	if len(planned) == 0 || len(admitted.insertedScopes) == 0 {
		return nil
	}
	inserted := make([]string, 0, len(planned))
	for _, scopeID := range planned {
		if _, ok := admitted.insertedScopes[scopeID]; ok {
			inserted = append(inserted, scopeID)
		}
	}
	return inserted
}

// withReplacedNVDAnchor appends the window-replaced NVD anchor to the
// recorded scopes once its replacement window survives admission
// (eshu-hq/eshu#10417 P1): admission inserts the window id, never the
// anchor id, so the inserted intersection alone would leave the anchor due
// every tick. A blank anchor or window, an unadmitted window, or an
// already-recorded anchor records nothing extra.
func withReplacedNVDAnchor(recorded []string, admitted workAdmission, anchor, window string) []string {
	if strings.TrimSpace(anchor) == "" || strings.TrimSpace(window) == "" || len(admitted.insertedScopes) == 0 {
		return recorded
	}
	if _, ok := admitted.insertedScopes[strings.TrimSpace(window)]; !ok {
		return recorded
	}
	for _, scopeID := range recorded {
		if strings.TrimSpace(scopeID) == strings.TrimSpace(anchor) {
			return recorded
		}
	}
	return append(recorded, strings.TrimSpace(anchor))
}

// withReplacedWindowAnchors appends each window-replaced anchor to the
// recorded scopes once its replacement window survives admission
// (eshu-hq/eshu#10517): anchors and windows are parallel slices, so
// anchor[i] is replaced by window[i]. A ragged tail — more anchors than
// windows — records nothing extra, never a mismatched pair.
func withReplacedWindowAnchors(recorded []string, admitted workAdmission, anchors, windows []string) []string {
	for i, anchor := range anchors {
		if i >= len(windows) {
			break
		}
		recorded = withReplacedNVDAnchor(recorded, admitted, anchor, windows[i])
	}
	return recorded
}

// logScanIntervalOverrides records, once at startup before the first
// reconcile, every enabled, claim-enabled, non-bootstrap desired collector
// instance whose configuration sets scan_interval, with the global reconcile
// interval and deterministic phase_offset beside it, so an operator can see
// from the log which instances carry a staggered bucket of their own and what
// it is (#6720, #12028). Disabled and
// claims-disabled instances (every shouldSchedule<Kind> refuses them) and
// bootstrap instances (scanInterval ignores the field for them) are skipped,
// because logging them would claim a cadence they do not have. Whether a
// logged instance's kind consumes the bucket is not evaluated here: a kind
// with no scheduled planner, an AWS instance with scheduled_scan_enabled
// false, or a single_pass derivation sets a bucket nothing reads. The
// plan-key suffix of the run IDs the instance produces is the ground truth.
// Config.Validate has already rejected malformed values by the time Run is
// called, so a decode error here is logged rather than fatal.
func (s Service) logScanIntervalOverrides() {
	if s.Logger == nil {
		return
	}
	for _, instance := range s.Config.CollectorInstances {
		if instance.Bootstrap || !instance.Enabled || !instance.ClaimsEnabled {
			continue
		}
		interval, set, err := schedule.ParseScanInterval(instance.Configuration)
		if err != nil {
			s.Logger.Warn(
				"workflow coordinator collector instance scan interval unreadable",
				"collector_instance_id", instance.InstanceID,
				"collector_kind", instance.CollectorKind,
				"error", err.Error(),
			)
			continue
		}
		if !set {
			continue
		}
		s.Logger.Info(
			"workflow coordinator collector instance sets scan interval",
			"collector_instance_id", instance.InstanceID,
			"collector_kind", instance.CollectorKind,
			"scan_interval", interval.String(),
			"reconcile_interval", s.Config.ReconcileInterval.String(),
			"phase_offset", schedule.InstancePhaseOffset(instance.InstanceID, interval, s.reconcileInterval()).String(),
		)
	}
}
