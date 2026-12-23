// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
)

// TestDecodeFindingRowPreservesExactInt64 proves a reachability trace_count
// above 2^53 stays exact through intPointerVal instead of rounding through
// the float64 a plain json.Unmarshal produces.
func TestDecodeFindingRowPreservesExactInt64(t *testing.T) {
	t.Parallel()

	const wantTraces = 9007199254740993
	raw := []byte(`{"cve_id":"CVE-2026-0001","reachability":{"state":"reachable","trace_count":9007199254740993}}`)
	row, err := DecodeFindingRow("fact-1", "reported", raw)
	if err != nil {
		t.Fatalf("DecodeFindingRow() error = %v", err)
	}
	if row.Reachability == nil {
		t.Fatal("Reachability = nil, want decoded reachability")
	}
	if row.Reachability.TraceCount == nil || *row.Reachability.TraceCount != wantTraces {
		t.Fatalf("TraceCount = %v, want %d", row.Reachability.TraceCount, wantTraces)
	}
}

// TestDecodeFindingRowExactIntFields proves the integer finding fields
// (priority score, dependency depth, one priority contribution, and the
// EOL snapshot age) stay exact above 2^53 instead of rounding through a
// float64 round-trip on their way into int fields.
func TestDecodeFindingRowExactIntFields(t *testing.T) {
	t.Parallel()

	const wantExact = 9007199254740993
	raw := []byte(`{
		"cve_id":"CVE-2026-0001",
		"priority_score":9007199254740993,
		"dependency_depth":9007199254740993,
		"priority_contributions":[{"reason_code":"exact","contribution":9007199254740993}],
		"eol_risk":{"status":"eol","snapshot_age_days":9007199254740993}
	}`)
	row, err := DecodeFindingRow("fact-1", "reported", raw)
	if err != nil {
		t.Fatalf("DecodeFindingRow() error = %v", err)
	}
	if row.PriorityScore != wantExact {
		t.Fatalf("PriorityScore = %d, want %d", row.PriorityScore, wantExact)
	}
	if row.DependencyDepth != wantExact {
		t.Fatalf("DependencyDepth = %d, want %d", row.DependencyDepth, wantExact)
	}
	if len(row.PriorityContributions) != 1 || row.PriorityContributions[0].Contribution != wantExact {
		t.Fatalf("PriorityContributions = %+v, want one contribution of %d", row.PriorityContributions, wantExact)
	}
	if row.EOLRisk == nil || row.EOLRisk.SnapshotAgeDays != wantExact {
		t.Fatalf("EOLRisk = %+v, want snapshot_age_days %d", row.EOLRisk, wantExact)
	}
}

// exactEvidenceRows serves one evidence row in the loader's column order
// with a payload carrying a >2^53 integer.
type exactEvidenceRows struct {
	done bool
}

func (r *exactEvidenceRows) Next() bool {
	if r.done {
		return false
	}
	r.done = true
	return true
}

func (r *exactEvidenceRows) Scan(dest ...any) error {
	*dest[0].(*string) = "fact-exact"
	*dest[1].(*string) = "vulnerability.advisory"
	*dest[2].(*sql.NullString) = sql.NullString{String: "osv", Valid: true}
	*dest[3].(*sql.NullString) = sql.NullString{String: "exact", Valid: true}
	*dest[4].(*sql.NullTime) = sql.NullTime{Time: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), Valid: true}
	*dest[5].(*sql.NullString) = sql.NullString{}
	*dest[6].(*[]byte) = []byte(`{"exact_metric":9007199254740993}`)
	return nil
}
func (r *exactEvidenceRows) Err() error   { return nil }
func (r *exactEvidenceRows) Close() error { return nil }

type exactEvidenceQueryer struct{}

func (exactEvidenceQueryer) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return &exactEvidenceRows{}, nil
}

// TestLoadEvidenceFactsPreservesExactInt64 proves an evidence fact payload
// integer above 2^53 stays exact in the loaded EvidenceFact payload map.
func TestLoadEvidenceFactsPreservesExactInt64(t *testing.T) {
	t.Parallel()

	const wantMetric int64 = 9007199254740993
	store := PostgresFindingStore{reader: exactEvidenceQueryer{}}
	facts, truncated, err := store.loadSupplyChainImpactEvidenceFacts(
		context.Background(), []string{"fact-exact"},
	)
	if err != nil {
		t.Fatalf("loadSupplyChainImpactEvidenceFacts() error = %v", err)
	}
	if truncated || len(facts) != 1 {
		t.Fatalf("facts = %d truncated=%v, want one untruncated fact", len(facts), truncated)
	}
	if got, ok := facts[0].Payload["exact_metric"].(int64); !ok || got != wantMetric {
		t.Fatalf("Payload[exact_metric] = %T(%v), want int64(%d)",
			facts[0].Payload["exact_metric"], facts[0].Payload["exact_metric"], wantMetric)
	}
}

// exactRuntimeQueryer serves one canned result set to a db.Queryer port.
type exactRuntimeQueryer struct {
	rows *fake.Rows
}

func (q exactRuntimeQueryer) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return q.rows, nil
}

// TestListRuntimeContextWithExactInt64Ballast proves a runtime-context
// payload carrying a >2^53 integer still contributes its string workload
// identity. The context readers consume only strings, so the pin is that
// this persisted-fact decode goes through the exact decoder without
// losing the row.
func TestListRuntimeContextWithExactInt64Ballast(t *testing.T) {
	t.Parallel()

	rows := &fake.Rows{Data: [][]any{{
		WorkloadIdentityFactKindQuery, "scope-1",
		[]byte(`{"workload_id":"workload:api","exact_metric":9007199254740993}`), "repo-1",
	}}}
	store := PostgresFindingStore{reader: exactRuntimeQueryer{rows: rows}}
	out, err := store.ListSupplyChainImpactRuntimeContext(
		context.Background(), []string{"repo-1"}, nil, nil,
	)
	if err != nil {
		t.Fatalf("ListSupplyChainImpactRuntimeContext() error = %v", err)
	}
	ctx, ok := out["repo-1"]
	if !ok || len(ctx.WorkloadIDs) != 1 || ctx.WorkloadIDs[0] != "workload:api" {
		t.Fatalf("runtime context = %+v, want repo-1 with workload:api", out)
	}
}
