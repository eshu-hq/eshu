// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"strconv"
	"strings"
	"time"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"github.com/jackc/pgx/v5/pgconn"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	crossrepo "github.com/eshu-hq/eshu/go/internal/contract/cross/repo"
	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/domain"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const (
	// defaultCompletionWakeLockTimeout bounds how long one completion-wake
	// transaction waits on a contended work-item row before giving up with
	// 55P03 and letting the retry loop or queue handle it. It matches the
	// #7597 activation wake's bound.
	defaultCompletionWakeLockTimeout = 2 * time.Second

	// completionWakeMaxContentionRetries bounds in-handler retries per domain
	// transaction on 55P03 (lock_timeout) or 40P01 (deadlock) before returning
	// CompletionWakeContentionError to the queue (#11875-D2).
	completionWakeMaxContentionRetries = 2
	completionWakeRetryMinDelay        = 50 * time.Millisecond
	completionWakeRetryMaxDelay        = 150 * time.Millisecond
)

// completionWakeInputChangedFor is the #8283 changed-evidence verdict over
// one candidate's INNER JOINed fingerprint row in one gated domain's
// fingerprint table (#11875-D1): moved logic version, or a fingerprint that
// differs from the recompute over the recorded repository set. It renders the
// same ResolvedInputFingerprintSQL the maintenance gate renders, so the two
// wakes can never disagree about whether a fingerprinted item's input changed.
func completionWakeInputChangedFor(logicVersion int) string {
	return `(fingerprint.logic_version IS DISTINCT FROM ` +
		strconv.Itoa(logicVersion) + `
        OR fingerprint.input_fingerprint IS DISTINCT FROM ` +
		backfill.ResolvedInputFingerprintSQL("fingerprint.repo_ids") + `)`
}

// corpusCompletionWakeDomain binds one gated correlation domain to its
// reopen fingerprint table and logic version for the completion wake.
type corpusCompletionWakeDomain struct {
	domain       string
	table        string
	logicVersion int
}

// corpusCompletionWakeDomains lists every domain the completion wake reopens
// (#10877: the two narrowed domains join deployable_unit_correlation).
var corpusCompletionWakeDomains = []corpusCompletionWakeDomain{
	{string(reducercontract.DomainDeployableUnitCorrelation), "deployable_unit_reopen_fingerprints", reducercontract.DeployableUnitCorrelationLogicVersion},
	{string(reducercontract.DomainWorkloadMaterialization), "workload_materialization_reopen_fingerprints", reducercontract.WorkloadMaterializationLogicVersion},
	{string(reducercontract.DomainServiceCatalogCorrelation), "service_catalog_correlation_reopen_fingerprints", reducercontract.ServiceCatalogCorrelationLogicVersion},
}

// completionWakeCandidateIDsSQLForDomain is the candidate selection one
// gated domain's wake arms share ($1 wake timestamp, unused here; $2 the
// wake's repository scope), over that domain's fingerprint table. It composes
// the single scope replay floor (backfill.ScopeReplayFloorCTE and
// ScopeReplayFloorJoins, the bound every floored reopen listing uses), the
// failed-generation exclusion, and the floor tuple predicate, so the write
// set is the at-or-above-floor items only — never the accumulated succeeded
// history below each scope's floor.
//
// Both arms INNER JOIN the domain's fingerprint table and filter by
// fingerprint.repo_ids && $2::text[] (#11875-D1): a fingerprinted item must
// overlap the wake's repositories, and an item with no fingerprint row is
// skipped by the completion wake. For in-flight items (#8608), skipping
// un-fingerprinted first-execution claims preserves kill-recovery reclaim
// evidence; for succeeded items, leaving missing-fingerprint rows to
// RunDeferredRelationshipMaintenance keeps un-fingerprinted corpus backlogs
// from turning every completion wake into a full-domain scan and cross-repo
// 55P03 lock storm. Both arms additionally require the #8283 changed-evidence
// verdict, which makes a re-run wake a no-op.
//
// Rows lock FOR UPDATE in work_item_id C order, the order every multi-row
// reducer locker uses, so two ordered lockers cannot form a lock cycle;
// under Read Committed the lock rechecks this level's quals (EvalPlanQual),
// so a row another transaction reopened, claimed, or superseded between the
// snapshot and the lock drops out instead of being rewritten.
func completionWakeCandidateIDsSQLForDomain(statusPredicate, domain, table string, logicVersion int) string {
	return `SELECT work.work_item_id
` + backfill.ScopeReplayFloorJoins + `JOIN ` + table + ` AS fingerprint
  ON fingerprint.work_item_id = work.work_item_id
WHERE work.stage = 'reducer'
  AND work.domain = '` + domain + `'
  AND ` + statusPredicate + `
  AND work_generation.status <> 'failed'
  AND (work_generation.ingested_at, work_generation.generation_id)
      >= (floor.floor_ingested_at, floor.floor_generation_id)
  AND fingerprint.repo_ids && $2::text[]
  AND ` + completionWakeInputChangedFor(logicVersion) + `
ORDER BY work.work_item_id COLLATE "C"
FOR UPDATE OF work`
}

// reopenDeployableUnitCorrelationsForReposQuery is the wake's succeeded
// arm. It composes the shared succeeded-to-pending SET clause (#7731) so
// the wake resets exactly the columns the reducer claim path reads.
var reopenDeployableUnitCorrelationsForReposQuery = completionWakeReopenQueryForDomain(
	string(reducercontract.DomainDeployableUnitCorrelation),
	"deployable_unit_reopen_fingerprints",
	reducercontract.DeployableUnitCorrelationLogicVersion)

// completionWakeFlagQueryForDomain builds one domain's in-flight arm: a
// claimed/running item whose recorded input no longer holds keeps its exact
// lease and gains cross_scope_replay_required, so the migration 093 ACK
// trigger returns it to pending instead of landing it succeeded on stale
// input. The SET list names no status column: the trigger fires BEFORE
// UPDATE OF status, and this statement must not trip it early. Items already
// flagged are excluded so a repeat wake neither locks nor rewrites them.
// Items with no fingerprint row are excluded by the INNER JOIN in
// completionWakeCandidateIDsSQLForDomain (#8608, #11875-D1).
func completionWakeFlagQueryForDomain(domain, table string, logicVersion int) string {
	return backfill.ScopeReplayFloorCTE + `UPDATE fact_work_items
SET cross_scope_replay_required = TRUE,
    last_requeue_reason = 'cross_scope_replay',
    updated_at = $1
WHERE work_item_id IN (` +
		completionWakeCandidateIDsSQLForDomain(`work.status IN ('claimed', 'running')
  AND NOT work.cross_scope_replay_required`, domain, table, logicVersion) + `
)
`
}

// completionWakeReopenQueryForDomain builds one domain's succeeded arm. The
// reopened rows ran on completion evidence, so every domain's arm carries the
// completion_wake reason through the shared clause.
func completionWakeReopenQueryForDomain(domain, table string, logicVersion int) string {
	return backfill.ScopeReplayFloorCTE + `UPDATE fact_work_items
SET ` + reducerqueue.ReopenSucceededReducerSetClause(telemetry.RequeueReasonCompletionWake) + `
WHERE work_item_id IN (` +
		completionWakeCandidateIDsSQLForDomain(`work.status = 'succeeded'`, domain, table, logicVersion) + `
)
`
}

// CompletionWakeContentionError reports a completion-wake transaction that
// hit lock_timeout (55P03) or a deadlock (40P01) and rolled back (#8294,
// #11875-D2). It self-classifies as the non-counting
// CompletionWakeLockContentionFailureClass; crossrepo wraps it with a durable
// deferral marker so sustained contention past 30 minutes transitions to the
// counting stale class and dead-letters visibly.
type CompletionWakeContentionError struct {
	err error
}

// Error names the contention.
func (e CompletionWakeContentionError) Error() string {
	return fmt.Sprintf("reopen deployable_unit_correlation items for appended resolved rows: lock contention, retrying: %v", e.err)
}

// Unwrap exposes the driver error.
func (e CompletionWakeContentionError) Unwrap() error { return e.err }

// Retryable opts the rolled-back wake into the durable retry path.
func (CompletionWakeContentionError) Retryable() bool { return true }

// FailureClass classifies lock contention under the enrolled non-counting
// retry class (#11875-D2).
func (CompletionWakeContentionError) FailureClass() string {
	return crossrepo.CompletionWakeLockContentionFailureClass
}

// ExpectedWait marks transient completion-wake lock contention as an expected
// wait rather than an error-level failure (#11875-D2).
func (CompletionWakeContentionError) ExpectedWait() bool { return true }

// FailureDetails returns the contention message for callers that do not pass
// through crossrepo's 30-minute deferral wrapper.
func (e CompletionWakeContentionError) FailureDetails() string { return e.Error() }

// classifyCompletionWakeError makes lock_timeout and deadlock retryable and
// returns every other error unchanged.
func classifyCompletionWakeError(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && (pgErr.Code == "55P03" || pgErr.Code == "40P01") {
		return CompletionWakeContentionError{err: err}
	}
	return err
}

func completionWakeErrorOutcome(err error) string {
	var contention CompletionWakeContentionError
	if errors.As(err, &contention) {
		return telemetry.CompletionWakeOutcomeContention
	}
	return telemetry.CompletionWakeOutcomeError
}

func completionWakeContentionBackoff() time.Duration {
	span := completionWakeRetryMaxDelay - completionWakeRetryMinDelay
	if span <= 0 {
		return completionWakeRetryMinDelay
	}
	// #nosec G404 -- jitter only spreads retry timing for transient 55P03/40P01 lock contention and makes no security decision.
	return completionWakeRetryMinDelay + time.Duration(rand.Int64N(int64(span)+1))
}

func waitCompletionWakeRetry(ctx context.Context, delay time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// ReopenDeployableUnitCorrelationsForRepos is the completion-driven wake
// (#8294, #11875): one lock_timeout-bounded transaction per gated domain
// (with at most 2 brief jittered retries on 55P03/40P01) that flags in-flight
// items with recorded input for replay after their ACK, then reopens the
// succeeded ones, over the resolution pass's repository scope. Both arms are
// bounded by the scope replay floor, the fingerprinted INNER JOIN (#11875-D1),
// and the #8283 changed-evidence verdict, so the wake is runnable on any
// resolution pass — including a retry that inserted nothing — and converges.
// Empty input reopens nothing without touching the database.
//
// First-execution bound (#8608): an unflagged first-execution item lands
// succeeded on stale input and converges on the next pass, when its recorded
// fingerprint mismatches and the succeeded arm reopens it.
//
// Telemetry: one eshu_dp_reducer_completion_wake_total increment per
// transaction by outcome (reopened, noop, contention, error), plus the
// reopened row count on eshu_dp_correlation_reopened_total{domain=...} and
// post-commit requeue counts on eshu_dp_reducer_requeue_total (#11615).
func (s *RelationshipStore) ReopenDeployableUnitCorrelationsForRepos(
	ctx context.Context,
	repoIDs []string,
) (crossrepo.CompletionWakeResult, error) {
	repos := uniqueNonEmptyStrings(repoIDs)
	if len(repos) == 0 {
		return crossrepo.CompletionWakeResult{}, nil
	}
	beginner, ok := s.database.(db.Beginner)
	if !ok {
		return crossrepo.CompletionWakeResult{}, errors.New("relationship store database must support Begin to run the completion wake")
	}
	timeout := s.completionWakeLockTimeout
	if timeout <= 0 {
		timeout = defaultCompletionWakeLockTimeout
	}
	reposArg := array.StringArray(repos)
	var woken crossrepo.CompletionWakeResult
	for _, gated := range corpusCompletionWakeDomains {
		flagQuery := completionWakeFlagQueryForDomain(gated.domain, gated.table, gated.logicVersion)
		reopenQuery := completionWakeReopenQueryForDomain(gated.domain, gated.table, gated.logicVersion)
		flagged, reopened, err := s.reopenCorpusCorrelationsForReposWithRetry(
			ctx, beginner, timeout, reposArg, gated.domain, flagQuery, reopenQuery,
		)
		if err != nil {
			return crossrepo.CompletionWakeResult{}, err
		}
		woken.ReplayFlagged += flagged
		woken.Reopened += reopened
	}
	return woken, nil
}

// reopenCorpusCorrelationsForReposWithRetry runs one domain's completion-wake
// transaction with at most completionWakeMaxContentionRetries short jittered
// retries on 55P03/40P01 (#11875-D2) so momentary row-lock collisions clear
// without a 30-second queue round-trip.
func (s *RelationshipStore) reopenCorpusCorrelationsForReposWithRetry(
	ctx context.Context,
	beginner db.Beginner,
	timeout time.Duration,
	reposArg array.StringArray,
	domain, flagQuery, reopenQuery string,
) (flagged, reopened int64, err error) {
	for attempt := 0; ; attempt++ {
		flagged, reopened, err = s.reopenCorpusCorrelationsForReposInTx(
			ctx, beginner, timeout, time.Now().UTC(), reposArg,
			domain, flagQuery, reopenQuery,
		)
		if err == nil {
			return flagged, reopened, nil
		}
		var contention CompletionWakeContentionError
		if !errors.As(err, &contention) || attempt >= completionWakeMaxContentionRetries {
			return 0, 0, err
		}
		if waitErr := waitCompletionWakeRetry(ctx, completionWakeContentionBackoff()); waitErr != nil {
			return 0, 0, waitErr
		}
	}
}

// reopenCorpusCorrelationsForReposInTx runs one domain's completion-wake
// transaction: flag the in-flight arm, then reopen the succeeded arm.
func (s *RelationshipStore) reopenCorpusCorrelationsForReposInTx(
	ctx context.Context,
	beginner db.Beginner,
	timeout time.Duration,
	now time.Time,
	reposArg array.StringArray,
	domain, flagQuery, reopenQuery string,
) (flagged, reopened int64, err error) {
	tx, err := beginner.Begin(ctx)
	if err != nil {
		return 0, 0, fmt.Errorf("begin completion wake: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	if _, err := tx.ExecContext(ctx, "SELECT set_config('lock_timeout', $1, true)",
		fmt.Sprintf("%dms", timeout.Milliseconds())); err != nil {
		s.recordCompletionWakeForDomain(ctx, domain, telemetry.CompletionWakeOutcomeError, 0)
		return 0, 0, fmt.Errorf("completion wake: set lock timeout: %w", err)
	}
	flagResult, err := tx.ExecContext(ctx, flagQuery, now, reposArg)
	if err != nil {
		classified := classifyCompletionWakeError(
			fmt.Errorf("flag in-flight %s items for replay: %w", domain, err))
		s.recordCompletionWakeForDomain(ctx, domain, completionWakeErrorOutcome(classified), 0)
		return 0, 0, classified
	}
	if flagged, err = flagResult.RowsAffected(); err != nil {
		s.recordCompletionWakeForDomain(ctx, domain, telemetry.CompletionWakeOutcomeError, 0)
		return 0, 0, fmt.Errorf("flag in-flight %s items for replay: rows affected: %w", domain, err)
	}
	reopenResult, err := tx.ExecContext(ctx, reopenQuery, now, reposArg)
	if err != nil {
		classified := classifyCompletionWakeError(
			fmt.Errorf("reopen %s items for appended resolved rows: %w", domain, err))
		s.recordCompletionWakeForDomain(ctx, domain, completionWakeErrorOutcome(classified), 0)
		return 0, 0, classified
	}
	if reopened, err = reopenResult.RowsAffected(); err != nil {
		s.recordCompletionWakeForDomain(ctx, domain, telemetry.CompletionWakeOutcomeError, 0)
		return 0, 0, fmt.Errorf("reopen %s items for appended resolved rows: rows affected: %w", domain, err)
	}
	if err := tx.Commit(); err != nil {
		classified := classifyCompletionWakeError(
			fmt.Errorf("commit completion wake: %w", err))
		s.recordCompletionWakeForDomain(ctx, domain, completionWakeErrorOutcome(classified), 0)
		return 0, 0, classified
	}
	committed = true
	s.recordCompletionWakeForDomain(ctx, domain, wakeOutcomeForCompletion(crossrepo.CompletionWakeResult{
		ReplayFlagged: flagged, Reopened: reopened,
	}), reopened)
	// #11615: emit after commit, so a rolled-back wake never counts.
	// Reopened rows ran on completion evidence; flagged rows took replay
	// debt at schedule time (the trigger conversion later is not
	// double-counted).
	telemetry.RecordReducerRequeue(ctx, s.instruments, telemetry.RequeueReasonCompletionWake, reopened)
	telemetry.RecordReducerRequeue(ctx, s.instruments, telemetry.RequeueReasonCrossScopeReplay, flagged)
	return flagged, reopened, nil
}

// wakeOutcomeForCompletion maps a committed wake to its outcome label.
func wakeOutcomeForCompletion(woken crossrepo.CompletionWakeResult) string {
	if woken.Reopened > 0 || woken.ReplayFlagged > 0 {
		return telemetry.CompletionWakeOutcomeReopened
	}
	return telemetry.CompletionWakeOutcomeNoop
}

// recordCompletionWakeForDomain counts one domain's wake transaction: the
// wake total by outcome plus the reopened rows labeled by domain.
func (s *RelationshipStore) recordCompletionWakeForDomain(ctx context.Context, domain, outcome string, reopened int64) {
	if s.instruments == nil {
		return
	}
	if s.instruments.ReducerCompletionWake != nil {
		s.instruments.ReducerCompletionWake.Add(ctx, 1,
			metric.WithAttributes(telemetry.AttrOutcome(outcome)))
	}
	if reopened > 0 && s.instruments.CorrelationReopened != nil {
		s.instruments.CorrelationReopened.Add(ctx, reopened,
			metric.WithAttributes(attribute.String("domain", domain)))
	}
}

const listPriorActiveResolvedReposForScopeSQL = `
SELECT DISTINCT repo_id
FROM (
    SELECT rr.source_repo_id AS repo_id
    FROM resolved_relationships AS rr
    JOIN relationship_generations AS rg ON rg.generation_id = rr.generation_id
    WHERE rg.scope = $1
      AND rg.status IN ('active', 'superseded')
      AND rg.generation_id <> $2
      AND rr.source_repo_id IS NOT NULL
      AND rr.source_repo_id <> ''
    UNION
    SELECT rr.target_repo_id AS repo_id
    FROM resolved_relationships AS rr
    JOIN relationship_generations AS rg ON rg.generation_id = rr.generation_id
    WHERE rg.scope = $1
      AND rg.status IN ('active', 'superseded')
      AND rg.generation_id <> $2
      AND rr.target_repo_id IS NOT NULL
      AND rr.target_repo_id <> ''
) AS repos
ORDER BY repo_id ASC
`

// ListPriorActiveResolvedReposForScope returns the distinct source and target
// repository IDs referenced by any active or superseded resolution generations
// of scopeID other than excludingGenerationID. Cross-repo completion wakes
// union these with the newly persisted generation's RepoIDs after activation
// commits so partially replaced or empty-evidence retracted target
// repositories also reopen (#11942 Stage 2B).
func (s *RelationshipStore) ListPriorActiveResolvedReposForScope(
	ctx context.Context,
	scopeID string,
	excludingGenerationID string,
) ([]string, error) {
	if s == nil || s.database == nil || strings.TrimSpace(scopeID) == "" {
		return nil, nil
	}
	rows, err := s.database.QueryContext(ctx, listPriorActiveResolvedReposForScopeSQL, scopeID, excludingGenerationID)
	if err != nil {
		return nil, fmt.Errorf("list prior active resolved repos for scope %s: %w", scopeID, err)
	}
	defer func() { _ = rows.Close() }()
	var repos []string
	for rows.Next() {
		var repoID string
		if scanErr := rows.Scan(&repoID); scanErr != nil {
			return nil, fmt.Errorf("scan prior active resolved repo for scope %s: %w", scopeID, scanErr)
		}
		repos = append(repos, repoID)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate prior active resolved repos for scope %s: %w", scopeID, err)
	}
	return uniqueNonEmptyStrings(repos), nil
}
