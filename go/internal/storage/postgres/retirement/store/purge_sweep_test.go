// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	pgfake "github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
	pgretirement "github.com/eshu-hq/eshu/go/internal/storage/postgres/retirement"
)

type commitErrTx struct {
	*fakeTx
	commitErr error
}

func (c *commitErrTx) Commit() error {
	if c.commitErr != nil {
		return c.commitErr
	}
	return c.fakeTx.Commit()
}

type commitErrDB struct {
	tx *commitErrTx
}

func (d *commitErrDB) Begin(context.Context) (db.Transaction, error) { return d.tx, nil }
func (d *commitErrDB) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return nil, errors.New("unexpected outer query")
}

// purgeExecOrder runs the scripted purge and returns the executed statements
// in the order the transaction received them (execs only: every leftover
// delete, the advisory locks and the scope delete are execs, so the index is
// chronological).
func purgeExecOrder(t *testing.T) ([]string, []pgfake.ExecCall) {
	t.Helper()
	database, tx := stagePurgeScriptedDB()
	purger := NewRetirementPurger(database, database)
	if _, err := purger.PurgeRetired(context.Background(), purgeTestRequest()); err != nil {
		t.Fatalf("PurgeRetired: %v", err)
	}
	order := make([]string, 0, len(tx.Execs))
	for _, call := range tx.Execs {
		// The advisory-lock key is an argument, so the argument text joins the
		// statement the assertions search.
		order = append(order, call.Query+" "+fmt.Sprint(call.Args...))
	}
	return order, tx.Execs
}

func purgeIndexOf(order []string, fragment string) int {
	for i, stmt := range order {
		if strings.Contains(stmt, fragment) {
			return i
		}
	}
	return -1
}

// TestPurgeRetiredOrdersTheCensus2eStatements pins the position of each #10820
// statement whose order is load-bearing. Each assertion names the reason, and
// the live tests prove the consequence against real PostgreSQL.
func TestPurgeRetiredOrdersTheCensus2eStatements(t *testing.T) {
	t.Parallel()

	order, _ := purgeExecOrder(t)
	at := func(fragment string) int {
		t.Helper()
		idx := purgeIndexOf(order, fragment)
		if idx < 0 {
			t.Fatalf("purge never issued %q:\n%s", fragment, strings.Join(order, "\n"))
		}
		return idx
	}
	contentFiles := at("DELETE FROM content_files")
	contentEntities := at("DELETE FROM content_entities")
	scopeDelete := at("DELETE FROM ingestion_scopes")
	completion := at("SET state = 'complete'")

	// The derive advisory locks come before any content row is touched, in
	// retention's order: lock, then content rows.
	infraLock := at("infra_resource_entities:")
	configLock := at("config_artifact_paths:")
	if infraLock >= contentFiles || configLock >= contentFiles {
		t.Errorf("advisory locks (infra %d, config %d) must precede the first content delete (%d)", infraLock, configLock, contentFiles)
	}
	// The content_entities delete re-marks the repository dirty through the
	// migration 109 row trigger, so the mark is cleared after it.
	if dirtyRepos := at("DELETE FROM infra_resource_entity_dirty_repos"); dirtyRepos <= contentEntities {
		t.Errorf("infra dirty-mark delete (%d) must follow the content_entities delete (%d)", dirtyRepos, contentEntities)
	}
	// The consumption dirty-scope mark is cleared after the cascade whose
	// fact_records trigger can write it (defensive: the sidecar prune's session
	// marker suppresses it today, so no live mutant separates the two orders).
	// relationship_generations goes after the cascade because the writer locks
	// its work row first and the cascade has locked the work rows by then; a
	// live probe turns red when it moves.
	for _, fragment := range []string{
		"DELETE FROM package_manifest_consumption_key_dirty_scopes",
		"DELETE FROM relationship_generations",
	} {
		if idx := at(fragment); idx <= scopeDelete || idx >= completion {
			t.Errorf("%s (idx %d) must follow the scope delete (%d) and precede the completion (%d)", fragment, idx, scopeDelete, completion)
		}
	}
	// The relationship tables read relationship_generations for their
	// generation ids, so they delete first; they delete by generation id
	// while scope_generations still exists.
	generations := at("DELETE FROM relationship_generations")
	for _, fragment := range []string{
		"DELETE FROM relationship_evidence_facts",
		"DELETE FROM relationship_candidates",
	} {
		if idx := at(fragment); idx >= scopeDelete || idx >= generations {
			t.Errorf("%s (idx %d) must precede the scope delete (%d) and the generation map delete (%d)", fragment, idx, scopeDelete, generations)
		}
	}
	// Evidence before its parent decision rows.
	if at("DELETE FROM projection_decision_evidence") >= at("DELETE FROM projection_decisions") {
		t.Error("projection_decision_evidence must delete before its projection_decisions parent")
	}
	// Every other #10820 leftover sits in the sweep before the cascade.
	for _, fragment := range []string{
		"DELETE FROM reducer_readiness_waits",
		"DELETE FROM reducer_waiting_items",
		"DELETE FROM crossplane_satisfied_by_redrive_state",
		"DELETE FROM crossplane_satisfied_by_redrive_target_ledger",
		"DELETE FROM service_materialization_generations",
		"DELETE FROM code_function_fingerprint",
		"DELETE FROM code_fingerprint_band",
		"DELETE FROM content_file_ref_deltas",
		"DELETE FROM content_file_ref_delta_bases",
		"DELETE FROM function_summaries",
		"DELETE FROM function_sources",
		"DELETE FROM function_graph_ids",
		"DELETE FROM repository_content_coverage_summaries",
		"DELETE FROM infra_resource_entities",
		"DELETE FROM config_artifact_paths",
	} {
		if idx := at(fragment); idx >= scopeDelete {
			t.Errorf("%s (idx %d) must precede the scope delete (%d)", fragment, idx, scopeDelete)
		}
	}
}

// TestPurgeRetiredLedgerReportsTheCensus2eTables pins that the tombstone
// ledger carries a count for every #10820 table (the scripted rows affected is
// zero, so the key must still be present) and the snapshot pre-count.
func TestPurgeRetiredLedgerReportsTheCensus2eTables(t *testing.T) {
	t.Parallel()

	_, execs := purgeExecOrder(t)
	var ledgerJSON string
	for _, call := range execs {
		if strings.Contains(call.Query, "SET state = 'complete'") {
			ledgerJSON, _ = call.Args[1].(string)
		}
	}
	var ledger map[string]int64
	if err := json.Unmarshal([]byte(ledgerJSON), &ledger); err != nil {
		t.Fatalf("decode ledger %q: %v", ledgerJSON, err)
	}
	for _, table := range []string{
		"reducer_readiness_waits", "reducer_waiting_items", "projection_decisions", "projection_decision_evidence",
		"crossplane_satisfied_by_redrive_state", "crossplane_satisfied_by_redrive_target_ledger",
		"relationship_generations", "relationship_evidence_facts", "relationship_candidates",
		"service_materialization_generations", "service_evidence_snapshots",
		"config_artifact_paths", "content_file_ref_deltas", "content_file_ref_delta_bases",
		"code_function_fingerprint", "code_fingerprint_band", "function_summaries", "function_sources",
		"function_graph_ids", "infra_resource_entities", "infra_resource_entity_dirty_repos",
		"package_manifest_consumption_key_dirty_scopes",
	} {
		if _, ok := ledger[table]; !ok {
			t.Errorf("ledger has no %s count (full ledger %v)", table, ledger)
		}
	}
	if ledger["service_evidence_snapshots"] != 3 {
		t.Errorf("service_evidence_snapshots = %d, want the staged pre-count 3", ledger["service_evidence_snapshots"])
	}
}

// TestPurgeRetiredLogsTheDeriveLockWait pins the operator signal for the
// advisory-lock wait the purge added (#10820): the lock wait is unbounded and
// holds the scope lock, so the completion log carries its duration.
func TestPurgeRetiredLogsTheDeriveLockWait(t *testing.T) {
	t.Parallel()

	var logs bytes.Buffer
	database, _ := stagePurgeScriptedDB()
	purger := NewRetirementPurger(database, database)
	purger.Options.Logger = slog.New(slog.NewTextHandler(&logs, nil))
	if _, err := purger.PurgeRetired(context.Background(), purgeTestRequest()); err != nil {
		t.Fatalf("PurgeRetired: %v", err)
	}
	for _, field := range []string{"derive_lock_wait_ms=", "purge_duration_ms="} {
		if !strings.Contains(logs.String(), field) {
			t.Fatalf("completion log has no %s field:\n%s", field, logs.String())
		}
	}
}

// stageClaimedPurgeScriptedDB stages the scripted claimed purge: the
// lease-guarded tombstone claim (with the prior stages' rows_deleted
// ledger), then the same scope lock, terminal gate, grant pre-counts,
// and generation listing as the legacy purge script.
func stageClaimedPurgeScriptedDB(priorLedger string) (*fakeTransactionalDB, *fakeTx) {
	tx := &fakeTx{
		QueryResponses: []pgfake.Rows{
			{Data: [][]any{{"rr_purge01", "PARTITION:purge-repo", priorLedger}}},
			{Data: [][]any{{"purge-scope-main"}, {"purge-scope-ref"}}},
			{Data: [][]any{}},
			{Data: [][]any{{"purge-scope-main", "gen-1"}, {"purge-scope-ref", "gen-2"}}},
			{Data: [][]any{{int64(1), int64(0), int64(2), int64(0), int64(3)}}},
		},
	}
	return &fakeTransactionalDB{tx: tx}, tx
}

func claimedPurgeTestRequest() ClaimedPurgeRequest {
	return ClaimedPurgeRequest{RetirementID: "rr_purge01", LeaseOwner: "owner-a", LeaseEpoch: 3}
}

func TestPurgeClaimedRetirementCompletesPrunesAndMerges(t *testing.T) {
	t.Parallel()
	prior := `{"shared_projection_intents":7,"shared_projection_unroutable_intents":2,"g5_canonical":4,"parameter_retract_skipped":1}`
	database, tx := stageClaimedPurgeScriptedDB(prior)
	purger := NewRetirementPurger(database, database)
	result, err := purger.PurgeClaimedRetirement(context.Background(), claimedPurgeTestRequest())
	if err != nil {
		t.Fatalf("PurgeClaimedRetirement: %v", err)
	}
	if !result.Completed || result.AlreadyComplete || result.Blocked != nil {
		t.Fatalf("result = %+v, want a fresh completion", result)
	}
	if result.RepoID != "PARTITION:purge-repo" || result.GenerationsPurged != 2 {
		t.Fatalf("result = %+v, want the claimed repo and 2 generations", result)
	}
	if !tx.Committed || tx.RolledBack {
		t.Fatalf("committed=%v rolledBack=%v, want one commit", tx.Committed, tx.RolledBack)
	}
	// Additive merge: the scripted shared-intent delete recounts 1, so
	// the barrier's 7 must sum to 8, never be overwritten; keys the purge
	// does not recount survive verbatim.
	if result.RowsDeleted["shared_projection_intents"] != 8 {
		t.Fatalf("shared_projection_intents = %d, want 7+1 additive merge", result.RowsDeleted["shared_projection_intents"])
	}
	if result.RowsDeleted["parameter_retract_skipped"] != 1 || result.RowsDeleted["g5_canonical"] != 4 {
		t.Fatalf("prior graph-stage counts lost: %v", result.RowsDeleted)
	}
	if result.RowsDeleted["code_taint_evidence_projected_node"] != 1 || result.RowsDeleted["code_interproc_projected_edge"] != 1 {
		t.Fatalf("ledger prune counts missing: %v", result.RowsDeleted)
	}
	var stmts []string
	for _, q := range tx.Execs {
		stmts = append(stmts, q.Query)
	}
	joined := strings.Join(stmts, "\n")
	for _, want := range []string{
		"DELETE FROM code_taint_evidence_projected_node",
		"evidence_source = 'reducer/code-taint'",
		"DELETE FROM code_interproc_projected_edge",
		"evidence_source = 'reducer/code-interproc'",
		"SET state = 'complete', phase = 'done'",
		"lease_owner = NULL",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("claimed purge sequence missing %q:\n%s", want, joined)
		}
	}
	for _, banned := range []string{
		"DELETE FROM projected_source_edge",
		"reducer/code-value-flow' AND scope_id",
	} {
		if strings.Contains(joined, banned) {
			t.Fatalf("claimed purge must never contain %q:\n%s", banned, joined)
		}
	}
	// The finalize carries the full lease guard and the merged ledger.
	finalize := tx.Execs[len(tx.Execs)-1]
	if !strings.Contains(finalize.Query, "claim_until > clock_timestamp()") ||
		!strings.Contains(finalize.Query, "phase = 'purge'") {
		t.Fatalf("finalize is not lease-guarded: %s", finalize.Query)
	}
	mergedJSON, _ := finalize.Args[3].(string)
	var merged map[string]int64
	if err := json.Unmarshal([]byte(mergedJSON), &merged); err != nil || merged["shared_projection_intents"] != 8 {
		t.Fatalf("finalize ledger = %q (%v), want the additive merge", mergedJSON, err)
	}
	// The claim itself is lease-guarded FOR UPDATE at phase purge.
	if claim := tx.Queries[0].Query; !strings.Contains(claim, "FOR UPDATE") ||
		!strings.Contains(claim, "lease_epoch = $3") || !strings.Contains(claim, "phase = 'purge'") {
		t.Fatalf("claim is not the lease-guarded lock: %s", claim)
	}
}

func TestPurgeClaimedRetirementBlockedAndBounds(t *testing.T) {
	t.Parallel()
	// Live generations report the terminal exit and commit nothing.
	database, tx := stageClaimedPurgeScriptedDB(`{}`)
	tx.QueryResponses[2] = pgfake.Rows{Data: [][]any{{"active", int64(1)}}}
	result, err := NewRetirementPurger(database, database).PurgeClaimedRetirement(context.Background(), claimedPurgeTestRequest())
	if err != nil {
		t.Fatalf("terminal: %v", err)
	}
	if result.Completed || result.Blocked == nil || result.Blocked.Reason != PurgeReasonTerminalNotReached ||
		result.Blocked.Statuses != "active:1" {
		t.Fatalf("result = %+v, want terminal_not_reached with the readback", result)
	}
	if tx.Committed {
		t.Fatal("terminal exit committed, want rollback")
	}
	// Over the generation bound exits blocked BEFORE any advisory lock or
	// leftover delete runs, rolling back with zero execs.
	database, tx = stageClaimedPurgeScriptedDB(`{}`)
	req := claimedPurgeTestRequest()
	req.MaxGenerations = 1
	result, err = NewRetirementPurger(database, database).PurgeClaimedRetirement(context.Background(), req)
	if err != nil {
		t.Fatalf("over-bound err = %v, want blocked result", err)
	}
	if result.Completed || result.Blocked == nil || result.Blocked.Reason != PurgeReasonGenerationCapExceeded ||
		!strings.Contains(result.Blocked.Detail, "exceed the single-transaction bound") {
		t.Fatalf("over-bound result = %+v, want %s blocked exit", result, PurgeReasonGenerationCapExceeded)
	}
	if tx.Committed || !tx.RolledBack {
		t.Fatalf("over-bound committed=%v rolledBack=%v, want rollback", tx.Committed, tx.RolledBack)
	}
	if len(tx.Execs) != 0 {
		t.Fatalf("over-bound purge executed %d statements before checking bound, want 0", len(tx.Execs))
	}
	// A finalize that loses the lease rolls every delete back.
	database, tx = stageClaimedPurgeScriptedDB(`{}`)
	tx.zeroRowExec = pgretirement.PurgeFinalizeTombstoneSQL
	if _, err := NewRetirementPurger(database, database).PurgeClaimedRetirement(context.Background(), claimedPurgeTestRequest()); !errors.Is(err, pgretirement.ErrLeaseLost) {
		t.Fatalf("finalize-lost err = %v, want ErrLeaseLost", err)
	}
	if tx.Committed || !tx.RolledBack {
		t.Fatalf("finalize-lost committed=%v rolledBack=%v, want rollback of every delete", tx.Committed, tx.RolledBack)
	}
}

func TestPurgeClaimedRetirementProbeClassifies(t *testing.T) {
	t.Parallel()
	probe := func(rows [][]any) (ClaimedPurgeResult, *fakeTx, error) {
		tx := &fakeTx{QueryResponses: []pgfake.Rows{{Data: [][]any{}}, {Data: rows}}}
		database := &fakeTransactionalDB{tx: tx}
		result, err := NewRetirementPurger(database, database).PurgeClaimedRetirement(context.Background(), claimedPurgeTestRequest())
		return result, tx, err
	}
	result, tx, err := probe([][]any{{"complete", "done", false}})
	if err != nil || !result.Completed || !result.AlreadyComplete || !tx.Committed || tx.RolledBack {
		t.Fatalf("complete probe = %+v, %v, committed=%v rolledBack=%v; want idempotent commit without rollback", result, err, tx.Committed, tx.RolledBack)
	}
	if _, _, err := probe([][]any{{"running", "census", true}}); !errors.Is(err, pgretirement.ErrPhaseMismatch) || errors.Is(err, pgretirement.ErrLeaseLost) {
		t.Fatalf("phase probe err = %v, want ErrPhaseMismatch only", err)
	}
	if _, _, err := probe([][]any{{"running", "purge", false}}); !errors.Is(err, pgretirement.ErrLeaseLost) {
		t.Fatalf("stale probe err = %v, want ErrLeaseLost", err)
	}
	if _, _, err := probe(nil); !errors.Is(err, pgretirement.ErrLeaseLost) {
		t.Fatalf("missing probe err = %v, want ErrLeaseLost", err)
	}
	if _, _, err := probe([][]any{{"complete", "purge", true}}); !errors.Is(err, pgretirement.ErrPhaseMismatch) {
		t.Fatalf("complete-not-done probe err = %v, want ErrPhaseMismatch under the held lease", err)
	}
}

func TestPurgeClaimedRetirementValidatesRequest(t *testing.T) {
	t.Parallel()
	database, _ := stageClaimedPurgeScriptedDB(`not-json`)
	if _, err := NewRetirementPurger(database, database).PurgeClaimedRetirement(context.Background(), claimedPurgeTestRequest()); err == nil {
		t.Fatal("malformed stored ledger accepted")
	}
	database, _ = stageClaimedPurgeScriptedDB(`{}`)
	purger := NewRetirementPurger(database, database)
	for name, mutate := range map[string]func(*ClaimedPurgeRequest){
		"blank id":    func(r *ClaimedPurgeRequest) { r.RetirementID = " " },
		"blank owner": func(r *ClaimedPurgeRequest) { r.LeaseOwner = "" },
		"negative":    func(r *ClaimedPurgeRequest) { r.MaxGenerations = -1 },
	} {
		req := claimedPurgeTestRequest()
		mutate(&req)
		if _, err := purger.PurgeClaimedRetirement(context.Background(), req); err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
	req := claimedPurgeTestRequest()
	req.ClaimUntil = time.Now().Add(-time.Second)
	if _, err := purger.PurgeClaimedRetirement(context.Background(), req); !errors.Is(err, pgretirement.ErrLeaseLost) {
		t.Fatalf("expired lease err = %v, want ErrLeaseLost", err)
	}
	if _, err := NewRetirementPurger(database, nil).PurgeClaimedRetirement(context.Background(), claimedPurgeTestRequest()); err == nil {
		t.Fatal("nil beginner accepted")
	}
	// Driver errors on begin, commit (probe & finalize), and post-census
	// ledger prunes must wrap their cause and roll back.
	boom := errors.New("pg down")
	beginFailDB := &fakeTransactionalDB{beginErr: boom}
	if _, err := NewRetirementPurger(beginFailDB, beginFailDB).PurgeClaimedRetirement(context.Background(), claimedPurgeTestRequest()); !errors.Is(err, boom) {
		t.Fatalf("begin err = %v, want wrapped boom", err)
	}
	probeCommitTx := &fakeTx{
		QueryResponses: []pgfake.Rows{{Data: [][]any{}}, {Data: [][]any{{"complete", "done", false}}}},
	}
	probeCommitDB := &commitErrDB{tx: &commitErrTx{fakeTx: probeCommitTx, commitErr: boom}}
	if _, err := NewRetirementPurger(probeCommitDB, probeCommitDB).PurgeClaimedRetirement(context.Background(), claimedPurgeTestRequest()); !errors.Is(err, boom) || !probeCommitTx.RolledBack {
		t.Fatalf("probe commit err = %v rolledBack=%v, want wrapped boom and rollback", err, probeCommitTx.RolledBack)
	}
	_, finalizeCommitTx := stageClaimedPurgeScriptedDB(`{}`)
	finalizeCommitDB := &commitErrDB{tx: &commitErrTx{fakeTx: finalizeCommitTx, commitErr: boom}}
	if _, err := NewRetirementPurger(finalizeCommitDB, finalizeCommitDB).PurgeClaimedRetirement(context.Background(), claimedPurgeTestRequest()); !errors.Is(err, boom) || !finalizeCommitTx.RolledBack {
		t.Fatalf("finalize commit err = %v rolledBack=%v, want wrapped boom and rollback", err, finalizeCommitTx.RolledBack)
	}
	// Post-census ledger prune errors wrap the cause and roll back.
	refDB, refTx := stageClaimedPurgeScriptedDB(`{}`)
	if _, err := NewRetirementPurger(refDB, refDB).PurgeClaimedRetirement(context.Background(), claimedPurgeTestRequest()); err != nil {
		t.Fatalf("reference purge: %v", err)
	}
	for _, fragment := range []string{"code_taint_evidence_projected_node", "code_interproc_projected_edge"} {
		idx := -1
		for i, call := range refTx.Execs {
			if strings.Contains(call.Query, fragment) {
				idx = i
				break
			}
		}
		if idx < 0 {
			t.Fatalf("missing %s exec", fragment)
		}
		errDB, errTx := stageClaimedPurgeScriptedDB(`{}`)
		errTx.ExecErrors = map[int]error{idx: boom}
		if _, err := NewRetirementPurger(errDB, errDB).PurgeClaimedRetirement(context.Background(), claimedPurgeTestRequest()); !errors.Is(err, boom) || errTx.Committed || !errTx.RolledBack {
			t.Fatalf("%s err = %v committed=%v rolledBack=%v, want wrapped boom and rollback", fragment, err, errTx.Committed, errTx.RolledBack)
		}
	}
}
