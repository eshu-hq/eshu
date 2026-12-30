// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package scannerimage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/workflow"
	"github.com/eshu-hq/eshu/go/internal/workflow/vulnconfig"
)

// ErrTargetNotAuthorized means the canonical observation or current authority
// no longer permits this image target.
var ErrTargetNotAuthorized = errors.New("scanner image target not authorized")

// ErrCursorAdvanced means another planner committed the same bounded page
// first; the caller must read a fresh page before retrying.
var ErrCursorAdvanced = errors.New("scanner discovery cursor advanced")

// InstanceAuthority carries the workflow.v1-sourced instance metadata needed by
// core Postgres discovery and admission without querying collector_instances.
type InstanceAuthority struct {
	// EnabledProducers holds canonical "collector_kind:instance_id" keys for
	// enabled, claims-enabled kubernetes_live and aws producer instances.
	EnabledProducers []string
	// RegistryDomainsJSON is the JSON array from the scanner instance's
	// configuration.registry_domains field.
	RegistryDomainsJSON []byte
}

// Validate checks that authority inputs are well-formed.
func (a InstanceAuthority) Validate() error {
	if len(a.RegistryDomainsJSON) == 0 {
		return fmt.Errorf("scanner registry_domains JSON is required")
	}
	var domains []json.RawMessage
	if err := json.Unmarshal(a.RegistryDomainsJSON, &domains); err != nil {
		return fmt.Errorf("scanner registry_domains must be a JSON array: %w", err)
	}
	return nil
}

// PreparePageResult describes the core-side Phase A outcome before workflow.v1
// submission.
type PreparePageResult struct {
	EligibleItems    []workflow.WorkItem
	AdmissionSkipped map[string]map[string]int
	CursorAdvanced   bool
}

// Store implements the ADR-0001 split claim-plane core Postgres operations for
// running-image discovery, proof, target/binding/attempt persistence, and
// cursor CAS advancement.
type Store struct {
	database db.Queryer
	beginner db.Beginner
}

// NewStore builds a core-only scanner image store.
func NewStore(database db.Queryer, beginner db.Beginner) *Store {
	return &Store{database: database, beginner: beginner}
}

// PreparePage proves candidate sources via validate_scanner_source_admission_v2,
// upserts targets/bindings/pending attempts in core Postgres, and filters out
// targets already closed in core Postgres or open in workflow.v1 (isScopeOpen).
// When zero items remain eligible, PreparePage CAS-advances the cursor inside
// the same transaction so finite-cycle progress never stalls.
func (s *Store) PreparePage(
	ctx context.Context,
	run workflow.Run,
	items []workflow.WorkItem,
	targets []vulnconfig.ScannerImageTarget,
	request vulnconfig.RunningImageDiscoveryRequest,
	authority InstanceAuthority,
	expected, next vulnconfig.RunningImageDiscoveryCursor,
	isScopeOpen func(scanScopeID string) bool,
) (PreparePageResult, error) {
	if s == nil || s.beginner == nil {
		return PreparePageResult{}, fmt.Errorf("scanner target preparation requires transactional store")
	}
	if err := run.Validate(); err != nil {
		return PreparePageResult{}, err
	}
	if err := validateDiscoveryBoundary(request); err != nil {
		return PreparePageResult{}, err
	}
	if err := authority.Validate(); err != nil {
		return PreparePageResult{}, err
	}
	if next.Version != expected.Version+1 {
		return PreparePageResult{}, fmt.Errorf("scanner discovery cursor advance invalid")
	}
	plans, err := buildAdmissionPlans(run, items, targets, request.ScannerCollectorInstanceID)
	if err != nil {
		return PreparePageResult{}, err
	}

	tx, err := s.beginner.Begin(ctx)
	if err != nil {
		return PreparePageResult{}, fmt.Errorf("scanner target preparation begin: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	if err := authorizeDiscovery(ctx, tx, request); err != nil {
		return PreparePageResult{}, err
	}

	ordered := sortedPlans(plans)
	drop, skipped, err := provePlanSources(ctx, tx, ordered, request, authority)
	if err != nil {
		return PreparePageResult{}, err
	}
	kept := make([]*admissionPlan, 0, len(ordered))
	for _, plan := range ordered {
		if !drop[plan] {
			kept = append(kept, plan)
		}
	}
	ordered = kept

	if len(ordered) == 0 {
		if err := advanceCursor(ctx, tx, request, expected, next); err != nil {
			return PreparePageResult{}, err
		}
		if err := tx.Commit(); err != nil {
			return PreparePageResult{}, err
		}
		committed = true
		return PreparePageResult{
			AdmissionSkipped: orNilSkips(skipped),
			CursorAdvanced:   true,
		}, nil
	}

	if err := lockTargets(ctx, tx, ordered); err != nil {
		return PreparePageResult{}, err
	}
	eligible := make([]workflow.WorkItem, 0, len(ordered))
	for _, plan := range ordered {
		if err := upsertTargetAndBindings(ctx, tx, plan); err != nil {
			return PreparePageResult{}, err
		}
		allClosed := true
		for _, bid := range plan.bindingIDs {
			closed, err := isTargetBindingClosed(ctx, tx, plan.target.ScanTargetID, bid)
			if err != nil {
				return PreparePageResult{}, err
			}
			if !closed {
				allClosed = false
				break
			}
		}
		scopeOpen := isScopeOpen != nil && isScopeOpen(plan.target.ScanTargetID)
		if allClosed || scopeOpen {
			continue
		}
		if _, err := tx.ExecContext(ctx, scannerAttemptInsertQuery,
			plan.item.WorkItemID, plan.item.ScopeID, plan.bindingID, plan.item.RunID, plan.item.GenerationID); err != nil {
			return PreparePageResult{}, fmt.Errorf("scanner target insert pending attempt: %w", err)
		}
		eligible = append(eligible, plan.item)
	}

	cursorAdvanced := false
	if len(eligible) == 0 {
		if err := advanceCursor(ctx, tx, request, expected, next); err != nil {
			return PreparePageResult{}, err
		}
		cursorAdvanced = true
	}
	if err := tx.Commit(); err != nil {
		return PreparePageResult{}, err
	}
	committed = true
	return PreparePageResult{
		EligibleItems:    eligible,
		AdmissionSkipped: orNilSkips(skipped),
		CursorAdvanced:   cursorAdvanced,
	}, nil
}

// AdvanceCursor executes Phase C cursor CAS strictly after workflow.v1
// admission confirms every surviving scope landed or was suppressed by an open
// run.
func (s *Store) AdvanceCursor(
	ctx context.Context,
	request vulnconfig.RunningImageDiscoveryRequest,
	expected, next vulnconfig.RunningImageDiscoveryCursor,
) error {
	if s == nil || s.beginner == nil {
		return fmt.Errorf("scanner discovery cursor advance requires transactional store")
	}
	if err := validateDiscoveryBoundary(request); err != nil {
		return err
	}
	if next.Version != expected.Version+1 {
		return fmt.Errorf("scanner discovery cursor advance invalid")
	}
	tx, err := s.beginner.Begin(ctx)
	if err != nil {
		return fmt.Errorf("scanner discovery cursor advance begin: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	if err := authorizeDiscovery(ctx, tx, request); err != nil {
		return err
	}
	if err := advanceCursor(ctx, tx, request, expected, next); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	committed = true
	return nil
}

// InstanceEpochState mirrors one workflow.v1 collector instance's active
// enablement into core Postgres scanner_authority_epochs without reading
// public.collector_instances.
type InstanceEpochState struct {
	InstanceID string
	Active     bool
}

// PendingAttempt identifies one non-terminal scanner_image_target_attempts row,
// its durable workflow.v1 run_id, creation timestamp, and whether a core
// scanner_image_scan_results receipt already exists for it.
type PendingAttempt struct {
	WorkItemID    string
	RunID         string
	CreatedAt     time.Time
	HasScanResult bool
}

// SyncInstanceAuthorityEpochs mirrors workflow.v1 collector instance active
// states into core scanner_authority_epochs in deterministic sorted order.
// Steady-state ticks with unchanged active state are no-ops; any enable or
// disable transition bumps authority_epoch monotonically.
func (s *Store) SyncInstanceAuthorityEpochs(
	ctx context.Context,
	rolePolicyRevision int64,
	databaseIdentity string,
	states []InstanceEpochState,
) error {
	if s == nil || s.beginner == nil {
		return fmt.Errorf("scanner instance epoch sync requires transactional store")
	}
	if rolePolicyRevision <= 0 || strings.TrimSpace(databaseIdentity) == "" {
		return fmt.Errorf("scanner instance epoch sync requires role policy revision and database identity")
	}
	byID := make(map[string]bool, len(states))
	ids := make([]string, 0, len(states))
	for _, st := range states {
		id := strings.TrimSpace(st.InstanceID)
		if id == "" {
			continue
		}
		if _, seen := byID[id]; !seen {
			ids = append(ids, id)
		}
		byID[id] = st.Active
	}
	if len(ids) == 0 {
		return nil
	}
	sort.Strings(ids)
	tx, err := s.beginner.Begin(ctx)
	if err != nil {
		return fmt.Errorf("scanner instance epoch sync begin: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	for _, id := range ids {
		rows, err := tx.QueryContext(ctx, scannerSyncInstanceEpochQuery,
			id, byID[id], rolePolicyRevision, strings.TrimSpace(databaseIdentity))
		if err != nil {
			return fmt.Errorf("sync scanner instance authority epoch %q: %w", id, err)
		}
		var epoch int64
		if rows.Next() {
			if scanErr := rows.Scan(&epoch); scanErr != nil {
				_ = rows.Close()
				return fmt.Errorf("sync scanner instance authority epoch %q scan: %w", id, scanErr)
			}
		}
		rowsErr := rows.Err()
		closeErr := rows.Close()
		if rowsErr != nil {
			return fmt.Errorf("sync scanner instance authority epoch %q: %w", id, rowsErr)
		}
		if closeErr != nil {
			return fmt.Errorf("sync scanner instance authority epoch %q close: %w", id, closeErr)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("scanner instance epoch sync commit: %w", err)
	}
	committed = true
	return nil
}

// ListPendingAttempts returns up to limit non-terminal attempts using
// core-only tables. When scannerInstanceID is empty, attempts across all
// scanner instances (including disabled or opted-out instances) are returned.
func (s *Store) ListPendingAttempts(
	ctx context.Context,
	scannerInstanceID string,
	limit int,
) ([]PendingAttempt, error) {
	if s == nil || s.database == nil {
		return nil, fmt.Errorf("scanner pending attempts requires database")
	}
	scannerInstanceID = strings.TrimSpace(scannerInstanceID)
	if limit <= 0 || limit > scannerDiscoveryPageLimit {
		limit = scannerDiscoveryPageLimit
	}
	rows, err := s.database.QueryContext(ctx, scannerListPendingAttemptsQuery, scannerInstanceID, limit)
	if err != nil {
		return nil, fmt.Errorf("list pending scanner attempts: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]PendingAttempt, 0)
	for rows.Next() {
		var row PendingAttempt
		if err := rows.Scan(&row.WorkItemID, &row.RunID, &row.CreatedAt, &row.HasScanResult); err != nil {
			return nil, fmt.Errorf("scan pending scanner attempt: %w", err)
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list pending scanner attempts rows: %w", err)
	}
	return out, nil
}

// RecordAttemptStatus updates scanner_image_target_attempts and
// scanner_image_targets.completed_at via record_scanner_attempt_status_v1
// without relying on the legacy workflow_work_items trigger. Timestamps are
// stamped server-side via clock_timestamp() and terminal states are immutable.
func (s *Store) RecordAttemptStatus(
	ctx context.Context,
	workItemID, status string,
	rolePolicyRevision int64,
	databaseIdentity string,
) (bool, error) {
	if s == nil || s.database == nil {
		return false, fmt.Errorf("scanner attempt status requires database")
	}
	if strings.TrimSpace(workItemID) == "" || strings.TrimSpace(status) == "" ||
		rolePolicyRevision <= 0 || strings.TrimSpace(databaseIdentity) == "" {
		return false, fmt.Errorf("scanner attempt status input invalid")
	}
	rows, err := s.database.QueryContext(ctx, scannerRecordAttemptStatusQuery,
		workItemID, status, rolePolicyRevision, strings.TrimSpace(databaseIdentity))
	if err != nil {
		return false, fmt.Errorf("record scanner attempt status: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return false, fmt.Errorf("record scanner attempt status: %w", err)
		}
		return false, nil
	}
	var updated bool
	if err := rows.Scan(&updated); err != nil {
		return false, fmt.Errorf("record scanner attempt status scan: %w", err)
	}
	return updated, rows.Err()
}

func normalizedProducers(in []string) []string {
	if len(in) == 0 {
		return []string{}
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, entry := range in {
		trimmed := strings.TrimSpace(entry)
		if trimmed == "" {
			continue
		}
		if _, dup := seen[trimmed]; dup {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	sort.Strings(out)
	return out
}

func orNilSkips(skipped map[string]map[string]int) map[string]map[string]int {
	if len(skipped) == 0 {
		return nil
	}
	return skipped
}
