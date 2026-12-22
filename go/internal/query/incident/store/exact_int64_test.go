// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"context"
	"math"
	"testing"
	"time"

	workitemdecode "github.com/eshu-hq/eshu/go/internal/query/decode/workitem"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
)

type staticIncidentReader struct {
	rows *fake.Rows
}

func (r staticIncidentReader) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return r.rows, nil
}

func TestQueryIncidentContextRowsPreservesExactInt64(t *testing.T) {
	t.Parallel()

	const wantIssueCount int64 = 9007199254740993
	raw := []byte(`{"provider":"jira_cloud","project_id":"p1","project_key":"OPS","issue_count":9007199254740993,"max_i64":9223372036854775807,"min_i64":-9223372036854775808,"confidence":1.0}`)
	rows := &fake.Rows{
		Data: [][]any{{
			"fact-1",
			"scope-1",
			"gen-1",
			"reported",
			"https://example.invalid/project/p1",
			"rec-1",
			time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC),
			"1.0.0",
			raw,
		}},
	}

	s := NewStoreWithReadStore(staticIncidentReader{rows: rows})
	gotRows, err := s.queryIncidentContextRows(t.Context(), "SELECT 1")
	if err != nil {
		t.Fatalf("queryIncidentContextRows() error = %v", err)
	}
	if len(gotRows) != 1 {
		t.Fatalf("queryIncidentContextRows() len = %d, want 1", len(gotRows))
	}

	payload := gotRows[0].Payload
	if got, ok := payload["issue_count"].(int64); !ok || got != wantIssueCount {
		t.Fatalf("payload[issue_count] = %T(%v), want int64(%d)", payload["issue_count"], payload["issue_count"], wantIssueCount)
	}
	if got, ok := payload["max_i64"].(int64); !ok || got != math.MaxInt64 {
		t.Fatalf("payload[max_i64] = %T(%v), want int64(%d)", payload["max_i64"], payload["max_i64"], int64(math.MaxInt64))
	}
	if got, ok := payload["min_i64"].(int64); !ok || got != math.MinInt64 {
		t.Fatalf("payload[min_i64] = %T(%v), want int64(%d)", payload["min_i64"], payload["min_i64"], int64(math.MinInt64))
	}
	if got, ok := payload["confidence"].(float64); !ok || got != 1.0 {
		t.Fatalf("payload[confidence] = %T(%v), want float64(1.0)", payload["confidence"], payload["confidence"])
	}

	decoded, err := workitemdecode.DecodeProjectMetadata(workitemdecode.DecodeInput{
		FactID:        gotRows[0].FactID,
		SchemaVersion: gotRows[0].SchemaVersion,
		Payload:       payload,
	})
	if err != nil {
		t.Fatalf("DecodeProjectMetadata() error = %v", err)
	}
	if decoded.IssueCount == nil || *decoded.IssueCount != wantIssueCount {
		t.Fatalf("decoded.IssueCount = %v, want %d", decoded.IssueCount, wantIssueCount)
	}
}
