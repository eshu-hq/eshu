// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/crossrepo"
	"github.com/eshu-hq/eshu/go/internal/reducer/sharedintent"
)

// replaceScriptDB is a scripted Beginner for the #12724 replace writer. Each
// Begin opens a fresh replaceScriptTx that answers the writer's statements
// from the script fields; anything unscripted reads as zero rows.
type replaceScriptDB struct {
	begins int
	txs    []*replaceScriptTx
	// claimantRows answers lockRepoDependencyReplaceClaimantSQL.
	claimantRows int
	// prunedUnit returns, per attempt, the unit the intent prune reports.
	prunedUnit func(attempt int) string
}

func (d *replaceScriptDB) Begin(context.Context) (db.Transaction, error) {
	d.begins++
	tx := &replaceScriptTx{db: d, attempt: d.begins}
	d.txs = append(d.txs, tx)
	return tx, nil
}

func (d *replaceScriptDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, errors.New("unexpected ExecContext outside the replace transaction")
}

func (d *replaceScriptDB) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return nil, errors.New("unexpected QueryContext outside the replace transaction")
}

type replaceScriptTx struct {
	db         *replaceScriptDB
	attempt    int
	statements []string
	committed  bool
}

func (tx *replaceScriptTx) ExecContext(_ context.Context, query string, _ ...any) (sql.Result, error) {
	tx.statements = append(tx.statements, query)
	return fakeResult{}, nil
}

func (tx *replaceScriptTx) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	tx.statements = append(tx.statements, query)
	switch query {
	case lockRepoDependencyReplaceClaimantSQL:
		rows := make([][]any, tx.db.claimantRows)
		for i := range rows {
			rows[i] = []any{"claimant"}
		}
		return &queueFakeRows{rows: rows}, nil
	case deleteRepoDependencyOrphanIntentsSQL:
		if tx.db.prunedUnit == nil {
			return &queueFakeRows{}, nil
		}
		return &queueFakeRows{rows: [][]any{{tx.db.prunedUnit(tx.attempt), "repo-target"}}}, nil
	}
	return &queueFakeRows{}, nil
}

func (tx *replaceScriptTx) Commit() error   { tx.committed = true; return nil }
func (tx *replaceScriptTx) Rollback() error { return nil }

// mutated reports whether the transaction sent any statement that writes a
// replace table (every statement but the advisory locks and the reads).
func (tx *replaceScriptTx) mutated() []string {
	var writes []string
	for _, stmt := range tx.statements {
		upper := strings.ToUpper(stmt)
		if strings.Contains(upper, "DELETE FROM") || strings.Contains(upper, "INSERT INTO") || strings.Contains(upper, "UPDATE ") {
			writes = append(writes, strings.TrimSpace(stmt)[:min(60, len(strings.TrimSpace(stmt)))])
		}
	}
	return writes
}

func replaceScriptRequest() crossrepo.RepoDependencyGenerationReplace {
	return crossrepo.RepoDependencyGenerationReplace{
		ScopeID:      "git:12724-unit",
		GenerationID: "gen-12724-unit",
		SourceRunID:  "repo_dependency:git:12724-unit",
		RetractRow: func(unit string) sharedintent.Row {
			return replaceScriptRow("retract-"+unit, unit)
		},
	}
}

// replaceScriptRow is one repo_dependency intent of replaceScriptRequest's
// generation for acceptance unit unit.
func replaceScriptRow(intentID, unit string) sharedintent.Row {
	return sharedintent.Row{
		IntentID: intentID, ProjectionDomain: reducercontract.DomainRepoDependency,
		ScopeID: "git:12724-unit", AcceptanceUnitID: unit, RepositoryID: unit,
		SourceRunID: "repo_dependency:git:12724-unit", GenerationID: "gen-12724-unit",
	}
}

// An expired or stolen reducer claim must stop the replace before any
// statement that deletes, inserts, or reopens a row (#12724 P1): the claimant
// lock runs after the advisory locks and before the first DML.
func TestReplaceRepoDependencyGenerationRejectsDeadClaimBeforeAnyWrite(t *testing.T) {
	t.Parallel()

	database := &replaceScriptDB{claimantRows: 0, prunedUnit: func(int) string { return "repo-a" }}
	writer := NewSharedIntentAcceptanceWriter(database)
	req := replaceScriptRequest()
	req.Claim = &crossrepo.RepoDependencyReplaceClaim{WorkItemID: "dm-1", ClaimedAt: time.Unix(1700000000, 0).UTC()}

	_, err := writer.ReplaceRepoDependencyGenerationIntents(context.Background(), req)
	if !errors.Is(err, reducercontract.ErrExecutionClaimRejected) {
		t.Fatalf("replace error = %v, want ErrExecutionClaimRejected", err)
	}
	if database.begins != 1 {
		t.Fatalf("begins = %d, want 1 (a claim rejection is not a widen retry)", database.begins)
	}
	tx := database.txs[0]
	if tx.committed {
		t.Fatal("rejected replace committed")
	}
	if writes := tx.mutated(); len(writes) != 0 {
		t.Fatalf("rejected replace sent writes %v, want none", writes)
	}
	sawClaimant := false
	for _, stmt := range tx.statements {
		if stmt == lockRepoDependencyReplaceClaimantSQL {
			sawClaimant = true
		}
	}
	if !sawClaimant {
		t.Fatal("replace never locked the claimant row")
	}
}

// A live claim lets the replace write, and the claimant lock comes after every
// advisory lock and before the first prune.
func TestReplaceRepoDependencyGenerationLocksClaimantAfterAdvisoryLocks(t *testing.T) {
	t.Parallel()

	database := &replaceScriptDB{claimantRows: 1}
	writer := NewSharedIntentAcceptanceWriter(database)
	req := replaceScriptRequest()
	req.RetractRows = []sharedintent.Row{replaceScriptRow("retract-repo-a", "repo-a")}
	req.Claim = &crossrepo.RepoDependencyReplaceClaim{WorkItemID: "dm-1", ClaimedAt: time.Unix(1700000000, 0).UTC()}

	if _, err := writer.ReplaceRepoDependencyGenerationIntents(context.Background(), req); err != nil {
		t.Fatalf("replace error = %v", err)
	}
	tx := database.txs[0]
	claimant, lastAdvisory, firstPrune := -1, -1, -1
	for i, stmt := range tx.statements {
		switch {
		case stmt == lockRepoDependencyReplaceClaimantSQL:
			claimant = i
		case strings.Contains(stmt, "pg_advisory_xact_lock"):
			lastAdvisory = i
		case stmt == deleteRepoDependencyOrphanIntentsSQL && firstPrune < 0:
			firstPrune = i
		}
	}
	if claimant < 0 || lastAdvisory < 0 || firstPrune < 0 {
		t.Fatalf("statement positions claimant=%d advisory=%d prune=%d, want all present", claimant, lastAdvisory, firstPrune)
	}
	if lastAdvisory > claimant || claimant > firstPrune {
		t.Fatalf("lock order advisory=%d claimant=%d prune=%d, want advisory < claimant < prune", lastAdvisory, claimant, firstPrune)
	}
	if !tx.committed {
		t.Fatal("replace with a live claim did not commit")
	}
}

// The widen-and-retry error must be retryable (#12724 P2): a replace that
// keeps finding an unlocked unit exhausts its attempts, and the reducer queue
// must retry the item instead of dead-lettering it on the first failure.
func TestReplaceRepoDependencyGenerationExhaustedWidenIsRetryable(t *testing.T) {
	t.Parallel()

	database := &replaceScriptDB{prunedUnit: func(attempt int) string { return fmt.Sprintf("repo-unlocked-%d", attempt) }}
	writer := NewSharedIntentAcceptanceWriter(database)

	_, err := writer.ReplaceRepoDependencyGenerationIntents(context.Background(), replaceScriptRequest())
	if err == nil {
		t.Fatal("replace error = nil, want exhausted widen")
	}
	if database.begins != repoDependencyReplaceAttempts {
		t.Fatalf("begins = %d, want %d", database.begins, repoDependencyReplaceAttempts)
	}
	if !errors.Is(err, errRepoDependencyReplaceWiden) {
		t.Fatalf("replace error = %v, want it to wrap errRepoDependencyReplaceWiden", err)
	}
	if !reducercontract.IsRetryable(err) {
		t.Fatalf("IsRetryable(%v) = false, want true", err)
	}
}

// A unit that lost a row must reopen its retract row; with neither a
// generation retract row nor a builder the replace fails closed instead of
// committing a prune that nothing retracts (#12724 P3).
func TestReplaceRepoDependencyGenerationFailsClosedWithoutRetractRow(t *testing.T) {
	t.Parallel()

	// The prune reports a unit the request's own write row locks, so the
	// replace passes the widen check and reaches the retract step.
	database := &replaceScriptDB{prunedUnit: func(int) string { return "repo-a" }}
	writer := NewSharedIntentAcceptanceWriter(database)
	req := replaceScriptRequest()
	req.RetractRow = nil
	req.Rows = []sharedintent.Row{replaceScriptRow("write-repo-a", "repo-a")}

	_, err := writer.ReplaceRepoDependencyGenerationIntents(context.Background(), req)
	if err == nil || !strings.Contains(err.Error(), "retract") {
		t.Fatalf("replace error = %v, want a fail-closed retract error", err)
	}
	if database.txs[0].committed {
		t.Fatal("replace without a retract row committed")
	}
}

// persistReplaceResolutionLive is the candidate and resolved write of a
// replace for a test double that forwards to a real store: production
// persists both inside the claim-fenced replace transaction (#12724). A nil
// store persists nothing.
func persistReplaceResolutionLive(
	ctx context.Context,
	store *RelationshipStore,
	req crossrepo.RepoDependencyGenerationReplace,
) (crossrepo.ResolvedUpsertResult, error) {
	if store == nil {
		return crossrepo.ResolvedUpsertResult{}, nil
	}
	if err := store.UpsertCandidates(ctx, req.GenerationID, req.Candidates); err != nil {
		return crossrepo.ResolvedUpsertResult{}, err
	}
	return store.UpsertResolved(ctx, req.GenerationID, req.Resolved)
}
