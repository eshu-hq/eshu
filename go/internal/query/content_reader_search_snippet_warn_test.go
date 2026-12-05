// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// errSnapshotStore fails snapshot open; the embedded ReadStore stays nil
// because the enrichment path under test never reaches cursor or row reads.
type errSnapshotStore struct {
	db.ReadStore
	err error
}

func (store *errSnapshotStore) BeginReadOnlySnapshot(context.Context) (db.ReadTransaction, error) {
	return nil, store.err
}

func TestEnrichFileSnippetsWarnsOnNonTimeoutError(t *testing.T) {
	t.Parallel()

	const probePattern = "S3cr3t-P4tt3rn-PROBE05a"
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	reader := NewContentReaderWithReadStore(&errSnapshotStore{err: errors.New("snapshot refused")}).
		WithUnscopedSearch(0, logger)

	files := []querycontract.FileContent{{
		RepoID:       "repo-1",
		RelativePath: "a.go",
		ContentHash:  "hash",
	}}
	reader.enrichFileSnippetsWithTimeout(context.Background(), probePattern, files, time.Second)

	if files[0].MatchSnippet != "" || files[0].MatchLine != 0 {
		t.Fatalf("error path must omit snippet fields, got %+v", files[0])
	}
	out := logs.String()
	if !strings.Contains(out, "snippet_rows=1") {
		t.Fatalf("warn must carry the row count, got %q", out)
	}
	if strings.Contains(out, probePattern) {
		t.Fatalf("warn must never carry the pattern, got %q", out)
	}
}

func TestEnrichFileSnippetsSanitizesDriverErrorPattern(t *testing.T) {
	t.Parallel()

	const probePattern = "S3cr3t-P4tt3rn-DRIVER-ERR"

	cases := []struct {
		name           string
		err            error
		wantClass      string
		wantSQLState   string
		wantWrappedErr error
	}{
		{
			name:      "plain driver error quoting pattern",
			err:       fmt.Errorf("pgx encode failed for pattern %q", probePattern),
			wantClass: "store_error",
		},
		{
			name: "pgconn error quoting pattern in message and detail",
			err: fmt.Errorf("snippet query: %w", &pgconn.PgError{
				Code:    "22021",
				Message: "invalid byte sequence for " + probePattern,
				Detail:  "bound parameter " + probePattern,
			}),
			wantClass:    "postgres_error",
			wantSQLState: "22021",
		},
		{
			name: "pgconn error with invalid sqlstate omits sqlstate",
			err: &pgconn.PgError{
				Code:    probePattern,
				Message: "unexpected driver error for " + probePattern,
			},
			wantClass: "postgres_error",
		},
		{
			name:           "wrapped context deadline exceeded",
			err:            fmt.Errorf("query %q: %w", probePattern, context.DeadlineExceeded),
			wantClass:      "context_deadline",
			wantWrappedErr: context.DeadlineExceeded,
		},
		{
			name:           "wrapped context canceled",
			err:            fmt.Errorf("query %q: %w", probePattern, context.Canceled),
			wantClass:      "context_canceled",
			wantWrappedErr: context.Canceled,
		},
		{
			name:           "wrapped sql.ErrConnDone",
			err:            fmt.Errorf("query %q: %w", probePattern, sql.ErrConnDone),
			wantClass:      "sql_conn_done",
			wantWrappedErr: sql.ErrConnDone,
		},
		{
			name:           "wrapped sql.ErrTxDone",
			err:            fmt.Errorf("query %q: %w", probePattern, sql.ErrTxDone),
			wantClass:      "sql_tx_done",
			wantWrappedErr: sql.ErrTxDone,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var logs bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&logs, nil))
			reader := NewContentReaderWithReadStore(&errSnapshotStore{err: tc.err}).
				WithUnscopedSearch(0, logger)

			files := []querycontract.FileContent{{
				RepoID:       "repo-1",
				RelativePath: "a.go",
				ContentHash:  "hash",
			}}

			// Prove runSnippetReRead keeps the error wrapped for callers / errors.Is.
			_, timedOut, runErr := reader.runSnippetReRead(context.Background(), probePattern, files, time.Second)
			if timedOut {
				t.Fatalf("timedOut = true, want false for %v", tc.err)
			}
			if !errors.Is(runErr, tc.err) {
				t.Fatalf("runSnippetReRead error = %v, want errors.Is(_, %v)", runErr, tc.err)
			}
			if tc.wantWrappedErr != nil && !errors.Is(runErr, tc.wantWrappedErr) {
				t.Fatalf("runSnippetReRead error = %v, want errors.Is(_, %v)", runErr, tc.wantWrappedErr)
			}

			reader.enrichFileSnippetsWithTimeout(context.Background(), probePattern, files, time.Second)

			raw := logs.String()
			if strings.Contains(raw, probePattern) {
				t.Fatalf("degradation warn leaked pattern %q: %s", probePattern, raw)
			}
			var record map[string]any
			if err := json.Unmarshal([]byte(strings.TrimSpace(raw)), &record); err != nil {
				t.Fatalf("decode warn log %q: %v", raw, err)
			}
			if got := record["error_class"]; got != tc.wantClass {
				t.Errorf("error_class = %v, want %q (log: %s)", got, tc.wantClass, raw)
			}
			if tc.wantSQLState == "" {
				if _, ok := record["sqlstate"]; ok {
					t.Errorf("unexpected sqlstate in log: %s", raw)
				}
			} else if got := record["sqlstate"]; got != tc.wantSQLState {
				t.Errorf("sqlstate = %v, want %q (log: %s)", got, tc.wantSQLState, raw)
			}
			if _, ok := record["error"]; ok {
				t.Errorf("raw error attribute must not be logged: %s", raw)
			}
		})
	}
}
