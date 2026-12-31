// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reader

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/overlay"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// FactReader is the narrow read port declarative rule packs load facts through.
// It carries no per-domain SQL: a rule pack names fact kinds and gets envelopes.
// A FactReader bound by Reader.WithSnapshot shares one REPEATABLE READ
// transaction and one overlay.Snapshot and must be called serially from one
// goroutine.
type FactReader interface {
	// ListFactsByKind returns the live (non-tombstone) facts of the given kinds
	// in one scope generation, ordered by fact_kind, then (observed_at,
	// fact_id). Kinds are trimmed, deduplicated and read in sorted order.
	ListFactsByKind(ctx context.Context, scopeID, generationID string, factKinds []string) ([]facts.Envelope, error)
	// ListActiveFactsByKinds returns the live facts of the given kinds from
	// the active generation of every scope, with delta-active scopes folded
	// over their base, ordered by fact_kind, scope_id, generation_id,
	// observed_at, fact_id. A delta-active scope whose base cannot be resolved
	// fails the read with *DeltaBaseRefusedError rather than returning
	// delta-only rows.
	ListActiveFactsByKinds(ctx context.Context, factKinds []string) ([]facts.Envelope, error)
}

// Env carries the dependencies of a Reader.
type Env struct {
	// DB is the Postgres query handle. A cross-scope read needs one that
	// supports read-only repeatable-read transactions.
	DB db.ExecQueryer
	// Instruments is optional; it is passed to the delta overlay.
	Instruments *telemetry.Instruments
	// Logger is optional; it receives refusal WARNs and read summaries.
	Logger *slog.Logger
	// PageSize bounds each keyset page; zero selects pgshared.ListFactsByKindPageSize.
	PageSize int
	// MaxRows bounds the total live rows materialized by one ListFactsByKind or
	// ListActiveFactsByKinds call across all requested kinds and pages; zero
	// selects DefaultMaxRows.
	MaxRows int
}

// Reader implements FactReader over Postgres.
type Reader struct {
	env      Env
	snapshot *overlay.Snapshot
}

var _ FactReader = (*Reader)(nil)

// New returns a Reader. Reads on the returned Reader each run in their own
// snapshot; use WithSnapshot to share one across several reads.
func New(env Env) *Reader {
	if env.PageSize <= 0 {
		env.PageSize = pgshared.ListFactsByKindPageSize
	}
	if env.MaxRows <= 0 {
		env.MaxRows = DefaultMaxRows
	}
	return &Reader{env: env}
}

// WithSnapshot runs read with a FactReader bound to one overlay.Snapshot: one
// read-only repeatable-read transaction shared by every read made through the
// argument, so a rule pack's inputs see one point-in-time view and the
// delta-target lookup runs once. Calling it on an already bound Reader reuses
// the enclosing snapshot. The bound FactReader shares that transaction and
// Snapshot and must be called serially from one goroutine.
func (r *Reader) WithSnapshot(ctx context.Context, read func(FactReader) error) error {
	if r.snapshot != nil {
		return read(r)
	}
	if r.env.DB == nil {
		return fmt.Errorf("fact reader database is required")
	}
	return overlay.WithSnapshot(ctx, r.overlayEnv(), func(snapshot *overlay.Snapshot) error {
		bound := &Reader{env: r.env, snapshot: snapshot}
		bound.env.DB = snapshot.Env().DB
		return read(bound)
	})
}

func (r *Reader) overlayEnv() overlay.Env {
	return overlay.Env{DB: r.env.DB, Instruments: r.env.Instruments, Logger: r.env.Logger}
}

// cleanKinds trims, drops blanks, sorts and deduplicates factKinds so reads
// are deterministic and each kind is read once.
func cleanKinds(factKinds []string) []string {
	cleaned := make([]string, 0, len(factKinds))
	for _, kind := range factKinds {
		if kind = strings.TrimSpace(kind); kind != "" {
			cleaned = append(cleaned, kind)
		}
	}
	slices.Sort(cleaned)
	return slices.Compact(cleaned)
}

// emptyCursor sorts before every real key: scope_id and fact_id are never
// empty and observed_at is never the zero time, so the first page of every
// read starts at the beginning through the same statement as later pages.
var emptyCursor = cursor{observedAt: time.Time{}}

type cursor struct {
	scopeID      string
	generationID string
	observedAt   time.Time
	factID       string
}

func cursorAfter(row facts.Envelope) cursor {
	return cursor{scopeID: row.ScopeID, generationID: row.GenerationID, observedAt: row.ObservedAt.UTC(), factID: row.FactID}
}
