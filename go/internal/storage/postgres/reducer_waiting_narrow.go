// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/crossscope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/wake"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// Per-item read-set waits (#10877): the narrowed waiting key and its wake.
//
// The three corpus consumers park on WaitingKindRelationshipGenerationActive
// with an extended JSONB key carrying the verdict-time blocking scope set and
// the read set (key-shape move, no schema change). The wake is a hint: an
// activation reopens waits naming the activated scope in their blocking set,
// and the retried handler re-checks the restricted fence. The audit and the
// 10-minute backstop bound a missed wake exactly like the coarse waits.

// waitingKey is the JSON waits_for_key per kind. BlockingScopeIDs and RepoIDs
// are set only on narrowed corpus waits; coarse waits omit them.
type waitingKey struct {
	ScopeID          string   `json:"scope_id,omitempty"`
	GenerationID     string   `json:"generation_id,omitempty"`
	ProducerDomain   string   `json:"producer_domain,omitempty"`
	EnqueuedAt       string   `json:"enqueued_at,omitempty"`
	Domains          []string `json:"domains,omitempty"`
	BlockingScopeIDs []string `json:"blocking_scope_ids,omitempty"`
	RepoIDs          []string `json:"repo_ids,omitempty"`
	// Keyspace and Phase are set only on phase-exact phase_committed waits
	// (#11104); coarse phase waits omit them, so the coarse Upsert wake's
	// JSONB-equality match never reaches an exact key.
	Keyspace string `json:"keyspace,omitempty"`
	Phase    string `json:"phase,omitempty"`
}

// corpusWaitNarrowing is the Fail-path contract for a deferral that parks on
// a per-item wait. Defined structurally so callers never import the reducer
// root: any deferral error carrying the verdict-time sets satisfies it.
type corpusWaitNarrowing interface {
	CorpusWaitRepoIDs() []string
	CorpusWaitBlockingScopeIDs() []string
}

// normalizeWaitingScopeIDs trims, drops empties and duplicates, and sorts,
// so a wait key rendered from two equal sets compares equal.
func normalizeWaitingScopeIDs(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	slices.Sort(out)
	return out
}

// narrowedWaitingKeyForCause extracts the narrowed wait key from a deferral
// cause. narrowing is false when the cause carries no narrowing (global path)
// or the kind is not the corpus wait, and the caller keeps the coarse wait.
// When narrowing is true the result is either a key or Unrepresentable.
func narrowedWaitingKeyForCause(
	intent contract.Intent,
	entry WaitingDeferral,
	cause error,
) (key narrowedWaitKey, narrowed bool) {
	if entry.WaitsForKind != WaitingKindRelationshipGenerationActive {
		return narrowedWaitKey{}, false
	}
	var narrowing corpusWaitNarrowing
	if cause == nil || !errors.As(cause, &narrowing) {
		return narrowedWaitKey{}, false
	}
	return narrowedWaitingKey(intent.ScopeID, intent.GenerationID, intent.IntentID,
		narrowing.CorpusWaitBlockingScopeIDs(), narrowing.CorpusWaitRepoIDs())
}

// setAsideWaitingForCause parks one deferred intent, preferring the narrowed
// corpus wait when the deferral cause carries the verdict-time sets. Like
// setAsideWaiting it reopens at once when the provider already committed, so
// a waiter that registers after its provider never strands.
func setAsideWaitingForCause(
	ctx context.Context,
	database db.ExecQueryer,
	instruments *telemetry.Instruments,
	intent contract.Intent,
	entry WaitingDeferral,
	cause error,
	producerDomains []contract.Domain,
	now time.Time,
) (bool, error) {
	// Counting and not-a-wait classes never park, narrowed or not: the
	// guard lives here as well as in setAsideWaiting so a future
	// narrowing-carrying counting class cannot slip into the set-aside.
	if entry.WakeSite == WaitingWakeSiteCounting || entry.WakeSite == WaitingWakeSiteNotAWait {
		return false, nil
	}
	if key, narrowing := narrowedWaitingKeyForCause(intent, entry, cause); narrowing {
		if key.Unrepresentable {
			// No coarse fallback: see narrowedWaitKey.Unrepresentable.
			recordWaitingKeyBounded(ctx, instruments, waitingKeyBoundedReasonUnrepresentable)
			return false, nil
		}
		if key.Cut {
			recordWaitingKeyBounded(ctx, instruments, waitingKeyBoundedReasonCut)
		}
		return setAsideWaitingForKey(ctx, database, instruments, intent, entry, key.Key, now)
	}
	return setAsideWaiting(ctx, database, instruments, intent, entry, producerDomains, now)
}

// waitingParkPlan is the pre-SQL plan of reducer_waiting_items keys one
// deferred Fail will park atomically with its retry UPDATE (#12617).
type waitingParkPlan struct {
	keys            []string
	cut             bool
	unrepresentable bool
}

// planWaitingPark resolves the deterministic, sorted waits_for_key list for
// one deferred intent before opening a transaction. An empty keys slice means
// no wait row applies (counting/not-a-wait, unrepresentable narrowed key, or
// missing scope/generation identity), so failIntent runs only the single retry
// UPDATE.
func planWaitingPark(
	intent contract.Intent,
	entry WaitingDeferral,
	cause error,
	producerDomains []contract.Domain,
) waitingParkPlan {
	if entry.WakeSite == WaitingWakeSiteCounting || entry.WakeSite == WaitingWakeSiteNotAWait {
		return waitingParkPlan{}
	}
	if key, narrowing := narrowedWaitingKeyForCause(intent, entry, cause); narrowing {
		if key.Unrepresentable {
			return waitingParkPlan{unrepresentable: true}
		}
		return waitingParkPlan{keys: []string{key.Key}, cut: key.Cut}
	}
	if entry.WaitsForKind == WaitingKindProducerTerminal && entry.ProducerDomain == "" {
		seen := make(map[string]struct{}, len(producerDomains))
		keys := make([]string, 0, len(producerDomains))
		for _, producer := range producerDomains {
			keyJSON := waitingProducerDomainKey(string(producer))
			if keyJSON == "" {
				continue
			}
			if _, ok := seen[keyJSON]; ok {
				continue
			}
			seen[keyJSON] = struct{}{}
			keys = append(keys, keyJSON)
		}
		slices.Sort(keys)
		return waitingParkPlan{keys: keys}
	}
	if keyJSON, ok := waitingKeyFor(intent, entry); ok {
		return waitingParkPlan{keys: []string{keyJSON}}
	}
	return waitingParkPlan{}
}

// recheckParkedWaitingKey runs the post-commit satisfaction re-check for one
// committed wait row: it stands behind any in-flight relationship-generation
// activation (#11256), evaluates the shared satisfaction predicate, and wakes
// the key immediately when the provider already committed. It runs on the pool
// after the park transaction commits so READ COMMITTED sees providers
// committed before the re-check starts (#11228, #12617).
func recheckParkedWaitingKey(
	ctx context.Context,
	database db.ExecQueryer,
	instruments *telemetry.Instruments,
	intent contract.Intent,
	entry WaitingDeferral,
	keyJSON string,
	now time.Time,
) error {
	// #11256: order this park against an in-flight activation of its provider
	// before the satisfaction check below (see awaitInFlightActivations).
	if err := awaitInFlightActivations(ctx, database, instruments, entry.WaitsForKind, keyJSON); err != nil {
		return err
	}
	satisfied, err := waitingSatisfiedForIntent(ctx, database, intent, entry, keyJSON, now)
	if err != nil {
		return err
	}
	if satisfied {
		if _, _, err := wakeWaitingByKey(ctx, database, instruments, WaitingWakeSiteInTx,
			entry.WaitsForKind, keyJSON, now); err != nil {
			return err
		}
	}
	return nil
}

// setAsideWaitingForKey parks one wait row for an explicit waits_for key and,
// when the provider already committed, reopens it at once.
func setAsideWaitingForKey(
	ctx context.Context,
	database db.ExecQueryer,
	instruments *telemetry.Instruments,
	intent contract.Intent,
	entry WaitingDeferral,
	keyJSON string,
	now time.Time,
) (bool, error) {
	if err := insertWaitingItem(ctx, database, intent, entry, keyJSON, now); err != nil {
		return false, err
	}
	if err := recheckParkedWaitingKey(ctx, database, instruments, intent, entry, keyJSON, now); err != nil {
		return true, err
	}
	return true, nil
}

// narrowedCorpusWaitSatisfiedQuery reports whether one narrowed corpus wait
// may proceed: the waiter's own relationship generation is active AND no
// scope in the verdict-time blocking set still holds the fence. $1 scope,
// $2 generation, $3 blocking scope IDs (text[]).
const narrowedCorpusWaitSatisfiedQuery = `
SELECT EXISTS (
    SELECT 1 FROM relationship_generations AS rg
    WHERE rg.scope = $1 AND rg.generation_id = $2 AND rg.status = 'active'
) AND NOT EXISTS (
    SELECT 1 FROM ingestion_scopes AS s
    WHERE s.scope_id = ANY ($3::text[])
      AND` + incompleteScopeRelationshipGenerationsPredicate + `
)`

// waitingSatisfied reports whether the provider of one wait already
// committed, sharing the single predicate the audit uses. A narrowed corpus
// wait (blocking set present) uses the narrowed predicate: own generation
// active and the verdict-time blocking set clear. A phase-exact wait (#11104)
// uses the exact phase-row predicate, never the coarse any-phase branch,
// which would satisfy at park time and spin.
func waitingSatisfied(
	ctx context.Context,
	database db.ExecQueryer,
	kind WaitingWakeKind,
	scopeID, generationID, producerDomain, enqueuedAt, waiterID string,
	fenceDomains []string,
	blockingScopeIDs []string,
	phase waitingPhaseRequirement,
	progressSince time.Time,
) (bool, error) {
	if kind == WaitingKindPhaseCommitted && phase.exact() {
		return exactPhaseWaitSatisfied(ctx, database, scopeID, generationID, phase)
	}
	if kind == WaitingKindRelationshipGenerationActive && len(blockingScopeIDs) > 0 {
		var satisfied bool
		if err := querySingleRow(ctx, database, narrowedCorpusWaitSatisfiedQuery, []any{
			scopeID, generationID, array.StringArray(blockingScopeIDs),
		}, &satisfied); err != nil {
			return false, fmt.Errorf("check narrowed waiting satisfaction: %w", err)
		}
		return satisfied, nil
	}
	// The domain-only producer branch evaluates the handler quiescence
	// rule on the parked domain's mapped collector kind (empty when the
	// domain maps to none, which counts as satisfied).
	collectorKinds := []string{}
	if kind == WaitingKindProducerTerminal && producerDomain != "" && scopeID == "" {
		if collectorKind, ok := crossscope.CollectorKindForProducerDomain(contract.Domain(producerDomain)); ok {
			collectorKinds = []string{collectorKind}
		}
	}
	var satisfied bool
	if err := querySingleRow(ctx, database, waitingSatisfiedQuery, []any{
		string(kind), scopeID, generationID, producerDomain,
		enqueuedAt, array.StringArray(fenceDomains),
		waiterID, progressSince.UTC(),
		array.StringArray(collectorKinds),
	}, &satisfied); err != nil {
		return false, fmt.Errorf("check waiting satisfaction: %w", err)
	}
	return satisfied, nil
}

// querySingleRow runs a query that returns exactly one row with one column
// group and scans it, following the store's QueryContext-only adapter
// surface (db.ExecQueryer has no QueryRowContext).
func querySingleRow(ctx context.Context, database db.ExecQueryer, query string, args []any, dest ...any) error {
	rows, err := database.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return err
		}
		return sql.ErrNoRows
	}
	if err := rows.Scan(dest...); err != nil {
		return err
	}
	return rows.Err()
}

// waitingSatisfiedForIntent evaluates the shared satisfaction predicate for
// one intent's wait key, narrowed when the key carries a blocking set.
func waitingSatisfiedForIntent(
	ctx context.Context,
	database db.ExecQueryer,
	intent contract.Intent,
	entry WaitingDeferral,
	keyJSON string,
	now time.Time,
) (bool, error) {
	var key waitingKey
	if err := json.Unmarshal([]byte(keyJSON), &key); err != nil {
		return false, fmt.Errorf("decode waiting key: %w", err)
	}
	scopeID := strings.TrimSpace(intent.ScopeID)
	generationID := strings.TrimSpace(intent.GenerationID)
	producerDomain := entry.ProducerDomain
	if entry.WaitsForKind == WaitingKindProducerTerminal && key.ScopeID == "" && key.ProducerDomain != "" {
		// #11000: a domain-only wait names no scope or generation, so the
		// legacy scope-pinned branch can never match; the audit evaluates
		// the quiescence branch on the parked domain instead.
		scopeID, generationID, producerDomain = "", "", key.ProducerDomain
	}
	return waitingSatisfied(
		ctx, database, entry.WaitsForKind,
		scopeID, generationID,
		producerDomain, key.EnqueuedAt, intent.IntentID,
		key.Domains, key.BlockingScopeIDs,
		waitingPhaseRequirement{Keyspace: key.Keyspace, Phase: key.Phase}, now,
	)
}

// wakeNarrowedCorpusWaitsForScopeQuery reopens narrowed corpus waits naming
// the activated scope in their blocking set. The retried handler re-checks
// the restricted fence, so over-wake (a sibling blocker still open) only
// costs one re-deferral, while the audit and the backstop bound a missed one.
// $1 is the wake timestamp, $2 the activated scope. Waiting rows lock in
// work_item_id COLLATE "C" order, the same global order every multi-row
// reducer locker uses, so a concurrent wake cannot deadlock it.
const wakeNarrowedCorpusWaitsForScopeQuery = `
WITH due AS (
    SELECT work_item_id, waits_for_key FROM reducer_waiting_items
    WHERE waits_for_kind = 'relationship_generation_active'
      AND waits_for_key->'blocking_scope_ids' @> to_jsonb($2::text)
    ORDER BY work_item_id COLLATE "C"
    FOR UPDATE
),
reopened AS (
    UPDATE fact_work_items AS work
    SET ` + waitingWakeReopenSetClause + `
    FROM due
    WHERE work.work_item_id = due.work_item_id
      AND work.stage = 'reducer'
      AND work.status = 'retrying'
    RETURNING work.work_item_id, due.waits_for_key
),
cleared AS (
    DELETE FROM reducer_waiting_items AS wait
    USING reopened
    WHERE wait.work_item_id = reopened.work_item_id
      AND wait.waits_for_kind = 'relationship_generation_active'
      AND wait.waits_for_key = reopened.waits_for_key
    RETURNING 1
)
SELECT (SELECT count(*) FROM reopened), (SELECT count(*) FROM cleared)
`

// wakeNarrowedCorpusWaitsForScope reopens every narrowed corpus wait blocked
// on the activated scope. It runs inside the activation transaction, after
// the coarse own-generation wake.
func wakeNarrowedCorpusWaitsForScope(
	ctx context.Context,
	database db.ExecQueryer,
	instruments *telemetry.Instruments,
	scopeID string,
	now time.Time,
) error {
	var reopenedCount, clearedCount int64
	if err := querySingleRow(ctx, database, wakeNarrowedCorpusWaitsForScopeQuery,
		[]any{now, scopeID}, &reopenedCount, &clearedCount); err != nil {
		recordWaitingWake(ctx, instruments, WaitingWakeSiteInTx, telemetry.WaitingWakeOutcomeError)
		return fmt.Errorf("wake narrowed corpus waiting items: %w", err)
	}
	outcome := telemetry.WaitingWakeOutcomeNoop
	if reopenedCount > 0 {
		outcome = telemetry.WaitingWakeOutcomeReopened
	}
	recordWaitingWake(ctx, instruments, WaitingWakeSiteInTx, outcome)
	// #11624: the activation's deferWakeRequeues context holds this count
	// until its post-commit flush, so a rolled-back activation never counts.
	recordWaitingWakeRequeue(ctx, instruments, reopenedCount)
	if reopenedCount > 0 {
		if err := wake.NotifyReducerDomains(ctx, database); err != nil {
			return fmt.Errorf("notify narrowed corpus waiting items: %w", err)
		}
	}
	return nil
}
