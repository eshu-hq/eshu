// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	awsfreshnessstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/freshness/aws"
)

// Scale proof shape (#12470 PR body): 50,000 triggers, 10,000 of them queued.
const (
	scaleTotalRows   = 50000
	scaleQueuedEvery = 5 // every 5th row is queued: 10,000 queued
	scaleFailedMod   = 25
	scaleClaimLimit  = 100 // defaultAWSFreshnessClaimLimit in internal/coordinator
	scaleIterations  = 7   // timed runs per statement, after one warm-up
)

// Budgets. Each is a ceiling on the median of scaleIterations timed runs of
// the shipped statement. They are a coarse backstop, not the regression
// guard: 300ms is about 5x the slowest median seen under x86 emulation on an
// arm64 host (claim 40 to 65ms, status 40 to 44ms, single runs up to about
// 125ms), so the proof also passes on emulated local databases. On native
// hardware the same statements take about 1.4 to 2.9ms (claim) and 1.3 to
// 1.5ms (status), so these ceilings only catch a catastrophic change. The
// claim ratio below and the plan shape pin are what catch a narrower
// regression.
//
// Observed medians came from a disposable PostgreSQL 18 container: an x86_64
// image running under emulation on an arm64 host, so they are not native
// numbers. The status read ran as a sequential scan at about 122 to 133ms
// when the table's indexes had been maintained row by row during the load,
// and as a bitmap heap scan at about 44ms after the indexes were rebuilt
// from the store's DDL (the load this proof uses); the claim used the
// status/received_at index scan in every run:
//
//	claim, 2,500 oldest queued deferred   64ms shipped, 48ms legacy
//	claim, all 10,000 queued deferred     40 to 103ms shipped, 47 to 56ms legacy
//	status, either shape                  40 to 125ms shipped, about 1ms legacy
//
// The PR body measured the claim CTE at about 11.8ms (2,500 deferred) and
// 37.4ms (all deferred) and the status read at about 108 to 121ms at 10,000
// queued, on its own host.
const (
	scaleClaimBudget  = 300 * time.Millisecond
	scaleStatusBudget = 300 * time.Millisecond
	// scaleClaimMaxRatio bounds the shipped claim median against the derived
	// pre-#12470 claim median on the same rows. The shipped statement adds a
	// filter over the queued rows the index scan steps through, so it is
	// expected to be somewhat slower or equal: observed 1.33x (2,500 deferred)
	// and 0.84x (all deferred) in six runs. 3x leaves more than twice
	// the worst observed ratio for noise, and still fails a plan that no
	// longer stops at the claim limit (a sort or full scan of the queued set).
	scaleClaimMaxRatio = 3.0
)

// scaleShape is one seeded data shape: how many of the oldest queued rows are
// deferred to a future not_before, and how to put the table into it. The
// shapes run as sequential phases of one test over a single 50,000-row load
// (a second load would cost about 7s of the readiness group's budget), so
// prepare takes the table as the previous phase left it.
type scaleShape struct {
	name     string
	deferred int
	prepare  func(ctx context.Context, t *testing.T, database *sql.DB, store *awsfreshnessstore.AWSFreshnessStore, asOf time.Time)
}

// legacyClaimQuery derives the pre-#12470 claim statement from the shipped
// one by deleting the not_before predicate. The deletion must hit exactly one
// place and leave no not_before reference, so a change to the shipped
// statement's shape fails here instead of silently measuring something else.
func legacyClaimQuery(t *testing.T, shipped string) string {
	t.Helper()
	predicate := regexp.MustCompile(`\n\s*AND \(not_before IS NULL OR not_before <= \$3\)`)
	if got := len(predicate.FindAllStringIndex(shipped, -1)); got != 1 {
		t.Fatalf("shipped claim statement has %d not_before predicates, want exactly 1 to derive the legacy form from", got)
	}
	legacy := predicate.ReplaceAllString(shipped, "")
	if strings.Contains(legacy, "not_before") {
		t.Fatalf("derived legacy claim statement still references not_before:\n%s", legacy)
	}
	return legacy
}

// legacyStatusQuery derives the pre-#12470 oldest-queued-age statement from
// awsFreshnessQueuedBacklogQuery by deleting the not_before filter and the
// deferred count, then pins the result to the statement that shipped before
// #12470 (whitespace-normalized).
func legacyStatusQuery(t *testing.T) string {
	t.Helper()
	filter := regexp.MustCompile(`\s*FILTER \(\s*WHERE not_before IS NULL OR not_before <= \$1::timestamptz\s*\)`)
	count := regexp.MustCompile(`,\s*COUNT\(\*\) FILTER \(WHERE not_before > \$1::timestamptz\) AS deferred_count`)
	legacy := count.ReplaceAllString(filter.ReplaceAllString(awsFreshnessQueuedBacklogQuery, ""), "")
	const preChange = `SELECT COALESCE(GREATEST(EXTRACT(EPOCH FROM ($1::timestamptz - MIN(received_at))), 0), 0) AS oldest_queued_age_seconds FROM aws_freshness_triggers WHERE status = 'queued'`
	if got := strings.Join(strings.Fields(legacy), " "); got != preChange {
		t.Fatalf("derived legacy status statement drifted from the pre-#12470 statement:\n got: %s\nwant: %s", got, preChange)
	}
	return legacy
}

// seedScaleShape fills the empty table with the proof shape: 50,000 triggers
// in rising received_at order, every 5th queued (10,000), the rest terminal
// (32,000 handed_off, 8,000 failed). The oldest `deferred` queued rows carry
// a not_before after asOf. The secondary indexes are dropped for the bulk
// load and rebuilt from the store's own DDL (EnsureSchema), which is much
// cheaper than maintaining five indexes row by row and leaves the same index
// set production has. It then refreshes planner statistics, so the plans
// measured are the ones the planner picks for this data.
func seedScaleShape(ctx context.Context, t *testing.T, database *sql.DB, store *awsfreshnessstore.AWSFreshnessStore, asOf time.Time, deferred int) {
	t.Helper()
	if _, err := database.ExecContext(ctx, `
DROP INDEX aws_freshness_triggers_freshness_key_idx;
DROP INDEX aws_freshness_triggers_status_received_idx;
DROP INDEX aws_freshness_triggers_delivery_key_idx;
DROP INDEX aws_freshness_triggers_claimed_lease_idx`); err != nil {
		t.Fatalf("drop secondary indexes for bulk load: %v", err)
	}
	if _, err := database.ExecContext(ctx, `
INSERT INTO aws_freshness_triggers (
    trigger_id, delivery_key, freshness_key, event_kind, event_id, account_id, region,
    service_kind, status, observed_at, received_at, updated_at, not_before
)
SELECT 'trg-' || n, 'dlv-' || n, 'key-' || n, 'config_change', 'evt-' || n,
       '123456789012', 'us-east-1', 'guardduty',
       CASE
           WHEN n % $2::int = 0 THEN 'queued'
           WHEN n % $2::int = $2::int - 1 AND n % $3::int <> $3::int - 1 THEN 'failed'
           ELSE 'handed_off'
       END,
       $1::timestamptz - ($4::int - n) * interval '1 second',
       $1::timestamptz - ($4::int - n) * interval '1 second',
       $1::timestamptz - ($4::int - n) * interval '1 second',
       CASE WHEN n % $2::int = 0 AND n / $2::int <= $5::int THEN $1::timestamptz + interval '1 hour' END
FROM generate_series(1, $4::int) AS n`,
		asOf, scaleQueuedEvery, scaleFailedMod, scaleTotalRows, deferred); err != nil {
		t.Fatalf("seed scale shape: %v", err)
	}
	if err := store.EnsureSchema(ctx); err != nil {
		t.Fatalf("rebuild secondary indexes: %v", err)
	}
	analyzeScaleTable(ctx, t, database)
	counts := countByStatus(ctx, t, database)
	if counts["queued"] != 10000 || counts["handed_off"] != 32000 || counts["failed"] != 8000 {
		t.Fatalf("seeded status counts = %v, want queued 10000, handed_off 32000, failed 8000", counts)
	}
}

func analyzeScaleTable(ctx context.Context, t *testing.T, database *sql.DB) {
	t.Helper()
	if _, err := database.ExecContext(ctx, `ANALYZE aws_freshness_triggers (trigger_id, status, received_at, not_before)`); err != nil {
		t.Fatalf("analyze: %v", err)
	}
}

// deferEveryQueuedTrigger turns the seeded shape into the all-deferred shape
// in place: every queued row gets a not_before after asOf. The update touches
// no indexed column, so it needs no reseed.
func deferEveryQueuedTrigger(ctx context.Context, t *testing.T, database *sql.DB, asOf time.Time) {
	t.Helper()
	if _, err := database.ExecContext(ctx,
		`UPDATE aws_freshness_triggers SET not_before = $1 WHERE status = 'queued' AND not_before IS NULL`,
		asOf.Add(time.Hour)); err != nil {
		t.Fatalf("defer every queued trigger: %v", err)
	}
	// The update leaves the old row versions behind (the pages are packed, so
	// it cannot stay HOT); vacuum them so the plans measured read the
	// all-deferred shape, not its dead tuples.
	if _, err := database.ExecContext(ctx, `VACUUM (ANALYZE) aws_freshness_triggers (trigger_id, status, received_at, not_before)`); err != nil {
		t.Fatalf("vacuum: %v", err)
	}
}

// awsFreshnessTxCapture runs the production store inside a transaction the proof rolls
// back, and remembers the last statement and arguments it was handed so the
// proof measures and explains the exact text the store ships.
type awsFreshnessTxCapture struct {
	tx    *sql.Tx
	query string
	args  []any
}

func (q *awsFreshnessTxCapture) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	q.query, q.args = query, args
	rows, err := q.tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	return rows, nil
}

func (q *awsFreshnessTxCapture) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return q.tx.ExecContext(ctx, query, args...)
}

// explainAnalyze returns the EXPLAIN (ANALYZE, BUFFERS) plan of query bound to
// args, run inside tx with a forced custom plan so the plan reflects the bound
// values the way the first executions of the production statement do.
func explainAnalyze(ctx context.Context, t *testing.T, tx *sql.Tx, query string, args []any) string {
	t.Helper()
	if _, err := tx.ExecContext(ctx, `SET LOCAL plan_cache_mode = force_custom_plan`); err != nil {
		t.Fatalf("force custom plan: %v", err)
	}
	rows, err := tx.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+query, args...)
	if err != nil {
		t.Fatalf("explain: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var plan strings.Builder
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan plan: %v", err)
		}
		plan.WriteString(line + "\n")
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read plan: %v", err)
	}
	return plan.String()
}

// timeClaim runs fn inside a transaction it always rolls back, so every
// iteration sees identical data, and returns the elapsed time of fn.
func timeClaim(ctx context.Context, t *testing.T, database *sql.DB, fn func(*sql.Tx) int) (time.Duration, int) {
	t.Helper()
	tx, err := database.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	began := time.Now()
	claimed := fn(tx)
	return time.Since(began), claimed
}

// scanClaimedTriggerRow reads one row of the claim statement's RETURNING list
// into the same column types the production scanner (scanAWSFreshnessTrigger
// in the store) uses, so the legacy timing pays the same row-read cost the
// shipped path does.
func scanClaimedTriggerRow(rows *sql.Rows) error {
	var (
		id, deliveryKey, freshnessKey, kind, eventID, account, region, service string
		resourceType, resourceID, status                                       string
		duplicates                                                             int
		observed, received, updated                                            time.Time
		token                                                                  int64
	)
	return rows.Scan(&id, &deliveryKey, &freshnessKey, &kind, &eventID, &account, &region, &service,
		&resourceType, &resourceID, &status, &duplicates, &observed, &received, &updated, &token)
}

// timeLegacyClaim runs the derived legacy claim scaleIterations+1 times (the
// first is a warm-up) and returns the timed samples.
func timeLegacyClaim(ctx context.Context, t *testing.T, database *sql.DB, legacyClaim string, args []any) []time.Duration {
	t.Helper()
	var samples []time.Duration
	for run := 0; run <= scaleIterations; run++ {
		elapsed, claimed := timeClaim(ctx, t, database, func(tx *sql.Tx) int {
			rows, err := tx.QueryContext(ctx, legacyClaim, args...)
			if err != nil {
				t.Fatalf("legacy claim: %v", err)
			}
			defer func() { _ = rows.Close() }()
			n := 0
			for rows.Next() {
				if err := scanClaimedTriggerRow(rows); err != nil {
					t.Fatalf("scan legacy claim row: %v", err)
				}
				n++
			}
			if err := rows.Err(); err != nil {
				t.Fatalf("read legacy claim rows: %v", err)
			}
			return n
		})
		if claimed != scaleClaimLimit {
			t.Fatalf("legacy claim claimed %d rows, want %d (it ignores not_before)", claimed, scaleClaimLimit)
		}
		if run > 0 {
			samples = append(samples, elapsed)
		}
	}
	return samples
}

// measureScaleShape measures the shipped claim and status statements against
// the table in the given shape (already prepared) and fails the test on a
// wrong result, a plan outside the pinned shape, or a budget overrun.
func measureScaleShape(ctx context.Context, t *testing.T, database *sql.DB, shape scaleShape, asOf time.Time) {
	t.Helper()
	wantClaimed := scaleClaimLimit
	if shape.deferred == 10000 {
		wantClaimed = 0
	}

	// Claim: shipped statement through the production store, then the legacy
	// statement derived from it, on the same rows.
	var shippedClaim string
	var shippedSamples []time.Duration
	var claimArgs []any
	for run := 0; run <= scaleIterations; run++ {
		elapsed, claimed := timeClaim(ctx, t, database, func(tx *sql.Tx) int {
			capture := &awsFreshnessTxCapture{tx: tx}
			claims, err := awsfreshnessstore.NewAWSFreshnessStore(capture).ClaimQueuedTriggers(ctx, "scale-proof", asOf, scaleClaimLimit, 5*time.Minute)
			if err != nil {
				t.Fatalf("%s: ClaimQueuedTriggers: %v", shape.name, err)
			}
			shippedClaim, claimArgs = capture.query, capture.args
			return len(claims)
		})
		if claimed != wantClaimed {
			t.Fatalf("%s: shipped claim claimed %d rows, want %d", shape.name, claimed, wantClaimed)
		}
		if run > 0 { // iteration 0 is the warm-up
			shippedSamples = append(shippedSamples, elapsed)
		}
	}
	legacyClaim := legacyClaimQuery(t, shippedClaim)
	legacySamples := timeLegacyClaim(ctx, t, database, legacyClaim, claimArgs)
	claimMedian, legacyClaimMedian := medianDuration(shippedSamples), medianDuration(legacySamples)

	tx, err := database.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin explain tx: %v", err)
	}
	claimPlan := explainAnalyze(ctx, t, tx, shippedClaim, claimArgs)
	_ = tx.Rollback()
	t.Logf("%s: shipped claim plan:\n%s", shape.name, claimPlan)
	if problem := claimPlanProblem(claimPlan); problem != "" {
		t.Errorf("%s: shipped claim custom plan: %s\n%s", shape.name, problem, claimPlan)
	}

	// Status backlog: shipped read through the production reader, then the
	// legacy oldest-queued-age statement.
	var statusSamples, legacyStatusSamples []time.Duration
	var age time.Duration
	var deferred int
	for run := 0; run <= scaleIterations; run++ {
		began := time.Now()
		var err error
		age, deferred, err = readAWSFreshnessQueuedBacklog(ctx, SQLDB{DB: database}, asOf)
		elapsed := time.Since(began)
		if err != nil {
			t.Fatalf("%s: readAWSFreshnessQueuedBacklog: %v", shape.name, err)
		}
		if run > 0 {
			statusSamples = append(statusSamples, elapsed)
		}
	}
	legacyStatus := legacyStatusQuery(t)
	var legacyAgeSeconds float64
	for run := 0; run <= scaleIterations; run++ {
		began := time.Now()
		if err := database.QueryRowContext(ctx, legacyStatus, asOf).Scan(&legacyAgeSeconds); err != nil {
			t.Fatalf("%s: legacy status read: %v", shape.name, err)
		}
		if run > 0 {
			legacyStatusSamples = append(legacyStatusSamples, time.Since(began))
		}
	}
	statusMedian, legacyStatusMedian := medianDuration(statusSamples), medianDuration(legacyStatusSamples)

	// Correctness at scale: the age ignores deferred rows, the count reports
	// them. Queued row k (1-based) was received (50000-5k)s before asOf; the
	// oldest claimable one is k = deferred+1.
	wantAge := time.Duration(scaleTotalRows-scaleQueuedEvery*(shape.deferred+1)) * time.Second
	if shape.deferred == 10000 {
		wantAge = 0
	}
	if age != wantAge || deferred != shape.deferred {
		t.Errorf("%s: status backlog = age %s, deferred %d; want age %s, deferred %d", shape.name, age, deferred, wantAge, shape.deferred)
	}
	if legacyAge := time.Duration(legacyAgeSeconds) * time.Second; legacyAge != time.Duration(scaleTotalRows-scaleQueuedEvery)*time.Second {
		t.Errorf("%s: legacy status age = %s, want the oldest queued row's age (it counts deferred rows)", shape.name, legacyAge)
	}
	tx2, err := database.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin status explain tx: %v", err)
	}
	statusPlan := explainAnalyze(ctx, t, tx2, awsFreshnessQueuedBacklogQuery, []any{asOf})
	_ = tx2.Rollback()
	t.Logf("%s: shipped status plan:\n%s", shape.name, statusPlan)

	ratio := float64(claimMedian) / float64(legacyClaimMedian)
	t.Logf("%s: medians over %d runs: claim shipped %s (legacy %s, ratio %.2fx, max %.1fx, budget %s); status shipped %s (legacy %s, budget %s)",
		shape.name, scaleIterations, claimMedian, legacyClaimMedian, ratio, scaleClaimMaxRatio, scaleClaimBudget,
		statusMedian, legacyStatusMedian, scaleStatusBudget)
	if claimMedian > scaleClaimBudget {
		t.Errorf("%s: claim median %s exceeds budget %s", shape.name, claimMedian, scaleClaimBudget)
	}
	if ratio > scaleClaimMaxRatio {
		t.Errorf("%s: shipped claim median %s is %.2fx the legacy claim median %s on the same rows, want <= %.1fx", shape.name, claimMedian, ratio, legacyClaimMedian, scaleClaimMaxRatio)
	}
	if statusMedian > scaleStatusBudget {
		t.Errorf("%s: status backlog median %s exceeds budget %s", shape.name, statusMedian, scaleStatusBudget)
	}
}

// TestAWSFreshnessNotBeforeScaleBudgetLive is the #12470 scaled-perf proof:
// the shipped claim statement and the shipped status backlog read, run at the
// PR's production-like cardinality (50,000 triggers, 10,000 queued, 2,500 of
// the oldest queued deferred, plus an all-deferred shape), must stay inside
// explicit median budgets and within a stated factor of the pre-#12470 claim,
// the claim must use an index scan of aws_freshness_triggers_status_received_idx
// with no sort, and the status read must still ignore deferred rows in the age
// and count them. The pre-#12470 claim and status statements are derived from
// the shipped text and measured on the same rows for the before/after
// comparison. The two shapes are sequential phases of this one test (one
// 50,000-row load), not subtests, so no phase can run without its seed.
func TestAWSFreshnessNotBeforeScaleBudgetLive(t *testing.T) {
	database, store := openAWSFreshnessTriggerTableDB(t, false)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	t.Cleanup(cancel)
	asOf := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)

	for _, shape := range []scaleShape{
		{
			name: "2500-oldest-queued-deferred", deferred: 2500,
			prepare: func(ctx context.Context, t *testing.T, database *sql.DB, store *awsfreshnessstore.AWSFreshnessStore, asOf time.Time) {
				seedScaleShape(ctx, t, database, store, asOf, 2500)
			},
		},
		{
			name: "all-10000-queued-deferred", deferred: 10000,
			prepare: func(ctx context.Context, t *testing.T, database *sql.DB, _ *awsfreshnessstore.AWSFreshnessStore, asOf time.Time) {
				deferEveryQueuedTrigger(ctx, t, database, asOf)
			},
		},
	} {
		shape.prepare(ctx, t, database, store, asOf)
		measureScaleShape(ctx, t, database, shape, asOf)
	}
}
