// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// TestRecordingDBAnswersSeededRows is the seeded RED/GREEN pair for
// recordingDBAnswering. GREEN: a query whose SQL the answer function matches
// is recorded and then answers the seeded rows, which scan into the
// destination types production stores use (string, int64, bool, time.Time,
// sql.NullTime, []byte). RED: a query the answer function does not match, an
// exec, and a handle built with plain recordingDB still answer empty. Every
// statement is recorded either way.
func TestRecordingDBAnswersSeededRows(t *testing.T) {
	ctx := context.Background()
	observed := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	rec := &audit.Recorder{}
	database := recordingDBAnswering(rec, func(query string) [][]driver.Value {
		if !strings.Contains(query, "FROM seeded") {
			return nil
		}
		return [][]driver.Value{
			{"a", int64(7), true, observed, observed, []byte(`{"k":1}`)},
			{"b", int64(8), false, observed, nil, []byte(`{}`)},
		}
	})

	rows, err := database.QueryContext(ctx, "SELECT * FROM seeded WHERE id = $1", "x")
	if err != nil {
		t.Fatalf("seeded QueryContext: %v", err)
	}
	var got []string
	for rows.Next() {
		var (
			id       string
			count    int64
			flag     bool
			at       time.Time
			nullable sql.NullTime
			payload  []byte
		)
		if err := rows.Scan(&id, &count, &flag, &at, &nullable, &payload); err != nil {
			t.Fatalf("scan seeded row: %v", err)
		}
		if !at.Equal(observed) {
			t.Errorf("row %s: observed_at = %v, want %v", id, at, observed)
		}
		if (id == "a") != nullable.Valid {
			t.Errorf("row %s: nullable valid = %v", id, nullable.Valid)
		}
		got = append(got, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("seeded rows: %v", err)
	}
	_ = rows.Close()
	if strings.Join(got, ",") != "a,b" {
		t.Errorf("GREEN: seeded query answered %v, want [a b]", got)
	}

	var single string
	if err := database.QueryRowContext(ctx, "SELECT id FROM seeded LIMIT 1").Scan(&single, new(int64), new(bool),
		new(time.Time), new(sql.NullTime), new([]byte)); err != nil || single != "a" {
		t.Errorf("GREEN: seeded single-row query = %q, %v; want a", single, err)
	}

	unmatched, err := database.QueryContext(ctx, "SELECT * FROM other")
	if err != nil {
		t.Fatalf("unmatched QueryContext: %v", err)
	}
	if unmatched.Next() {
		t.Error("RED: a query the answer function does not match answered a row")
	}
	_ = unmatched.Close()
	if result, err := database.ExecContext(ctx, "UPDATE seeded SET x = 1"); err != nil {
		t.Fatalf("ExecContext: %v", err)
	} else if affected, _ := result.RowsAffected(); affected != 0 {
		t.Errorf("RED: an exec on a seeded table affected %d rows, want 0", affected)
	}

	plain := &audit.Recorder{}
	plainRows, err := recordingDB(plain).QueryContext(ctx, "SELECT * FROM seeded")
	if err != nil {
		t.Fatalf("plain QueryContext: %v", err)
	}
	if plainRows.Next() {
		t.Error("RED: plain recordingDB answered a row")
	}
	_ = plainRows.Close()

	if n := len(rec.Statements()); n != 4 {
		t.Errorf("recorded %d statements, want 4 (seeded, single-row, unmatched, exec)", n)
	}
}

// TestRecordingDBAnswerRefusesRaggedRows pins that a seeded answer whose rows
// differ in width fails the query instead of scanning a short row: the column
// list comes from the first row.
func TestRecordingDBAnswerRefusesRaggedRows(t *testing.T) {
	database := recordingDBAnswering(&audit.Recorder{}, func(string) [][]driver.Value {
		return [][]driver.Value{{"a", "b"}, {"c"}}
	})
	if _, err := database.QueryContext(context.Background(), "SELECT 1"); err == nil {
		t.Error("a ragged seeded answer was accepted")
	}
}
