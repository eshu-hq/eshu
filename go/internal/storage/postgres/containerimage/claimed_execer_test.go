// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package containerimage

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type claimedExecFakeRows struct {
	rows [][]any
	idx  int
}

func (r *claimedExecFakeRows) Next() bool {
	if r.idx >= len(r.rows) {
		return false
	}
	r.idx++
	return true
}

func (r *claimedExecFakeRows) Scan(dest ...any) error {
	row := r.rows[r.idx-1]
	for i := range dest {
		switch target := dest[i].(type) {
		case *int:
			*target = row[i].(int)
		case *bool:
			*target = row[i].(bool)
		case *[]byte:
			if row[i] != nil {
				*target = append([]byte(nil), row[i].([]byte)...)
			}
		case *string:
			*target = row[i].(string)
		}
	}
	return nil
}

func (r *claimedExecFakeRows) Err() error   { return nil }
func (r *claimedExecFakeRows) Close() error { return nil }

type claimedExecFakeDB struct {
	responses  [][]any
	idx        int
	committed  int
	rolledBack int
}

func (f *claimedExecFakeDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, nil
}

func (f *claimedExecFakeDB) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	if f.idx >= len(f.responses) {
		return &claimedExecFakeRows{}, nil
	}
	row := f.responses[f.idx]
	f.idx++
	if row == nil {
		return &claimedExecFakeRows{}, nil
	}
	return &claimedExecFakeRows{rows: [][]any{row}}, nil
}

func (f *claimedExecFakeDB) Begin(context.Context) (db.Transaction, error) {
	return &claimedExecFakeTx{parent: f}, nil
}

type claimedExecFakeTx struct {
	parent *claimedExecFakeDB
}

func (tx *claimedExecFakeTx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return tx.parent.ExecContext(ctx, query, args...)
}

func (tx *claimedExecFakeTx) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return tx.parent.QueryContext(ctx, query, args...)
}

func (tx *claimedExecFakeTx) Commit() error {
	tx.parent.committed++
	return nil
}

func (tx *claimedExecFakeTx) Rollback() error {
	tx.parent.rolledBack++
	return nil
}

type claimedExecQueryerOnly struct{}

func (claimedExecQueryerOnly) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return &claimedExecFakeRows{}, nil
}

func TestContainerImageIdentityClaimedExecerGuardsAndPublish(t *testing.T) {
	t.Parallel()

	t.Run("nil_database", func(t *testing.T) {
		t.Parallel()
		execer := ContainerImageIdentityClaimedExecer{}
		if _, _, err := execer.ExecContainerImageIdentityClaimed(context.Background(), "SELECT 1"); err == nil ||
			!strings.Contains(err.Error(), "database is required") {
			t.Fatalf("ExecContainerImageIdentityClaimed(nil) err = %v, want database required", err)
		}
		if _, err := execer.ExecContainerImageIdentitySupportPublish(context.Background(), "SELECT 1", nil, "SELECT 1"); err == nil ||
			!strings.Contains(err.Error(), "database is required") {
			t.Fatalf("ExecContainerImageIdentitySupportPublish(nil) err = %v, want database required", err)
		}
	})

	t.Run("non_beginner_database", func(t *testing.T) {
		t.Parallel()
		execer := ContainerImageIdentityClaimedExecer{DB: claimedExecQueryerOnly{}}
		if _, err := execer.ExecContainerImageIdentitySupportPublish(context.Background(), "SELECT 1", nil, "SELECT 1"); err == nil ||
			!strings.Contains(err.Error(), "must support transactions") {
			t.Fatalf("ExecContainerImageIdentitySupportPublish(non-beginner) err = %v, want transactions required", err)
		}
	})

	t.Run("publish_commits_on_valid_claim", func(t *testing.T) {
		t.Parallel()
		fakeDB := &claimedExecFakeDB{
			responses: [][]any{
				{[]byte{1, 2, 3, 4}},
				{3, true, true, []byte(`[]`)},
			},
		}
		execer := ContainerImageIdentityClaimedExecer{DB: fakeDB}
		res, err := execer.ExecContainerImageIdentitySupportPublish(
			context.Background(),
			"SELECT prepare",
			nil,
			"SELECT publish",
			[]byte(nil),
		)
		if err != nil {
			t.Fatalf("ExecContainerImageIdentitySupportPublish() err = %v", err)
		}
		if !res.ClaimValid || res.LegacyRowsDeleted != 3 || !res.SupportChanged || !res.PrevHadSemanticHash {
			t.Fatalf("publish result = %+v, want valid claim with deleted=3 changed=true", res)
		}
		if fakeDB.committed != 1 || fakeDB.rolledBack != 0 {
			t.Fatalf("tx = committed:%d rolledBack:%d, want 1/0", fakeDB.committed, fakeDB.rolledBack)
		}
	})

	t.Run("publish_rolls_back_when_prepare_returns_no_row", func(t *testing.T) {
		t.Parallel()
		fakeDB := &claimedExecFakeDB{responses: [][]any{nil}}
		execer := ContainerImageIdentityClaimedExecer{DB: fakeDB}
		res, err := execer.ExecContainerImageIdentitySupportPublish(
			context.Background(),
			"SELECT prepare",
			nil,
			"SELECT publish",
		)
		if err != nil {
			t.Fatalf("ExecContainerImageIdentitySupportPublish() err = %v", err)
		}
		if res.ClaimValid {
			t.Fatalf("publish result = %+v, want ClaimValid=false", res)
		}
		if fakeDB.committed != 0 || fakeDB.rolledBack != 1 {
			t.Fatalf("tx = committed:%d rolledBack:%d, want 0/1", fakeDB.committed, fakeDB.rolledBack)
		}
	})
}
