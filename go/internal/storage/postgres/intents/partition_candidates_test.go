// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package intents

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"

	"github.com/eshu-hq/eshu/go/internal/reducer/code/call/projection"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	sharedintent "github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/model"
	worker "github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/worker"
)

// The shared intent store backs both the dedicated code-call runner and the
// generic shared projection runner, so it must satisfy the indexed and unhashed
// candidate reader contracts for each. Locking these at compile time prevents a
// future signature drift from silently dropping the generic runner back to the
// in-memory domain scan.
var (
	_ projection.PartitionCandidateReader = (*SharedIntentStore)(nil)
	_ projection.UnhashedCandidateReader  = (*SharedIntentStore)(nil)
	_ projection.RefreshFenceLookup       = (*SharedIntentStore)(nil)
	_ worker.PartitionCandidateReader     = (*SharedIntentStore)(nil)
	_ worker.UnhashedCandidateReader      = (*SharedIntentStore)(nil)
)

func TestSharedIntentStoreListPendingDomainPartitionIntents(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	now := time.Date(2026, time.June, 16, 9, 0, 0, 0, time.UTC)
	partitionCount := 4
	selectedKey := "code-calls:v1:files:repo-a:src/caller.go"
	selectedPartition := mustPostgresTestPartitionForKey(t, selectedKey, partitionCount)
	otherKey := selectedKey + "-other"
	if mustPostgresTestPartitionForKey(t, otherKey, partitionCount) == selectedPartition {
		otherKey = "code-calls:v1:files:repo-a:src/other_partition.go"
	}
	database := &partitionCandidateListTestDB{rows: []partitionCandidateListRow{
		{
			Intent: sharedintent.Row{
				IntentID:         "same-partition",
				ProjectionDomain: reducercontract.DomainCodeCalls,
				PartitionKey:     selectedKey,
				ScopeID:          "scope-a",
				AcceptanceUnitID: "repo-a",
				RepositoryID:     "repo-a",
				SourceRunID:      "run-1",
				GenerationID:     "gen-1",
				CreatedAt:        now,
			},
			HasPartitionHash: true,
			PartitionHash:    sharedintent.PartitionHashForKey(selectedKey),
		},
		{
			Intent: sharedintent.Row{
				IntentID:         "other-partition",
				ProjectionDomain: reducercontract.DomainCodeCalls,
				PartitionKey:     otherKey,
				ScopeID:          "scope-b",
				AcceptanceUnitID: "repo-b",
				RepositoryID:     "repo-b",
				SourceRunID:      "run-1",
				GenerationID:     "gen-1",
				CreatedAt:        now.Add(time.Second),
			},
			HasPartitionHash: true,
			PartitionHash:    sharedintent.PartitionHashForKey(otherKey),
		},
	}}
	store := NewSharedIntentStore(database)

	got, err := store.ListPendingDomainPartitionIntents(
		ctx,
		reducercontract.DomainCodeCalls,
		selectedPartition,
		partitionCount,
		10,
	)
	if err != nil {
		t.Fatalf("ListPendingDomainPartitionIntents: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("got %d rows, want 1: %#v", len(got), got)
	}
	if got[0].IntentID != "same-partition" {
		t.Fatalf("IntentID = %q, want same-partition", got[0].IntentID)
	}
	for _, want := range []string{
		"projection_domain = $1",
		"partition_hash IS NOT NULL",
		"mod(partition_hash, $3::numeric) = $2::numeric",
		"completed_at IS NULL",
		"ORDER BY is_refresh_intent DESC",
		"created_at ASC",
		"intent_id ASC",
	} {
		if !strings.Contains(database.query, want) {
			t.Fatalf("query missing %q:\n%s", want, database.query)
		}
	}
}

func TestSharedIntentStoreListPendingDomainUnhashedIntents(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	now := time.Date(2026, time.June, 16, 9, 15, 0, 0, time.UTC)
	database := &partitionCandidateListTestDB{rows: []partitionCandidateListRow{
		{
			Intent: sharedintent.Row{
				IntentID:         "legacy-unhashed",
				ProjectionDomain: reducercontract.DomainCodeCalls,
				PartitionKey:     "code-calls:v1:files:repo-a:src/legacy.go",
				ScopeID:          "scope-a",
				AcceptanceUnitID: "repo-a",
				RepositoryID:     "repo-a",
				SourceRunID:      "run-1",
				GenerationID:     "gen-1",
				CreatedAt:        now,
			},
		},
		{
			Intent: sharedintent.Row{
				IntentID:         "hashed",
				ProjectionDomain: reducercontract.DomainCodeCalls,
				PartitionKey:     "code-calls:v1:files:repo-b:src/hashed.go",
				ScopeID:          "scope-b",
				AcceptanceUnitID: "repo-b",
				RepositoryID:     "repo-b",
				SourceRunID:      "run-1",
				GenerationID:     "gen-1",
				CreatedAt:        now.Add(time.Second),
			},
			HasPartitionHash: true,
			PartitionHash:    sharedintent.PartitionHashForKey("code-calls:v1:files:repo-b:src/hashed.go"),
		},
	}}
	store := NewSharedIntentStore(database)

	got, err := store.ListPendingDomainUnhashedIntents(ctx, reducercontract.DomainCodeCalls, 10)
	if err != nil {
		t.Fatalf("ListPendingDomainUnhashedIntents: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("got %d rows, want 1: %#v", len(got), got)
	}
	if got[0].IntentID != "legacy-unhashed" {
		t.Fatalf("IntentID = %q, want legacy-unhashed", got[0].IntentID)
	}
	for _, want := range []string{
		"projection_domain = $1",
		"partition_hash IS NULL",
		"completed_at IS NULL",
		"ORDER BY is_refresh_intent DESC",
		"created_at ASC",
		"intent_id ASC",
	} {
		if !strings.Contains(database.query, want) {
			t.Fatalf("query missing %q:\n%s", want, database.query)
		}
	}
}

type partitionCandidateListRow struct {
	Intent           sharedintent.Row
	HasPartitionHash bool
	PartitionHash    uint64
}

type partitionCandidateListTestDB struct {
	query string
	args  []any
	rows  []partitionCandidateListRow
}

func (database *partitionCandidateListTestDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, fmt.Errorf("unexpected exec")
}

func (database *partitionCandidateListTestDB) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	database.query = query
	database.args = append([]any(nil), args...)
	domain := args[0].(string)
	unhashedOnly := strings.Contains(query, "partition_hash IS NULL")
	limit := args[len(args)-1].(int)
	rows := make([]sharedintent.Row, 0, len(database.rows))
	for _, candidate := range database.rows {
		if candidate.Intent.ProjectionDomain != domain || candidate.Intent.CompletedAt != nil {
			continue
		}
		if unhashedOnly {
			if candidate.HasPartitionHash {
				continue
			}
			rows = append(rows, candidate.Intent)
			continue
		}
		partitionID := args[1].(int)
		partitionCount := args[2].(int)
		if partitionID < 0 || partitionCount <= 0 {
			panic(fmt.Sprintf("partition id %d count %d, want id >= 0 and count > 0", partitionID, partitionCount))
		}
		if !candidate.HasPartitionHash || candidate.PartitionHash%uint64(partitionCount) != uint64(partitionID) {
			continue
		}
		rows = append(rows, candidate.Intent)
	}
	// Mirror the index-backed SQL sort:
	// ORDER BY is_refresh_intent DESC, created_at ASC, intent_id ASC
	// is_refresh_intent is a stored generated BOOLEAN column; DESC puts true
	// (refresh rows) before ALL upsert rows regardless of created_at (#3474).
	refreshPriority := func(row sharedintent.Row) int {
		if action, _ := row.Payload["action"].(string); action == "refresh" {
			return 0
		}
		return 1
	}
	sort.SliceStable(rows, func(i, j int) bool {
		pi, pj := refreshPriority(rows[i]), refreshPriority(rows[j])
		if pi != pj {
			return pi < pj
		}
		if !rows[i].CreatedAt.Equal(rows[j].CreatedAt) {
			return rows[i].CreatedAt.Before(rows[j].CreatedAt)
		}
		return rows[i].IntentID < rows[j].IntentID
	})
	if limit > 0 && len(rows) > limit {
		rows = rows[:limit]
	}
	return &partitionCandidateRows{rows: rows, idx: -1}, nil
}

type partitionCandidateRows struct {
	rows []sharedintent.Row
	idx  int
}

func (r *partitionCandidateRows) Next() bool {
	r.idx++
	return r.idx < len(r.rows)
}

func (r *partitionCandidateRows) Scan(dest ...any) error {
	row := r.rows[r.idx]
	payload, err := json.Marshal(row.Payload)
	if err != nil {
		return err
	}
	values := []any{
		row.IntentID,
		row.ProjectionDomain,
		row.PartitionKey,
		row.ScopeID,
		row.AcceptanceUnitID,
		row.RepositoryID,
		row.SourceRunID,
		row.GenerationID,
		payload,
		row.CreatedAt,
		sql.NullTime{},
	}
	for i := range dest {
		switch d := dest[i].(type) {
		case *string:
			*d = values[i].(string)
		case *[]byte:
			*d = values[i].([]byte)
		case *time.Time:
			*d = values[i].(time.Time)
		case *sql.NullTime:
			*d = values[i].(sql.NullTime)
		default:
			return fmt.Errorf("unsupported dest %T", dest[i])
		}
	}
	return nil
}

func (r *partitionCandidateRows) Err() error {
	return nil
}

func (r *partitionCandidateRows) Close() error {
	return nil
}

// TestListPendingDomainPartitionIntentsRefreshFirst verifies that refresh
// intents sort before upsert intents at the same created_at timestamp.
//
// Regression: with >batchLimit upsert rows sharing the same created_at as the
// refresh row, the refresh row was pushed to position >batchLimit and never
// entered a processing batch.  The repo-wide retract fence never opened, so
// all per-edge upsert rows deferred indefinitely (#3451).
//
// See also TestListPendingDomainPartitionIntentsRefreshFirstLaterTimestamp for
// the general case where the refresh intent has a later created_at (#3474).
func TestListPendingDomainPartitionIntentsRefreshFirst(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	// All rows share the same created_at so that the tie-break order is the
	// only thing that determines position in the batch.
	now := time.Date(2026, time.June, 21, 1, 43, 1, 0, time.UTC)

	refreshKey := "inheritance_edges:refresh:v1:whole:repository:r_abc123"
	refreshPartition := mustPostgresTestPartitionForKey(t, refreshKey, 8)

	// Build batchLimit+1 upsert rows that hash to the same partition as the
	// refresh row.  The batch limit is 200 in production; use 3 here so the
	// test is fast.  The invariant being checked is ordering, not size.
	const batchLimit = 3
	rows := make([]partitionCandidateListRow, 0, batchLimit+2)

	// Refresh row — same timestamp as the upsert rows.
	rows = append(rows, partitionCandidateListRow{
		Intent: sharedintent.Row{
			IntentID:         "refresh-row",
			ProjectionDomain: reducercontract.DomainInheritanceEdges,
			PartitionKey:     refreshKey,
			ScopeID:          "scope-a",
			AcceptanceUnitID: "au-a",
			RepositoryID:     "repo-abc123",
			SourceRunID:      "run-1",
			GenerationID:     "gen-1",
			Payload:          map[string]any{"action": "refresh", "repo_id": "repository:r_abc123"},
			CreatedAt:        now,
		},
		HasPartitionHash: true,
		PartitionHash:    sharedintent.PartitionHashForKey(refreshKey),
	})

	// batchLimit upsert rows that also hash to refreshPartition, same timestamp.
	// Without the fix, they fill the batch and push refresh to position
	// batchLimit+1.
	for i := range batchLimit {
		upsertKey := fmt.Sprintf("inheritance-edges:v1:files:repository:r_abc123:file%d.go", i)
		// Force same partition as refresh row.
		if int(sharedintent.PartitionHashForKey(upsertKey)%8) != refreshPartition {
			// Adjust key until it lands on the right partition.
			for j := range 1000 {
				candidate := fmt.Sprintf("inheritance-edges:v1:files:repository:r_abc123:file%d_%d.go", i, j)
				if int(sharedintent.PartitionHashForKey(candidate)%8) == refreshPartition {
					upsertKey = candidate
					break
				}
			}
		}
		rows = append(rows, partitionCandidateListRow{
			Intent: sharedintent.Row{
				IntentID:         fmt.Sprintf("upsert-%d", i),
				ProjectionDomain: reducercontract.DomainInheritanceEdges,
				PartitionKey:     upsertKey,
				ScopeID:          "scope-a",
				AcceptanceUnitID: "au-a",
				RepositoryID:     "repo-abc123",
				SourceRunID:      "run-1",
				GenerationID:     "gen-1",
				Payload:          map[string]any{"action": "upsert"},
				CreatedAt:        now,
			},
			HasPartitionHash: true,
			PartitionHash:    sharedintent.PartitionHashForKey(upsertKey),
		})
	}

	database := &partitionCandidateListTestDB{rows: rows}
	store := NewSharedIntentStore(database)

	got, err := store.ListPendingDomainPartitionIntents(
		ctx,
		reducercontract.DomainInheritanceEdges,
		refreshPartition,
		8,
		batchLimit, // batch is exactly full — refresh must be first to appear
	)
	if err != nil {
		t.Fatalf("ListPendingDomainPartitionIntents: %v", err)
	}
	if len(got) == 0 {
		t.Fatal("got 0 rows, want at least 1")
	}
	// The refresh row must be the first element returned; with the fixed
	// ORDER BY it is position 1, so it is always within any batch.
	if got[0].IntentID != "refresh-row" {
		t.Fatalf("first row IntentID = %q, want %q (refresh must sort before upsert at same timestamp)", got[0].IntentID, "refresh-row")
	}
	// The SQL must ORDER BY the generated column is_refresh_intent DESC so
	// the planner can use the stored-column index instead of evaluating the
	// JSONB expression or performing a full sort on large pending backlogs.
	for _, want := range []string{
		"is_refresh_intent DESC",
	} {
		if !strings.Contains(database.query, want) {
			t.Fatalf("query missing index-backed refresh-priority sort %q:\n%s", want, database.query)
		}
	}
}

// TestListPendingDomainPartitionIntentsRefreshFirstLaterTimestamp is the
// general-case regression for #3474.
//
// Root cause: the #3451 fix ordered by (created_at ASC, is_refresh_intent DESC),
// which only promoted refresh intents as a same-timestamp tiebreaker.  When
// deferred upsert edges have an older created_at than the refresh intent, they
// re-fill the batch head every cycle and permanently starve the refresh.  The
// fence never opens and every per-edge row defers indefinitely.
//
// Fix: make is_refresh_intent DESC the PRIMARY sort key so refresh intents are
// selected first regardless of created_at.
func TestListPendingDomainPartitionIntentsRefreshFirstLaterTimestamp(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	// Upsert edges were emitted before the paired refresh intent — the common
	// production shape where the materializer emits edges first and the refresh
	// intent is inserted slightly later in the same ingestion cycle.
	edgeTime := time.Date(2026, time.June, 21, 1, 43, 1, 0, time.UTC)
	// Refresh intent has a strictly LATER created_at than the edge rows.
	refreshTime := edgeTime.Add(5 * time.Minute)

	refreshKey := "inheritance_edges:refresh:v1:whole:repository:r_later123"
	refreshPartition := mustPostgresTestPartitionForKey(t, refreshKey, 8)

	// batchLimit upsert rows in the same partition, all older than the refresh.
	// Without the fix, the oldest batchLimit rows are all upserts; they defer
	// (fence closed) and permanently starve the later refresh intent.
	const batchLimit = 3
	rows := make([]partitionCandidateListRow, 0, batchLimit+1)

	for i := range batchLimit {
		upsertKey := fmt.Sprintf("inheritance-edges:v1:files:repository:r_later123:file%d.go", i)
		if int(sharedintent.PartitionHashForKey(upsertKey)%8) != refreshPartition {
			for j := range 1000 {
				candidate := fmt.Sprintf("inheritance-edges:v1:files:repository:r_later123:file%d_%d.go", i, j)
				if int(sharedintent.PartitionHashForKey(candidate)%8) == refreshPartition {
					upsertKey = candidate
					break
				}
			}
		}
		rows = append(rows, partitionCandidateListRow{
			Intent: sharedintent.Row{
				IntentID:         fmt.Sprintf("upsert-%d", i),
				ProjectionDomain: reducercontract.DomainInheritanceEdges,
				PartitionKey:     upsertKey,
				ScopeID:          "scope-b",
				AcceptanceUnitID: "au-b",
				RepositoryID:     "repo-later123",
				SourceRunID:      "run-2",
				GenerationID:     "gen-2",
				Payload:          map[string]any{"action": "upsert", "retract_via_refresh": true},
				CreatedAt:        edgeTime,
			},
			HasPartitionHash: true,
			PartitionHash:    sharedintent.PartitionHashForKey(upsertKey),
		})
	}

	// Refresh intent — created AFTER the upsert edges.
	rows = append(rows, partitionCandidateListRow{
		Intent: sharedintent.Row{
			IntentID:         "refresh-later",
			ProjectionDomain: reducercontract.DomainInheritanceEdges,
			PartitionKey:     refreshKey,
			ScopeID:          "scope-b",
			AcceptanceUnitID: "au-b",
			RepositoryID:     "repo-later123",
			SourceRunID:      "run-2",
			GenerationID:     "gen-2",
			Payload:          map[string]any{"action": "refresh", "repo_id": "repository:r_later123"},
			CreatedAt:        refreshTime,
		},
		HasPartitionHash: true,
		PartitionHash:    sharedintent.PartitionHashForKey(refreshKey),
	})

	database := &partitionCandidateListTestDB{rows: rows}
	store := NewSharedIntentStore(database)

	got, err := store.ListPendingDomainPartitionIntents(
		ctx,
		reducercontract.DomainInheritanceEdges,
		refreshPartition,
		8,
		batchLimit, // batch exactly full — refresh must appear despite later timestamp
	)
	if err != nil {
		t.Fatalf("ListPendingDomainPartitionIntents: %v", err)
	}
	if len(got) == 0 {
		t.Fatal("got 0 rows, want at least 1")
	}
	// The refresh row must be first even though its created_at is later than
	// all upsert rows.  With the old (created_at ASC, is_refresh_intent DESC)
	// ordering it would rank at position batchLimit+1 and never enter a batch.
	if got[0].IntentID != "refresh-later" {
		t.Fatalf("first row IntentID = %q, want %q (refresh must sort before upsert even with later timestamp)",
			got[0].IntentID, "refresh-later")
	}
	// Confirm the query uses refresh-first PRIMARY ordering.
	for _, want := range []string{
		"ORDER BY is_refresh_intent DESC",
		"created_at ASC",
	} {
		if !strings.Contains(database.query, want) {
			t.Fatalf("query missing refresh-first-primary sort %q:\n%s", want, database.query)
		}
	}
}

func mustPostgresTestPartitionForKey(t *testing.T, key string, partitionCount int) int {
	t.Helper()
	partitionID, err := sharedintent.PartitionForKey(key, partitionCount)
	if err != nil {
		t.Fatalf("PartitionForKey(%q, %d): %v", key, partitionCount, err)
	}
	return partitionID
}
