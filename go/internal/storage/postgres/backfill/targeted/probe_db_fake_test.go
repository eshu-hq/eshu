// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package targeted_test

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill/targeted"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// probeCorpusSize is the partition count of the probe corpus. Partition i
// holds repo-i and one content fact naming svc-(i+1)%N-repo, so the evidence
// edges form a ring and every owed partition has one inbound source.
const probeCorpusSize = 3

// probeDB is a stateful fake over the statements the partition-scoped pass
// issues. Memo rows, evidence ids, phase rows and owed rows persist across
// passes; a transaction's memo, phase, owed and reopen writes apply only on
// Commit, an autocommit write at once (evidence rows apply at once either
// way). It exists to prove the targeted pass's owed-row contract around the
// memo-then-reopen window (#11728), not to prove SQL.
type probeDB struct {
	mu       sync.Mutex
	memo     map[backfill.ScopeGenerationPartition]string
	evidence map[string]struct{}
	phase    map[backfill.ScopeGenerationPartition]struct{}
	// inserted counts evidence rows inserted, by pass.
	inserted map[int]int64
	// reopened lists work item ids a committed reopen transition, by pass.
	reopened map[int][]string
	pass     int
	// failReopenPass fails the first reopen UPDATE of that pass.
	failReopenPass int
	unknown        []string
	// owed is the committed deferred_maintenance_reopen_owed table and
	// events the per-pass order of owed writes and memo upserts; see
	// probe_db_owed_fake_test.go.
	owed   map[probeOwedKey]time.Time
	events map[int][]string
	// extraFacts adds content facts to one scope's deferred fact load.
	extraFacts map[string][][]any
	// factLoadErrByScope injects a per-scope deferred fact-load error; factLoadCounts counts attempts (#11536).
	factLoadErrByScope map[string]error
	factLoadCounts     map[string]int
	// memoLookupErr injects a memo-table read error to test SkipSetUnavailable.
	memoLookupErr error
	// memoLookupFailOnGen injects a memo-table read error only when the
	// queried generation list contains this generation, isolating secondary
	// lookups over affected \ load from the fact loader's memo gate (#13678).
	memoLookupFailOnGen string
	// phaseWrites, replayFlags, and owedDeletes record per-pass writes (#11536).
	phaseWrites, replayFlags, owedDeletes map[int][]backfill.ScopeGenerationPartition
	// failOwedAutocommitPass fails the first autocommit owed insert (site
	// A) of that pass; failBeginPass and failBeginOrdinal fail that Begin of
	// that pass (a later evidence batch failing).
	failOwedAutocommitPass                          int
	failBeginPass, failBeginOrdinal, beginsThisPass int
	// emptyCatalog returns zero repository facts so BuildDeferredScopedFactQueryParams
	// reports hasAnchors == false (#13678).
	emptyCatalog bool
	// moduleSourceRetracts records "gen|repo" pairs retracted via
	// RetractTerraformModuleSourceEvidence, keyed by pass (#13678).
	moduleSourceRetracts map[int][]string
}

func newProbeDB() *probeDB {
	return &probeDB{
		memo:                 map[backfill.ScopeGenerationPartition]string{},
		evidence:             map[string]struct{}{},
		phase:                map[backfill.ScopeGenerationPartition]struct{}{},
		inserted:             map[int]int64{},
		reopened:             map[int][]string{},
		owed:                 map[probeOwedKey]time.Time{},
		events:               map[int][]string{},
		extraFacts:           map[string][][]any{},
		factLoadErrByScope:   map[string]error{},
		factLoadCounts:       map[string]int{},
		phaseWrites:          map[int][]backfill.ScopeGenerationPartition{},
		replayFlags:          map[int][]backfill.ScopeGenerationPartition{},
		owedDeletes:          map[int][]backfill.ScopeGenerationPartition{},
		moduleSourceRetracts: map[int][]string{},
	}
}

func probeScope(i int) string { return fmt.Sprintf("scope-%02d", i) }
func probeGen(i int) string   { return fmt.Sprintf("gen-%02d", i) }
func probeRepo(i int) string  { return fmt.Sprintf("repo-%02d", i) }

func probePartition(i int) backfill.ScopeGenerationPartition {
	return backfill.ScopeGenerationPartition{ScopeID: probeScope(i), GenerationID: probeGen(i)}
}

// probeFactRow is partition i's content fact: it names the next repository.
func probeFactRow(i int) []any {
	target := fmt.Sprintf("svc-%02d-repo", (i+1)%probeCorpusSize)
	payload := fmt.Sprintf(
		`{"repo_id":%q,"artifact_type":"terraform","relative_path":"main.tf","content":"app_repo = \"%s\"","parsed_file_data":{"terraform_repo_references":[{"ref_kind":"app_repo","value":"%s","name":"%s"}]}}`,
		probeRepo(i), target, target, target)
	id := fmt.Sprintf("fact-%02d", i)
	return []any{
		id, probeScope(i), probeGen(i), "content", "stable-" + id, "v1", "git",
		int64(1), "high", "git", "src-" + id, "", "", time.Unix(0, 0).UTC(), false, []byte(payload),
	}
}

// probeRows is a db.Rows over staged rows. Scan supports the destination
// types the pass reads.
type probeRows struct {
	rows [][]any
	at   int
}

func (r *probeRows) Next() bool { return r.at < len(r.rows) }
func (r *probeRows) Err() error { return nil }
func (r *probeRows) Close() error {
	return nil
}

func (r *probeRows) Scan(dest ...any) error {
	row := r.rows[r.at]
	r.at++
	if len(dest) != len(row) {
		return fmt.Errorf("scan destination count = %d, want %d", len(dest), len(row))
	}
	for i := range dest {
		switch target := dest[i].(type) {
		case *string:
			*target, _ = row[i].(string)
		case *bool:
			*target, _ = row[i].(bool)
		case *[]byte:
			*target, _ = row[i].([]byte)
		case *time.Time:
			*target, _ = row[i].(time.Time)
		case *int:
			*target, _ = row[i].(int)
		case *int64:
			*target, _ = row[i].(int64)
		default:
			return fmt.Errorf("probeRows: unsupported scan target %T at column %d", dest[i], i)
		}
	}
	return nil
}

type probeResult struct{ affected int64 }

func (probeResult) LastInsertId() (int64, error)   { return 0, nil }
func (r probeResult) RowsAffected() (int64, error) { return r.affected, nil }

// probeStage is one transaction's uncommitted writes.
type probeStage struct {
	memo        map[backfill.ScopeGenerationPartition]string
	phase       map[backfill.ScopeGenerationPartition]struct{}
	phaseWrites []backfill.ScopeGenerationPartition
	replayFlags []backfill.ScopeGenerationPartition
	owedDeletes []backfill.ScopeGenerationPartition
	reopened    []string
	owedSet     map[probeOwedKey]time.Time
	owedDel     map[probeOwedKey]struct{}
}

func (d *probeDB) listing(prefix string, args []any) *probeRows {
	scopes, _ := args[0].(array.StringArray)
	gens, _ := args[1].(array.StringArray)
	rows := make([][]any, 0, len(scopes))
	for i := range scopes {
		for p := 0; p < probeCorpusSize; p++ {
			if probeScope(p) == scopes[i] && probeGen(p) == gens[i] {
				rows = append(rows, []any{fmt.Sprintf(prefix, p), scopes[i], gens[i]})
			}
		}
	}
	return &probeRows{rows: rows}
}

func (d *probeDB) repoRows(match func(i int) bool) *probeRows {
	rows := make([][]any, 0, probeCorpusSize)
	for i := 0; i < probeCorpusSize; i++ {
		if match(i) {
			rows = append(rows, []any{probeRepo(i), probeScope(i), probeGen(i)})
		}
	}
	return &probeRows{rows: rows}
}

func (d *probeDB) query(query string, args []any) (db.Rows, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	q := targeted.ProductionQueries
	switch {
	case strings.Contains(query, `@> '[{"data_type": "terraform_remote_state"}]'`):
		// The #12701 remote-state reader scan: this corpus has no reads.
		return &probeRows{}, nil
	case strings.Contains(query, "SELECT DISTINCT source_repo_id") && strings.Contains(query, "relationship_evidence_facts"):
		return &probeRows{}, nil
	case strings.HasPrefix(query, backfill.ActiveScopeGenerationQuery):
		scopeID, _ := args[0].(string)
		for i := 0; i < probeCorpusSize; i++ {
			if probeScope(i) == scopeID {
				return &probeRows{rows: [][]any{{probeGen(i)}}}, nil
			}
		}
		return &probeRows{}, nil
	case strings.HasPrefix(query, backfill.ActiveScopeGenerationStateQuery):
		scopeID, _ := args[0].(string)
		for i := 0; i < probeCorpusSize; i++ {
			if probeScope(i) == scopeID {
				return &probeRows{rows: [][]any{{probeGen(i), "active"}}}, nil
			}
		}
		return &probeRows{}, nil
	case strings.HasPrefix(query, "SELECT repo_id, scope_id, generation_id\nFROM (\n"):
		scopes, _ := args[0].(array.StringArray)
		return d.repoRows(func(i int) bool {
			for k := range scopes {
				if scopes[k] == probeScope(i) {
					return true
				}
			}
			return false
		}), nil
	case strings.HasPrefix(query, backfill.ActiveRepositoryGenerationsQuery),
		strings.Contains(query, "AND repo_id = ANY($1)"):
		ids, _ := args[0].(array.StringArray)
		return d.repoRows(func(i int) bool {
			if len(args) == 0 || ids == nil {
				return true
			}
			for _, id := range ids {
				if id == probeRepo(i) {
					return true
				}
			}
			return false
		}), nil
	case strings.Contains(query, "fact_kind = 'repository'"):
		if d.emptyCatalog {
			return &probeRows{}, nil
		}
		rows := make([][]any, 0, probeCorpusSize)
		for i := 0; i < probeCorpusSize; i++ {
			rows = append(rows, []any{
				[]byte(fmt.Sprintf(`{"repo_id":%q,"name":"svc-%02d-repo"}`, probeRepo(i), i)),
				time.Unix(0, 0).UTC(),
			})
		}
		return &probeRows{rows: rows}, nil
	case query == targeted.CatalogBaselineQuery:
		// The owed scope has an earlier generation's memo row carrying the
		// current catalog fingerprint (#7638): baseline present, not stale.
		return &probeRows{rows: [][]any{{true, false}}}, nil
	case query == backfill.LookupDeferredBackfillPartitionMemosQuery:
		if d.memoLookupErr != nil {
			return nil, d.memoLookupErr
		}
		if d.memoLookupFailOnGen != "" && len(args) > 1 {
			if gens, ok := args[1].(array.StringArray); ok {
				for _, genID := range gens {
					if genID == d.memoLookupFailOnGen {
						return nil, fmt.Errorf("probeDB: injected secondary memo lookup failure for %s", genID)
					}
				}
			}
		}
		rows := make([][]any, 0, len(d.memo))
		for partition, fingerprint := range d.memo {
			rows = append(rows, []any{partition.ScopeID, partition.GenerationID, fingerprint})
		}
		return &probeRows{rows: rows}, nil
	case query == backfill.ListDeferredScopedRelationshipFactRecordsQuery:
		scopeID, _ := args[2].(string)
		d.factLoadCounts[scopeID]++
		if err := d.factLoadErrByScope[scopeID]; err != nil {
			return nil, err
		}
		for i := 0; i < probeCorpusSize; i++ {
			if probeScope(i) == scopeID {
				return &probeRows{rows: append([][]any{probeFactRow(i)}, d.extraFacts[scopeID]...)}, nil
			}
		}
		return &probeRows{}, nil
	case query == backfill.ListKeyedUnconditionalMarkerCandidateKeysQuery:
		return &probeRows{}, nil
	case query == backfill.ListKeyedCatalogAnchorCandidateKeysQuery:
		rows := make([][]any, 0, probeCorpusSize)
		for i := 0; i < probeCorpusSize; i++ {
			rows = append(rows, []any{probeScope(i), probeGen(i), fmt.Sprintf("fact-%02d", i)})
		}
		return &probeRows{rows: rows}, nil
	case query == backfill.HydratePartitionRelationshipFactRecordsQuery:
		ids, _ := args[0].(array.StringArray)
		wanted := make(map[string]bool, len(ids))
		for _, id := range ids {
			wanted[id] = true
		}
		rows := make([][]any, 0, len(ids))
		for i := 0; i < probeCorpusSize; i++ {
			if wanted[fmt.Sprintf("fact-%02d", i)] {
				rows = append(rows, probeFactRow(i))
			}
		}
		return &probeRows{rows: rows}, nil
	case query == backfill.ListOnboardedRepoScopedRelationshipFactRecordsFirstPageQuery,
		query == backfill.ListOnboardedRepoScopedRelationshipFactRecordsCursorPageQuery,
		query == backfill.ListOnboardedRepoScopedRelationshipFactRecordsByPartitionFirstPageQuery,
		query == backfill.ListOnboardedRepoScopedRelationshipFactRecordsByPartitionCursorPageQuery:
		if query == backfill.ListOnboardedRepoScopedRelationshipFactRecordsCursorPageQuery ||
			query == backfill.ListOnboardedRepoScopedRelationshipFactRecordsByPartitionCursorPageQuery {
			return &probeRows{}, nil
		}
		rows := make([][]any, 0, probeCorpusSize)
		for i := 0; i < probeCorpusSize; i++ {
			rows = append(rows, probeFactRow(i))
		}
		return &probeRows{rows: rows}, nil
	case query == q.DeploymentMapping:
		return d.listing("wi-dm-%02d", args), nil
	case query == q.CodeImportRepoEdge:
		return d.listing("wi-ci-%02d", args), nil
	case query == q.Correlation, query == q.DeployableUnit, query == q.WorkloadMaterialization,
		query == q.ServiceCatalogCorrelation, query == q.AWSCloudRuntimeDrift, query == q.ContainerImageIdentity,
		query == backfill.ListArgoCDGeneratorConfigFactRecordsFirstPageQuery,
		query == backfill.ListArgoCDGeneratorConfigFactRecordsCursorPageQuery,
		query == backfill.LookupArgoCDManifestScopeIndexQuery,
		query == backfill.ListArgoCDBearingPartitionsQuery,
		query == backfill.ListUnchangedPartitionsNeedingPublicationQuery:
		return &probeRows{}, nil
	case strings.Contains(query, "container_identity_reopen_epochs") &&
		strings.Contains(query, targeted.CorrelationReopenPartitionConjunct):
		return &probeRows{}, nil
	case query == backfill.LookupArgoCDGeneratorConfigScopeIndexCountsQuery:
		return &probeRows{rows: [][]any{{int64(1), int64(0)}}}, nil
	case query == backfill.DeferredRelationshipKeyFallbackProbeSQL:
		return &probeRows{rows: [][]any{{int64(0)}}}, nil
	case strings.Contains(query, "graph_projection_phase_state") && strings.Contains(query, "SELECT"):
		return d.phaseLookup(args), nil
	case strings.Contains(query, "reducer_waiting_items"):
		return &probeRows{rows: [][]any{{int64(0), int64(0)}}}, nil
	default:
		d.unknown = append(d.unknown, firstLine(query))
		return nil, fmt.Errorf("probeDB: unrecognized query: %s", firstLine(query))
	}
}

// phaseLookup answers the backward-evidence phase read: the partition's
// scope_id is the first argument and its generation the fourth.
func (d *probeDB) phaseLookup(args []any) *probeRows {
	scopeID, _ := args[0].(string)
	for _, arg := range args {
		if generationID, ok := arg.(string); ok && strings.HasPrefix(generationID, "gen-") {
			if _, found := d.phase[backfill.ScopeGenerationPartition{ScopeID: scopeID, GenerationID: generationID}]; found {
				return &probeRows{rows: [][]any{{true}}}
			}
		}
	}
	return &probeRows{}
}

func firstLine(query string) string {
	query = strings.TrimSpace(query)
	if idx := strings.IndexByte(query, '\n'); idx >= 0 {
		return query[:idx]
	}
	return query
}

func (d *probeDB) exec(stage *probeStage, query string, args []any) (sql.Result, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if result, ok, err := d.owedExec(stage, query, args); ok {
		return result, err
	}
	switch {
	case strings.Contains(query, "DELETE FROM relationship_evidence_facts"):
		if len(args) >= 4 {
			if kind, _ := args[2].(string); kind == "TERRAFORM_MODULE_SOURCE" {
				genID, _ := args[0].(string)
				repoID, _ := args[3].(string)
				d.moduleSourceRetracts[d.pass] = append(d.moduleSourceRetracts[d.pass], genID+"|"+repoID)
			}
		}
		return probeResult{affected: 0}, nil
	case strings.Contains(query, "relationship_evidence_facts") && strings.Contains(query, "INSERT"):
		var inserted int64
		const columns = 12
		for off := 0; off+columns <= len(args); off += columns {
			id, _ := args[off].(string)
			if _, seen := d.evidence[id]; seen {
				continue
			}
			d.evidence[id] = struct{}{}
			inserted++
		}
		d.inserted[d.pass] += inserted
		return probeResult{affected: inserted}, nil
	case strings.Contains(query, "deferred_backfill_partition_memo") && strings.Contains(query, "INSERT"):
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
		return probeResult{affected: 1}, nil
	case strings.Contains(query, "graph_projection_phase_state") && strings.Contains(query, "INSERT"):
		d.stagePhase(stage, args)
		return probeResult{affected: 1}, nil
	case strings.Contains(query, "UPDATE fact_work_items") && strings.Contains(query, "cross_scope_replay_required"):
		return d.recordReplayFlag(stage, args), nil
	case strings.Contains(query, "UPDATE fact_work_items"):
		if d.failReopenPass == d.pass {
			d.failReopenPass = 0
			return nil, fmt.Errorf("probeDB: injected reopen failure in pass %d", d.pass)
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
		return probeResult{affected: int64(len(ids))}, nil
	default:
		return probeResult{affected: 1}, nil
	}
}

// stagePhase records a published backward-evidence phase row.
func (d *probeDB) stagePhase(stage *probeStage, args []any) {
	scopeID, _ := args[0].(string)
	for _, arg := range args {
		generationID, ok := arg.(string)
		if !ok || !strings.HasPrefix(generationID, "gen-") {
			continue
		}
		partition := backfill.ScopeGenerationPartition{ScopeID: scopeID, GenerationID: generationID}
		if stage == nil {
			d.phase[partition] = struct{}{}
			d.phaseWrites[d.pass] = append(d.phaseWrites[d.pass], partition)
		} else {
			stage.phase[partition] = struct{}{}
			stage.phaseWrites = append(stage.phaseWrites, partition)
		}
		return
	}
}

func (d *probeDB) setPass(n int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.pass = n
	d.beginsThisPass = 0
}

func (d *probeDB) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	return d.query(query, args)
}

func (d *probeDB) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	return d.exec(nil, query, args)
}

func (d *probeDB) Begin(context.Context) (db.Transaction, error) {
	d.mu.Lock()
	d.beginsThisPass++
	fail := d.failBeginPass == d.pass && d.beginsThisPass == d.failBeginOrdinal
	d.mu.Unlock()
	if fail {
		return nil, fmt.Errorf("probeDB: injected begin failure in pass %d", d.pass)
	}
	return &probeTx{database: d, stage: newProbeStage()}, nil
}

func newProbeStage() *probeStage {
	return &probeStage{
		memo:    map[backfill.ScopeGenerationPartition]string{},
		phase:   map[backfill.ScopeGenerationPartition]struct{}{},
		owedSet: map[probeOwedKey]time.Time{},
		owedDel: map[probeOwedKey]struct{}{},
	}
}

type probeTx struct {
	database *probeDB
	stage    *probeStage
}

func (tx *probeTx) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	return tx.database.query(query, args)
}

func (tx *probeTx) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	return tx.database.exec(tx.stage, query, args)
}

// Commit applies the transaction's memo, phase, owed and reopen writes.
func (tx *probeTx) Commit() error {
	d := tx.database
	d.mu.Lock()
	defer d.mu.Unlock()
	d.reopened[d.pass] = append(d.reopened[d.pass], tx.stage.reopened...)
	d.phaseWrites[d.pass] = append(d.phaseWrites[d.pass], tx.stage.phaseWrites...)
	d.replayFlags[d.pass] = append(d.replayFlags[d.pass], tx.stage.replayFlags...)
	d.owedDeletes[d.pass] = append(d.owedDeletes[d.pass], tx.stage.owedDeletes...)
	for partition, fingerprint := range tx.stage.memo {
		d.memo[partition] = fingerprint
	}
	for partition := range tx.stage.phase {
		d.phase[partition] = struct{}{}
	}
	for key := range tx.stage.owedDel {
		delete(d.owed, key)
	}
	for key, since := range tx.stage.owedSet {
		d.owed[key] = since
	}
	tx.stage = newProbeStage()
	return nil
}

// Rollback discards the transaction's writes.
func (tx *probeTx) Rollback() error {
	tx.stage = newProbeStage()
	return nil
}
