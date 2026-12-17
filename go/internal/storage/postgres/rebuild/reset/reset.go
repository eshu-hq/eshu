// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reset

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/recovery"
)

// Execer is the narrow write surface this package needs from a transaction.
//
// It is declared here rather than imported from the parent postgres package so
// the dependency runs one way only: postgres imports rebuild/reset, never the
// reverse. db.Transaction satisfies it through its Executor embed.
type Execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// AffectedGenerationsTemplate reads the (scope_id, generation_id) pairs one
// refinalize covers, and classifies every scope it considered but cannot cover.
// The caller runs it once, at the top of the refinalize transaction, and every
// later statement binds the rows it returned instead of re-deriving them.
//
// That is the whole point of reading it separately. A transaction Postgres
// starts at the default READ COMMITTED isolation gives each statement its own
// snapshot, so an ingester that activates a new generation mid-refinalize can
// make the enqueue and the resets disagree: the enqueue re-projects G1 while a
// later reset deletes G2's dedup state, which both leaves G1 deduplicated and
// damages G2 without replaying it. One read, five bindings, no disagreement --
// and no lock on ingestion_scopes, so an activation racing a rebuild is delayed
// by nothing and simply lands outside this refinalize.
//
// Two kinds of scope are covered (#7116):
//
//   - an active scope, through its active generation; and
//   - a failed scope with no active generation, through its newest generation
//     that is not superseded, when that generation is itself failed.
//
// The second is the scope a projector gave up on. After a graph-backend swap it
// is absent from the new graph, and the failure says nothing about the new
// backend, so the rebuild re-projects it; a successful projector ack then
// activates the generation and the scope. A failed scope whose newest
// non-superseded generation is pending is left to that generation's own
// projector work rather than queued twice.
//
// Every other scope comes back with an empty generation_id and a skip_reason, in
// the same statement and therefore the same snapshot, so the operator's report
// of what was left out cannot disagree with what was put in. The skip reasons
// are the recovery.SkipReason* values.
//
// The read also returns is_delta for the selected generation (#7797). A delta
// generation carries only the files that changed since its baseline, so the
// caller must know which re-projections cannot restore a complete graph. An
// active scope reads it with a correlated scalar subquery: one
// scope_generations_pkey probe per active scope, evaluated only in the active
// arm of the CASE, so the plan keeps the ingestion_scopes_pkey order and needs
// no sort. The failed-scope lateral already holds the row. The read runs once
// per refinalize. Measured with EXPLAIN (ANALYZE, BUFFERS) on PostgreSQL 18 at
// 10,000 scopes and 30,000 generations, on a loaded host, eight interleaved
// runs: about 13-17 ms without the column, about 40-49 ms with it (8,001
// primary-key probes).
//
// The lateral lookup is gated on the outer row being a failed scope with no
// active generation, so an active scope pays only that primary-key probe. For
// a failed scope it reads scope_generations_scope_latest_lookup_idx in
// (ingested_at DESC, generation_id DESC) order and stops at the first
// generation that is not superseded.
//
// The %s is the scope predicate: empty for the all-scopes disaster-recovery
// path, `AND scope.scope_id = ANY($N)` for an explicit scope list.
const AffectedGenerationsTemplate = `
SELECT candidate.scope_id,
       COALESCE(candidate.generation_id, '') AS generation_id,
       CASE
         WHEN candidate.generation_id IS NOT NULL THEN ''
         WHEN candidate.status = 'failed' AND candidate.active_generation_id IS NULL THEN
           CASE
             WHEN candidate.newest_generation_id IS NULL THEN '` + recovery.SkipReasonNoRecoverableGeneration + `'
             ELSE '` + recovery.SkipReasonNewestGenerationNotFailed + `'
           END
         ELSE '` + recovery.SkipReasonNoActiveGeneration + `'
       END AS skip_reason,
       COALESCE(candidate.is_delta, false) AS is_delta
FROM (
  SELECT scope.scope_id,
         scope.status,
         scope.active_generation_id,
         newest.generation_id AS newest_generation_id,
         CASE
           WHEN scope.status = 'active' AND scope.active_generation_id IS NOT NULL
             THEN scope.active_generation_id
           WHEN newest.status = 'failed' THEN newest.generation_id
         END AS generation_id,
         CASE
           WHEN scope.status = 'active' AND scope.active_generation_id IS NOT NULL
             THEN (
               SELECT active.is_delta
               FROM scope_generations AS active
               WHERE active.generation_id = scope.active_generation_id
                 AND active.scope_id = scope.scope_id
             )
           WHEN newest.status = 'failed' THEN newest.is_delta
         END AS is_delta
  FROM ingestion_scopes AS scope
  LEFT JOIN LATERAL (
    SELECT g.generation_id, g.status, g.is_delta
    FROM scope_generations AS g
    WHERE scope.status = 'failed'
      AND scope.active_generation_id IS NULL
      AND g.scope_id = scope.scope_id
      AND g.status <> 'superseded'
    ORDER BY g.ingested_at DESC, g.generation_id DESC
    LIMIT 1
  ) AS newest ON TRUE
  WHERE TRUE
    %s
) AS candidate
ORDER BY candidate.scope_id
`

// affectedPairs renders the materialized generation set as a two-array unnest,
// binding $first for the scope ids and $first+1 for the generation ids. The
// reset statements take no other argument and start at $1; the projector
// re-enqueue carries a leading timestamp and starts at $2.
//
// Passing the pairs as parallel arrays rather than re-running the SELECT is what
// makes the five statements agree by construction: they cannot select a
// different set, because none of them selects anything.
func affectedPairs(first int) string {
	return fmt.Sprintf(
		"SELECT * FROM unnest($%d::text[], $%d::text[]) AS affected(scope_id, generation_id)",
		first, first+1,
	)
}

// deleteSucceededReducerWorkTemplate removes the succeeded reducer work items
// whose existence would otherwise make the re-projection's enqueue a no-op.
//
// Scoped to 'succeeded' on purpose. Claimed and running rows hold live leases
// that a rebuild must not yank; dead_letter and failed rows belong to the replay
// endpoint and contributed nothing to the pre-wipe graph, so leaving them alone
// costs the rebuild no truth.
const deleteSucceededReducerWorkTemplate = `
DELETE FROM fact_work_items
WHERE stage = 'reducer'
  AND status = 'succeeded'
  AND (scope_id, generation_id) IN (%s)
`

// reopenSharedIntentsTemplate clears completed_at so the partition workers drain
// these intents again.
//
// Cleared, not deleted: the payload is the drain's input, and a reducer domain
// that does not re-emit an identical intent this time round would otherwise lose
// its edges entirely. The `completed_at IS NOT NULL` guard makes the reported
// count mean "reopened" rather than "matched", so a second refinalize over the
// same generations reports zero instead of re-counting its own work.
//
// reopened_at takes the transaction's start time (now(); the reset statements
// carry no timestamp argument) so the shared-projection backlog age counts from
// the reopen (migration 245, #9320). created_at is left alone: it is the
// intent's acceptance epoch and pending order key (#7323).
const reopenSharedIntentsTemplate = `
UPDATE shared_projection_intents
SET completed_at = NULL,
    reopened_at = now()
WHERE completed_at IS NOT NULL
  AND (scope_id, generation_id) IN (%s)
`

// clearReadinessPhaseStateTemplate re-arms the readiness gates by deleting the
// phase rows that survived the graph wipe. The re-projection republishes each
// phase as it commits, so the gates hold work until its inputs genuinely exist
// rather than waving it through on an answer about a graph that is gone.
//
// The cross_repo_evidence keyspace is deliberately spared. Those rows attest
// Postgres evidence-fact completeness, which a graph-only rebuild preserves:
// wiping them strands the re-projection's cross-repo resolution in deferral,
// because the ingestion backfill fan-in that publishes them never re-runs on a
// projection-only rebuild (#6184). Graph-write phases describe the wiped graph
// and must re-arm; evidence phases describe the preserved facts and must not.
const clearReadinessPhaseStateTemplate = `
DELETE FROM graph_projection_phase_state
WHERE (scope_id, generation_id) IN (%s)
  AND keyspace <> 'cross_repo_evidence'
`

// clearSharedProjectionAcceptanceTemplate deletes the acceptance rows that
// point at a refinalized generation. A rebuild re-projects those generations
// from facts, so a surviving row would let the repo_dependency lane project
// edges for a generation whose supporting state was wiped — and which a later
// activation supersedes. The re-projection's intent commits re-advance
// acceptance from first principles, including the cross-repo resolver runs
// whose rows this clears alongside the scope-generation runs (#7673).
const clearSharedProjectionAcceptanceTemplate = `
DELETE FROM shared_projection_acceptance
WHERE (scope_id, generation_id) IN (%s)
`

// retireResolutionGenerationsTemplate supersedes the active relationship
// generations for the refinalized pairs, pairing the phase re-arm above.
// Without it the re-projection's by-repos resolved read keeps serving the
// prior wave's rows as current: relationship_generations is the one truth
// surface the phase wipe does not touch, so a retired-no-longer-active
// generation is the only signal that tells downstream consumers their input
// is being recomputed rather than complete (#6184). The re-projection's
// resolution re-activates each generation (upsert) once it resolves from the
// preserved facts, so retirement is a fence, not a loss.
//
// The NOT EXISTS clause is defense in depth for the in-flight reducer fence
// (#6184 P1 review): retirement commits only when no reducer work item holds a
// live lease on the refinalized pairs. The primary fence is the per-target-scope
// FOR NO KEY UPDATE row-lock fence on fact_work_items after the bounded drain;
// without it, a new claim can commit after this UPDATE takes its snapshot but
// before the recovery transaction commits. A resolver that runs through that
// window can re-activate the retired generation with stale rows while its
// success ack dedupes the re-emitted intent.
// The live-lease predicate mirrors the claim system: claim_until >
// clock_timestamp() means
// a worker is (or may still be) executing, while NULL or expired means the row
// is reclaimable and whoever reclaims it resolves post-retirement, which is
// the legitimate re-projection direction. clock_timestamp() advances inside
// the transaction, matching the drain wait and allowing a crashed worker's
// lease to expire while recovery polls.
// The subquery re-unnests the caller's $1/$2 arrays, so the guard fences
// exactly the set the outer IN retires, with no new bind arguments.
const retireResolutionGenerationsTemplate = `
UPDATE relationship_generations
SET status = 'superseded'
WHERE status = 'active'
  AND (scope, generation_id) IN (%s)
  AND NOT EXISTS (
    SELECT 1
    FROM fact_work_items AS w
    WHERE w.stage = 'reducer'
      AND w.status IN ('claimed', 'running')
      AND w.claim_until > clock_timestamp()
      AND (w.scope_id, w.generation_id) IN (
        SELECT * FROM unnest($1::text[], $2::text[]) AS fenced(scope_id, generation_id)
      )
  )
`

// scopePredicate renders the scope filter for the one statement that still reads
// ingestion_scopes, plus the arg that fills it.
//
// The all-scopes path drops the clause rather than passing an empty array,
// because `scope_id = ANY('{}')` matches no rows: a rebuild that silently
// selected nothing would report success and leave the graph empty.
func scopePredicate(filter recovery.RefinalizeFilter) (string, []any) {
	if filter.AllScopes {
		return "", nil
	}

	return "AND scope.scope_id = ANY($1)", []any{filter.ScopeIDs}
}

// AffectedGenerationsQuery renders the read that materializes one refinalize's
// generation set, plus the args that fill it. The caller runs it inside the
// refinalize transaction and passes the result to Apply and to its own projector
// re-enqueue.
func AffectedGenerationsQuery(filter recovery.RefinalizeFilter) (string, []any) {
	predicate, args := scopePredicate(filter)
	return fmt.Sprintf(AffectedGenerationsTemplate, predicate), args
}

// Generations is one refinalize's materialized generation set, held as parallel
// arrays because that is the shape every statement binds.
//
// The slices are index-aligned: ScopeIDs[i] holds GenerationIDs[i], and
// IsDelta[i] reports whether that generation is a delta (#7797). Nothing
// enforces that in the type, so build it with Append or AppendSelected rather
// than assembling the slices separately.
type Generations struct {
	ScopeIDs      []string
	GenerationIDs []string
	IsDelta       []bool
}

// Append records one (scope_id, generation_id) pair of a full generation,
// keeping the slices aligned.
func (g *Generations) Append(scopeID, generationID string) {
	g.AppendSelected(scopeID, generationID, false)
}

// AppendSelected records one (scope_id, generation_id) pair and whether the
// generation is a delta, keeping the slices aligned.
func (g *Generations) AppendSelected(scopeID, generationID string, isDelta bool) {
	g.ScopeIDs = append(g.ScopeIDs, scopeID)
	g.GenerationIDs = append(g.GenerationIDs, generationID)
	g.IsDelta = append(g.IsDelta, isDelta)
}

// Len reports how many generations the refinalize covers.
func (g Generations) Len() int { return len(g.ScopeIDs) }

// Args returns the generation set as statement arguments, in the order
// affectedPairs binds them.
func (g Generations) Args() []any {
	return []any{g.ScopeIDs, g.GenerationIDs}
}

// buildResetQuery renders one reset statement against a materialized generation
// set. The reset statements take no timestamp, so their arrays start at $1.
func buildResetQuery(template string, generations Generations) (string, []any) {
	return fmt.Sprintf(template, affectedPairs(1)), generations.Args()
}

// Counts reports how much dedup state one refinalize cleared. An operator
// running a recovery needs these to distinguish "the rebuild re-queued the
// scopes" from "the rebuild will actually rebuild the whole graph"; before this
// existed, the two were indistinguishable until the graph came back short.
type Counts struct {
	// ReducerWorkDeleted counts succeeded reducer work items removed so the
	// re-projection's enqueue can land them again.
	ReducerWorkDeleted int
	// SharedIntentsReopened counts completed shared projection intents whose
	// completed_at was cleared so the partition workers drain them again.
	SharedIntentsReopened int
	// ReadinessPhasesCleared counts graph projection phase rows deleted so the
	// readiness gates stop answering about a graph that was wiped.
	ReadinessPhasesCleared int
	// GenerationsRetired counts active relationship generations superseded so
	// the re-projection never consumes the prior wave's resolved rows as
	// current truth.
	GenerationsRetired int
	// SharedProjectionAcceptanceCleared counts acceptance rows deleted so the
	// repo_dependency lane cannot project edges for a refinalized generation
	// from its pre-wipe watermark. The re-projection's intent commits
	// re-advance acceptance.
	SharedProjectionAcceptanceCleared int
}

// ApplyPreRetirement clears the four pieces of dedup state that would otherwise make a
// rebuild-from-facts stop at source-local structure. It runs inside the caller's
// transaction so a refinalize either re-enqueues the projector work and reopens
// its downstream state together, or does neither.
//
// generations is the set the caller already materialized with
// AffectedGenerationsQuery, in the same transaction, before it enqueued the
// projector work. Passing it in rather than re-selecting it is the point: under
// READ COMMITTED a re-selection could pick up a generation the enqueue never saw.
//
// All four statements touch only state the fenced refinalize owns — terminal
// rows (succeeded work, completed intents, stale phases) plus the acceptance
// watermarks for the refinalized generations, which the drain and claim fence
// hold still while the reset runs — so no live lease is taken away and no
// claimed item can double-execute.
func ApplyPreRetirement(
	ctx context.Context,
	tx Execer,
	generations Generations,
) (Counts, error) {
	var counts Counts

	for _, step := range []struct {
		name     string
		template string
		target   *int
	}{
		{"delete succeeded reducer work", deleteSucceededReducerWorkTemplate, &counts.ReducerWorkDeleted},
		{"reopen shared projection intents", reopenSharedIntentsTemplate, &counts.SharedIntentsReopened},
		{"clear readiness phase state", clearReadinessPhaseStateTemplate, &counts.ReadinessPhasesCleared},
		{"clear shared projection acceptance", clearSharedProjectionAcceptanceTemplate, &counts.SharedProjectionAcceptanceCleared},
	} {
		query, args := buildResetQuery(step.template, generations)
		result, err := tx.ExecContext(ctx, query, args...)
		if err != nil {
			return Counts{}, fmt.Errorf("refinalize rebuild reset: %s: %w", step.name, err)
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return Counts{}, fmt.Errorf("refinalize rebuild reset: %s rows affected: %w", step.name, err)
		}
		*step.target = int(affected)
	}

	return counts, nil
}

// RetireResolutionGenerations supersedes active relationship generations after
// the caller has acquired the reducer claim fence. Keeping this final write
// separate minimizes the duration of the per-target-scope row locks.
func RetireResolutionGenerations(
	ctx context.Context,
	tx Execer,
	generations Generations,
) (int, error) {
	query, args := buildResetQuery(retireResolutionGenerationsTemplate, generations)
	result, err := tx.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, fmt.Errorf("refinalize rebuild reset: retire resolution generations: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("refinalize rebuild reset: retire resolution generations rows affected: %w", err)
	}
	return int(affected), nil
}
