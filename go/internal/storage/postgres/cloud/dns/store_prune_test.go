// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package dns

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type stubTxDB struct {
	activeGen      sql.NullString
	queryErr       error
	rows           db.Rows
	execErrOnMatch string
	execErr        error
	execs          []string
	execArgs       [][]any
	committed      int
	rolledBack     int
}

func (s *stubTxDB) Begin(_ context.Context) (db.Transaction, error) { return s, nil }
func (s *stubTxDB) Commit() error                                   { s.committed++; return nil }
func (s *stubTxDB) Rollback() error                                 { s.rolledBack++; return nil }

func (s *stubTxDB) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	if s.queryErr != nil {
		return nil, s.queryErr
	}
	if s.rows != nil {
		return s.rows, nil
	}
	if strings.Contains(query, "active_generation_id") {
		return &stubRows{data: [][]any{{s.activeGen}}}, nil
	}
	return &stubRows{}, nil
}

func (s *stubTxDB) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	s.execs = append(s.execs, query)
	s.execArgs = append(s.execArgs, args)
	if s.execErr != nil && (s.execErrOnMatch == "" || strings.Contains(query, s.execErrOnMatch)) {
		return nil, s.execErr
	}
	return stubResult{}, nil
}

type failingStubRows struct {
	hasRow  bool
	stepped bool
	scanErr error
	rowsErr error
}

func (r *failingStubRows) Next() bool {
	if r.hasRow && !r.stepped {
		r.stepped = true
		return true
	}
	return false
}
func (r *failingStubRows) Scan(_ ...any) error { return r.scanErr }
func (r *failingStubRows) Err() error          { return r.rowsErr }
func (r *failingStubRows) Close() error        { return nil }

func TestStoreReplaceGenerationRecordsWrapsScopeLockAndActiveGenErrors(t *testing.T) {
	t.Parallel()

	sample := []Record{{
		RecordUID:            "dns:1",
		Provider:             "aws",
		AccountID:            "1",
		Region:               "global",
		HostedZoneID:         "Z1",
		RecordName:           "api.example.com.",
		RecordType:           "A",
		Targets:              []string{"1.2.3.4"},
		ZoneCloudResourceUID: "cloud:zone:1",
	}}
	sentinel := errors.New("boom")

	cases := []struct {
		name string
		txDB *stubTxDB
	}{
		{
			name: "scope lock error",
			txDB: &stubTxDB{execErrOnMatch: "pg_advisory_xact_lock", execErr: sentinel},
		},
		{
			name: "prune superseded error",
			txDB: &stubTxDB{
				activeGen:      sql.NullString{String: "gen-2", Valid: true},
				execErrOnMatch: "generation_id <> $2",
				execErr:        sentinel,
			},
		},
		{
			name: "query active generation error",
			txDB: &stubTxDB{queryErr: sentinel},
		},
		{
			name: "empty active generation rows err",
			txDB: &stubTxDB{rows: &failingStubRows{hasRow: false, rowsErr: sentinel}},
		},
		{
			name: "scan active generation error",
			txDB: &stubTxDB{rows: &failingStubRows{hasRow: true, scanErr: sentinel}},
		},
		{
			name: "iterate active generation post-scan error",
			txDB: &stubTxDB{rows: &failingStubRows{hasRow: true, rowsErr: sentinel}},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := NewStore(tc.txDB).ReplaceGenerationRecords(context.Background(), "aws:1:global:route53", "gen-2", sample)
			if !errors.Is(err, sentinel) {
				t.Fatalf("ReplaceGenerationRecords() err = %v, want wrapped %v", err, sentinel)
			}
		})
	}
}

func TestStoreReplaceGenerationRecordsPrunesSupersededAndSkipsStale(t *testing.T) {
	t.Parallel()

	sample := []Record{{
		RecordUID:            "dns:1",
		Provider:             "aws",
		AccountID:            "1",
		Region:               "global",
		HostedZoneID:         "Z1",
		RecordName:           "api.example.com.",
		RecordType:           "A",
		Targets:              []string{"1.2.3.4"},
		ZoneCloudResourceUID: "cloud:zone:1",
	}}

	t.Run("active generation prunes superseded generations under scope lock", func(t *testing.T) {
		t.Parallel()
		txDB := &stubTxDB{activeGen: sql.NullString{String: "gen-2", Valid: true}}
		if err := NewStore(txDB).ReplaceGenerationRecords(context.Background(), "aws:1:global:route53", "gen-2", sample); err != nil {
			t.Fatalf("ReplaceGenerationRecords() error = %v", err)
		}
		if txDB.committed != 1 || txDB.rolledBack != 0 {
			t.Fatalf("committed=%d rolledBack=%d, want 1/0", txDB.committed, txDB.rolledBack)
		}
		joined := strings.Join(txDB.execs, "\n")
		if !strings.Contains(joined, "dns_records_current|") {
			t.Fatalf("expected scope-level advisory lock, got execs:\n%s", joined)
		}
		if !strings.Contains(joined, "generation_id <> $2") {
			t.Fatalf("expected superseded generation prune (generation_id <> $2), got execs:\n%s", joined)
		}
	})

	t.Run("superseded generation skips writes and prunes", func(t *testing.T) {
		t.Parallel()
		txDB := &stubTxDB{activeGen: sql.NullString{String: "gen-2", Valid: true}}
		if err := NewStore(txDB).ReplaceGenerationRecords(context.Background(), "aws:1:global:route53", "gen-1", sample); err != nil {
			t.Fatalf("ReplaceGenerationRecords(superseded) error = %v", err)
		}
		joined := strings.Join(txDB.execs, "\n")
		if strings.Contains(joined, "INSERT INTO dns_records_current") || strings.Contains(joined, "DELETE FROM dns_records_current") {
			t.Fatalf("superseded generation must not write or delete dns_records_current:\n%s", joined)
		}
	})

	t.Run("unset active generation upserts without pruning other generations", func(t *testing.T) {
		t.Parallel()
		txDB := &stubTxDB{activeGen: sql.NullString{}}
		if err := NewStore(txDB).ReplaceGenerationRecords(context.Background(), "aws:1:global:route53", "gen-1", sample); err != nil {
			t.Fatalf("ReplaceGenerationRecords(unset active) error = %v", err)
		}
		joined := strings.Join(txDB.execs, "\n")
		if !strings.Contains(joined, "INSERT INTO dns_records_current") {
			t.Fatalf("unset active generation should still upsert:\n%s", joined)
		}
		if strings.Contains(joined, "generation_id <> $2") {
			t.Fatalf("unset active generation must not prune other generations:\n%s", joined)
		}
	})
}
