// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ingestion

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/testfixtures"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

func TestIngestionStoreCommitScopeGenerationPersistsProjectionInput(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.April, 12, 12, 0, 0, 0, time.UTC)
	commitTx := &fakeTx{}
	// The committed generation introduces repo-123, previously unknown to the
	// (empty) catalog cache, so CommitScopeGeneration also opens a second short
	// transaction for the post-commit relationship backfill (issue #4451, § T8)
	// after releasing the first. The default fakeTx query fallback answers its
	// repository-catalog reload with an empty result, so the backfill finds no
	// cross-repo evidence and commits with no further queries.
	backfillTx := &fakeTx{}
	database := &fakeTransactionalDB{tx: commitTx, txs: []*fakeTx{commitTx, backfillTx}}
	store := NewIngestionStore(database)
	store.Now = func() time.Time { return now }

	scopeValue := scope.IngestionScope{
		ScopeID:       "scope-123",
		SourceSystem:  "git",
		ScopeKind:     scope.KindRepository,
		CollectorKind: scope.CollectorGit,
		PartitionKey:  "repo-123",
		Metadata: map[string]string{
			"repo_id": "repo-123",
		},
	}
	generation := scope.ScopeGeneration{
		GenerationID: "generation-456",
		ScopeID:      "scope-123",
		ObservedAt:   time.Date(2026, time.April, 12, 11, 59, 0, 0, time.UTC),
		IngestedAt:   now,
		Status:       scope.GenerationStatusPending,
		TriggerKind:  scope.TriggerKindSnapshot,
	}
	envelopes := []facts.Envelope{{
		FactID:        "fact-1",
		ScopeID:       "scope-123",
		GenerationID:  "generation-456",
		FactKind:      "repository",
		StableFactKey: "repository:repo-123",
		ObservedAt:    generation.ObservedAt,
		Payload:       map[string]any{"graph_id": "repo-123"},
		SourceRef: facts.Ref{
			SourceSystem: "git",
			FactKey:      "fact-key",
		},
	}}

	if err := store.CommitScopeGeneration(context.Background(), scopeValue, generation, testfixtures.FactChannel(envelopes)); err != nil {
		t.Fatalf("CommitScopeGeneration() error = %v, want nil", err)
	}

	// Two Begin() calls: the atomic commit above, plus the post-commit
	// relationship backfill transaction it triggers for the newly onboarded
	// repo-123 (issue #4451, § T8).
	if got, want := database.beginCalls, 2; got != want {
		t.Fatalf("begin call count = %d, want %d", got, want)
	}
	if !commitTx.committed {
		t.Fatal("commit transaction committed = false, want true")
	}
	if commitTx.rolledBack {
		t.Fatal("commit transaction rolledBack = true, want false")
	}
	if !backfillTx.committed {
		t.Fatal("post-commit backfill transaction committed = false, want true")
	}
	if backfillTx.rolledBack {
		t.Fatal("post-commit backfill transaction rolledBack = true, want false")
	}
	// The fact_records upsert now runs as a query (INSERT ... RETURNING
	// fact_id), not a plain exec, so upsertFactBatchReturningAccepted can learn
	// which fact_ids the fencing_token guard actually accepted (issue #4444
	// review, codex P1). It no longer appears in commitTx.execs.
	//
	// The scope upsert likewise runs as a query since #7766 folded the
	// retirement marker gate into it (WITH gate AS ... RETURNING the gate
	// state): the gate and the write share one statement snapshot.
	if got, want := len(commitTx.execs), 10; got != want {
		t.Fatalf("exec count = %d, want %d", got, want)
	}
	for index, want := range []string{
		"pg_advisory_xact_lock_shared",
		"set_config('eshu.package_manifest_consumption_keys_writer'",
		"INSERT INTO scope_generations",
		"DELETE FROM relationship_reference_candidate_keys",
		"DELETE FROM package_manifest_consumption_keys",
		"DELETE FROM package_registry_identity_keys",
		"DELETE FROM security_alert_reconciliation_keys",
		"INSERT INTO argocd_manifest_scope_index",
		"INSERT INTO fact_work_items",
		"pg_notify",
	} {
		if !strings.Contains(commitTx.execs[index].query, want) {
			t.Fatalf("exec[%d] query = %q, want substring %q", index, commitTx.execs[index].query, want)
		}
	}
	foundGatedScopeUpsert := false
	for _, query := range commitTx.queries {
		if strings.Contains(query.query, "INSERT INTO ingestion_scopes") &&
			strings.Contains(query.query, "WITH gate AS") &&
			strings.Contains(query.query, "FROM repository_retirements") {
			foundGatedScopeUpsert = true
			break
		}
	}
	if !foundGatedScopeUpsert {
		t.Fatalf("transaction queries = %#v, want the gated scope upsert with the retirement marker CTE", commitTx.queries)
	}
	if got, want := commitTx.execs[8].args[3], "source_local"; got != want {
		t.Fatalf("projector domain arg = %v, want %v", got, want)
	}
	foundFactRecordsQuery := false
	for _, query := range commitTx.queries {
		if strings.Contains(query.query, "INSERT INTO fact_records") && strings.Contains(query.query, "RETURNING fact_id") {
			foundFactRecordsQuery = true
			break
		}
	}
	if !foundFactRecordsQuery {
		t.Fatalf("transaction queries = %#v, want a fact_records RETURNING fact_id upsert", commitTx.queries)
	}
}

func TestIngestionStoreCommitScopeGenerationLogsCommitStages(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.April, 12, 12, 0, 0, 0, time.UTC)
	database := &fakeTransactionalDB{tx: &fakeTx{}}
	var logs bytes.Buffer
	store := NewIngestionStore(database)
	store.Now = func() time.Time { return now }
	store.Logger = slog.New(slog.NewJSONHandler(&logs, nil))

	scopeValue := scope.IngestionScope{
		ScopeID:       "scope-123",
		SourceSystem:  "git",
		ScopeKind:     scope.KindRepository,
		CollectorKind: scope.CollectorGit,
		PartitionKey:  "repo-123",
	}
	generation := scope.ScopeGeneration{
		GenerationID: "generation-456",
		ScopeID:      "scope-123",
		ObservedAt:   time.Date(2026, time.April, 12, 11, 59, 0, 0, time.UTC),
		IngestedAt:   now,
		Status:       scope.GenerationStatusPending,
		TriggerKind:  scope.TriggerKindSnapshot,
	}
	envelopes := []facts.Envelope{{
		FactID:        "fact-1",
		ScopeID:       "scope-123",
		GenerationID:  "generation-456",
		FactKind:      "repository",
		StableFactKey: "repository:repo-123",
		ObservedAt:    generation.ObservedAt,
		Payload:       map[string]any{"graph_id": "repo-123"},
		SourceRef: facts.Ref{
			SourceSystem: "git",
			FactKey:      "fact-key",
		},
	}}

	if err := store.CommitScopeGeneration(context.Background(), scopeValue, generation, testfixtures.FactChannel(envelopes)); err != nil {
		t.Fatalf("CommitScopeGeneration() error = %v, want nil", err)
	}

	output := logs.String()
	for _, want := range []string{
		`"msg":"ingestion commit stage completed"`,
		`"stage":"begin_transaction"`,
		`"stage":"upsert_facts"`,
		`"fact_count":1`,
		`"batch_count":1`,
		`"stage":"commit_transaction"`,
	} {
		if !strings.Contains(output, want) {
			t.Fatalf("commit stage logs missing %s:\n%s", want, output)
		}
	}
}

func TestIngestionStoreCommitScopeGenerationRollsBackOnProjectorEnqueueFailure(t *testing.T) {
	t.Parallel()

	database := &fakeTransactionalDB{
		tx: &fakeTx{
			execErrors: map[int]error{
				// The projector enqueue moved to exec 4 when #11942 added
				// transactional argocd_manifest_scope_index persistence before
				// enqueueing projector work.
				4: errors.New("insert projector work failed"),
			},
		},
	}
	store := NewIngestionStore(database)

	scopeValue := scope.IngestionScope{
		ScopeID:       "scope-123",
		SourceSystem:  "git",
		ScopeKind:     scope.KindRepository,
		CollectorKind: scope.CollectorGit,
		PartitionKey:  "repo-123",
	}
	generation := scope.ScopeGeneration{
		GenerationID: "generation-456",
		ScopeID:      "scope-123",
		ObservedAt:   time.Date(2026, time.April, 12, 11, 59, 0, 0, time.UTC),
		IngestedAt:   time.Date(2026, time.April, 12, 12, 0, 0, 0, time.UTC),
		Status:       scope.GenerationStatusPending,
		TriggerKind:  scope.TriggerKindSnapshot,
	}

	err := store.CommitScopeGeneration(context.Background(), scopeValue, generation, nil)
	if err == nil {
		t.Fatal("CommitScopeGeneration() error = nil, want non-nil")
	}
	if !strings.Contains(err.Error(), "enqueue projector work") {
		t.Fatalf("CommitScopeGeneration() error = %q, want enqueue projector work context", err)
	}
	if database.tx.committed {
		t.Fatal("transaction committed = true, want false")
	}
	if !database.tx.rolledBack {
		t.Fatal("transaction rolledBack = false, want true")
	}
}

func TestUpsertIngestionScopeQueryPreservesActiveStatusDuringPendingRefresh(t *testing.T) {
	t.Parallel()

	for _, want := range []string{
		"ingestion_scopes.active_generation_id IS NOT NULL",
		"EXCLUDED.active_generation_id IS NULL",
		"EXCLUDED.status = 'pending'",
		"THEN ingestion_scopes.status",
	} {
		if !strings.Contains(upsertIngestionScopeQuery, want) {
			t.Fatalf("upsertIngestionScopeQuery missing %q", want)
		}
	}
}

func TestListLatestRelationshipFactRecordsQueryQualifiesFactColumns(t *testing.T) {
	t.Parallel()

	if !strings.Contains(listLatestRelationshipFactRecordsQuery, "\n    fact.scope_id,\n") {
		t.Fatalf("listLatestRelationshipFactRecordsQuery must qualify fact.scope_id:\n%s", listLatestRelationshipFactRecordsQuery)
	}
	if !strings.Contains(listLatestRelationshipFactRecordsQuery, "\n    fact.generation_id,\n") {
		t.Fatalf("listLatestRelationshipFactRecordsQuery must qualify fact.generation_id:\n%s", listLatestRelationshipFactRecordsQuery)
	}
}

func TestIngestionStoreCommitClaimedScopeGenerationFencesClaimInTransaction(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.May, 10, 10, 30, 0, 0, time.UTC)
	database := &fakeTransactionalDB{tx: &fakeTx{}}
	store := NewIngestionStore(database)
	store.Now = func() time.Time { return now }

	scopeValue := scope.IngestionScope{
		ScopeID:       "scope-claimed",
		SourceSystem:  "terraform_state",
		ScopeKind:     scope.KindStateSnapshot,
		CollectorKind: scope.CollectorTerraformState,
		PartitionKey:  "tfstate:claimed",
	}
	generation := scope.ScopeGeneration{
		GenerationID: "generation-claimed",
		ScopeID:      "scope-claimed",
		ObservedAt:   now,
		IngestedAt:   now,
		Status:       scope.GenerationStatusPending,
		TriggerKind:  scope.TriggerKindSnapshot,
	}
	mutation := workflow.ClaimMutation{
		WorkItemID:    "work-item-claimed",
		ClaimID:       "claim-claimed",
		FencingToken:  7,
		OwnerID:       "collector-owner",
		ObservedAt:    now,
		LeaseDuration: time.Minute,
	}

	err := store.CommitClaimedScopeGeneration(
		context.Background(),
		mutation,
		scopeValue,
		generation,
		testfixtures.FactChannel([]facts.Envelope{{
			FactID:        "fact-claimed",
			ScopeID:       scopeValue.ScopeID,
			GenerationID:  generation.GenerationID,
			FactKind:      "terraform_state_snapshot",
			StableFactKey: "snapshot:claimed",
			ObservedAt:    now,
			Payload:       map[string]any{"serial": float64(1)},
		}}),
	)
	if err != nil {
		t.Fatalf("CommitClaimedScopeGeneration() error = %v, want nil", err)
	}
	if got, want := database.beginCalls, 1; got != want {
		t.Fatalf("begin call count = %d, want %d", got, want)
	}
	// The fact_records upsert now runs as a query (INSERT ... RETURNING
	// fact_id), not a plain exec (issue #4444 review, codex P1), so it no
	// longer appears in db.tx.execs. The scope upsert likewise runs as a
	// query since #7766 folded the retirement marker gate into it.
	if got, want := len(database.tx.execs), 11; got != want {
		t.Fatalf("exec count = %d, want %d", got, want)
	}
	if got := database.tx.execs[0].query; !strings.Contains(got, "WITH candidate AS") || !strings.Contains(got, "workflow_claims") || !strings.Contains(got, "status = 'active'") {
		t.Fatalf("first exec query = %q, want active claim fence mutation", got)
	}
	if got := database.tx.execs[1].query; !strings.Contains(got, "pg_advisory_xact_lock_shared") {
		t.Fatalf("second exec query = %q, want shared maintenance barrier after claim fence", got)
	}
	if got := database.tx.execs[2].query; !strings.Contains(got, "set_config('eshu.package_manifest_consumption_keys_writer'") {
		t.Fatalf("third exec query = %q, want transaction-local package manifest writer marker", got)
	}
	if !database.tx.committed {
		t.Fatal("transaction committed = false, want true")
	}
}

type fakeTransactionalDB struct {
	tx             *fakeTx
	txs            []*fakeTx
	beginCalls     int
	beginErr       error
	queries        []fakeQueryCall
	queryResponses []queueFakeRows
	recheckRows    map[string]queueFakeRows // see rememberRecheckRead
}

func (f *fakeTransactionalDB) Begin(context.Context) (db.Transaction, error) {
	f.beginCalls++
	if f.beginErr != nil {
		return nil, f.beginErr
	}
	if len(f.txs) > 0 {
		tx := f.txs[0]
		f.txs = f.txs[1:]
		return f.withRecheckRows(tx), nil
	}
	return f.withRecheckRows(f.tx), nil
}

// ExecContext rejects every outer-db write except the whole pass's site A
// owed insert (#11728 F2), which runs on the autocommit handle by design
// before the fan-in.
func (f *fakeTransactionalDB) ExecContext(_ context.Context, query string, _ ...any) (sql.Result, error) {
	if query == insertMaintenanceReopenOwedQuery {
		return fakeResult{}, nil
	}
	return nil, errors.New("unexpected ExecContext on outer db")
}

func (f *fakeTransactionalDB) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	f.queries = append(f.queries, fakeQueryCall{query: query, args: args})
	// The #12701 remote-state reader scan answers "no reads" outside the FIFO,
	// so staged snapshot reads keep their order.
	if isTerraformRemoteStateReaderScan(query) {
		return &queueFakeRows{}, nil
	}
	// The open-retirement source-filter probe (issue #10822) answers zero
	// outside the FIFO for the same reason.
	if query == backfill.OpenRepositoryRetirementsCountQuery {
		return &queueFakeRows{rows: [][]any{{int64(0)}}}, nil
	}
	if len(f.queryResponses) == 0 {
		// The repository catalog now loads through the store's base connection
		// (issue #3481 shared cache), not the per-commit transaction. Answer it
		// with an empty catalog so commit-path tests that do not stage explicit
		// responses behave as they did when the load ran on the transaction.
		if strings.Contains(query, "FROM fact_records") && strings.Contains(query, "fact_kind = 'repository'") {
			return &queueFakeRows{}, nil
		}
		if query == backfill.ActiveScopeGenerationStateQuery ||
			query == backfill.LookupArgoCDManifestScopeIndexQuery ||
			query == backfill.ListArgoCDBearingPartitionsQuery {
			return &queueFakeRows{}, nil
		}
		return nil, errors.New("unexpected QueryContext on outer db")
	}

	rows := f.queryResponses[0]
	f.queryResponses = f.queryResponses[1:]
	f.rememberRecheckRead(query, rows)
	if rows.err != nil {
		return nil, rows.err
	}

	return &rows, nil
}

type fakeTx struct {
	execs          []fakeExecCall
	queries        []fakeQueryCall
	execErrors     map[int]error
	queryResponses []queueFakeRows
	committed      bool
	rolledBack     bool
	rollbackHook   func()
	recheckRows    map[string]queueFakeRows // see fakeTx.recheckRead
	zeroRowExec    string                   // this exact statement reports zero rows affected
	owed           *fakeOwedState           // #11728 owed-set reads; see fakeTx.owedRead
}

func (f *fakeTx) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	callIndex := len(f.execs)
	f.execs = append(f.execs, fakeExecCall{query: query, args: args})
	if err := f.execErrors[callIndex]; err != nil {
		return nil, err
	}
	if f.zeroRowExec != "" && query == f.zeroRowExec {
		return fakeResultWithRowsAffected{}, nil
	}
	return fakeResult{}, nil
}

func (f *fakeTx) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	f.queries = append(f.queries, fakeQueryCall{query: query, args: args})
	if rows, ok, err := f.recheckRead(query); ok {
		return rows, err
	}
	if rows, ok := f.owedRead(query); ok {
		return rows, nil
	}
	// #10876: the phase publish wakes parked phase_committed waits in the
	// same transaction. No waits are parked in these fixtures, so the wake
	// is a no-op (0, 0). Matched by the waiting-table name plus the reopen
	// CTE, ahead of the staged positional responses, so the wake never
	// consumes a scripted response and a genuinely unknown statement still
	// falls through to the error below.
	if strings.Contains(query, "reducer_waiting_items") && strings.Contains(query, "reopened") {
		return &queueFakeRows{rows: [][]any{{int64(0), int64(0)}}}, nil
	}
	if len(f.queryResponses) > 0 {
		rows := f.queryResponses[0]
		f.queryResponses = f.queryResponses[1:]
		if rows.err != nil {
			return nil, rows.err
		}
		return &rows, nil
	}
	if isFakeTxDefaultLatestGenerationQuery(query) {
		return &queueFakeRows{}, nil
	}
	if strings.Contains(query, "FROM fact_records") && strings.Contains(query, "fact_kind = 'repository'") {
		return &queueFakeRows{}, nil
	}
	if strings.Contains(query, "INSERT INTO fact_records") && strings.Contains(query, "RETURNING fact_id") {
		// Default: every fact_id in the batch is accepted (no fencing conflict),
		// matching the common case tests in this file exercise. Tests that need
		// to simulate a fenced-out fact_id stage an explicit queryResponses entry
		// instead.
		return &queueFakeRows{rows: fakeAcceptedFactIDRows(args)}, nil
	}
	if strings.Contains(query, "WITH gate AS") && strings.Contains(query, "INSERT INTO ingestion_scopes") {
		// Default: no retirement tombstone is open, so the folded marker
		// gate admits (#7766). Tests that need a refusal or a re-admission
		// stage an explicit queryResponses entry instead.
		return &queueFakeRows{rows: [][]any{{sql.NullString{}, sql.NullString{}}}}, nil
	}
	if strings.Contains(query, "domain = 'code_import_repo_edge'") {
		// code_import_repo_edge reopen listing: default to no succeeded items so
		// the reopen no-ops in tests that do not stage explicit responses for it.
		return &queueFakeRows{}, nil
	}
	if strings.Contains(query, "domain = 'deployment_mapping'") {
		// deployment_mapping reopen listing: default to no succeeded items so the
		// reopen no-ops in tests that do not stage explicit responses for it.
		return &queueFakeRows{}, nil
	}
	if query == backfill.ListDeployableUnitReopenCandidatesQuery {
		// deployable_unit_correlation's changed-evidence listing (#8283):
		// default to no candidates, like the generic correlation listing below.
		return &queueFakeRows{}, nil
	}
	if query == backfill.ListAWSDriftReopenCandidatesQuery {
		// aws_cloud_runtime_drift's changed-evidence listing (#10878):
		// default to no candidates, like the listings above.
		return &queueFakeRows{}, nil
	}
	if query == listContainerIdentityReopenCandidatesQuery ||
		query == listKubernetesCorrelationReopenCandidatesQuery ||
		query == listKubernetesTopologyReopenCandidatesQuery {
		// The epoch-gated listings of container_image_identity (#10878),
		// kubernetes_correlation_materialization, and
		// kubernetes_topology_materialization (#12231): default to no
		// candidates, like the listings above.
		return &queueFakeRows{}, nil
	}
	if query == backfill.ListCorpusReopenCandidatesQueries["workload_materialization"] ||
		query == backfill.ListCorpusReopenCandidatesQueries["service_catalog_correlation"] {
		// The narrowed gated listings (#10877): default to no candidates,
		// like the deployable_unit_correlation listing above. Matched by
		// identity with the production constants.
		return &queueFakeRows{}, nil
	}
	if query == reducerqueue.ReopenWaitingRowsQuery || query == reducerqueue.WakeNarrowedCorpusWaitsForScopeQuery {
		// The waiting wakes (coarse #10876, narrowed #10877): no parked
		// waits in these fixtures, so both report a zero wake. Matched by
		// identity with the production constants.
		return &queueFakeRows{rows: [][]any{{int64(0), int64(0)}}}, nil
	}
	if query == listSucceededReducerWorkItemsByDomainQuery {
		// Cross-scope correlation reopen listing (one call per domain in
		// CrossScopeCorrelationReopenDomains, now issued on the ingester's
		// maintenance pass as well as bootstrap-index's): default to no succeeded
		// items so the reopen no-ops in tests that do not stage explicit responses.
		//
		// Matched by identity with the production constant, not by a fragment of
		// its text. A legitimate rewrite of the listing (renaming the `work` alias,
		// reshaping the floor CTE) then keeps hitting this default instead of
		// falling through to "unexpected query in transaction", so such a rewrite
		// fails on whatever assertion it actually broke.
		return &queueFakeRows{}, nil
	}
	if strings.Contains(query, "FROM deferred_backfill_partition_memo") {
		// Reopen partition-memo gate lookup: default to no memo rows (every
		// candidate partition is a memo miss and reopens), matching the legacy
		// unconditional-reopen contract for tests that do not stage explicit memo
		// rows.
		return &queueFakeRows{}, nil
	}
	if strings.HasPrefix(query, backfill.ActiveScopeGenerationQuery) ||
		strings.HasPrefix(query, backfill.ActiveScopeGenerationStateQuery) ||
		query == backfill.LookupArgoCDManifestScopeIndexQuery ||
		query == backfill.ListArgoCDBearingPartitionsQuery {
		// The deferred backfill fan-in's under-lock generation re-read: default
		// to "this scope has no generation", the same empty answer the
		// corpus-wide latest_generations default above gives, so a fixture that
		// stages no generation state publishes no readiness. Matched by identity
		// with the production constant for the same reason as the listing above.
		return &queueFakeRows{}, nil
	}
	return nil, errors.New("unexpected query in transaction")
}

// deferredFanInFakeTx builds the transaction the deferred backfill's
// per-partition fan-in publication opens after every evidence batch has
// committed (publishDeferredBackfillPartitions). Its single query is the
// under-lock re-read of the partition's scope generation; answering with
// generationID keeps the partition live so the fixture exercises the publish
// path rather than the generation-advanced skip.
func deferredFanInFakeTx(generationID string) *fakeTx {
	return &fakeTx{queryResponses: []queueFakeRows{{rows: [][]any{{generationID, "active"}}}}}
}

// fakeAcceptedFactIDRows extracts the fact_id ($1 of every columnsPerFactRow
// argument group) from a fact-batch RETURNING query's args, simulating "every
// row accepted" for fakes that do not track fencing_token state.
func fakeAcceptedFactIDRows(args []any) [][]any {
	rows := make([][]any, 0, len(args)/columnsPerFactRow)
	for off := 0; off < len(args); off += columnsPerFactRow {
		rows = append(rows, []any{args[off].(string)})
	}
	return rows
}

func (f *fakeTx) Commit() error {
	f.committed = true
	return nil
}

func (f *fakeTx) Rollback() error {
	if f.rollbackHook != nil {
		f.rollbackHook()
	}
	f.rolledBack = true
	return nil
}

// TestMarkScopeGenerationDeltaIncrementalReturnsErrorOnZeroRowsAffected proves
// M-11: zero rows affected must return an error so silent unstamping cannot
// happen.
func TestMarkScopeGenerationDeltaIncrementalReturnsErrorOnZeroRowsAffected(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{execResults: []sql.Result{fakeResultWithRowsAffected{rowsAffected: 0}}}
	err := markScopeGenerationDeltaIncremental(context.Background(), db, "scope-1", "gen-missing")
	if err == nil {
		t.Fatal("markScopeGenerationDeltaIncremental(0 rows) error = nil, want non-nil error")
	}

	okDB := &fakeExecQueryer{execResults: []sql.Result{fakeResultWithRowsAffected{rowsAffected: 1}}}
	if err := markScopeGenerationDeltaIncremental(context.Background(), okDB, "scope-1", "gen-1"); err != nil {
		t.Fatalf("markScopeGenerationDeltaIncremental(1 row) error = %v, want nil", err)
	}
}
