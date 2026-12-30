// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package producer

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	securityalert "github.com/eshu-hq/eshu/go/internal/reducer/security/alert"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// The store satisfies the reconciliation handler's port; a signature drift
// fails to compile.
var _ securityalert.ImpactProducerReadiness = ImpactStore{}

// The store also satisfies the impact handler's #11105 attachment port.
var _ supplychaincore.SBOMAttachmentReadiness = ImpactStore{}

// TestSBOMAttestationAttachmentStateBindsTheAttachmentDomain pins that the
// #11105 probe runs the shared statement with $3 bound to the attachment
// domain and maps the row like the impact probe.
func TestSBOMAttestationAttachmentStateBindsTheAttachmentDomain(t *testing.T) {
	t.Parallel()

	fake := &fakeQueryer{rows: [][]any{{0, 1, 0, 0, 0, 0, 1, nil}}}
	got, err := ImpactStore{DB: fake}.SBOMAttestationAttachmentState(context.Background(), " scope-a ", "gen-1")
	if err != nil {
		t.Fatalf("SBOMAttestationAttachmentState() error = %v", err)
	}
	if got.Retrying != 1 || got.Total != 1 || !got.NewestInFlightWorkableAt.IsZero() {
		t.Fatalf("SBOMAttestationAttachmentState() = %+v, want 1 retrying of 1 with a NULL anchor", got)
	}
	if fake.query != ImpactProducerStateQuery {
		t.Fatalf("query is not the shared ImpactProducerStateQuery:\n%s", fake.query)
	}
	if len(fake.args) != 3 || fake.args[0] != "scope-a" || fake.args[1] != "gen-1" || fake.args[2] != "sbom_attestation_attachment" {
		t.Fatalf("args = %v, want [scope-a gen-1 sbom_attestation_attachment]", fake.args)
	}
}

func TestImpactProducerStateMapsTheAggregateRow(t *testing.T) {
	t.Parallel()

	workableAt := time.Date(2026, time.October, 15, 11, 59, 0, 0, time.UTC)
	fake := &fakeQueryer{rows: [][]any{{1, 2, 0, 1, 2, 1, 7, workableAt}}}

	got, err := ImpactStore{DB: fake}.ImpactProducerState(context.Background(), "scope-a", "gen-1")
	if err != nil {
		t.Fatalf("ImpactProducerState() error = %v", err)
	}
	want := securityalert.ImpactProducerState{
		Pending: 1, Retrying: 2, Claimed: 0, Running: 1, Succeeded: 2, Failed: 1, Total: 7,
		NewestInFlightWorkableAt: workableAt,
	}
	if got != want {
		t.Fatalf("ImpactProducerState() = %+v, want %+v", got, want)
	}
	if got.InFlight() != 4 {
		t.Fatalf("InFlight() = %d, want 4", got.InFlight())
	}
	if len(fake.args) != 3 || fake.args[0] != "scope-a" || fake.args[1] != "gen-1" || fake.args[2] != "supply_chain_impact" {
		t.Fatalf("args = %v, want [scope-a gen-1 supply_chain_impact]", fake.args)
	}
	for _, want := range []string{
		"count(*) FILTER (WHERE work.status = 'succeeded')",
		"count(*) FILTER (WHERE work.status IN ('dead_letter', 'failed'))",
		"work.scope_id = $1",
		"work.generation_id = $2",
		"work.stage = 'reducer'",
		"work.domain = $3",
	} {
		if !strings.Contains(fake.query, want) {
			t.Fatalf("query missing %q:\n%s", want, fake.query)
		}
	}
	if strings.Contains(fake.query, "updated_at") {
		t.Fatalf("query must anchor on last-workable columns, never updated_at:\n%s", fake.query)
	}
}

func TestImpactProducerStateTreatsNoWorkAsTerminal(t *testing.T) {
	t.Parallel()

	fake := &fakeQueryer{rows: [][]any{{0, 0, 0, 0, 0, 0, 0, nil}}}
	got, err := ImpactStore{DB: fake}.ImpactProducerState(context.Background(), "scope-a", "gen-1")
	if err != nil {
		t.Fatalf("ImpactProducerState() error = %v", err)
	}
	if got.InFlight() != 0 || got.Total != 0 || !got.NewestInFlightWorkableAt.IsZero() {
		t.Fatalf("ImpactProducerState() = %+v, want the zero state", got)
	}
	if got.Settled() {
		t.Fatal("Settled() = true for no impact work, want false: no producer ran, so no-match is not proven (#8956)")
	}
}

// TestImpactProducerStateSettledNeedsEveryRowSucceeded pins the #8956 genuine
// no-match rule: the producer ran and every row of the generation succeeded.
func TestImpactProducerStateSettledNeedsEveryRowSucceeded(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name  string
		state securityalert.ImpactProducerState
		want  bool
	}{
		{"all succeeded", securityalert.ImpactProducerState{Succeeded: 2, Total: 2}, true},
		{"none enqueued", securityalert.ImpactProducerState{}, false},
		{"dead-lettered", securityalert.ImpactProducerState{Succeeded: 1, Failed: 1, Total: 2}, false},
		{"superseded or other terminal", securityalert.ImpactProducerState{Succeeded: 1, Total: 2}, false},
		{"still pending", securityalert.ImpactProducerState{Pending: 1, Succeeded: 1, Total: 2}, false},
	} {
		if got := tc.state.Settled(); got != tc.want {
			t.Fatalf("%s: Settled() = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// An unanswerable question is an error, never an empty state: an empty state
// reads as "no impact work in flight" and would let the handler spend attempts
// or give up while the producer is still running.
func TestImpactProducerStateErrorsInsteadOfAnsweringEmpty(t *testing.T) {
	t.Parallel()

	if _, err := (ImpactStore{}).ImpactProducerState(context.Background(), "scope-a", "gen-1"); err == nil {
		t.Fatal("nil database: error = nil, want an error")
	}
	if _, err := (ImpactStore{DB: &fakeQueryer{err: context.DeadlineExceeded}}).
		ImpactProducerState(context.Background(), "scope-a", "gen-1"); err == nil {
		t.Fatal("query failure: error = nil, want an error")
	}
	if _, err := (ImpactStore{DB: &fakeQueryer{}}).
		ImpactProducerState(context.Background(), "scope-a", "gen-1"); err == nil {
		t.Fatal("no row: error = nil, want an error (an aggregate always returns one row)")
	}
	if _, err := (ImpactStore{DB: &fakeQueryer{}}).
		ImpactProducerState(context.Background(), " ", "gen-1"); err == nil {
		t.Fatal("blank scope: error = nil, want an error")
	}
}

// wrappingProducerRows is a db.Rows stand-in whose iteration and scan
// failures are staged per call. The shared fakeQueryer always reports a nil
// iteration error, which leaves the producerState rows.Err branches
// unreachable; this fake stages one.
type wrappingProducerRows struct {
	rows    [][]any
	index   int
	scanErr error
	iterErr error
}

func (r *wrappingProducerRows) Next() bool { return r.index < len(r.rows) }

func (r *wrappingProducerRows) Scan(dest ...any) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	if r.index >= len(r.rows) {
		return errors.New("wrappingProducerRows: Scan without row")
	}
	row := r.rows[r.index]
	if len(dest) != len(row) {
		return fmt.Errorf("wrappingProducerRows: scan destination count = %d, want %d", len(dest), len(row))
	}
	for i := range dest {
		switch target := dest[i].(type) {
		case *int:
			value, ok := row[i].(int)
			if !ok {
				return fmt.Errorf("wrappingProducerRows: row[%d] type = %T, want int", i, row[i])
			}
			*target = value
		case *sql.NullTime:
			value, ok := row[i].(sql.NullTime)
			if !ok {
				return fmt.Errorf("wrappingProducerRows: row[%d] type = %T, want sql.NullTime", i, row[i])
			}
			*target = value
		default:
			return fmt.Errorf("wrappingProducerRows: unsupported scan target %T", dest[i])
		}
	}
	r.index++
	return nil
}

func (r *wrappingProducerRows) Err() error { return r.iterErr }

func (r *wrappingProducerRows) Close() error { return nil }

// wrappingProducerQueryer answers one producerState QueryContext call with
// either a staged error or staged rows, so each failing branch can assert
// errors.Is against the staged cause.
type wrappingProducerQueryer struct {
	queryErr error
	rows     db.Rows
}

func (q *wrappingProducerQueryer) QueryContext(_ context.Context, _ string, _ ...any) (db.Rows, error) {
	if q.queryErr != nil {
		return nil, q.queryErr
	}
	return q.rows, nil
}

// TestImpactProducerStateWrapsErrorChain pins %w wrapping on every
// producerState failure: a caller matching on the query, iteration, scan,
// or tail error with errors.Is must see the driver cause. It kills the four
// producerState errwrap mutants (:109/:114/:122/:128).
func TestImpactProducerStateWrapsErrorChain(t *testing.T) {
	t.Parallel()

	boom := errors.New("producer state boom")
	t.Run("query", func(t *testing.T) {
		t.Parallel()
		_, err := ImpactStore{DB: &wrappingProducerQueryer{queryErr: boom}}.ImpactProducerState(context.Background(), "scope-a", "gen-1")
		if !errors.Is(err, boom) {
			t.Fatalf("query error = %v, want it to wrap %v", err, boom)
		}
	})
	t.Run("iteration", func(t *testing.T) {
		t.Parallel()
		rows := &wrappingProducerRows{iterErr: boom}
		_, err := ImpactStore{DB: &wrappingProducerQueryer{rows: rows}}.ImpactProducerState(context.Background(), "scope-a", "gen-1")
		if !errors.Is(err, boom) {
			t.Fatalf("iteration error = %v, want it to wrap %v", err, boom)
		}
	})
	t.Run("scan", func(t *testing.T) {
		t.Parallel()
		rows := &wrappingProducerRows{rows: [][]any{{0}}, scanErr: boom}
		_, err := ImpactStore{DB: &wrappingProducerQueryer{rows: rows}}.ImpactProducerState(context.Background(), "scope-a", "gen-1")
		if !errors.Is(err, boom) {
			t.Fatalf("scan error = %v, want it to wrap %v", err, boom)
		}
	})
	t.Run("tail", func(t *testing.T) {
		t.Parallel()
		rows := &wrappingProducerRows{
			rows:    [][]any{{1, 2, 0, 1, 2, 1, 7, sql.NullTime{}}},
			iterErr: boom,
		}
		_, err := ImpactStore{DB: &wrappingProducerQueryer{rows: rows}}.ImpactProducerState(context.Background(), "scope-a", "gen-1")
		if !errors.Is(err, boom) {
			t.Fatalf("tail error = %v, want it to wrap %v", err, boom)
		}
	})
}
