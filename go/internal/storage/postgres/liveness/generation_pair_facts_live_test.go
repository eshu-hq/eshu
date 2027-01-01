// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package liveness_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	factstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/store"

	"github.com/jackc/pgx/v5/stdlib"

	factload "github.com/eshu-hq/eshu/go/internal/contract/fact/load"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/liveness"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

var pairLiveNow = time.Date(2026, time.December, 18, 12, 0, 0, 0, time.UTC)

// openPairProofDB opens a disposable clone of the public bootstrap
// template, resolving the DSN and disposable opt-in through the same
// fairness-family routing the other template proofs in this package use, so
// the scheduled readiness runner's env shape drives it unchanged.
func openPairProofDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	dsn := liveness.ReducerDomainFairnessDSNForTest()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the #13036 batched pair live proofs")
	}
	optIn := liveness.ReducerFairnessProofOptInForTest(t, dsn)
	adminDSN, err := postgresproof.WithDatabase(dsn, "postgres")
	if err != nil {
		t.Fatalf("retarget pair proof DSN: %v", err)
	}
	template := postgresproof.OpenBootstrapTemplate(t, adminDSN, optIn, 5*time.Minute,
		postgresproof.FlavourPublicBootstrap,
		func(ctx context.Context, database *sql.DB) error {
			return postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: database})
		})
	return postgresproof.OpenBootstrapTemplateClone(t, adminDSN, optIn, 5*time.Minute, template)
}

// TestFactStoreScopeGenerationPairFactsLive proves #13036 on the real
// bootstrapped 8-leaf partitioned schema: the batched pair read returns
// byte-identical rows to the serial ListFactsByKind loop (including empty,
// empty generation_id, tombstone, 501-row, duplicate-pair, and protected
// static snapshot cases), stays on the single supply_chain leaf under both
// EXPLAIN (ANALYZE, BUFFERS) and wire-level EXPLAIN (GENERIC_PLAN), and
// replaces N serial round trips with one statement at N=50 and N=200.
func TestFactStoreScopeGenerationPairFactsLive(t *testing.T) {
	ctx, database := openPairProofDB(t)

	seedScopeGenerationPairCorpus(t, ctx, database)
	store := factstore.NewFactStore(postgres.SQLDB{DB: database})
	verifyPairFactsSerialEquality(t, ctx, store)
	verifyPairFactsPlans(t, ctx, database)
	verifyPairFactsTimingAndRoundTrips(t, ctx, database)
}

const (
	pairEmptyScope = "pair:13036:empty"
	pairEmptyGen   = "gen:13036:empty"
	pairScopeA     = "pair:13036:a"
	pairGenA       = "gen:13036:a"
	pairScopeB     = "pair:13036:b"
	pairScopeBig   = "pair:13036:big"
	pairGenBig     = "gen:13036:big"
	pairScopeCount = 300
)

func pairScopeID(i int) string      { return fmt.Sprintf("pair:13036:s%03d", i) }
func pairGenerationID(i int) string { return fmt.Sprintf("gen:13036:s%03d", i) }

func seedPairScopeGeneration(t *testing.T, ctx context.Context, database *sql.DB, scopeID, generationID string) {
	t.Helper()
	if _, err := database.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
  scope_id, scope_kind, source_system, source_key, collector_kind,
  partition_key, observed_at, ingested_at, status, payload
) VALUES ($1, 'container_image', 'synthetic', $1, 'synthetic', $1, $2, $2, 'active', '{}'::jsonb)`,
		scopeID, pairLiveNow); err != nil {
		t.Fatalf("insert scope %s: %v", scopeID, err)
	}
	if _, err := database.ExecContext(ctx, `
INSERT INTO scope_generations (
  generation_id, scope_id, trigger_kind, observed_at, ingested_at,
  status, activated_at, payload
) VALUES ($1, $2, 'synthetic', $3, $3, 'active', $3, '{}'::jsonb)`,
		generationID, scopeID, pairLiveNow); err != nil {
		t.Fatalf("insert generation %q: %v", generationID, err)
	}
	if _, err := database.ExecContext(ctx,
		`UPDATE ingestion_scopes SET active_generation_id = $1 WHERE scope_id = $2`,
		generationID, scopeID); err != nil {
		t.Fatalf("activate generation %q: %v", generationID, err)
	}
}

func seedPairFact(t *testing.T, ctx context.Context, database *sql.DB, factID, scopeID, generationID, kind string, tombstone bool, observedAt time.Time) {
	t.Helper()
	seedPairFactPayload(t, ctx, database, factID, scopeID, generationID, kind, tombstone, observedAt, `{"image_digest":"sha256:pair13036"}`)
}

func seedPairFactPayload(t *testing.T, ctx context.Context, database *sql.DB, factID, scopeID, generationID, kind string, tombstone bool, observedAt time.Time, payload string) {
	t.Helper()
	if _, err := database.ExecContext(ctx, `
INSERT INTO fact_records (
  fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key,
  source_system, source_fact_key, observed_at, ingested_at, is_tombstone,
  payload, fencing_token
) VALUES ($1, $2, $3, $4, fact_domain_family($4), $1, 'synthetic', $1, $5, $5, $6, $7::jsonb, 0)`,
		factID, scopeID, generationID, kind, observedAt, tombstone, payload); err != nil {
		t.Fatalf("insert fact %s: %v", factID, err)
	}
}

// seedScopeGenerationPairCorpus plants the equality corpus: a pair with no
// scanner rows, a pair with a tombstone among its rows, a pair whose
// generation_id is the empty string, a 501-row pair, and 300 single-row
// pairs for the >256-pair and timing proofs.
func seedScopeGenerationPairCorpus(t *testing.T, ctx context.Context, database *sql.DB) {
	t.Helper()
	seedPairScopeGeneration(t, ctx, database, pairEmptyScope, pairEmptyGen)
	seedPairFact(t, ctx, database, "pair:empty:file", pairEmptyScope, pairEmptyGen, "file", false, pairLiveNow)

	seedPairScopeGeneration(t, ctx, database, pairScopeA, pairGenA)
	seedPairFact(t, ctx, database, "pair:a:2", pairScopeA, pairGenA, facts.ScannerWorkerAnalysisFactKind, true, pairLiveNow)
	seedPairFact(t, ctx, database, "pair:a:1", pairScopeA, pairGenA, facts.ScannerWorkerAnalysisFactKind, false, pairLiveNow)
	seedPairFact(t, ctx, database, "pair:a:3", pairScopeA, pairGenA, facts.ScannerWorkerAnalysisFactKind, false, pairLiveNow.Add(time.Minute))
	seedPairFact(t, ctx, database, "pair:a:file", pairScopeA, pairGenA, "file", false, pairLiveNow)

	seedPairScopeGeneration(t, ctx, database, pairScopeB, "")
	seedPairFact(t, ctx, database, "pair:b:1", pairScopeB, "", facts.ScannerWorkerAnalysisFactKind, false, pairLiveNow)
	seedPairFact(t, ctx, database, "pair:b:2", pairScopeB, "", facts.ScannerWorkerAnalysisFactKind, false, pairLiveNow)

	seedPairScopeGeneration(t, ctx, database, "image://derived/pair:13036:derived", "gen:13036:derived")
	seedPairFact(t, ctx, database, "pair:derived:1", "image://derived/pair:13036:derived", "gen:13036:derived", facts.ScannerWorkerAnalysisFactKind, false, pairLiveNow)

	seedPairScopeGeneration(t, ctx, database, pairScopeBig, pairGenBig)
	if _, err := database.ExecContext(ctx, `
INSERT INTO fact_records (
  fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key,
  source_system, source_fact_key, observed_at, ingested_at, is_tombstone,
  payload, fencing_token
)
SELECT 'pair:big:' || lpad(n::text, 4, '0'), $1, $2, $3, fact_domain_family($3),
       'pair:big:' || lpad(n::text, 4, '0'), 'synthetic',
       'pair:big:' || lpad(n::text, 4, '0'), $4::timestamptz, $4::timestamptz, FALSE,
       '{"image_digest":"sha256:pair13036"}'::jsonb, 0
FROM generate_series(0, 500) AS n`,
		pairScopeBig, pairGenBig, facts.ScannerWorkerAnalysisFactKind, pairLiveNow); err != nil {
		t.Fatalf("seed 501-row pair: %v", err)
	}

	for i := range pairScopeCount {
		seedPairScopeGeneration(t, ctx, database, pairScopeID(i), pairGenerationID(i))
	}
	if _, err := database.ExecContext(ctx, `
INSERT INTO fact_records (
  fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key,
  source_system, source_fact_key, observed_at, ingested_at, is_tombstone,
  payload, fencing_token
)
SELECT 'pair:s:' || lpad(n::text, 3, '0'),
       'pair:13036:s' || lpad(n::text, 3, '0'),
       'gen:13036:s' || lpad(n::text, 3, '0'),
       $1, fact_domain_family($1),
       'pair:s:' || lpad(n::text, 3, '0'), 'synthetic',
       'pair:s:' || lpad(n::text, 3, '0'), $2::timestamptz, $2::timestamptz, FALSE,
       '{"image_digest":"sha256:pair13036"}'::jsonb, 0
FROM generate_series(0, $3::integer - 1) AS n`,
		facts.ScannerWorkerAnalysisFactKind, pairLiveNow, pairScopeCount); err != nil {
		t.Fatalf("seed single-row pairs: %v", err)
	}
	if _, err := database.ExecContext(ctx, `ANALYZE fact_records`); err != nil {
		t.Fatalf("analyze fact_records: %v", err)
	}
}

func serialPairFacts(t *testing.T, ctx context.Context, store *factstore.FactStore, pairs []factload.ScopeGenerationPair) []facts.Envelope {
	t.Helper()
	var out []facts.Envelope
	for _, pair := range pairs {
		rows, err := store.ListFactsByKind(ctx, pair.ScopeID, pair.GenerationID, []string{facts.ScannerWorkerAnalysisFactKind})
		if err != nil {
			t.Fatalf("serial ListFactsByKind(%q, %q): %v", pair.ScopeID, pair.GenerationID, err)
		}
		out = append(out, rows...)
	}
	return out
}

func envelopeDigest(t *testing.T, envelopes []facts.Envelope) []string {
	t.Helper()
	digests := make([]string, 0, len(envelopes))
	for _, envelope := range envelopes {
		payload, err := json.Marshal(envelope.Payload)
		if err != nil {
			t.Fatalf("marshal payload of %s: %v", envelope.FactID, err)
		}
		digests = append(digests, fmt.Sprintf("%s|%s|%s|%s|%s|%t|%d|%s",
			envelope.FactID, envelope.ScopeID, envelope.GenerationID, envelope.FactKind,
			envelope.StableFactKey, envelope.IsTombstone, envelope.ObservedAt.UnixNano(), payload))
	}
	return digests
}

func assertPairEquality(t *testing.T, ctx context.Context, store *factstore.FactStore, label string, pairs []factload.ScopeGenerationPair) {
	t.Helper()
	want := serialPairFacts(t, ctx, store, pairs)
	got, err := store.ListFactsByKindForScopeGenerations(ctx, pairs, facts.ScannerWorkerAnalysisFactKind)
	if err != nil {
		t.Fatalf("%s: batched read: %v", label, err)
	}
	wantDigests := envelopeDigest(t, want)
	gotDigests := envelopeDigest(t, got)
	if len(gotDigests) != len(wantDigests) {
		t.Fatalf("%s: batched returned %d rows, serial %d", label, len(gotDigests), len(wantDigests))
	}
	for i := range wantDigests {
		if gotDigests[i] != wantDigests[i] {
			t.Fatalf("%s: row %d differs:\n batched %s\n serial  %s", label, i, gotDigests[i], wantDigests[i])
		}
	}
	t.Logf("%s: batched == serial over %d pairs, %d rows", label, len(pairs), len(wantDigests))
}

func verifyPairFactsSerialEquality(t *testing.T, ctx context.Context, store *factstore.FactStore) {
	t.Helper()

	got, err := store.ListFactsByKindForScopeGenerations(ctx, nil, facts.ScannerWorkerAnalysisFactKind)
	if err != nil || got != nil {
		t.Fatalf("zero pairs = (%v, %v), want (nil, nil)", got, err)
	}

	assertPairEquality(t, ctx, store, "empty+a+emptygen", []factload.ScopeGenerationPair{
		{ScopeID: pairEmptyScope, GenerationID: pairEmptyGen},
		{ScopeID: pairScopeA, GenerationID: pairGenA},
		{ScopeID: pairScopeB, GenerationID: ""},
	})
	assertPairEquality(t, ctx, store, "single pair", []factload.ScopeGenerationPair{
		{ScopeID: pairScopeA, GenerationID: pairGenA},
	})
	assertPairEquality(t, ctx, store, "501-row pair", []factload.ScopeGenerationPair{
		{ScopeID: pairScopeBig, GenerationID: pairGenBig},
	})
	assertPairEquality(t, ctx, store, "duplicate adjacent pairs", []factload.ScopeGenerationPair{
		{ScopeID: pairScopeA, GenerationID: pairGenA},
		{ScopeID: pairScopeA, GenerationID: pairGenA},
	})
	assertPairEquality(t, ctx, store, "duplicate non-adjacent pairs", []factload.ScopeGenerationPair{
		{ScopeID: pairScopeA, GenerationID: pairGenA},
		{ScopeID: pairScopeB, GenerationID: ""},
		{ScopeID: pairScopeA, GenerationID: pairGenA},
	})
	derivedPairs := []factload.ScopeGenerationPair{
		{ScopeID: pairScopeA, GenerationID: pairGenA},
		{ScopeID: "image://derived/pair:13036:derived", GenerationID: "gen:13036:derived"},
	}
	if err := store.WithSupplyChainImpactSnapshot(ctx, func(loader factload.FactLoader[facts.Envelope]) error {
		protected, ok := loader.(*factstore.FactStore)
		if !ok {
			return fmt.Errorf("unexpected snapshot loader type %T", loader)
		}
		assertPairEquality(t, ctx, protected, "protected static snapshot excludes derived scope", derivedPairs)
		protectedGot, err := protected.ListFactsByKindForScopeGenerations(ctx, derivedPairs, facts.ScannerWorkerAnalysisFactKind)
		if err != nil {
			return fmt.Errorf("protected batched read: %w", err)
		}
		for _, env := range protectedGot {
			if strings.HasPrefix(env.ScopeID, "image://derived/") {
				return fmt.Errorf("protected static snapshot returned derived scope row %q", env.FactID)
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("protected static snapshot proof: %v", err)
	}

	pairs := make([]factload.ScopeGenerationPair, 0, pairScopeCount)
	pairs = append(pairs, factload.ScopeGenerationPair{ScopeID: pairScopeA, GenerationID: pairGenA})
	for i := range pairScopeCount {
		pairs = append(pairs, factload.ScopeGenerationPair{ScopeID: pairScopeID(i), GenerationID: pairGenerationID(i)})
		if i == 150 {
			pairs = append(pairs, factload.ScopeGenerationPair{ScopeID: pairEmptyScope, GenerationID: pairEmptyGen})
		}
	}
	pairs = append(pairs, factload.ScopeGenerationPair{ScopeID: pairScopeB, GenerationID: ""})
	assertPairEquality(t, ctx, store, "303 pairs interleaved", pairs)

	unknown, err := store.ListFactsByKindForScopeGenerations(ctx, pairs[:2], "kind.not.registered.13036")
	if err != nil || len(unknown) != 0 {
		t.Fatalf("unknown kind = (%v, %v), want ([], nil)", unknown, err)
	}
}

// assertSingleLeafPlan fails unless plan names only the supply_chain leaf,
// uses an index scan, and never falls back to a sequential scan.
func assertSingleLeafPlan(t *testing.T, label, plan string) {
	t.Helper()
	t.Logf("%s plan:\n%s", label, plan)
	if strings.Contains(plan, "Seq Scan") {
		t.Errorf("%s: plan contains a Seq Scan:\n%s", label, plan)
	}
	if !strings.Contains(plan, "Index Scan") {
		t.Errorf("%s: plan has no Index Scan on the supply_chain leaf:\n%s", label, plan)
	}
	if !strings.Contains(plan, "fact_records_supply_chain") {
		t.Errorf("%s: plan does not name fact_records_supply_chain:\n%s", label, plan)
	}
	for _, family := range pgshared.AllDomainFamilies {
		switch family {
		case "supply_chain":
			continue
		default:
			if strings.Contains(plan, "fact_records_"+family) {
				t.Errorf("%s: plan touches unexpected leaf fact_records_%s:\n%s", label, family, plan)
			}
		}
	}
}

func verifyPairFactsPlans(t *testing.T, ctx context.Context, database *sql.DB) {
	t.Helper()
	narrowed := pgshared.NarrowDomainFamilyPredicate(
		liveness.ListFactsByKindForScopeGenerationsQuery,
		pgshared.DomainFamiliesForFactKinds([]string{facts.ScannerWorkerAnalysisFactKind}),
	)
	scopeArgs := []string{pairScopeA, pairScopeB, pairScopeBig}
	generationArgs := []string{pairGenA, "", pairGenBig}

	explainAnalyze := func(label string) string {
		t.Helper()
		rows, err := database.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+narrowed,
			scopeArgs, generationArgs, facts.ScannerWorkerAnalysisFactKind)
		if err != nil {
			t.Fatalf("%s EXPLAIN (ANALYZE, BUFFERS): %v", label, err)
		}
		defer func() { _ = rows.Close() }()
		var lines []string
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				t.Fatalf("%s scan plan: %v", label, err)
			}
			lines = append(lines, line)
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("%s plan rows: %v", label, err)
		}
		return strings.Join(lines, "\n")
	}

	assertSingleLeafPlan(t, "small scale", explainAnalyze("small scale"))

	// 58k-row supply_chain ballast: the pair probe must stay an index scan
	// on the one leaf once the leaf is large.
	if _, err := database.ExecContext(ctx, `
INSERT INTO fact_records (
  fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key,
  source_system, source_fact_key, observed_at, ingested_at, is_tombstone,
  payload, fencing_token
)
SELECT 'pair:ballast:' || lpad(n::text, 6, '0'), $1, $2, 'vulnerability.cve',
       fact_domain_family('vulnerability.cve'),
       'pair:ballast:' || lpad(n::text, 6, '0'), 'synthetic',
       'pair:ballast:' || lpad(n::text, 6, '0'), $3::timestamptz, $3::timestamptz, FALSE,
       '{}'::jsonb, 0
FROM generate_series(0, 57999) AS n`,
		pairScopeBig, pairGenBig, pairLiveNow); err != nil {
		t.Fatalf("seed 58k ballast: %v", err)
	}
	if _, err := database.ExecContext(ctx, `ANALYZE fact_records`); err != nil {
		t.Fatalf("analyze after ballast: %v", err)
	}
	assertSingleLeafPlan(t, "58k supply_chain scale", explainAnalyze("58k scale"))

	conn, err := database.Conn(ctx)
	if err != nil {
		t.Fatalf("open pinned conn: %v", err)
	}
	defer func() { _ = conn.Close() }()
	genericPlan := func(label, sqlText string) string {
		t.Helper()
		var lines []string
		err := conn.Raw(func(driverConn any) error {
			sc, ok := driverConn.(*stdlib.Conn)
			if !ok {
				return fmt.Errorf("unexpected driver conn %T", driverConn)
			}
			res, err := sc.Conn().PgConn().Exec(ctx, "EXPLAIN (GENERIC_PLAN) "+sqlText).ReadAll()
			if err != nil {
				return err
			}
			for _, r := range res {
				for _, row := range r.Rows {
					if len(row) > 0 {
						lines = append(lines, string(row[0]))
					}
				}
			}
			return nil
		})
		if err != nil {
			t.Fatalf("%s EXPLAIN (GENERIC_PLAN): %v", label, err)
		}
		return strings.Join(lines, "\n")
	}

	// Negative control: a parameterized family predicate does not prune
	// under a generic plan, so the harness below cannot false-green.
	negPlan := genericPlan("generic negative control",
		`SELECT fact_id FROM fact_records WHERE domain_family = ANY($1::text[])`)
	if !strings.Contains(negPlan, "$1") || !strings.Contains(negPlan, "fact_records_operations") {
		t.Fatalf("generic-plan negative control did not show an unpruned scan:\n%s", negPlan)
	}

	plan := genericPlan("batched pair generic", narrowed)
	// Postgres 18 renders a Function Scan node without its arguments, so
	// the $1/$2 pair arrays never appear literally in the plan text; the
	// Function Scan on pair (with the planner's default row estimate for an
	// unparameterized unnest) plus the literal $3 in the index condition is
	// what proves this is the generic, unsubstituted plan.
	if !strings.Contains(plan, "Function Scan on pair") {
		t.Errorf("generic plan missing the pair Function Scan driven by $1/$2:\n%s", plan)
	}
	if !strings.Contains(plan, "$3") {
		t.Errorf("generic plan missing $3 placeholder:\n%s", plan)
	}
	assertSingleLeafPlan(t, "generic", plan)
}

// pairCountingDB counts QueryContext round trips through the store's
// ExecQueryer so the timing proof reports statements, not just wall time.
type pairCountingDB struct {
	inner   db.ExecQueryer
	queries int
}

func (c *pairCountingDB) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	c.queries++
	return c.inner.QueryContext(ctx, query, args...)
}

func (c *pairCountingDB) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return c.inner.ExecContext(ctx, query, args...)
}

func verifyPairFactsTimingAndRoundTrips(t *testing.T, ctx context.Context, database *sql.DB) {
	t.Helper()
	counter := &pairCountingDB{inner: postgres.SQLDB{DB: database}}
	store := factstore.NewFactStore(counter)

	for _, n := range []int{50, 200} {
		pairs := make([]factload.ScopeGenerationPair, 0, n)
		for i := range n {
			pairs = append(pairs, factload.ScopeGenerationPair{ScopeID: pairScopeID(i), GenerationID: pairGenerationID(i)})
		}
		const runs = 5
		var serialTotal, batchedTotal time.Duration
		var serialQueries, batchedQueries int
		for range runs {
			counter.queries = 0
			start := time.Now()
			serialPairFacts(t, ctx, store, pairs)
			serialTotal += time.Since(start)
			serialQueries = counter.queries

			counter.queries = 0
			start = time.Now()
			if _, err := store.ListFactsByKindForScopeGenerations(ctx, pairs, facts.ScannerWorkerAnalysisFactKind); err != nil {
				t.Fatalf("N=%d batched read: %v", n, err)
			}
			batchedTotal += time.Since(start)
			batchedQueries = counter.queries
		}
		serialAvg := serialTotal / runs
		batchedAvg := batchedTotal / runs
		t.Logf("N=%d: serial avg %s over %d queries/run; batched avg %s over %d queries/run; speedup %.2fx",
			n, serialAvg, serialQueries, batchedAvg, batchedQueries, float64(serialAvg)/float64(batchedAvg))
		if serialQueries != n {
			t.Errorf("N=%d: serial queries = %d, want %d (one round trip per pair)", n, serialQueries, n)
		}
		if batchedQueries != 1 {
			t.Errorf("N=%d: batched queries = %d, want 1", n, batchedQueries)
		}
		if batchedAvg >= serialAvg {
			t.Errorf("N=%d: batched avg %s must beat serial avg %s", n, batchedAvg, serialAvg)
		}
	}
}
