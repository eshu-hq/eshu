// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

// Multi-pass proof of the maintenance reopen storm bound (#11593, #11728).
//
// The #11593 breaker parked a pass that would reopen most of a non-trivial
// pool and relied on the next pass to re-list the parked rows. It did not:
// the next pass memo-skipped them (#11728). The fix defers the wave's
// overflow into the durable owed set. These tests drive the real
// RunDeferredRelationshipMaintenance over a stateful fake database (memo
// rows, evidence rows and owed rows persist between passes; a reopen
// transaction's owed writes and reopens apply only on commit) and assert that
// every wanted replay lands within ceil(pool/budget)+1 passes.

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"log"
	"sort"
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
	// reopened records work item ids the reopen exec transitioned, by pass
	// (committed transactions only).
	reopened map[int][]string
	// owed is the committed deferred_maintenance_reopen_owed table.
	owed map[twoPassOwedKey]time.Time
	// inflight is the committed reopen-attributable in-flight ids per
	// domain; drain() models the reducer finishing them.
	inflight map[string]map[string]struct{}
	// failReopenExecPass, when equal to pass, fails the first reopen exec of
	// that pass so its reopen transaction rolls back (F2 probe).
	failReopenExecPass int
	// unknown records statements the router did not recognise.
	unknown []string
}

// twoPassOwedKey is the owed table's primary key.
type twoPassOwedKey struct{ domain, scopeID, generationID string }

// twoPassStage is one transaction's uncommitted reopen-side writes.
type twoPassStage struct {
	reopened []string
	owedSet  map[twoPassOwedKey]time.Time
	owedDel  map[twoPassOwedKey]struct{}
}

// drain models the reducer finishing every reopened item: in-flight drops to
// zero and the rows are succeeded again (the fake listing always lists them).
func (d *twoPassDB) drain() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.inflight = map[string]map[string]struct{}{}
}

func newTwoPassDB() *twoPassDB {
	return &twoPassDB{
		memo:            map[backfill.ScopeGenerationPartition]string{},
		evidence:        map[string]struct{}{},
		insertedPerPass: map[int]int64{},
		reopened:        map[int][]string{},
		owed:            map[twoPassOwedKey]time.Time{},
		inflight:        map[string]map[string]struct{}{},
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
	case query == listMaintenanceReopenOwedQuery:
		domain, _ := args[0].(string)
		keys := make([]twoPassOwedKey, 0, len(d.owed))
		for key := range d.owed {
			if key.domain == domain {
				keys = append(keys, key)
			}
		}
		sort.Slice(keys, func(i, j int) bool {
			if !d.owed[keys[i]].Equal(d.owed[keys[j]]) {
				return d.owed[keys[i]].Before(d.owed[keys[j]])
			}
			return keys[i].scopeID+keys[i].generationID < keys[j].scopeID+keys[j].generationID
		})
		rows := make([][]any, 0, len(keys))
		for _, key := range keys {
			rows = append(rows, []any{key.scopeID, key.generationID, d.owed[key]})
		}
		return &queueFakeRows{rows: rows}, nil
	case query == listMaintenanceReopenInFlightQuery:
		domain, _ := args[0].(string)
		rows := make([][]any, 0, len(d.inflight[domain]))
		for id := range d.inflight[domain] {
			rows = append(rows, []any{id})
		}
		return &queueFakeRows{rows: rows}, nil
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
	case query == listSucceededCodeImportRepoEdgeWorkItemsQuery:
		rows := make([][]any, 0, twoPassPartitions)
		for i := 0; i < twoPassPartitions; i++ {
			rows = append(rows, []any{fmt.Sprintf("wi-ci-%02d", i), twoPassScope(i), twoPassGen(i)})
		}
		return &queueFakeRows{rows: rows}, nil
	case query == listSucceededReducerWorkItemsByDomainQuery,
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

func (d *twoPassDB) answerExec(stage *twoPassStage, query string, args []any) (sql.Result, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	switch {
	case query == insertMaintenanceReopenOwedQuery || query == deleteMaintenanceReopenOwedQuery:
		if stage == nil {
			return nil, fmt.Errorf("twoPassDB: owed write outside a transaction")
		}
		domain, _ := args[0].(string)
		scopes, _ := args[1].([]string)
		generations, _ := args[2].([]string)
		var affected int64
		for i := range scopes {
			key := twoPassOwedKey{domain: domain, scopeID: scopes[i], generationID: generations[i]}
			if query == deleteMaintenanceReopenOwedQuery {
				delete(stage.owedSet, key)
				stage.owedDel[key] = struct{}{}
				affected++
				continue
			}
			_, staged := stage.owedSet[key]
			_, committed := d.owed[key]
			if _, deleted := stage.owedDel[key]; deleted {
				committed = false
			}
			if staged || committed {
				continue // ON CONFLICT DO NOTHING keeps the oldest owed_since.
			}
			stage.owedSet[key], _ = args[3].(time.Time)
			affected++
		}
		return fakeResultWithRowsAffected{rowsAffected: affected}, nil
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
		if d.failReopenExecPass == d.pass {
			d.failReopenExecPass = 0
			return nil, fmt.Errorf("twoPassDB: injected reopen failure in pass %d", d.pass)
		}
		id, _ := args[1].(string)
		if stage == nil {
			d.reopened[d.pass] = append(d.reopened[d.pass], id)
		} else {
			stage.reopened = append(stage.reopened, id)
		}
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
	return d.answerExec(nil, query, args)
}

func (d *twoPassDB) Begin(context.Context) (db.Transaction, error) {
	return &twoPassTx{database: d, stage: &twoPassStage{
		owedSet: map[twoPassOwedKey]time.Time{},
		owedDel: map[twoPassOwedKey]struct{}{},
	}}, nil
}

type twoPassTx struct {
	database *twoPassDB
	stage    *twoPassStage
}

func (tx *twoPassTx) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	return tx.database.answerQuery(query, args)
}

func (tx *twoPassTx) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	return tx.database.answerExec(tx.stage, query, args)
}

// Commit applies the transaction's reopens and owed writes.
func (tx *twoPassTx) Commit() error {
	d := tx.database
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, id := range tx.stage.reopened {
		d.reopened[d.pass] = append(d.reopened[d.pass], id)
		domain := "deployment_mapping"
		if strings.HasPrefix(id, "wi-ci-") {
			domain = "code_import_repo_edge"
		}
		if d.inflight[domain] == nil {
			d.inflight[domain] = map[string]struct{}{}
		}
		d.inflight[domain][id] = struct{}{}
	}
	for key := range tx.stage.owedDel {
		delete(d.owed, key)
	}
	for key, since := range tx.stage.owedSet {
		d.owed[key] = since
	}
	tx.stage = &twoPassStage{owedSet: map[twoPassOwedKey]time.Time{}, owedDel: map[twoPassOwedKey]struct{}{}}
	return nil
}

// Rollback discards the transaction's reopens and owed writes.
func (tx *twoPassTx) Rollback() error {
	tx.stage = &twoPassStage{owedSet: map[twoPassOwedKey]time.Time{}, owedDel: map[twoPassOwedKey]struct{}{}}
	return nil
}

// TestMaintenanceReopenBreakerParkedRowsReopenOnNextPass is the mandatory
// multi-pass proof of the storm bound (#11593, #11728), for both relationship
// domains.
//
// Pass 1 is clean (not degraded), lists 25 succeeded rows per domain, every
// partition a memo miss with new evidence. The wave admits floor(0.5 x 25) =
// 12 and defers 13 into the owed set. The reducer drains between passes.
// Pass 2 runs on the same catalog fingerprint, so every partition is a memo
// hit with no new evidence: before #11728 it reopened 0 rows and the parked
// replays were lost. Now the owed partitions stay wanted, so pass 2 replays 12
// of the 13 owed partitions and pass 3 the last one: every row reopens within
// ceil(25/12)+1 = 4 passes and the owed set ends empty.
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
		t.Fatalf("pass 1 inserted evidence rows = %d, want >= %d\nlogs:\n%s", got, twoPassPartitions, logs.String())
	}
	if got := len(database.reopened[1]); got != 2*12 {
		t.Fatalf("pass 1 reopened %d rows, want 24 (12 per domain: floor(0.5 x 25))\nlogs:\n%s", got, logs.String())
	}
	for _, domain := range []string{"deployment_mapping", "code_import_repo_edge"} {
		if !strings.Contains(logs.String(), "maintenance_reopen_circuit_breaker_open domain="+domain) {
			t.Fatalf("pass 1 did not defer %s; storm-bound line missing\nlogs:\n%s", domain, logs.String())
		}
	}
	if got := len(database.owed); got != 2*13 {
		t.Fatalf("pass 1 owed rows = %d, want 26 (13 deferred per domain)", got)
	}
	if len(database.memo) != twoPassPartitions {
		t.Fatalf("pass 1 memo rows = %d, want %d", len(database.memo), twoPassPartitions)
	}

	replayed := map[string]int{}
	for _, id := range database.reopened[1] {
		replayed[id]++
	}
	const passBound = 4 // ceil(25/12)+1
	for pass := 2; pass <= passBound; pass++ {
		database.drain()
		database.pass = pass
		if err := store.RunDeferredRelationshipMaintenance(context.Background(), nil, nil); err != nil {
			t.Fatalf("pass %d error = %v, want nil\nunknown=%v", pass, err, database.unknown)
		}
		if pass == 2 && len(database.reopened[2]) != 2*12 {
			t.Fatalf("pass 2 reopened %d rows, want 24: the 13 owed partitions per domain must stay wanted "+
				"although every partition is now a memo hit with no new evidence (#11728)\nlogs:\n%s",
				len(database.reopened[2]), logs.String())
		}
		for _, id := range database.reopened[pass] {
			replayed[id]++
		}
	}
	for i := 0; i < twoPassPartitions; i++ {
		for _, id := range []string{fmt.Sprintf("wi-dm-%02d", i), fmt.Sprintf("wi-ci-%02d", i)} {
			if replayed[id] == 0 {
				t.Fatalf("%s never reopened within %d passes: a deferred replay was dropped\nlogs:\n%s", id, passBound, logs.String())
			}
		}
	}
	if got := len(database.owed); got != 0 {
		t.Fatalf("owed rows after the drain = %d, want 0", got)
	}
}
