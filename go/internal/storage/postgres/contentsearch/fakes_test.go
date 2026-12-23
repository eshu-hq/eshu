// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contentsearch

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// fakeDatabase answers the finalizer's two reads from mutable fields so a test
// can change the lifecycle row and queue between polls.
type fakeDatabase struct {
	mu          sync.Mutex
	stateFound  bool
	state       string
	buildAgeSec sql.NullFloat64
	drain       drainState
	stateReads  int
	drainReads  int
	readErr     error
}

func (f *fakeDatabase) set(found bool, state string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stateFound, f.state = found, state
}

func (f *fakeDatabase) setDrain(d drainState) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.drain = d
}

func (f *fakeDatabase) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.readErr != nil {
		return nil, f.readErr
	}
	switch {
	case strings.Contains(query, "FROM content_substring_index_state"):
		f.stateReads++
		if !f.stateFound {
			return &fakeRows{}, nil
		}
		return &fakeRows{values: [][]any{{f.state, f.buildAgeSec}}}, nil
	case strings.Contains(query, "FROM fact_work_items"):
		f.drainReads++
		d := f.drain
		return &fakeRows{values: [][]any{{d.HasContent, d.HasWork, d.HasOpenWork, d.HasCompletedProjectorWork, d.HasOpenSharedWork}}}, nil
	}
	return nil, fmt.Errorf("unexpected query %q", query)
}

func (f *fakeDatabase) Begin(context.Context) (db.Transaction, error) {
	return nil, errors.New("fake database does not begin transactions")
}

type fakeRows struct {
	values [][]any
	next   int
}

func (r *fakeRows) Next() bool {
	if r.next >= len(r.values) {
		return false
	}
	r.next++
	return true
}

func (r *fakeRows) Scan(dest ...any) error {
	row := r.values[r.next-1]
	if len(dest) != len(row) {
		return fmt.Errorf("scan %d destinations, row has %d", len(dest), len(row))
	}
	for i, value := range row {
		switch target := dest[i].(type) {
		case *string:
			*target = value.(string)
		case *bool:
			*target = value.(bool)
		case *sql.NullFloat64:
			*target = value.(sql.NullFloat64)
		default:
			return fmt.Errorf("unsupported destination %T", dest[i])
		}
	}
	return nil
}

func (r *fakeRows) Err() error   { return nil }
func (r *fakeRows) Close() error { return nil }

// fakeBuild records build calls; on ContentSearchIndexTryBuilt it publishes
// ready on the fake database like the real lifecycle does.
type fakeBuild struct {
	mu       sync.Mutex
	database *fakeDatabase
	outcome  postgres.ContentSearchIndexTryOutcome
	err      error
	calls    int
	block    chan struct{}
}

func (b *fakeBuild) run(ctx context.Context, _ db.Beginner) (postgres.ContentSearchIndexTryOutcome, error) {
	b.mu.Lock()
	b.calls++
	outcome, err, block := b.outcome, b.err, b.block
	b.mu.Unlock()
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return "", fmt.Errorf("build interrupted: %w", ctx.Err())
		}
	}
	if err != nil {
		return "", err
	}
	if outcome == postgres.ContentSearchIndexTryBuilt && b.database != nil {
		b.database.set(true, stateReady)
	}
	return outcome, nil
}

func (b *fakeBuild) callCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.calls
}

// fakeGate records Acquire calls and answers with a configured pause reason.
type fakeGate struct {
	mu       sync.Mutex
	loops    []string
	reason   string
	err      error
	released int
}

func (g *fakeGate) Acquire(_ context.Context, loopName string) (func(), string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.loops = append(g.loops, loopName)
	if g.err != nil {
		return nil, "probe_error", g.err
	}
	if g.reason != "" {
		return nil, g.reason, nil
	}
	return func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		g.released++
	}, "", nil
}

func (g *fakeGate) acquires() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.loops)
}

var drainedWithContent = drainState{HasContent: true, HasWork: true, HasCompletedProjectorWork: true}

func newTestFinalizer(database *fakeDatabase, build *fakeBuild, gate MaintenanceGate, options Options) *Finalizer {
	options.Build = build.run
	if gate != nil {
		options.Gate = gate
	}
	return NewFinalizer(database, options)
}

func tickN(t *testing.T, f *Finalizer, n int) []Result {
	t.Helper()
	results := make([]Result, 0, n)
	for range n {
		result, _ := f.Tick(context.Background())
		results = append(results, result)
	}
	return results
}
