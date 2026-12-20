// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"

	"github.com/eshu-hq/eshu/go/internal/query/admin"
	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/decisions"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// NewStore constructs an admin.Store backed by Postgres.
func NewStore(database *sql.DB) admin.Store {
	if database == nil {
		return nil
	}

	sqlDB := pgstatus.SQLDB{DB: database}
	return &postgresStore{
		database:  sqlDB,
		beginner:  sqlDB,
		decisions: decisionsstore.NewDecisionStore(sqlDB),
		now:       func() time.Time { return time.Now().UTC() },
	}
}

type postgresStore struct {
	database db.ExecQueryer
	// beginner opens the lock_timeout transaction the reopen path needs.
	// It is always set by NewStore; tests that build the struct directly
	// leave it nil and cannot run a reopen.
	beginner  db.Beginner
	decisions *decisionsstore.DecisionStore
	now       func() time.Time
	// instruments carries the shared meter-provider instruments to the
	// owning workflow control store on the retire-unclaimed path
	// (eshu-hq/eshu#10532). Nil skips the counter and keeps the log.
	instruments *telemetry.Instruments
}

// WithInstruments returns the store with instruments for the retire-unclaimed
// counter. Nil keeps the store uninstrumented.
func (s *postgresStore) WithInstruments(instruments *telemetry.Instruments) *postgresStore {
	s.instruments = instruments
	return s
}

// NewStoreWithInstruments constructs an admin.Store backed by Postgres and
// wires the shared meter-provider instruments onto it, so the
// retire-unclaimed counter (eshu-hq/eshu#10532) emits on the API path. Nil
// instruments keeps the store uninstrumented.
func NewStoreWithInstruments(database *sql.DB, instruments *telemetry.Instruments) admin.Store {
	s := NewStore(database)
	if ps, ok := s.(*postgresStore); ok {
		return ps.WithInstruments(instruments)
	}
	return s
}

// deadLetterNoteDetailsSQL and skipNoteDetailsSQL are the failure_details
// assignment of the two operator-note statements, over the note parameter each
// one binds ($2 and $3). An empty note leaves the row's details as they are; a
// note becomes the details and the row's current failure evidence rides under
// prior_failure, the same fold the supersede writers use (#7388). The row only
// holds the details it failed with: dead-letter acts on failed and dead_letter
// rows, skip on unleased pending, retrying and failed rows. Dead-lettering a row
// that is already dead_letter with a second note folds the first note's row under
// prior_failure again, so each repeat nests one level deeper; nothing is lost,
// and unlike the reclaim UPDATEs this path has no keep-as-is rule for a row it
// already rewrote. Skip cannot reach a dead_letter row.
const (
	deadLetterNoteDetailsSQL = `CASE
        WHEN NULLIF($2, '') IS NULL THEN work.failure_details
        ELSE (jsonb_build_object('operator_note', $2::text) || ` + pgstatus.PriorFailureWorkSQL + `)::text
    END`
	skipNoteDetailsSQL = `CASE
            WHEN NULLIF($3, '') IS NULL THEN work.failure_details
            ELSE (jsonb_build_object('operator_note', $3::text) || ` + pgstatus.PriorFailureWorkSQL + `)::text
        END`
)

func (s *postgresStore) ListWorkItems(ctx context.Context, f admin.WorkItemFilter) ([]admin.WorkItem, error) {
	return s.reader().ListWorkItems(ctx, f)
}

// DeadLetterWorkItems moves terminal failures to dead letter while preserving
// required identity status authorizations and newer worker claims.
func (s *postgresStore) DeadLetterWorkItems(ctx context.Context, f admin.DeadLetterFilter) ([]admin.WorkItem, error) {
	now := s.time()
	query, args := buildMutatingWorkItemsQuery(f.WorkItemIDs, f.ScopeID, f.Stage, f.FailureClass, f.Limit, 2, false, false, `
SET status = 'dead_letter',
    container_image_identity_v2_authorized_status = CASE
        WHEN work.container_image_identity_v2_required THEN 'dead_letter' ELSE ''
    END,
    container_image_identity_v3_authorized_status = CASE
        WHEN work.container_image_identity_v3_required THEN 'dead_letter' ELSE ''
    END,
    lease_owner = NULL,
    claim_until = NULL,
    visible_at = $1,
    failure_class = COALESCE(NULLIF(work.failure_class, ''), 'operator_dead_letter'),
    failure_message = COALESCE(NULLIF(work.failure_message, ''), 'dead-lettered by operator'),
    failure_details = `+deadLetterNoteDetailsSQL+`,
    updated_at = $1
`)
	args = append([]any{now, strings.TrimSpace(f.OperatorNote)}, args...)
	return scanWorkItems(ctx, s.database, query, args...)
}

// SkipRepositoryWorkItems dead-letters only unclaimed, actionable rows for one
// repository or scope and rechecks their status after the target row is locked.
// The selector resolves through the shared skip/reopen resolver first: an
// unknown selector skips nothing, and an ambiguous one fails closed (#7732),
// so the UPDATE below filters on the exact resolved scope id and can never
// reach a second scope, even one inserted after the resolve.
//
// Lock order (#8261): the selected CTE picks up to 100 rows newest first
// without locking them; the locked CTE then locks the selected rows that are
// still in their selected state in work_item_id COLLATE "C" order (LockRows
// above the Sort), and the UPDATE joins only the rows it returns, so every
// row lock is taken in that order. That is the order the recovery and admin
// replays and the reducer claim sweep lock in (#8205). Without it the UPDATE
// locked rows in the selection's updated_at DESC order, so a skip and a
// concurrent replay or claim over the same failed rows could lock them in
// opposite orders and one died with 40P01 (a claim's 40P01 ends the reducer
// run). The lock step's status predicates are rechecked on the newest row
// version when a lock waits (EvalPlanQual), so a row another worker claimed
// or replayed after the selection read it is dropped there; the UPDATE
// repeats them.
func (s *postgresStore) SkipRepositoryWorkItems(ctx context.Context, repoID string, note string) ([]admin.WorkItem, error) {
	scopeID, err := s.resolveScopeID(ctx, repoID)
	if err != nil {
		if errors.Is(err, admin.ErrScopeSelectorNotFound) {
			return nil, nil
		}
		return nil, err
	}
	now := s.time()
	const query = `
WITH selected AS (
    SELECT work.work_item_id, work.status AS selected_status
    FROM fact_work_items AS work
    JOIN ingestion_scopes AS scope ON scope.scope_id = work.scope_id
    WHERE scope.scope_id = $1
      AND work.status IN ('pending', 'retrying', 'failed')
    ORDER BY work.updated_at DESC, work.work_item_id ASC
    LIMIT 100
), locked AS (
    SELECT work.work_item_id, selected.selected_status
    FROM fact_work_items AS work
    JOIN selected ON selected.work_item_id = work.work_item_id
    WHERE work.status = selected.selected_status
      AND work.status IN ('pending', 'retrying', 'failed')
    ORDER BY work.work_item_id COLLATE "C"
    FOR NO KEY UPDATE OF work
), updated AS (
    UPDATE fact_work_items AS work
    SET status = 'dead_letter',
        container_image_identity_v2_authorized_status = CASE
            WHEN work.container_image_identity_v2_required THEN 'dead_letter' ELSE ''
        END,
        container_image_identity_v3_authorized_status = CASE
            WHEN work.container_image_identity_v3_required THEN 'dead_letter' ELSE ''
        END,
        lease_owner = NULL,
        claim_until = NULL,
        visible_at = $2,
        failure_class = COALESCE(NULLIF(work.failure_class, ''), 'operator_skipped'),
        failure_message = COALESCE(NULLIF(work.failure_message, ''), 'skipped by operator'),
        failure_details = ` + skipNoteDetailsSQL + `,
        updated_at = $2
    FROM locked
    WHERE work.work_item_id = locked.work_item_id
      -- Recheck the locked row against both the selected state and eligibility.
      AND work.status = locked.selected_status
      AND work.status IN ('pending', 'retrying', 'failed')
    RETURNING
        work.work_item_id,
        work.scope_id,
        work.generation_id,
        work.stage,
        work.domain,
        work.status,
        work.attempt_count,
        work.replay_attempt_baseline,
        work.lease_owner,
        work.failure_class,
        work.failure_message,
        work.created_at,
        work.updated_at,
        work.visible_at,
        work.failure_details
)
SELECT * FROM updated ORDER BY updated_at DESC, work_item_id ASC
`
	return scanWorkItems(ctx, s.database, query, scopeID, now, strings.TrimSpace(note))
}

func (s *postgresStore) RequestBackfill(ctx context.Context, input admin.BackfillInput) (*admin.BackfillRequest, error) {
	return insertBackfillOn(ctx, s.database, input, s.time())
}

// RequestBackfillKeyed atomically claims key and inserts the backfill request
// inside one transaction (#11778). A rejected foreign key (unknown scope_id or
// generation_id) or insert error rolls back the ledger claim so no
// in_progress row is stranded; a conflicting key reads the existing claim after
// rolling back.
func (s *postgresStore) RequestBackfillKeyed(
	ctx context.Context,
	key, fingerprint string,
	now time.Time,
	input admin.BackfillInput,
) (admin.ReplayIdempotencyClaim, *admin.BackfillRequest, error) {
	if s.beginner == nil {
		return admin.ReplayIdempotencyClaim{}, nil, errors.New("keyed backfill requires a transaction-capable store")
	}
	tx, err := s.beginner.Begin(ctx)
	if err != nil {
		return admin.ReplayIdempotencyClaim{}, nil, fmt.Errorf("begin keyed backfill: %w", err)
	}
	rolledBack := false
	rollback := func() {
		if !rolledBack {
			rolledBack = true
			_ = tx.Rollback()
		}
	}
	defer rollback()

	// RequestBackfillKeyed deliberately does not reclaim stale in_progress
	// rows: fact_backfill_requests is insert-only with a fresh backfill id per
	// call, and this transaction commits the claim and insert atomically, so an
	// in_progress row only exists if a backfill row already committed.
	claimedAt, claimed, err := claimReplayIdempotencyOn(ctx, tx, key, fingerprint, now)
	if err != nil {
		return admin.ReplayIdempotencyClaim{}, nil, err
	}
	if !claimed {
		rollback()
		prior, loadErr := loadReplayIdempotency(ctx, s.database, key)
		return prior, nil, loadErr
	}

	row, err := insertBackfillOn(ctx, tx, input, s.time())
	if err != nil {
		rollback()
		return admin.ReplayIdempotencyClaim{Claimed: true, ClaimedAt: claimedAt}, nil, err
	}
	if err := tx.Commit(); err != nil {
		return admin.ReplayIdempotencyClaim{Claimed: true, ClaimedAt: claimedAt}, nil, fmt.Errorf("commit keyed backfill: %w", err)
	}
	rolledBack = true
	return admin.ReplayIdempotencyClaim{Claimed: true, ClaimedAt: claimedAt}, row, nil
}

func insertBackfillOn(ctx context.Context, exec db.Executor, input admin.BackfillInput, now time.Time) (*admin.BackfillRequest, error) {
	id, err := newStoreID("backfill")
	if err != nil {
		return nil, err
	}

	var scopeID any
	if value := strings.TrimSpace(input.ScopeID); value != "" {
		scopeID = value
	}
	var generationID any
	if value := strings.TrimSpace(input.GenerationID); value != "" {
		generationID = value
	}
	var operatorNote any
	if value := strings.TrimSpace(input.OperatorNote); value != "" {
		operatorNote = value
	}

	const query = `
INSERT INTO fact_backfill_requests (
    backfill_request_id,
    scope_id,
    generation_id,
    operator_note,
    created_at
) VALUES ($1, $2, $3, $4, $5)
`
	if _, err := exec.ExecContext(ctx, query, id, scopeID, generationID, operatorNote, now); err != nil {
		return nil, classifyBackfillInsertError(err, input)
	}

	row := &admin.BackfillRequest{
		BackfillRequestID: id,
		CreatedAt:         now,
	}
	if value, ok := scopeID.(string); ok {
		row.ScopeID = &value
	}
	if value, ok := generationID.(string); ok {
		row.GenerationID = &value
	}
	if value, ok := operatorNote.(string); ok {
		row.OperatorNote = &value
	}
	return row, nil
}

func classifyBackfillInsertError(err error, input admin.BackfillInput) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23503" {
		switch pgErr.ConstraintName {
		case "fact_backfill_requests_scope_id_fkey":
			return fmt.Errorf("insert backfill request: %w", admin.ErrScopeSelectorNotFound)
		case "fact_backfill_requests_generation_id_fkey":
			return fmt.Errorf("insert backfill request: %w", admin.ErrBackfillGenerationNotFound)
		default:
			if strings.TrimSpace(input.ScopeID) != "" {
				return fmt.Errorf("insert backfill request: %w", admin.ErrScopeSelectorNotFound)
			}
			return fmt.Errorf("insert backfill request: %w", admin.ErrBackfillGenerationNotFound)
		}
	}
	return fmt.Errorf("insert backfill request: %w", err)
}

func (s *postgresStore) ListReplayEvents(ctx context.Context, f admin.ReplayEventFilter) ([]admin.ReplayEvent, error) {
	return s.reader().ListReplayEvents(ctx, f)
}

func (s *postgresStore) ListDecisions(ctx context.Context, f admin.DecisionQueryFilter) ([]admin.DecisionRow, error) {
	return s.reader().ListDecisions(ctx, f)
}

func (s *postgresStore) ListEvidence(ctx context.Context, decisionID string) ([]admin.EvidenceRow, error) {
	return s.reader().ListEvidence(ctx, decisionID)
}

func buildListWorkItemsQuery(f admin.WorkItemFilter) (string, []any) {
	var builder strings.Builder
	builder.WriteString(`
SELECT
    work_item_id,
    scope_id,
    generation_id,
    stage,
    domain,
    status,
    attempt_count,
    replay_attempt_baseline,
    lease_owner,
    failure_class,
    failure_message,
    created_at,
    updated_at,
    visible_at,
    failure_details
FROM fact_work_items
WHERE 1=1
`)
	args := make([]any, 0, 5)
	if len(f.Statuses) > 0 {
		args = append(args, f.Statuses)
		_, _ = fmt.Fprintf(&builder, " AND status = ANY($%d)\n", len(args))
	}
	if value := strings.TrimSpace(f.ScopeID); value != "" {
		args = append(args, value)
		_, _ = fmt.Fprintf(&builder, " AND scope_id = $%d\n", len(args))
	}
	if value := strings.TrimSpace(f.Stage); value != "" {
		args = append(args, value)
		_, _ = fmt.Fprintf(&builder, " AND stage = $%d\n", len(args))
	}
	if value := strings.TrimSpace(f.FailureClass); value != "" {
		args = append(args, value)
		_, _ = fmt.Fprintf(&builder, " AND failure_class = $%d\n", len(args))
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 100
	}
	args = append(args, limit)
	_, _ = fmt.Fprintf(&builder, " ORDER BY updated_at DESC, work_item_id ASC LIMIT $%d", len(args))
	if f.Offset > 0 {
		args = append(args, f.Offset)
		_, _ = fmt.Fprintf(&builder, " OFFSET $%d", len(args))
	}
	return builder.String(), args
}

func scanWorkItems(ctx context.Context, database db.Queryer, query string, args ...any) ([]admin.WorkItem, error) {
	rows, err := database.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query work items: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var items []admin.WorkItem
	for rows.Next() {
		var item admin.WorkItem
		var leaseOwner sql.NullString
		var failureClass sql.NullString
		var failureMessage sql.NullString
		var visibleAt sql.NullTime
		var failureDetails sql.NullString
		if err := rows.Scan(
			&item.WorkItemID,
			&item.ScopeID,
			&item.GenerationID,
			&item.Stage,
			&item.Domain,
			&item.Status,
			&item.AttemptCount,
			&item.ReplayAttemptBaseline,
			&leaseOwner,
			&failureClass,
			&failureMessage,
			&item.CreatedAt,
			&item.UpdatedAt,
			&visibleAt,
			&failureDetails,
		); err != nil {
			return nil, fmt.Errorf("scan work item: %w", err)
		}
		applyWorkItemDetails(&item, failureDetails)
		if leaseOwner.Valid {
			item.LeaseOwner = &leaseOwner.String
		}
		if failureClass.Valid {
			item.FailureClass = &failureClass.String
		}
		if failureMessage.Valid {
			item.FailureMessage = &failureMessage.String
		}
		if visibleAt.Valid {
			item.VisibleAt = &visibleAt.Time
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func newStoreID(prefix string) (string, error) {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("generate %s id: %w", prefix, err)
	}
	return fmt.Sprintf("%s_%d_%s", prefix, time.Now().UTC().UnixNano(), hex.EncodeToString(raw[:])), nil
}

func (s *postgresStore) time() time.Time {
	if s.now != nil {
		return s.now().UTC()
	}
	return time.Now().UTC()
}

func (s *postgresStore) reader() *postgresReadStore {
	return &postgresReadStore{database: s.database, decisions: decisionsstore.NewDecisionReader(s.database)}
}
