// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	factwrite "github.com/eshu-hq/eshu/go/internal/reducer/facts/write"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
)

// errGatedTxInnerWithoutSupportsMaintainer reports a gated test transaction
// whose inner transaction lost the C2 supports-maintainer surface the writer
// requires. Returning it from Begin (after rolling back) keeps a refused pass
// from parking the test at commitReached with the error swallowed in firstDone.
var errGatedTxInnerWithoutSupportsMaintainer = errors.New("gated supply chain impact transaction: inner transaction cannot maintain the supports table")

// TestSupplyChainImpactWriterSerializesOverlappingPassesLive proves the
// conflict-domain lock. Two passes for the same (scope, generation) overlap
// the worst way under Read Committed: pass 1 has upserted and retracted but
// not committed when pass 2 starts. Without a per-(scope, generation) lock,
// pass 2's retract cannot see pass 1's uncommitted rows, both commit, and the
// active set is the union of two different passes -- truth neither pass
// derived. With the lock, pass 2 waits for pass 1 to commit, its retract then
// sees pass 1's rows, and the final set is exactly pass 2's.
func TestSupplyChainImpactWriterSerializesOverlappingPassesLive(t *testing.T) {
	ctx, db := openReplaceSetLiveDB(t)
	replaceSetSeedSecondScope(t, ctx, db)

	commitGate := make(chan struct{})
	commitReached := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(commitGate) }) }
	// A failing assertion must not leave pass 1 parked mid-transaction
	// holding the lock the schema cleanup needs.
	t.Cleanup(release)
	gated := supplychaincore.PostgresSupplyChainImpactWriter{
		DB: gatedCommitBeginner{
			inner:   replaceSetWriter(db).DB,
			reached: commitReached,
			gate:    commitGate,
		},
		Now: func() time.Time { return replaceSetLiveNow },
	}
	plain := replaceSetWriter(db)

	firstDone := make(chan error, 1)
	go func() {
		_, err := gated.WriteSupplyChainImpactFindings(ctx,
			replaceSetWrite("intent:6831:overlap-1", replaceSetFinding("")))
		firstDone <- err
	}()
	<-commitReached

	// A pass for a DIFFERENT scope must not wait on this conflict domain.
	otherScope := replaceSetWrite("intent:6831:other-scope", replaceSetFinding(replaceSetLiveRepository))
	otherScope.ScopeID = replaceSetSecondScope
	otherScope.GenerationID = replaceSetSecondGeneration
	otherCtx, otherCancel := context.WithTimeout(ctx, 5*time.Second)
	defer otherCancel()
	if _, err := plain.WriteSupplyChainImpactFindings(otherCtx, otherScope); err != nil {
		t.Fatalf("other-scope pass blocked or failed while pass 1 held its lock: %v", err)
	}

	secondDone := make(chan error, 1)
	go func() {
		_, err := plain.WriteSupplyChainImpactFindings(ctx,
			replaceSetWrite("intent:6831:overlap-2", replaceSetFinding(replaceSetLiveRepository)))
		secondDone <- err
	}()
	select {
	case err := <-secondDone:
		t.Fatalf("pass 2 finished (err=%v) while pass 1 was uncommitted; the (scope, generation) lock is missing", err)
	case <-time.After(750 * time.Millisecond):
	}
	if waiting := replaceSetAdvisoryWaiters(t, ctx, db); waiting != 1 {
		t.Fatalf("ungranted advisory locks = %d, want 1 (pass 2 waiting on the conflict-domain lock)", waiting)
	}

	release()
	if err := <-firstDone; err != nil {
		t.Fatalf("pass 1: %v", err)
	}
	if err := <-secondDone; err != nil {
		t.Fatalf("pass 2: %v", err)
	}
	active := replaceSetActiveRepositories(t, ctx, db)
	if len(active) != 1 || active[0] != replaceSetLiveRepository {
		t.Fatalf("active repositories = %q, want exactly pass 2's anchored finding", active)
	}
}

// TestSupplyChainImpactWriterConcurrentPassesConvergeLive races many passes
// with different finding sets and different fencing tokens over one
// (scope, generation). No pass may deadlock or fail with anything but the
// retryable superseded error, and the surviving active set must be exactly the
// freshest pass's complete set: admissions are ordered by token, so a pass that
// commits after a fresher one is rejected whole, and whatever the commit order
// the last admitted pass is the one with the highest token (#7142). Before the
// fence the survivor was whichever pass happened to commit last.
func TestSupplyChainImpactWriterConcurrentPassesConvergeLive(t *testing.T) {
	ctx, db := openReplaceSetLiveDB(t)
	writer := replaceSetWriter(db)

	const workers, rounds = 8, 6
	findingSets := make([][]supplychaincore.SupplyChainImpactFinding, workers)
	expected := make([][]string, workers)
	for i := range findingSets {
		for j := 0; j <= i; j++ {
			repositoryID := fmt.Sprintf("repository:r_6831_w%d_%d", i, j)
			findingSets[i] = append(findingSets[i], replaceSetFinding(repositoryID))
			expected[i] = append(expected[i], repositoryID)
		}
		slices.Sort(expected[i])
	}

	for round := 0; round < rounds; round++ {
		// Fresh tokens each round, ordered by worker index: worker workers-1
		// is the freshest pass of the round.
		candidates := make([]supplychaincore.SupplyChainImpactWrite, workers)
		for i := range candidates {
			candidates[i] = replaceSetWrite(fmt.Sprintf("intent:6831:race-%d-%d", round, i), findingSets[i]...)
		}
		var wg sync.WaitGroup
		errs := make(chan error, workers)
		for i := range candidates {
			wg.Add(1)
			go func(write supplychaincore.SupplyChainImpactWrite) {
				defer wg.Done()
				if _, err := writer.WriteSupplyChainImpactFindings(ctx, write); err != nil {
					errs <- err
				}
			}(candidates[i])
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			var classified interface{ FailureClass() string }
			if !errors.As(err, &classified) || classified.FailureClass() != supplychaincore.SupplyChainImpactWriteSupersededFailureClass {
				t.Fatalf("round %d concurrent pass failed with something other than a superseded rejection: %v", round, err)
			}
		}
		active := replaceSetActiveRepositories(t, ctx, db)
		if !slices.Equal(expected[workers-1], active) {
			t.Fatalf("round %d active set %q, want exactly the freshest pass's set %q", round, active, expected[workers-1])
		}
	}
}

const (
	replaceSetSecondScope      = "scope:6831:replace-set:second"
	replaceSetSecondGeneration = "generation:6831:replace-set:second"
)

func replaceSetSeedSecondScope(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind,
  partition_key, observed_at, ingested_at, status, payload)
VALUES ($1, 'vulnerability_intelligence', 'synthetic', $1, 'synthetic', $1, $2, $2, 'active', '{}'::jsonb)`,
		replaceSetSecondScope, replaceSetLiveNow,
	); err != nil {
		t.Fatalf("seed second scope: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at,
  status, activated_at, payload)
VALUES ($1, $2, 'synthetic', $3, $3, 'active', $3, '{}'::jsonb)`,
		replaceSetSecondGeneration, replaceSetSecondScope, replaceSetLiveNow,
	); err != nil {
		t.Fatalf("seed second generation: %v", err)
	}
	if _, err := db.ExecContext(ctx,
		`UPDATE ingestion_scopes SET active_generation_id = $1 WHERE scope_id = $2`,
		replaceSetSecondGeneration, replaceSetSecondScope,
	); err != nil {
		t.Fatalf("activate second generation: %v", err)
	}
}

func replaceSetAdvisoryWaiters(t *testing.T, ctx context.Context, db *sql.DB) int {
	t.Helper()
	var count int
	if err := db.QueryRowContext(ctx,
		`SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND NOT granted`,
	).Scan(&count); err != nil {
		t.Fatalf("read pg_locks: %v", err)
	}
	return count
}

// gatedCommitBeginner wraps the production beginner so a test can hold one
// pass open between its last statement and its commit.
type gatedCommitBeginner struct {
	inner   supplychaincore.SupplyChainImpactBeginner
	reached chan<- struct{}
	gate    <-chan struct{}
}

func (b gatedCommitBeginner) BeginSupplyChainImpactTx(ctx context.Context) (supplychaincore.SupplyChainImpactTx, error) {
	tx, err := b.inner.BeginSupplyChainImpactTx(ctx)
	if err != nil {
		return nil, err
	}
	// The wrapper below embeds SupplyChainImpactTx, which hides the inner
	// transaction's C2 supports-maintainer surface from the writer's type
	// assertion
	// (reducer/supplychain/core/writer_supports.go: WriteSupplyChainImpactFindingRows
	// refuses a transaction without it). Fail fast here: a pass that lost
	// its maintainer returns errGatedTxInnerWithoutSupportsMaintainer on
	// firstDone instead of running unmaintained. (Main still waits on
	// commitReached first, so this unreachable path would end at the
	// go-test timeout rather than at the firstDone read after release.)
	if _, ok := tx.(supplychaincore.SupplyChainImpactSupportsMaintainer); !ok {
		_ = tx.Rollback()
		return nil, errGatedTxInnerWithoutSupportsMaintainer
	}
	return gatedCommitTx{SupplyChainImpactTx: tx, reached: b.reached, gate: b.gate}, nil
}

type gatedCommitTx struct {
	supplychaincore.SupplyChainImpactTx
	reached chan<- struct{}
	gate    <-chan struct{}
}

func (t gatedCommitTx) Commit() error {
	close(t.reached)
	<-t.gate
	return t.SupplyChainImpactTx.Commit()
}

// UpsertImpactSupportRows forwards the C2 supports-maintainer surface the
// writer requires. A WriteSupplyChainImpactFindingRows call type-asserts its
// transaction to SupplyChainImpactSupportsMaintainer; without these explicit
// forwards the embedded SupplyChainImpactTx interface hides the inner
// transaction's implementation and the pass is refused.
func (t gatedCommitTx) UpsertImpactSupportRows(ctx context.Context, rows []factwrite.VersionedRow) (supplychaincore.SupplyChainImpactSupportsWrite, error) {
	maintainer, ok := t.SupplyChainImpactTx.(supplychaincore.SupplyChainImpactSupportsMaintainer)
	if !ok {
		return supplychaincore.SupplyChainImpactSupportsWrite{}, errGatedTxInnerWithoutSupportsMaintainer
	}
	return maintainer.UpsertImpactSupportRows(ctx, rows)
}

// RecordRetractedImpactSupports forwards the retraction count to the inner
// transaction. BeginSupplyChainImpactTx already refused an inner transaction
// without the maintainer, so the fallback here is unreachable in practice.
func (t gatedCommitTx) RecordRetractedImpactSupports(ctx context.Context, rows int64) {
	if maintainer, ok := t.SupplyChainImpactTx.(supplychaincore.SupplyChainImpactSupportsMaintainer); ok {
		maintainer.RecordRetractedImpactSupports(ctx, rows)
	}
}
