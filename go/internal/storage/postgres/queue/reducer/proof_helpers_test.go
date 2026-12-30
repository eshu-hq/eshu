// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	projectorruntime "github.com/eshu-hq/eshu/go/internal/projector/runtime"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fixtures"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	servicecatalog "github.com/eshu-hq/eshu/go/internal/reducer/catalog/service"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	factload "github.com/eshu-hq/eshu/go/internal/reducer/facts/load"
	gpphase "github.com/eshu-hq/eshu/go/internal/reducer/intents/readiness"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/jackc/pgx/v5"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func ackCrossScopeCompletionScaleDomain(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	queue ReducerQueue,
	domain reducercontract.Domain,
	itemCount int,
	batchCount int,
	claimedAt time.Time,
) []time.Duration {
	t.Helper()
	intents := make([]reducercontract.Intent, itemCount)
	for index := range itemCount {
		intents[index] = reducercontract.Intent{
			IntentID:  fmt.Sprintf("reducer_5740_scale_%s_%d", domain, index+1),
			Domain:    domain,
			ClaimedAt: &claimedAt,
		}
		if domain == reducer.DomainContainerImageIdentity {
			intents[index].ClaimEpoch = 2
		}
	}
	durations := make([]time.Duration, 0, batchCount)
	for batch := range batchCount {
		start := batch * itemCount / batchCount
		end := (batch + 1) * itemCount / batchCount
		before := time.Now()
		if err := queue.AckBatch(ctx, intents[start:end], nil); err != nil {
			t.Fatalf("ack scale %s batch %d: %v", domain, batch, err)
		}
		durations = append(durations, time.Since(before))
	}
	var succeeded int
	if err := db.QueryRowContext(ctx, `
SELECT count(*)
FROM fact_work_items AS work
JOIN ingestion_scopes AS scope
  ON scope.scope_id = work.scope_id
 AND scope.active_generation_id = work.generation_id
WHERE work.domain = $1 AND work.status = 'succeeded'
`, domain).Scan(&succeeded); err != nil {
		t.Fatalf("count scale %s ACKs: %v", domain, err)
	}
	if succeeded != itemCount {
		t.Fatalf("scale %s succeeded=%d, want %d", domain, succeeded, itemCount)
	}
	return durations
}

// assertCounterPresentWithLabels fails the test unless the named Int64
// counter has at least one data point in `rm` AND that data point carries
// every expected label key=value pair. Distinguishes "series exists with
// value 0" from "series was never emitted" — counterTotal cannot, since it
// returns 0 in both cases.
func assertCounterPresentWithLabels(t *testing.T, rm metricdata.ResourceMetrics, name string, want map[string]string) {
	t.Helper()
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != name {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				continue
			}
			for _, dp := range sum.DataPoints {
				match := true
				for wantKey, wantVal := range want {
					gotVal, ok := dp.Attributes.Value(attribute.Key(wantKey))
					if !ok || gotVal.AsString() != wantVal {
						match = false
						break
					}
				}
				if match {
					return
				}
			}
		}
	}
	t.Fatalf("counter %q absent or missing labels %v in collected metrics", name, want)
}

func assertCrossScopeCompletionScaleTerminal(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	scopeCount int,
	generationsEach int,
) {
	t.Helper()
	var rows, succeeded, dirty, events int
	// #7494: scope the terminal count to the scale fixture's own scopes.
	// The production bootstrap seeds its own fact_work_items rows
	// (migration 115's global value-flow refresh), which an unscoped
	// count would sweep in.
	if err := db.QueryRowContext(ctx, `
SELECT count(*), count(*) FILTER (WHERE status = 'succeeded'),
       count(*) FILTER (WHERE cross_scope_replay_required)
FROM fact_work_items
WHERE scope_id LIKE 'repository:5740-scale-%'
`).Scan(&rows, &succeeded, &dirty); err != nil {
		t.Fatalf("read scale terminal work items: %v", err)
	}
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM cross_scope_completion_events`).Scan(&events); err != nil {
		t.Fatalf("read scale terminal events: %v", err)
	}
	wantRows := 3 * scopeCount * generationsEach
	if rows != wantRows || succeeded != rows || dirty != 0 || events != 0 {
		t.Fatalf("scale terminal rows=%d succeeded=%d dirty=%d events=%d", rows, succeeded, dirty, events)
	}
}

func assertCrossScopeConsumerState(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	workItemID string,
	wantStatus string,
	wantReplay bool,
) {
	t.Helper()
	var status string
	var replay bool
	if err := db.QueryRowContext(ctx, `
SELECT status, cross_scope_replay_required
FROM fact_work_items
WHERE work_item_id = $1
`, workItemID).Scan(&status, &replay); err != nil {
		t.Fatalf("read completion consumer %s: %v", workItemID, err)
	}
	if status != wantStatus || replay != wantReplay {
		t.Fatalf("completion consumer %s = status:%s replay:%t, want %s/%t", workItemID, status, replay, wantStatus, wantReplay)
	}
}

func claimCrossScopeCompletionScaleDomain(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	domain reducercontract.Domain,
	leaseOwner string,
	claimedAt time.Time,
) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
UPDATE fact_work_items
SET status = 'running', lease_owner = $2,
    claim_until = clock_timestamp() + INTERVAL '1 minute',
    last_attempt_at = $3,
    updated_at = clock_timestamp()
WHERE domain = $1 AND status = 'pending'
`, domain, leaseOwner, claimedAt); err != nil {
		t.Fatalf("claim scale %s: %v", domain, err)
	}
}

// counterTotal sums every Int64 counter data point for the named metric in
// the collected ResourceMetrics. Used to assert per-test increments without
// resetting the reader between increments.
func counterTotal(rm metricdata.ResourceMetrics, name string) int64 {
	var total int64
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != name {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				continue
			}
			for _, dp := range sum.DataPoints {
				total += dp.Value
			}
		}
	}
	return total
}

// deadLetterPoints returns the counter's data points keyed "queue/failure_class".
func deadLetterPoints(t *testing.T, reader *sdkmetric.ManualReader) map[string]int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	points := map[string]int64{}
	for _, scopeMetrics := range rm.ScopeMetrics {
		for _, m := range scopeMetrics.Metrics {
			if m.Name != deadLetterMetric {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("%s data = %T, want Sum[int64]", deadLetterMetric, m.Data)
			}
			for _, p := range sum.DataPoints {
				queue, _ := p.Attributes.Value(attribute.Key("queue"))
				class, _ := p.Attributes.Value(attribute.Key(telemetry.MetricDimensionFailureClass))
				points[queue.AsString()+"/"+class.AsString()] += p.Value
			}
		}
	}
	return points
}

type fakeBeginnerExecQueryer struct {
	fakeExecQueryer
	beginErr   error
	commitErr  error
	committed  bool
	rolledBack bool
}

func (f *fakeBeginnerExecQueryer) Begin(context.Context) (db.Transaction, error) {
	if f.beginErr != nil {
		return nil, f.beginErr
	}
	return &fakeTransaction{owner: f}, nil
}

type fakeExecQueryer struct {
	// mu guards every slice in this struct so the fake is safe to use from
	// concurrent ExecContext callers. The ContentWriter's parallel-batch
	// path (content_writer_batch.go) issues concurrent ExecContext calls per
	// upsert batch; the prior unguarded slice appends were racy under -race
	// and produced flaky ordering in tests that index db.execs.
	mu              sync.Mutex
	execs           []fakeExecCall
	execErrors      []error
	execResults     []sql.Result
	queries         []fakeQueryCall
	callOrder       []string
	recordCallOrder bool
	queryResponses  []queueFakeRows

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

	// contentFilePathRows answers the #7447 full-snapshot reap's stored-path
	// read (listContentFilePathsSQL) with one {relative_path} row per stored
	// path, independent of FIFO order. Nil yields zero rows: shared fixtures
	// model a repository with nothing stored.

	// heldWorkItemRows answers the #11215 held-work-item probe
	// (HeldWorkItemsQuery) with one row per colliding id, independent of FIFO
	// order. Nil yields zero rows: a shortfall is then a benign duplicate.
	heldWorkItemRows [][]any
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
	if query == HeldWorkItemsQuery {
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
	if query == TerminalGenerationActiveWaitKeysQuery {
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
		if query == WaitingSatisfiedQuery {
			// #10876: the set-aside re-check on a fake with no staged
			// provider state answers unsatisfied: the wait parks and the
			// provider wake (or a staged live test) reopens it later.
			return &queueFakeRows{rows: [][]any{{false}}}, nil
		}
		if isWorkflowCoordinatorStatusQuery(query) {
			return &queueFakeRows{}, nil
		}
		if strings.Contains(query, "INSERT INTO fact_records") && strings.Contains(query, "RETURNING fact_id") {
			// Default: every fact_id in the batch is accepted (no fencing
			// conflict). Tests simulating a fenced-out fact_id stage an explicit
			// queryResponses entry instead.
			return &queueFakeRows{rows: fakeAcceptedFactIDRows(args)}, nil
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

type fakeResult struct{}

func (fakeResult) LastInsertId() (int64, error) { return 0, nil }

func (fakeResult) RowsAffected() (int64, error) { return 1, nil }

type fakeRows struct {
	rows  [][]any
	index int
}

func (r *fakeRows) Next() bool {
	return r.index < len(r.rows)
}

func (r *fakeRows) Scan(dest ...any) error {
	if r.index >= len(r.rows) {
		return errors.New("scan called without row")
	}
	row := r.rows[r.index]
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
		case *int:
			value, ok := row[i].(int64)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want int64 for int target", i, row[i])
			}
			*target = int(value)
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
		case *sql.NullString:
			switch value := row[i].(type) {
			case nil:
				*target = sql.NullString{}
			case string:
				*target = sql.NullString{String: value, Valid: true}
			default:
				return fmt.Errorf("row[%d] type = %T, want string or nil", i, row[i])
			}
		case *sql.NullFloat64:
			switch value := row[i].(type) {
			case nil:
				*target = sql.NullFloat64{}
			case float64:
				*target = sql.NullFloat64{Float64: value, Valid: true}
			default:
				return fmt.Errorf("row[%d] type = %T, want float64 or nil", i, row[i])
			}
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
		case *sql.NullTime:
			switch value := row[i].(type) {
			case nil:
				*target = sql.NullTime{}
			case time.Time:
				*target = sql.NullTime{Time: value, Valid: true}
			default:
				return fmt.Errorf("row[%d] type = %T, want time.Time or nil", i, row[i])
			}
		case *array.StringArray:
			switch value := row[i].(type) {
			case nil:
				*target = array.StringArray{}
			case []string:
				*target = array.StringArray(value)
			case array.StringArray:
				*target = value
			default:
				return fmt.Errorf("row[%d] type = %T, want string array", i, row[i])
			}
		default:
			return fmt.Errorf("unsupported scan target %T", dest[i])
		}
	}
	r.index++
	return nil
}

func (r *fakeRows) Err() error { return nil }

func (r *fakeRows) Close() error { return nil }

func insertCrossScopeCompletionBaseConsumer(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	workItemID string,
	scopeID string,
	generationID string,
	domain reducercontract.Domain,
	now time.Time,
) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, status,
    conflict_domain, conflict_key, payload, created_at, updated_at
) VALUES ($1, $2, $3, 'reducer', $4, 'succeeded',
          'intent', $1, '{}'::jsonb, $5, $5)
`, workItemID, scopeID, generationID, domain, now); err != nil {
		t.Fatalf("insert %s base consumer: %v", domain, err)
	}
}

func insertCrossScopeCompletionEvent(
	t *testing.T,
	ctx context.Context,
	db interface {
		QueryRowContext(context.Context, string, ...any) *sql.Row
	},
	domain reducercontract.Domain,
	status string,
	leaseOwner string,
	claimUntil time.Time,
	claimEpoch int64,
	createdAt time.Time,
) int64 {
	t.Helper()
	var eventID int64
	var owner any
	var until any
	if leaseOwner != "" {
		owner = leaseOwner
	}
	if !claimUntil.IsZero() {
		until = claimUntil
	}
	if err := db.QueryRowContext(ctx, `
INSERT INTO cross_scope_completion_events (
    producer_domain, producer_item_count,
    status, lease_owner, claim_until, claim_epoch, created_at, updated_at
) VALUES ($1, 1, $2, $3, $4, $5, $6, $6)
RETURNING event_id
`, domain, status, owner, until, claimEpoch, createdAt).Scan(&eventID); err != nil {
		t.Fatalf("insert %s completion event: %v", domain, err)
	}
	return eventID
}

// legacyReducerWorkItemID reproduces the pre-#11215 derivation for tests that
// seed a row under the id an older binary wrote. Production code must never
// call it: it rewrites ':' and '/' to '_' and joins with '_' without
// escaping, so distinct tuples collide on one work_item_id.
func legacyReducerWorkItemID(intent projectorruntime.ReducerIntent) string {
	parts := []string{intent.ScopeID, intent.GenerationID, string(intent.Domain), intent.EntityKey}
	sanitized := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		part = strings.ReplaceAll(part, ":", "_")
		part = strings.ReplaceAll(part, "/", "_")
		sanitized = append(sanitized, part)
	}
	return "reducer_" + strings.Join(sanitized, "_")
}

func newDeadLetterInstruments(t *testing.T) (*telemetry.Instruments, *sdkmetric.ManualReader) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	return inst, reader
}

// newEnqueueInstruments builds a real telemetry.Instruments backed by an
// sdkmetric ManualReader so tests can assert counter advances without
// touching the global meter provider. Mirrors the same idiom in
// go/internal/reducer/terraform/drift/terraform_config_state_test.go; the helpers
// are duplicated locally because test helpers cannot cross package
// boundaries.
func newEnqueueInstruments(t *testing.T) (*telemetry.Instruments, sdkmetric.Reader) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst, err := telemetry.NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	return inst, reader
}

func openContainerImageIdentityAckCapabilityProofDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_TEST_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_TEST_DSN to run the ACK attempt fence proof")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	schema := fmt.Sprintf("eshu_5854_ack_attempt_fence_%d", time.Now().UnixNano())
	adminDB := openActiveOCIWarningIndexProofDB(t, dsn)
	// Pin pg_trgm to public before creating the schema (#9572): the
	// bootstrap's unqualified CREATE EXTENSION would otherwise install the
	// opclass into this private schema, hiding it from sibling schemas on
	// the same shared proof database. The advisory-locked shared install
	// serializes concurrent bootstraps on one database.
	postgresproof.InstallTrigramExtension(ctx, t, adminDB)
	if _, err := adminDB.ExecContext(ctx, "CREATE SCHEMA "+quoteSQLIdentifier(schema)); err != nil {
		t.Fatalf("create ACK attempt fence schema: %v", err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanupCancel()
		if _, err := adminDB.ExecContext(
			cleanupCtx,
			"DROP SCHEMA IF EXISTS "+quoteSQLIdentifier(schema)+" CASCADE",
		); err != nil {
			t.Errorf("drop ACK attempt fence schema: %v", err)
		}
	})
	db := openActiveOCIWarningIndexProofDB(
		t,
		activeOCIWarningIndexSchemaDSN(t, dsn, schema),
	)
	if err := applyQueueTestBootstrap(ctx, pgshared.SQLDB{DB: db}); err != nil {
		t.Fatalf("apply ACK attempt fence schema: %v", err)
	}
	return db
}

// openContainerImageIdentityAckDMLProofDB returns an isolated-schema handle
// backed by a process-scoped resettable schema bootstrapped with full
// ApplyBootstrap (#13110). Use this for DML-only ACK/completion proofs so the
// scheduled-ack leg pays one bootstrap instead of one per test/subtest. Tests
// that mutate DDL (triggers, constraints, columns, indexes, functions) must
// stay on openContainerImageIdentityAckCapabilityProofDB.
func openContainerImageIdentityAckDMLProofDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_TEST_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_TEST_DSN to run the ACK attempt fence proof")
	}
	return sharedAckProofSchemaCache.acquire(
		t,
		dsn,
		ackProofSchemaVariantFull,
		func(ctx context.Context, db *sql.DB) error {
			return applyQueueTestBootstrap(ctx, pgshared.SQLDB{DB: db})
		},
	)
}

// openDisposablePublicBootstrapDB creates a fresh disposable database,
// applies apply on its public schema, and returns the open handle. The
// database is dropped when the test ends.
//
// Proofs whose definition sets must install the lane's database-global
// authority migrations (241a/241b carry a public-schema-only SQL guard)
// cannot bootstrap an isolated schema: the guard fails closed there, while
// the isolated-schema skip in ApplyBootstrapWithOptions drops the claim
// columns later migrations and lane queries require. For those proofs the
// isolation unit is a database, not a schema.
//
// An empty dsn skips with skipMessage. An opt-in other than "1" skips as
// well: creating databases stays behind the explicit disposable opt-in, and
// a proof that cannot isolate itself must not run half-isolated.
func openDisposablePublicBootstrapDB(
	t *testing.T,
	dsn, optIn, skipMessage string,
	apply func(context.Context, *sql.DB) error,
) *sql.DB {
	t.Helper()
	if dsn == "" {
		t.Skip(skipMessage)
	}
	if optIn != "1" {
		t.Skip("set ESHU_POSTGRES_DISPOSABLE=1 to run this proof on a disposable PostgreSQL database (absent opt-in skips, never fails)")
	}
	_, database := postgresproof.OpenDisposableBootstrapDatabase(t, dsn, optIn, 5*time.Minute, apply)
	return database
}

// openIsolatedLiveDB is openIsolatedBootstrapSchema for the DSN in
// ESHU_POSTGRES_DSN with the opt-in in ESHU_POSTGRES_DISPOSABLE, skipping
// with skipMessage when the DSN is unset and skipping (never failing) when
// the opt-in is absent, plus the 90-second proof deadline the live helpers
// share. ESHU_POSTGRES_DSN names the proof's working database (usually
// "eshu"), so the administrative session is derived from it, not passed
// through: OpenDisposableDatabase refuses any administrative database but
// "postgres".
func openIsolatedLiveDB(t *testing.T, prefix, skipMessage string) (*sql.DB, context.Context) {
	t.Helper()
	dsn := os.Getenv("ESHU_POSTGRES_DSN")
	if dsn == "" {
		t.Skip(skipMessage)
	}
	optIn := os.Getenv("ESHU_POSTGRES_DISPOSABLE")
	if optIn != "1" {
		t.Skip("set ESHU_POSTGRES_DISPOSABLE=1 to run this proof on a disposable PostgreSQL database (absent opt-in skips, never fails)")
	}
	database := openIsolatedBootstrapSchema(t, disposableAdminDSN(t, dsn), optIn, prefix)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	t.Cleanup(cancel)
	return database, ctx
}

// openLivenessProofDB opens a Postgres connection for a generation liveness
// integration proof run and returns the open *sql.DB. The connection is closed
// via t.Cleanup when the test finishes. It is single-threaded (MaxOpenConns=1)
// to avoid cross-connection search_path confusion during proof runs.
func openLivenessProofDB(t *testing.T, dsn string) *sql.DB {
	t.Helper()
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func openNarrowFenceDB(t *testing.T, ctx context.Context) (*sql.DB, string) {
	t.Helper()
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the #10877 narrowed fence proofs")
	}
	return openReducerFairnessDBWithSchema(t, ctx, dsn)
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

func readClaimTokenWorkState(t *testing.T, ctx context.Context, database *sql.DB, workItemID string) claimTokenWorkState {
	t.Helper()
	var state claimTokenWorkState
	err := database.QueryRowContext(ctx, `
SELECT status, COALESCE(lease_owner, ''), claim_until, last_attempt_at,
       attempt_count, visible_at, failure_class, failure_message, updated_at
FROM fact_work_items
WHERE work_item_id = $1`, workItemID).Scan(
		&state.status,
		&state.leaseOwner,
		&state.claimUntil,
		&state.lastAttemptAt,
		&state.attemptCount,
		&state.visibleAt,
		&state.failureClass,
		&state.failureText,
		&state.updatedAt,
	)
	if err != nil {
		t.Fatalf("read work item %q: %v", workItemID, err)
	}
	return state
}

// refinalizeRebuildResetLiveDB opens the DSN-gated database on a schema of its
// own with the bootstrap applied, skipping when no DSN is configured. Schema
// setup and the proof get separate deadlines so one-time DDL cannot spend the
// proof's budget.
//
// The proofs claim, ack, replay and reopen work, and each of those acts on every
// matching row in the schema. On the shared schema they picked up rows earlier
// tests and earlier runs left behind, so whether a proof passed depended on how
// much history the database held (#7489).
func refinalizeRebuildResetLiveDB(t *testing.T) (*sql.DB, context.Context) {
	t.Helper()
	return openIsolatedLiveDB(t, "refinalize_reset",
		"set ESHU_POSTGRES_DSN to run the #4594 refinalize rebuild-reset proofs")
}

// refinalizeResetScope seeds one scope plus two generations: the active one a
// refinalize covers, and a retired one that must survive untouched. Returning
// both lets a test assert the affected-set predicate by generation, not only by
// scope, which is the difference between "rebuilds the current graph" and
// "re-drives retired history nobody asked for".
func refinalizeResetScope(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	suffix string,
) (scopeID, activeGeneration, retiredGeneration string) {
	t.Helper()

	scopeID = "refinalize-reset-scope-" + suffix
	activeGeneration = "refinalize-reset-active-" + suffix
	retiredGeneration = "refinalize-reset-retired-" + suffix
	now := time.Now().UTC()

	// The scope row lands first: scope_generations carries an FK to it.
	seedRefinalizeResetScopeRow(t, ctx, db, scopeID, activeGeneration, now)

	// Only one generation per scope may be 'active' (scope_generations_active_scope_idx),
	// which is also what makes the retired one a genuine out-of-set control: the
	// refinalize predicate selects ingestion_scopes.active_generation_id, so a
	// superseded generation is exactly the row a rebuild must not re-drive.
	for generationID, status := range map[string]string{
		activeGeneration:  "active",
		retiredGeneration: "superseded",
	} {
		if _, err := db.ExecContext(
			ctx, `
			INSERT INTO scope_generations
			  (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at)
			VALUES ($1, $2, 'manual', $4, $4, $3, $4)
			ON CONFLICT (generation_id) DO NOTHING`,
			generationID, scopeID, status, now,
		); err != nil {
			t.Fatalf("seed scope_generations %s: %v", generationID, err)
		}
	}

	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		for _, statement := range []string{
			`DELETE FROM graph_projection_phase_state WHERE scope_id = $1`,
			`DELETE FROM shared_projection_intents WHERE scope_id = $1`,
			`DELETE FROM shared_projection_acceptance WHERE scope_id = $1`,
			`DELETE FROM fact_work_items WHERE scope_id = $1`,
			`DELETE FROM scope_generations WHERE scope_id = $1`,
			`DELETE FROM ingestion_scopes WHERE scope_id = $1`,
		} {
			_, _ = db.ExecContext(cleanupCtx, statement, scopeID)
		}
	})

	return scopeID, activeGeneration, retiredGeneration
}

type repoDriftRowsAffectedErrResult struct {
	err error
}

func (r repoDriftRowsAffectedErrResult) LastInsertId() (int64, error) { return 0, nil }
func (r repoDriftRowsAffectedErrResult) RowsAffected() (int64, error) { return 0, r.err }

func requirePoints(t *testing.T, got, want map[string]int64) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s points = %v, want %v", deadLetterMetric, got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("%s points = %v, want %v", deadLetterMetric, got, want)
		}
	}
}

func seedContainerImageIdentityAckGeneration(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	scopeID string,
	generationID string,
) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, is_delta,
    observed_at, ingested_at, status
) VALUES (
    $2, $1, 'synthetic', FALSE,
    clock_timestamp(), clock_timestamp(), 'active'
)
`, scopeID, generationID); err != nil {
		t.Fatalf("seed ACK attempt fence generation %s: %v", generationID, err)
	}
}

func seedContainerImageIdentityAckScope(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	scopeID string,
) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, collector_kind,
    partition_key, observed_at, ingested_at, status
) VALUES (
    $1, 'repository', 'git', $1, 'reducer', $1,
    clock_timestamp(), clock_timestamp(), 'active'
)
`, scopeID); err != nil {
		t.Fatalf("seed ACK attempt fence scope: %v", err)
	}
}

func seedCrossScopeCompletionScale(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	scopeCount int,
	generationsEach int,
	leaseOwner string,
) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, collector_kind,
    partition_key, observed_at, ingested_at, status, active_generation_id
)
SELECT format('repository:5740-scale-%s', scope_number),
       'repository', 'git', format('repository:5740-scale-%s', scope_number),
       'reducer', format('repository:5740-scale-%s', scope_number),
       clock_timestamp(), clock_timestamp(), 'active',
       format('generation:5740-scale-%s-%s', scope_number, $2::integer)
FROM generate_series(1, $1) AS scope_number
`, scopeCount, generationsEach); err != nil {
		t.Fatalf("seed scale scopes: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, is_delta,
    observed_at, ingested_at, status, activated_at, superseded_at
)
SELECT format('generation:5740-scale-%s-%s', scope_number, generation_number),
       format('repository:5740-scale-%s', scope_number),
       'synthetic', FALSE, clock_timestamp(), clock_timestamp(),
       CASE WHEN generation_number = $2::integer THEN 'active' ELSE 'superseded' END,
       clock_timestamp(),
       CASE WHEN generation_number = $2::integer THEN NULL ELSE clock_timestamp() END
FROM generate_series(1, $1) AS scope_number
CROSS JOIN generate_series(1, $2) AS generation_number
`, scopeCount, generationsEach); err != nil {
		t.Fatalf("seed scale generations: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain,
    conflict_domain, conflict_key, status, attempt_count,
    lease_owner, claim_until, payload, created_at, updated_at,
    container_image_identity_claim_epoch
)
SELECT CASE
           WHEN generation_number = $2::integer
               THEN format('reducer_5740_scale_%s_%s', domain_name, scope_number)
           ELSE format(
               'reducer_5740_scale_%s_%s_generation_%s',
               domain_name, scope_number, generation_number
           )
       END,
       format('repository:5740-scale-%s', scope_number),
       format('generation:5740-scale-%s-%s', scope_number, generation_number),
       'reducer', domain_name, 'intent',
       format('reducer_5740_scale_%s_%s_%s', domain_name, scope_number, generation_number),
       CASE
           WHEN generation_number = $2::integer
                AND domain_name = 'container_image_identity' THEN 'claimed'
           ELSE 'succeeded'
       END,
       CASE
           WHEN generation_number = $2::integer
                AND domain_name = 'container_image_identity' THEN 1
           ELSE 0
       END,
       CASE
           WHEN generation_number = $2::integer
                AND domain_name = 'container_image_identity' THEN $3::text
           ELSE NULL
       END,
       CASE WHEN generation_number = $2::integer
                 AND domain_name = 'container_image_identity'
            THEN clock_timestamp() + INTERVAL '1 minute' ELSE NULL END,
       jsonb_build_object(
           'image_ref', 'registry.example.com/team/api:prod',
           'digest', 'sha256:' || repeat(md5(scope_number::text || domain_name), 2)
       ),
       clock_timestamp(), clock_timestamp(),
       CASE WHEN generation_number = $2::integer
                 AND domain_name = 'container_image_identity' THEN 1 ELSE 0 END
FROM generate_series(1, $1) AS scope_number
CROSS JOIN generate_series(1, $2) AS generation_number
CROSS JOIN unnest(ARRAY[
    'container_image_identity',
    'ci_cd_run_correlation',
    'supply_chain_impact'
]) AS domain_name
`, scopeCount, generationsEach, leaseOwner); err != nil {
		t.Fatalf("seed scale work items: %v", err)
	}
}

func seedImpactProducerScope(t *testing.T, ctx context.Context, db *sql.DB, scopeID string, generations ...string) {
	t.Helper()
	now := time.Now().UTC()
	if _, err := db.ExecContext(ctx, `INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key,
	        collector_kind, partition_key, observed_at, ingested_at, status, payload)
	      VALUES ($1, 'repository', 'git', $1, 'git', $1, $2, $2, 'active', '{}'::jsonb)`, scopeID, now); err != nil {
		t.Fatalf("seed scope %s: %v", scopeID, err)
	}
	for i, generation := range generations {
		status := "pending" // a scope has at most one active generation
		if i == 0 {
			status = "active"
		}
		if _, err := db.ExecContext(ctx, `INSERT INTO scope_generations (generation_id, scope_id, trigger_kind,
		        observed_at, ingested_at, status) VALUES ($1, $2, 'snapshot', $3, $3, $4)`,
			generation, scopeID, now, status); err != nil {
			t.Fatalf("seed generation %s: %v", generation, err)
		}
	}
}

func seedNullActiveScope(t *testing.T, ctx context.Context, db *sql.DB, scopeID, activeGenID, genID, genStatus string, now time.Time) {
	t.Helper()
	var active any
	if activeGenID != "" {
		active = activeGenID
	}
	mustExecGateArgs(t, ctx, db, `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, parent_scope_id,
    collector_kind, partition_key, observed_at, ingested_at, status,
    active_generation_id, payload
) VALUES ($1, 'repository', 'osv', $1, NULL, 'osv', $1, $2, $2, 'active', $3, '{}'::jsonb)`,
		scopeID, now, active)
	var supersededAt any
	if genStatus == "superseded" {
		supersededAt = now.Add(time.Minute)
	}
	mustExecGateArgs(t, ctx, db, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, freshness_hint, observed_at,
    ingested_at, status, activated_at, superseded_at, payload
) VALUES ($1, $2, 'snapshot', 'null-active', $3, $3, $4, $3, $5, '{}'::jsonb)`,
		genID, scopeID, now, genStatus, supersededAt)
}

// serviceCatalogFenceFactLoader serves the catalog facts correlating
// svc-checkout to repo-checkout, plus the active repository fact.
type serviceCatalogFenceFactLoader struct{}

func (serviceCatalogFenceFactLoader) ListFacts(context.Context, string, string) ([]facts.Envelope, error) {
	entityRef := "component:default/checkout"
	return []facts.Envelope{
		{
			FactID: "entity", FactKind: facts.ServiceCatalogEntityFactKind,
			SchemaVersion: facts.ServiceCatalogSchemaVersionV1, SourceConfidence: facts.SourceConfidenceReported,
			Payload: map[string]any{
				"provider": "backstage", "entity_ref": entityRef, "entity_type": "service",
				"display_name": "Checkout", "lifecycle": "production", "tier": "tier_1",
				"service_id": serviceCatalogFenceServiceID,
			},
		},
		{
			FactID: "ownership", FactKind: facts.ServiceCatalogOwnershipFactKind,
			SchemaVersion: facts.ServiceCatalogSchemaVersionV1, SourceConfidence: facts.SourceConfidenceReported,
			Payload: map[string]any{"provider": "backstage", "entity_ref": entityRef, "owner_ref": "team-payments"},
		},
		{
			FactID: "repo-link", FactKind: facts.ServiceCatalogRepositoryLinkFactKind,
			SchemaVersion: facts.ServiceCatalogSchemaVersionV1, SourceConfidence: facts.SourceConfidenceReported,
			Payload: map[string]any{"provider": "backstage", "entity_ref": entityRef, "repository_id": "repo-checkout"},
		},
	}, nil
}

func (serviceCatalogFenceFactLoader) ListActiveRepositoryFacts(context.Context) ([]facts.Envelope, error) {
	return []facts.Envelope{{
		FactID: "repo-checkout", FactKind: factload.FactKindRepository,
		Payload: map[string]any{"repo_id": "repo-checkout", "name": "checkout", "remote_url": "https://github.com/acme/checkout.git"},
	}}, nil
}

// serviceCatalogFenceNoopCorrelationWriter stands in for the correlation fact
// writer, which is not under test; it counts calls so a deferral can be shown
// to write nothing.
type serviceCatalogFenceNoopCorrelationWriter struct{ calls int }

func (w *serviceCatalogFenceNoopCorrelationWriter) WriteServiceCatalogCorrelations(
	_ context.Context,
	write servicecatalog.ServiceCatalogCorrelationWrite,
) (servicecatalog.ServiceCatalogCorrelationWriteResult, error) {
	w.calls++
	return servicecatalog.ServiceCatalogCorrelationWriteResult{FactsWritten: len(write.Decisions)}, nil
}

type sharedIntentResult struct{}

func (sharedIntentResult) LastInsertId() (int64, error) { return 0, nil }
func (sharedIntentResult) RowsAffected() (int64, error) { return 1, nil }

// stripSQLComments blanks "--" line comments and "/* */" block comments,
// keeping newlines so line numbers hold. Quoted regions (see ddlQuotedEnd)
// are skipped whole, so a comment marker or an apostrophe inside one is
// body text. An unterminated quote runs to the end of sql.
func stripSQLComments(sql string) string {
	out := []byte(sql)
	for i := 0; i < len(out); i++ {
		if end, quoted := ddlQuotedEnd(sql, i); quoted {
			i = end - 1
			continue
		}
		switch {
		case out[i] == '-' && i+1 < len(out) && out[i+1] == '-':
			for ; i < len(out) && out[i] != '\n'; i++ {
				out[i] = ' '
			}
		case out[i] == '/' && i+1 < len(out) && out[i+1] == '*':
			end := strings.Index(string(out[i+2:]), "*/")
			stop := len(out)
			if end >= 0 {
				stop = i + 2 + end + 2
			}
			for ; i < stop; i++ {
				if out[i] != '\n' {
					out[i] = ' '
				}
			}
			i--
		}
	}
	return string(out)
}

// testSuffix builds a per-test-unique, traceable id suffix from the test name
// plus a nanosecond stamp, so each test's rows live in their own scope and no
// two invocations collide.
func testSuffix(t *testing.T) string {
	return fmt.Sprintf("%s-%d", strings.NewReplacer("/", "-", " ", "-").Replace(t.Name()), time.Now().UnixNano())
}

func activeOCIWarningIndexSchemaDSN(t *testing.T, dsn string, schema string) string {
	t.Helper()
	parsed, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("parse warning-index proof DSN: %v", err)
	}
	query := parsed.Query()
	query.Set("search_path", schema+",public")
	parsed.RawQuery = query.Encode()
	return parsed.String()
}

type claimTokenWorkState struct {
	status        string
	leaseOwner    string
	claimUntil    sql.NullTime
	lastAttemptAt time.Time
	attemptCount  int
	visibleAt     sql.NullTime
	failureClass  sql.NullString
	failureText   sql.NullString
	updatedAt     time.Time
}

// ddlQuotedEnd reports whether a quoted region opens at s[i]: a
// single-quoted literal, a double-quoted identifier, or a dollar-quoted body
// ($$...$$ or $tag$...$tag$). When one does, end is the index just past its
// closing delimiter, or len(s) when it is unterminated. A doubled single
// quote inside a literal closes one region and opens the next at once. It
// is the one quote scanner the comment stripper and the statement cut
// share.
func ddlQuotedEnd(s string, i int) (end int, quoted bool) {
	delim := ""
	switch s[i] {
	case '\'', '"':
		delim = s[i : i+1]
	case '$':
		tag, ok := dollarQuoteTag(s, i)
		if !ok {
			return 0, false
		}
		delim = tag
	default:
		return 0, false
	}
	stop := strings.Index(s[i+len(delim):], delim)
	if stop < 0 {
		return len(s), true
	}
	return i + len(delim) + stop + len(delim), true
}

const deadLetterMetric = "eshu_dp_queue_dead_letters_total"

// disposableAdminDSN derives the administrative session for a family DSN:
// database "postgres", every other setting byte-identical (see
// postgresproof.WithDatabase, which dispatches on the DSN's own form the
// way pgconn parses). It fails the test on an unparseable DSN instead of
// opening the wrong database.
func disposableAdminDSN(t *testing.T, dsn string) string {
	t.Helper()
	admin, err := postgresproof.WithDatabase(dsn, "postgres")
	if err != nil {
		t.Fatalf("derive postgres administrative DSN: %v", err)
	}
	return admin
}

// fakeAcceptedFactIDRows extracts the fact_id ($1 of every pgshared.ColumnsPerFactRow
// argument group) from a fact-batch RETURNING query's args, simulating "every
// row accepted" for fakes that do not track fencing_token state.
func fakeAcceptedFactIDRows(args []any) [][]any {
	rows := make([][]any, 0, len(args)/pgshared.ColumnsPerFactRow)
	for off := 0; off < len(args); off += pgshared.ColumnsPerFactRow {
		rows = append(rows, []any{args[off].(string)})
	}
	return rows
}

type fakeExecCall struct {
	query string
	args  []any
}

// fakeQueryCall records one QueryContext call a test fake received.
//
// A reader that pins a pgx exec mode passes it as the first query argument,
// where pgx's stdlib driver strips it before binding. newFakeQueryCall strips
// it the same way, so args stays aligned with the SQL placeholders ($1 is
// args[0]) and execMode carries the pinned mode for tests that assert it.
type fakeQueryCall struct {
	query       string
	args        []any
	execMode    pgx.QueryExecMode
	hasExecMode bool
}

type fakeTransaction struct {
	owner *fakeBeginnerExecQueryer
}

func (tx *fakeTransaction) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return tx.owner.ExecContext(ctx, query, args...)
}

func (tx *fakeTransaction) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return tx.owner.QueryContext(ctx, query, args...)
}

func (tx *fakeTransaction) Commit() error {
	if tx.owner.commitErr != nil {
		return tx.owner.commitErr
	}
	tx.owner.committed = true
	return nil
}

func (tx *fakeTransaction) Rollback() error {
	tx.owner.rolledBack = true
	return nil
}

// isTerraformRemoteStateReaderScan reports whether query is the tfstate
// terraform_remote_state reader scan both deferred maintenance passes run
// (issue #12701), matched on its load-bearing containment predicate. The
// shared root fakes answer it with no rows, independent of their FIFO order:
// their fixtures carry no remote-state data source. Remote-state behavior is
// proven in the backfill, targeted, and tfstate packages and on live
// PostgreSQL.
func isTerraformRemoteStateReaderScan(query string) bool {
	return strings.Contains(query, `@> '[{"data_type": "terraform_remote_state"}]'`)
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

// newFakeQueryCall records query and args, moving a leading pgx.QueryExecMode
// argument into execMode the way the pgx stdlib driver consumes it.
func newFakeQueryCall(query string, args []any) fakeQueryCall {
	call := fakeQueryCall{query: query, args: args}
	if len(args) > 0 {
		if mode, ok := args[0].(pgx.QueryExecMode); ok {
			call.execMode = mode
			call.hasExecMode = true
			call.args = args[1:]
		}
	}
	return call
}

func openActiveOCIWarningIndexProofDB(t *testing.T, dsn string) *sql.DB {
	t.Helper()
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open warning-index proof database: %v", err)
	}
	db.SetMaxOpenConns(2)
	db.SetMaxIdleConns(2)
	t.Cleanup(func() { _ = db.Close() })
	if err := db.PingContext(t.Context()); err != nil {
		t.Fatalf("ping warning-index proof database: %v", err)
	}
	return db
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

// seedRefinalizeResetScopeRow inserts or re-points the scope row so
// active_generation_id names the generation the refinalize is expected to cover.
func seedRefinalizeResetScopeRow(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	scopeID, activeGeneration string,
	now time.Time,
) {
	t.Helper()

	if _, err := db.ExecContext(
		ctx, `
		INSERT INTO ingestion_scopes
		  (scope_id, scope_kind, source_system, source_key, collector_kind,
		   partition_key, observed_at, ingested_at, status, active_generation_id, payload)
		VALUES ($1::text, 'repository', 'git', $1::text, 'git', $1::text, $2, $2, 'active', $3::text, '{}'::jsonb)
		ON CONFLICT (scope_id) DO UPDATE SET active_generation_id = EXCLUDED.active_generation_id`,
		scopeID, now, activeGeneration,
	); err != nil {
		t.Fatalf("seed ingestion_scopes %s: %v", scopeID, err)
	}
}

// dollarQuoteTag reports the dollar-quote tag that opens at s[i], which must
// be '$'. Per the PostgreSQL lexical rules a tag is "$", an optional
// identifier that does not start with a digit and holds no "$", and "$".
// A "$" that continues an identifier (a$$b) or starts a positional
// parameter ($1) opens no dollar quote.
func dollarQuoteTag(s string, i int) (string, bool) {
	if i > 0 && (ddlIdentByte(s[i-1]) || s[i-1] == '$') {
		return "", false
	}
	j := i + 1
	if j < len(s) && ddlIdentByte(s[j]) && (s[j] < '0' || s[j] > '9') {
		for j < len(s) && ddlIdentByte(s[j]) {
			j++
		}
	}
	if j >= len(s) || s[j] != '$' {
		return "", false
	}
	return s[i : j+1], true
}

// isTerraformStateAdminQuery flags the optional tfstate admin status queries
// so existing fake queryers in this package can return empty rows for runtimes
// whose fixtures do not exercise tfstate evidence.
func isTerraformStateAdminQuery(query string) bool {
	return strings.Contains(query, "FROM ranked_generations") ||
		strings.Contains(query, "FROM warning_rows")
}

// ddlIdentByte reports whether b can continue an unquoted identifier,
// apart from '$': a letter, a digit, an underscore, or a non-ASCII byte.
func ddlIdentByte(b byte) bool {
	return b == '_' || b >= 0x80 || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

// baselineStatementsForTest returns the non-PublicOnly v1 baseline statements
// for exec fixtures that used to stitch minimal schemas from individual
// pre-squash migration files.
func baselineStatementsForTest() []string {
	var out []string
	for _, def := range migrations.BootstrapDefinitions() {
		if !def.PublicOnly {
			out = append(out, def.SQL)
		}
	}
	return out
}

// execBaselineForTest installs pg_trgm in public, widens search_path to reach
// it, and applies the non-PublicOnly v1 baseline statements.
func execBaselineForTest(ctx context.Context, exec db.Executor) error {
	if _, err := exec.ExecContext(ctx, `DO $$ BEGIN IF current_schema() IS NOT NULL AND current_schema() <> 'public' THEN EXECUTE 'SET search_path TO ' || quote_ident(current_schema()) || ', public'; END IF; END $$;`); err != nil {
		return fmt.Errorf("widen search_path: %w", err)
	}
	if _, err := exec.ExecContext(ctx, "SELECT pg_advisory_xact_lock(7260006809); CREATE EXTENSION IF NOT EXISTS pg_trgm WITH SCHEMA public;"); err != nil {
		return fmt.Errorf("install pg_trgm: %w", err)
	}
	for _, def := range migrations.BootstrapDefinitions() {
		if def.PublicOnly {
			continue
		}
		if _, err := exec.ExecContext(ctx, def.SQL); err != nil {
			return fmt.Errorf("apply %s: %w", def.Path, err)
		}
	}
	return nil
}

// applyQueueTestBootstrap applies the shipped bootstrap definitions
// sequentially on a disposable test database, mirroring the projector
// queue package's helper of the same name: the queue packages cannot
// import the root ApplyBootstrap (import cycle), so live proofs apply the
// migrations embed directly. Each definition is one autocommit
// ExecContext, matching the root applier's per-definition execution on an
// empty database. Isolated (non-public) test schemas skip def.PublicOnly
// definitions, matching root's skipPublicOnlyDefinitionsForIsolatedTestBootstrap;
// public schemas and unqueryable executors fail closed and apply everything.
func applyQueueTestBootstrap(ctx context.Context, exec db.Executor) error {
	schema, ok := queueTestBootstrapCurrentSchema(ctx, exec)
	skipPublicOnly := ok && schema != "" && schema != "public"
	for _, def := range migrations.BootstrapDefinitions() {
		if skipPublicOnly && def.PublicOnly {
			continue
		}
		if _, err := exec.ExecContext(ctx, def.SQL); err != nil {
			return fmt.Errorf("apply %s: %w", def.Name, err)
		}
	}
	return nil
}

func queueTestBootstrapCurrentSchema(ctx context.Context, exec db.Executor) (string, bool) {
	if sqldb, ok := exec.(pgshared.SQLDB); ok {
		if sqldb.DB == nil {
			return "", false
		}
		var schema string
		if err := sqldb.DB.QueryRowContext(ctx, `SELECT current_schema()`).Scan(&schema); err != nil {
			return "", false
		}
		return schema, true
	}
	if queryer, ok := exec.(interface {
		QueryRowContext(context.Context, string, ...any) *sql.Row
	}); ok {
		var schema string
		if err := queryer.QueryRowContext(ctx, `SELECT current_schema()`).Scan(&schema); err != nil {
			return "", false
		}
		return schema, true
	}
	if queryer, ok := exec.(db.Queryer); ok {
		rows, err := queryer.QueryContext(ctx, `SELECT current_schema()`)
		if err != nil {
			return "", false
		}
		defer func() { _ = rows.Close() }()
		if !rows.Next() {
			return "", false
		}
		var schema string
		if err := rows.Scan(&schema); err != nil || rows.Err() != nil {
			return "", false
		}
		return schema, true
	}
	return "", false
}

// openWaitingDB bootstraps a disposable database with the production schema
// (including migration 316) for one #10876 proof. It returns the handle and
// a DSN on the same database so concurrency proofs can open additional
// independent connections.
func openWaitingDB(t *testing.T, ctx context.Context) (*sql.DB, string) {
	t.Helper()
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the #10876 waiting proofs")
	}
	return openReducerFairnessDBWithSchema(t, ctx, dsn)
}

// seedWaitingScope creates an active scope with one active and one pending
// generation.
func seedWaitingScope(t *testing.T, ctx context.Context, db *sql.DB, scopeID, activeGen, pendingGen string, at time.Time) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, parent_scope_id,
    collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
VALUES ($1, 'repository', 'git', $1, NULL, 'git', $1, $2, $2, 'active', $3, '{}'::jsonb)`, scopeID, at, activeGen); err != nil {
		t.Fatalf("seed waiting scope %s: %v", scopeID, err)
	}
	addOwnGateGeneration(t, ctx, db, scopeID, activeGen, at, "active")
	addOwnGateGeneration(t, ctx, db, scopeID, pendingGen, at, "pending")
}

// waitingRowState reads the queue row's observable terminal shape.
type waitingRowState struct {
	status        string
	attempts      int
	failureClass  sql.NullString
	visibleAt     sql.NullTime
	waitRows      int
	waitKind      sql.NullString
	firstDeferred sql.NullTime
}

func readWaitingRow(t *testing.T, ctx context.Context, db *sql.DB, id string) waitingRowState {
	t.Helper()
	var out waitingRowState
	if err := db.QueryRowContext(ctx, `
SELECT status, attempt_count, failure_class, visible_at FROM fact_work_items WHERE work_item_id = $1`, id).
		Scan(&out.status, &out.attempts, &out.failureClass, &out.visibleAt); err != nil {
		t.Fatalf("read waiting row %s: %v", id, err)
	}
	if err := db.QueryRowContext(ctx, `
SELECT count(*), min(waits_for_kind), min(first_deferred_at) FROM reducer_waiting_items WHERE work_item_id = $1`, id).
		Scan(&out.waitRows, &out.waitKind, &out.firstDeferred); err != nil {
		t.Fatalf("read waiting waits %s: %v", id, err)
	}
	return out
}

// notYetActive is the generation-activation deferral the generation_active
// proofs park on.
func notYetActive(scope, gen string) error {
	return reducercontract.GenerationNotYetActiveError{ScopeID: scope, GenerationID: gen}
}

// claimWaitingRow claims one row through a real ReducerQueue.
func claimWaitingRow(t *testing.T, ctx context.Context, db *sql.DB, clock *time.Time, domains ...reducercontract.Domain) (ReducerQueue, reducercontract.Intent) {
	t.Helper()
	queue := newOwnGateQueue(db, clock, domains...)
	intent, ok, err := queue.Claim(ctx)
	if err != nil || !ok {
		t.Fatalf("claim waiting row: ok=%v err=%v", ok, err)
	}
	return queue, intent
}

// addOwnGateGenerationSeed seeds a scope with an active and a pending gen.
func addOwnGateGenerationSeed(t *testing.T, ctx context.Context, db *sql.DB, scopeID, activeGen, pendingGen string, at time.Time) {
	t.Helper()
	seedWaitingScope(t, ctx, db, scopeID, activeGen, pendingGen, at)
}

// quoteSQLIdentifier mirrors the root adapter's identifier quoting for the
// copied ack-proof schema helpers.
func quoteSQLIdentifier(identifier string) string {
	return `"` + strings.ReplaceAll(identifier, `"`, `""`) + `"`
}

// addOwnGateGeneration inserts one scope generation row.
func addOwnGateGeneration(t *testing.T, ctx context.Context, db *sql.DB, scopeID, genID string, at time.Time, status string) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, freshness_hint, observed_at,
    ingested_at, status, activated_at, superseded_at, payload)
VALUES ($1, $2, 'snapshot', 'x', $3, $3, $4, $3, NULL, '{}'::jsonb)`, genID, scopeID, at, status); err != nil {
		t.Fatalf("seed generation %s: %v", genID, err)
	}
}

// addOwnGateItem inserts one pending reducer work item.
func addOwnGateItem(t *testing.T, ctx context.Context, db *sql.DB, id, scopeID, genID string, domain reducercontract.Domain, at time.Time) {
	t.Helper()
	insertReducerFairnessWorkItem(t, ctx, db, reducerFairnessWorkItem{
		workItemID: id, scopeID: scopeID, generationID: genID, domain: string(domain),
		conflictDomain: "scope", conflictKey: id, sourceSystem: "git", updatedAt: at,
	})
}

// awaitFlaggedFailLockWaiters waits until want backends of this database are
// blocked on a lock, so the release starts every racer from the same point.
func awaitFlaggedFailLockWaiters(t *testing.T, ctx context.Context, db *sql.DB, want int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var waiting int
		if err := db.QueryRowContext(ctx, `
SELECT count(*) FROM pg_stat_activity
WHERE datname = current_database() AND wait_event_type = 'Lock' AND pid <> pg_backend_pid()`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting >= want {
			return
		}
		if time.Now().After(deadline) {
			t.Logf("only %d of %d racers blocked on the row lock after 10s; checking the outcome anyway", waiting, want)
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// boundFleet seeds one active waiter scope and n holder scopes whose
// relationship generation is pending (they hold the fence). holders are
// returned in sorted order, so the key's sorted prefix is holders[:k].
func boundFleet(t *testing.T, ctx context.Context, db *sql.DB, at time.Time, ids []string) {
	t.Helper()
	seedNarrowWaitScope(t, ctx, db, boundWaiterScope, boundWaiterGen, "active", at)
	for _, id := range ids {
		seedNarrowWaitScope(t, ctx, db, id, "gen-"+id, "pending", at)
	}
}

// claimProofItem claims exactly id, failing terminally (unflagged, safe) any
// older pending row an earlier arm left behind. Earlier arms assert their
// rows before later arms seed, so consuming their leftovers cannot move an
// unasserted row.
func claimProofItem(t *testing.T, ctx context.Context, queue ReducerQueue, id string) reducercontract.Intent {
	t.Helper()
	for {
		intent, claimed, err := queue.Claim(ctx)
		if err != nil {
			t.Fatalf("Claim() error = %v", err)
		}
		if !claimed {
			t.Fatalf("Claim() claimed = false, want %s", id)
		}
		if intent.IntentID == id {
			return intent
		}
		if err := queue.Fail(ctx, intent, flaggedFailClassError{class: "retry_exhausted"}); err != nil {
			t.Fatalf("consume stray %s: %v", intent.IntentID, err)
		}
	}
}

// collectAckParkMetrics reads the proof's manual metric reader.
func collectAckParkMetrics(t *testing.T, reader interface {
	Collect(context.Context, *metricdata.ResourceMetrics) error
},
) metricdata.ResourceMetrics {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect metrics: %v", err)
	}
	return rm
}

// countNarrowWaits returns the parked wait rows for one queue row.
func countNarrowWaits(t *testing.T, ctx context.Context, db *sql.DB, workItemID string) int {
	t.Helper()
	var count int
	if err := db.QueryRowContext(ctx,
		`SELECT count(*) FROM reducer_waiting_items WHERE work_item_id = $1`, workItemID).Scan(&count); err != nil {
		t.Fatalf("count narrow waits for %s: %v", workItemID, err)
	}
	return count
}

// counterByAttr sums one int64 counter's data points whose attribute key
// equals value.
func counterByAttr(t *testing.T, reader *sdkmetric.ManualReader, name, key, value string) int64 {
	t.Helper()
	return counterByAttrs(t, reader, name, map[string]string{key: value})
}

// counterByAttrs sums one int64 counter's data points matching every key/value
// pair in wantAttrs.
func counterByAttrs(t *testing.T, reader *sdkmetric.ManualReader, name string, wantAttrs map[string]string) int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect: %v", err)
	}
	var total int64
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			sum, ok := m.Data.(metricdata.Sum[int64])
			if m.Name != name || !ok {
				continue
			}
			for _, point := range sum.DataPoints {
				matched := true
				for k, v := range wantAttrs {
					got, ok := point.Attributes.Value(attribute.Key(k))
					if !ok || got.AsString() != v {
						matched = false
						break
					}
				}
				if matched {
					total += point.Value
				}
			}
		}
	}
	return total
}

// counterWithLabels sums the named Int64 counter's points carrying every
// wanted label.
func counterWithLabels(rm metricdata.ResourceMetrics, name string, want map[string]string) int64 {
	var total int64
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			sum, ok := m.Data.(metricdata.Sum[int64])
			if m.Name != name || !ok {
				continue
			}
			for _, dp := range sum.DataPoints {
				match := true
				for key, val := range want {
					got, ok := dp.Attributes.Value(attribute.Key(key))
					if !ok || got.AsString() != val {
						match = false
						break
					}
				}
				if match {
					total += dp.Value
				}
			}
		}
	}
	return total
}

// flagProofItem flags one claimed item for replay and merges stamp into its
// payload, the way the supply-chain holder fan-out flags an in-flight row.
func flagProofItem(t *testing.T, ctx context.Context, db *sql.DB, id, stamp string) {
	t.Helper()
	var stampArg any
	if stamp != "" {
		stampArg = stamp
	} else {
		stampArg = nil
	}
	if _, err := db.ExecContext(ctx, `
UPDATE fact_work_items
SET cross_scope_replay_required = TRUE,
    payload = CASE WHEN $2::jsonb IS NULL THEN payload
        ELSE payload || jsonb_build_object('fanout_origin', $2::jsonb) END,
    updated_at = now()
WHERE work_item_id = $1`, id, stampArg); err != nil {
		t.Fatalf("flag item %s: %v", id, err)
	}
}

// flaggedFailProofQueue builds a reducer queue on the proof database with
// metered instruments and a captured logger, claiming only domain.
func flaggedFailProofQueue(
	db *sql.DB,
	domain reducercontract.Domain,
	inst *telemetry.Instruments,
	logs *bytes.Buffer,
) ReducerQueue {
	queue := NewReducerQueue(pgshared.SQLDB{DB: db}, "flagged-fail-proof", time.Minute)
	queue.RetryDelay = time.Second
	queue.MaxAttempts = 3
	queue.ClaimDomains = []reducercontract.Domain{domain}
	queue.Instruments = inst
	queue.Logger = slog.New(slog.NewJSONHandler(logs, nil))
	return queue
}

// flaggedFailRetryError is a Retryable cause that self-classifies with
// class, so Fail takes the retry path and stores exactly class.
type flaggedFailRetryError struct{ class string }

func (e flaggedFailRetryError) Error() string        { return "flagged fail proof retry: " + e.class }
func (e flaggedFailRetryError) Retryable() bool      { return true }
func (e flaggedFailRetryError) FailureClass() string { return e.class }

// flaggedFailSeedItem inserts a pending reducer item on the scope's active
// generation and returns its id.
func flaggedFailSeedItem(t *testing.T, ctx context.Context, db *sql.DB, scope, gen, domain string, now time.Time) string {
	t.Helper()
	id := scope + "-item"
	insertReducerFairnessWorkItem(t, ctx, db, reducerFairnessWorkItem{
		workItemID: id, scopeID: scope, generationID: gen,
		domain: domain, conflictDomain: "scope", conflictKey: scope,
		sourceSystem: "vulnerability_intelligence", updatedAt: now,
	})
	return id
}

// flaggedFailSeedScope creates a scope whose active generation is unique to
// the scope (generation ids are globally unique: active_generation_id has a
// unique index, so fairness-style shared ids cannot seed twice).
func flaggedFailSeedScope(t *testing.T, ctx context.Context, db *sql.DB, scope string, now time.Time) string {
	t.Helper()
	gen := scope + "/gen-fair"
	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, parent_scope_id,
    collector_kind, partition_key, observed_at, ingested_at, status,
    active_generation_id, payload
) VALUES ($1, 'cloud', 'aws', $1, NULL, 'aws', $1, $2, $2, 'active', $3, '{}'::jsonb)`,
		scope, now, gen); err != nil {
		t.Fatalf("insert proof scope: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, freshness_hint, observed_at,
    ingested_at, status, activated_at, superseded_at, payload
) VALUES ($1, $2, 'snapshot', 'fair', $3, $3, 'active', $3, NULL, '{}'::jsonb)`,
		gen, scope, now); err != nil {
		t.Fatalf("insert proof generation: %v", err)
	}
	return gen
}

// holdFlaggedFailRow locks one work item row in an open transaction, so the
// racers queue behind one lock; release commits it.
func holdFlaggedFailRow(t *testing.T, ctx context.Context, db *sql.DB, id string) (release func()) {
	t.Helper()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, `SELECT 1 FROM fact_work_items WHERE work_item_id = $1 FOR UPDATE`, id); err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	return func() {
		if err := tx.Commit(); err != nil {
			t.Errorf("release row lock: %v", err)
		}
	}
}

// narrowQueueVisibleAt returns one queue row's status, attempt count, and
// visibility horizon.
func narrowQueueState(t *testing.T, ctx context.Context, db *sql.DB, workItemID string) (string, int, time.Time) {
	t.Helper()
	var status string
	var attempts int
	var visibleAt time.Time
	if err := db.QueryRowContext(ctx,
		`SELECT status, attempt_count, visible_at FROM fact_work_items WHERE work_item_id = $1`, workItemID).
		Scan(&status, &attempts, &visibleAt); err != nil {
		t.Fatalf("read narrow queue row %s: %v", workItemID, err)
	}
	return status, attempts, visibleAt
}

// newOwnGateQueue is a real ReducerQueue on db with a test clock.
func newOwnGateQueue(db *sql.DB, clock *time.Time, domains ...reducercontract.Domain) ReducerQueue {
	return ReducerQueue{
		database: pgshared.SQLDB{DB: db}, LeaseOwner: "own-gate-7597", LeaseDuration: 5 * time.Minute,
		RetryDelay: 30 * time.Second, MaxRetryDelay: time.Hour, JitterFraction: 0.1, MaxAttempts: 3,
		ClaimDomains: domains, Now: func() time.Time { return *clock },
	}
}

// statementPause holds a transaction just before one statement.
type statementPause struct {
	reached chan struct{}
	release chan struct{}
}

func newStatementPause() *statementPause {
	return &statementPause{reached: make(chan struct{}), release: make(chan struct{})}
}

// await blocks until the transaction reaches the paused statement, failing if
// the call that owns it returns first.
func (p *statementPause) await(t *testing.T, returned <-chan error) {
	t.Helper()
	select {
	case <-p.reached:
	case err := <-returned:
		t.Fatalf("activation returned before the paused statement: %v", err)
	case <-time.After(30 * time.Second):
		t.Fatal("activation never reached the paused statement")
	}
}

// openFlaggedFailClaimerDB opens an independent single-connection handle on
// the proof database, so concurrent racers truly interleave at Postgres
// instead of serializing on one pooled connection.
func openFlaggedFailClaimerDB(t *testing.T, ctx context.Context, db *sql.DB) *sql.DB {
	t.Helper()
	var name string
	if err := db.QueryRowContext(ctx, `SELECT current_database()`).Scan(&name); err != nil {
		t.Fatalf("read proof database name: %v", err)
	}
	dsn, _ := flaggedFailProofDSN(t)
	target, err := postgresproof.WithDatabase(dsn, name)
	if err != nil {
		t.Fatalf("retarget proof DSN: %v", err)
	}
	// The disposable helper connects through the admin DSN's driver; reuse
	// it so the handle matches the proof database's connection shape.
	claimer, err := sql.Open("pgx", target)
	if err != nil {
		t.Fatalf("open claimer handle: %v", err)
	}
	claimer.SetMaxOpenConns(1)
	claimer.SetMaxIdleConns(1)
	t.Cleanup(func() { _ = claimer.Close() })
	return claimer
}

// openFlaggedFailProofDB opens a disposable database with the full production
// bootstrap (all migrations, including the 093 cross-scope trigger converged
// by 365/541/543). The database is dropped when the test ends.
func openFlaggedFailProofDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	dsn, optIn := flaggedFailProofDSN(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	t.Cleanup(cancel)
	db := openDisposablePublicBootstrapDB(t, dsn, optIn,
		"set ESHU_POSTGRES_DSN to run the #11159/#11173 flagged-fail live proofs",
		func(ctx context.Context, database *sql.DB) error {
			return applyQueueTestBootstrap(ctx, pgshared.SQLDB{DB: database})
		})
	t.Cleanup(func() { _ = db.Close() })
	return ctx, db
}

// openIsolatedBootstrapSchema applies the real bootstrap migrations to a
// fresh disposable database (#9299: the lane's public-qualified SECURITY
// DEFINER bodies cannot install into an isolated schema, so the isolation
// unit is a database, not a schema) and returns its pool. The database is
// dropped when the test ends. The dsn names the administrative postgres
// database and optIn carries that family's explicit disposable opt-in: both
// are passed through to postgresproof.OpenDisposableBootstrapDatabase, which
// skips on an absent DSN. Callers resolve both from their own family
// variables; nothing here derives them.
//
// A live proof that drives a queue Claim or an all-scopes recovery must use it
// (#7479). Both act on every matching row in the database, so on a shared,
// long-lived database they pick up rows other tests or earlier runs left behind:
// the proof then claims, acks or reopens the wrong work item, and whether it
// passes depends on how much history the database holds.
//
// The name is kept for familiarity; call sites pass their family's
// explicit opt-in alongside the DSN they already passed.
func openIsolatedBootstrapSchema(t *testing.T, dsn, optIn, prefix string) *sql.DB {
	t.Helper()
	_, database := postgresproof.OpenDisposableBootstrapDatabase(t, dsn, optIn, 5*time.Minute, func(ctx context.Context, database *sql.DB) error {
		if err := applyQueueTestBootstrap(ctx, pgshared.SQLDB{DB: database}); err != nil {
			return fmt.Errorf("apply bootstrap schema: %w", err)
		}
		return nil
	})
	return database
}

// openReducerQueueReplayConn opens a disposable isolated schema bootstrapped
// from the real production migrations and returns one dedicated connection
// pinned to that schema plus the schema name.
func openReducerQueueReplayConn(
	t *testing.T,
	ctx context.Context,
	dsn string,
	prefix string,
) (*sql.Conn, reducerClaimBenchmarkConn, string) {
	t.Helper()
	logger := newReplayBootstrapLogger(t)
	database := postgresproof.OpenIsolatedSchema(t, dsn, prefix, func(ctx context.Context, database *sql.DB) error {
		return applyReducerQueueReplayBootstrap(ctx, pgshared.SQLDB{DB: database}, logger)
	})
	sqlConn, err := database.Conn(ctx)
	if err != nil {
		t.Fatalf("open dedicated postgres connection: %v", err)
	}
	t.Cleanup(func() { _ = sqlConn.Close() })
	var schemaName string
	if err := sqlConn.QueryRowContext(ctx, "SELECT current_schema()").Scan(&schemaName); err != nil {
		t.Fatalf("read replay schema name: %v", err)
	}
	if schemaName == "" || schemaName == "public" {
		t.Fatalf("replay schema = %q, want isolated schema", schemaName)
	}
	return sqlConn, reducerClaimBenchmarkConn{conn: sqlConn}, schemaName
}

// ownGenerationPhaseRow is a generation's own phase row, the shape the
// cross-repo gate reads and the fan-in publishes.
func ownGenerationPhaseRow(scopeID, genID string, keyspace gpphase.Keyspace, phase gpphase.Phase) gpphase.PhaseState {
	now := time.Unix(0, 0).UTC()
	return gpphase.PhaseState{
		Key: gpphase.PhaseKey{
			ScopeID: scopeID, AcceptanceUnitID: scopeID, SourceRunID: genID,
			GenerationID: genID, Keyspace: keyspace,
		},
		Phase: phase, CommittedAt: now, UpdatedAt: now,
	}
}

// pausingActivationDB lets a test pause the production activation transaction
// between its statements, without sleeps or a product seam. pauses is keyed by
// statement text.
type pausingActivationDB struct {
	pgshared.SQLDB
	pauses map[string]*statementPause
}

// Begin starts a transaction that honors the pauses.
func (d pausingActivationDB) Begin(ctx context.Context) (db.Transaction, error) {
	tx, err := d.SQLDB.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return pausingActivationTx{Transaction: tx, pauses: d.pauses}, nil
}

type pausingActivationTx struct {
	db.Transaction
	pauses map[string]*statementPause
}

// ExecContext runs one statement after its pause, if any.
func (tx pausingActivationTx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	tx.pause(ctx, query)
	return tx.Transaction.ExecContext(ctx, query, args...)
}

// QueryContext runs one query after its pause, if any.
func (tx pausingActivationTx) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	tx.pause(ctx, query)
	return tx.Transaction.QueryContext(ctx, query, args...)
}

func (tx pausingActivationTx) pause(ctx context.Context, query string) {
	p, ok := tx.pauses[query]
	if !ok {
		return
	}
	close(p.reached)
	select {
	case <-p.release:
	case <-ctx.Done():
	}
}

func percentileSorted(samples []float64, p float64) float64 {
	if len(samples) == 0 {
		return 0
	}
	sorted := append([]float64(nil), samples...)
	sort.Float64s(sorted)
	idx := int(p * float64(len(sorted)-1))
	return sorted[idx]
}

// queryHasBoundedReadinessRequirement reports whether the claim query enrolls
// domain in the materialized readiness gate. Since #11941 the gate collapses
// per-keyspace requirements into domain_readiness_gates, and since #12918 the
// claim composes only reducer_claim_readiness_domains, so enrollment is the
// domain row in that CTE; keyspace and phase stay in the signature for the
// per-domain callers that still name the requirement they mean.
func queryHasBoundedReadinessRequirement(query, domain, keyspace, phase string) bool {
	claimShape := strings.Contains(query, "reducer_claim_readiness_domains(") &&
		strings.Contains(query, "('"+domain+"', '"+keyspace+"',")
	blockageShape := strings.Contains(query, "reducer_claim_readiness_requirements(") &&
		strings.Contains(query, "('"+domain+"', '"+keyspace+"', '"+phase+"'")
	return claimShape || blockageShape
}

func queryHasPayloadReadinessLookup(query, workAlias, requirementAlias, phaseAlias string) bool {
	// The batch claim reads both tables through base's 1-to-0/1 LEFT JOINs
	// (with scope_id guarded on readiness_req.domain IS NOT NULL to avoid
	// detoasting non-gated rows); the stale gate and older callers read them
	// in FROM position. Either shape is the same bounded lookup keyed on the
	// same predicates below.
	hasScopeJoin := strings.Contains(query, phaseAlias+".scope_id = "+workAlias+".scope_id") ||
		strings.Contains(query, phaseAlias+".scope_id = CASE WHEN "+requirementAlias+".domain IS NOT NULL THEN "+workAlias+".scope_id END")
	return (strings.Contains(query, "FROM reducer_claim_readiness_domains AS "+requirementAlias) ||
		strings.Contains(query, "JOIN reducer_claim_readiness_domains AS "+requirementAlias)) &&
		(strings.Contains(query, "FROM domain_readiness_gates AS "+phaseAlias) ||
			strings.Contains(query, "JOIN domain_readiness_gates AS "+phaseAlias)) &&
		hasScopeJoin &&
		strings.Contains(query, phaseAlias+".gate_class = "+requirementAlias+".gate_class") &&
		strings.Contains(query, phaseAlias+".ready = TRUE") &&
		strings.Contains(query, "COALESCE(NULLIF("+workAlias+".payload->>'entity_key', ''), "+workAlias+".scope_id)")
}

// queryHasRankOnceRepresentativeReadinessGate verifies the same property
// queryHasPayloadReadinessLookup(query, "same", "same_readiness_req",
// "same_readiness_phase") used to verify for the batch claim query's "same"
// conflict-key representative — that the representative is readiness-gated —
// re-expressed for the rank-once window rewrite (#3624 Track 2) and the
// precomputed-gate rewrite (#10565 step 1). Readiness used to be re-evaluated
// by a second, independent reducerClaimReadinessGateSQL("same",
// "same_readiness_req", "same_readiness_phase") call inside the per-row
// "same" representative picker subquery; the rank-once rewrite computed
// readiness exactly once per row as base.readiness_ok, and #10565 step 1
// computes it from the single shipped gate in 1-to-0/1 LEFT JOIN form in
// base (the predicates this helper checks via
// queryHasPayloadReadinessLookup, with base's own work alias). The downstream
// representative CTEs (reps_ranked, reps) derive from `FROM base WHERE
// readiness_ok`, and the conflict-key representative is the reps.same_rn = 1
// row — there is no separate `same` CTE (the rank-once rewrite removed it), so
// the representative can only ever be a row that already passed the shared
// readiness gate.
func queryHasRankOnceRepresentativeReadinessGate(query, workAlias, requirementAlias, phaseAlias string) bool {
	// The representative is the reps.same_rn = 1 row: the rank-once rewrite has no
	// separate `same` CTE and no correlated same-representative subquery (those
	// were the O(N^2) source #3624 removed). Because reps_ranked derives from
	// `FROM base WHERE readiness_ok`, the representative is readiness-gated once
	// upstream instead of re-checked per candidate row.
	return queryHasPayloadReadinessLookup(query, workAlias, requirementAlias, phaseAlias) &&
		strings.Contains(query, "AS readiness_ok") &&
		strings.Contains(query, "reps_ranked AS MATERIALIZED (") &&
		strings.Contains(query, "FROM base\n") &&
		strings.Contains(query, "WHERE readiness_ok\n") &&
		strings.Contains(query, "reps.same_rn = 1")
}

func queryHasScopePrefixReadinessRequirement(query, domain, keyspace, phase, prefix string) bool {
	return strings.Contains(query, "('"+domain+"', '"+keyspace+"', '"+phase+"', 'scope_prefix', '"+prefix+"')")
}

// randomHolderIDs are incompressible: random hex with no shared prefix beyond
// a short tag.
func randomHolderIDs(t *testing.T, n int) []string {
	t.Helper()
	out := make([]string, n)
	for i := range out {
		buf := make([]byte, 20)
		if _, err := rand.Read(buf); err != nil {
			t.Fatalf("random holder id: %v", err)
		}
		out[i] = "h" + hex.EncodeToString(buf)
	}
	return out
}

// readFlaggedFailRow reads one proof work item's full post-update truth.
func readFlaggedFailRow(t *testing.T, ctx context.Context, db *sql.DB, id string) flaggedFailRow {
	t.Helper()
	var (
		row           flaggedFailRow
		reason, class sql.NullString
		payload       []byte
		owed          sql.NullBool
	)
	if err := db.QueryRowContext(ctx, `
SELECT status, attempt_count, replay_attempt_baseline, cross_scope_replay_required,
       last_requeue_reason, failure_class,
       container_image_identity_v2_authorized_status, container_image_identity_v3_authorized_status,
       lease_owner, claim_until, visible_at, next_attempt_at, reopened_at, updated_at,
       payload, payload ? 'fanout_origin',
       (payload->>'fanout_owed')::boolean, payload->'fanout_remaining'
FROM fact_work_items WHERE work_item_id = $1`, id).Scan(
		&row.status, &row.attempts, &row.baseline, &row.flag,
		&reason, &class, &row.v2, &row.v3,
		&row.leaseOwner, &row.claimUntil, &row.visibleAt, &row.nextAttempt, &row.reopenedAt, &row.updatedAt,
		&payload, &row.hasStamp, &owed, &row.remaining); err != nil {
		t.Fatalf("read item %s: %v", id, err)
	}
	row.reason, row.failureClass = reason.String, class.String
	row.payload = payload
	// A missing fanout_owed key scans NULL, which reads as not owed.
	row.owed = owed.Valid && owed.Bool
	return row
}

// requireReturnsNil waits for one side of an interleaving to finish cleanly.
func requireReturnsNil(t *testing.T, side string, done <-chan error) {
	t.Helper()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("%s = %v, want nil (no 40P01/55P03)", side, err)
		}
	case <-time.After(30 * time.Second):
		t.Fatalf("%s did not return", side)
	}
}

// seedNarrowWaitScope seeds an active scope with the relationship generation
// status given: active for the waiter, pending for a holder.
func seedNarrowWaitScope(t *testing.T, ctx context.Context, db *sql.DB, scopeID, genID, rgStatus string, at time.Time) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, collector_kind,
    partition_key, observed_at, ingested_at, status, active_generation_id, payload)
VALUES ($1, 'repository', 'git', $1, 'git', $1, $2, $2, 'active', $3, '{}'::jsonb)`,
		scopeID, at, genID); err != nil {
		t.Fatalf("seed narrow wait scope %s: %v", scopeID, err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO relationship_generations (generation_id, scope, status, created_at, activated_at)
VALUES ($1, $2, $3, $4, $4)`, genID, scopeID, rgStatus, at); err != nil {
		t.Fatalf("seed narrow wait relationship generation %s: %v", genID, err)
	}
	// The queue row's generation FK needs the scope generation row the
	// fence predicate itself never reads.
	if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, is_delta,
    observed_at, ingested_at, status
) VALUES ($2, $1, 'synthetic', FALSE, $3, $3, 'active')
ON CONFLICT DO NOTHING`, scopeID, genID, at); err != nil {
		t.Fatalf("seed narrow wait scope generation %s: %v", genID, err)
	}
}

// seedOwnGateScope inserts an active repository scope whose active generation
// is genID.
func seedOwnGateScope(t *testing.T, ctx context.Context, db *sql.DB, scopeID, genID string, at time.Time) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, parent_scope_id,
    collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
VALUES ($1, 'repository', 'git', $1, NULL, 'git', $1, $2, $2, 'active', $3, '{}'::jsonb)`, scopeID, at, genID); err != nil {
		t.Fatalf("seed scope %s: %v", scopeID, err)
	}
	addOwnGateGeneration(t, ctx, db, scopeID, genID, at, "active")
}

// seedReducerQueue10862Replay plants the #10862 waiting mix on a disposable
// Postgres behind the benchmark schema. createdAt spread reproduces the
// measured queue age (oldest ~30d) deterministically: row i of n lands at
// oldest + i*span/n, so the replay carries both the old tail and fresh rows.
func seedReducerQueue10862Replay(t *testing.T, ctx context.Context, database db.Executor, schema string, now time.Time) int {
	t.Helper()
	rows := replay10862Mix()
	const scopeCount = 600
	oldest := time.Date(2026, time.October, 19, 5, 21, 48, 0, time.UTC)
	if _, err := database.ExecContext(ctx, "SET search_path TO "+schema+", public"); err != nil {
		t.Fatalf("set replay search_path: %v", err)
	}
	scopeValue := make([]string, 0, scopeCount)
	for i := 1; i <= scopeCount; i++ {
		scopeValue = append(scopeValue, fmt.Sprintf(
			"('scope-replay-%d','repository','git','replay-repo-%d',NULL,'git','replay-repo-%d','active','generation-replay-%d','{}'::jsonb,'%s','%s')",
			i, i, i, i,
			oldest.Format(time.RFC3339), oldest.Format(time.RFC3339)))
	}
	if _, err := database.ExecContext(ctx, `INSERT INTO ingestion_scopes (
scope_id, scope_kind, source_system, source_key, parent_scope_id,
collector_kind, partition_key, status, active_generation_id, payload,
observed_at, ingested_at) VALUES `+strings.Join(scopeValue, ",")); err != nil {
		t.Fatalf("insert replay scopes: %v", err)
	}
	genValue := make([]string, 0, scopeCount)
	for i := 1; i <= scopeCount; i++ {
		genValue = append(genValue, fmt.Sprintf(
			"('generation-replay-%d','scope-replay-%d','snapshot','replay','%s','%s','active','%s',NULL,'{}'::jsonb)",
			i, i,
			oldest.Format(time.RFC3339), oldest.Format(time.RFC3339), oldest.Format(time.RFC3339)))
	}
	if _, err := database.ExecContext(ctx, `INSERT INTO scope_generations (
generation_id, scope_id, trigger_kind, freshness_hint, observed_at,
ingested_at, status, activated_at, superseded_at, payload) VALUES `+strings.Join(genValue, ",")); err != nil {
		t.Fatalf("insert replay generations: %v", err)
	}
	span := now.Sub(oldest)
	n := len(rows)
	for start := 0; start < n; start += 500 {
		end := start + 500
		if end > n {
			end = n
		}
		values := make([]string, 0, end-start)
		for i := start; i < end; i++ {
			row := rows[i]
			created := oldest.Add(time.Duration(float64(i) / float64(n) * float64(span)))
			scopeOrdinal := (i % scopeCount) + 1
			visible := "NULL"
			nextAttempt := "NULL"
			failureClass := "NULL"
			if row.status == "retrying" {
				visible = "'" + created.Format(time.RFC3339) + "'"
				nextAttempt = "'" + created.Format(time.RFC3339) + "'"
				failureClass = "'reducer_retryable'"
			}
			ts := created.Format(time.RFC3339)
			values = append(values, fmt.Sprintf(
				"('replay-work-%d','scope-replay-%d','generation-replay-%d','reducer','%s','scope',NULL,'%s',%d,NULL,NULL,%s,NULL,%s,%s,NULL,NULL,"+
					"jsonb_build_object('entity_key','replay-entity','reason','10862-replay','fact_id','replay-fact-%d','source_system','replay'),'%s','%s')",
				i, scopeOrdinal, scopeOrdinal, string(row.domain), row.status, row.attempts,
				visible, nextAttempt, failureClass, i, ts, ts))

		}
		if _, err := database.ExecContext(ctx, `INSERT INTO fact_work_items (
work_item_id, scope_id, generation_id, stage, domain, conflict_domain,
conflict_key, status, attempt_count, lease_owner, claim_until, visible_at,
last_attempt_at, next_attempt_at, failure_class, failure_message,
failure_details, payload, created_at, updated_at) VALUES `+strings.Join(values, ",")); err != nil {
			t.Fatalf("insert replay work items [%d:%d]: %v", start, end, err)
		}
	}
	return n
}

// waitKey reads the one parked wait's key for a queue row.
func waitKey(t *testing.T, ctx context.Context, db *sql.DB, workItemID string) (WaitingKey, int, int) {
	t.Helper()
	var raw []byte
	var size int
	err := db.QueryRowContext(ctx,
		`SELECT waits_for_key, octet_length(waits_for_key::text) FROM reducer_waiting_items WHERE work_item_id = $1`,
		workItemID).Scan(&raw, &size)
	if err == sql.ErrNoRows {
		return WaitingKey{}, 0, 0
	}
	if err != nil {
		t.Fatalf("read wait key %s: %v", workItemID, err)
	}
	var key WaitingKey
	if err := json.Unmarshal(raw, &key); err != nil {
		t.Fatalf("decode wait key %s: %v", workItemID, err)
	}
	return key, size, countNarrowWaits(t, ctx, db, workItemID)
}

// applyReducerQueueReplayBootstrap applies the real ordered production
// migrations (deferring content trigram indexes) for the #10862/#10863 replay
// harness. Deriving the replay schema from production bootstrap instead of
// hand-picked MigrationSQL calls prevents silent schema drift as Claim,
// ClaimBatch, Ack, and wake paths add columns or triggers (#12620).
func applyReducerQueueReplayBootstrap(ctx context.Context, exec db.Executor, logger *slog.Logger) error {
	return applyQueueTestBootstrap(ctx, exec)
}

// flaggedFailClassError is a terminal (non-Retryable) cause that
// self-classifies with class, so Fail takes the dead-letter path and stores
// exactly class.
type flaggedFailClassError struct{ class string }

func (e flaggedFailClassError) Error() string        { return "flagged fail proof: " + e.class }
func (e flaggedFailClassError) FailureClass() string { return e.class }

// flaggedFailProofDSN resolves the administrative DSN the #11159/#11173 live
// proofs create their disposable databases through. It lives in this helpers
// file (not the proof files) because the proof discovery scan forbids direct
// env reads in proof files.
func flaggedFailProofDSN(t *testing.T) (dsn, optIn string) {
	t.Helper()
	dsn = strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the #11159/#11173 flagged-fail live proofs")
	}
	return dsn, os.Getenv("ESHU_POSTGRES_DISPOSABLE")
}

// flaggedFailRow is the post-update truth of one proof work item.
type flaggedFailRow struct {
	status, reason, failureClass, v2, v3 string
	attempts, baseline                   int
	flag                                 bool
	leaseOwner                           sql.NullString
	claimUntil, visibleAt, nextAttempt   sql.NullTime
	reopenedAt, updatedAt                sql.NullTime
	payload                              []byte
	hasStamp                             bool
	owed                                 bool
	remaining                            sql.NullString
}

func newReplayBootstrapLogger(t testing.TB) *slog.Logger {
	return slog.New(slog.NewTextHandler(replayBootstrapLogWriter{t: t}, nil))
}

// replay10862Mix is the measured QA waiting mix. The advisory rows are the
// vulnerability burst the issue requires (advisory_group_projection =
// vulnerability-advisory projection; 982 of its 1,707 rows retrying).
func replay10862Mix() []replay10862Row {
	mix := []struct {
		domain   reducercontract.Domain
		pending  int
		retrying int
	}{
		{reducercontract.DomainSupplyChainImpact, 5845, 46},
		{reducercontract.DomainAdvisoryGroupProjection, 725, 982},
		{reducercontract.DomainWorkloadMaterialization, 248, 54},
		{reducercontract.DomainDeploymentMapping, 216, 0},
		{reducercontract.DomainDeployableUnitCorrelation, 1, 156},
		{reducercontract.DomainContainerImageIdentity, 150, 0},
		{reducercontract.DomainPlatformInfraMaterialization, 125, 0},
		{reducercontract.DomainEshuSearchDocument, 81, 0},
		{reducercontract.DomainCodeImportRepoEdge, 51, 0},
		{reducercontract.DomainAWSCloudRuntimeDrift, 9, 0},
		{reducercontract.DomainRationaleMaterialization, 6, 0},
		{reducercontract.DomainRuntimeDeclarationProjection, 6, 0},
		{reducercontract.DomainSubmodulePin, 6, 0},
		{reducercontract.DomainCodeownersOwnership, 5, 0},
		{reducercontract.DomainSecurityAlertReconciliation, 1, 0},
	}
	var rows []replay10862Row
	for _, m := range mix {
		for i := 0; i < m.pending; i++ {
			rows = append(rows, replay10862Row{domain: m.domain, status: "pending"})
		}
		for i := 0; i < m.retrying; i++ {
			rows = append(rows, replay10862Row{domain: m.domain, status: "retrying", attempts: 1})
		}
	}
	return rows
}

// replay10862Row is one waiting reducer row in the #10862 replay seed:
// the QA waiting-queue mix measured 2026-11-18 (read-only), per domain
// and status. Counts below are the measured per-domain pending/retrying
// split (total 8,713 waiting across the two samples; live drift vs the
// 8,671 total measured minutes earlier is recorded in the evidence note).
type replay10862Row struct {
	domain   reducercontract.Domain
	status   string
	attempts int
}

// replayBootstrapLogWriter routes slog lines to t.Log so isolated-schema
// PublicOnly skip warnings stay visible in test output.
type replayBootstrapLogWriter struct{ t testing.TB }

func (w replayBootstrapLogWriter) Write(p []byte) (int, error) {
	w.t.Helper()
	w.t.Log(strings.TrimRight(string(p), "\n"))
	return len(p), nil
}

// waitingWakeCountRows stubs the one-row (reopened, cleared) result of a
// #10876 waiting-wake statement for hermetic Ack/activation tests.
type waitingWakeCountRows struct {
	reopened, cleared int64
	done              bool
}

func (r *waitingWakeCountRows) Next() bool   { ok := !r.done; r.done = true; return ok }
func (r *waitingWakeCountRows) Err() error   { return nil }
func (r *waitingWakeCountRows) Close() error { return nil }
func (r *waitingWakeCountRows) Scan(dest ...any) error {
	*dest[0].(*int64) = r.reopened
	*dest[1].(*int64) = r.cleared
	return nil
}

// serverDeadlockCount reads the deadlocks Postgres detected in this database.
func serverDeadlockCount(t *testing.T, database *sql.DB) int64 {
	t.Helper()
	if _, err := database.Exec("SELECT pg_stat_clear_snapshot()"); err != nil {
		t.Fatalf("clear stats snapshot: %v", err)
	}
	var deadlocks int64
	if err := database.QueryRow(
		"SELECT deadlocks FROM pg_stat_database WHERE datname = current_database()",
	).Scan(&deadlocks); err != nil {
		t.Fatalf("read pg_stat_database.deadlocks: %v", err)
	}
	return deadlocks
}

// erroringRows yields no row and reports err from Err, the way pgx surfaces
// an error raised while the statement executes.
type erroringRows struct {
	queueFakeRows
	err error
}

func (r *erroringRows) Err() error { return r.err }

func newFailParkQueue(database db.ExecQueryer, owner string, clock *time.Time, domain reducercontract.Domain) ReducerQueue {
	q := NewReducerQueue(database, owner, time.Minute)
	q.ClaimDomain = domain
	q.RetryDelay = 30 * time.Second
	q.MaxAttempts = 3
	q.Now = func() time.Time { return *clock }
	return q
}

// runtimeNotReadyCause self-classifies as the service-catalog runtime
// readiness miss, parking through the narrowed same-scope producer row.
type runtimeNotReadyCause struct{}

func (runtimeNotReadyCause) Error() string   { return "service catalog runtime not ready" }
func (runtimeNotReadyCause) Retryable() bool { return true }
func (runtimeNotReadyCause) FailureClass() string {
	return servicecatalog.RuntimeNotReadyFailureClass
}

const (
	boundWaiterScope             = "scope-bw-waiter"
	boundWaiterGen               = "gen-bw-waiter"
	serviceCatalogFenceServiceID = "svc-checkout"
)

// Claim-benchmark and supersede-readiness helpers kept in this package for
// the leaf tests that share them; the benchmark and readiness tests that
// first defined them were restored to their legacy root paths by Wave
// 1A-L3 (#13538), where the root copies live.

const reducerClaimBenchmarkConflictScopeCount = 1_024

func reducerClaimBenchmarkScopeCount(depth int) int {
	if depth < reducerClaimBenchmarkConflictScopeCount {
		return depth
	}
	return reducerClaimBenchmarkConflictScopeCount
}

func reducerClaimBenchmarkDSN() string {
	if dsn := strings.TrimSpace(os.Getenv("ESHU_REDUCER_CLAIM_BENCH_DSN")); dsn != "" {
		return dsn
	}
	return strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
}

type reducerClaimBenchmarkConn struct {
	conn *sql.Conn
}

func (c reducerClaimBenchmarkConn) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return c.conn.ExecContext(ctx, query, args...)
}

func (c reducerClaimBenchmarkConn) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return c.conn.QueryContext(ctx, query, args...)
}

type reducerClaimBenchmarkExecCall struct {
	query string
	args  []any
}

type reducerClaimBenchmarkRecordingExecutor struct {
	calls []reducerClaimBenchmarkExecCall
}

func (r *reducerClaimBenchmarkRecordingExecutor) ExecContext(
	_ context.Context,
	query string,
	args ...any,
) (sql.Result, error) {
	r.calls = append(r.calls, reducerClaimBenchmarkExecCall{
		query: query,
		args:  append([]any(nil), args...),
	})
	return reducerClaimBenchmarkResult{}, nil
}

type reducerClaimBenchmarkResult struct{}

func (reducerClaimBenchmarkResult) LastInsertId() (int64, error) { return 0, nil }

func (reducerClaimBenchmarkResult) RowsAffected() (int64, error) { return 1, nil }

func createReducerClaimBenchmarkSchema(ctx context.Context, database db.Executor, schemaName string) error {
	if _, err := database.ExecContext(ctx, "CREATE SCHEMA "+schemaName); err != nil {
		return fmt.Errorf("create schema: %w", err)
	}
	if _, err := database.ExecContext(ctx, "SET search_path TO "+schemaName+", public"); err != nil {
		return fmt.Errorf("set search_path: %w", err)
	}
	if _, err := database.ExecContext(ctx, "SELECT pg_advisory_xact_lock(7260006809); CREATE EXTENSION IF NOT EXISTS pg_trgm WITH SCHEMA public"); err != nil {
		return fmt.Errorf("install pg_trgm: %w", err)
	}
	return applyReducerClaimBenchmarkSchema(ctx, database)
}

func applyReducerClaimBenchmarkSchema(ctx context.Context, database db.Executor) error {
	for _, stmt := range append(baselineStatementsForTest(),
		reducerClaimCapabilityColumnsSchemaSQL,
		pgshared.GraphProjectionPhaseStateSchemaSQL,
	) {
		if _, err := database.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("apply benchmark schema: %w", err)
		}
	}
	return nil
}

func analyzeReducerClaimBenchmarkTables(ctx context.Context, database db.Executor) error {
	for _, tableName := range []string{
		"ingestion_scopes",
		"scope_generations",
		"fact_work_items",
		"graph_projection_phase_state",
		"domain_readiness_gates",
	} {
		if _, err := database.ExecContext(ctx, "ANALYZE "+tableName); err != nil {
			return fmt.Errorf("analyze %s: %w", tableName, err)
		}
	}
	return nil
}

func resetReducerClaimBenchmarkWork(ctx context.Context, database db.Executor, workItemID string, now time.Time) error {
	_, err := database.ExecContext(ctx, `
UPDATE fact_work_items
SET status = 'pending',
    attempt_count = 0,
    lease_owner = NULL,
    claim_until = NULL,
    last_attempt_at = NULL,
    updated_at = $2
WHERE work_item_id = $1`, workItemID, now)
	if err != nil {
		return fmt.Errorf("reset benchmark work item: %w", err)
	}
	return nil
}

// insertReducerSupersedeReadinessPhaseState publishes the canonical_nodes_committed
// readiness phase for the cloud_resource_uid keyspace, matching the bounded
// readiness requirement rows aws_relationship_materialization depends on
// (reducer_queue_readiness_sql.go).
func insertReducerSupersedeReadinessPhaseState(
	t *testing.T, ctx context.Context, db *sql.DB, scopeID, acceptanceUnitID, generationID string,
) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO graph_projection_phase_state (
    scope_id, acceptance_unit_id, source_run_id, generation_id,
    keyspace, phase, committed_at, updated_at
) VALUES ($1, $2, $3, $3, 'cloud_resource_uid', 'canonical_nodes_committed', $4, $4)`,
		scopeID, acceptanceUnitID, generationID, time.Now().UTC()); err != nil {
		t.Fatalf("insert graph projection phase state for %q: %v", acceptanceUnitID, err)
	}
}

func reducerSupersedeReadinessDSN() string {
	if dsn := strings.TrimSpace(os.Getenv("ESHU_REDUCER_SUPERSEDE_READINESS_DSN")); dsn != "" {
		return dsn
	}
	return strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
}

func openReducerSupersedeReadinessDB(t *testing.T, ctx context.Context, dsn string) *sql.DB {
	t.Helper()
	db, _ := openReducerSupersedeReadinessDBWithSchema(t, ctx, dsn)
	return db
}

// openReducerSupersedeReadinessDBWithSchema creates the isolated throwaway
// schema and returns the owning handle plus the schema name. The name lets
// concurrency proofs open additional independent connections against the same
// schema (see openReducerFairnessClaimerDB), which is required to exercise
// real concurrent claim statements rather than serializing behind one pooled
// connection.
func openReducerSupersedeReadinessDBWithSchema(t *testing.T, ctx context.Context, dsn string) (*sql.DB, string) {
	t.Helper()
	schemaName := fmt.Sprintf("reducer_supersede_readiness_%d", time.Now().UnixNano())

	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	t.Cleanup(func() { _ = db.Close() })

	if _, err := db.ExecContext(ctx, "CREATE SCHEMA "+schemaName); err != nil {
		t.Fatalf("create supersede-readiness schema: %v", err)
	}
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), "DROP SCHEMA "+schemaName+" CASCADE")
	})
	if _, err := db.ExecContext(ctx, "SET search_path TO "+schemaName+", public"); err != nil {
		t.Fatalf("set search_path: %v", err)
	}
	if err := execBaselineForTest(ctx, db); err != nil {
		t.Fatalf("apply supersede-readiness schema: %v", err)
	}
	return db, schemaName
}

func insertReducerSupersedeReadinessScope(
	t *testing.T, ctx context.Context, db *sql.DB, scopeID, activeGenerationID string, now time.Time,
) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, parent_scope_id,
    collector_kind, partition_key, observed_at, ingested_at, status,
    active_generation_id, payload
) VALUES ($1, 'cloud', 'aws', $1, NULL, 'aws', $1, $2, $2, 'active', $3, '{}'::jsonb)`,
		scopeID, now, activeGenerationID); err != nil {
		t.Fatalf("insert supersede-readiness scope: %v", err)
	}
}

func insertReducerSupersedeReadinessGeneration(
	t *testing.T, ctx context.Context, db *sql.DB,
	generationID, scopeID string, ingestedAt time.Time, status string, activatedAt time.Time, supersededAt *time.Time,
) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, freshness_hint, observed_at,
    ingested_at, status, activated_at, superseded_at, payload
) VALUES ($1, $2, 'snapshot', $1, $3, $3, $4, $5, $6, '{}'::jsonb)`,
		generationID, scopeID, ingestedAt, status, activatedAt, supersededAt); err != nil {
		t.Fatalf("insert supersede-readiness generation %q: %v", generationID, err)
	}
}

// activateReducerSupersedeReadinessGeneration inserts a new generation for the
// scope, marks it active, and flips the previously-active generation to
// 'superseded' (satisfying scope_generations_active_scope_idx, which allows at
// most one active generation per scope) while keeping its earlier ingested_at
// so the supersede CTE's ordering predicate matches.
func activateReducerSupersedeReadinessGeneration(
	t *testing.T, ctx context.Context, db *sql.DB, scopeID, oldGenerationID, newGenerationID string, newIngestedAt time.Time,
) {
	t.Helper()
	// scope_generations_active_scope_idx allows at most one active generation
	// per scope, so the prior generation must flip to 'superseded' before the
	// new active row is inserted, and the scope's active_generation_id
	// pointer must move in the same statement ordering to avoid violating the
	// index at either step.
	if _, err := db.ExecContext(ctx, `
UPDATE scope_generations
SET status = 'superseded', superseded_at = $1
WHERE generation_id = $2`, newIngestedAt, oldGenerationID); err != nil {
		t.Fatalf("supersede prior generation %q: %v", oldGenerationID, err)
	}
	insertReducerSupersedeReadinessGeneration(t, ctx, db, newGenerationID, scopeID, newIngestedAt, "active", newIngestedAt, nil)
	if _, err := db.ExecContext(ctx, `
UPDATE ingestion_scopes
SET active_generation_id = $1
WHERE scope_id = $2`, newGenerationID, scopeID); err != nil {
		t.Fatalf("activate generation %q for scope %q: %v", newGenerationID, scopeID, err)
	}
}

type reducerSupersedeReadinessWorkItem struct {
	workItemID   string
	scopeID      string
	generationID string
	domain       string
	entityKey    string
	updatedAt    time.Time
}

func insertReducerSupersedeReadinessWorkItem(
	t *testing.T, ctx context.Context, db *sql.DB, item reducerSupersedeReadinessWorkItem,
) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, conflict_domain,
    conflict_key, status, attempt_count, payload, created_at, updated_at
) VALUES ($1::text, $2, $3, 'reducer', $4, 'scope', $2, 'pending', 0,
    jsonb_build_object('entity_key', $5::text, 'reason', 'supersede-readiness-proof', 'fact_id', $1::text, 'source_system', 'aws'),
    $6, $6)`,
		item.workItemID, item.scopeID, item.generationID, item.domain, item.entityKey, item.updatedAt); err != nil {
		t.Fatalf("insert supersede-readiness work item %q: %v", item.workItemID, err)
	}
}

func readReducerSupersedeReadinessWorkItemStatus(
	t *testing.T, ctx context.Context, db *sql.DB, workItemID string,
) (status string, failureClass string) {
	t.Helper()
	row := db.QueryRowContext(ctx, `
SELECT status, COALESCE(failure_class, '')
FROM fact_work_items
WHERE work_item_id = $1`, workItemID)
	if err := row.Scan(&status, &failureClass); err != nil {
		t.Fatalf("read work item %q status: %v", workItemID, err)
	}
	return status, failureClass
}
