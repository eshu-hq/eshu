// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package projector

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fixtures"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

var allEightFactRecordPartitions = []string{
	"code", "documentation", "cloud_infra", "identity_secrets",
	"kubernetes_runtime", "supply_chain", "operations", "reducer_derived",
}

// assertCounterPresentWithLabels fails the test unless the named Int64
// counter has at least one data point in `rm` AND that data point carries
// every expected label key=value pair. Distinguishes "series exists with
// value 0" from "series was never emitted" — counterTotal cannot, since it
// returns 0 in both cases.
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

func counterByOutcome(rm metricdata.ResourceMetrics, metricName, outcome string) int64 {
	var total int64
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != metricName {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				continue
			}
			for _, dp := range sum.DataPoints {
				if val, exists := dp.Attributes.Value("outcome"); exists && val.AsString() == outcome {
					total += dp.Value
				}
			}
		}
	}
	return total
}

// counterTotal sums every Int64 counter data point for the named metric in
// the collected ResourceMetrics. Used to assert per-test increments without
// resetting the reader between increments.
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

func durationPtr(d time.Duration) *time.Duration { return &d }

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
	// (reducerqueue.HeldWorkItemsQuery) with one row per colliding id, independent of FIFO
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
	if query == reducerqueue.HeldWorkItemsQuery {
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
	if query == reducerqueue.TerminalGenerationActiveWaitKeysQuery {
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
		if query == reducerqueue.WaitingSatisfiedQuery {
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

// flushProofSessionStats makes each session publish its pending statistics,
// including a deadlock it detected, before the counter is read.
// flushProofSessionStats makes each session publish its pending statistics,
// including a deadlock it detected, before the counter is read.
func flushProofSessionStats(ctx context.Context, t *testing.T, sessions ...*sql.DB) {
	t.Helper()
	for _, session := range sessions {
		if _, err := session.ExecContext(ctx, "SELECT pg_stat_force_next_flush()"); err != nil {
			t.Fatalf("force stats flush: %v", err)
		}
		if _, err := session.ExecContext(ctx, "SELECT 1"); err != nil {
			t.Fatalf("flush stats: %v", err)
		}
	}
}

// generationLivenessProofSchemaSQL creates the minimal table set needed by the
// liveness SQL queries. The full production schema lives in schema.go and
// shared_intents.go; this minimal version covers exactly the columns referenced
// by the two liveness queries and the CountActiveGenerationsByAge query.
// generationLivenessProofSchemaSQL creates the minimal table set needed by the
// liveness SQL queries. The full production schema lives in schema.go and
// shared_intents.go; this minimal version covers exactly the columns referenced
// by the two liveness queries and the CountActiveGenerationsByAge query.
const generationLivenessProofSchemaSQL = `
CREATE TABLE ingestion_scopes (
    scope_id            TEXT PRIMARY KEY,
    scope_kind          TEXT NOT NULL,
    source_system       TEXT NOT NULL,
    source_key          TEXT NOT NULL,
    parent_scope_id     TEXT NULL,
    collector_kind      TEXT NOT NULL,
    partition_key       TEXT NOT NULL,
    observed_at         TIMESTAMPTZ NOT NULL,
    ingested_at         TIMESTAMPTZ NOT NULL,
    status              TEXT NOT NULL,
    active_generation_id TEXT NULL,
    payload             JSONB NOT NULL DEFAULT '{}'::jsonb
);

-- migration 130 (#7115): the projector claim joins, locks and bumps a fence
-- row per scope; the trigger creates it for every inserted scope.
CREATE TABLE projector_scope_claim_fences (
    scope_id TEXT PRIMARY KEY REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE,
    fence BIGINT NOT NULL DEFAULT 0
);
CREATE FUNCTION projector_scope_claim_fences_on_scope_insert() RETURNS trigger AS $$
BEGIN
    INSERT INTO projector_scope_claim_fences (scope_id, fence) VALUES (NEW.scope_id, 0)
    ON CONFLICT (scope_id) DO NOTHING;
    RETURN NULL;
END $$ LANGUAGE plpgsql;
CREATE TRIGGER projector_scope_claim_fences_on_scope_insert
AFTER INSERT ON ingestion_scopes
FOR EACH ROW EXECUTE FUNCTION projector_scope_claim_fences_on_scope_insert();

CREATE TABLE scope_generations (
    generation_id   TEXT PRIMARY KEY,
    scope_id        TEXT NOT NULL REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE,
    trigger_kind    TEXT NOT NULL,
    freshness_hint  TEXT NULL,
    source_commit_sha TEXT NULL,
    is_delta        BOOLEAN NOT NULL DEFAULT false,
    observed_at     TIMESTAMPTZ NOT NULL,
    ingested_at     TIMESTAMPTZ NOT NULL,
    status          TEXT NOT NULL,
    activated_at    TIMESTAMPTZ NULL,
    superseded_at   TIMESTAMPTZ NULL,
    payload         JSONB NOT NULL DEFAULT '{}'::jsonb,
    -- migration 148 (#7319)
    delta_baseline_commit_sha TEXT NULL,
    delta_union_base_commit_sha TEXT NULL,
    -- migration 149 (#7389)
    projection_write_started_at TIMESTAMPTZ NULL,
    -- migration 404 (#11938)
    committed_lsn PG_LSN NULL
);

CREATE TABLE fact_work_items (
    work_item_id    TEXT PRIMARY KEY,
    scope_id        TEXT NOT NULL REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE,
    generation_id   TEXT NOT NULL REFERENCES scope_generations(generation_id) ON DELETE CASCADE,
    stage           TEXT NOT NULL,
    domain          TEXT NOT NULL,
    conflict_domain TEXT NOT NULL DEFAULT 'scope',
    conflict_key    TEXT NULL,
    status          TEXT NOT NULL,
    attempt_count   INTEGER NOT NULL DEFAULT 0,
    -- migration 325 (#10671): the admission-wait counter Fail retries
    -- against instead of the shared projection attempt budget.
    admission_wait_attempts BIGINT NOT NULL DEFAULT 0,
    -- migration 333 (#10882): the source-paced wait counter.
    source_paced_waits BIGINT NOT NULL DEFAULT 0,
    -- migration 334 (#11182): the replay baseline Fail subtracts from the
    -- projection attempt budget.
    replay_attempt_baseline BIGINT NOT NULL DEFAULT 0,
    -- migration 093 / #11159: ReplayRetryAllowanceAssignments clears the flag
    -- when moving a dead_letter back to pending.
    cross_scope_replay_required BOOLEAN NOT NULL DEFAULT FALSE,
    lease_owner     TEXT NULL,
    claim_until     TIMESTAMPTZ NULL,
    visible_at      TIMESTAMPTZ NULL,
    last_attempt_at TIMESTAMPTZ NULL,
    next_attempt_at TIMESTAMPTZ NULL,
    failure_class   TEXT NULL,
    failure_message TEXT NULL,
    failure_details TEXT NULL,
    payload         JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at      TIMESTAMPTZ NOT NULL,
    updated_at      TIMESTAMPTZ NOT NULL,
    reopened_at     TIMESTAMPTZ NULL
);

CREATE TABLE shared_projection_intents (
    intent_id         TEXT PRIMARY KEY,
    projection_domain TEXT NOT NULL,
    partition_key     TEXT NOT NULL,
    scope_id          TEXT NOT NULL DEFAULT '',
    acceptance_unit_id TEXT NOT NULL DEFAULT '',
    repository_id     TEXT NOT NULL,
    source_run_id     TEXT NOT NULL,
    generation_id     TEXT NOT NULL,
    partition_hash    NUMERIC(20, 0) NULL,
    payload           JSONB NOT NULL,
    created_at        TIMESTAMPTZ NOT NULL,
    completed_at      TIMESTAMPTZ NULL,
    reopened_at       TIMESTAMPTZ NULL
);

CREATE TABLE graph_projection_phase_state (
    scope_id TEXT NOT NULL REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE,
    acceptance_unit_id TEXT NOT NULL, source_run_id TEXT NOT NULL,
    generation_id TEXT NOT NULL REFERENCES scope_generations(generation_id) ON DELETE CASCADE,
    keyspace TEXT NOT NULL, phase TEXT NOT NULL,
    committed_at TIMESTAMPTZ NOT NULL, updated_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (scope_id, acceptance_unit_id, source_run_id, generation_id, keyspace, phase)
);
`

func linkAccuracyDigest(lines []string) string {
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return hex.EncodeToString(sum[:])
}

func linkAccuracyLines(t *testing.T, ctx context.Context, database *sql.DB, query string, args ...any) []string {
	t.Helper()
	rows, err := database.QueryContext(ctx, query, args...)
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan: %v", err)
		}
		out = append(out, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows: %v", err)
	}
	return out
}

// linkAccuracyMismatches compares one link (prior -> current) of scopeID with
// the oracles and returns the mismatches it found.
// linkAccuracyMismatches compares one link (prior -> current) of scopeID with
// the oracles and returns the mismatches it found.
func linkAccuracyMismatches(t *testing.T, ctx context.Context, database *sql.DB, scopeID, prior, current string) []string {
	t.Helper()
	var mismatches []string
	stateLines := linkAccuracyLines(t, ctx, database, `
SELECT fact_category || '|' || stable_fact_key || '|' || fact_kind || '|' || encode(state, 'hex')
FROM changed_since_key_state WHERE scope_id = $1 ORDER BY 1`, scopeID)
	aggregateLines := linkAccuracyLines(t, ctx, database, `
SELECT cat || '|' || stable_fact_key || '|' || MIN(fact_kind) || '|'
       || encode(sha256(decode(array_to_string(array_agg(encode(h, 'hex') ORDER BY h), ''), 'hex')), 'hex')
FROM (
    SELECT CASE fact_kind WHEN 'file' THEN 'files' WHEN 'content_entity' THEN 'content_entities' ELSE 'facts' END AS cat,
           stable_fact_key, fact_kind,
           sha256(convert_to((`+pgshared.ChangedSincePayloadDigestInput+`)::text, 'UTF8')) AS h
    FROM fact_records
    WHERE scope_id = $1 AND generation_id = $2 AND is_tombstone = FALSE AND `+pgshared.ChangedSinceExcludeReducerDerivedKinds+`
) AS rows
GROUP BY cat, stable_fact_key
ORDER BY 1`, scopeID, current)
	if linkAccuracyDigest(stateLines) != linkAccuracyDigest(aggregateLines) {
		mismatches = append(mismatches, fmt.Sprintf("state at %s: %v, aggregate: %v", current, stateLines, aggregateLines))
	}
	if prior == "" {
		return mismatches
	}
	oracle := linkAccuracyLines(t, ctx, database, pgshared.ChangedSinceClassificationCTEs+`
SELECT fact_category || '|' || stable_fact_key || '|' || classification || '|' || fact_kind
FROM classified WHERE classification <> 'unchanged' ORDER BY 1`, scopeID, prior, current)
	deltas := linkAccuracyLines(t, ctx, database, `
SELECT fact_category || '|' || stable_fact_key || '|' || classification || '|' || COALESCE(current_fact_kind, prior_fact_kind)
FROM changed_since_link_deltas
WHERE scope_id = $1 AND generation_id = $2 AND prior_generation_id = $3
  AND classification NOT IN ('unchanged', 'dropped')
ORDER BY 1`, scopeID, current, prior)
	if linkAccuracyDigest(oracle) != linkAccuracyDigest(deltas) {
		mismatches = append(mismatches, fmt.Sprintf("deltas %s->%s: %v, oracle: %v", prior, current, deltas, oracle))
	}
	oracleUnchanged := linkAccuracyLines(t, ctx, database, pgshared.ChangedSinceClassificationCTEs+`
SELECT fact_category || '=' || count(*) FROM classified WHERE classification = 'unchanged'
GROUP BY fact_category ORDER BY 1`, scopeID, prior, current)
	linkUnchanged := linkAccuracyLines(t, ctx, database, `
SELECT category || '=' || keys - changed FROM (
    SELECT c.category, c.keys,
           COALESCE((SELECT sum(key_count) FROM changed_since_link_bucket_counts AS b
                     WHERE b.scope_id = $1 AND b.generation_id = $2 AND b.prior_generation_id = $3
                       AND b.fact_category = c.category AND b.classification IN ('added', 'updated')), 0) AS changed
    FROM changed_since_links AS l,
         LATERAL (VALUES ('content_entities', l.content_entities_keys), ('facts', l.facts_keys), ('files', l.files_keys))
             AS c(category, keys)
    WHERE l.scope_id = $1 AND l.generation_id = $2 AND l.prior_generation_id = $3
) AS counted WHERE keys - changed > 0 ORDER BY 1`, scopeID, current, prior)
	if linkAccuracyDigest(oracleUnchanged) != linkAccuracyDigest(linkUnchanged) {
		mismatches = append(mismatches, fmt.Sprintf("unchanged %s->%s: %v, oracle: %v", prior, current, linkUnchanged, oracleUnchanged))
	}
	return mismatches
}

// newEnqueueInstruments builds a real telemetry.Instruments backed by an
// sdkmetric ManualReader so tests can assert counter advances without
// touching the global meter provider. Mirrors the same idiom in
// go/internal/reducer/tfconfigstate/terraform_config_state_drift_test.go; the helpers
// are duplicated locally because test helpers cannot cross package
// boundaries.
// newEnqueueInstruments builds a real telemetry.Instruments backed by an
// sdkmetric ManualReader so tests can assert counter advances without
// touching the global meter provider. Mirrors the same idiom in
// go/internal/reducer/tfconfigstate/terraform_config_state_drift_test.go; the helpers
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

// openDisposablePublicBootstrapCloneDB is openDisposablePublicBootstrapDB for
// callers whose apply is exactly one of the pinned flavours: it clones the
// process template for that flavour instead of applying the bootstrap again.
// Skip semantics match the wrapped helper: an empty dsn skips with
// skipMessage, and an opt-in other than "1" skips without failing.
//
// The returned context carries timeout like OpenDisposableBootstrapDatabase's:
// callers keep their deadline behavior unchanged when they switch.
// openDisposablePublicBootstrapCloneDB is openDisposablePublicBootstrapDB for
// callers whose apply is exactly one of the pinned flavours: it clones the
// process template for that flavour instead of applying the bootstrap again.
// Skip semantics match the wrapped helper: an empty dsn skips with
// skipMessage, and an opt-in other than "1" skips without failing.
//
// The returned context carries timeout like OpenDisposableBootstrapDatabase's:
// callers keep their deadline behavior unchanged when they switch.
func openDisposablePublicBootstrapCloneDB(
	t *testing.T,
	dsn, optIn, skipMessage string,
	flavour string,
	timeout time.Duration,
	apply func(context.Context, *sql.DB) error,
) (context.Context, *sql.DB) {
	t.Helper()
	if dsn == "" {
		t.Skip(skipMessage)
	}
	if optIn != "1" {
		t.Skip("set the family disposable opt-in to 1 to run this proof on a disposable PostgreSQL database (absent opt-in skips, never fails)")
	}
	template := postgresproof.OpenBootstrapTemplate(t, dsn, optIn, timeout, flavour, apply)
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	t.Cleanup(cancel)
	db, cleanup, err := postgresproof.CloneBootstrapTemplate(ctx, dsn, optIn, template)
	if err != nil {
		t.Fatalf("clone bootstrap template database: %v", err)
	}
	t.Cleanup(cleanup)
	return ctx, db
}

// openLivenessProofDB opens a Postgres connection for a generation liveness
// integration proof run and returns the open *sql.DB. The connection is closed
// via t.Cleanup when the test finishes. It is single-threaded (MaxOpenConns=1)
// to avoid cross-connection search_path confusion during proof runs.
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

// openSessionOnProofSchema opens a one-connection pool on control's
// database with control's search_path, so a second session sees the same
// fixture. Control may sit on a disposable database (the admin DSN names a
// different database) or on an isolated schema of the DSN's own database;
// proofTargetDSN covers both by retargeting at control's current database.
func openSessionOnProofSchema(ctx context.Context, t *testing.T, control *sql.DB, dsn string) *sql.DB {
	t.Helper()
	var searchPath string
	if err := control.QueryRowContext(ctx, "SHOW search_path").Scan(&searchPath); err != nil {
		t.Fatalf("read proof search_path: %v", err)
	}
	session := openLivenessProofDB(t, proofTargetDSN(ctx, t, control, dsn))
	if _, err := session.ExecContext(ctx, "SET search_path TO "+searchPath); err != nil {
		t.Fatalf("set session search_path: %v", err)
	}
	return session
}

// pfInsertWork inserts one work row on generationID with seed s.
// pfInsertWork inserts one work row on generationID with seed s.
func pfInsertWork(t *testing.T, database *sql.DB, workItemID, scopeID, generationID, stage string, s pfSeed) {
	t.Helper()
	var owner, until any
	if s.leaseOwner != "" {
		owner = s.leaseOwner
	}
	if s.claimUntil != nil {
		until = time.Now().UTC().Add(*s.claimUntil)
	}
	domain := "source_local"
	if stage == "reducer" {
		domain = "zz_probe_domain"
	}
	if _, err := database.Exec(`
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, status, attempt_count,
    lease_owner, claim_until, visible_at, last_attempt_at,
    failure_class, failure_message, failure_details, payload, created_at, updated_at
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, '{}'::jsonb, $15, $16)`,
		workItemID, scopeID, generationID, stage, domain, s.status, s.attempts,
		owner, until, pfCreatedAt, pfLastAttemptAt,
		s.class, s.message, s.details, pfCreatedAt, pfUpdatedAt); err != nil {
		t.Fatalf("seed work %s: %v", workItemID, err)
	}
}

func pfRead(t *testing.T, database *sql.DB, workItemID string) pfRow {
	t.Helper()
	var r pfRow
	var raw sql.NullString
	if err := database.QueryRow(`
SELECT status, failure_class, failure_message, failure_details, attempt_count,
       last_attempt_at, created_at, updated_at, lease_owner, claim_until::text
FROM fact_work_items WHERE work_item_id = $1`, workItemID).Scan(
		&r.status, &r.class, &r.message, &raw, &r.attempts,
		&r.lastAttempt, &r.created, &r.updated, &r.leaseOwner, &r.claimUntil); err != nil {
		t.Fatalf("read work %s: %v", workItemID, err)
	}
	r.raw = raw.String
	if raw.Valid {
		if err := json.Unmarshal([]byte(raw.String), &r.details); err != nil {
			t.Fatalf("work %s failure_details %q is not a JSON object: %v", workItemID, raw.String, err)
		}
	}
	return r
}

// pfSeed is one old work row: its status, failure fields (nil is NULL) and
// lease. claimUntil is relative to now; nil leaves the row unleased.
// pfSeed is one old work row: its status, failure fields (nil is NULL) and
// lease. claimUntil is relative to now; nil leaves the row unleased.
type pfSeed struct {
	status                  string
	class, message, details *string
	attempts                int
	leaseOwner              string
	claimUntil              *time.Duration
}

// pfSeedScope inserts a scope with an older generation and a newer one. The
// newer generation is the scope's active pointer when its status is active.
// pfSeedScope inserts a scope with an older generation and a newer one. The
// newer generation is the scope's active pointer when its status is active.
func pfSeedScope(t *testing.T, database *sql.DB, scopeID, oldStatus, newStatus string) {
	t.Helper()
	seedClaimMaintenanceScopes(t, database, scopeID)
	for _, g := range []struct{ suffix, status, age string }{
		{"-gen-old", oldStatus, "2 hours"}, {"-gen-new", newStatus, "1 hour"},
	} {
		if _, err := database.Exec(`
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status,
                               activated_at, superseded_at)
VALUES ($1 || $2, $1, 'push', now() - $3::interval, now() - $3::interval, $4,
        CASE WHEN $4 IN ('active', 'superseded') THEN now() - $3::interval END,
        CASE WHEN $4 = 'superseded' THEN now() - interval '30 minutes' END)`,
			scopeID, g.suffix, g.age, g.status); err != nil {
			t.Fatalf("seed generation %s%s: %v", scopeID, g.suffix, err)
		}
	}
	if newStatus == "active" {
		if _, err := database.Exec(`UPDATE ingestion_scopes SET active_generation_id = $1 || '-gen-new' WHERE scope_id = $1`, scopeID); err != nil {
			t.Fatalf("seed active pointer %s: %v", scopeID, err)
		}
	}
}

func pfStr(s string) *string { return &s }

// pfWithLease returns s as a leased row: the owner and a lease relative to now.
// pfWithLease returns s as a leased row: the owner and a lease relative to now.
func pfWithLease(s pfSeed, status, owner string, until time.Duration) pfSeed {
	s.status, s.leaseOwner, s.claimUntil = status, owner, &until
	return s
}

// proofDatabaseDeadlocks reads the database's deadlock counter on a fresh
// statistics snapshot.
// proofDatabaseDeadlocks reads the database's deadlock counter on a fresh
// statistics snapshot.
func proofDatabaseDeadlocks(ctx context.Context, t *testing.T, database *sql.DB) int64 {
	t.Helper()
	if _, err := database.ExecContext(ctx, "SELECT pg_stat_clear_snapshot()"); err != nil {
		t.Fatalf("clear stats snapshot: %v", err)
	}
	var deadlocks int64
	if err := database.QueryRowContext(ctx,
		"SELECT deadlocks FROM pg_stat_database WHERE datname = current_database()").Scan(&deadlocks); err != nil {
		t.Fatalf("read pg_stat_database.deadlocks: %v", err)
	}
	return deadlocks
}

type proofResult struct{}

func (proofResult) LastInsertId() (int64, error) { return 0, nil }
func (proofResult) RowsAffected() (int64, error) { return 1, nil }

// provisionLivenessSchema creates a fresh proof schema, sets the search_path on
// the connection, creates the minimal table set, and applies seedSQL when it is
// non-empty. The schema is dropped via t.Cleanup when the test finishes.
//
// Each subtest that needs full isolation must call this independently so that
// RecoverWedgedGenerations sweeps run against a pristine fixture and cannot
// observe side-effects from sibling subtests.
// provisionLivenessSchema creates a fresh proof schema, sets the search_path on
// the connection, creates the minimal table set, and applies seedSQL when it is
// non-empty. The schema is dropped via t.Cleanup when the test finishes.
//
// Each subtest that needs full isolation must call this independently so that
// RecoverWedgedGenerations sweeps run against a pristine fixture and cannot
// observe side-effects from sibling subtests.
func provisionLivenessSchema(t *testing.T, db *sql.DB, seedSQL string) {
	t.Helper()
	ctx := context.Background()
	schemaName := fmt.Sprintf("liveness_proof_%d", time.Now().UnixNano())
	if _, err := db.ExecContext(ctx, "CREATE SCHEMA "+schemaName); err != nil {
		t.Fatalf("create proof schema: %v", err)
	}
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), "DROP SCHEMA "+schemaName+" CASCADE")
	})
	if _, err := db.ExecContext(ctx, "SET search_path TO "+schemaName); err != nil {
		t.Fatalf("set search_path: %v", err)
	}
	if err := execBaselineForTest(ctx, db); err != nil {
		t.Fatalf("apply baseline: %v", err)
	}
	if seedSQL != "" {
		if _, err := db.ExecContext(ctx, seedSQL); err != nil {
			t.Fatalf("seed proof data: %v", err)
		}
	}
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
// Err returns the staged iteration error, mirroring a driver error that
// surfaces only after some rows streamed (err, by contrast, fails the
// QueryContext call itself in the fake queryers).
func (r *queueFakeRows) Err() error { return r.rowErr }

func (r *queueFakeRows) Close() error { return nil }

// readWriteMarkerInterleaveState is "generation status,marker set,work status".
// readWriteMarkerInterleaveState is "generation status,marker set,work status".
const readWriteMarkerInterleaveState = `
SELECT generation.status || ',' || (generation.projection_write_started_at IS NOT NULL)::text
       || ',' || work.status
FROM scope_generations AS generation
JOIN fact_work_items AS work ON work.generation_id = generation.generation_id
WHERE generation.generation_id = 'gen-il'
`

func seedLinkAccuracyScope(t *testing.T, ctx context.Context, database *sql.DB, scopeID string) {
	t.Helper()
	epoch := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	mustExec := func(query string, args ...any) {
		t.Helper()
		if _, err := database.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	mustExec(`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind,
        partition_key, observed_at, ingested_at, status) VALUES ($1, 'repository', 'git', $1, 'git', $1, $2, $2, 'active')`,
		scopeID, epoch)
	for gi, facts := range linkAccuracyGenerations() {
		generationID := fmt.Sprintf("%s-g%d", scopeID, gi)
		mustExec(`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, is_delta, observed_at,
            ingested_at, status, activated_at) VALUES ($1, $2, 'snapshot', FALSE, $3, $3, 'superseded', $3)`,
			generationID, scopeID, epoch.Add(time.Duration(gi)*time.Hour))
		for fi, f := range facts {
			var uri any
			if f.uri != "" {
				uri = f.uri
			}
			payload := f.payload
			if payload == "" {
				payload = "{}"
			}
			mustExec(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key,
                source_system, source_fact_key, source_uri, observed_at, ingested_at, is_tombstone, payload)
                VALUES ($1, $2, $3, $4, fact_domain_family($4), $5, 'git', $5, $6, $7, $7, $8, $9::jsonb)`,
				fmt.Sprintf("%s/%d", generationID, fi), scopeID, generationID, f.kind, f.key, uri, epoch, f.tombstone, payload)
		}
	}
}

func sortedCounts(prefix string, counts map[string]int) []string {
	lines := make([]string, 0, len(counts))
	for key, count := range counts {
		lines = append(lines, fmt.Sprintf("%s %s : %d", prefix, key, count))
	}
	sort.Strings(lines)
	return lines
}

// splitTopLevelCommas splits s at commas outside parentheses and
// single-quoted literals.
// splitTopLevelCommas splits s at commas outside parentheses and
// single-quoted literals.
func splitTopLevelCommas(s string) []string {
	var parts []string
	depth, inQuote, start := 0, false, 0
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case inQuote:
			inQuote = c != '\''
		case c == '\'':
			inQuote = true
		case c == '(':
			depth++
		case c == ')':
			depth--
		case c == ',' && depth == 0:
			parts = append(parts, s[start:i])
			start = i + 1
		}
	}
	return append(parts, s[start:])
}

func sqlStateLabel(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code
	}
	return "ERR:" + err.Error()
}

// supersessionProofDSN returns the disposable proof database DSN the projector
// supersession live tests share, or skips the test when it is unset.
// supersessionProofDSN returns the disposable proof database DSN the projector
// supersession live tests share, or skips the test when it is unset.
func supersessionProofDSN(t *testing.T) string {
	t.Helper()
	dsn := os.Getenv("ESHU_PROJECTOR_SUPERSESSION_PROOF_DSN")
	if dsn == "" {
		t.Skip("set ESHU_PROJECTOR_SUPERSESSION_PROOF_DSN to a disposable Postgres database")
	}
	return dsn
}

// writeMarkerInterleaveSeed is the #7389 interleave fixture on top of
// heartbeatProofDB's scope-hb and its active gen-pub: gen-il is the running
// generation under test and gen-il-newer is the newer pending generation that
// makes the heartbeat want to supersede it.
// writeMarkerInterleaveSeed is the #7389 interleave fixture on top of
// heartbeatProofDB's scope-hb and its active gen-pub: gen-il is the running
// generation under test and gen-il-newer is the newer pending generation that
// makes the heartbeat want to supersede it.
const writeMarkerInterleaveSeed = `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, observed_at, ingested_at, status
) VALUES ('gen-il', 'scope-hb', 'push', now() - interval '30 minutes',
          now() - interval '30 minutes', 'pending'),
         ('gen-il-newer', 'scope-hb', 'push', now() - interval '20 minutes',
          now() - interval '20 minutes', 'pending');
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, status,
    attempt_count, lease_owner, claim_until, visible_at, payload,
    created_at, updated_at
) VALUES ('projector_scope-hb_gen-il', 'scope-hb', 'gen-il', 'projector',
          'source_local', 'running', 1, 'proof-worker',
          now() + interval '1 hour', now(), '{}'::jsonb, now(), now());
`

// fakeAcceptedFactIDRows extracts the fact_id ($1 of every pgshared.ColumnsPerFactRow
// argument group) from a fact-batch RETURNING query's args, simulating "every
// row accepted" for fakes that do not track fencing_token state.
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

type fakeResult struct{}

func (fakeResult) LastInsertId() (int64, error) { return 0, nil }

func (fakeResult) RowsAffected() (int64, error) { return 1, nil }

// isTerraformRemoteStateReaderScan reports whether query is the tfstate
// terraform_remote_state reader scan both deferred maintenance passes run
// (issue #12701), matched on its load-bearing containment predicate. The
// shared root fakes answer it with no rows, independent of their FIFO order:
// their fixtures carry no remote-state data source. Remote-state behavior is
// proven in the backfill, targeted, and tfstate packages and on live
// PostgreSQL.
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

func linkAccuracyGenerations() [][]linkAccuracyFact {
	g0 := []linkAccuracyFact{
		{kind: "file", key: "file:a.go", payload: `{"sha":"1"}`, uri: "a.go"},
		{kind: "file", key: "file:b.go", payload: `{"sha":"1"}`, uri: "b.go"},
		{kind: "file", key: "file:gone.go", payload: `{"sha":"1"}`, uri: "gone.go"},
		{kind: "file", key: "file:dropped.go", payload: `{"sha":"1"}`, uri: "dropped.go"},
		{kind: "content_entity", key: "ent:a.F", payload: `{"n":"F","indexed_at":"t0"}`, uri: "a.go"},
		{kind: "content_entity", key: "ent:b.G", payload: `{"n":"G","indexed_at":"t0"}`, uri: "b.go"},
		{kind: "content_entity", key: "ent:dup", payload: `{"v":1,"indexed_at":"t0"}`, uri: "a.go"},
		{kind: "content_entity", key: "ent:dup", payload: `{"v":2,"indexed_at":"t0"}`, uri: "a.go"},
		{kind: "content_entity", key: "ent:scalar", payload: `5`, uri: "a.go"},
		{kind: "repository", key: "repo", payload: `{"n":"r"}`},
		{kind: "codeowners.ownership", key: "kindchange", payload: `{"x":1}`},
		{kind: "reducer_workload_identity", key: "reducer_only", payload: `{"x":1}`},
	}
	g1 := []linkAccuracyFact{
		{kind: "file", key: "file:a.go", payload: `{"sha":"2"}`, uri: "a.go"},
		{kind: "file", key: "file:b.go", payload: `{"sha":"1"}`, uri: "b.go"},
		{kind: "file", key: "file:gone.go", tombstone: true, uri: "gone.go"},
		{kind: "file", key: "file:new.go", payload: `{"sha":"1"}`, uri: "new.go"},
		{kind: "file", key: "file:never.go", tombstone: true, uri: "never.go"},
		{kind: "content_entity", key: "ent:a.F", payload: `{"n":"F","indexed_at":"t1"}`, uri: "a.go"},
		{kind: "content_entity", key: "ent:b.G", payload: `{"n":"G2","indexed_at":"t1"}`, uri: "b.go"},
		{kind: "content_entity", key: "ent:dup", payload: `{"v":1,"indexed_at":"t1"}`, uri: "a.go"},
		{kind: "content_entity", key: "ent:dup", payload: `{"v":3,"indexed_at":"t1"}`, uri: "a.go"},
		{kind: "content_entity", key: "ent:scalar", payload: `5`, uri: "a.go"},
		{kind: "repository", key: "repo", payload: `{"n":"r"}`},
		{kind: "submodule.pin", key: "kindchange", payload: `{"x":1}`},
		{kind: "reducer_workload_identity", key: "reducer_only", payload: `{"x":2}`},
	}
	g2 := []linkAccuracyFact{
		{kind: "file", key: "file:a.go", payload: `{"sha":"2"}`, uri: "a.go"},
		{kind: "file", key: "file:a.go", tombstone: true, uri: "a.go"},
		{kind: "file", key: "file:b.go", payload: `{"sha":"3"}`, uri: "b.go"},
		{kind: "file", key: "file:new.go", payload: `{"sha":"1"}`, uri: "new.go"},
		{kind: "file", key: "file:gone.go", payload: `{"sha":"back"}`, uri: "gone.go"},
		{kind: "content_entity", key: "ent:a.F", payload: `{"n":"F","indexed_at":"t2"}`, uri: "a.go"},
		{kind: "content_entity", key: "ent:dup", payload: `{"v":1,"indexed_at":"t2"}`, uri: "a.go"},
		{kind: "content_entity", key: "ent:dup", payload: `{"v":1,"indexed_at":"t2"}`, uri: "a.go"},
		{kind: "content_entity", key: "ent:dup", payload: `{"v":3,"indexed_at":"t2"}`, uri: "a.go"},
		{kind: "content_entity", key: "ent:scalar", payload: `6`, uri: "a.go"},
		{kind: "repository", key: "repo", payload: `{"n":"r"}`},
		{kind: "submodule.pin", key: "kindchange", payload: `{"x":1}`},
	}
	return [][]linkAccuracyFact{g0, g1, g2}
}

// newFakeQueryCall records query and args, moving a leading pgx.QueryExecMode
// argument into execMode the way the pgx stdlib driver consumes it.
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

// pfRow is a work row as the supersede left it.
// pfRow is a work row as the supersede left it.
type pfRow struct {
	status, raw                   string
	class, message                sql.NullString
	details                       map[string]any
	attempts                      int
	lastAttempt, created, updated time.Time
	leaseOwner, claimUntil        sql.NullString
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

// isTerraformStateAdminQuery flags the optional tfstate admin status queries
// so existing fake queryers in this package can return empty rows for runtimes
// whose fixtures do not exercise tfstate evidence.
// isTerraformStateAdminQuery flags the optional tfstate admin status queries
// so existing fake queryers in this package can return empty rows for runtimes
// whose fixtures do not exercise tfstate evidence.
func isTerraformStateAdminQuery(query string) bool {
	return strings.Contains(query, "FROM ranked_generations") ||
		strings.Contains(query, "FROM warning_rows")
}

// linkAccuracyFact is one fact_records row of the G1 fixture.
// linkAccuracyFact is one fact_records row of the G1 fixture.
type linkAccuracyFact struct {
	kind, key, payload, uri string
	tombstone               bool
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

var (
	pfCreatedAt      = time.Now().UTC().Add(-3 * time.Hour).Truncate(time.Microsecond)
	pfLastAttemptAt  = time.Now().UTC().Add(-95 * time.Minute).Truncate(time.Microsecond)
	pfUpdatedAt      = time.Now().UTC().Add(-90 * time.Minute).Truncate(time.Microsecond)
	pfProjectorClass = "projector_superseded_by_newer_generation"
)

// openReducerFairnessDBWithSchema bootstraps a fresh disposable database on
// the public schema and returns the owning handle plus a DSN targeting that
// database, so concurrency proofs can open additional independent
// connections against the SAME database (see openReducerFairnessClaimerDB),
// which is required to exercise real concurrent claim statements rather
// than serializing behind one pooled connection.
//
// Database-level isolation (not an isolated schema): the lane's 241a/241b
// authority migrations are public-only, so ApplyBootstrapWithOptions skips
// them on an isolated schema and the later 242a definition then fails with
// a missing eshu_security schema. A fresh database keeps the full install
// and stays private to the proof.
//
// The layout derives from applyQueueTestBootstrap (#6680):
// the previous hand-picked definition list silently fell behind the
// production schema on every migration a claim or Ack path depended on
// (provenance_edge_identity_upgrade_required, projector_scope_claim_fences,
// delta_baseline_commit_sha, ...).
// TestReducerFairnessIsolatedSchemaDerivesFromBootstrap guards the
// derivation against the same production bootstrap.
func openReducerFairnessDBWithSchema(t *testing.T, ctx context.Context, dsn string) (*sql.DB, string) {
	t.Helper()
	admin, err := postgresproof.WithDatabase(dsn, "postgres")
	if err != nil {
		t.Fatalf("retarget fairness proof DSN: %v", err)
	}
	// Clones the process template (#10148 PR-A) instead of bootstrapping again.
	template := postgresproof.OpenBootstrapTemplate(t, admin,
		reducerFairnessProofOptIn(t, dsn), 5*time.Minute,
		postgresproof.FlavourPublicWithoutContentSearchIndexes,
		func(ctx context.Context, database *sql.DB) error {
			return applyQueueTestBootstrap(ctx, pgshared.SQLDB{DB: database})
		})
	_, database := postgresproof.OpenBootstrapTemplateClone(t, admin,
		reducerFairnessProofOptIn(t, dsn), 5*time.Minute, template)
	target, err := postgresproof.WithDatabase(admin, currentProofDatabase(ctx, t, database))
	if err != nil {
		t.Fatalf("target fairness proof database: %v", err)
	}
	return database, target
}

func openReducerFairnessDB(t *testing.T, ctx context.Context, dsn string) *sql.DB {
	t.Helper()
	db, _ := openReducerFairnessDBWithSchema(t, ctx, dsn)
	return db
}

// openReducerFairnessClaimerDB opens an independent single-connection handle
// on the fairness proof's disposable database. Concurrency proofs give each
// concurrent claimer its own handle so that N claimers hold N live Postgres
// connections and their claim statements truly interleave at the database;
// sharing one handle (which caps at a single pooled connection) would serialize
// them and make a fence/atomicity proof vacuous. targetDSN is the second
// value openReducerFairnessDBWithSchema returns.
func openReducerFairnessClaimerDB(t *testing.T, ctx context.Context, targetDSN string) *sql.DB {
	t.Helper()
	db, err := sql.Open("pgx", targetDSN)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func seedReducerFairnessScope(t *testing.T, ctx context.Context, db *sql.DB, scopeID string, now time.Time) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, parent_scope_id,
    collector_kind, partition_key, observed_at, ingested_at, status,
    active_generation_id, payload
) VALUES ($1, 'cloud', 'aws', $1, NULL, 'aws', $1, $2, $2, 'active', 'gen-fair', '{}'::jsonb)`,
		scopeID, now); err != nil {
		t.Fatalf("insert fairness scope: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, freshness_hint, observed_at,
    ingested_at, status, activated_at, superseded_at, payload
) VALUES ('gen-fair', $1, 'snapshot', 'fair', $2, $2, 'active', $2, NULL, '{}'::jsonb)`,
		scopeID, now); err != nil {
		t.Fatalf("insert fairness generation: %v", err)
	}
}

func insertReducerFairnessWorkItem(t *testing.T, ctx context.Context, db *sql.DB, item reducerFairnessWorkItem) {
	t.Helper()
	sourceSystem := strings.TrimSpace(item.sourceSystem)
	if sourceSystem == "" {
		sourceSystem = "aws"
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, conflict_domain,
    conflict_key, status, attempt_count, payload, created_at, updated_at
) VALUES ($1::text, $2, $3, 'reducer', $4, $5, $6, 'pending', 0,
    jsonb_build_object('entity_key', $1::text, 'reason', 'fairness', 'fact_id', $1::text, 'source_system', $7::text),
    $8, $8)`,
		item.workItemID, item.scopeID, item.generationID, item.domain,
		item.conflictDomain, item.conflictKey, sourceSystem, item.updatedAt); err != nil {
		t.Fatalf("insert fairness work item %q: %v", item.workItemID, err)
	}
}

type reducerFairnessWorkItem struct {
	workItemID     string
	scopeID        string
	generationID   string
	domain         string
	conflictDomain string
	conflictKey    string
	sourceSystem   string
	updatedAt      time.Time
}

func reducerDomainFairnessDSN() string {
	if dsn := strings.TrimSpace(os.Getenv("ESHU_REDUCER_FAIRNESS_PROOF_DSN")); dsn != "" {
		return dsn
	}
	return strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
}

// wholePoolClaimQuery derives the pre-sort-then-probe claim from the shipped
// ClaimProjectorWorkQuery by replacing only the lock step's pool read. ok is
// false when the shipped query does not read the pool through exactly one
// such subquery.
func wholePoolClaimQuery() (string, bool) {
	if len(sortedPoolRead.FindAllStringIndex(ClaimProjectorWorkQuery, -1)) != 1 {
		return "", false
	}
	return sortedPoolRead.ReplaceAllString(ClaimProjectorWorkQuery, "    FROM candidate_pool AS pool\n"), true
}

// ackParkRaceCollectorKind maps to a producer domain
// (container_image_identity), so the Ack runs one producer-terminal wake
// statement after its generation_active wake. The proof holds the Ack there.
const ackParkRaceCollectorKind = "oci_registry"

// applyQueueTestBootstrap applies the shipped bootstrap definitions
// sequentially on a disposable test database. The queue packages cannot
// import the root ApplyBootstrap (import cycle), so live proofs apply the
// migrations embed directly, the same approach the tfstate package's
// internal tests use. Each definition is one autocommit ExecContext, which
// matches the root applier's per-definition execution on an empty
// database; the root applier's advisory lock, migration ledger, and
// lock-timeout retry only matter for concurrent or resumable bootstraps,
// which disposable single-test databases never are. Isolated (non-public)
// test schemas skip def.PublicOnly definitions, matching root's
// skipPublicOnlyDefinitionsForIsolatedTestBootstrap; public schemas and
// unqueryable executors fail closed and apply everything. The full definition
// set (including content search indexes) is applied: queue proofs only
// read and write queue tables, so the deferred-index variant's schema is
// a subset of what they observe.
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

// reducerFairnessProofOptIn routes the disposable opt-in for the DSN the
// caller resolved through reducerDomainFairnessDSN (or, for one enrolled
// proof, ESHU_POSTGRES_TEST_DSN directly): the fairness family's own
// opt-in, fail-closed when the family DSN is set without it, else the
// generic fallback the local pair sets. An opt-in other than "1" skips in
// openDisposablePublicBootstrapDB: a proof that cannot isolate itself must
// not run half-isolated.
func reducerFairnessProofOptIn(t *testing.T, dsn string) string {
	t.Helper()
	if family := strings.TrimSpace(os.Getenv("ESHU_REDUCER_FAIRNESS_PROOF_DSN")); family != "" && dsn == family {
		if os.Getenv("ESHU_REDUCER_FAIRNESS_PROOF_DISPOSABLE") != "1" {
			t.Fatal("ESHU_REDUCER_FAIRNESS_PROOF_DSN is set without ESHU_REDUCER_FAIRNESS_PROOF_DISPOSABLE=1")
		}
		return "1"
	}
	return os.Getenv("ESHU_POSTGRES_DISPOSABLE")
}

// currentProofDatabase returns the database a proof handle is connected to.
func currentProofDatabase(ctx context.Context, t *testing.T, db *sql.DB) string {
	t.Helper()
	var database string
	if err := db.QueryRowContext(ctx, "SELECT current_database()").Scan(&database); err != nil {
		t.Fatalf("read proof database: %v", err)
	}
	return database
}

// sortedPoolRead matches the lock step's subquery read of candidate_pool,
// whatever its inner ORDER BY, so a mutation of that ORDER BY still derives a
// reference and is judged by the differential on its result.
var sortedPoolRead = regexp.MustCompile(`(?s)    FROM \(\n        SELECT \*\n        FROM candidate_pool\n.*?    \) AS pool\n`)

// fenceProofWork is one projector work row seeded at an explicit instant, so
// two claimers with different injected clocks can see different ready sets.
type fenceProofWork struct {
	scopeID          string
	generationID     string
	generationStatus string
	workStatus       string
	attempts         int
	ingestedAt       time.Time
	visibleAt        time.Time
	updatedAt        time.Time
}

// seedFenceProofWork inserts one generation and its projector work row.
func seedFenceProofWork(t *testing.T, database *sql.DB, work fenceProofWork) {
	t.Helper()
	if _, err := database.Exec(`
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, observed_at, ingested_at, status
) VALUES ($1, $2, 'push', $3, $3, $4)
`, work.generationID, work.scopeID, work.ingestedAt, work.generationStatus); err != nil {
		t.Fatalf("insert generation %s: %v", work.generationID, err)
	}
	if _, err := database.Exec(`
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, status,
    attempt_count, visible_at, payload, created_at, updated_at
) VALUES ($1, $2, $3, 'projector', 'source_local', $4, $5, $6, '{}'::jsonb, $7, $7)
`, ProjectorWorkItemID(work.scopeID, work.generationID), work.scopeID, work.generationID,
		work.workStatus, work.attempts, work.visibleAt, work.updatedAt); err != nil {
		t.Fatalf("insert work %s: %v", work.generationID, err)
	}
}

// fullGuardRaceScope seeds the #7473 cross-snapshot race: scope-s holds the
// full gen-s1 retry (visible at visibleAt) with newer pending delta gen-s2,
// and scope-z holds the supersedable gen-z1 beside pending gen-z2, which
// fires the pause trigger and gives the paused claimer its other-scope row.
// All generations are fulls except gen-s2.
func fullGuardRaceScope(t *testing.T, database *sql.DB, at, visibleAt time.Time) {
	t.Helper()
	seedClaimMaintenanceScopes(t, database, "scope-s", "scope-z")
	for _, work := range []fenceProofWork{
		{"scope-s", "gen-s1", "pending", "retrying", 2, at.Add(-2 * time.Hour), visibleAt, at.Add(-2 * time.Hour)},
		{"scope-s", "gen-s2", "pending", "pending", 0, at.Add(-time.Hour), at.Add(-time.Hour), at.Add(-time.Hour)},
		{"scope-z", "gen-z1", "pending", "pending", 0, at.Add(-3 * time.Hour), at.Add(-3 * time.Hour), at.Add(-3 * time.Hour)},
		{"scope-z", "gen-z2", "pending", "pending", 0, at.Add(-2 * time.Hour), at.Add(-2 * time.Hour), at.Add(-30 * time.Minute)},
	} {
		seedFenceProofWork(t, database, work)
	}
	if _, err := database.Exec(
		`UPDATE scope_generations SET is_delta = true WHERE generation_id = 'gen-s2'`); err != nil {
		t.Fatalf("mark gen-s2 delta: %v", err)
	}
}

// fenceRow reads one scope's fence value; ok is false when the row is missing.
func fenceRow(t *testing.T, database *sql.DB, scopeID string) (int64, bool) {
	t.Helper()
	var fence int64
	err := database.QueryRow(`SELECT fence FROM projector_scope_claim_fences WHERE scope_id = $1`, scopeID).Scan(&fence)
	if err == sql.ErrNoRows {
		return 0, false
	}
	if err != nil {
		t.Fatalf("read fence row %s: %v", scopeID, err)
	}
	return fence, true
}

// postCommitWakeFakeDB answers the exact wake statement. When block is set it
// waits for the statement context to end and returns its error, standing in
// for a wake stuck behind another transaction's row locks. It records the
// context state the statement saw.
type postCommitWakeFakeDB struct {
	block    bool
	reopened int64

	mu          sync.Mutex
	sawDeadline bool
	sawErr      error
	statements  int
}

func (d *postCommitWakeFakeDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return sharedIntentResult{}, nil
}

func (d *postCommitWakeFakeDB) QueryContext(ctx context.Context, _ string, _ ...any) (db.Rows, error) {
	d.mu.Lock()
	_, d.sawDeadline = ctx.Deadline()
	d.sawErr = ctx.Err()
	d.statements++
	d.mu.Unlock()
	if d.block {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return &waitingWakeCountRows{reopened: d.reopened, cleared: d.reopened}, nil
}

type sharedIntentResult struct{}

func (sharedIntentResult) LastInsertId() (int64, error) { return 0, nil }
func (sharedIntentResult) RowsAffected() (int64, error) { return 1, nil }
