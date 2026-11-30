// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation_test

import (
	"fmt"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/recovery"
	"github.com/eshu-hq/eshu/go/internal/scope"
)

// refinalizeSeed names the rows one refinalize fixture planted. Every
// fact_work_items row is on a refinalized generation, and none holds a live
// lease, so core's five-minute reducer drain never waits.
type refinalizeSeed struct {
	// active is a git-free active scope on the full generation activeGen.
	active, activeGen string
	// succeeded are the reducer rows the rebuild deletes; succeeded[0]
	// carries a fact_replay_events child that the delete cascades away.
	succeeded []string
	// dead and expired survive: a dead_letter reducer row and a claimed
	// reducer row whose lease has expired.
	dead, expired string
	// intents are completed shared projection intents the rebuild reopens.
	intents []string
	// gitDelta is a git default-branch scope whose active generation is a
	// delta: the rebuild writes its reindex watermark. plainDelta is a
	// non-git scope on a delta generation: reported, no watermark.
	gitDelta, plainDelta string
	// failed is a failed scope whose newest generation failed; the rebuild
	// re-projects it.
	failed string
	// noActive is an active scope with no active generation, and unknown
	// names no scope: both are skipped.
	noActive, unknown string
}

// scopes is the body scope list: every planted scope plus the unknown id.
func (s refinalizeSeed) scopes() []string {
	return []string{s.active, s.gitDelta, s.plainDelta, s.failed, s.noActive, s.unknown}
}

// planted is every planted scope id, for the admin state reads.
func (s refinalizeSeed) planted() []string {
	return []string{s.active, s.gitDelta, s.plainDelta, s.failed, s.noActive}
}

// The outcome one fresh refinalize of scopes() reports, and that the seed
// state then shows.
const (
	refinalizeEnqueued       = 4
	refinalizeReducerDeleted = 2
	refinalizeIntents        = 2
	refinalizePhases         = 1
	refinalizeRetired        = 1
	refinalizeAcceptance     = 2
	refinalizeSkipped        = 2
)

// seedRefinalize plants, under prefix p, the scopes refinalizeSeed names.
func (db *liveDatabase) seedRefinalize(t *testing.T, p string) refinalizeSeed {
	t.Helper()
	now := time.Now().UTC()
	past := now.Add(-time.Hour)
	s := refinalizeSeed{
		active: p + "-active", activeGen: p + "-active-gen",
		dead: p + "-dead", expired: p + "-expired",
		gitDelta: scope.GitRepositoryScopePrefix + p + "-repo", plainDelta: p + "-plain-delta",
		failed: p + "-failed", noActive: p + "-no-active", unknown: p + "-unknown",
	}
	addScope := func(id, status string) {
		db.exec(`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind,
    partition_key, observed_at, ingested_at, status, payload)
VALUES ($1, 'repository', 'git', $1, 'git', $1, $2, $2, $3, '{}'::jsonb)`, id, now, status)
	}
	addGeneration := func(scopeID, gen, status string, delta bool, at time.Time) {
		db.exec(`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, is_delta, payload)
VALUES ($1, $2, 'test', $3, $3, $4, $5, '{}'::jsonb)`, gen, scopeID, at, status, delta)
	}
	activate := func(scopeID, gen string) {
		db.exec(`UPDATE ingestion_scopes SET active_generation_id = $2 WHERE scope_id = $1`, scopeID, gen)
	}

	addScope(s.active, "active")
	addGeneration(s.active, s.activeGen, "active", false, now)
	activate(s.active, s.activeGen)
	for _, d := range []string{s.gitDelta, s.plainDelta} {
		addScope(d, "active")
		addGeneration(d, d+"-gen", "active", true, now)
		activate(d, d+"-gen")
	}
	addScope(s.failed, "failed")
	addGeneration(s.failed, s.failed+"-gen-old", "superseded", false, past)
	addGeneration(s.failed, s.failed+"-gen", "failed", false, now)
	addScope(s.noActive, "active")

	item := func(id, status string, claimUntil any) {
		db.exec(`INSERT INTO fact_work_items (work_item_id, scope_id, generation_id, stage, domain, conflict_key, status,
    attempt_count, lease_owner, claim_until, created_at, updated_at, payload)
VALUES ($1, $2, $3, 'reducer', 'workload_materialization', $1, $4, 1, 'w', $5, $6, $6, '{}'::jsonb)`,
			id, s.active, s.activeGen, status, claimUntil, past)
	}
	for i := range 2 {
		id := fmt.Sprintf("%s-succeeded-%d", p, i)
		item(id, "succeeded", nil)
		s.succeeded = append(s.succeeded, id)
	}
	db.exec(`INSERT INTO fact_replay_events (replay_event_id, work_item_id, scope_id, generation_id, created_at)
VALUES ($1, $2, $3, $4, $5)`, p+"-event", s.succeeded[0], s.active, s.activeGen, past)
	item(s.dead, "dead_letter", nil)
	item(s.expired, "claimed", past)

	for i := range 2 {
		unit := fmt.Sprintf("%s-unit-%d", p, i)
		run := fmt.Sprintf("%s-run-%d", p, i)
		id := fmt.Sprintf("%s-intent-%d", p, i)
		db.exec(`INSERT INTO shared_projection_intents (intent_id, projection_domain, partition_key, scope_id, acceptance_unit_id,
    repository_id, source_run_id, generation_id, payload, created_at, completed_at)
VALUES ($1, 'repo_dependency', 'p0', $2, $3, 'repo', $4, $5, '{}'::jsonb, $6, $7)`, id, s.active, unit, run, s.activeGen, past, now)
		db.exec(`INSERT INTO shared_projection_acceptance (scope_id, acceptance_unit_id, source_run_id, generation_id, accepted_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $5)`, s.active, unit, run, s.activeGen, now)
		s.intents = append(s.intents, id)
	}
	for _, keyspace := range []string{"code_entities", "cross_repo_evidence"} {
		db.exec(`INSERT INTO graph_projection_phase_state (scope_id, acceptance_unit_id, source_run_id, generation_id, keyspace,
    phase, committed_at, updated_at)
VALUES ($1, $2, $2, $3, $4, 'canonical_nodes_committed', $5, $5)`, s.active, p+"-unit-0", s.activeGen, keyspace, now)
	}
	db.exec(`INSERT INTO relationship_generations (generation_id, scope, status, created_at) VALUES ($1, $2, 'active', $3)`,
		s.activeGen, s.active, now)
	db.exec(`ANALYZE fact_work_items, ingestion_scopes, scope_generations, shared_projection_intents, shared_projection_acceptance,
    graph_projection_phase_state, relationship_generations, repository_reindex_requests, fact_replay_events`)
	return s
}

// refinalizeStateQuery renders every row a refinalize can touch for the
// scopes in $1, keyed by kind and id.
const refinalizeStateQuery = `
SELECT 'work:' || work_item_id, stage || '/' || status || '/' || attempt_count || '/' || coalesce(reopened_at::text, '-') || '/' || updated_at::text
FROM fact_work_items WHERE scope_id = ANY($1)
UNION ALL SELECT 'intent:' || intent_id, coalesce(completed_at::text, 'open') || '/' || coalesce(reopened_at::text, '-')
FROM shared_projection_intents WHERE scope_id = ANY($1)
UNION ALL SELECT 'phase:' || generation_id || '/' || keyspace, phase FROM graph_projection_phase_state WHERE scope_id = ANY($1)
UNION ALL SELECT 'acceptance:' || acceptance_unit_id, generation_id FROM shared_projection_acceptance WHERE scope_id = ANY($1)
UNION ALL SELECT 'relationship:' || generation_id, status FROM relationship_generations WHERE scope = ANY($1)
UNION ALL SELECT 'reindex:' || scope_id, requested_at::text FROM repository_reindex_requests WHERE scope_id = ANY($1)
UNION ALL SELECT 'event:' || replay_event_id, work_item_id FROM fact_replay_events WHERE scope_id = ANY($1)
UNION ALL SELECT 'scope:' || scope_id, status || '/' || coalesce(active_generation_id, '-') FROM ingestion_scopes WHERE scope_id = ANY($1)`

// refinalizeState reads the seed's rows as the admin.
func (db *liveDatabase) refinalizeState(t *testing.T, s refinalizeSeed) map[string]string {
	t.Helper()
	return db.statusMap(t, refinalizeStateQuery, s.planted())
}

// requireUnchanged fails unless the seed's rows equal before.
func requireUnchanged(t *testing.T, what string, db *liveDatabase, s refinalizeSeed, before map[string]string) {
	t.Helper()
	if after := db.refinalizeState(t, s); !maps.Equal(after, before) {
		t.Fatalf("%s changed the seed:\n got  %v\n want %v", what, after, before)
	}
}

// requireRefinalized fails unless the seed shows one committed refinalize:
// the succeeded rows and their cascade child gone, the survivors untouched,
// the intents open, one phase row and no acceptance row left, the
// relationship generation superseded, one projector row per covered scope,
// and a reindex watermark for the git delta scope only.
func requireRefinalized(t *testing.T, db *liveDatabase, s refinalizeSeed) {
	t.Helper()
	state := db.refinalizeState(t, s)
	for _, id := range s.succeeded {
		if v, ok := state["work:"+id]; ok {
			t.Fatalf("succeeded reducer row %s survived: %s", id, v)
		}
	}
	if v, ok := state["event:"+s.succeeded[0]]; ok {
		t.Fatalf("replay event of a deleted row survived: %s", v)
	}
	for id, want := range map[string]string{s.dead: "reducer/dead_letter/", s.expired: "reducer/claimed/"} {
		if v := state["work:"+id]; !strings.HasPrefix(v, want) {
			t.Fatalf("survivor %s = %q, want prefix %q", id, v, want)
		}
	}
	for _, id := range s.intents {
		if v := state["intent:"+id]; !strings.HasPrefix(v, "open/") {
			t.Fatalf("intent %s = %q, want reopened", id, v)
		}
	}
	if _, ok := state["phase:"+s.activeGen+"/cross_repo_evidence"]; !ok {
		t.Fatal("cross_repo_evidence phase row was deleted; the rebuild must spare it")
	}
	if _, ok := state["phase:"+s.activeGen+"/code_entities"]; ok {
		t.Fatal("code_entities phase row survived")
	}
	for k := range state {
		if strings.HasPrefix(k, "acceptance:") {
			t.Fatalf("acceptance row %s survived", k)
		}
	}
	if got := state["relationship:"+s.activeGen]; got != "superseded" {
		t.Fatalf("relationship generation = %q, want superseded", got)
	}
	projectors := map[string]string{
		s.active: s.activeGen, s.gitDelta: s.gitDelta + "-gen", s.plainDelta: s.plainDelta + "-gen", s.failed: s.failed + "-gen",
	}
	for scopeID, gen := range projectors {
		if v := state["work:refinalize_"+scopeID+"_"+gen]; !strings.HasPrefix(v, "projector/pending/0/") {
			t.Fatalf("projector row for %s = %q, want a pending projector row", scopeID, v)
		}
	}
	if _, ok := state["reindex:"+s.gitDelta]; !ok {
		t.Fatal("git delta scope has no reindex watermark")
	}
	if _, ok := state["reindex:"+s.plainDelta]; ok {
		t.Fatal("non-git delta scope got a reindex watermark")
	}
}

// requireRefinalizeReply checks a refinalize or recover-generations answer
// for a fresh run over scopes() (fresh) or a convergent re-run (!fresh).
func requireRefinalizeReply(t *testing.T, what string, r adminReply, fresh bool) {
	t.Helper()
	want := map[string]int{
		"enqueued": refinalizeEnqueued, "reducer_work_deleted": refinalizeReducerDeleted,
		"shared_intents_reopened": refinalizeIntents, "readiness_phases_cleared": refinalizePhases,
		"generations_retired": refinalizeRetired, "shared_projection_acceptance_cleared": refinalizeAcceptance,
	}
	if !fresh {
		want = map[string]int{"enqueued": refinalizeEnqueued}
		for _, k := range []string{
			"reducer_work_deleted", "shared_intents_reopened", "readiness_phases_cleared",
			"generations_retired", "shared_projection_acceptance_cleared",
		} {
			want[k] = 0
		}
	}
	for field, n := range want {
		if got := r.number(field); got != n {
			t.Fatalf("%s: %s = %d, want %d (%s)", what, field, got, n, r.raw)
		}
	}
	skipped, _ := r.body["skipped_scopes"].(map[string]any)
	byReason, _ := skipped["by_reason"].(map[string]any)
	if fmt.Sprint(byReason) != fmt.Sprint(map[string]any{
		recovery.SkipReasonNoActiveGeneration: 1.0, recovery.SkipReasonUnknownScope: 1.0,
	}) {
		t.Fatalf("%s: skipped_scopes = %v, want one no_active_generation and one unknown_scope", what, skipped)
	}
	delta, _ := r.body["delta_active_scopes"].(map[string]any)
	byOutcome, _ := delta["by_outcome"].(map[string]any)
	if fmt.Sprint(byOutcome) != fmt.Sprint(map[string]any{
		recovery.DeltaActiveOutcomeReindexRequested: 1.0, recovery.DeltaActiveOutcomeReindexUnsupported: 1.0,
	}) {
		t.Fatalf("%s: delta_active_scopes = %v, want one requested and one unsupported", what, delta)
	}
	written, _ := r.body["reindex_requests_written"].(map[string]any)
	if n, _ := written["count"].(float64); n != 1 {
		t.Fatalf("%s: reindex_requests_written = %v, want count 1", what, written)
	}
}

// refinalizeBody is the refinalize request for scopes.
func refinalizeBody(scopes []string) map[string]any {
	return map[string]any{"scope_ids": scopes}
}

// recoverBody is the recover-generations request for scopes and key.
func recoverBody(scopes []string, key string) map[string]any {
	return map[string]any{"scope_ids": scopes, "reason": "least-privilege proof", "idempotency_key": key}
}
