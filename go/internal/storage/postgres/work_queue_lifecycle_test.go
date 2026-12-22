// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fixtures"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/semantic"
)

func TestReducerQueueFailClassifiesGraphWriteTimeoutAfterAttemptBudget(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.April, 12, 11, 0, 0, 0, time.UTC)
	database := &fakeExecQueryer{}
	queue := ReducerQueue{
		database:      database,
		LeaseOwner:    "reducer-1",
		LeaseDuration: time.Minute,
		RetryDelay:    2 * time.Minute,
		MaxAttempts:   3,
		Now:           func() time.Time { return now },
	}
	intent := reducercontract.Intent{
		IntentID:     "intent-1",
		AttemptCount: 3,
	}
	cause := fmt.Errorf("semantic materialization: %w", sourcecypher.GraphWriteTimeoutError{
		Operation:   "neo4j execute timed out",
		Timeout:     30 * time.Second,
		TimeoutHint: "ESHU_CANONICAL_WRITE_TIMEOUT",
		Summary:     "semantic label=Annotation rows=10",
		Cause:       context.DeadlineExceeded,
	})

	if err := queue.Fail(context.Background(), intent, cause); err != nil {
		t.Fatalf("Fail() error = %v, want nil", err)
	}

	// #10879 phase 1 reports the terminal match count through
	// QueryContext, so the dead-letter statement lands in queries.
	if got, want := len(database.queries), 1; got != want {
		t.Fatalf("query count = %d, want %d", got, want)
	}
	// #11159: the fail statement dead-letters the unflagged terminal
	// outcome through its ELSE arm.
	if !strings.Contains(database.queries[0].query, "THEN 'pending' ELSE 'dead_letter' END") {
		t.Fatalf("exhausted timeout should dead-letter, query:\n%s", database.queries[0].query)
	}
	if got, want := database.queries[0].args[1], "graph_write_timeout"; got != want {
		t.Fatalf("failure class = %v, want %v", got, want)
	}
	if got, want := database.queries[0].args[3], "semantic label=Annotation rows=10"; got != want {
		t.Fatalf("failure details = %v, want %v", got, want)
	}
}

func TestReducerQueueAckAndFailUpdateClaimedWork(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.April, 12, 11, 0, 0, 0, time.UTC)
	database := &fakeExecQueryer{}
	queue := ReducerQueue{
		database:      database,
		LeaseOwner:    "reducer-1",
		LeaseDuration: time.Minute,
		Now:           func() time.Time { return now },
	}

	intent := reducercontract.Intent{IntentID: "intent-1"}
	if err := queue.Ack(context.Background(), intent, reducercontract.Result{}); err != nil {
		t.Fatalf("Ack() error = %v, want nil", err)
	}
	if err := queue.Fail(context.Background(), intent, errors.New("boom")); err != nil {
		t.Fatalf("Fail() error = %v, want nil", err)
	}
	// #10879 phase 1 reports terminal match counts through QueryContext:
	// the ack and the dead letter land in queries, with nothing left
	// for ExecContext.
	if got, want := len(database.queries), 2; got != want {
		t.Fatalf("query count = %d, want %d", got, want)
	}
}

func TestBootstrapWorkItemSchemaIncludesPayloadAndLeaseOwner(t *testing.T) {
	t.Parallel()

	var workItemSQL string
	for _, def := range BootstrapDefinitions() {
		if def.Name == "fact_work_items" {
			workItemSQL = def.SQL
			break
		}
	}
	if workItemSQL == "" {
		t.Fatal("fact_work_items definition missing")
	}
	for _, want := range []string{
		"lease_owner TEXT NULL",
		"conflict_domain TEXT NOT NULL DEFAULT 'scope'",
		"conflict_key TEXT NULL",
		"payload JSONB NOT NULL DEFAULT '{}'::jsonb",
		"ADD COLUMN IF NOT EXISTS conflict_domain TEXT NOT NULL DEFAULT 'scope'",
		"ADD COLUMN IF NOT EXISTS conflict_key TEXT NULL",
		"fact_work_items_reducer_conflict_claim_idx",
		"fact_work_items_reducer_source_claim_idx",
		// At most one live reducer lease per conflict key (#4137, completing #3558).
		"fact_work_items_reducer_live_lease_uniq",
		"WHERE stage = 'reducer' AND status IN ('claimed', 'running')",
		"payload->>'source_system'",
		"COALESCE(conflict_key, scope_id)",
	} {
		if !strings.Contains(workItemSQL, want) {
			t.Fatalf("work item SQL missing %q", want)
		}
	}
}

type fakeExecQueryer struct {
	// mu guards every slice in this struct so the fake is safe to use from
	// concurrent ExecContext callers. The ContentWriter's parallel-batch
	// path (content_writer_batch.go) issues concurrent ExecContext calls per
	// upsert batch; the prior unguarded slice appends were racy under -race
	// and produced flaky ordering in tests that index db.execs.
	mu                               sync.Mutex
	execs                            []fakeExecCall
	execErrors                       []error
	execResults                      []sql.Result
	queries                          []fakeQueryCall
	callOrder                        []string
	recordCallOrder                  bool
	queryResponses                   []queueFakeRows
	beginReadOnlyRepeatableReadCalls int
	transactionQueryCalls            int
	transactionExecCalls             int
	transactionCommitCalls           int
	transactionRollbackCalls         int
	beginReadOnlyRepeatableReadErr   error
	transactionCommitErr             error
	transactionRollbackErr           error

	// deferredFactsByScope, when non-nil, routes the per-scope deferred backfill
	// fact query (backfill.ListDeferredScopedRelationshipFactRecordsQuery, issue #3710) to a
	// scope-keyed response instead of the FIFO queryResponses queue. The key is the
	// query's $3 scope_id argument. This keeps deferred-backfill fixtures
	// deterministic now that the load fans out one query per (scope, generation)
	// partition concurrently, so the FIFO order is no longer fixed. A scope absent
	// from the map yields zero rows.
	deferredFactsByScope map[string][][]any

	// stagedActiveGenerations accumulates the (repo_id, scope_id,
	// generation_id) rows this fake served for backfill.ActiveRepositoryGenerationsQuery,
	// so the deferred backfill's per-partition fan-in can re-read a scope's
	// active generation and get the same answer the batches did.
	stagedActiveGenerations [][]any

	// staleFingerprintRows answers the #7230 fingerprint reap's stale-id
	// reads (staleFingerprintEntityIDsSQL, staleFingerprintBandEntityIDsSQL)
	// keyed by query, independent of FIFO order. A query absent from the map
	// yields zero rows: shared fixtures model side tables whose entities all
	// still exist, so the reap reads nothing stale and issues no delete.
	staleFingerprintRows map[string][][]any

	// contentFilePathRows answers the #7447 full-snapshot reap's stored-path
	// read (listContentFilePathsSQL) with one {relative_path} row per stored
	// path, independent of FIFO order. Nil yields zero rows: shared fixtures
	// model a repository with nothing stored.
	contentFilePathRows [][]any

	// heldWorkItemRows answers the #11215 held-work-item probe
	// (heldWorkItemsQuery) with one row per colliding id, independent of FIFO
	// order. Nil yields zero rows: a shortfall is then a benign duplicate.
	heldWorkItemRows [][]any
}

type fakeExecCall struct {
	query string
	args  []any
}

func (f *fakeExecQueryer) ExecContext(
	_ context.Context,
	query string,
	args ...any,
) (sql.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.recordCallOrder {
		f.callOrder = append(f.callOrder, "exec:"+query)
	}
	f.execs = append(f.execs, fakeExecCall{query: query, args: args})
	if len(f.execErrors) > 0 {
		err := f.execErrors[0]
		f.execErrors = f.execErrors[1:]
		return nil, err
	}
	if len(f.execResults) > 0 {
		result := f.execResults[0]
		f.execResults = f.execResults[1:]
		return result, nil
	}
	return fakeResult{}, nil
}

func (f *fakeExecQueryer) QueryContext(
	_ context.Context,
	query string,
	args ...any,
) (db.Rows, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.recordCallOrder {
		f.callOrder = append(f.callOrder, "query:"+query)
	}
	call := newFakeQueryCall(query, args)
	f.queries = append(f.queries, call)
	args = call.args

	// Route the per-scope deferred backfill fact query to a scope-keyed response
	// when configured, independent of FIFO order (issue #3710). args[2] is the $3
	// scope_id parameter.
	if f.deferredFactsByScope != nil && query == backfill.ListDeferredScopedRelationshipFactRecordsQuery {
		scopeID, _ := scopeIDFromDeferredFactArgs(args)
		return &queueFakeRows{rows: f.deferredFactsByScope[scopeID]}, nil
	}

	// The partition memo gate's batched lookup (issue #3624 Track 1 / B') always
	// resolves to "no memo rows" here, independent of FIFO order: existing
	// deferred-backfill fixtures model a fresh/bootstrap corpus with no prior
	// memo state, so every candidate partition is correctly a memo MISS and the
	// legacy full-load path this fake exercises is unaffected. A test that wants
	// to exercise a memo HIT constructs its own queryer instead of this shared
	// fake.
	if query == backfill.LookupDeferredBackfillPartitionMemosQuery {
		return &queueFakeRows{}, nil
	}

	// The #12701 remote-state reader scan answers "no reads" (see
	// remote_state_fakes_test.go).
	if isTerraformRemoteStateReaderScan(query) {
		return &queueFakeRows{}, nil
	}

	// The partition memo write's ArgoCD-bearing check (issue #3624 Track 1 / B')
	// always resolves to "no ArgoCD-bearing partitions" here, independent of
	// FIFO order: none of the shared fixture's facts carry an ArgoCD marker, so
	// every memo candidate is correctly non-ArgoCD-bearing and gets a memo row.
	// A test exercising the ArgoCD carve-out constructs its own queryer instead.
	if query == backfill.LookupArgoCDManifestScopeIndexQuery || query == backfill.ListArgoCDBearingPartitionsQuery {
		return &queueFakeRows{}, nil
	}

	// The version-1 key fallback probe (issue #10875) always resolves to zero
	// missing rows here, independent of FIFO order: fixtures model a corpus
	// whose sidecar state the loader path under test does not manage, so the
	// probe must not consume a scripted response staged for a later query.
	if query == backfill.DeferredRelationshipKeyFallbackProbeSQL {
		return &queueFakeRows{rows: [][]any{{int64(0)}}}, nil
	}

	// The open-retirement source-filter probe (issue #10822) resolves to
	// zero open retirements here, independent of FIFO order, for the same
	// reason as the fallback probe above.
	if query == backfill.OpenRepositoryRetirementsCountQuery {
		return &queueFakeRows{rows: [][]any{{int64(0)}}}, nil
	}

	// #11213 and #11215: a write whose rows-affected count falls short of the
	// attempt (fakeResult reports none, and ON CONFLICT DO NOTHING coalescing is
	// scripted the same way) runs one primary-key probe for a held row that
	// belongs to a different owner. The probe answers independent of FIFO order,
	// like the arms above, so it never consumes a response staged for a later
	// query: heldWorkItemRows when a test stages a collision, otherwise zero rows
	// (fixtures model no foreign owner).
	if query == heldWorkItemsQuery {
		return &queueFakeRows{rows: f.heldWorkItemRows}, nil
	}
	if strings.Contains(query, "JOIN fact_records AS f ON f.fact_id = t.fact_id") {
		return &queueFakeRows{}, nil
	}

	// #10876: the phase publish wakes parked phase_committed waits, on the
	// outer queryer when the caller passes no transaction. No waits are
	// parked in these fixtures, so the wake is a no-op (0, 0), independent
	// of FIFO order like the arms above: the wake must not consume a
	// scripted response staged for a later query. Matched by the
	// waiting-table name plus the reopen CTE so a genuinely unknown
	// statement still falls through to the error below.
	if strings.Contains(query, "reducer_waiting_items") && strings.Contains(query, "reopened") {
		return &queueFakeRows{rows: [][]any{{int64(0), int64(0)}}}, nil
	}

	// #11015: the projector Claim sweep wake lists parked generation_active
	// waits on terminal generations. No waits are parked in these fixtures,
	// so the probe answers zero keys, independent of FIFO order like the
	// arms above: it must not consume a scripted response staged for the
	// claim itself.
	if query == terminalGenerationActiveWaitKeysQuery {
		return &queueFakeRows{}, nil
	}

	// The fan-in's under-lock generation re-read (backfill.LoadActiveGenerationForScope)
	// is answered from the SAME rows the fixture already staged for the
	// corpus-wide backfill.ActiveRepositoryGenerationsQuery below, rather than from the
	// FIFO queue. That is the honest answer for a fake: the fan-in's question is
	// "is this scope still on the generation the batch committed against", and
	// the fixture's staged active-generation rows are that corpus's answer. It
	// also keeps every existing deferred-backfill fixture working without
	// staging an extra per-partition response, which fixtures could not do
	// deterministically anyway now that publication fans out concurrently.
	if query == staleFingerprintEntityIDsSQL || query == staleFingerprintBandEntityIDsSQL {
		return &queueFakeRows{rows: f.staleFingerprintRows[query]}, nil
	}
	if query == listContentFilePathsSQL {
		return &queueFakeRows{rows: f.contentFilePathRows}, nil
	}

	if strings.HasPrefix(query, backfill.ActiveScopeGenerationStateQuery) {
		rows := f.stagedActiveGenerationRow(args)
		if len(rows) == 0 {
			return &queueFakeRows{}, nil
		}
		return &queueFakeRows{rows: [][]any{{rows[0][0], "active"}}}, nil
	}
	if strings.HasPrefix(query, backfill.ActiveScopeGenerationQuery) {
		return &queueFakeRows{rows: f.stagedActiveGenerationRow(args)}, nil
	}

	if len(f.queryResponses) == 0 {
		if strings.Contains(query, "SELECT (SELECT count(*) FROM done) AS matched") {
			// #10879 phase 1: terminal statements (ack, fail/dead-letter,
			// retry, batch terminals) report the main-table match count
			// through QueryContext instead of RowsAffected. Before the
			// lane every statement ran under ExecContext, where this
			// fake defaulted success, so an unstaged terminal statement
			// answers matched=1. Tests asserting rejection or a zero
			// match stage an explicit count response, which the FIFO
			// branch above serves first.
			return &queueFakeRows{rows: [][]any{{int64(1)}}}, nil
		}
		if query == waitingSatisfiedQuery {
			// #10876: the set-aside re-check on a fake with no staged
			// provider state answers unsatisfied: the wait parks and the
			// provider wake (or a staged live test) reopens it later.
			return &queueFakeRows{rows: [][]any{{false}}}, nil
		}
		if isWorkflowCoordinatorStatusQuery(query) {
			return &queueFakeRows{}, nil
		}
		if query == semanticstore.SemanticExtractionObservabilityQuery ||
			query == semanticQueueDepthQuery ||
			query == semanticQueueOldestAgeQuery {
			return &queueFakeRows{}, nil
		}
		if strings.Contains(query, "INSERT INTO fact_records") && strings.Contains(query, "RETURNING fact_id") {
			// Default: every fact_id in the batch is accepted (no fencing
			// conflict). Tests simulating a fenced-out fact_id stage an explicit
			// queryResponses entry instead.
			return &queueFakeRows{rows: fakeAcceptedFactIDRows(args)}, nil
		}
		if query == updateSingleMetadataOnlyContentFileQuery {
			// Default: no stored row matches the incoming record, so the
			// metadata-only UPDATE touches nothing and the row falls through
			// to the guarded upsert. Tests simulating a lineage-only rewrite
			// stage an explicit queryResponses entry with the updated key.
			return &queueFakeRows{}, nil
		}
		return nil, fmt.Errorf("unexpected query: %s", query)
	}

	rows := f.queryResponses[0]
	f.queryResponses = f.queryResponses[1:]
	if rows.err != nil {
		return nil, rows.err
	}
	if query == backfill.ActiveRepositoryGenerationsQuery {
		// Remember the corpus's active generations so the fan-in's per-scope
		// re-read above can answer consistently with what the batches saw.
		f.stagedActiveGenerations = append(f.stagedActiveGenerations, rows.rows...)
	}

	return &rows, nil
}

// stagedActiveGenerationRow projects the (repo_id, scope_id, generation_id)
// rows a fixture staged for backfill.ActiveRepositoryGenerationsQuery down to the single
// generation column backfill.LoadActiveGenerationForScope scans, for the scope bound as
// $1. An unknown scope yields no rows, matching Postgres for a scope with no
// generation. The caller holds f.mu.
func (f *fakeExecQueryer) stagedActiveGenerationRow(args []any) [][]any {
	if len(args) == 0 {
		return nil
	}
	scopeID, ok := args[0].(string)
	if !ok {
		return nil
	}
	for _, row := range f.stagedActiveGenerations {
		if len(row) < 3 {
			continue
		}
		if rowScope, ok := row[1].(string); ok && rowScope == scopeID {
			return [][]any{{row[2]}}
		}
	}
	return nil
}

// scopeIDFromDeferredFactArgs extracts the $3 scope_id argument from a
// backfill.ListDeferredScopedRelationshipFactRecordsQuery call so the fake can route the
// per-scope deferred fact load to a scope-keyed response (issue #3710). The query
// parameter order is $1 LIKE terms, $2 repo_id values, $3 scope_id, $4
// generation_id.
func scopeIDFromDeferredFactArgs(args []any) (string, bool) {
	if len(args) < 3 {
		return "", false
	}
	scopeID, ok := args[2].(string)
	return scopeID, ok
}

func isWorkflowCoordinatorStatusQuery(query string) bool {
	return strings.Contains(query, "FROM collector_instances") ||
		strings.Contains(query, "FROM workflow_runs") ||
		strings.Contains(query, "FROM workflow_work_items") ||
		strings.Contains(query, "JOIN workflow_work_items") ||
		strings.Contains(query, "FROM workflow_run_completeness") ||
		strings.Contains(query, "FROM workflow_claims") ||
		strings.Contains(query, "FROM aws_scan_status") ||
		strings.Contains(query, "FROM collector_generation_dead_letters") ||
		isTerraformStateAdminQuery(query)
}

// isTerraformStateAdminQuery flags the optional tfstate admin status queries
// so existing fake queryers in this package can return empty rows for runtimes
// whose fixtures do not exercise tfstate evidence.
func isTerraformStateAdminQuery(query string) bool {
	return strings.Contains(query, "FROM ranked_generations") ||
		strings.Contains(query, "FROM warning_rows")
}

type queueFakeRows struct {
	rows   [][]any
	err    error
	rowErr error
	index  int
}

func (r *queueFakeRows) Next() bool {
	return r.index < len(r.rows)
}

func (r *queueFakeRows) Scan(dest ...any) error {
	if r.index >= len(r.rows) {
		return errors.New("scan called without row")
	}
	row := fixtures.PadQueueFakeRow(r.rows[r.index], len(dest))
	if len(dest) != len(row) {
		return fmt.Errorf("scan destination count = %d, want %d", len(dest), len(row))
	}

	for i := range dest {
		switch target := dest[i].(type) {
		case *string:
			value, ok := row[i].(string)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want string", i, row[i])
			}
			*target = value
		case *bool:
			value, ok := row[i].(bool)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want bool", i, row[i])
			}
			*target = value
		case *[]byte:
			value, ok := row[i].([]byte)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want []byte", i, row[i])
			}
			*target = value
		case *time.Time:
			value, ok := row[i].(time.Time)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want time.Time", i, row[i])
			}
			*target = value
		case *int:
			value, ok := row[i].(int)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want int", i, row[i])
			}
			*target = value
		case *int64:
			value, ok := row[i].(int64)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want int64", i, row[i])
			}
			*target = value
		case *float64:
			value, ok := row[i].(float64)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want float64", i, row[i])
			}
			*target = value
		case *[]float64:
			value, ok := row[i].([]float64)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want []float64", i, row[i])
			}
			*target = append((*target)[:0], value...)
		case *array.Float64Array:
			value, ok := row[i].([]float64)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want []float64", i, row[i])
			}
			*target = append((*target)[:0], value...)
		case *sql.NullString:
			value, ok := row[i].(sql.NullString)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want sql.NullString", i, row[i])
			}
			*target = value
		case *sql.NullBool:
			value, ok := row[i].(sql.NullBool)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want sql.NullBool", i, row[i])
			}
			*target = value
		case *sql.NullInt64:
			value, ok := row[i].(sql.NullInt64)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want sql.NullInt64", i, row[i])
			}
			*target = value
		case *sql.NullTime:
			value, ok := row[i].(sql.NullTime)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want sql.NullTime", i, row[i])
			}
			*target = value
		default:
			return fmt.Errorf("unsupported scan target %T", dest[i])
		}
	}

	r.index++
	return nil
}

// Err returns the staged iteration error, mirroring a driver error that
// surfaces only after some rows streamed (err, by contrast, fails the
// QueryContext call itself in the fake queryers).
func (r *queueFakeRows) Err() error { return r.rowErr }

func (r *queueFakeRows) Close() error { return nil }

type fakeResult struct{}

func (fakeResult) LastInsertId() (int64, error) { return 0, nil }

func (fakeResult) RowsAffected() (int64, error) { return 1, nil }
