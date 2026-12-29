// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/status/summary"
)

var errSummarySentinel = errors.New("summary sentinel")

// summaryErrRows is a db.Rows whose Scan and Err failures are scripted, so
// each ReadActiveWorkSummary error path can prove it wraps its cause.
type summaryErrRows struct {
	rows    [][]any
	scanErr error
	errErr  error
	index   int
}

func (r *summaryErrRows) Next() bool { return r.index < len(r.rows) }

func (r *summaryErrRows) Scan(dest ...any) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	row := r.rows[r.index]
	for i := range dest {
		switch target := dest[i].(type) {
		case *string:
			*target = row[i].(string)
		case *int64:
			*target = row[i].(int64)
		default:
			return fmt.Errorf("unsupported scan target %T", dest[i])
		}
	}
	r.index++
	return nil
}

func (r *summaryErrRows) Err() error   { return r.errErr }
func (r *summaryErrRows) Close() error { return nil }

type summaryErrQueryer struct {
	rows db.Rows
	err  error
}

func (q summaryErrQueryer) QueryContext(_ context.Context, _ string, _ ...any) (db.Rows, error) {
	return q.rows, q.err
}

// TestReadActiveWorkSummaryWrapsQueryError proves the query failure keeps
// its cause reachable through errors.Is.
func TestReadActiveWorkSummaryWrapsQueryError(t *testing.T) {
	t.Parallel()

	_, err := ReadActiveWorkSummary(
		context.Background(),
		summaryErrQueryer{err: errSummarySentinel},
		time.Unix(0, 0),
	)
	if !errors.Is(err, errSummarySentinel) {
		t.Fatalf("ReadActiveWorkSummary() error = %v, want wrapped sentinel", err)
	}
}

// TestReadActiveWorkSummaryWrapsScanError proves a scan failure keeps its
// cause reachable through errors.Is.
func TestReadActiveWorkSummaryWrapsScanError(t *testing.T) {
	t.Parallel()

	rows := &summaryErrRows{
		rows:    [][]any{{"stage", int64(0), "[]"}},
		scanErr: errSummarySentinel,
	}
	_, err := ReadActiveWorkSummary(
		context.Background(),
		summaryErrQueryer{rows: rows},
		time.Unix(0, 0),
	)
	if !errors.Is(err, errSummarySentinel) {
		t.Fatalf("ReadActiveWorkSummary() error = %v, want wrapped sentinel", err)
	}
}

// TestReadActiveWorkSummaryWrapsDecodeError proves a section decode
// failure keeps the JSON cause reachable through errors.As.
func TestReadActiveWorkSummaryWrapsDecodeError(t *testing.T) {
	t.Parallel()

	rows := &summaryErrRows{rows: [][]any{{ActiveWorkSectionStage, int64(0), "{bad"}}}
	_, err := ReadActiveWorkSummary(
		context.Background(),
		summaryErrQueryer{rows: rows},
		time.Unix(0, 0),
	)
	var syntaxErr *json.SyntaxError
	if !errors.As(err, &syntaxErr) {
		t.Fatalf("ReadActiveWorkSummary() error = %v, want wrapped *json.SyntaxError", err)
	}
}

// TestReadActiveWorkSummaryWrapsRowsError proves a trailing rows error
// keeps its cause reachable through errors.Is.
func TestReadActiveWorkSummaryWrapsRowsError(t *testing.T) {
	t.Parallel()

	rows := &summaryErrRows{errErr: errSummarySentinel}
	_, err := ReadActiveWorkSummary(
		context.Background(),
		summaryErrQueryer{rows: rows},
		time.Unix(0, 0),
	)
	if !errors.Is(err, errSummarySentinel) {
		t.Fatalf("ReadActiveWorkSummary() error = %v, want wrapped sentinel", err)
	}
}

// TestDecodeActiveWorkEntriesRejectsMalformedEntry proves a stored entry
// that does not decode fails the whole decode with the JSON cause wrapped,
// instead of serving a partial summary.
func TestDecodeActiveWorkEntriesRejectsMalformedEntry(t *testing.T) {
	t.Parallel()

	_, err := decodeActiveWorkEntries([]summary.Entry{
		{Section: ActiveWorkSectionStage, Ordinal: 0, JSON: "{bad"},
	})
	var syntaxErr *json.SyntaxError
	if !errors.As(err, &syntaxErr) {
		t.Fatalf("decodeActiveWorkEntries() error = %v, want wrapped *json.SyntaxError", err)
	}
}
