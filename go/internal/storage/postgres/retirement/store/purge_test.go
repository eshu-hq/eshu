// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"go.opentelemetry.io/otel/metric/noop"

	pgfake "github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// stagePurgeScriptedDB stages the scripted happy-path purge: the fenced
// tombstone claim, the scope lock, an empty terminal gate, and zero grant
// pre-counts. The keyed deletes, the scope delete, and the tombstone
// completion run as execs.
func stagePurgeScriptedDB() (*fakeTransactionalDB, *fakeTx) {
	tx := &fakeTx{
		QueryResponses: []pgfake.Rows{
			// Tombstone claim (retirement_id, repo_id, scope_id, state, phase).
			{Data: [][]any{{"rr_purge01", "PARTITION:purge-repo", "purge-scope-main", "pending", "fenced"}}},
			// Scope lock (scope_id), marker scope plus one ref scope.
			{Data: [][]any{{"purge-scope-main"}, {"purge-scope-ref"}}},
			// Terminal gate: no pending or active generation remains.
			{Data: [][]any{}},
			// Sidecar prune generation listing (scope_id, generation_id).
			{Data: [][]any{{"purge-scope-main", "gen-1"}, {"purge-scope-ref", "gen-2"}}},
			// Cascade pre-counts (scope, repository, role-scope,
			// role-repository grants, service evidence snapshots).
			{Data: [][]any{{int64(1), int64(0), int64(2), int64(0), int64(3)}}},
		},
	}
	database := &fakeTransactionalDB{tx: tx}
	return database, tx
}

func purgeTestRequest() PurgeRequest {
	return PurgeRequest{RepoIDs: []string{"PARTITION:purge-repo"}}
}

// TestPurgeRetiredRunsDesignedStepOrder proves the narrowed purge issues the
// designed sequence: the fenced tombstone claim, the scope-row lock, the
// terminal-generation gate, the keyed leftover deletes, the grant
// pre-counts, exactly one scope-row delete, and the tombstone completion
// before commit. Contract A holds: no DETACH DELETE and no direct fact or
// generation delete may appear anywhere in the sequence; generations and
// their fact rows go only through the scope-row FK cascade.
func TestPurgeRetiredRunsDesignedStepOrder(t *testing.T) {
	t.Parallel()

	database, tx := stagePurgeScriptedDB()
	purger := NewRetirementPurger(database, database)
	// Wire real (noop) instruments so the step-order proof also covers
	// the operator counter emission path.
	inst, err := telemetry.NewInstruments(noop.NewMeterProvider().Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	purger.Instruments = inst
	result, err := purger.PurgeRetired(context.Background(), purgeTestRequest())
	if err != nil {
		t.Fatalf("PurgeRetired: %v", err)
	}
	if len(result.Completed) != 1 || result.Completed[0] != "PARTITION:purge-repo" {
		t.Fatalf("completed = %v, want [PARTITION:purge-repo]", result.Completed)
	}
	if len(result.Blocked) != 0 {
		t.Fatalf("blocked = %+v, want none", result.Blocked)
	}

	var stmts []string
	for _, q := range tx.Execs {
		stmts = append(stmts, q.Query)
	}
	for _, q := range tx.Queries {
		stmts = append(stmts, q.Query)
	}
	joined := strings.Join(stmts, "\n")

	for _, want := range []string{
		"FROM repository_retirements",
		"FOR UPDATE",
		"FOR NO KEY UPDATE",
		"FROM scope_generations",
		"DELETE FROM relationship_reference_candidate_keys",
		"DELETE FROM package_manifest_consumption_keys",
		"DELETE FROM package_registry_identity_keys",
		"DELETE FROM content_files",
		"DELETE FROM content_entities",
		"DELETE FROM content_file_references",
		"DELETE FROM repository_refs",
		"DELETE FROM repository_reindex_requests",
		"DELETE FROM repository_selection_observations",
		"DELETE FROM shared_projection_intents",
		"DELETE FROM shared_projection_unroutable_intents",
		"DELETE FROM collector_generation_dead_letters",
		"DELETE FROM supply_chain_impact_write_admission",
		"DELETE FROM supply_chain_impact_asset_dirty_triggers",
		"DELETE FROM reducer_readiness_waits",
		"DELETE FROM projection_decision_evidence",
		"DELETE FROM projection_decisions",
		"DELETE FROM crossplane_satisfied_by_redrive_state",
		"DELETE FROM crossplane_satisfied_by_redrive_target_ledger",
		"DELETE FROM service_materialization_generations",
		"DELETE FROM relationship_evidence_facts",
		"DELETE FROM relationship_candidates",
		"DELETE FROM code_function_fingerprint",
		"DELETE FROM code_fingerprint_band",
		"DELETE FROM content_file_ref_deltas",
		"DELETE FROM content_file_ref_delta_bases",
		"DELETE FROM function_summaries",
		"DELETE FROM function_sources",
		"DELETE FROM function_graph_ids",
		"DELETE FROM infra_resource_entities",
		"DELETE FROM infra_resource_entity_dirty_repos",
		"DELETE FROM config_artifact_paths",
		"DELETE FROM ingestion_scopes",
		"DELETE FROM supply_chain_impact_scope_pass_state",
		"DELETE FROM package_manifest_consumption_key_dirty_scopes",
		"DELETE FROM relationship_generations",
		"SET state = 'complete'",
		"phase = 'done'",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("purge sequence missing %q:\n%s", want, joined)
		}
	}
	for _, banned := range []string{
		"DETACH DELETE",
		"DELETE FROM fact_work_items",
		"DELETE FROM scope_generations",
		"DELETE FROM fact_records",
		"DELETE FROM code_taint_evidence_projected_node",
		"DELETE FROM code_interproc_projected_edge",
		"LOCK TABLE",
		"SET status = 'superseded'",
	} {
		if strings.Contains(joined, banned) {
			t.Fatalf("purge sequence must never contain %q:\n%s", banned, joined)
		}
	}
	// The key sidecar prune must run before the scope-row delete it
	// protects: an orphaned sidecar row would otherwise survive the
	// retirement.
	firstSidecar, scopeDelete := -1, -1
	for i, stmt := range stmts {
		if strings.Contains(stmt, "DELETE FROM relationship_reference_candidate_keys") && firstSidecar < 0 {
			firstSidecar = i
		}
		if strings.Contains(stmt, "DELETE FROM ingestion_scopes") {
			scopeDelete = i
		}
	}
	if firstSidecar < 0 || scopeDelete < 0 || firstSidecar > scopeDelete {
		t.Fatalf("sidecar prune (idx %d) must precede scope delete (idx %d):\n%s", firstSidecar, scopeDelete, joined)
	}
	// The #10794 pass-state delete must run after the scope delete and
	// before the tombstone completion: the impact writer holds the fact
	// insert's KEY SHARE on scope_generations before it upserts this row
	// last, so the purge keeps the same lock order. Placed before the
	// cascade it would form a lock cycle with an in-flight writer.
	passStateDelete, completeIdx := -1, -1
	for i, stmt := range stmts {
		if strings.Contains(stmt, "DELETE FROM supply_chain_impact_scope_pass_state") {
			passStateDelete = i
		}
		if strings.Contains(stmt, "SET state = 'complete'") {
			completeIdx = i
		}
	}
	if passStateDelete <= scopeDelete || passStateDelete >= completeIdx {
		t.Fatalf("pass-state delete (idx %d) must follow scope delete (idx %d) and precede tombstone completion (idx %d):\n%s",
			passStateDelete, scopeDelete, completeIdx, joined)
	}
	// The #10800 admission delete is the opposite case: the impact writer
	// upserts the admission row BEFORE its fact insert takes the KEY SHARE on
	// scope_generations (writer_retract.go: conflict-domain lock, admission,
	// fact insert). Deleting it after the scope cascade would hold the
	// generation row lock while waiting on an admission row an in-flight
	// writer holds and that writer waits on the generation: a lock cycle.
	// It must precede the scope delete, so both sides take the admission row
	// first and the generation row second.
	admissionDelete := -1
	for i, stmt := range stmts {
		if strings.Contains(stmt, "DELETE FROM supply_chain_impact_write_admission") {
			admissionDelete = i
		}
	}
	if admissionDelete < 0 || admissionDelete >= scopeDelete || admissionDelete >= completeIdx {
		t.Fatalf("write-admission delete (idx %d) must precede scope delete (idx %d) and tombstone completion (idx %d):\n%s",
			admissionDelete, scopeDelete, completeIdx, joined)
	}
	if !tx.Committed {
		t.Fatal("purge transaction committed = false, want true")
	}

	// The tombstone completion carries the deleted-row ledger: the grant
	// pre-counts must reach rows_deleted, or the tombstone would stay
	// silent about the cascade it reports.
	var completion string
	for _, q := range tx.Execs {
		if strings.Contains(q.Query, "SET state = 'complete'") {
			completion = q.Query
		}
	}
	if completion == "" {
		t.Fatal("purge sequence has no tombstone completion statement")
	}
	if !strings.Contains(completion, "rows_deleted") {
		t.Fatalf("tombstone completion carries no rows_deleted ledger:\n%s", completion)
	}
}

// TestPurgeRetiredExitsTerminalNotReached proves the terminal gate: a scope
// with a still-pending generation stops the purge before any delete, rolls
// back, records the terminal_not_reached exit with the read-back statuses,
// and emits the operator WARN carrying them.
func TestPurgeRetiredExitsTerminalNotReached(t *testing.T) {
	t.Parallel()

	var logs bytes.Buffer
	tx := &fakeTx{
		QueryResponses: []pgfake.Rows{
			{Data: [][]any{{"rr_purge02", "PARTITION:purge-stuck", "purge-stuck-main", "pending", "fenced"}}},
			{Data: [][]any{{"purge-stuck-main"}}},
			// Terminal gate readback: one pending generation remains.
			{Data: [][]any{{"pending", int64(1)}}},
		},
	}
	database := &fakeTransactionalDB{tx: tx}
	purger := NewRetirementPurger(database, database)
	purger.Options.Logger = slog.New(slog.NewTextHandler(&logs, nil))

	result, err := purger.PurgeRetired(context.Background(),
		PurgeRequest{RepoIDs: []string{"PARTITION:purge-stuck"}})
	if err != nil {
		t.Fatalf("PurgeRetired: %v", err)
	}
	if len(result.Completed) != 0 {
		t.Fatalf("completed = %v, want none", result.Completed)
	}
	if len(result.Blocked) != 1 {
		t.Fatalf("blocked = %+v, want one terminal_not_reached exit", result.Blocked)
	}
	blocked := result.Blocked[0]
	if blocked.Reason != PurgeReasonTerminalNotReached {
		t.Fatalf("reason = %q, want %q", blocked.Reason, PurgeReasonTerminalNotReached)
	}
	if !strings.Contains(blocked.Statuses, "pending") {
		t.Fatalf("statuses readback = %q, want the blocking pending status", blocked.Statuses)
	}
	if len(tx.Execs) != 0 {
		t.Fatalf("execs = %d, want 0 (the gate stops before any delete)", len(tx.Execs))
	}
	if tx.Committed {
		t.Fatal("purge transaction committed = true, want rollback on terminal_not_reached")
	}
	if !tx.RolledBack {
		t.Fatal("purge transaction rolledBack = false, want true on terminal_not_reached")
	}
	warned := logs.String()
	for _, want := range []string{"terminal_not_reached", "pending", "PARTITION:purge-stuck"} {
		if !strings.Contains(warned, want) {
			t.Fatalf("WARN log missing %q:\n%s", want, warned)
		}
	}
}

// TestPurgeRetiredScopeLockBusyRetries proves the NOWAIT scope lock: a
// lock-timeout on the scope rows records the scope_lock_busy exit without
// touching the tombstone, so a later run retries the same fenced row.
func TestPurgeRetiredScopeLockBusyRetries(t *testing.T) {
	t.Parallel()

	lockErr := &pgconn.PgError{Code: "55P03", Message: "could not obtain lock"}
	tx := &fakeTx{
		QueryResponses: []pgfake.Rows{
			{Data: [][]any{{"rr_purge03", "PARTITION:purge-busy", "purge-busy-main", "pending", "fenced"}}},
			{FailWith: lockErr},
		},
	}
	database := &fakeTransactionalDB{tx: tx}
	purger := NewRetirementPurger(database, database)

	result, err := purger.PurgeRetired(context.Background(),
		PurgeRequest{RepoIDs: []string{"PARTITION:purge-busy"}})
	if err != nil {
		t.Fatalf("PurgeRetired: %v", err)
	}
	if len(result.Blocked) != 1 || result.Blocked[0].Reason != PurgeReasonScopeLockBusy {
		t.Fatalf("blocked = %+v, want one scope_lock_busy exit", result.Blocked)
	}
	if len(tx.Execs) != 0 {
		t.Fatalf("execs = %d, want 0 (busy exits before any delete)", len(tx.Execs))
	}
	if tx.Committed {
		t.Fatal("purge transaction committed = true, want rollback on scope_lock_busy")
	}
}

// TestPurgeRetiredScopeLockBusyFromRowIteration proves the same busy exit
// when the NOWAIT failure surfaces through row iteration instead of the
// query call: the ordered lock streams the unheld scopes first, so the
// driver reports 55P03 from Rows.Err after yielding a row (#10054).
func TestPurgeRetiredScopeLockBusyFromRowIteration(t *testing.T) {
	t.Parallel()

	lockErr := &pgconn.PgError{Code: "55P03", Message: "could not obtain lock"}
	tx := &fakeTx{
		QueryResponses: []pgfake.Rows{
			{Data: [][]any{{"rr_purge05", "PARTITION:purge-busy-rows", "purge-busy-rows-main", "pending", "fenced"}}},
			{Data: [][]any{{"git-scope:purge-busy-rows"}}, IterErr: lockErr},
		},
	}
	database := &fakeTransactionalDB{tx: tx}
	purger := NewRetirementPurger(database, database)

	result, err := purger.PurgeRetired(context.Background(),
		PurgeRequest{RepoIDs: []string{"PARTITION:purge-busy-rows"}})
	if err != nil {
		t.Fatalf("PurgeRetired: %v", err)
	}
	if len(result.Blocked) != 1 || result.Blocked[0].Reason != PurgeReasonScopeLockBusy {
		t.Fatalf("blocked = %+v, want one scope_lock_busy exit", result.Blocked)
	}
	if len(tx.Execs) != 0 {
		t.Fatalf("execs = %d, want 0 (busy exits before any delete)", len(tx.Execs))
	}
	if tx.Committed {
		t.Fatal("purge transaction committed = true, want rollback on scope_lock_busy")
	}
}

// TestPurgeRetiredCompleteIsNoop proves crash-restart idempotency: a
// tombstone that already reached complete reports completed without issuing
// any delete, so a retry after a commit-crash cannot double-count the
// operator counter.
func TestPurgeRetiredCompleteIsNoop(t *testing.T) {
	t.Parallel()

	tx := &fakeTx{
		QueryResponses: []pgfake.Rows{
			{Data: [][]any{{"rr_purge04", "PARTITION:purge-done", "purge-done-main", "complete", "done"}}},
		},
	}
	database := &fakeTransactionalDB{tx: tx}
	purger := NewRetirementPurger(database, database)

	result, err := purger.PurgeRetired(context.Background(),
		PurgeRequest{RepoIDs: []string{"PARTITION:purge-done"}})
	if err != nil {
		t.Fatalf("PurgeRetired: %v", err)
	}
	if len(result.Completed) != 1 || result.Completed[0] != "PARTITION:purge-done" {
		t.Fatalf("completed = %v, want [PARTITION:purge-done]", result.Completed)
	}
	if len(tx.Execs) != 0 {
		t.Fatalf("execs = %d, want 0 (complete is a no-op)", len(tx.Execs))
	}
	if len(tx.Queries) != 1 {
		t.Fatalf("queries = %d, want exactly the tombstone claim", len(tx.Queries))
	}
}

// TestPurgeRetiredValidatesRequest proves the request shape: an empty
// request and a duplicate repository both fail before Begin, so no
// tombstone row is ever locked for a malformed request.
func TestPurgeRetiredValidatesRequest(t *testing.T) {
	t.Parallel()

	for _, req := range []PurgeRequest{
		{},
		{RepoIDs: []string{"PARTITION:dup", "PARTITION:dup"}},
		{RepoIDs: []string{"  "}},
	} {
		tx := &fakeTx{}
		database := &fakeTransactionalDB{tx: tx}
		purger := NewRetirementPurger(database, database)
		if _, err := purger.PurgeRetired(context.Background(), req); err == nil {
			t.Fatalf("PurgeRetired(%v) succeeded, want a validation error", req)
		}
		if database.beginCalls != 0 {
			t.Fatalf("begin calls = %d, want 0 (refused before any lock)", database.beginCalls)
		}
	}
}

// TestPurgeRetiredRefusesUnfencedTombstone proves the runner order: a
// tombstone that is open but not pending/fenced fails the purge instead of
// deleting scopes under a runner phase the purge does not own.
func TestPurgeRetiredRefusesUnfencedTombstone(t *testing.T) {
	t.Parallel()

	tx := &fakeTx{
		QueryResponses: []pgfake.Rows{
			{Data: [][]any{{"rr_purge05", "PARTITION:purge-early", "purge-early-main", "repairing_graph", "graph_retract"}}},
		},
	}
	database := &fakeTransactionalDB{tx: tx}
	purger := NewRetirementPurger(database, database)

	_, err := purger.PurgeRetired(context.Background(),
		PurgeRequest{RepoIDs: []string{"PARTITION:purge-early"}})
	if err == nil {
		t.Fatal("PurgeRetired on a graph_retract tombstone succeeded, want an order error")
	}
	if !strings.Contains(err.Error(), "graph_retract") {
		t.Fatalf("error = %v, want the owning phase named", err)
	}
	if len(tx.Execs) != 0 {
		t.Fatalf("execs = %d, want 0 (wrong-phase exits before any delete)", len(tx.Execs))
	}
	if tx.Committed {
		t.Fatal("purge transaction committed = true, want rollback on wrong-phase")
	}
}

// TestRecordRetirementPurgedNilSafe proves the counter record path tolerates
// a nil instrument handle, so unit fakes without telemetry never panic.
func TestRecordRetirementPurgedNilSafe(t *testing.T) {
	t.Parallel()

	recordRetirementPurged(context.Background(), nil)
}

// TestPurgeRefusalsAreSentinelMapped proves the unfenced and wrong-phase
// purge exits carry matchable sentinels, so callers classify refusals with
// errors.Is and never read error text; both exits roll back.
func TestPurgeRefusalsAreSentinelMapped(t *testing.T) {
	t.Parallel()

	unfencedTx := &fakeTx{QueryResponses: []pgfake.Rows{{Data: [][]any{}}}}
	unfencedDB := &fakeTransactionalDB{tx: unfencedTx}
	_, err := NewRetirementPurger(unfencedDB, unfencedDB).PurgeRetired(context.Background(),
		PurgeRequest{RepoIDs: []string{"PARTITION:never-fenced"}})
	if !errors.Is(err, ErrRetirementNoOpenTombstone) {
		t.Fatalf("unfenced purge error = %v, want ErrRetirementNoOpenTombstone", err)
	}
	if unfencedTx.Committed {
		t.Fatal("unfenced purge transaction committed = true, want rollback on refusal")
	}

	phaseTx := &fakeTx{QueryResponses: []pgfake.Rows{
		{Data: [][]any{{"rr_phase01", "PARTITION:early", "early-main", "running", "purge"}}},
	}}
	phaseDB := &fakeTransactionalDB{tx: phaseTx}
	_, err = NewRetirementPurger(phaseDB, phaseDB).PurgeRetired(context.Background(),
		PurgeRequest{RepoIDs: []string{"PARTITION:early"}})
	if !errors.Is(err, ErrRetirementTombstoneNotFenced) {
		t.Fatalf("wrong-phase purge error = %v, want ErrRetirementTombstoneNotFenced", err)
	}
	if phaseTx.Committed {
		t.Fatal("wrong-phase purge transaction committed = true, want rollback on refusal")
	}
}
