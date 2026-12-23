// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package retirement_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/retirement"
)

type purgeFakeResult struct {
	affected int64
	err      error
}

func (r purgeFakeResult) LastInsertId() (int64, error) { return 0, nil }
func (r purgeFakeResult) RowsAffected() (int64, error) { return r.affected, r.err }

type purgeFakeTx struct {
	fakeDB
	execQueries []string
	execArgs    [][]any
	execErr     error
	execResult  sql.Result
}

func (tx *purgeFakeTx) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	tx.execQueries = append(tx.execQueries, query)
	tx.execArgs = append(tx.execArgs, args)
	if tx.execErr != nil {
		return nil, tx.execErr
	}
	if tx.execResult != nil {
		return tx.execResult, nil
	}
	return purgeFakeResult{affected: 1}, nil
}

func (tx *purgeFakeTx) Commit() error   { return nil }
func (tx *purgeFakeTx) Rollback() error { return nil }

var _ db.Transaction = (*purgeFakeTx)(nil)

func TestDefaultPurgeTxTimeout(t *testing.T) {
	t.Parallel()
	if retirement.DefaultPurgeTxTimeout != 2*time.Minute {
		t.Fatalf("DefaultPurgeTxTimeout = %v, want 2m", retirement.DefaultPurgeTxTimeout)
	}
}

func TestClaimPurgeTombstone(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	tx := &purgeFakeTx{fakeDB: fakeDB{results: [][][]any{{{"rr_1", "repo-1", `{"shared_projection_intents":5}`}}}}}
	claim, err := retirement.ClaimPurgeTombstone(ctx, tx, "rr_1", "owner-a", 3)
	if err != nil {
		t.Fatalf("ClaimPurgeTombstone: %v", err)
	}
	if claim == nil || claim.RepoID != "repo-1" || claim.RowsDeleted["shared_projection_intents"] != 5 {
		t.Fatalf("claim = %+v, want repo-1 with prior ledger", claim)
	}
	if !strings.Contains(tx.queries[0], "FOR UPDATE") || !strings.Contains(tx.queries[0], "phase = 'purge'") {
		t.Fatalf("claim SQL missing lease/phase lock: %s", tx.queries[0])
	}

	// Blank ledger JSON succeeds with nil map.
	tx = &purgeFakeTx{fakeDB: fakeDB{results: [][][]any{{{"rr_1", "repo-1", "   "}}}}}
	claim, err = retirement.ClaimPurgeTombstone(ctx, tx, "rr_1", "owner-a", 3)
	if err != nil || claim == nil || claim.RepoID != "repo-1" || claim.RowsDeleted != nil {
		t.Fatalf("blank ledger claim = %+v, %v; want repo-1 nil ledger", claim, err)
	}

	// No row matched returns nil, nil so caller runs ProbeClaimedPurge.
	tx = &purgeFakeTx{}
	claim, err = retirement.ClaimPurgeTombstone(ctx, tx, "rr_1", "owner-a", 3)
	if err != nil || claim != nil {
		t.Fatalf("no-row claim = %+v, %v; want nil, nil", claim, err)
	}

	// Malformed ledger JSON fails closed.
	tx = &purgeFakeTx{fakeDB: fakeDB{results: [][][]any{{{"rr_1", "repo-1", "not-json"}}}}}
	if _, err := retirement.ClaimPurgeTombstone(ctx, tx, "rr_1", "owner-a", 3); err == nil {
		t.Fatal("malformed ledger accepted")
	}

	// Every driver error wraps the underlying cause.
	boom := errors.New("boom")
	for name, fake := range map[string]*purgeFakeTx{
		"query":      {fakeDB: fakeDB{queryErr: boom}},
		"empty-rows": {fakeDB: fakeDB{rowsErr: boom}},
		"scan-arity": {fakeDB: fakeDB{results: [][][]any{{{"only-one-col"}}}}},
		"after-scan": {fakeDB: fakeDB{results: [][][]any{{{"rr_1", "repo-1", `{}`}}}, rowsErr: boom}},
	} {
		_, err := retirement.ClaimPurgeTombstone(ctx, fake, "rr_1", "owner-a", 3)
		want := boom
		if name == "scan-arity" {
			want = errFakeScanArity
		}
		if !errors.Is(err, want) {
			t.Fatalf("%s: err = %v, want wrapped %v", name, err, want)
		}
	}
}

func TestProbeClaimedPurge(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	tx := &purgeFakeTx{fakeDB: fakeDB{results: [][][]any{{{"complete", "done", false}}}}}
	res, err := retirement.ProbeClaimedPurge(ctx, tx, "rr_1", "owner-a", 3)
	if err != nil || !res.Completed || !res.AlreadyComplete {
		t.Fatalf("complete/done = %+v, %v; want idempotent completion", res, err)
	}

	// Phase mismatch under held lease (including complete/purge).
	for _, row := range [][]any{{"running", "census", true}, {"complete", "purge", true}} {
		tx = &purgeFakeTx{fakeDB: fakeDB{results: [][][]any{{row}}}}
		_, err := retirement.ProbeClaimedPurge(ctx, tx, "rr_1", "owner-a", 3)
		if !errors.Is(err, retirement.ErrPhaseMismatch) || errors.Is(err, retirement.ErrLeaseLost) {
			t.Fatalf("row %v: err = %v, want ErrPhaseMismatch only", row, err)
		}
	}

	// Lost lease: running/purge without held lease, complete/purge without held lease, or no row.
	for name, results := range map[string][][][]any{
		"not-held":  {{{"running", "purge", false}}},
		"done-lost": {{{"running", "done", false}}},
		"missing":   nil,
	} {
		tx = &purgeFakeTx{fakeDB: fakeDB{results: results}}
		if _, err := retirement.ProbeClaimedPurge(ctx, tx, "rr_1", "owner-a", 3); !errors.Is(err, retirement.ErrLeaseLost) {
			t.Fatalf("%s: err = %v, want ErrLeaseLost", name, err)
		}
	}

	// Every driver error wraps the underlying cause.
	boom := errors.New("boom")
	for name, fake := range map[string]*purgeFakeTx{
		"query":      {fakeDB: fakeDB{queryErr: boom}},
		"empty-rows": {fakeDB: fakeDB{rowsErr: boom}},
		"scan-arity": {fakeDB: fakeDB{results: [][][]any{{{"only-one-col"}}}}},
		"after-scan": {fakeDB: fakeDB{results: [][][]any{{{"complete", "done", false}}}, rowsErr: boom}},
	} {
		_, err := retirement.ProbeClaimedPurge(ctx, fake, "rr_1", "owner-a", 3)
		want := boom
		if name == "scan-arity" {
			want = errFakeScanArity
		}
		if !errors.Is(err, want) {
			t.Fatalf("%s: err = %v, want wrapped %v", name, err, want)
		}
	}
}

func TestMergeLedgerAdditive(t *testing.T) {
	t.Parallel()
	prior := map[string]int64{"a": 2, "b": 1}
	purge := map[string]int64{"a": 3, "c": 5}
	merged := retirement.MergeLedgerAdditive(prior, purge)
	if merged["a"] != 5 || merged["b"] != 1 || merged["c"] != 5 {
		t.Fatalf("merged = %v, want summed union", merged)
	}
	if prior["a"] != 2 || purge["a"] != 3 {
		t.Fatalf("inputs mutated: prior=%v purge=%v", prior, purge)
	}
	if empty := retirement.MergeLedgerAdditive(nil, nil); len(empty) != 0 {
		t.Fatalf("empty = %v, want empty map", empty)
	}
}

func TestFinalizeClaimedTombstone(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	tx := &purgeFakeTx{}
	if err := retirement.FinalizeClaimedTombstone(ctx, tx, "rr_1", "owner-a", 3, map[string]int64{"a": 4}); err != nil {
		t.Fatalf("FinalizeClaimedTombstone: %v", err)
	}
	if len(tx.execQueries) != 1 || tx.execQueries[0] != retirement.PurgeFinalizeTombstoneSQL {
		t.Fatalf("exec queries = %v, want PurgeFinalizeTombstoneSQL", tx.execQueries)
	}
	var decoded map[string]int64
	if err := json.Unmarshal([]byte(tx.execArgs[0][3].(string)), &decoded); err != nil || decoded["a"] != 4 {
		t.Fatalf("ledger arg = %v (%v), want {a:4}", tx.execArgs[0][3], err)
	}

	// Non-1 rows affected means lease lost.
	for _, affected := range []int64{0, 2} {
		tx = &purgeFakeTx{execResult: purgeFakeResult{affected: affected}}
		if err := retirement.FinalizeClaimedTombstone(ctx, tx, "rr_1", "owner-a", 3, nil); !errors.Is(err, retirement.ErrLeaseLost) {
			t.Fatalf("affected=%d: err = %v, want ErrLeaseLost", affected, err)
		}
	}

	// Exec and RowsAffected errors wrap the cause.
	boom := errors.New("boom")
	tx = &purgeFakeTx{execErr: boom}
	if err := retirement.FinalizeClaimedTombstone(ctx, tx, "rr_1", "owner-a", 3, nil); !errors.Is(err, boom) {
		t.Fatalf("exec err = %v, want wrapped boom", err)
	}
	tx = &purgeFakeTx{execResult: purgeFakeResult{err: boom}}
	if err := retirement.FinalizeClaimedTombstone(ctx, tx, "rr_1", "owner-a", 3, nil); !errors.Is(err, boom) {
		t.Fatalf("rows affected err = %v, want wrapped boom", err)
	}
}

func TestResolvePurgeTxTimeoutAndMaxGenerations(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)

	if got, err := retirement.ResolvePurgeTxTimeout("rr_1", 0, time.Time{}, now); err != nil || got != retirement.DefaultPurgeTxTimeout {
		t.Fatalf("zero timeout = %v, %v; want %v", got, err, retirement.DefaultPurgeTxTimeout)
	}
	if got, err := retirement.ResolvePurgeTxTimeout("rr_1", -time.Second, time.Time{}, now); err != nil || got != retirement.DefaultPurgeTxTimeout {
		t.Fatalf("negative timeout = %v, %v; want %v", got, err, retirement.DefaultPurgeTxTimeout)
	}
	if got, err := retirement.ResolvePurgeTxTimeout("rr_1", time.Minute, now.Add(5*time.Minute), now); err != nil || got != time.Minute {
		t.Fatalf("requested shorter = %v, %v; want 1m", got, err)
	}
	if got, err := retirement.ResolvePurgeTxTimeout("rr_1", time.Minute, now.Add(30*time.Second), now); err != nil || got != 30*time.Second {
		t.Fatalf("lease shorter = %v, %v; want 30s", got, err)
	}
	for _, expired := range []time.Time{now, now.Add(-time.Second)} {
		if _, err := retirement.ResolvePurgeTxTimeout("rr_1", time.Minute, expired, now); !errors.Is(err, retirement.ErrLeaseLost) {
			t.Fatalf("expired %v: err = %v, want ErrLeaseLost", expired, err)
		}
	}

	if got, err := retirement.ResolvePurgeMaxGenerations("rr_1", 0, 100); err != nil || got != 100 {
		t.Fatalf("zero bound = %d, %v; want 100", got, err)
	}
	if got, err := retirement.ResolvePurgeMaxGenerations("rr_1", 25, 100); err != nil || got != 25 {
		t.Fatalf("explicit bound = %d, %v; want 25", got, err)
	}
	if _, err := retirement.ResolvePurgeMaxGenerations("rr_1", -1, 100); err == nil {
		t.Fatal("negative bound accepted")
	}
}
