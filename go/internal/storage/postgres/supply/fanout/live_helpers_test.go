// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fanout_test

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"reflect"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/fanout"
	supplywinners "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/winners"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
	_ "github.com/jackc/pgx/v5/stdlib"
)

// Live-proof helpers shared by the fanout proofs, copied from the root
// package proofs that exercised the same holder reads before the split.
// Keep in step with the root originals.

// settleSupplyChainImpactSupports fills the supports table from the finding facts
// a test wrote directly (no maintainer ran) and drains the old-writer fence that
// each direct insert marked, so the readiness check of the holder, seed and
// fence reads passes (#11197). It is a no-op when nothing is missing.
func settleSupplyChainImpactSupports(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	if err := fanout.ProofSyncSupportsFromFacts(ctx, postgres.SQLDB{DB: db}); err != nil {
		t.Fatalf("sync supports from seeded facts: %v", err)
	}
}

func sameStrings(a, b []string) bool {
	x, y := append([]string(nil), a...), append([]string(nil), b...)
	sort.Strings(x)
	sort.Strings(y)
	return reflect.DeepEqual(x, y) || (len(x) == 0 && len(y) == 0)
}

const oracleHoldersQuery = `
WITH candidates AS MATERIALIZED (
    SELECT finding.scope_id, finding.generation_id
    FROM fact_records AS finding
    WHERE finding.fact_kind = ` + oracleFactKind + `
      AND finding.is_tombstone = FALSE
      AND finding.payload->>'cve_id' = ANY($1::text[])
    UNION
    SELECT finding.scope_id, finding.generation_id
    FROM fact_records AS finding
    WHERE finding.fact_kind = ` + oracleFactKind + `
      AND finding.is_tombstone = FALSE
      AND finding.payload->>'advisory_id' = ANY($1::text[])
    UNION
    SELECT finding.scope_id, finding.generation_id
    FROM fact_records AS finding
    WHERE finding.fact_kind = ` + oracleFactKind + `
      AND finding.is_tombstone = FALSE
      AND finding.payload #> '{provenance,advisory_group_members}' ?| $1::text[]
)` + oracleHoldersTail

// holderFamilySeed writes a corpus that exercises every arm and the #10643 token
// fixtures: a hot CVE across many scopes, advisory-only and member-only holders,
// own-key members, a hot foreign member, members stored as an array, an object, a
// string and a value over 1,024 bytes, a tombstoned copy, a superseded-generation
// copy, and a blank-id row.
func holderFamilySeed(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	for i := 0; i < 12; i++ {
		fanOutSeedScope(t, ctx, db, fmt.Sprintf("hf-scope-%02d", i), "g2", "g1")
	}
	fanOutSeedScope(t, ctx, db, "hf-own", "g2")
	long := strings.Repeat("L", 1100)
	// The corpus plant is frozen finding history, so it runs in a scoped
	// postgresproof.SeedFindingFacts window: the proof database stays armed
	// and the holder reads under test run armed.
	postgresproof.SeedFindingFacts(t, db, func() {
		if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, schema_version, collector_kind,
  source_confidence, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
SELECT $1 || ':' || md5(i::text), 'hf-scope-' || lpad((i % 12)::text, 2, '0'),
       'hf-scope-' || lpad((i % 12)::text, 2, '0') || '/' || CASE WHEN i % 9 = 0 THEN 'g1' ELSE 'g2' END,
       $1, fact_domain_family($1), 'k' || i, '1.0.0', 'synthetic', 'reported', 'synthetic', 'k' || i, now(), now(), (i % 17 = 0),
       jsonb_build_object(
         'cve_id', CASE WHEN i % 4 = 0 THEN 'CVE-HOT' WHEN i % 11 = 0 THEN '' WHEN i % 13 = 0 THEN NULL ELSE 'CVE-' || (i % 50) END,
         'advisory_id', CASE WHEN i % 6 = 0 THEN 'GHSA-HOT' WHEN i % 7 = 0 THEN '' ELSE 'GHSA-' || (i % 40) END,
         'impact_status', 'affected_exact',
         'provenance', jsonb_build_object('advisory_group_members',
            CASE i % 8
              WHEN 0 THEN jsonb_build_array('GHSA-HOT', 'own-' || i)
              WHEN 1 THEN jsonb_build_array('adv-foreign-' || (i % 5), 'CVE-' || (i % 50))
              WHEN 2 THEN to_jsonb('adv-string-' || (i % 3))
              WHEN 3 THEN jsonb_build_object('k', 'adv-object-' || (i % 3))
              WHEN 4 THEN jsonb_build_array($2::text)
              ELSE jsonb_build_array('adv-foreign-hot')
            END))
FROM generate_series(1, 2400) AS i`,
			facts.ReducerSupplyChainImpactFindingFactKind, long); err != nil {
			t.Fatalf("seed family corpus: %v", err)
		}
	})
	if _, err := db.ExecContext(ctx, `ANALYZE fact_records`); err != nil {
		t.Fatalf("analyze: %v", err)
	}
}

// openAdvisorySuppressionIsolatedDB builds a fresh disposable database through
// the production bootstrap: full definitions minus the deferred
// content-search indexes, on the public schema.
//
// Database-level isolation (not an isolated schema): the lane's authority
// migrations are public-only, so an isolated schema either trips their
// fail-closed guard (ApplyDefinitions) or silently skips them and loses the
// claim columns the lane query requires (ApplyBootstrapWithOptions). A fresh
// database keeps the full install and stays private to the proof; it is
// dropped when the test ends.
//
// The derivation from the production bootstrap is unchanged (#7493): the
// previous hand-picked definition list silently fell behind once a reader
// outgrew it (container_image_identity_current_support_facts_for). A full
// bootstrap costs about two seconds;
// TestAdvisorySuppressionIsolatedSchemaDerivesFromBootstrapLive guards the
// derivation.
func openAdvisorySuppressionIsolatedDB(t *testing.T) *sql.DB {
	t.Helper()

	adminDSN, optIn := supplyChainImpactDisposableAdmin(t, "live #5465 advisory-only proof")
	// Close and drop ride the disposable helper's own cleanup.
	// Clones the process template (#10148 PR-A) instead of bootstrapping again.
	template := postgresproof.OpenBootstrapTemplate(t, adminDSN, optIn, 5*time.Minute,
		postgresproof.FlavourPublicWithoutContentSearchIndexes,
		func(ctx context.Context, database *sql.DB) error {
			return postgres.ApplyBootstrapWithoutContentSearchIndexes(ctx, postgres.SQLDB{DB: database})
		})
	_, db := postgresproof.OpenBootstrapTemplateClone(t, adminDSN, optIn, 5*time.Minute, template)

	return db
}

func activateAdvisorySuppressionGeneration(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	generationID string,
) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
UPDATE scope_generations
SET status = 'active', activated_at = NOW()
WHERE generation_id = $1
  AND scope_id = 'operator:vulnerability_suppressions'`,
		generationID,
	); err != nil {
		t.Fatalf("activate suppression generation: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
UPDATE ingestion_scopes
SET active_generation_id = $1, status = 'active'
WHERE scope_id = 'operator:vulnerability_suppressions'`,
		generationID,
	); err != nil {
		t.Fatalf("activate suppression scope: %v", err)
	}
}

// openPreC2ReplaceSetLiveDB is openReplaceSetLiveDB for a pre-C2 proof.
func openPreC2ReplaceSetLiveDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	ctx, db := openReplaceSetLiveDB(t)
	postgresproof.DisarmFindingWriteStopForTest(t, db)
	return ctx, db
}

func openReplaceSetLiveDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	// Route the proof through the family switch explicitly; the disposable
	// database itself resolves inside the opener.
	_ = supplyChainImpactLiveDSN(t, "#6831 replace-set proof")
	// #11488: the B3a guard matrix runs seven sequential 10,000-row writer
	// passes (plus snapshots and xmin counts) under this one context. Measured
	// locally: ~17 s of passes without -race, 45.7 s for the test under -race;
	// the CI contention job (slower shared runner, same -race binary) expired
	// the old 60 s budget on the sixth pass. The supports statement itself is
	// healthy (indexed 10k-row SELECT in ~0.44 s, identical-replay upsert in
	// ~0.7 s, no lock waits), so the budget, not the plan, was wrong. Five
	// minutes is ~6x the local -race measurement, matching the 5-minute
	// precedent of the other long live proofs.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	t.Cleanup(cancel)
	db := openAdvisorySuppressionIsolatedDB(t)
	t.Cleanup(func() { _ = db.Close() })
	replaceSetSeedScope(t, ctx, db)
	return ctx, db
}

func replaceSetFinding(repositoryID string) supplychaincore.SupplyChainImpactFinding {
	return supplychaincore.SupplyChainImpactFinding{
		CVEID:           replaceSetLiveCVE,
		PackageID:       replaceSetLivePackage,
		Ecosystem:       "deb",
		ObservedVersion: "3.0.11-1",
		Status:          supplychaincore.SupplyChainImpactAffectedExact,
		RepositoryID:    repositoryID,
	}
}

func replaceSetWrite(intentID string, findings ...supplychaincore.SupplyChainImpactFinding) supplychaincore.SupplyChainImpactWrite {
	return supplychaincore.SupplyChainImpactWrite{
		FencingToken: replaceSetNextToken(),
		IntentID:     intentID,
		ScopeID:      replaceSetLiveScope,
		GenerationID: replaceSetLiveGeneration,
		SourceSystem: "vulnerability_intelligence",
		Cause:        "synthetic #6831 replace-set proof",
		Findings:     findings,
	}
}

// supplyChainImpactLiveDSN returns the DSN the supply-chain impact live proofs
// run against, skipping on a developer machine and failing where the gate
// requires the proofs, per supplyChainImpactLiveDecision.
func supplyChainImpactLiveDSN(t *testing.T, proof string) string {
	t.Helper()

	dsn := os.Getenv("ESHU_POSTGRES_TEST_DSN")
	switch supplyChainImpactLiveDecision(dsn, os.Getenv("ESHU_REQUIRE_SUPPLY_CHAIN_IMPACT_PROOF")) {
	case supplyChainImpactLiveFail:
		t.Fatalf("ESHU_REQUIRE_SUPPLY_CHAIN_IMPACT_PROOF=1 but ESHU_POSTGRES_TEST_DSN is unset: %s would skip", proof)
	case supplyChainImpactLiveSkip:
		t.Skip("set ESHU_POSTGRES_TEST_DSN to run the live " + proof)
	}
	return dsn
}

var replaceSetLiveNow = time.Date(2026, 9, 25, 12, 0, 0, 0, time.UTC)

// replaceSetWriter builds the production writer over the live isolated schema.
func replaceSetWriter(db *sql.DB) supplychaincore.PostgresSupplyChainImpactWriter {
	return supplychaincore.PostgresSupplyChainImpactWriter{
		DB:  supplywinners.SupplyChainImpactBeginner{Beginner: postgres.SQLDB{DB: db}},
		Now: func() time.Time { return replaceSetLiveNow },
	}
}

// mirrorReplaceSetSupportsToFactTwins plants one finding-fact twin per
// support the C2 writer wrote in one (scope, generation), so the frozen
// fact_records oracles in the C1 reader proofs keep reading the writer's
// rows on an armed database. The writer plants no finding facts there (#10880
// PR-C2), so without the twins the oracle side would read back empty. Each
// twin carries the support's payload and stable_fact_key verbatim and the
// fact columns the in-file plant precedents carry; the insert is missing-only
// (WHERE NOT EXISTS), so re-seeding or retracting never rewrites a twin. The
// generation scope is load-bearing: a later mirror must not re-plant a twin
// an earlier leg deliberately deleted (the StoredRead no-twin case), so call
// it after every writer pass a proof's oracles must see with that pass's
// generation, never before a retraction the oracle must not see.
func mirrorReplaceSetSupportsToFactTwins(t *testing.T, ctx context.Context, db *sql.DB, now time.Time, scopeID, generationID string) int64 {
	t.Helper()
	result, err := db.ExecContext(ctx, `
INSERT INTO fact_records (
  fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key,
  schema_version, collector_kind, fencing_token, source_confidence,
  source_system, source_fact_key, observed_at, ingested_at, is_tombstone,
  payload
)
SELECT s.fact_id, s.scope_id, s.generation_id,
  'reducer_supply_chain_impact_finding', fact_domain_family('reducer_supply_chain_impact_finding'), s.stable_fact_key,
  '1.0.0', 'reducer', 0, 'exact',
  'vulnerability_intelligence', s.fact_id, $1, $1, FALSE, s.payload
FROM supply_chain_impact_finding_supports AS s
WHERE s.scope_id = $2
  AND s.generation_id = $3
  AND NOT EXISTS (SELECT 1 FROM fact_records AS f WHERE f.fact_id = s.fact_id)`,
		now, scopeID, generationID,
	)
	if err != nil {
		t.Fatalf("mirror supports to fact twins: %v", err)
	}
	mirrored, err := result.RowsAffected()
	if err != nil {
		t.Fatalf("mirror supports to fact twins rows: %v", err)
	}
	return mirrored
}

func replaceSetSeedSecondScope(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind,
  partition_key, observed_at, ingested_at, status, payload)
VALUES ($1, 'vulnerability_intelligence', 'synthetic', $1, 'synthetic', $1, $2, $2, 'active', '{}'::jsonb)`,
		replaceSetSecondScope, replaceSetLiveNow,
	); err != nil {
		t.Fatalf("seed second scope: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at,
  status, activated_at, payload)
VALUES ($1, $2, 'synthetic', $3, $3, 'active', $3, '{}'::jsonb)`,
		replaceSetSecondGeneration, replaceSetSecondScope, replaceSetLiveNow,
	); err != nil {
		t.Fatalf("seed second generation: %v", err)
	}
	if _, err := db.ExecContext(ctx,
		`UPDATE ingestion_scopes SET active_generation_id = $1 WHERE scope_id = $2`,
		replaceSetSecondGeneration, replaceSetSecondScope,
	); err != nil {
		t.Fatalf("activate second generation: %v", err)
	}
}

// drainAll plays the worker until nothing is claimable, up to maxClaims, like
// convergence.drain with a bound sized for a fleet. It returns the claims run.
func (c *convergence) drainAll(maxClaims int) int {
	c.t.Helper()
	for i := 0; i < maxClaims; i++ {
		intent, ok, err := c.queue.Claim(c.ctx)
		if err != nil {
			c.t.Fatalf("claim: %v", err)
		}
		if !ok {
			return i
		}
		c.handled = append(c.handled, fmt.Sprintf("%s#%d", intent.ScopeID, intent.AttemptCount))
		result, err := c.handler.Handle(c.ctx, intent)
		if err != nil {
			c.t.Fatalf("handle %s: %v", intent.ScopeID, err)
		}
		if err := c.queue.Ack(c.ctx, intent, result); err != nil {
			c.t.Fatalf("ack %s: %v", intent.ScopeID, err)
		}
	}
	c.t.Fatalf("queue still had work after %d claims", maxClaims)
	return maxClaims
}

// claimHandleAck runs one claimed pass to its acknowledgement and returns its
// result.
func (c *convergence) claimHandleAck(scope string) reducercontract.Result {
	c.t.Helper()
	intent := c.claimTarget(scope)
	result, err := c.handler.Handle(c.ctx, intent)
	if err != nil {
		c.t.Fatalf("pass %s: %v", scope, err)
	}
	if err := c.queue.Ack(c.ctx, intent, result); err != nil {
		c.t.Fatal(err)
	}
	return result
}

// The finding-fact statements #11197 retired, kept as the oracle the supports
// statements must equal (arbiter-b2b: "supports statements equal the fact
// statements kept as oracle"). They are the shipped text of the fan-out holder
// read, its key-range statements with the foreign-member token arm, and the mass
// probe, before the move.
const oracleFactKind = "'" + facts.ReducerSupplyChainImpactFindingFactKind + "'"

const oracleHoldersTail = `
SELECT DISTINCT candidates.scope_id
FROM candidates
JOIN ingestion_scopes AS scope
  ON scope.scope_id = candidates.scope_id
 AND scope.active_generation_id = candidates.generation_id
WHERE candidates.scope_id <> $2
ORDER BY candidates.scope_id
`

// supplyChainImpactLiveOutcome is what a supply-chain impact live proof does
// about the DSN it was given.
type supplyChainImpactLiveOutcome int

const (
	// supplyChainImpactLiveRun means a DSN is set and the proof runs.
	supplyChainImpactLiveRun supplyChainImpactLiveOutcome = iota
	// supplyChainImpactLiveSkip means no DSN is set on a developer machine.
	supplyChainImpactLiveSkip
	// supplyChainImpactLiveFail means no DSN is set where the proofs are
	// required, so a skip would look green while proving nothing.
	supplyChainImpactLiveFail
)

// supplyChainImpactLiveDecision is the pure decision behind
// supplyChainImpactLiveDSN: a set DSN runs the proof, and an unset one skips it
// unless required is "1" (the reducer contention gate sets
// ESHU_REQUIRE_SUPPLY_CHAIN_IMPACT_PROOF), when it fails.
func supplyChainImpactLiveDecision(dsn, required string) supplyChainImpactLiveOutcome {
	switch {
	case dsn != "":
		return supplyChainImpactLiveRun
	case required == "1":
		return supplyChainImpactLiveFail
	default:
		return supplyChainImpactLiveSkip
	}
}

// supplyChainImpactDisposableAdmin returns the administrative DSN and opt-in
// a supply-chain impact live proof creates its disposable database through.
//
// Proofs that read the lane query surface must install the lane's
// database-global authority migrations (241a/241b carry a public-schema-only
// SQL guard), so they bootstrap a fresh database (public schema, where the
// guard passes) instead of an isolated schema, where the guard fails closed
// and the isolated-schema skip drops the claim columns the lane query
// requires. This mirrors the ESHU_REDUCER_ACK_RECLAIM_PROOF_DSN/_DISPOSABLE
// precedent: an explicit administrative DSN plus an explicit opt-in, both set
// by the gate. It lives in this file (not the proof files) because the proof
// discovery scan forbids direct env reads in proof files.
//
// The family switch still gates every proof first: an unset TEST_DSN fails
// (not skips) where proofs are required, so the disposable pair can neither
// bypass nor weaken that enrollment.
func supplyChainImpactDisposableAdmin(t *testing.T, proof string) (adminDSN, optIn string) {
	t.Helper()

	_ = supplyChainImpactLiveDSN(t, proof)
	adminDSN = os.Getenv("ESHU_SUPPLY_CHAIN_IMPACT_PROOF_DSN")
	if adminDSN == "" {
		t.Skip("set ESHU_SUPPLY_CHAIN_IMPACT_PROOF_DSN to run the live " + proof + " on a disposable database")
	}
	return adminDSN, os.Getenv("ESHU_SUPPLY_CHAIN_IMPACT_PROOF_DISPOSABLE")
}

// Issue #6831: the supply-chain impact writer must treat each pass's finding
// set as the complete truth for its (scope, generation). A finding an earlier
// pass emitted that the current pass no longer derives -- the repo-less twin a
// pass without repository anchoring evidence produced -- must be tombstoned,
// or it stays visible on the query surface forever and defeats a suppression
// scoped to the anchored repository.
const (
	replaceSetLiveScope      = "scope:6831:replace-set"
	replaceSetLiveGeneration = "generation:6831:replace-set"
	replaceSetLiveCVE        = "CVE-2026-68310"
	replaceSetLivePackage    = "pkg:deb/debian/openssl"
	replaceSetLiveRepository = "repository:r_6831_anchor"
)

// replaceSetTokens hands out strictly increasing fencing tokens (#7142), like
// the production sequence, so passes built one after another are fresher than
// the ones before them and the historical "last pass wins" expectations hold.
var replaceSetTokens atomic.Int64

// replaceSetNextToken returns the next test fencing token.
func replaceSetNextToken() int64 { return replaceSetTokens.Add(1) }

const (
	replaceSetSecondScope      = "scope:6831:replace-set:second"
	replaceSetSecondGeneration = "generation:6831:replace-set:second"
)

func replaceSetSeedScope(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
  scope_id, scope_kind, source_system, source_key, collector_kind,
  partition_key, observed_at, ingested_at, status, payload
) VALUES ($1, 'vulnerability_intelligence', 'synthetic', $1, 'synthetic',
          $1, $2, $2, 'active', '{}'::jsonb)`,
		replaceSetLiveScope, replaceSetLiveNow,
	); err != nil {
		t.Fatalf("insert scope: %v", err)
	}
	for _, generation := range []struct{ id, status string }{
		{replaceSetLiveGeneration + ":prior", "superseded"},
		{replaceSetLiveGeneration, "active"},
	} {
		if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (
  generation_id, scope_id, trigger_kind, observed_at, ingested_at,
  status, activated_at, payload
) VALUES ($1, $2, 'synthetic', $3, $3, $4, $3, '{}'::jsonb)`,
			generation.id, replaceSetLiveScope, replaceSetLiveNow, generation.status,
		); err != nil {
			t.Fatalf("insert generation %s: %v", generation.id, err)
		}
	}
	if _, err := db.ExecContext(ctx,
		`UPDATE ingestion_scopes SET active_generation_id = $1 WHERE scope_id = $2`,
		replaceSetLiveGeneration, replaceSetLiveScope,
	); err != nil {
		t.Fatalf("activate generation: %v", err)
	}
}
