// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package workitem

import (
	"context"
	"database/sql"
	"testing"
	"time"

	workitemdecode "github.com/eshu-hq/eshu/go/internal/query/decode/workitem"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
)

type staticWorkItemReader struct {
	rows *fake.Rows
}

func (r staticWorkItemReader) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return r.rows, nil
}

func TestPostgresEvidenceStorePreservesExactInt64InProjectMetadata(t *testing.T) {
	t.Parallel()

	observed := sql.NullTime{Time: time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC), Valid: true}
	// math.MaxInt64 rounds to 2^63 in float64, which factschema rejects as
	// out-of-int64-range and causes ListWorkItemEvidence to silently drop the
	// row when decoded through standard json.Unmarshal.
	raw := []byte(`{"provider":"jira_cloud","project_id":"p1","project_key":"ENG","issue_count":9223372036854775807}`)
	rows := &fake.Rows{
		Data: [][]any{{
			"fact-max-i64",
			"work_item.project_metadata",
			"jira:site:example",
			"gen-1",
			"reported",
			observed,
			"1.0.0",
			raw,
		}},
	}

	store := NewPostgresEvidenceStoreWithReadStore(staticWorkItemReader{rows: rows})
	page, err := store.ListWorkItemEvidence(t.Context(), EvidenceFilter{
		ScopeID: "jira:site:example",
		Limit:   10,
	})
	if err != nil {
		t.Fatalf("ListWorkItemEvidence() error = %v", err)
	}
	if len(page.Rows) != 1 {
		t.Fatalf("ListWorkItemEvidence() returned %d rows, want 1 (exact int64 max must not be dropped)", len(page.Rows))
	}
	if page.Rows[0].ProjectKey != "ENG" {
		t.Fatalf("ProjectKey = %q, want ENG", page.Rows[0].ProjectKey)
	}

	const wantIssueCount int64 = 9007199254740993
	rawExact := []byte(`{"provider":"jira_cloud","project_id":"p2","project_key":"CORE","issue_count":9007199254740993}`)
	exactRows := &fake.Rows{
		Data: [][]any{{
			"fact-exact-i64",
			"work_item.project_metadata",
			"jira:site:example",
			"gen-1",
			"reported",
			observed,
			"1.0.0",
			rawExact,
		}},
	}
	exactStore := NewPostgresEvidenceStoreWithReadStore(staticWorkItemReader{rows: exactRows})
	scanned, err := exactStore.queryWorkItemEvidenceRows(t.Context(), EvidenceFilter{
		ScopeID: "jira:site:example",
		Limit:   10,
	})
	if err != nil {
		t.Fatalf("queryWorkItemEvidenceRows() error = %v", err)
	}
	if len(scanned) != 1 {
		t.Fatalf("queryWorkItemEvidenceRows() len = %d, want 1", len(scanned))
	}
	if got, ok := scanned[0].Payload["issue_count"].(int64); !ok || got != wantIssueCount {
		t.Fatalf("payload[issue_count] = %T(%v), want int64(%d)", scanned[0].Payload["issue_count"], scanned[0].Payload["issue_count"], wantIssueCount)
	}
	decoded, err := workitemdecode.DecodeProjectMetadata(workitemdecode.DecodeInput{
		FactID:        scanned[0].FactID,
		SchemaVersion: scanned[0].SchemaVersion,
		Payload:       scanned[0].Payload,
	})
	if err != nil {
		t.Fatalf("DecodeProjectMetadata() error = %v", err)
	}
	if decoded.IssueCount == nil || *decoded.IssueCount != wantIssueCount {
		t.Fatalf("decoded.IssueCount = %v, want %d", decoded.IssueCount, wantIssueCount)
	}
}
