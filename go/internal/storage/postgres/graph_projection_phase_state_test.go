// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"

	"github.com/eshu-hq/eshu/go/internal/reducer/gpphase"
)

func TestGraphProjectionPhaseStateStoreUpsertAndLookup(t *testing.T) {
	t.Parallel()

	database := newGraphProjectionPhaseStateTestDB()
	store := NewGraphProjectionPhaseStateStore(database)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	key := gpphase.PhaseKey{
		ScopeID:          "scope-a",
		AcceptanceUnitID: "repo-a",
		SourceRunID:      "run-1",
		GenerationID:     "gen-1",
		Keyspace:         gpphase.KeyspaceCodeEntitiesUID,
	}

	err := store.Upsert(ctx, []gpphase.PhaseState{{
		Key:         key,
		Phase:       gpphase.PhaseSemanticNodesCommitted,
		CommittedAt: now,
		UpdatedAt:   now,
	}})
	if err != nil {
		t.Fatalf("Upsert() error = %v", err)
	}

	ready, found, err := store.Lookup(ctx, key, gpphase.PhaseSemanticNodesCommitted)
	if err != nil {
		t.Fatalf("Lookup() error = %v", err)
	}
	if !found {
		t.Fatal("Lookup() found = false, want true")
	}
	if !ready {
		t.Fatal("Lookup() ready = false, want true")
	}
}

func TestGraphProjectionPhaseStateStoreLookupNotFound(t *testing.T) {
	t.Parallel()

	database := newGraphProjectionPhaseStateTestDB()
	store := NewGraphProjectionPhaseStateStore(database)
	key := gpphase.PhaseKey{
		ScopeID:          "scope-a",
		AcceptanceUnitID: "repo-a",
		SourceRunID:      "run-1",
		GenerationID:     "gen-1",
		Keyspace:         gpphase.KeyspaceCodeEntitiesUID,
	}

	ready, found, err := store.Lookup(context.Background(), key, gpphase.PhaseSemanticNodesCommitted)
	if err != nil {
		t.Fatalf("Lookup() error = %v", err)
	}
	if ready {
		t.Fatal("Lookup() ready = true, want false")
	}
	if found {
		t.Fatal("Lookup() found = true, want false")
	}
}

func TestGraphProjectionPhaseStateSchemaSQL(t *testing.T) {
	t.Parallel()

	sqlStr := GraphProjectionPhaseStateSchemaSQL()
	if !strings.Contains(sqlStr, "CREATE TABLE IF NOT EXISTS graph_projection_phase_state") {
		t.Fatal("missing graph_projection_phase_state table")
	}
	if !strings.Contains(sqlStr, "PRIMARY KEY (scope_id, acceptance_unit_id, source_run_id, generation_id, keyspace, phase)") {
		t.Fatal("missing graph projection phase primary key")
	}
	if strings.Contains(sqlStr, "graph_projection_phase_state_lookup_idx") {
		t.Fatal("schema constant must not create redundant graph_projection_phase_state_lookup_idx; " +
			"primary key (scope_id, acceptance_unit_id, source_run_id, generation_id, keyspace, phase) " +
			"already covers every lookup query")
	}
	if !strings.Contains(sqlStr, "graph_projection_phase_state_updated_idx") {
		t.Fatal("missing graph_projection_phase_state_updated_idx (distinct index, must be kept)")
	}
}

type graphProjectionPhaseStateRow struct {
	scopeID          string
	acceptanceUnitID string
	sourceRunID      string
	generationID     string
	keyspace         string
	phase            string
	committedAt      time.Time
	updatedAt        time.Time
}

type graphProjectionPhaseStateTestDB struct {
	rows map[string]graphProjectionPhaseStateRow
}

func newGraphProjectionPhaseStateTestDB() *graphProjectionPhaseStateTestDB {
	return &graphProjectionPhaseStateTestDB{
		rows: make(map[string]graphProjectionPhaseStateRow),
	}
}

func (database *graphProjectionPhaseStateTestDB) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	switch {
	case strings.Contains(query, "INSERT INTO graph_projection_phase_state"):
		const columnsPerRow = 8
		for i := 0; i < len(args); i += columnsPerRow {
			row := graphProjectionPhaseStateRow{
				scopeID:          args[i+0].(string),
				acceptanceUnitID: args[i+1].(string),
				sourceRunID:      args[i+2].(string),
				generationID:     args[i+3].(string),
				keyspace:         args[i+4].(string),
				phase:            args[i+5].(string),
				committedAt:      args[i+6].(time.Time),
				updatedAt:        args[i+7].(time.Time),
			}
			database.rows[graphProjectionPhaseStateCompositeKey(row)] = row
		}
		return sharedIntentResult{}, nil
	case strings.Contains(query, "CREATE TABLE") || strings.Contains(query, "CREATE INDEX") || strings.Contains(query, "pg_notify"):
		return sharedIntentResult{}, nil
	default:
		return nil, fmt.Errorf("unexpected exec query: %s", query)
	}
}

func (database *graphProjectionPhaseStateTestDB) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	switch {
	case strings.Contains(query, "FROM graph_projection_phase_state"):
		if len(args) != 6 {
			return nil, fmt.Errorf("expected 6 args, got %d", len(args))
		}
		key := graphProjectionPhaseStateCompositeKey(graphProjectionPhaseStateRow{
			scopeID:          args[0].(string),
			acceptanceUnitID: args[1].(string),
			sourceRunID:      args[2].(string),
			generationID:     args[3].(string),
			keyspace:         args[4].(string),
			phase:            args[5].(string),
		})
		_, ok := database.rows[key]
		if !ok {
			return &graphProjectionBoolRows{idx: -1}, nil
		}
		return &graphProjectionBoolRows{data: []bool{true}, idx: -1}, nil
	case query == terminalGenerationActiveWaitKeysQuery:
		// #11016: the terminal-wait probe lists parked generation_active
		// waits; no waits are parked in these store tests.
		return &recordingRows{}, nil
	case strings.Contains(query, "reducer_waiting_items"):
		// #10876: the phase publish wakes parked phase_committed waits; no
		// waits are parked in these store tests.
		return &waitingWakeCountRows{}, nil
	default:
		return nil, fmt.Errorf("unexpected query: %s", query)
	}
}

func graphProjectionPhaseStateCompositeKey(row graphProjectionPhaseStateRow) string {
	return strings.Join([]string{
		row.scopeID,
		row.acceptanceUnitID,
		row.sourceRunID,
		row.generationID,
		row.keyspace,
		row.phase,
	}, "|")
}

type graphProjectionBoolRows struct {
	data []bool
	idx  int
}

func (r *graphProjectionBoolRows) Next() bool {
	r.idx++
	return r.idx < len(r.data)
}

func (r *graphProjectionBoolRows) Scan(dest ...any) error {
	if r.idx < 0 || r.idx >= len(r.data) {
		return fmt.Errorf("scan out of range")
	}
	if len(dest) != 1 {
		return fmt.Errorf("scan: got %d dest, want 1", len(dest))
	}
	typed, ok := dest[0].(*bool)
	if !ok {
		return fmt.Errorf("unsupported scan dest type %T", dest[0])
	}
	*typed = r.data[r.idx]
	return nil
}

func (r *graphProjectionBoolRows) Err() error   { return nil }
func (r *graphProjectionBoolRows) Close() error { return nil }

// TestBootstrapDefinitionsAvoidRedundantGraphProjectionPhaseStateLookupIndex
// asserts that migration 012_graph_projection_phase_state no longer creates
// the redundant lookup index. The primary key already covers every
// (scope_id, acceptance_unit_id, source_run_id, generation_id, keyspace, phase)
// lookup, so a separate identical index is pure write amplification.
func TestBootstrapDefinitionsAvoidRedundantGraphProjectionPhaseStateLookupIndex(t *testing.T) {
	t.Parallel()

	var marker Definition
	for _, def := range BootstrapDefinitions() {
		if def.Name == "graph_projection_phase_state" {
			marker = def
			break
		}
	}
	if marker.Name == "" {
		t.Fatal("graph_projection_phase_state definition missing")
	}
	if strings.Contains(marker.SQL, "CREATE INDEX IF NOT EXISTS graph_projection_phase_state_lookup_idx") {
		t.Fatalf("graph_projection_phase_state should not create redundant lookup index; "+
			"primary key (scope_id, acceptance_unit_id, source_run_id, generation_id, keyspace, phase) "+
			"already covers every lookup query:\n%s", marker.SQL)
	}
	if !strings.Contains(marker.SQL, "graph_projection_phase_state_updated_idx") {
		t.Fatal("graph_projection_phase_state_updated_idx (distinct index) must be kept")
	}
}

// TestBootstrapDefinitionsDropGraphProjectionPhaseStateLookupIndex asserts that
// migration 048_drop_graph_projection_phase_state_lookup_idx exists and contains
// exactly the CONCURRENTLY drop for the redundant index.
func TestBootstrapDefinitionsDropGraphProjectionPhaseStateLookupIndex(t *testing.T) {
	t.Parallel()

	var marker Definition
	for _, def := range BootstrapDefinitions() {
		if def.Name == "drop_graph_projection_phase_state_lookup_idx" {
			marker = def
			break
		}
	}
	if marker.Name == "" {
		t.Fatal("drop_graph_projection_phase_state_lookup_idx definition missing; " +
			"create migration 048_drop_graph_projection_phase_state_lookup_idx.sql")
	}
	const want = "DROP INDEX CONCURRENTLY IF EXISTS graph_projection_phase_state_lookup_idx"
	if !strings.Contains(marker.SQL, want) {
		t.Fatalf("drop lookup-index migration missing %q:\n%s", want, marker.SQL)
	}
}

// TestHasReadinessGatePhaseRowDistinguishesGateConditions pins the
// readiness-gate predicate: only canonical-nodes-committed rows whose source
// run equals the generation, in a readiness keyspace, open the gate. It
// kills the hasReadinessGatePhaseRow cond mutant (!= to ==, which rejects
// the one row this table accepts and accepts the wrong-phase row) and the
// logic mutant (|| to &&, which accepts every partial-match row).
func TestHasReadinessGatePhaseRowDistinguishesGateConditions(t *testing.T) {
	t.Parallel()

	matchingKey := gpphase.PhaseKey{
		ScopeID:          "scope-a",
		AcceptanceUnitID: "repo-a",
		SourceRunID:      "gen-1",
		GenerationID:     "gen-1",
		Keyspace:         gpphase.KeyspaceCloudResourceUID,
	}
	for _, tc := range []struct {
		name string
		row  gpphase.PhaseState
		want bool
	}{
		{
			name: "canonical phase with matching run and readiness keyspace opens the gate",
			row:  gpphase.PhaseState{Key: matchingKey, Phase: gpphase.PhaseCanonicalNodesCommitted},
			want: true,
		},
		{
			name: "whitespace around the run still matches after normalization",
			row: gpphase.PhaseState{
				Key:   gpphase.PhaseKey{ScopeID: "scope-a", AcceptanceUnitID: "repo-a", SourceRunID: " gen-1 ", GenerationID: "gen-1", Keyspace: gpphase.KeyspaceSecurityGroupRuleUID},
				Phase: gpphase.PhaseCanonicalNodesCommitted,
			},
			want: true,
		},
		{
			name: "wrong phase never opens the gate even with matching run",
			row: gpphase.PhaseState{
				Key:   matchingKey,
				Phase: gpphase.PhaseSemanticNodesCommitted,
			},
		},
		{
			name: "run mismatch never opens the gate even with canonical phase",
			row: gpphase.PhaseState{
				Key:   gpphase.PhaseKey{ScopeID: "scope-a", AcceptanceUnitID: "repo-a", SourceRunID: "run-9", GenerationID: "gen-1", Keyspace: gpphase.KeyspaceCloudResourceUID},
				Phase: gpphase.PhaseCanonicalNodesCommitted,
			},
		},
		{
			name: "non-readiness keyspace never opens the gate",
			row: gpphase.PhaseState{
				Key:   gpphase.PhaseKey{ScopeID: "scope-a", AcceptanceUnitID: "repo-a", SourceRunID: "gen-1", GenerationID: "gen-1", Keyspace: gpphase.KeyspaceCodeEntitiesUID},
				Phase: gpphase.PhaseCanonicalNodesCommitted,
			},
		},
	} {
		if got := hasReadinessGatePhaseRow([]gpphase.PhaseState{tc.row}); got != tc.want {
			t.Errorf("%s: hasReadinessGatePhaseRow = %v, want %v", tc.name, got, tc.want)
		}
	}
	if hasReadinessGatePhaseRow(nil) {
		t.Error("hasReadinessGatePhaseRow(nil) = true, want false")
	}
}
