// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ingestion

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

const twoPassPartitions = 25

// twoPassDB is a stateful router over every statement a deferred maintenance
// pass issues. It keeps the durable state a later pass reads back from an
// earlier one: partition memo rows, committed evidence ids, owed rows and
// reopen-attributable in-flight rows. A transaction's memo, owed and reopen
// writes apply only on commit; an autocommit statement applies at once.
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
	// events records, by pass, the order of owed writes and memo upserts as
	// sent ("owed_insert_autocommit", "owed_insert_tx", "owed_delete",
	// "memo_upsert").
	events map[int][]string
	// extraFacts adds fact rows to one scope's deferred fact load.
	extraFacts map[string][][]any
	// failReopenExecPass, when equal to pass, fails the first reopen exec of
	// that pass so its reopen transaction rolls back (F2).
	failReopenExecPass int
	// failOwedAutocommitPass, when equal to pass, fails the first autocommit
	// owed insert of that pass (the site A seam error).
	failOwedAutocommitPass int
	// failBeginPass and failBeginOrdinal fail the failBeginOrdinal-th Begin
	// of pass failBeginPass (a sibling batch failing mid-pass, F3).
	failBeginPass, failBeginOrdinal, beginsThisPass int
	// failMemoUpsertPass and failMemoUpsertAt fail the failMemoUpsertAt-th
	// memo upsert of that pass (a partial fan-in).
	failMemoUpsertPass, failMemoUpsertAt, memoUpsertsThisPass int
	// failMemoLookupPass, when equal to pass, fails every partition memo
	// lookup of that pass (the memo gate's degraded path, #11593).
	failMemoLookupPass int
	// zeroPartitionsPass, when equal to pass, answers the active
	// scope-generation partition list empty (#11593).
	zeroPartitionsPass int
	// unknown records statements the router did not recognise.
	unknown []string
	// preQuery, when set, answers a query before the router does (the
	// targeted pass's statements, ingestion_reopen_targeted_owed_test.go).
	// It runs under mu.
	preQuery func(query string, args []any) (db.Rows, bool)
}

// twoPassOwedKey is the owed table's primary key.
type twoPassOwedKey struct{ domain, scopeID, generationID string }

// twoPassStage is one transaction's uncommitted writes.
type twoPassStage struct {
	reopened []string
	owedSet  map[twoPassOwedKey]time.Time
	owedDel  map[twoPassOwedKey]struct{}
	memo     map[backfill.ScopeGenerationPartition]string
}

func newTwoPassStage() *twoPassStage {
	return &twoPassStage{
		owedSet: map[twoPassOwedKey]time.Time{},
		owedDel: map[twoPassOwedKey]struct{}{},
		memo:    map[backfill.ScopeGenerationPartition]string{},
	}
}

// drain models the reducer finishing every reopened item: in-flight drops to
// zero and the rows are succeeded again (the fake listing always lists them).
func (d *twoPassDB) drain() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.inflight = map[string]map[string]struct{}{}
}

// setPass starts pass n and resets the per-pass counters.
func (d *twoPassDB) setPass(n int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.pass = n
	d.beginsThisPass = 0
	d.memoUpsertsThisPass = 0
}

// owedStatements counts the owed writes pass sent.
func (d *twoPassDB) owedStatements(pass int) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	n := 0
	for _, event := range d.events[pass] {
		if strings.HasPrefix(event, "owed_") {
			n++
		}
	}
	return n
}

func newTwoPassDB() *twoPassDB {
	return &twoPassDB{
		memo:            map[backfill.ScopeGenerationPartition]string{},
		evidence:        map[string]struct{}{},
		insertedPerPass: map[int]int64{},
		reopened:        map[int][]string{},
		owed:            map[twoPassOwedKey]time.Time{},
		inflight:        map[string]map[string]struct{}{},
		events:          map[int][]string{},
		extraFacts:      map[string][][]any{},
	}
}

func twoPassScope(i int) string { return fmt.Sprintf("scope-%02d", i) }
func twoPassGen(i int) string   { return fmt.Sprintf("gen-%02d", i) }
func twoPassRepo(i int) string  { return fmt.Sprintf("repo-%02d", i) }

// twoPassContentFact is one Terraform content fact in partition i that
// attributes its evidence to sourceRepo and names svc-<target>-repo.
func twoPassContentFact(factID string, i int, sourceRepo string, target int) []any {
	targetAlias := fmt.Sprintf("svc-%02d-repo", target)
	payload, err := json.Marshal(map[string]any{
		"repo_id":       sourceRepo,
		"artifact_type": "terraform",
		"relative_path": "main.tf",
		"content":       fmt.Sprintf("app_repo = %q", targetAlias),
		"parsed_file_data": map[string]any{
			"terraform_repo_references": []any{
				map[string]any{"name": targetAlias, "ref_kind": "app_repo", "value": targetAlias},
			},
		},
	})
	if err != nil {
		panic(err)
	}
	return []any{
		factID, twoPassScope(i), twoPassGen(i), "content", "stable-" + factID, "v1", "git",
		int64(1), "high", "git", "src-" + factID, "", "", time.Unix(0, 0).UTC(), false, payload,
	}
}

func twoPassFactRow(i int) []any {
	return twoPassContentFact(fmt.Sprintf("fact-%02d", i), i, twoPassRepo(i), (i+1)%twoPassPartitions)
}

func (d *twoPassDB) answerQuery(query string, args []any) (db.Rows, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.preQuery != nil {
		if rows, ok := d.preQuery(query, args); ok {
			return rows, nil
		}
	}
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
	case query == backfill.ActiveScopeGenerationPartitionsQuery && d.zeroPartitionsPass == d.pass:
		return &queueFakeRows{}, nil
	case query == backfill.ActiveScopeGenerationPartitionsQuery:
		rows := make([][]any, 0, twoPassPartitions)
		for i := 0; i < twoPassPartitions; i++ {
			rows = append(rows, []any{twoPassScope(i), twoPassGen(i)})
		}
		return &queueFakeRows{rows: rows}, nil
	case query == backfill.ListArgoCDGeneratorConfigFactRecordsFirstPageQuery,
		query == backfill.ListArgoCDGeneratorConfigFactRecordsCursorPageQuery,
		query == backfill.LookupArgoCDManifestScopeIndexQuery,
		query == backfill.ListArgoCDBearingPartitionsQuery,
		query == backfill.ListUnchangedPartitionsNeedingPublicationQuery:
		return &queueFakeRows{}, nil
	case query == backfill.DeferredRelationshipKeyFallbackProbeSQL:
		return &queueFakeRows{rows: [][]any{{int64(0)}}}, nil
	case query == backfill.ListDeferredScopedRelationshipFactRecordsQuery:
		scopeID, _ := args[2].(string)
		for i := 0; i < twoPassPartitions; i++ {
			if twoPassScope(i) == scopeID {
				rows := append([][]any{twoPassFactRow(i)}, d.extraFacts[scopeID]...)
				return &queueFakeRows{rows: rows}, nil
			}
		}
		return &queueFakeRows{}, nil
	case query == backfill.LookupDeferredBackfillPartitionMemosQuery && d.failMemoLookupPass == d.pass:
		return nil, fmt.Errorf("twoPassDB: injected memo lookup failure in pass %d", d.pass)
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
	case strings.HasPrefix(query, backfill.ActiveScopeGenerationStateQuery):
		scopeID, _ := args[0].(string)
		for i := 0; i < twoPassPartitions; i++ {
			if twoPassScope(i) == scopeID {
				return &queueFakeRows{rows: [][]any{{twoPassGen(i), "active"}}}, nil
			}
		}
		return &queueFakeRows{}, nil
	case query == listSucceededDeploymentMappingWorkItemsQuery:
		return &queueFakeRows{rows: twoPassListing("wi-dm-%02d")}, nil
	case query == listSucceededCodeImportRepoEdgeWorkItemsQuery:
		return &queueFakeRows{rows: twoPassListing("wi-ci-%02d")}, nil
	case query == listSucceededReducerWorkItemsByDomainQuery,
		query == backfill.ListDeployableUnitReopenCandidatesQuery,
		query == backfill.ListAWSDriftReopenCandidatesQuery,
		query == listContainerIdentityReopenCandidatesQuery,
		query == listKubernetesCorrelationReopenCandidatesQuery,
		query == listKubernetesTopologyReopenCandidatesQuery,
		isGatedCorpusListing(query),
		isTerraformRemoteStateReaderScan(query):
		return &queueFakeRows{}, nil
	case strings.Contains(query, "reducer_waiting_items") && strings.Contains(query, "reopened"),
		query == reducerqueue.ReopenWaitingRowsQuery, query == reducerqueue.WakeNarrowedCorpusWaitsForScopeQuery:
		return &queueFakeRows{rows: [][]any{{int64(0), int64(0)}}}, nil
	default:
		d.unknown = append(d.unknown, firstLineOf(query))
		return nil, fmt.Errorf("twoPassDB: unrecognized query: %s", firstLineOf(query))
	}
}

func twoPassListing(idFormat string) [][]any {
	rows := make([][]any, 0, twoPassPartitions)
	for i := 0; i < twoPassPartitions; i++ {
		rows = append(rows, []any{fmt.Sprintf(idFormat, i), twoPassScope(i), twoPassGen(i)})
	}
	return rows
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
	case query == deleteMaintenanceReopenOwedQuery:
		if stage == nil {
			return nil, fmt.Errorf("twoPassDB: owed delete outside a transaction")
		}
		d.events[d.pass] = append(d.events[d.pass], "owed_delete")
		domain, scopes, generations := twoPassOwedArgs(args)
		for i := range scopes {
			key := twoPassOwedKey{domain: domain, scopeID: scopes[i], generationID: generations[i]}
			delete(stage.owedSet, key)
			stage.owedDel[key] = struct{}{}
		}
		return fakeResultWithRowsAffected{rowsAffected: int64(len(scopes))}, nil
	case query == insertMaintenanceReopenOwedQuery:
		return d.insertOwed(stage, args)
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
		d.memoUpsertsThisPass++
		if d.failMemoUpsertPass == d.pass && d.memoUpsertsThisPass == d.failMemoUpsertAt {
			return nil, fmt.Errorf("twoPassDB: injected memo upsert failure in pass %d", d.pass)
		}
		d.events[d.pass] = append(d.events[d.pass], "memo_upsert")
		for off := 0; off+3 < len(args); off += 4 {
			scopeID, _ := args[off].(string)
			generationID, _ := args[off+1].(string)
			fingerprint, _ := args[off+2].(string)
			partition := backfill.ScopeGenerationPartition{ScopeID: scopeID, GenerationID: generationID}
			if stage == nil {
				d.memo[partition] = fingerprint
			} else {
				stage.memo[partition] = fingerprint
			}
		}
		return fakeResult{}, nil
	case query == flagInFlightRelationshipReplayQuery:
		// #12724 in-flight replay flag: this fake's items are all succeeded
		// between passes, so the flag finds no claimed or running row.
		return fakeResultWithRowsAffected{}, nil
	case strings.Contains(query, "UPDATE fact_work_items"):
		if d.failReopenExecPass == d.pass {
			d.failReopenExecPass = 0
			return nil, fmt.Errorf("twoPassDB: injected reopen failure in pass %d", d.pass)
		}
		var ids []string
		switch v := args[1].(type) {
		case string:
			ids = []string{v}
		case array.StringArray:
			ids = []string(v)
		case []string:
			ids = v
		}
		if stage == nil {
			d.reopened[d.pass] = append(d.reopened[d.pass], ids...)
		} else {
			stage.reopened = append(stage.reopened, ids...)
		}
		return fakeResultWithRowsAffected{rowsAffected: int64(len(ids))}, nil
	default:
		// Advisory locks, phase-state publication and the rest: no state a
		// later pass reads back.
		return fakeResult{}, nil
	}
}

// insertOwed models insertMaintenanceReopenOwedQuery: ON CONFLICT DO NOTHING
// against committed rows (minus this transaction's deletes) and this
// transaction's own inserts. An autocommit insert (stage nil, site A) applies
// at once; a transaction's insert applies on commit.
func (d *twoPassDB) insertOwed(stage *twoPassStage, args []any) (sql.Result, error) {
	if stage == nil {
		d.events[d.pass] = append(d.events[d.pass], "owed_insert_autocommit")
		if d.failOwedAutocommitPass == d.pass {
			d.failOwedAutocommitPass = 0
			return nil, fmt.Errorf("twoPassDB: injected owed insert failure in pass %d", d.pass)
		}
	} else {
		d.events[d.pass] = append(d.events[d.pass], "owed_insert_tx")
	}
	domain, scopes, generations := twoPassOwedArgs(args)
	since, _ := args[3].(time.Time)
	var affected int64
	for i := range scopes {
		key := twoPassOwedKey{domain: domain, scopeID: scopes[i], generationID: generations[i]}
		_, committed := d.owed[key]
		if stage == nil {
			if !committed {
				d.owed[key] = since
				affected++
			}
			continue
		}
		_, staged := stage.owedSet[key]
		if _, deleted := stage.owedDel[key]; deleted {
			committed = false
		}
		if staged || committed {
			continue // ON CONFLICT DO NOTHING keeps the oldest owed_since.
		}
		stage.owedSet[key] = since
		affected++
	}
	return fakeResultWithRowsAffected{rowsAffected: affected}, nil
}

func twoPassOwedArgs(args []any) (string, []string, []string) {
	domain, _ := args[0].(string)
	scopes, _ := args[1].([]string)
	generations, _ := args[2].([]string)
	return domain, scopes, generations
}

func (d *twoPassDB) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	return d.answerQuery(query, args)
}

func (d *twoPassDB) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	return d.answerExec(nil, query, args)
}

func (d *twoPassDB) Begin(context.Context) (db.Transaction, error) {
	d.mu.Lock()
	d.beginsThisPass++
	fail := d.failBeginPass == d.pass && d.beginsThisPass == d.failBeginOrdinal
	d.mu.Unlock()
	if fail {
		return nil, fmt.Errorf("twoPassDB: injected begin failure in pass %d", d.pass)
	}
	return &twoPassTx{database: d, stage: newTwoPassStage()}, nil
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

// Commit applies the transaction's reopens, memo rows and owed writes.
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
	for partition, fingerprint := range tx.stage.memo {
		d.memo[partition] = fingerprint
	}
	for key := range tx.stage.owedDel {
		delete(d.owed, key)
	}
	for key, since := range tx.stage.owedSet {
		d.owed[key] = since
	}
	tx.stage = newTwoPassStage()
	return nil
}

// Rollback discards the transaction's writes.
func (tx *twoPassTx) Rollback() error {
	tx.stage = newTwoPassStage()
	return nil
}
