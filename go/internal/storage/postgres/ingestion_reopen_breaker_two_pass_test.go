// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

// Two-pass proof of the SHIPPED maintenance reopen breaker (#11593).
//
// The breaker parks a pass that would reopen most of a non-trivial pool. A
// parked row stays 'succeeded' and the doc contract is "the next pass
// re-lists it, so no owed replay is dropped". This test drives the real
// RunDeferredRelationshipMaintenance twice over a stateful fake database
// (memo rows and evidence rows persist between the passes) and asserts that
// contract on the one shape the breaker exists for: a clean first pass whose
// every partition is a memo miss and also receives new evidence.

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"log"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

const twoPassPartitions = 25

// twoPassDB is a stateful router over every statement a deferred maintenance
// pass issues. It keeps the two pieces of durable state the second pass reads
// back from the first: partition memo rows and committed evidence ids.
type twoPassDB struct {
	mu sync.Mutex
	// memo is the partition memo table, written by the fan-in's upsert.
	memo map[backfill.ScopeGenerationPartition]string
	// evidence is the set of committed evidence ids (ON CONFLICT DO NOTHING).
	evidence map[string]struct{}
	// insertedPerPass counts evidence rows actually inserted, by pass.
	insertedPerPass map[int]int64
	// pass is the 1-based pass number in flight.
	pass int
	// reopened records work item ids the reopen exec transitioned, by pass.
	reopened map[int][]string
	// unknown records statements the router did not recognise.
	unknown []string
}

func newTwoPassDB() *twoPassDB {
	return &twoPassDB{
		memo:            map[backfill.ScopeGenerationPartition]string{},
		evidence:        map[string]struct{}{},
		insertedPerPass: map[int]int64{},
		reopened:        map[int][]string{},
	}
}

func twoPassScope(i int) string { return fmt.Sprintf("scope-%02d", i) }
func twoPassGen(i int) string   { return fmt.Sprintf("gen-%02d", i) }
func twoPassRepo(i int) string  { return fmt.Sprintf("repo-%02d", i) }

func twoPassFactRow(i int) []any {
	next := (i + 1) % twoPassPartitions
	payload := fmt.Sprintf(
		`{"repo_id":%q,"artifact_type":"terraform","relative_path":"main.tf","content":"app_repo = \"svc-%02d-repo\""}`,
		twoPassRepo(i), next,
	)
	factID := fmt.Sprintf("fact-%02d", i)
	return []any{
		factID, twoPassScope(i), twoPassGen(i), "content", "stable-" + factID, "v1", "git",
		int64(1), "high", "git", "src-" + factID, "", "", time.Unix(0, 0).UTC(), false, []byte(payload),
	}
}

func (d *twoPassDB) answerQuery(query string, args []any) (db.Rows, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	switch {
	case strings.Contains(query, "fact_kind = 'repository'") &&
		!strings.HasPrefix(query, backfill.ActiveRepositoryGenerationsQuery):
		rows := make([][]any, 0, twoPassPartitions)
		for i := 0; i < twoPassPartitions; i++ {
			rows = append(rows, []any{
				[]byte(fmt.Sprintf(`{"repo_id":%q,"name":"svc-%02d-repo"}`, twoPassRepo(i), i)),
				catalogFakeObservedAt,
			})
		}
		return &queueFakeRows{rows: rows}, nil
	case query == backfill.ActiveScopeGenerationPartitionsQuery:
		rows := make([][]any, 0, twoPassPartitions)
		for i := 0; i < twoPassPartitions; i++ {
			rows = append(rows, []any{twoPassScope(i), twoPassGen(i)})
		}
		return &queueFakeRows{rows: rows}, nil
	case query == backfill.ListArgoCDGeneratorConfigFactRecordsFirstPageQuery,
		query == backfill.ListArgoCDGeneratorConfigFactRecordsCursorPageQuery,
		query == backfill.ListArgoCDBearingPartitionsQuery,
		query == backfill.ListUnchangedPartitionsNeedingPublicationQuery:
		return &queueFakeRows{}, nil
	case query == backfill.DeferredRelationshipKeyFallbackProbeSQL:
		return &queueFakeRows{rows: [][]any{{int64(0)}}}, nil
	case query == backfill.ListDeferredScopedRelationshipFactRecordsQuery:
		scopeID, _ := args[2].(string)
		for i := 0; i < twoPassPartitions; i++ {
			if twoPassScope(i) == scopeID {
				return &queueFakeRows{rows: [][]any{twoPassFactRow(i)}}, nil
			}
		}
		return &queueFakeRows{}, nil
	case query == backfill.LookupDeferredBackfillPartitionMemosQuery:
		rows := make([][]any, 0, len(d.memo))
		for partition, fingerprint := range d.memo {
			rows = append(rows, []any{partition.ScopeID, partition.GenerationID, fingerprint})
		}
		return &queueFakeRows{rows: rows}, nil
	case strings.HasPrefix(query, backfill.ActiveRepositoryGenerationsQuery):
		rows := make([][]any, 0, twoPassPartitions)
		for i := 0; i < twoPassPartitions; i++ {
			rows = append(rows, []any{twoPassRepo(i), twoPassScope(i), twoPassGen(i)})
		}
		return &queueFakeRows{rows: rows}, nil
	case strings.HasPrefix(query, backfill.ActiveScopeGenerationQuery):
		scopeID, _ := args[0].(string)
		for i := 0; i < twoPassPartitions; i++ {
			if twoPassScope(i) == scopeID {
				return &queueFakeRows{rows: [][]any{{twoPassGen(i)}}}, nil
			}
		}
		return &queueFakeRows{}, nil
	case query == listSucceededDeploymentMappingWorkItemsQuery:
		rows := make([][]any, 0, twoPassPartitions)
		for i := 0; i < twoPassPartitions; i++ {
			rows = append(rows, []any{fmt.Sprintf("wi-dm-%02d", i), twoPassScope(i), twoPassGen(i)})
		}
		return &queueFakeRows{rows: rows}, nil
	case query == listSucceededCodeImportRepoEdgeWorkItemsQuery,
		query == listSucceededReducerWorkItemsByDomainQuery,
		query == backfill.ListDeployableUnitReopenCandidatesQuery,
		query == backfill.ListAWSDriftReopenCandidatesQuery,
		query == listContainerIdentityReopenCandidatesQuery,
		isGatedCorpusListing(query):
		return &queueFakeRows{}, nil
	case strings.Contains(query, "reducer_waiting_items") && strings.Contains(query, "reopened"),
		query == reopenWaitingRowsQuery, query == wakeNarrowedCorpusWaitsForScopeQuery:
		return &queueFakeRows{rows: [][]any{{int64(0), int64(0)}}}, nil
	default:
		d.unknown = append(d.unknown, firstLineOf(query))
		return nil, fmt.Errorf("twoPassDB: unrecognized query: %s", firstLineOf(query))
	}
}

func isGatedCorpusListing(query string) bool {
	for _, gated := range backfill.ListCorpusReopenCandidatesQueries {
		if query == gated {
			return true
		}
	}
	return false
}

func firstLineOf(query string) string {
	query = strings.TrimSpace(query)
	if idx := strings.IndexByte(query, '\n'); idx >= 0 {
		return query[:idx]
	}
	return query
}

func (d *twoPassDB) answerExec(query string, args []any) (sql.Result, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	switch {
	case strings.HasPrefix(query, insertEvidenceFactBatchPrefix):
		var inserted int64
		for off := 0; off < len(args); off += evidenceInsertColumns {
			id, _ := args[off].(string)
			if _, seen := d.evidence[id]; seen {
				continue
			}
			d.evidence[id] = struct{}{}
			inserted++
		}
		d.insertedPerPass[d.pass] += inserted
		return fakeResultWithRowsAffected{rowsAffected: inserted}, nil
	case strings.Contains(query, "deferred_backfill_partition_memo") && strings.Contains(query, "INSERT"):
		for off := 0; off+3 < len(args); off += 4 {
			scopeID, _ := args[off].(string)
			generationID, _ := args[off+1].(string)
			fingerprint, _ := args[off+2].(string)
			d.memo[backfill.ScopeGenerationPartition{ScopeID: scopeID, GenerationID: generationID}] = fingerprint
		}
		return fakeResult{}, nil
	case strings.Contains(query, "UPDATE fact_work_items"):
		id, _ := args[1].(string)
		d.reopened[d.pass] = append(d.reopened[d.pass], id)
		return fakeResultWithRowsAffected{rowsAffected: 1}, nil
	default:
		// Advisory locks, phase-state publication and the rest: no state the
		// second pass reads back.
		return fakeResult{}, nil
	}
}

func (d *twoPassDB) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	return d.answerQuery(query, args)
}

func (d *twoPassDB) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	return d.answerExec(query, args)
}

func (d *twoPassDB) Begin(context.Context) (db.Transaction, error) { return &twoPassTx{d}, nil }

type twoPassTx struct{ database *twoPassDB }

func (tx *twoPassTx) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	return tx.database.answerQuery(query, args)
}

func (tx *twoPassTx) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	return tx.database.answerExec(query, args)
}
func (tx *twoPassTx) Commit() error   { return nil }
func (tx *twoPassTx) Rollback() error { return nil }

// TestMaintenanceReopenBreakerParkedRowsReopenOnNextPass is the mandatory
// two-pass proof of the shipped breaker (#11593).
//
// Pass 1 is clean (not degraded), has 25 succeeded deployment_mapping rows,
// every partition a memo miss, and inserts new evidence under every
// partition: the breaker parks all 25. Pass 2 runs on the same catalog
// fingerprint. The contract the breaker documents is that parked rows are
// re-listed and retried by the next pass; so the owed replay must land in
// pass 2.
func TestMaintenanceReopenBreakerParkedRowsReopenOnNextPass(t *testing.T) {
	original := log.Writer()
	t.Cleanup(func() { log.SetOutput(original) })
	var logs bytes.Buffer
	log.SetOutput(&logs)

	database := newTwoPassDB()
	store := NewIngestionStore(database)
	now := time.Date(2026, time.November, 28, 12, 0, 0, 0, time.UTC)
	store.Now = func() time.Time { return now }

	database.pass = 1
	if err := store.RunDeferredRelationshipMaintenance(context.Background(), nil, nil); err != nil {
		t.Fatalf("pass 1 error = %v, want nil\nunknown=%v", err, database.unknown)
	}
	if got := database.insertedPerPass[1]; got < twoPassPartitions {
		t.Fatalf("pass 1 inserted evidence rows = %d, want >= %d (one per parked partition)\nlogs:\n%s", got, twoPassPartitions, logs.String())
	}
	if got := len(database.reopened[1]); got != 0 {
		t.Fatalf("pass 1 reopened %d rows, want 0 (all-miss pass over %d candidates must park)", got, twoPassPartitions)
	}
	if !strings.Contains(logs.String(), "maintenance_reopen_circuit_breaker_open domain=deployment_mapping") {
		t.Fatalf("pass 1 did not park; breaker line missing\nlogs:\n%s", logs.String())
	}
	if len(database.memo) != twoPassPartitions {
		t.Fatalf("pass 1 memo rows = %d, want %d", len(database.memo), twoPassPartitions)
	}

	database.pass = 2
	if err := store.RunDeferredRelationshipMaintenance(context.Background(), nil, nil); err != nil {
		t.Fatalf("pass 2 error = %v, want nil\nunknown=%v", err, database.unknown)
	}
	if got := len(database.reopened[2]); got != twoPassPartitions {
		t.Fatalf(
			"pass 2 reopened %d of %d rows parked by pass 1, want %d: the breaker contract says a parked "+
				"row is re-listed and retried by the next pass, but pass 2 saw every partition as a memo hit "+
				"(pass 1's fan-in wrote the memo rows) with 0 new evidence (pass 1 already inserted it), so "+
				"the same-pass skip-set marked them redundant and the owed replay never happens.\n"+
				"pass 2 inserted evidence rows = %d\nlogs:\n%s",
			len(database.reopened[2]), twoPassPartitions, twoPassPartitions, database.insertedPerPass[2], logs.String(),
		)
	}
}
