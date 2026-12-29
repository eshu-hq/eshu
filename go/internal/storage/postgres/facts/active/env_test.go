// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package active

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

func factRow(factID, factKind string, observedAt time.Time, payloadJSON string) []any {
	return []any{
		factID,
		"scope-1",
		"gen-1",
		factKind,
		"key-" + factID,
		"1.0.0",
		"git",
		int64(1),
		"high",
		"git",
		"src-" + factID,
		"https://example.com/" + factID,
		"rec-" + factID,
		observedAt,
		false,
		[]byte(payloadJSON),
	}
}

func makeFactRows(prefix, factKind string, count int, start time.Time) [][]any {
	out := make([][]any, count)
	for i := range count {
		id := fmt.Sprintf("%s-%04d", prefix, i)
		out[i] = factRow(id, factKind, start.Add(time.Duration(i)*time.Second), `{"ok":true}`)
	}
	return out
}

func supportFactID(scopeID, digest string, suffixByte byte) string {
	support := make([]byte, 32)
	support[31] = suffixByte
	return ContainerImageIdentitySupportFactIDPrefix +
		hex.EncodeToString([]byte(scopeID)) + ":" +
		hex.EncodeToString([]byte(digest)) + ":" +
		hex.EncodeToString(support)
}

type fakeLSNReader struct {
	queryer db.Queryer
	calls   int
	lastLSN string
	err     error
}

func (f *fakeLSNReader) ReadAtOrAfterLSN(
	ctx context.Context,
	minLSN string,
	fn func(context.Context, db.Queryer) error,
) error {
	f.calls++
	f.lastLSN = minLSN
	if f.err != nil {
		return f.err
	}
	return fn(ctx, f.queryer)
}

func TestProtectedImpactStaticFactSQL(t *testing.T) {
	t.Parallel()

	stmt := "SELECT 1 FROM fact_records AS fact WHERE fact.is_tombstone = FALSE"
	got, err := ProtectedImpactStaticFactSQL(false, stmt)
	if err != nil || got != stmt {
		t.Fatalf("ProtectedImpactStaticFactSQL(false) = (%q, %v), want passthrough", got, err)
	}

	got, err = ProtectedImpactStaticFactSQL(true, stmt)
	if err != nil {
		t.Fatalf("ProtectedImpactStaticFactSQL(true) error = %v", err)
	}
	wantSub := "WHERE fact.scope_id NOT LIKE 'image://derived/%'\n  AND fact.is_tombstone = FALSE"
	if !strings.Contains(got, wantSub) {
		t.Fatalf("ProtectedImpactStaticFactSQL(true) = %q, want %q", got, wantSub)
	}

	twoBranch := "SELECT 1 FROM fact_records AS fact WHERE fact.a = 1 UNION ALL SELECT 2 FROM fact_records AS fact WHERE fact.b = 2"
	got, err = ProtectedImpactStaticFactSQL(true, twoBranch)
	if err != nil {
		t.Fatalf("two-branch error = %v", err)
	}
	if strings.Count(got, "image://derived/%") != 2 {
		t.Fatalf("expected 2 derived exclusions, got %q", got)
	}

	for name, bad := range map[string]string{
		"no branches":      "SELECT 1 FROM other_table WHERE fact.a = 1",
		"mismatched count": "SELECT 1 FROM fact_records AS fact WHERE a = 1",
		"extra where":      "SELECT 1 FROM fact_records AS fact WHERE fact.a = 1 AND WHERE fact.b = 2",
	} {
		if _, err := ProtectedImpactStaticFactSQL(true, bad); err == nil {
			t.Fatalf("%s: expected error for unsupported query shape", name)
		}
	}
}

func TestEnvActiveLSNReader(t *testing.T) {
	t.Parallel()

	lsn := &fakeLSNReader{}
	if got := (Env{LSN: lsn, StaticSnapshot: false}).activeLSNReader(); got != lsn {
		t.Fatalf("activeLSNReader() = %v, want lsn", got)
	}
	if got := (Env{LSN: lsn, StaticSnapshot: true}).activeLSNReader(); got != nil {
		t.Fatalf("activeLSNReader() with StaticSnapshot=true = %v, want nil", got)
	}
}

func TestListActiveStreamingFactRows(t *testing.T) {
	t.Parallel()

	ts := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	q := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			{Data: [][]any{factRow("f-1", "repository", ts, `{"name":"a"}`)}},
		},
	}
	got, err := ListActiveStreamingFactRows(context.Background(), q, "SELECT 1", "stream test")
	if err != nil || len(got) != 1 || got[0].FactID != "f-1" {
		t.Fatalf("ListActiveStreamingFactRows() = (%v, %v), want 1 row f-1", got, err)
	}

	wantErr := errors.New("boom")
	for name, resp := range map[string]fake.Rows{
		"query err": {FailWith: wantErr},
		"scan err":  {Data: [][]any{{"wrong-column-count"}}},
		"rows err":  {Data: [][]any{factRow("f-1", "repository", ts, `{}`)}, IterErr: wantErr},
	} {
		fq := &fake.ExecQueryer{QueryResponses: []fake.Rows{resp}}
		_, err := ListActiveStreamingFactRows(context.Background(), fq, "SELECT 1", "stream test")
		if err == nil || !strings.Contains(err.Error(), "stream test") || errors.Unwrap(err) == nil {
			t.Fatalf("%s: error = %v, want wrapped labeled error", name, err)
		}
	}
}

func TestListActiveKeysetFactPages(t *testing.T) {
	t.Parallel()

	ts := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	fullPage := makeFactRows("w", "oci_registry.warning", pgshared.ListFactsByKindPageSize, ts)
	tailPage := [][]any{factRow("w-tail", "oci_registry.warning", ts.Add(time.Hour), `{}`)}

	q := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			{Data: fullPage},
			{Data: tailPage},
		},
	}
	got, err := ListActiveKeysetFactPages(context.Background(), q, "SELECT keyset", "keyset test")
	if err != nil {
		t.Fatalf("ListActiveKeysetFactPages() error = %v", err)
	}
	if len(got) != pgshared.ListFactsByKindPageSize+1 {
		t.Fatalf("len(got) = %d, want %d", len(got), pgshared.ListFactsByKindPageSize+1)
	}
	if len(q.Queries) != 2 {
		t.Fatalf("queries = %d, want 2", len(q.Queries))
	}
	if q.Queries[0].Args[0] != nil || q.Queries[0].Args[1] != "" || q.Queries[0].Args[2] != pgshared.ListFactsByKindPageSize {
		t.Fatalf("first page args = %#v", q.Queries[0].Args)
	}
	wantLastTime := ts.Add(time.Duration(pgshared.ListFactsByKindPageSize-1) * time.Second).UTC()
	wantLastID := fmt.Sprintf("w-%04d", pgshared.ListFactsByKindPageSize-1)
	if q.Queries[1].Args[0] != wantLastTime || q.Queries[1].Args[1] != wantLastID {
		t.Fatalf("second page cursor args = %#v, want (%v, %q)", q.Queries[1].Args, wantLastTime, wantLastID)
	}

	wantErr := errors.New("keyset boom")
	for name, resp := range map[string]fake.Rows{
		"query err": {FailWith: wantErr},
		"scan err":  {Data: [][]any{{"bad"}}},
		"rows err":  {Data: tailPage, IterErr: wantErr},
	} {
		fq := &fake.ExecQueryer{QueryResponses: []fake.Rows{resp}}
		if _, err := ListActiveKeysetFactPages(context.Background(), fq, "SELECT keyset", "keyset test"); err == nil || errors.Unwrap(err) == nil {
			t.Fatalf("%s: expected wrapped error, got %v", name, err)
		}
	}
}

func TestQueryEpochWithQuery(t *testing.T) {
	t.Parallel()

	ts := time.Date(2026, 6, 1, 13, 0, 0, 0, time.UTC)
	q := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			{Data: [][]any{{int64(7), sql.NullTime{Time: ts, Valid: true}, "abc123"}}},
			{Data: [][]any{{int64(0), sql.NullTime{Valid: false}, ""}}},
		},
	}
	epoch, err := QueryEpochWithQuery(context.Background(), q, "SELECT epoch")
	if err != nil {
		t.Fatalf("QueryEpochWithQuery() error = %v", err)
	}
	if epoch.Count != 7 || !epoch.MaxObservedAt.Equal(ts) || epoch.ActiveFingerprint != "abc123" {
		t.Fatalf("epoch = %+v", epoch)
	}
	empty, err := QueryEpochWithQuery(context.Background(), q, "SELECT epoch")
	if err != nil || empty.Count != 0 || !empty.MaxObservedAt.IsZero() || empty.ActiveFingerprint != "" {
		t.Fatalf("empty epoch = (%+v, %v)", empty, err)
	}

	for name, resp := range map[string]fake.Rows{
		"query err": {FailWith: errors.New("db fail")},
		"no rows":   {Data: nil},
		"scan err":  {Data: [][]any{{"not-int"}}},
		"rows err":  {Data: [][]any{{int64(1), sql.NullTime{}, "fp"}}, IterErr: errors.New("iter fail")},
	} {
		fq := &fake.ExecQueryer{QueryResponses: []fake.Rows{resp}}
		if _, err := QueryEpochWithQuery(context.Background(), fq, "SELECT epoch"); err == nil {
			t.Fatalf("%s: expected error", name)
		}
	}
}
