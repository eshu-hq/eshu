// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package projector

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"

	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// TestHealZombieActiveGenerationMapsStatementError pins the production
// mapping behind the error outcome: any heal statement failure surfaces as
// outcome "error" with no healed generation, and the statement cause is
// returned alongside the result so the ERROR log can name it. A closed
// handle fails hermetically, without touching the network.
func TestHealZombieActiveGenerationMapsStatementError(t *testing.T) {
	database, err := sql.Open("pgx", "postgres://localhost:1/closed?sslmode=disable")
	if err != nil {
		t.Fatalf("open handle: %v", err)
	}
	if err := database.Close(); err != nil {
		t.Fatalf("close handle: %v", err)
	}
	queue := NewProjectorQueue(pgshared.SQLDB{DB: database}, "closed-owner", time.Minute)
	got, healErr := queue.HealZombieActiveGeneration(context.Background(), "scope-x", "gen-x", time.Now().UTC())
	if got.Outcome != zombieHealOutcomeError || got.HealedGenerationID != "" {
		t.Fatalf("heal on closed db = %+v, want outcome error with no healed generation", got)
	}
	if healErr == nil {
		t.Fatal("heal on closed db returned nil error, want the statement cause")
	}
}

// TestRecordZombieHealEmitsClosedOutcomes pins the heal counter's wire
// contract: every outcome label, including error, emits exactly, and nil
// instruments stay silent.
func TestRecordZombieHealEmitsClosedOutcomes(t *testing.T) {
	instruments, reader := newEnqueueInstruments(t)
	ctx := context.Background()
	for _, outcome := range []string{
		ZombieHealOutcomeHealed,
		zombieHealOutcomeSkippedInFlight,
		zombieHealOutcomeSkippedAlreadyOpen,
		zombieHealOutcomeSkippedNoMarker,
		zombieHealOutcomeSkippedNoActive,
		zombieHealOutcomeError,
	} {
		recordZombieHeal(ctx, instruments, outcome)
	}
	recordZombieHeal(ctx, nil, ZombieHealOutcomeHealed)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("collect metrics: %v", err)
	}
	counts := map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "eshu_dp_projector_zombie_heal_total" {
				continue
			}
			for _, dp := range m.Data.(metricdata.Sum[int64]).DataPoints {
				for _, attr := range dp.Attributes.ToSlice() {
					if string(attr.Key) == telemetry.MetricDimensionOutcome {
						counts[attr.Value.AsString()] += dp.Value
					}
				}
			}
		}
	}
	for _, outcome := range []string{
		ZombieHealOutcomeHealed,
		zombieHealOutcomeSkippedInFlight,
		zombieHealOutcomeSkippedAlreadyOpen,
		zombieHealOutcomeSkippedNoMarker,
		zombieHealOutcomeSkippedNoActive,
		zombieHealOutcomeError,
	} {
		if counts[outcome] != 1 {
			t.Fatalf("outcome %q count = %d, want 1 (all: %v)", outcome, counts[outcome], counts)
		}
	}
}

func TestHealZombieActiveGenerationNotifiesProjectorOnlyWhenHealed(t *testing.T) {
	t.Parallel()

	t.Run("healed emits pg_notify", func(t *testing.T) {
		t.Parallel()
		db := &fakeExecQueryer{
			queryResponses: []queueFakeRows{{rows: [][]any{{sql.NullString{String: "gen-active", Valid: true}, ZombieHealOutcomeHealed}}}},
		}
		queue := ProjectorQueue{database: db}
		got, err := queue.HealZombieActiveGeneration(context.Background(), "scope-zh", "gen-old", time.Now().UTC())
		if err != nil {
			t.Fatalf("HealZombieActiveGeneration() error = %v", err)
		}
		if got.Outcome != ZombieHealOutcomeHealed || got.HealedGenerationID != "gen-active" {
			t.Fatalf("got = %+v, want healed gen-active", got)
		}
		if len(db.execs) != 1 || !strings.Contains(db.execs[0].query, "pg_notify") {
			t.Fatalf("execs = %+v, want single pg_notify wake", db.execs)
		}
	})

	t.Run("healed releases the heal rows before the wake", func(t *testing.T) {
		t.Parallel()
		db := &healPoolQueryer{fakeExecQueryer: &fakeExecQueryer{
			queryResponses: []queueFakeRows{{rows: [][]any{{sql.NullString{String: "gen-active", Valid: true}, ZombieHealOutcomeHealed}}}},
		}}
		queue := ProjectorQueue{database: db}
		got, err := queue.HealZombieActiveGeneration(context.Background(), "scope-zh", "gen-old", time.Now().UTC())
		if err != nil {
			t.Fatalf("HealZombieActiveGeneration() error = %v", err)
		}
		if got.Outcome != ZombieHealOutcomeHealed || got.HealedGenerationID != "gen-active" {
			t.Fatalf("got = %+v, want healed gen-active", got)
		}
		if len(db.openRowsAtExec) != 1 {
			t.Fatalf("execs seen = %d, want single pg_notify wake", len(db.openRowsAtExec))
		}
		if db.openRowsAtExec[0] != 0 {
			t.Fatalf("heal rows still open when the pg_notify wake ran (%d open): "+
				"a one-connection pool waits forever for the wake's connection", db.openRowsAtExec[0])
		}
	})

	t.Run("skipped does not emit pg_notify", func(t *testing.T) {
		t.Parallel()
		db := &fakeExecQueryer{
			queryResponses: []queueFakeRows{{rows: [][]any{{sql.NullString{}, zombieHealOutcomeSkippedAlreadyOpen}}}},
		}
		queue := ProjectorQueue{database: db}
		got, err := queue.HealZombieActiveGeneration(context.Background(), "scope-zh", "gen-old", time.Now().UTC())
		if err != nil {
			t.Fatalf("HealZombieActiveGeneration() error = %v", err)
		}
		if got.Outcome != zombieHealOutcomeSkippedAlreadyOpen {
			t.Fatalf("got = %+v, want skipped_already_open", got)
		}
		if len(db.execs) != 0 {
			t.Fatalf("execs = %+v, want none when heal skipped", db.execs)
		}
	})
}

// healPoolQueryer models a pool's connection accounting on top of the
// shared fake: every result set QueryContext returns counts as one held
// connection until it is closed, and each ExecContext records how many were
// still held when it arrived. A non-zero count on a one-connection pool is a
// call that waits on itself (#12075).
type healPoolQueryer struct {
	*fakeExecQueryer
	openRows       int
	openRowsAtExec []int
}

func (q *healPoolQueryer) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	rows, err := q.fakeExecQueryer.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	q.openRows++
	return &healHeldRows{Rows: rows, owner: q}, nil
}

func (q *healPoolQueryer) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	q.openRowsAtExec = append(q.openRowsAtExec, q.openRows)
	return q.fakeExecQueryer.ExecContext(ctx, query, args...)
}

// healHeldRows releases its owner's held connection on the first Close,
// as database/sql does; later Closes are no-ops.
type healHeldRows struct {
	db.Rows
	owner  *healPoolQueryer
	closed bool
}

func (r *healHeldRows) Close() error {
	if !r.closed {
		r.closed = true
		r.owner.openRows--
	}
	return r.Rows.Close()
}
