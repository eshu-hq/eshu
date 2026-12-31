// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package retirement

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/contract/scanner"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

const (
	// ScopeRetirementReasonOperatorRetired is the only reason code a standalone
	// scope retirement tombstone accepts.
	ScopeRetirementReasonOperatorRetired = "operator_retired"

	// ScopeRetirementMaxScopes caps one standalone scope retirement request.
	ScopeRetirementMaxScopes = 25

	// ScopeRetirementStatePending marks a standalone scope retirement waiting
	// on the reducer runner to finish graph retraction and Postgres purge.
	ScopeRetirementStatePending = "pending"
	// ScopeRetirementStateComplete marks a finished standalone scope retirement.
	ScopeRetirementStateComplete = "complete"

	// ScopeRetirementPhaseFenced marks a tombstone whose scope was fenced.
	ScopeRetirementPhaseFenced = "fenced"
	// ScopeRetirementPhaseGraphRetract marks a tombstone whose Neo4j retraction ran.
	ScopeRetirementPhaseGraphRetract = "graph_retract"
	// ScopeRetirementPhaseComplete marks a completed tombstone.
	ScopeRetirementPhaseComplete = "complete"
)

// Typed refusal sentinels for standalone scope retirement (#12770).
var (
	// ErrScopeRetirementNotFound reports an unknown or already-retired scope_id.
	ErrScopeRetirementNotFound = errors.New("scope retirement: scope not found")
	// ErrScopeRetirementRepositoryScope reports a repository-owned scope_id
	// that must use repository retirement instead.
	ErrScopeRetirementRepositoryScope = errors.New("scope retirement: repository scopes must use repository retirement")
	// ErrScopeRetirementUnsupportedCollectorKind reports a non-repository
	// collector_kind whose Neo4j node labels are not all covered by
	// scope_id-indexed standalone graph retraction.
	ErrScopeRetirementUnsupportedCollectorKind = errors.New("scope retirement: unsupported_collector_kind")
	// ErrScopeRetirementHasChildren reports a scope_id that still owns child scopes.
	ErrScopeRetirementHasChildren = errors.New("scope retirement: scope has child scopes")
	// ErrScopeRetirementLiveWork reports a scope_id with active/pending work or
	// pending generations.
	ErrScopeRetirementLiveWork = errors.New("scope retirement: scope has non-terminal work or pending generation")
	// ErrScopeRetirementLiveWorkAdmitted reports that new live work, a child
	// scope, or a pending/active generation appeared between fencing and purge.
	ErrScopeRetirementLiveWorkAdmitted = errors.New("scope retirement: live work or generation admitted after fence")
	// ErrScopeRetirementAlreadyOpen reports a conflicting open tombstone under
	// a different idempotency key.
	ErrScopeRetirementAlreadyOpen = errors.New("scope retirement: scope already has an open retirement under a different idempotency key")
	// ErrScopeRetirementLeaseLost reports a runner update whose lease was lost.
	ErrScopeRetirementLeaseLost = errors.New("scope retirement: lease lost or tombstone no longer pending")
)

// ScopeRetirementRefusalError attaches the offending scope_id and bounded
// reason to one of the sentinel refusal errors above.
type ScopeRetirementRefusalError struct {
	ScopeID string
	Detail  string
	Err     error
}

func (e *ScopeRetirementRefusalError) Error() string {
	if e == nil {
		return "scope retirement refused"
	}
	if e.Detail != "" {
		return fmt.Sprintf("scope %q: %s: %v", e.ScopeID, e.Detail, e.Err)
	}
	return fmt.Sprintf("scope %q: %v", e.ScopeID, e.Err)
}

func (e *ScopeRetirementRefusalError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// ScopeRetirementRecord is one row of scope_retirements (#12770).
type ScopeRetirementRecord struct {
	RetirementID              string
	ScopeID                   string
	ScopeIDHash               string
	CollectorKind             string
	State                     string
	Phase                     string
	CapturedGenerationIDs     []string
	RowsDeleted               map[string]int64
	GraphNodesDeleted         int64
	GraphRelationshipsDeleted int64
	GraphStepCursor           string
	AttemptCount              int
	LastErrorClass            string
	RequestedAt               time.Time
	RetiredAt                 *time.Time
	UpdatedAt                 time.Time
}

// ScopeRetirementPreview carries read-only Postgres row counts for dry_run=true.
type ScopeRetirementPreview struct {
	ScopeID           string
	CollectorKind     string
	Generations       int64
	FactRecords       int64
	FactWorkItems     int64
	WorkflowWorkItems int64
	SharedIntents     int64
	UnroutableIntents int64
	DeadLetters       int64
}

// ScopeRetirementMarkItem identifies one scope and its freshly minted tombstone id.
type ScopeRetirementMarkItem struct {
	RetirementID string
	ScopeID      string
	ScopeIDHash  string
}

// ScopeRetirementFenceRequest carries the validated operator inputs for FenceScopes.
type ScopeRetirementFenceRequest struct {
	Items              []ScopeRetirementMarkItem
	ReasonCode         string
	ReasonHash         string
	ActorClass         string
	ActorIDHash        string
	IdempotencyKeyHash string
}

// ScopeRetirementFenceResult reports the committed tombstones and whether any
// scope resumed an existing open tombstone under the same idempotency key.
type ScopeRetirementFenceResult struct {
	Retirements []ScopeRetirementRecord
	Duplicate   bool
}

// IsRepositoryScope reports whether a scope belongs to repository retirement
// rather than standalone collector scope retirement (#12770).
func IsRepositoryScope(scopeID, scopeKind, collectorKind string) bool {
	trimmedID := strings.TrimSpace(scopeID)
	if strings.HasPrefix(trimmedID, scope.GitRepositoryScopePrefix) ||
		strings.HasPrefix(trimmedID, scanner.GoReachabilityScopePrefix) {
		return true
	}
	kind := strings.ToLower(strings.TrimSpace(scopeKind))
	if kind == string(scope.KindRepository) || kind == string(scope.KindRepositoryRef) {
		return true
	}
	collector := strings.ToLower(strings.TrimSpace(collectorKind))
	return collector == string(scope.CollectorGit) || collector == "repository"
}

// ScopeRetirementStore owns scope_retirements queries, fencing, progress
// readback, runner leasing, and standalone scope purge (#12770).
type ScopeRetirementStore struct {
	queryer  db.Queryer
	beginner db.Beginner
}

// NewScopeRetirementStore binds the standalone scope retirement store.
func NewScopeRetirementStore(queryer db.Queryer, beginner db.Beginner) ScopeRetirementStore {
	return ScopeRetirementStore{queryer: queryer, beginner: beginner}
}

// PreviewScopes validates exact scope_ids and orphan preconditions without
// mutating any table or opening any tombstone (#12770).
func (s ScopeRetirementStore) PreviewScopes(ctx context.Context, scopeIDs []string) ([]ScopeRetirementPreview, error) {
	if s.queryer == nil {
		return nil, fmt.Errorf("scope retirement preview: queryer is required")
	}
	if len(scopeIDs) == 0 || len(scopeIDs) > ScopeRetirementMaxScopes {
		return nil, fmt.Errorf("scope retirement preview: want 1 to %d scopes, got %d", ScopeRetirementMaxScopes, len(scopeIDs))
	}
	previews := make([]ScopeRetirementPreview, 0, len(scopeIDs))
	for _, raw := range scopeIDs {
		scopeID := strings.TrimSpace(raw)
		if scopeID == "" {
			return nil, &ScopeRetirementRefusalError{ScopeID: raw, Detail: "empty scope_id", Err: ErrScopeRetirementNotFound}
		}
		collectorKind, err := checkStandaloneScopePreconditions(ctx, s.queryer, scopeID, false)
		if err != nil {
			return nil, err
		}
		preview, err := queryScopePreviewCounts(ctx, s.queryer, scopeID, collectorKind)
		if err != nil {
			return nil, err
		}
		previews = append(previews, preview)
	}
	return previews, nil
}

// FenceScopes validates every scope under an ingestion_scopes FOR NO KEY UPDATE
// row lock, supersedes active generations, nulls active_generation_id, and
// inserts pending/fenced tombstones atomically in one transaction.
func (s ScopeRetirementStore) FenceScopes(ctx context.Context, req ScopeRetirementFenceRequest) (ScopeRetirementFenceResult, error) {
	if s.beginner == nil {
		return ScopeRetirementFenceResult{}, fmt.Errorf("scope retirement fence: beginner is required")
	}
	ordered, err := validateAndSortFenceItems(req)
	if err != nil {
		return ScopeRetirementFenceResult{}, err
	}
	tx, err := s.beginner.Begin(ctx)
	if err != nil {
		return ScopeRetirementFenceResult{}, fmt.Errorf("scope retirement fence begin: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	byScope := make(map[string]ScopeRetirementRecord, len(ordered))
	duplicate := false
	for _, item := range ordered {
		rec, isDup, err := fenceOneScope(ctx, tx, item, req)
		if err != nil {
			return ScopeRetirementFenceResult{}, err
		}
		byScope[item.ScopeID] = rec
		if isDup {
			duplicate = true
		}
	}
	if err := tx.Commit(); err != nil {
		return ScopeRetirementFenceResult{}, fmt.Errorf("scope retirement fence commit: %w", err)
	}
	committed = true

	retirements := make([]ScopeRetirementRecord, 0, len(req.Items))
	for _, item := range req.Items {
		retirements = append(retirements, byScope[strings.TrimSpace(item.ScopeID)])
	}
	return ScopeRetirementFenceResult{Retirements: retirements, Duplicate: duplicate}, nil
}

// GetByID returns one tombstone record by retirement_id, or nil when absent.
func (s ScopeRetirementStore) GetByID(ctx context.Context, retirementID string) (*ScopeRetirementRecord, error) {
	if s.queryer == nil {
		return nil, fmt.Errorf("scope retirement lookup: queryer is required")
	}
	rows, err := s.queryer.QueryContext(ctx, scopeRetirementGetByIDSQL, strings.TrimSpace(retirementID))
	if err != nil {
		return nil, fmt.Errorf("scope retirement lookup: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return nil, rows.Err()
	}
	rec, err := scanScopeRetirementRow(rows)
	if err != nil {
		return nil, fmt.Errorf("scope retirement lookup scan: %w", err)
	}
	return &rec, rows.Err()
}

// ClaimNextPending claims one due pending scope_retirements row using
// FOR UPDATE SKIP LOCKED and returns nil when no due work exists.
func (s ScopeRetirementStore) ClaimNextPending(ctx context.Context, leaseOwner string, leaseTTL time.Duration) (*ScopeRetirementRecord, error) {
	if s.queryer == nil {
		return nil, fmt.Errorf("scope retirement claim: queryer is required")
	}
	if strings.TrimSpace(leaseOwner) == "" {
		return nil, fmt.Errorf("scope retirement claim: lease_owner is required")
	}
	if leaseTTL <= 0 {
		return nil, fmt.Errorf("scope retirement claim: lease_ttl must be positive")
	}
	rows, err := s.queryer.QueryContext(ctx, scopeRetirementClaimNextSQL, leaseOwner, leaseTTL.Seconds())
	if err != nil {
		return nil, fmt.Errorf("scope retirement claim: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return nil, rows.Err()
	}
	rec, err := scanScopeRetirementRow(rows)
	if err != nil {
		return nil, fmt.Errorf("scope retirement claim scan: %w", err)
	}
	return &rec, rows.Err()
}

// RecordGraphRetracted updates a leased pending tombstone after Neo4j scope
// retraction completes.
func (s ScopeRetirementStore) RecordGraphRetracted(
	ctx context.Context,
	retirementID, leaseOwner string,
	nodesDeleted, relsDeleted int64,
	cursor string,
) error {
	execer, ok := s.queryer.(db.ExecQueryer)
	if !ok {
		return fmt.Errorf("scope retirement record graph: execer is required")
	}
	res, err := execer.ExecContext(ctx, scopeRetirementUpdateGraphSQL, retirementID, leaseOwner, nodesDeleted, relsDeleted, cursor)
	if err != nil {
		return fmt.Errorf("scope retirement record graph: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("scope retirement record graph rows: %w", err)
	}
	if affected != 1 {
		return ErrScopeRetirementLeaseLost
	}
	return nil
}

// ScheduleRetry releases a claimed tombstone's lease and schedules its next
// retry attempt with the bounded failure class.
func (s ScopeRetirementStore) ScheduleRetry(
	ctx context.Context,
	retirementID, leaseOwner, errorClass string,
	backoff time.Duration,
) error {
	execer, ok := s.queryer.(db.ExecQueryer)
	if !ok {
		return fmt.Errorf("scope retirement schedule retry: execer is required")
	}
	if backoff < 0 {
		backoff = 0
	}
	res, err := execer.ExecContext(ctx, scopeRetirementScheduleRetrySQL, retirementID, leaseOwner, errorClass, backoff.Seconds())
	if err != nil {
		return fmt.Errorf("scope retirement schedule retry: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("scope retirement schedule retry rows: %w", err)
	}
	if affected != 1 {
		return ErrScopeRetirementLeaseLost
	}
	return nil
}

func validateAndSortFenceItems(req ScopeRetirementFenceRequest) ([]ScopeRetirementMarkItem, error) {
	if len(req.Items) == 0 || len(req.Items) > ScopeRetirementMaxScopes {
		return nil, fmt.Errorf("scope retirement fence: want 1 to %d scopes, got %d", ScopeRetirementMaxScopes, len(req.Items))
	}
	if req.ReasonCode != ScopeRetirementReasonOperatorRetired {
		return nil, fmt.Errorf("scope retirement fence: reason %q is not operator-driven", req.ReasonCode)
	}
	if strings.TrimSpace(req.IdempotencyKeyHash) == "" {
		return nil, fmt.Errorf("scope retirement fence: empty idempotency key hash")
	}
	seen := make(map[string]struct{}, len(req.Items))
	ordered := make([]ScopeRetirementMarkItem, 0, len(req.Items))
	for _, item := range req.Items {
		scopeID := strings.TrimSpace(item.ScopeID)
		if scopeID == "" || strings.TrimSpace(item.RetirementID) == "" {
			return nil, fmt.Errorf("scope retirement fence: retirement_id and scope_id are required")
		}
		if _, dup := seen[scopeID]; dup {
			return nil, fmt.Errorf("scope retirement fence: duplicate scope_id %q", scopeID)
		}
		seen[scopeID] = struct{}{}
		item.ScopeID = scopeID
		ordered = append(ordered, item)
	}
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].ScopeID < ordered[j].ScopeID })
	return ordered, nil
}

func fenceOneScope(
	ctx context.Context,
	tx db.Transaction,
	item ScopeRetirementMarkItem,
	req ScopeRetirementFenceRequest,
) (ScopeRetirementRecord, bool, error) {
	scopeKind, collectorKind, scopeFound, err := readScopeRow(ctx, tx, item.ScopeID, true)
	if err != nil {
		return ScopeRetirementRecord{}, false, err
	}
	if openRec, openKeyHash, found, err := readOpenScopeRetirement(ctx, tx, item.ScopeID); err != nil {
		return ScopeRetirementRecord{}, false, err
	} else if found {
		if openKeyHash == req.IdempotencyKeyHash {
			return openRec, true, nil
		}
		return ScopeRetirementRecord{}, false, &ScopeRetirementRefusalError{
			ScopeID: item.ScopeID,
			Detail:  "open retirement exists under different idempotency key",
			Err:     ErrScopeRetirementAlreadyOpen,
		}
	}
	if !scopeFound {
		return ScopeRetirementRecord{}, false, &ScopeRetirementRefusalError{
			ScopeID: item.ScopeID,
			Detail:  "not found in ingestion_scopes",
			Err:     ErrScopeRetirementNotFound,
		}
	}
	if err := checkScopeEligibilityAndLiveness(ctx, tx, item.ScopeID, scopeKind, collectorKind); err != nil {
		return ScopeRetirementRecord{}, false, err
	}
	genIDs, err := listScopeGenerations(ctx, tx, item.ScopeID)
	if err != nil {
		return ScopeRetirementRecord{}, false, err
	}
	if _, err := tx.ExecContext(ctx, scopeRetirementSupersedeActiveGenSQL, item.ScopeID); err != nil {
		return ScopeRetirementRecord{}, false, fmt.Errorf("scope retirement supersede active generations: %w", err)
	}
	if _, err := tx.ExecContext(ctx, scopeRetirementNullActiveGenSQL, item.ScopeID); err != nil {
		return ScopeRetirementRecord{}, false, fmt.Errorf("scope retirement null active_generation_id: %w", err)
	}
	genJSON, err := json.Marshal(genIDs)
	if err != nil {
		return ScopeRetirementRecord{}, false, fmt.Errorf("scope retirement marshal generation ids: %w", err)
	}
	genHash := sha256HexString(strings.Join(genIDs, "\n"))
	rows, err := tx.QueryContext(ctx, scopeRetirementInsertSQL,
		item.RetirementID, item.ScopeID, item.ScopeIDHash, collectorKind,
		req.ReasonCode, req.ReasonHash, req.ActorClass, req.ActorIDHash,
		req.IdempotencyKeyHash, genHash, string(genJSON),
	)
	if err != nil {
		return ScopeRetirementRecord{}, false, fmt.Errorf("scope retirement insert: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if rows.Next() {
		rec, scanErr := scanScopeRetirementRow(rows)
		if scanErr != nil {
			return ScopeRetirementRecord{}, false, fmt.Errorf("scope retirement insert scan: %w", scanErr)
		}
		return rec, false, rows.Err()
	}
	if err := rows.Err(); err != nil {
		return ScopeRetirementRecord{}, false, fmt.Errorf("scope retirement insert: %w", err)
	}
	openRec, openKeyHash, found, err := readOpenScopeRetirement(ctx, tx, item.ScopeID)
	if err != nil {
		return ScopeRetirementRecord{}, false, err
	}
	if found && openKeyHash == req.IdempotencyKeyHash {
		return openRec, true, nil
	}
	return ScopeRetirementRecord{}, false, &ScopeRetirementRefusalError{
		ScopeID: item.ScopeID,
		Detail:  "open retirement exists under different idempotency key",
		Err:     ErrScopeRetirementAlreadyOpen,
	}
}
