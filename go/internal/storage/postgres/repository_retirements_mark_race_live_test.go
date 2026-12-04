// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #7766 disposable PostgreSQL proof that concurrent tombstone marks of one repository never raise a unique violation: released together from a LOCK TABLE pulse, N same-key InsertPending calls and N same-key fence-marker transactions over many fresh repositories each return the one open row, N different-key calls open exactly one row and refuse the rest as already open, a conflict that leaves no open row (primary-key collision) fails retryably with nothing written, and a REPEATABLE READ marker that loses the race fails with SQLSTATE 40001 instead of a wrong answer
//eshu:readiness:env ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

const (
	// markRaceRepositories is how many fresh repositories each race proof
	// opens; every repository is one independent first-insert race.
	markRaceRepositories = 12
	// markRaceWriters is how many concurrent marks race on one repository.
	markRaceWriters = 8
)

// markRaceRequest builds the mark request one racing writer sends.
func markRaceRequest(repo string, writer int, key string) RetirementRequest {
	return RetirementRequest{
		RetirementID:       fmt.Sprintf("rr_%s_%02d", repo, writer),
		RepoID:             repo,
		ScopeID:            repo + "@main",
		ReasonCode:         RetirementReasonOperatorRetired,
		ReasonHash:         "sha256:race-reason",
		ActorClass:         "operator",
		ActorIDHash:        "sha256:race-actor",
		IdempotencyKeyHash: key,
	}
}

// raceMarks runs writers concurrently against one fresh repository. A
// LOCK TABLE pulse parks every writer on repository_retirements until all of
// them wait, then releases them together, so each round is a real
// first-insert race rather than a sequence of resumes.
func raceMarks(
	t *testing.T,
	ctx context.Context,
	database *sql.DB,
	writers int,
	mark func(int) (RetirementRecord, error),
) ([]RetirementRecord, []error) {
	t.Helper()
	pulse, err := database.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin lock pulse: %v", err)
	}
	defer func() { _ = pulse.Rollback() }()
	if _, err := pulse.ExecContext(ctx, `LOCK TABLE repository_retirements IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		t.Fatalf("lock pulse: %v", err)
	}
	records := make([]RetirementRecord, writers)
	errs := make([]error, writers)
	var wg sync.WaitGroup
	for i := range writers {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			records[i], errs[i] = mark(i)
		}(i)
	}
	waitForRetirementLockWaiters(t, ctx, database, writers)
	if err := pulse.Commit(); err != nil {
		t.Fatalf("release lock pulse: %v", err)
	}
	wg.Wait()
	return records, errs
}

// waitForRetirementLockWaiters blocks until want sessions wait on the
// repository_retirements table lock.
func waitForRetirementLockWaiters(t *testing.T, ctx context.Context, database *sql.DB, want int) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		var waiting int
		if err := database.QueryRowContext(ctx, `SELECT count(*) FROM pg_locks
			WHERE locktype = 'relation' AND relation = 'repository_retirements'::regclass AND NOT granted`).Scan(&waiting); err != nil {
			t.Fatalf("count lock waiters: %v", err)
		}
		if waiting >= want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("only %d of %d marks queued behind the lock pulse", waiting, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// openRetirementRows counts the repository's open tombstone rows.
func openRetirementRows(t *testing.T, ctx context.Context, database *sql.DB, repo string) int {
	t.Helper()
	var n int
	if err := database.QueryRowContext(ctx, `SELECT count(*) FROM repository_retirements
		WHERE repo_id = $1 AND readmitted_at IS NULL`, repo).Scan(&n); err != nil {
		t.Fatalf("count open rows of %s: %v", repo, err)
	}
	return n
}

// requireOneResumedRow fails unless every writer succeeded with the same
// open row and the repository holds exactly that one open row.
func requireOneResumedRow(t *testing.T, ctx context.Context, database *sql.DB, repo string, records []RetirementRecord, errs []error) {
	t.Helper()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("%s writer %d: %v (same-key marks must resume, never conflict)", repo, i, err)
		}
	}
	for i, rec := range records {
		if rec.RetirementID != records[0].RetirementID {
			t.Fatalf("%s writer %d got %s, writer 0 got %s: same key must return one row", repo, i, rec.RetirementID, records[0].RetirementID)
		}
		if rec.State != RetirementStatePending || rec.Phase != RetirementPhaseFenced {
			t.Fatalf("%s writer %d got %s/%s, want pending/fenced", repo, i, rec.State, rec.Phase)
		}
	}
	if n := openRetirementRows(t, ctx, database, repo); n != 1 {
		t.Fatalf("%s holds %d open rows, want 1", repo, n)
	}
}

// TestRetirementMarkConcurrentSameKeyLive is the regression for the false
// 409 (#7766): concurrent same-key InsertPending calls on a fresh repository
// must all return the one open row. Before the fix the losers raised 23505 on
// repository_retirements_open_repo_idx and surfaced ErrRetirementAlreadyOpen.
// A later different-key mark is still refused as already open.
func TestRetirementMarkConcurrentSameKeyLive(t *testing.T) {
	database, ctx := openIsolatedLiveDB(t, "retire_mark_race",
		"set ESHU_POSTGRES_DSN to run the retirement mark race Postgres proof")
	store := NewRetirementStore(SQLDB{DB: database})
	for r := range markRaceRepositories {
		repo := fmt.Sprintf("PARTITION:mark-race-%02d", r)
		records, errs := raceMarks(t, ctx, database, markRaceWriters, func(i int) (RetirementRecord, error) {
			return store.InsertPending(ctx, markRaceRequest(repo, i, "sha256:race-key"))
		})
		requireOneResumedRow(t, ctx, database, repo, records, errs)

		_, err := store.InsertPending(ctx, markRaceRequest(repo, 99, "sha256:other-key"))
		if !errors.Is(err, ErrRetirementAlreadyOpen) {
			t.Fatalf("%s different key err = %v, want ErrRetirementAlreadyOpen", repo, err)
		}
		if n := openRetirementRows(t, ctx, database, repo); n != 1 {
			t.Fatalf("%s holds %d open rows after the refused key, want 1", repo, n)
		}
	}
}

// TestRetirementMarkConcurrentDifferentKeysLive proves the one-open-row
// invariant under the same race: N different keys open exactly one row and
// every loser is refused as already open, never a raw unique violation.
func TestRetirementMarkConcurrentDifferentKeysLive(t *testing.T) {
	database, ctx := openIsolatedLiveDB(t, "retire_mark_keys",
		"set ESHU_POSTGRES_DSN to run the retirement mark race Postgres proof")
	store := NewRetirementStore(SQLDB{DB: database})
	for r := range markRaceRepositories {
		repo := fmt.Sprintf("PARTITION:mark-keys-%02d", r)
		_, errs := raceMarks(t, ctx, database, markRaceWriters, func(i int) (RetirementRecord, error) {
			return store.InsertPending(ctx, markRaceRequest(repo, i, fmt.Sprintf("sha256:key-%02d", i)))
		})
		won := 0
		for i, err := range errs {
			switch {
			case err == nil:
				won++
			case errors.Is(err, ErrRetirementAlreadyOpen):
			default:
				t.Fatalf("%s writer %d: %v, want success or ErrRetirementAlreadyOpen", repo, i, err)
			}
		}
		if won != 1 {
			t.Fatalf("%s: %d writers opened a row, want exactly 1", repo, won)
		}
		if n := openRetirementRows(t, ctx, database, repo); n != 1 {
			t.Fatalf("%s holds %d open rows, want 1", repo, n)
		}
	}
}

// TestRetirementMarkerConcurrentSameKeyInTransactionLive drives the fence's
// marker statement the way writeMarkers does, inside a READ COMMITTED
// transaction, without the fence's advisory lock: the shared insert alone
// must resolve a same-key race to one row.
func TestRetirementMarkerConcurrentSameKeyInTransactionLive(t *testing.T) {
	database, ctx := openIsolatedLiveDB(t, "retire_marker_race",
		"set ESHU_POSTGRES_DSN to run the retirement marker race Postgres proof")
	beginner := SQLDB{DB: database}
	for r := range markRaceRepositories {
		repo := fmt.Sprintf("PARTITION:marker-race-%02d", r)
		records, errs := raceMarks(t, ctx, database, markRaceWriters, func(i int) (RetirementRecord, error) {
			tx, err := beginner.Begin(ctx)
			if err != nil {
				return RetirementRecord{}, err
			}
			rec, err := insertRetirementMarker(ctx, tx, markRaceRequest(repo, i, "sha256:race-key"))
			if err != nil {
				_ = tx.Rollback()
				return RetirementRecord{}, err
			}
			return rec, tx.Commit()
		})
		requireOneResumedRow(t, ctx, database, repo, records, errs)
	}
}

// TestRetirementMarkConflictWithoutOpenRowLive covers the conflict that
// leaves no open row to read: the mark's retirement id collides with another
// row's primary key. The mark must fail retryably with
// ErrRetirementMarkUnresolved and write nothing; it must never pass the
// collision off as a different-key refusal. With a different-key open row on
// the same repository the refusal is the truthful answer.
func TestRetirementMarkConflictWithoutOpenRowLive(t *testing.T) {
	database, ctx := openIsolatedLiveDB(t, "retire_mark_pk",
		"set ESHU_POSTGRES_DSN to run the retirement mark conflict Postgres proof")
	requireRetirementUniqueIndexes(t, ctx, database)
	store := NewRetirementStore(SQLDB{DB: database})
	closed := markRaceRequest("PARTITION:mark-pk-closed", 0, "sha256:closed-key")
	if _, err := store.InsertPending(ctx, closed); err != nil {
		t.Fatalf("seed closed row: %v", err)
	}
	if _, err := database.ExecContext(ctx, `UPDATE repository_retirements
		SET state = 'complete', phase = 'done', readmitted_at = NOW() WHERE retirement_id = $1`, closed.RetirementID); err != nil {
		t.Fatalf("close seeded row: %v", err)
	}

	for _, repo := range []string{"PARTITION:mark-pk-closed", "PARTITION:mark-pk-other"} {
		req := markRaceRequest(repo, 1, "sha256:new-key")
		req.RetirementID = closed.RetirementID
		_, err := store.InsertPending(ctx, req)
		if !errors.Is(err, ErrRetirementMarkUnresolved) || errors.Is(err, ErrRetirementAlreadyOpen) {
			t.Fatalf("%s primary-key collision err = %v, want ErrRetirementMarkUnresolved only", repo, err)
		}
		if n := openRetirementRows(t, ctx, database, repo); n != 0 {
			t.Fatalf("%s holds %d open rows after the unresolved mark, want 0", repo, n)
		}
		// A retry carries a fresh retirement id, as the handler mints one per
		// request, and opens the row.
		req.RetirementID = "rr_retry_" + repo
		if _, err := store.InsertPending(ctx, req); err != nil {
			t.Fatalf("%s retry after the unresolved mark: %v", repo, err)
		}
	}
	var closedState string
	if err := database.QueryRowContext(ctx, `SELECT state || '/' || phase FROM repository_retirements
		WHERE retirement_id = $1 AND readmitted_at IS NOT NULL`, closed.RetirementID).Scan(&closedState); err != nil {
		t.Fatalf("read closed row: %v", err)
	}
	if closedState != "complete/done" {
		t.Fatalf("closed row = %s, want complete/done untouched", closedState)
	}

	// Primary-key collision while the repository has a different-key open row.
	req := markRaceRequest("PARTITION:mark-pk-closed", 2, "sha256:third-key")
	req.RetirementID = closed.RetirementID
	if _, err := store.InsertPending(ctx, req); !errors.Is(err, ErrRetirementAlreadyOpen) {
		t.Fatalf("collision with a different-key open row err = %v, want ErrRetirementAlreadyOpen", err)
	}
}

// requireRetirementUniqueIndexes pins the unique indexes and constraints the
// mark's target-less ON CONFLICT DO NOTHING arbitrates. Every one of them is
// accounted for: a primary-key collision fails as ErrRetirementMarkUnresolved
// and either open-row index implies the open row the follow-up read
// classifies. A new unique index or exclusion constraint on the table must be
// reviewed against that classification before this list grows.
func requireRetirementUniqueIndexes(t *testing.T, ctx context.Context, database *sql.DB) {
	t.Helper()
	rows, err := database.QueryContext(ctx, `SELECT c.relname FROM pg_index AS i
		JOIN pg_class AS c ON c.oid = i.indexrelid
		WHERE i.indrelid = 'repository_retirements'::regclass AND (i.indisunique OR i.indisexclusion)
		ORDER BY c.relname`)
	if err != nil {
		t.Fatalf("list unique indexes: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var got []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan unique index: %v", err)
		}
		got = append(got, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("list unique indexes: %v", err)
	}
	want := []string{
		"repository_retirements_idempotency_idx",
		"repository_retirements_open_repo_idx",
		"repository_retirements_pkey",
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("unique indexes on repository_retirements = %v, want %v: review the mark's ON CONFLICT DO NOTHING classification", got, want)
	}
}

// TestRetirementMarkerRepeatableReadLoserFailsSerializationLive pins why the
// follow-up read is safe: a REPEATABLE READ marker whose snapshot predates the
// winning commit cannot get to that read. ON CONFLICT DO NOTHING raises 40001
// on the invisible winner, so the caller gets a retryable serialization
// failure, never a false refusal or an empty resume.
func TestRetirementMarkerRepeatableReadLoserFailsSerializationLive(t *testing.T) {
	database, ctx := openIsolatedLiveDB(t, "retire_marker_rr",
		"set ESHU_POSTGRES_DSN to run the retirement marker isolation Postgres proof")
	repo := "PARTITION:marker-rr"
	tx, err := database.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead})
	if err != nil {
		t.Fatalf("begin repeatable read: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `SELECT count(*) FROM repository_retirements`); err != nil {
		t.Fatalf("take snapshot: %v", err)
	}
	if _, err := NewRetirementStore(SQLDB{DB: database}).InsertPending(ctx, markRaceRequest(repo, 0, "sha256:race-key")); err != nil {
		t.Fatalf("winning mark: %v", err)
	}
	_, err = insertRetirementMarker(ctx, SQLTx{Tx: tx}, markRaceRequest(repo, 1, "sha256:race-key"))
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "40001" {
		t.Fatalf("repeatable read loser err = %v, want SQLSTATE 40001", err)
	}
	if errors.Is(err, ErrRetirementAlreadyOpen) || errors.Is(err, ErrRetirementMarkUnresolved) {
		t.Fatalf("repeatable read loser err = %v, want only the serialization failure", err)
	}
}
