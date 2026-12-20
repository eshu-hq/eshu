// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/eshu-hq/eshu/go/internal/query/admin"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/boundederr"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

func TestPostgresAdminStoreReplayFailedWorkItems_UsesConsistentPlaceholderOffsets(t *testing.T) {
	t.Parallel()

	database := &recordingAdminExecQueryer{
		rows: &recordingAdminRows{},
	}
	store := &postgresStore{
		database: database,
		now:      func() time.Time { return time.Unix(1700000000, 0).UTC() },
	}

	_, err := store.ReplayFailedWorkItems(context.Background(), admin.ReplayWorkItemFilter{
		WorkItemIDs:  []string{"wi-1"},
		OperatorNote: "retry after reducer failure",
		Limit:        10,
	})
	if err != nil {
		t.Fatalf("ReplayFailedWorkItems() error = %v, want nil", err)
	}

	if got, want := len(database.queryArgs), 3; got != want {
		t.Fatalf("len(queryArgs) = %d, want %d", got, want)
	}
	if got, want := maxPlaceholderIndex(database.query), len(database.queryArgs); got != want {
		t.Fatalf("max placeholder index = %d, want %d; query = %s", got, want, database.query)
	}
	if !strings.Contains(database.query, "work_item_id = ANY($2)") {
		t.Fatalf("query = %q, want work_item_id selector to use $2", database.query)
	}
	if !strings.Contains(database.query, "LIMIT $3") {
		t.Fatalf("query = %q, want limit selector to use $3", database.query)
	}
}

func TestPostgresAdminStoreReplayFailedWorkItems_PreservesRetrySemantics(t *testing.T) {
	t.Parallel()

	database := &recordingAdminExecQueryer{
		rows: &recordingAdminRows{},
	}
	store := &postgresStore{
		database: database,
		now:      func() time.Time { return time.Unix(1700000000, 0).UTC() },
	}

	_, err := store.ReplayFailedWorkItems(context.Background(), admin.ReplayWorkItemFilter{
		Stage:        "reducer",
		FailureClass: "reducer_failed",
		Limit:        25,
	})
	if err != nil {
		t.Fatalf("ReplayFailedWorkItems() error = %v, want nil", err)
	}

	if strings.Contains(database.query, "attempt_count = 0") {
		t.Fatalf("replay query resets retry evidence:\n%s", database.query)
	}
	if !strings.Contains(database.query, "attempt_count = GREATEST(work.attempt_count, 1)") {
		t.Fatalf("replay query missing retry-preserving attempt_count:\n%s", database.query)
	}
}

func TestPostgresAdminStoreListDeadLetterWorkItems_BuildsBoundedFilteredQuery(t *testing.T) {
	t.Parallel()

	after := time.Date(2026, 7, 6, 13, 0, 0, 0, time.UTC)
	before := after.Add(time.Hour)
	database := &recordingAdminExecQueryer{
		rows: &recordingAdminRows{},
	}
	store := &postgresStore{database: database}

	_, err := store.ListDeadLetterWorkItems(context.Background(), admin.DeadLetterListFilter{
		FailureClass:         "projection_bug",
		Domain:               "runtime",
		ScopeID:              "scope-a",
		CollectorKind:        "git",
		UpdatedAfter:         &after,
		UpdatedBefore:        &before,
		AllowedRepositoryIDs: []string{"repo-a"},
		AllowedScopeIDs:      []string{"scope-a"},
		Limit:                11,
	})
	if err != nil {
		t.Fatalf("ListDeadLetterWorkItems() error = %v, want nil", err)
	}

	requiredFragments := []string{
		"FROM fact_work_items AS work",
		"JOIN ingestion_scopes AS scope ON scope.scope_id = work.scope_id",
		"work.status = 'dead_letter'",
		"work.failure_class = $1",
		"work.domain = $2",
		"work.scope_id = $3",
		"scope.collector_kind = $4",
		"work.updated_at >= $5",
		"work.updated_at < $6",
		"((scope.scope_kind = 'repository' AND scope.source_key = ANY($7)) OR work.scope_id = ANY($8))",
		"ORDER BY work.updated_at DESC, work.work_item_id ASC",
		"LIMIT $9",
	}
	for _, fragment := range requiredFragments {
		if !strings.Contains(database.query, fragment) {
			t.Fatalf("query missing %q:\n%s", fragment, database.query)
		}
	}
	if got, want := maxPlaceholderIndex(database.query), len(database.queryArgs); got != want {
		t.Fatalf("max placeholder index = %d, want %d; query = %s", got, want, database.query)
	}
	if got, want := database.queryArgs[8], 11; got != want {
		t.Fatalf("limit arg = %#v, want %#v", got, want)
	}
}

// TestBuildListReducerInputInvalidFactsQuery_AuthorizesViaIngestionScopes
// proves the codex P2 fix on PR #5252 (issue #4630): the store query joins
// ingestion_scopes and authorizes the requested scope_id via either a
// repository grant (scope.source_key = ANY(...)) or a direct scope grant
// (quarantine.scope_id = ANY(...)), mirroring
// TestPostgresAdminStoreListDeadLetterWorkItems_BuildsBoundedFilteredQuery's
// proof for the sibling dead-letter path. Before the fix, this authorization
// lived only in the handler as an in-memory comparison against the combined
// allowed-IDs map, which cannot express "the requested scope_id belongs to a
// granted repository."
func TestBuildListReducerInputInvalidFactsQuery_AuthorizesViaIngestionScopes(t *testing.T) {
	t.Parallel()

	database := &recordingAdminExecQueryer{
		rows: &recordingAdminRows{},
	}
	store := &postgresStore{database: database}

	_, err := store.ListReducerInputInvalidFacts(context.Background(), admin.InputInvalidFactListFilter{
		ScopeID:              "scope-a",
		GenerationID:         "gen-a",
		Domain:               "aws_resource_materialization",
		FactKind:             "aws_resource",
		AllowedRepositoryIDs: []string{"repo-a"},
		AllowedScopeIDs:      []string{"scope-a"},
		Limit:                11,
	})
	if err != nil {
		t.Fatalf("ListReducerInputInvalidFacts() error = %v, want nil", err)
	}

	requiredFragments := []string{
		"FROM reducer_input_invalid_facts AS quarantine",
		"JOIN ingestion_scopes AS scope ON scope.scope_id = quarantine.scope_id",
		"quarantine.scope_id = $1",
		"quarantine.generation_id = $2",
		"quarantine.domain = $3",
		"quarantine.fact_kind = $4",
		"((scope.scope_kind = 'repository' AND scope.source_key = ANY($5)) OR quarantine.scope_id = ANY($6))",
		"ORDER BY quarantine.decided_at DESC, quarantine.fact_id ASC, quarantine.missing_field ASC",
		"LIMIT $7",
	}
	for _, fragment := range requiredFragments {
		if !strings.Contains(database.query, fragment) {
			t.Fatalf("query missing %q:\n%s", fragment, database.query)
		}
	}
	if got, want := maxPlaceholderIndex(database.query), len(database.queryArgs); got != want {
		t.Fatalf("max placeholder index = %d, want %d; query = %s", got, want, database.query)
	}
	if got, want := database.queryArgs[6], 11; got != want {
		t.Fatalf("limit arg = %#v, want %#v", got, want)
	}
}

// TestBuildListReducerInputInvalidFactsQuery_NoGrantsOmitsAuthorizationClause
// proves an unscoped/admin caller (no AllowedRepositoryIDs/AllowedScopeIDs)
// gets no authorization predicate at all — full access, matching
// repositoryAccessFilter.grantedRepositoryIDs/grantedScopeIDs returning nil
// for an unscoped filter.
func TestBuildListReducerInputInvalidFactsQuery_NoGrantsOmitsAuthorizationClause(t *testing.T) {
	t.Parallel()

	query, args := buildListReducerInputInvalidFactsQuery(admin.InputInvalidFactListFilter{
		ScopeID:      "scope-a",
		GenerationID: "gen-a",
		Limit:        10,
	})
	if strings.Contains(query, "scope.source_key") {
		t.Fatalf("query unexpectedly contains an authorization clause with no grants:\n%s", query)
	}
	if got, want := maxPlaceholderIndex(query), len(args); got != want {
		t.Fatalf("max placeholder index = %d, want %d; query = %s", got, want, query)
	}
}

type recordingAdminExecQueryer struct {
	query     string
	queryArgs []any
	rows      db.Rows
}

func (database *recordingAdminExecQueryer) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	database.query = query
	database.queryArgs = append([]any(nil), args...)
	return database.rows, nil
}

func (*recordingAdminExecQueryer) ExecContext(_ context.Context, _ string, _ ...any) (sql.Result, error) {
	return nil, fmt.Errorf("unexpected ExecContext call")
}

type recordingAdminRows struct{}

func (*recordingAdminRows) Next() bool        { return false }
func (*recordingAdminRows) Scan(...any) error { return fmt.Errorf("unexpected Scan call") }
func (*recordingAdminRows) Err() error        { return nil }
func (*recordingAdminRows) Close() error      { return nil }

func maxPlaceholderIndex(query string) int {
	matches := regexp.MustCompile(`\$(\d+)`).FindAllStringSubmatch(query, -1)
	max := 0
	for _, match := range matches {
		value, err := strconv.Atoi(match[1])
		if err != nil {
			continue
		}
		if value > max {
			max = value
		}
	}
	return max
}

type fakeBackfillTx struct {
	queryRows  [][]any
	queryErr   error
	execErr    error
	execCount  int
	committed  int
	rolledBack int
	idx        int
}

func (tx *fakeBackfillTx) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	if tx.queryErr != nil {
		return nil, tx.queryErr
	}
	if tx.idx < len(tx.queryRows) {
		row := tx.queryRows[tx.idx]
		tx.idx++
		if row != nil {
			return &singleValRows{val: row[0]}, nil
		}
	}
	return &recordingAdminRows{}, nil
}

func (tx *fakeBackfillTx) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	tx.execCount++
	if tx.execErr != nil {
		return nil, tx.execErr
	}
	return sqlResultStub{}, nil
}

func (tx *fakeBackfillTx) Commit() error {
	tx.committed++
	return nil
}

func (tx *fakeBackfillTx) Rollback() error {
	tx.rolledBack++
	return nil
}

type singleValRows struct {
	val  any
	done bool
}

func (r *singleValRows) Next() bool {
	if r.done {
		return false
	}
	r.done = true
	return true
}

func (r *singleValRows) Scan(dest ...any) error {
	switch d := dest[0].(type) {
	case *string:
		*d = r.val.(string)
	case *time.Time:
		*d = r.val.(time.Time)
	}
	return nil
}
func (*singleValRows) Err() error   { return nil }
func (*singleValRows) Close() error { return nil }

type fakeBeginner struct{ tx db.Transaction }

func (b fakeBeginner) Begin(context.Context) (db.Transaction, error) { return b.tx, nil }

type errExecQueryer struct{ err error }

func (e errExecQueryer) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return nil, e.err
}

func (e errExecQueryer) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, e.err
}

func TestPostgresStoreRequestBackfillMapsForeignKeysEvenWhenBounded(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		constraint string
		input      admin.BackfillInput
		want       error
	}{
		{
			name:       "unknown scope_id",
			constraint: "fact_backfill_requests_scope_id_fkey",
			input:      admin.BackfillInput{ScopeID: "missing-scope"},
			want:       admin.ErrScopeSelectorNotFound,
		},
		{
			name:       "unknown generation_id",
			constraint: "fact_backfill_requests_generation_id_fkey",
			input:      admin.BackfillInput{GenerationID: "missing-gen"},
			want:       admin.ErrBackfillGenerationNotFound,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			pgErr := boundederr.Wrap(&pgconn.PgError{Code: "23503", ConstraintName: tc.constraint, Message: "fk"})
			store := &postgresStore{
				database: errExecQueryer{err: pgErr},
				now:      func() time.Time { return time.Unix(1700000000, 0).UTC() },
			}
			_, err := store.RequestBackfill(context.Background(), tc.input)
			if !errors.Is(err, tc.want) {
				t.Fatalf("RequestBackfill err = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestPostgresStoreRequestBackfillKeyedAtomicClaimAndRollback(t *testing.T) {
	t.Parallel()

	t.Run("rolls back claim on FK 23503", func(t *testing.T) {
		t.Parallel()
		claimedAt := time.Unix(1700000000, 0).UTC()
		tx := &fakeBackfillTx{
			queryRows: [][]any{{claimedAt}},
			execErr:   boundederr.Wrap(&pgconn.PgError{Code: "23503", ConstraintName: "fact_backfill_requests_scope_id_fkey"}),
		}
		store := &postgresStore{
			beginner: fakeBeginner{tx: tx},
			now:      func() time.Time { return claimedAt },
		}
		_, _, err := store.RequestBackfillKeyed(context.Background(), "k-1", "fp", claimedAt, admin.BackfillInput{ScopeID: "missing"})
		if !errors.Is(err, admin.ErrScopeSelectorNotFound) {
			t.Fatalf("err = %v, want ErrScopeSelectorNotFound", err)
		}
		if tx.committed != 0 || tx.rolledBack != 1 {
			t.Fatalf("committed=%d rolledBack=%d, want 0 and 1", tx.committed, tx.rolledBack)
		}
	})

	t.Run("commits claim and backfill row together", func(t *testing.T) {
		t.Parallel()
		claimedAt := time.Unix(1700000000, 0).UTC()
		tx := &fakeBackfillTx{queryRows: [][]any{{claimedAt}}}
		store := &postgresStore{
			beginner: fakeBeginner{tx: tx},
			now:      func() time.Time { return claimedAt },
		}
		claim, row, err := store.RequestBackfillKeyed(context.Background(), "k-1", "fp", claimedAt, admin.BackfillInput{ScopeID: "ok"})
		if err != nil {
			t.Fatalf("err = %v, want nil", err)
		}
		if !claim.Claimed || !claim.ClaimedAt.Equal(claimedAt) || row == nil || row.BackfillRequestID == "" {
			t.Fatalf("claim=%+v row=%+v, want claimed with claimedAt + row", claim, row)
		}
		if tx.committed != 1 || tx.rolledBack != 0 {
			t.Fatalf("committed=%d rolledBack=%d, want 1 and 0", tx.committed, tx.rolledBack)
		}
	})

	t.Run("rolls back and loads existing ledger row on conflict", func(t *testing.T) {
		t.Parallel()
		tx := &fakeBackfillTx{}
		existing := &replayLoadRows{
			fingerprint: "fp-existing",
			status:      "completed",
			count:       1,
			idsJSON:     []byte(`["bf-1"]`),
		}
		store := &postgresStore{
			beginner: fakeBeginner{tx: tx},
			database: replayLoadQueryer{rows: existing},
			now:      func() time.Time { return time.Unix(1700000000, 0).UTC() },
		}
		claim, row, err := store.RequestBackfillKeyed(context.Background(), "k-1", "fp-existing", time.Unix(0, 0), admin.BackfillInput{ScopeID: "ok"})
		if err != nil {
			t.Fatalf("err = %v, want nil", err)
		}
		if claim.Claimed {
			t.Fatalf("claim.Claimed = true, want false on conflict")
		}
		if claim.Status != "completed" || claim.Fingerprint != "fp-existing" || claim.ReplayedCount != 1 || len(claim.WorkItemIDs) != 1 || claim.WorkItemIDs[0] != "bf-1" {
			t.Fatalf("claim = %+v, want loaded completed record", claim)
		}
		if row != nil {
			t.Fatalf("row = %+v, want nil on conflict", row)
		}
		if tx.committed != 0 || tx.rolledBack != 1 || tx.execCount != 0 {
			t.Fatalf("committed=%d rolledBack=%d execCount=%d, want 0, 1, 0", tx.committed, tx.rolledBack, tx.execCount)
		}
	})
}

type replayLoadQueryer struct{ rows db.Rows }

func (q replayLoadQueryer) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return q.rows, nil
}

func (replayLoadQueryer) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return sqlResultStub{}, nil
}

type replayLoadRows struct {
	fingerprint string
	status      string
	count       int
	idsJSON     []byte
	createdAt   time.Time
	done        bool
}

func (r *replayLoadRows) Next() bool {
	if r.done {
		return false
	}
	r.done = true
	return true
}

func (r *replayLoadRows) Scan(dest ...any) error {
	*dest[0].(*string) = r.fingerprint
	*dest[1].(*string) = r.status
	*dest[2].(*int) = r.count
	*dest[3].(*[]byte) = r.idsJSON
	*dest[4].(*time.Time) = r.createdAt
	return nil
}

func (*replayLoadRows) Err() error   { return nil }
func (*replayLoadRows) Close() error { return nil }
