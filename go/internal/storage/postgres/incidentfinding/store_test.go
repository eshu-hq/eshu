// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incidentfinding

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	bridge "github.com/eshu-hq/eshu/go/internal/reducer/incidentfinding"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// fakeRows is a one-row cursor for the lookup scan.
type fakeRows struct {
	done bool
}

// Next reports the single seeded row once.
func (r *fakeRows) Next() bool {
	if r.done {
		return false
	}
	r.done = true
	return true
}

// Scan fills the incident evidence columns in lookup order.
func (r *fakeRows) Scan(dest ...any) error {
	values := []string{
		"incident:pagerduty:P1", "pagerduty:svc", "gen-1", "GuardDuty finding",
		"arn:aws:guardduty:us-east-1:123456789012:detector/d1/finding/abc", "",
	}
	for i, v := range values {
		cell, ok := dest[i].(*string)
		if !ok {
			return sql.ErrNoRows
		}
		*cell = v
	}
	cell, ok := dest[6].(*sql.NullTime)
	if !ok {
		return sql.ErrNoRows
	}
	*cell = sql.NullTime{Time: time.Date(2026, 12, 8, 16, 5, 0, 0, time.UTC), Valid: true}
	return nil
}

// Err reports no cursor error.
func (r *fakeRows) Err() error { return nil }

// Close is a no-op.
func (r *fakeRows) Close() error { return nil }

// fakeDB records execs and serves the seeded lookup row.
type fakeDB struct {
	execs []string
}

// ExecContext records the SQL text.
func (f *fakeDB) ExecContext(_ context.Context, query string, _ ...any) (sql.Result, error) {
	f.execs = append(f.execs, query)
	return nil, nil
}

// QueryContext returns the seeded row.
func (f *fakeDB) QueryContext(_ context.Context, _ string, _ ...any) (db.Rows, error) {
	return &fakeRows{}, nil
}

// TestReplaceDeletesThenInserts pins the replace order: the scope
// generation delete runs before any insert, so a replay never duplicates.
func TestReplaceDeletesThenInserts(t *testing.T) {
	t.Parallel()
	fake := &fakeDB{}
	store := NewStore(fake)
	row := bridge.KeyRow{FindingKey: "k1", Incident: bridge.IncidentEvidence{
		IncidentUID: "incident:pagerduty:P1", ScopeID: "pagerduty:svc", GenerationID: "gen-1",
	}}
	if err := store.ReplaceIncidentKeys(context.Background(), "pagerduty:svc", "gen-1", []bridge.KeyRow{row}); err != nil {
		t.Fatal(err)
	}
	if len(fake.execs) != 2 || !strings.HasPrefix(fake.execs[0], "DELETE") || !strings.Contains(fake.execs[1], "ON CONFLICT") {
		t.Fatalf("execs = %v, want DELETE then upsert INSERT", fake.execs)
	}
}

// TestLookupDecodesEvidence proves the lookup round-trips the incident
// evidence the finding-side re-match needs.
func TestLookupDecodesEvidence(t *testing.T) {
	t.Parallel()
	store := NewStore(&fakeDB{})
	got, err := store.IncidentsForFindingKeys(context.Background(), []string{"k1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].IncidentUID != "incident:pagerduty:P1" || got[0].CreatedAt.IsZero() {
		t.Fatalf("lookup = %+v, want the seeded incident with its time", got)
	}
}

// TestLookupEmptyKeysSkipsQuery proves an empty key set never hits the DB.
func TestLookupEmptyKeysSkipsQuery(t *testing.T) {
	t.Parallel()
	store := NewStore(&fakeDB{})
	got, err := store.IncidentsForFindingKeys(context.Background(), nil)
	if err != nil || got != nil {
		t.Fatalf("lookup = %v err=%v, want nil", got, err)
	}
}
