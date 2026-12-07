// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	factkeys "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/keys"
	linksfreshnessstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/freshness/links"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/infra/inventory"
)

const (
	defaultGenerationRetentionMinSuperseded = 5
	defaultGenerationRetentionMaxAge        = 7 * 24 * time.Hour
	// defaultGenerationRetentionHardMaxAge is the #7585 hard history ceiling
	// floor; see DefaultGenerationRetentionHardMaxAge. 90 days preserves
	// observable behavior (QA census found nothing older).
	defaultGenerationRetentionHardMaxAge  = 90 * 24 * time.Hour
	defaultGenerationRetentionBatchLimit  = 100
	defaultGenerationRetentionRowLimit    = 100000
	defaultGenerationRetentionPolicyScope = "global"
	defaultGenerationRetentionPolicyRev   = "global-default-v1"
)

// generationRetentionWorkMemStatement raises work_mem for the retention
// transaction only. #6809 set it for the grouped prunes, which aggregated one
// pass over every live fact of a kind and sorted it on disk at the default 4MB
// (#6809). Since #7279 the
// statements aggregate only the batch's candidate keys (one DISTINCT or GROUP
// BY per kind, bounded by BatchGenerationLimit generations, about 300k facts on
// the first QA backlog), and 64MB keeps those aggregates in memory.
//
// work_mem is a per-plan-node allowance, not a per-statement budget: each sort or
// hash node may use up to 64MB (a hash node up to twice that,
// hash_mem_multiplier), and one statement can hold several such nodes. SET
// LOCAL reverts at commit or rollback, so it never touches the pooled session or
// the server setting.
const generationRetentionWorkMemStatement = "SET LOCAL work_mem = '64MB'"

// GenerationRetentionStore prunes superseded source-local generation history in
// bounded transactions while preserving active reads and changed-since truth.
type GenerationRetentionStore struct {
	database db.ExecQueryer
	Now      func() time.Time
	generationRetentionStoreOptions
	generationRetentionTestHooks
}

// NewGenerationRetentionStore constructs a Postgres-backed retention cleanup
// store. The supplied database must support transactions when cleanup runs.
func NewGenerationRetentionStore(database db.ExecQueryer) GenerationRetentionStore {
	return GenerationRetentionStore{database: database}
}

// PruneSupersededGenerations deletes one bounded batch of superseded
// generations outside the retained window. It records safe retention events
// before deletion, deletes the per-fact key sidecars explicitly (#7420), and
// removes the other generation-owned rows through FK cascades, except
// eshu_search_index_terms: migration 191 dropped that key (#7427 PR3), so a
// generation's terms go only through the pre-delete that runs before the
// prune transaction, which admits only drained generations, and through the
// runner's orphan sweep. Every other eligible generation drains its fact and
// content pages the same way, in committed pre-delete batches before Begin,
// and the narrow scope lock never covers a drained page (#10020). A
// generation admitted on the status-quo path after a busy or timed-out
// first batch keeps its full volume, bounded by BatchRowLimit through the
// packer like any normal batch.
//
// Before it locks anything it checks that every retention key index (the
// #7279 pair, the #7420 sidecar partition indexes, and the generation
// indexes of migrations 292 and 294) is valid; if any is not, it refuses
// with ErrGenerationRetentionKeyIndexUnavailable, changing nothing (#7279).
func (s GenerationRetentionStore) PruneSupersededGenerations(ctx context.Context, policy GenerationRetentionPolicy) (GenerationRetentionResult, error) {
	if s.database == nil {
		return GenerationRetentionResult{}, errors.New("generation retention database is required")
	}
	beginner, ok := s.database.(db.Beginner)
	if !ok {
		return GenerationRetentionResult{}, errors.New("generation retention database must support Begin")
	}

	policy = policy.normalize()
	if err := policy.validate(); err != nil { // fail closed before locking anything (#7585)
		return GenerationRetentionResult{}, err
	}
	now := s.now()
	searchIndex, err := s.predeleteSearchIndex(ctx, beginner, now, policy) // committed batches, before Begin (#7427)
	if err != nil {
		return GenerationRetentionResult{}, err
	}
	chunkPredrain, err := s.predrainChunkedGenerations(ctx, beginner, now, policy) // committed batches, before Begin (#10020)
	if err != nil {
		return GenerationRetentionResult{}, err
	}
	if s.beforePruneTransaction != nil {
		s.beforePruneTransaction()
	}
	start := time.Now() // Duration is the prune transaction; the pre-deletes have their own phases
	tx, err := beginner.Begin(ctx)
	if err != nil {
		return GenerationRetentionResult{}, fmt.Errorf("generation retention: begin: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	if _, err := tx.ExecContext(ctx, generationRetentionWorkMemStatement); err != nil {
		return GenerationRetentionResult{}, fmt.Errorf("generation retention: set transaction work_mem: %w", err)
	}

	result := newGenerationRetentionResult()
	phaseStart := time.Now()
	if err := checkGenerationRetentionKeyIndexes(ctx, tx); err != nil {
		return GenerationRetentionResult{}, err
	}
	result.PhaseDurations[GenerationRetentionPhaseKeyIndexCheck] = time.Since(phaseStart)

	// The selection runs inside a savepoint so the pass can give the wide
	// selection lock set back right after selecting (#7334 fix 1): the
	// pre-screen and the row counts plan the batch unlocked, and only the
	// provisionally selected set is re-locked before the prune.
	if _, err := tx.ExecContext(ctx, generationRetentionSavepointStatement); err != nil {
		return GenerationRetentionResult{}, fmt.Errorf("generation retention: savepoint: %w", err)
	}
	candidates, rowCounts, eventRowCounts, chunkTarget, err := s.selectPrunableCandidates(ctx, tx, now, policy, &result)
	if err != nil {
		return GenerationRetentionResult{}, err
	}
	if candidates, chunkTarget, err = searchIndex.admit(ctx, tx, candidates, chunkTarget, &result); err != nil {
		return GenerationRetentionResult{}, err
	}
	// The narrow scope lock never drains a chunk page (#10020): a
	// still-over-limit target means the predrain did not finish it this
	// pass, so it waits for the next pass instead of holding the lock for
	// a page drain.
	chunkPredrain.excludeChunkTarget(chunkTarget, &result)
	// The narrow scope lock never covers fact volume either: a touched-but-
	// unfinished generation, and a drain-list tail starved of its first
	// batch, wait for the next pass like an unfinished chunk target.
	// Anything else is admitted.
	candidates = chunkPredrain.excludeUndrainedCandidates(candidates, &result)
	// ScopeLockHold spans the re-lock, its recount and the prune, and is
	// zero when the pass locks nothing.
	var narrowHoldStart time.Time
	held := false
	if len(candidates) > 0 {
		narrowHoldStart = time.Now()
		candidates, rowCounts, eventRowCounts, held, err = s.relockRetentionSelection(ctx, tx, now, policy, candidates, &result)
		if err != nil {
			return GenerationRetentionResult{}, err
		}
	}
	if len(candidates) > 0 {
		if err := s.pruneCandidates(ctx, tx, candidates, rowCounts, chunkPredrain.eventCounts(searchIndex.eventCounts(eventRowCounts)), policy, now, chunkPredrain, &result); err != nil {
			return GenerationRetentionResult{}, err
		}
	}
	chunkPredrain.finish(ctx, s.logger, &result, candidates, now)
	searchIndex.finish(ctx, s.logger, &result, candidates)

	phaseStart = time.Now()
	if err := tx.Commit(); err != nil {
		return GenerationRetentionResult{}, fmt.Errorf("generation retention: commit: %w", err)
	}
	committed = true
	result.PhaseDurations[GenerationRetentionPhaseCommit] = time.Since(phaseStart)
	if held {
		result.ScopeLockHold = time.Since(narrowHoldStart)
	}
	result.Duration = time.Since(start)
	return result, nil
}

// selectPrunableCandidates runs the general candidate query exactly once per
// pass (arbiter ruling arb-7334.md section 3): the query already returns the
// full eligible set across every scope, oldest-first, up to
// BatchGenerationLimit, so there is nothing left to discover by excluding a
// skip and re-querying. The re-check loop over a shrinking or growing recount
// (arbiter ruling arb-7127-3d-b, generationRetentionRecheckLimit) is
// unrelated and stays: it re-evaluates the same already-fetched candidates
// after a recount, it does not requery scope_generations. The selection's
// savepoint is rolled back before planning, so the pre-screen, the row count
// and the re-check loop all run unlocked; the caller re-locks the
// provisionally selected set before pruning (#7334 fix 1).
// selectPrunableCandidates plans one pass unlocked and returns the counted
// normal batch plus, since #7981, at most one over-limit chunk target: the
// oldest candidate whose own facts exceed BatchRowLimit. The chunk target
// never drains under the narrow lock: the #10020 predrain already drained
// it in committed pre-Begin batches, so a still-over-limit target is
// excluded for this pass and waits silently for a later cycle, when it is
// re-selected and re-checked like any crash resume. The #7981 witness retains
// the newest copy per same-identity group in the planned batch before
// counting, so unlocked planning never drops every copy at once.
func (s GenerationRetentionStore) selectPrunableCandidates(
	ctx context.Context,
	tx db.Transaction,
	now time.Time,
	policy GenerationRetentionPolicy,
	result *GenerationRetentionResult,
) ([]generationRetentionCandidate, map[string]int64, map[string]map[string]int64, *generationRetentionCandidate, error) {
	phaseStart := time.Now()
	candidates, err := s.selectCandidates(ctx, tx, now, policy)
	result.PhaseDurations[GenerationRetentionPhaseSelectCandidates] += time.Since(phaseStart)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	// Uncovered writers (#7472) ride the candidate query's report leg so the
	// pass can tally them as skipped without spending prune batch slots on
	// them; they are never locked, row-counted for pruning, or deleted.
	// Delta-base rows (#7802) ride their own report leg the same way.
	prunable := candidates[:0]
	for _, candidate := range candidates {
		if candidate.uncovered {
			result.Skipped["uncovered_writer"]++
			continue
		}
		if candidate.deltaProtected {
			result.Skipped["delta_base"]++
			continue
		}
		prunable = append(prunable, candidate)
	}
	candidates = prunable
	// The witness runs once on the unlocked plan: per identity group the
	// newest copy sits this batch out, so planning never proposes removing
	// every copy at once. Retained copies never enter the lock set, so the
	// re-lock needs no second pass: pruning any locked subset still leaves
	// a copy behind. The re-lock's fresh snapshot remains the eligibility
	// backstop for rows that changed between the two.
	candidates, witnessRetained := dropNewestSameIdentityPerBatch(candidates)
	for range witnessRetained {
		result.Skipped[sameSHANewestSkippedReason]++
	}
	if len(candidates) == 0 {
		return nil, nil, nil, nil, nil
	}
	// Give the selection's locks back immediately; everything below plans
	// unlocked, and the caller re-locks only the selected set.
	if _, err := tx.ExecContext(ctx, generationRetentionRollbackSavepointStatement); err != nil {
		return nil, nil, nil, nil, fmt.Errorf("generation retention: rollback to savepoint: %w", err)
	}
	// #7334 fix 2: generations over the limit on own facts alone can never
	// join a batch; since #10020 the oldest one is diverted as the chunk
	// target for the pre-Begin predrain instead of skipping forever, without
	// ever entering the heavyweight row count.
	phaseStart = time.Now()
	ownFacts, err := s.prescreenOwnFacts(ctx, tx, candidates)
	result.PhaseDurations[GenerationRetentionPhaseCountRows] += time.Since(phaseStart)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	rowLimit := int64(policy.BatchRowLimit)
	countable := make([]generationRetentionCandidate, 0, len(candidates))
	var chunkTarget *generationRetentionCandidate
	for _, candidate := range candidates {
		if ownFacts[candidate.generationID] > rowLimit {
			// Candidates arrive oldest-first, so the first over-limit
			// one is the oldest; the rest wait for later cycles.
			if chunkTarget == nil {
				target := candidate
				chunkTarget = &target
			}
			continue
		}
		countable = append(countable, candidate)
	}
	if len(countable) == 0 {
		return nil, nil, nil, chunkTarget, nil
	}

	// The planning count is a batch-choosing heuristic (arbiter verdict A,
	// #10525 PR-2): it counts a bounded oldest-first window and extends it
	// only while the fit leaves room, so the count cost follows the fitted
	// batch instead of every countable candidate. The re-check on the final
	// window and the re-lock's mandatory recount stay the prune authorities.
	selected, rowCounts, selectedEventRowCounts, err := s.progressivePlanningCount(
		ctx, tx, countable, ownFacts, policy.BatchRowLimit, result)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	return selected, rowCounts, selectedEventRowCounts, chunkTarget, nil
}

type generationRetentionCandidate struct {
	scopeID      string
	generationID string
	scopeKind    string
	supersededAt time.Time
	observedAt   time.Time
	// uncovered marks a reported-but-not-prunable row (#7472): the
	// reconcile probe still needs it, so it is counted as skipped and
	// never locked or deleted.
	uncovered bool
	// sourceCommitSHA, isDelta and freshnessHint carry the same-identity
	// columns the #7981 witness rule groups by (scope, non-empty SHA,
	// is_delta, COALESCE freshness_hint). Rows scanned from six-column
	// legacy fixtures keep the zero values and never match an identity
	// group, so they are never retained or exempted by the rule.
	sourceCommitSHA string
	isDelta         bool
	freshnessHint   string
	// deltaProtected marks a reported-but-not-prunable row (#7802): the
	// scope's active generation is a delta, and this row is its newest
	// full generation or a delta in the chain after it.
	deltaProtected bool
	// retentionClass names the closed #11936 class that admitted this candidate:
	// deactivated, vuln_intel, failed, or general.
	retentionClass string
}

func (s GenerationRetentionStore) selectCandidates(
	ctx context.Context,
	tx db.Transaction,
	now time.Time,
	policy GenerationRetentionPolicy,
) ([]generationRetentionCandidate, error) {
	rows, err := tx.QueryContext(ctx, generationRetentionCandidateQuery, policy.candidateQueryArgs(now)...)
	if err != nil {
		return nil, fmt.Errorf("generation retention: select candidates: %w", err)
	}
	candidates, err := scanRetentionCandidates(rows)
	if err != nil {
		return nil, fmt.Errorf("generation retention: select candidates: %w", err)
	}
	// The locking SELECT has no ORDER BY; the row count's attribution and the
	// row limit both rely on oldest-first, generation id breaking ties.
	sortRetentionCandidatesOldestFirst(candidates)
	return candidates, nil
}

// Retention cycle phases reported in GenerationRetentionResult.PhaseDurations.
// The set is closed so it can label a metric. Since #7334 the selection,
// pre-screen and planning counts run unlocked and only the targeted re-lock,
// its recount and the prune run while the batch holds its ingestion_scopes
// and scope_generations row locks; the re-lock is timed under
// select_candidates with the selection. The unlocked planning counts stay
// under count_rows while the recount under the lock reports under
// locked_recount, so Gate 3 can evidence the planning and recount bars
// separately (#10020).
const (
	GenerationRetentionPhaseKeyIndexCheck         = "key_index_check"
	GenerationRetentionPhaseSelectCandidates      = "select_candidates"
	GenerationRetentionPhaseCountRows             = "count_rows"
	GenerationRetentionPhaseLockedRecount         = "locked_recount"
	GenerationRetentionPhaseRecordEvents          = "record_events"
	GenerationRetentionPhaseDeleteIntents         = "delete_shared_projection_intents"
	GenerationRetentionPhasePruneFileReferences   = "prune_content_file_references"
	GenerationRetentionPhaseLockInfraRepositories = "lock_infra_repositories"
	GenerationRetentionPhasePruneEntities         = "prune_content_entities"
	GenerationRetentionPhaseDeleteInfraOrphans    = "delete_infra_orphans"
	GenerationRetentionPhasePruneFiles            = "prune_content_files"
	GenerationRetentionPhaseDeleteLedger          = "delete_changed_since_ledger"
	GenerationRetentionPhaseDeleteFactKeys        = "delete_fact_keys" // #7420 key sidecars, before the generations
	GenerationRetentionPhaseDeleteGenerations     = "delete_scope_generations"
	// prune_chunked_facts is retired (#10020): pages drain in committed
	// pre-delete batches before the transaction opens, timed under
	// predrain_chunk in generation_retention_policy.go, and never under
	// the scope lock.
	GenerationRetentionPhaseCommit = "commit"
)

// pruneCandidates records one retention event per candidate, stamped at insert
// time (#10677), then deletes the batch's rows in dependency order as phases.
func (s GenerationRetentionStore) pruneCandidates(
	ctx context.Context,
	tx db.Transaction,
	candidates []generationRetentionCandidate,
	rowCounts map[string]int64,
	eventRowCounts map[string]map[string]int64,
	policy GenerationRetentionPolicy,
	now time.Time,
	predrain *generationRetentionChunkPredrain,
	result *GenerationRetentionResult,
) error {
	result.OldestEligibleAge = oldestEligibleAge(now, candidates)
	generationIDs := retentionGenerationIDs(candidates)
	for tableName, count := range rowCounts {
		result.RowsPruned[tableName] = count
	}
	if total := generationRetentionRowsTotal(rowCounts); len(candidates) == 1 {
		// The recount runs after the predrain deleted the generation's
		// facts, so the carry adds back the predrain read's own-fact count
		// for a generation that was not over the limit on its own facts:
		// recount-plus-carry equals the pre-drain total absent concurrent
		// ledger writes between the read and the recount, and the signal
		// still reports ledger-driven overage only (arb-7127-3d-b).
		overBy := total - int64(policy.BatchRowLimit) + predrain.overLimitCarry(candidates[0].generationID)
		if overBy > 0 {
			result.RowsOverLimit = overBy // a batch of one, admitted alone
		}
	}
	result.LockedScopeRows = len(slices.Compact(slices.Sorted(slices.Values(retentionScopeIDs(candidates)))))

	phaseStart := time.Now()
	for _, candidate := range candidates {
		if err := s.recordRetentionEvent(ctx, tx, candidate, policy, eventRowCounts[candidate.generationID]); err != nil {
			return err
		}
	}
	result.PhaseDurations[GenerationRetentionPhaseRecordEvents] = time.Since(phaseStart)

	deleteWith := func(query string) func() (int64, error) {
		return func() (int64, error) { return execRowsAffected(ctx, tx, query, generationIDs) }
	}
	// Each step: the phase it is timed under, the RowsPruned key (empty for
	// none), and the call.
	steps := []struct {
		phase, table string
		run          func() (int64, error)
	}{
		{GenerationRetentionPhaseDeleteIntents, "shared_projection_intents", deleteWith(deleteSharedProjectionIntentsForGenerationsQuery)},
		{GenerationRetentionPhaseDeleteIntents, "shared_projection_unroutable_intents", deleteWith(deleteSharedProjectionUnroutableIntentsForGenerationsQuery)},
		{GenerationRetentionPhaseDeleteIntents, "terraform_provider_declarations", deleteWith(deleteTerraformProviderDeclarationsForGenerationsQuery)},
		{GenerationRetentionPhaseDeleteIntents, "terraform_module_declarations", deleteWith(deleteTerraformModuleDeclarationsForGenerationsQuery)},
		{GenerationRetentionPhasePruneFileReferences, "content_file_references", deleteWith(pruneContentFileReferencesForGenerationsQuery)},
		// The infra read model mirrors content_entities (#6793): lock its
		// repositories before the content prune, drop its orphans after it.
		{GenerationRetentionPhaseLockInfraRepositories, "", func() (int64, error) {
			return 0, inventory.LockRepositoriesForGenerations(ctx, tx, generationIDs)
		}},
		{GenerationRetentionPhasePruneEntities, "content_entities", deleteWith(pruneContentEntitiesForGenerationsQuery)},
		{GenerationRetentionPhaseDeleteInfraOrphans, "infra_resource_entities", func() (int64, error) {
			return inventory.DeleteOrphanedRows(ctx, tx, generationIDs)
		}},
		{GenerationRetentionPhasePruneFiles, "content_files", deleteWith(pruneContentFilesForGenerationsQuery)},
		// The changed-since ledger statement finds the scopes through
		// scope_generations, so it runs before the generation rows go (#7127
		// ruling 2.8). It fills RowsPruned for the four ledger tables itself.
		{GenerationRetentionPhaseDeleteLedger, "", func() (int64, error) {
			ledgerRows, err := linksfreshnessstore.DeletePrunedGenerationRows(ctx, tx, retentionScopeIDs(candidates), generationIDs)
			if err != nil {
				return 0, err
			}
			result.LedgerRowsCounted = make(map[string]int64, len(ledgerRows))
			for tableName := range ledgerRows {
				result.LedgerRowsCounted[tableName] = rowCounts[tableName]
			}
			result.LedgerRowsPruned = ledgerRows
			maps.Copy(result.RowsPruned, ledgerRows)
			return 0, nil
		}},
		{GenerationRetentionPhaseDeleteFactKeys, "", func() (int64, error) {
			result.FactKeyRowsCounted, result.FactKeyRowsPruned = factkeys.TableCounts(rowCounts), map[string]int64{}
			err := factkeys.DeleteGenerations(ctx, tx, retentionScopeIDs(candidates), generationIDs, result.FactKeyRowsPruned)
			maps.Copy(result.RowsPruned, result.FactKeyRowsPruned)
			return 0, err
		}},
		// Lock the work rows the delete cascades to first, in the C order
		// the blocking multi-row lockers share (#8261); timed with the
		// delete it prepares.
		{GenerationRetentionPhaseDeleteGenerations, "", deleteWith(lockPrunedGenerationWorkItemsQuery)},
		{GenerationRetentionPhaseDeleteGenerations, "scope_generations", deleteWith(deleteScopeGenerationsForRetentionQuery)},
	}
	for _, step := range steps {
		phaseStart := time.Now()
		affected, err := step.run()
		result.PhaseDurations[step.phase] += time.Since(phaseStart)
		if err != nil {
			return fmt.Errorf("generation retention: %s: %w", step.phase, err)
		}
		if step.table != "" {
			result.RowsPruned[step.table] = affected
		}
	}
	result.GenerationsPruned = int(result.RowsPruned["scope_generations"])
	if result.GenerationsPruned > 0 {
		for _, candidate := range candidates {
			result.GenerationsPrunedByClass[normalizeRetentionClass(candidate.retentionClass)]++
		}
	}
	return nil
}

func (s GenerationRetentionStore) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func retentionGenerationIDs(candidates []generationRetentionCandidate) []string {
	ids := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		ids = append(ids, candidate.generationID)
	}
	return ids
}
