// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11031 disposable PostgreSQL 18 proof of the durable set-once finding first-seen stamp: a seeded NVD advisory with a known published_at drives the real finding build and the production writer, the publish-to-finding lag equals first-seen minus publish at the pinned write time, a rewrite with an advanced clock keeps the original stamp, a backfilled historical advisory is stamped but excluded from the steady-state cohort, and concurrent first claims of one key leave exactly one stamp row; enrolled in the live-postgres-readiness runner; wall time is logged, not gated
//eshu:readiness:env ESHU_POSTGRES_TEST_DSN ESHU_SUPPLY_CHAIN_IMPACT_PROOF_DSN ESHU_SUPPLY_CHAIN_IMPACT_PROOF_DISPOSABLE

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/reducer/packages/correlation"
)

// Failing-first proof for eshu-hq/eshu#11031 criterion 6 (arbiter fork
// ruling): the durable finding first-seen stamp, measured end to end.
//
// A seeded advisory with a known published_at drives the real finding build
// (supplychaincore.BuildSupplyChainImpactFindings) and the real production
// writer (PostgresSupplyChainImpactWriter) on a disposable database. The
// test asserts the publish-to-finding lag equals first-seen minus publish
// within the seeded bound, the stamp never moves on rewrite, a backfilled
// historical advisory is excluded from the steady-state cohort, and
// concurrent first claims of one key leave exactly one stamp row.
//
// Steady-state QA measurement per source starts at T0 once #9432 retires or
// its full-rotation census passes; until then osv measurement is observe-only
// and no budget is set from it. This proof covers the stamp and the cohort
// rule, not the QA budgets.

// firstSeenLiveCVE is the seeded advisory: NVD-published at a known instant,
// last-modified a day later, so the published-vs-lastModified differential is
// observable in the lag.
const (
	firstSeenLiveCVE       = "CVE-2026-11031"
	firstSeenLivePublished = "2026-11-20T10:00:00Z"
	firstSeenLiveModified  = "2026-11-21T15:30:00Z"
	firstSeenLivePackage   = "pkg:npm/example"
	firstSeenLiveRepo      = "repository:first-seen-11031"
	firstSeenLiveScopeA    = "scope:11031:first-seen-a"
	firstSeenLiveScopeB    = "scope:11031:first-seen-b"
	firstSeenLiveScopeC    = "scope:11031:first-seen-c"
	firstSeenLiveGenSuffix = "11031-first-seen-gen"
)

// firstSeenLiveT0 is the seeded steady-state cohort start: advisories
// published at or after T0 with a real stamp enter the cohort.
var firstSeenLiveT0 = time.Date(2026, time.November, 1, 0, 0, 0, 0, time.UTC)

// firstSeenLiveTokens hands out strictly increasing fencing tokens, like the
// production sequence, so later passes are fresher than earlier ones.
var firstSeenLiveTokens atomic.Int64

func firstSeenLiveNextToken() int64 { return firstSeenLiveTokens.Add(1) }

func firstSeenLiveWriter(db *sql.DB, now time.Time) supplychaincore.PostgresSupplyChainImpactWriter {
	return supplychaincore.PostgresSupplyChainImpactWriter{
		DB:  postgres.SupplyChainImpactBeginner{Beginner: postgres.SQLDB{DB: db}},
		Now: func() time.Time { return now },
	}
}

// firstSeenLiveEnvelopes seeds one owned-package CVE with a known NVD
// publish instant, a later lastModified, and an explicit source, so the
// build must attribute the publish instant to NVD.
func firstSeenLiveEnvelopes(cveID, publishedAt, modifiedAt string) []facts.Envelope {
	return []facts.Envelope{
		{
			FactID:   "cve-first-seen-" + cveID,
			FactKind: chain.VulnerabilityCVEFactKind,
			Payload: map[string]any{
				"cve_id":       cveID,
				"advisory_id":  cveID,
				"source":       "nvd",
				"cvss_score":   7.5,
				"published_at": publishedAt,
				"modified_at":  modifiedAt,
			},
		},
		{
			FactID:   "affected-first-seen-" + cveID,
			FactKind: chain.VulnerabilityAffectedPackageFactKind,
			Payload: map[string]any{
				"cve_id":            cveID,
				"advisory_id":       cveID,
				"package_id":        firstSeenLivePackage,
				"ecosystem":         "npm",
				"package_name":      "example",
				"affected_versions": []any{"1.2.3"},
				"fixed_versions":    []any{"1.3.0"},
			},
		},
		{
			FactID:   "consume-first-seen-" + cveID,
			FactKind: correlation.PackageConsumptionFactKind,
			Payload: map[string]any{
				"package_id":        firstSeenLivePackage,
				"relationship_kind": "consumption",
				"repository_id":     firstSeenLiveRepo,
				"dependency_range":  "1.2.3",
				"canonical_writes":  1,
				"evidence_fact_ids": []any{"manifest-lock-11031"},
			},
		},
	}
}

func mustFirstSeenLiveFindings(t *testing.T, cveID, publishedAt, modifiedAt string) []supplychaincore.SupplyChainImpactFinding {
	t.Helper()
	findings := supplychaincore.BuildSupplyChainImpactFindings(firstSeenLiveEnvelopes(cveID, publishedAt, modifiedAt))
	if len(findings) != 1 {
		t.Fatalf("len(findings) = %d, want 1: %#v", len(findings), findings)
	}
	return findings
}

// replaceSetSeedScopeForFirstSeen seeds one scope and its active generation
// the way the replace-set proof does, parameterized for this proof's scopes.
// firstSeenLiveGenFor names the generation per scope: generation ids are
// globally unique, so sibling scopes cannot share one.
func firstSeenLiveGenFor(scope string) string { return scope + ":" + firstSeenLiveGenSuffix }

func replaceSetSeedScopeForFirstSeen(t *testing.T, ctx context.Context, db *sql.DB, scope string) {
	t.Helper()
	now := time.Date(2026, 11, 24, 7, 0, 0, 0, time.UTC)
	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
  scope_id, scope_kind, source_system, source_key, collector_kind,
  partition_key, observed_at, ingested_at, status, payload
) VALUES ($1, 'vulnerability_intelligence', 'synthetic', $1, 'synthetic',
          $1, $2, $2, 'active', '{}'::jsonb)`,
		scope, now,
	); err != nil {
		t.Fatalf("insert scope: %v", err)
	}
	for _, generation := range []struct{ id, status string }{
		{firstSeenLiveGenFor(scope), "active"},
	} {
		if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (
  generation_id, scope_id, trigger_kind, observed_at, ingested_at,
  status, activated_at, payload
) VALUES ($1, $2, 'synthetic', $3, $3, $4, $3, '{}'::jsonb)`,
			generation.id, scope, now, generation.status,
		); err != nil {
			t.Fatalf("insert generation %s: %v", generation.id, err)
		}
	}
	if _, err := db.ExecContext(ctx,
		`UPDATE ingestion_scopes SET active_generation_id = $1 WHERE scope_id = $2`,
		firstSeenLiveGenFor(scope), scope,
	); err != nil {
		t.Fatalf("activate generation: %v", err)
	}
}

// firstSeenLivePayload reads one live finding payload back from the supports
// table, the only store of the writer's findings since #10880 PR-C2.
func firstSeenLivePayload(t *testing.T, ctx context.Context, db *sql.DB, scopeID, genID, cveID string) (stableKey string, provenance map[string]any) {
	t.Helper()
	var payloadText string
	if err := db.QueryRowContext(ctx, `
SELECT stable_fact_key, payload::text FROM supply_chain_impact_finding_supports
WHERE scope_id = $1 AND generation_id = $2 AND cve_id = $3`,
		scopeID, genID, cveID).Scan(&stableKey, &payloadText); err != nil {
		t.Fatalf("read live finding payload: %v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(payloadText), &payload); err != nil {
		t.Fatalf("unmarshal live finding payload: %v", err)
	}
	raw, ok := payload["provenance"].(map[string]any)
	if !ok {
		t.Fatalf("live finding payload has no provenance map: %s", payloadText)
	}
	return stableKey, raw
}

// firstSeenLiveStampRow reads the durable stamp-table row for one stable key.
func firstSeenLiveStampRow(t *testing.T, ctx context.Context, db *sql.DB, stableKey string) (time.Time, string) {
	t.Helper()
	var at time.Time
	var source string
	if err := db.QueryRowContext(ctx, `
SELECT first_seen_at, publish_source FROM supply_chain_impact_finding_first_seen
WHERE stable_fact_key = $1`, stableKey).Scan(&at, &source); err != nil {
		t.Fatalf("read first-seen stamp row: %v", err)
	}
	return at, source
}

func firstSeenLiveStampCount(t *testing.T, ctx context.Context, db *sql.DB, stableKey string) int {
	t.Helper()
	var n int
	if err := db.QueryRowContext(ctx, `
SELECT count(*) FROM supply_chain_impact_finding_first_seen WHERE stable_fact_key = $1`, stableKey).Scan(&n); err != nil {
		t.Fatalf("count first-seen stamp rows: %v", err)
	}
	return n
}

func firstSeenLiveWrite(t *testing.T, ctx context.Context, db *sql.DB, scopeID string, now time.Time, findings []supplychaincore.SupplyChainImpactFinding) {
	genID := firstSeenLiveGenFor(scopeID)
	t.Helper()
	writer := firstSeenLiveWriter(db, now)
	write := supplychaincore.SupplyChainImpactWrite{
		FencingToken: firstSeenLiveNextToken(),
		IntentID:     "intent:11031:first-seen",
		ScopeID:      scopeID,
		GenerationID: genID,
		SourceSystem: "vulnerability_intelligence",
		Cause:        "synthetic #11031 first-seen proof",
		Findings:     findings,
	}
	if _, err := writer.WriteSupplyChainImpactFindings(ctx, write); err != nil {
		t.Fatalf("write findings: %v", err)
	}
}

func TestSupplyChainImpactFirstSeenStamp11031Live(t *testing.T) {
	_ = supplyChainImpactLiveDSN(t, "#11031 first-seen stamp proof")
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	t.Cleanup(cancel)
	db := openAdvisorySuppressionIsolatedDB(t)
	t.Cleanup(func() { _ = db.Close() })
	for _, scope := range []string{firstSeenLiveScopeA, firstSeenLiveScopeB, firstSeenLiveScopeC} {
		replaceSetSeedScopeForFirstSeen(t, ctx, db, scope)
	}

	published, err := time.Parse(time.RFC3339, firstSeenLivePublished)
	if err != nil {
		t.Fatalf("parse seeded published_at: %v", err)
	}

	// Pass 1: the seeded advisory drives the real build and the real writer.
	// The lag equals first-seen minus publish within the seeded bound, and
	// the publish instant is credited to NVD.
	firstWrite := time.Date(2026, time.November, 24, 8, 0, 0, 0, time.UTC)
	firstSeenLiveWrite(t, ctx, db, firstSeenLiveScopeA, firstWrite,
		mustFirstSeenLiveFindings(t, firstSeenLiveCVE, firstSeenLivePublished, firstSeenLiveModified))

	stableKey, provenance := firstSeenLivePayload(t, ctx, db, firstSeenLiveScopeA, firstSeenLiveGenFor(firstSeenLiveScopeA), firstSeenLiveCVE)
	rawStamp, ok := provenance["first_seen_at"].(string)
	if !ok {
		t.Fatalf("provenance has no first_seen_at string: %#v", provenance)
	}
	stamp, err := time.Parse(time.RFC3339Nano, rawStamp)
	if err != nil {
		t.Fatalf("parse first_seen_at %q: %v", rawStamp, err)
	}
	if !stamp.Equal(firstWrite) {
		t.Fatalf("first_seen_at = %v, want write-time %v", stamp, firstWrite)
	}
	if got, _ := provenance["selected_publish_source"].(string); got != "nvd" {
		t.Fatalf("selected_publish_source = %q, want nvd", got)
	}
	tableStamp, tableSource := firstSeenLiveStampRow(t, ctx, db, stableKey)
	if !tableStamp.Equal(firstWrite) || tableSource != "nvd" {
		t.Fatalf("stamp table = (%v, %q), want (%v, nvd)", tableStamp, tableSource, firstWrite)
	}
	lag := stamp.Sub(published)
	if want := firstWrite.Sub(published); lag != want {
		t.Fatalf("lag = %v, want first-seen minus publish = %v", lag, want)
	}
	t.Logf("lag = %v for %s (publish %v, first-seen %v)", lag, firstSeenLiveCVE, published, stamp)

	verdict := supplychaincore.ClassifyPublishCohortSample(firstSeenLivePublished, stamp, firstSeenLiveT0)
	if !verdict.InCohort || verdict.Lag != lag {
		t.Fatalf("steady-state verdict = %+v, want in-cohort with lag %v", verdict, lag)
	}

	// Pass 2 (rewrite with the clock advanced): the durable stamp never
	// moves, so the lag is stable across rewrites.
	secondWrite := firstWrite.Add(45 * time.Minute)
	firstSeenLiveWrite(t, ctx, db, firstSeenLiveScopeA, secondWrite,
		mustFirstSeenLiveFindings(t, firstSeenLiveCVE, firstSeenLivePublished, firstSeenLiveModified))
	_, provenance2 := firstSeenLivePayload(t, ctx, db, firstSeenLiveScopeA, firstSeenLiveGenFor(firstSeenLiveScopeA), firstSeenLiveCVE)
	rawStamp2, ok := provenance2["first_seen_at"].(string)
	if !ok {
		t.Fatalf("rewrite provenance has no first_seen_at: %#v", provenance2)
	}
	stamp2, err := time.Parse(time.RFC3339Nano, rawStamp2)
	if err != nil {
		t.Fatalf("parse rewritten first_seen_at %q: %v", rawStamp2, err)
	}
	if !stamp2.Equal(firstWrite) {
		t.Fatalf("stamp moved to %v on rewrite at %v, want set-once %v", stamp2, secondWrite, firstWrite)
	}
	if n := firstSeenLiveStampCount(t, ctx, db, stableKey); n != 1 {
		t.Fatalf("stamp rows for key = %d, want exactly 1", n)
	}

	// Seeded-violation pair: a backfilled historical advisory is stamped
	// (the write path treats every identity alike) but excluded from the
	// steady-state cohort: it measures fleet age, not publish-to-finding.
	const backfillCVE = "CVE-2023-11031"
	firstSeenLiveWrite(t, ctx, db, firstSeenLiveScopeA, secondWrite,
		mustFirstSeenLiveFindings(t, backfillCVE, "2023-04-11T09:00:00Z", "2023-04-12T09:00:00Z"))
	backfillKey, _ := firstSeenLivePayload(t, ctx, db, firstSeenLiveScopeA, firstSeenLiveGenFor(firstSeenLiveScopeA), backfillCVE)
	backfillStamp, _ := firstSeenLiveStampRow(t, ctx, db, backfillKey)
	backfillVerdict := supplychaincore.ClassifyPublishCohortSample("2023-04-11T09:00:00Z", backfillStamp, firstSeenLiveT0)
	if backfillVerdict.InCohort {
		t.Fatalf("backfilled advisory verdict = %+v, want excluded from the steady-state cohort", backfillVerdict)
	}
	if backfillVerdict.ExclusionReason != supplychaincore.PublishCohortExclusionBackfill {
		t.Fatalf("backfill exclusion reason = %q, want backfill", backfillVerdict.ExclusionReason)
	}
	t.Logf("backfilled %s excluded: reason=%q", backfillCVE, backfillVerdict.ExclusionReason)

	// Concurrent first claims of one fresh key from two scopes leave exactly
	// one stamp row, and both payload stamps equal the table stamp: the
	// set-once write is idempotent under concurrency.
	const raceCVE = "CVE-2026-11032"
	raceWrite := secondWrite.Add(time.Hour)
	// Built once on the test goroutine: testing.Fatalf stays legal, and both
	// racers claim the identical logical finding.
	raceFindings := mustFirstSeenLiveFindings(t, raceCVE, firstSeenLivePublished, firstSeenLiveModified)
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i, scope := range []string{firstSeenLiveScopeB, firstSeenLiveScopeC} {
		wg.Add(1)
		go func(i int, scope string) {
			defer wg.Done()
			writer := firstSeenLiveWriter(db, raceWrite)
			write := supplychaincore.SupplyChainImpactWrite{
				FencingToken: firstSeenLiveNextToken(),
				IntentID:     "intent:11031:first-seen-race",
				ScopeID:      scope,
				GenerationID: firstSeenLiveGenFor(scope),
				SourceSystem: "vulnerability_intelligence",
				Cause:        "synthetic #11031 first-seen race proof",
				Findings:     raceFindings,
			}
			_, errs[i] = writer.WriteSupplyChainImpactFindings(ctx, write)
		}(i, scope)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("concurrent write %d: %v", i, err)
		}
	}
	raceKey, _ := firstSeenLivePayload(t, ctx, db, firstSeenLiveScopeB, firstSeenLiveGenFor(firstSeenLiveScopeB), raceCVE)
	if n := firstSeenLiveStampCount(t, ctx, db, raceKey); n != 1 {
		t.Fatalf("concurrent stamp rows for key = %d, want exactly 1", n)
	}
	raceTableStamp, _ := firstSeenLiveStampRow(t, ctx, db, raceKey)
	for _, scope := range []string{firstSeenLiveScopeB, firstSeenLiveScopeC} {
		_, prov := firstSeenLivePayload(t, ctx, db, scope, firstSeenLiveGenFor(scope), raceCVE)
		raw, ok := prov["first_seen_at"].(string)
		if !ok {
			t.Fatalf("scope %s provenance has no first_seen_at: %#v", scope, prov)
		}
		got, err := time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			t.Fatalf("parse scope %s first_seen_at: %v", scope, err)
		}
		if !got.Equal(raceTableStamp) {
			t.Fatalf("scope %s stamp %v != table stamp %v", scope, got, raceTableStamp)
		}
	}

	// #12883: claiming a durable first-seen stamp whose stable_fact_key exceeds
	// the B-tree v4 2,704-byte index-tuple limit (>6 KB high-entropy key)
	// succeeds without SQLSTATE 54000, stores its stamp under the bounded
	// sha256:<hex> storage key, maps the returned stamp back to the caller's
	// raw stable_fact_key, and preserves set-once idempotency across rewrites
	// while keeping normal <=1024-byte keys verbatim.
	t.Run("oversized_key_hashed_12883", func(t *testing.T) {
		var rangeBuf strings.Builder
		for i := range 220 {
			h := sha256.Sum256([]byte(fmt.Sprintf("pypi-range-clause-%d", i)))
			fmt.Fprintf(&rangeBuf, ">=1.%d.0+v%s,<1.%d.1||", i, hex.EncodeToString(h[:8]), i)
		}
		oversizedKey := "supply_chain_impact:CVE-2026-12883:CVE-2026-12883:pypi://pypi.org/simple/cryptography:pkg:pypi/cryptography::::" + rangeBuf.String() + ":affected_exact:repository:r_12883:"
		if len(oversizedKey) <= 6000 {
			t.Fatalf("len(oversizedKey) = %d, want > 6000 bytes to exceed B-tree v4 limit", len(oversizedKey))
		}
		shortKey := "supply_chain_impact:CVE-2026-12883:CVE-2026-12883:pypi://pypi.org/simple/short:pkg:pypi/short:::==1.0.0:affected_exact:repository:r_12883:"

		beginner := postgres.SupplyChainImpactBeginner{Beginner: postgres.SQLDB{DB: db}}
		claimOnce := func(now time.Time) map[string]supplychaincore.FirstSeenStamp {
			tx, err := beginner.BeginSupplyChainImpactTx(ctx)
			if err != nil {
				t.Fatalf("BeginSupplyChainImpactTx(): %v", err)
			}
			defer func() { _ = tx.Rollback() }()
			store, ok := tx.(supplychaincore.SupplyChainImpactFirstSeenStore)
			if !ok {
				t.Fatalf("tx %T does not implement SupplyChainImpactFirstSeenStore", tx)
			}
			stamps, err := store.ClaimSupplyChainImpactFirstSeen(ctx, []supplychaincore.SupplyChainImpactFirstSeenClaim{
				{StableKey: oversizedKey, OfferedAt: now, PublishSource: "osv"},
				{StableKey: shortKey, OfferedAt: now, PublishSource: "nvd"},
			}, now)
			if err != nil {
				t.Fatalf("ClaimSupplyChainImpactFirstSeen(): %v", err)
			}
			if err := tx.Commit(); err != nil {
				t.Fatalf("Commit(): %v", err)
			}
			return stamps
		}

		oversizedFirstWrite := time.Date(2026, time.November, 24, 9, 0, 0, 0, time.UTC)
		stamps1 := claimOnce(oversizedFirstWrite)
		if got := stamps1[oversizedKey]; !got.FirstSeenAt.Equal(oversizedFirstWrite) || got.PublishSource != "osv" {
			t.Fatalf("stamps1[oversizedKey] = %+v, want (%v, osv)", got, oversizedFirstWrite)
		}
		if got := stamps1[shortKey]; !got.FirstSeenAt.Equal(oversizedFirstWrite) || got.PublishSource != "nvd" {
			t.Fatalf("stamps1[shortKey] = %+v, want (%v, nvd)", got, oversizedFirstWrite)
		}

		digest := sha256.Sum256([]byte(oversizedKey))
		storageKey := "sha256:" + hex.EncodeToString(digest[:])
		tableStamp, tableSource := firstSeenLiveStampRow(t, ctx, db, storageKey)
		if !tableStamp.Equal(oversizedFirstWrite) || tableSource != "osv" {
			t.Fatalf("hashed stamp row = (%v, %q), want (%v, osv)", tableStamp, tableSource, oversizedFirstWrite)
		}
		shortStamp, shortSource := firstSeenLiveStampRow(t, ctx, db, shortKey)
		if !shortStamp.Equal(oversizedFirstWrite) || shortSource != "nvd" {
			t.Fatalf("inline stamp row = (%v, %q), want (%v, nvd)", shortStamp, shortSource, oversizedFirstWrite)
		}

		// Rewrite at a later time: set-once stamp must not move and row count stays 1.
		oversizedSecondWrite := oversizedFirstWrite.Add(30 * time.Minute)
		stamps2 := claimOnce(oversizedSecondWrite)
		if got := stamps2[oversizedKey]; !got.FirstSeenAt.Equal(oversizedFirstWrite) || got.PublishSource != "osv" {
			t.Fatalf("rewrite stamps2[oversizedKey] = %+v, want set-once (%v, osv)", got, oversizedFirstWrite)
		}
		if n := firstSeenLiveStampCount(t, ctx, db, storageKey); n != 1 {
			t.Fatalf("stamp rows for hashed storage key = %d, want 1", n)
		}
	})

	// #13212: a canonical CVE claim carrying prior alias keys inherits the
	// earliest alias stamp atomically on first canonical claim, and an
	// already-stamped canonical key keeps its stored stamp.
	t.Run("alias_to_cve_fallback_inheritance_13212", func(t *testing.T) {
		beginner := postgres.SupplyChainImpactBeginner{Beginner: postgres.SQLDB{DB: db}}
		claim := func(now time.Time, claims []supplychaincore.SupplyChainImpactFirstSeenClaim) map[string]supplychaincore.FirstSeenStamp {
			tx, err := beginner.BeginSupplyChainImpactTx(ctx)
			if err != nil {
				t.Fatalf("BeginSupplyChainImpactTx(): %v", err)
			}
			defer func() { _ = tx.Rollback() }()
			store, ok := tx.(supplychaincore.SupplyChainImpactFirstSeenStore)
			if !ok {
				t.Fatalf("tx %T does not implement SupplyChainImpactFirstSeenStore", tx)
			}
			stamps, err := store.ClaimSupplyChainImpactFirstSeen(ctx, claims, now)
			if err != nil {
				t.Fatalf("ClaimSupplyChainImpactFirstSeen(): %v", err)
			}
			if err := tx.Commit(); err != nil {
				t.Fatalf("Commit(): %v", err)
			}
			return stamps
		}
		aliasKey := "supply_chain_impact:CVE-2026-13212:GHSA-aaaa:pkg:npm/example:::1.2.3:affected_exact:repository:example:"
		aliasNoCVEKey := "supply_chain_impact::GHSA-aaaa:pkg:npm/example:::1.2.3:affected_exact:repository:example:"
		canonicalKey := "supply_chain_impact:CVE-2026-13212:CVE-2026-13212:pkg:npm/example:::1.2.3:affected_exact:repository:example:"
		aliasAt := time.Date(2026, time.December, 2, 8, 0, 0, 0, time.UTC)
		claim(aliasAt, []supplychaincore.SupplyChainImpactFirstSeenClaim{
			{StableKey: aliasNoCVEKey, PublishSource: "ghsa"},
			{StableKey: aliasKey, PublishSource: "nvd", OfferedAt: aliasAt.Add(24 * time.Hour)},
		})
		now := aliasAt.Add(96 * time.Hour)
		stamps := claim(now, []supplychaincore.SupplyChainImpactFirstSeenClaim{
			{StableKey: canonicalKey, PublishSource: "osv", FallbackKeys: []string{aliasKey, aliasNoCVEKey}},
		})
		if got := stamps[canonicalKey]; !got.FirstSeenAt.Equal(aliasAt) || got.PublishSource != "ghsa" {
			t.Fatalf("canonical stamp = %+v, want earliest alias (%v, ghsa)", got, aliasAt)
		}
		tableAt, tableSource := firstSeenLiveStampRow(t, ctx, db, canonicalKey)
		if !tableAt.Equal(aliasAt) || tableSource != "ghsa" {
			t.Fatalf("canonical table row = (%v, %q), want (%v, ghsa)", tableAt, tableSource, aliasAt)
		}
		// Even a strictly earlier fallback never overwrites an existing canonical row.
		earlierAliasKey := "supply_chain_impact:CVE-2026-13212:GHSA-earlier:pkg:npm/example:::1.2.3:affected_exact:repository:example:"
		claim(aliasAt.Add(-24*time.Hour), []supplychaincore.SupplyChainImpactFirstSeenClaim{
			{StableKey: earlierAliasKey, PublishSource: "osv"},
		})
		again := claim(now.Add(time.Hour), []supplychaincore.SupplyChainImpactFirstSeenClaim{
			{StableKey: canonicalKey, PublishSource: "osv", FallbackKeys: []string{earlierAliasKey, aliasKey, aliasNoCVEKey}},
		})
		if got := again[canonicalKey]; !got.FirstSeenAt.Equal(aliasAt) || got.PublishSource != "ghsa" {
			t.Fatalf("re-claim stamp = %+v, want unchanged (%v, ghsa) despite earlier fallback", got, aliasAt)
		}
		if n := firstSeenLiveStampCount(t, ctx, db, canonicalKey); n != 1 {
			t.Fatalf("canonical stamp rows = %d, want 1", n)
		}

		// End-to-end production path: BuildSupplyChainImpactFindings ->
		// PostgresSupplyChainImpactWriter across a Day-1 pure GHSA advisory
		// (empty cve_id -> CVEID==AdvisoryID==GHSA) and a Day-2 CVE-assigned
		// canonical finding, proving Day-2 inherits Day-1's durable stamp.
		const (
			delayAlias     = "GHSA-delay-live-13212"
			delayCVE       = "CVE-2026-13212"
			delayScopeDay1 = "scope:13212:delayed-cve-day1"
			delayScopeDay2 = "scope:13212:delayed-cve-day2"
		)
		replaceSetSeedScopeForFirstSeen(t, ctx, db, delayScopeDay1)
		replaceSetSeedScopeForFirstSeen(t, ctx, db, delayScopeDay2)
		day1 := time.Date(2026, time.December, 15, 22, 0, 0, 0, time.UTC)
		day2 := day1.Add(96 * time.Hour)
		day1Findings := supplychaincore.BuildSupplyChainImpactFindings([]facts.Envelope{
			{
				FactID:   "ghsa-delay-day1",
				FactKind: chain.VulnerabilityCVEFactKind,
				Payload: map[string]any{
					"cve_id":       "",
					"advisory_id":  delayAlias,
					"source":       "ghsa",
					"cvss_score":   7.5,
					"published_at": "2026-12-15T21:00:00Z",
					"modified_at":  "2026-12-15T21:05:00Z",
					"aliases":      []any{delayAlias},
				},
			},
			{
				FactID:   "affected-delay-day1",
				FactKind: chain.VulnerabilityAffectedPackageFactKind,
				Payload: map[string]any{
					"cve_id":            delayAlias,
					"advisory_id":       delayAlias,
					"source":            "ghsa",
					"package_id":        firstSeenLivePackage,
					"ecosystem":         "npm",
					"package_name":      "example",
					"affected_versions": []any{"1.2.3"},
					"fixed_versions":    []any{"1.3.0"},
				},
			},
			{
				FactID:   "consume-delay-day1",
				FactKind: correlation.PackageConsumptionFactKind,
				Payload: map[string]any{
					"package_id":        firstSeenLivePackage,
					"relationship_kind": "consumption",
					"repository_id":     firstSeenLiveRepo,
					"dependency_range":  "1.2.3",
					"canonical_writes":  1,
					"evidence_fact_ids": []any{"manifest-lock-13212"},
				},
			},
		})
		if len(day1Findings) != 1 || day1Findings[0].CVEID != delayAlias || day1Findings[0].AdvisoryID != delayAlias {
			t.Fatalf("day1 findings = %#v, want pure GHSA finding", day1Findings)
		}
		firstSeenLiveWrite(t, ctx, db, delayScopeDay1, day1, day1Findings)

		day2Findings := supplychaincore.BuildSupplyChainImpactFindings([]facts.Envelope{
			{
				FactID:   "ghsa-delay-day2",
				FactKind: chain.VulnerabilityCVEFactKind,
				Payload: map[string]any{
					"cve_id":       delayCVE,
					"advisory_id":  delayAlias,
					"source":       "ghsa",
					"cvss_score":   7.5,
					"published_at": "2026-12-15T21:00:00Z",
					"modified_at":  "2026-12-15T21:05:00Z",
					"aliases":      []any{delayCVE, delayAlias},
				},
			},
			{
				FactID:   "affected-delay-day2",
				FactKind: chain.VulnerabilityAffectedPackageFactKind,
				Payload: map[string]any{
					"cve_id":            delayCVE,
					"advisory_id":       delayAlias,
					"source":            "ghsa",
					"package_id":        firstSeenLivePackage,
					"ecosystem":         "npm",
					"package_name":      "example",
					"affected_versions": []any{"1.2.3"},
					"fixed_versions":    []any{"1.3.0"},
				},
			},
			{
				FactID:   "consume-delay-day2",
				FactKind: correlation.PackageConsumptionFactKind,
				Payload: map[string]any{
					"package_id":        firstSeenLivePackage,
					"relationship_kind": "consumption",
					"repository_id":     firstSeenLiveRepo,
					"dependency_range":  "1.2.3",
					"canonical_writes":  1,
					"evidence_fact_ids": []any{"manifest-lock-13212"},
				},
			},
		})
		if len(day2Findings) != 1 || day2Findings[0].CVEID != delayCVE || day2Findings[0].AdvisoryID != delayCVE {
			t.Fatalf("day2 findings = %#v, want canonical CVE finding", day2Findings)
		}
		firstSeenLiveWrite(t, ctx, db, delayScopeDay2, day2, day2Findings)

		day2StableKey, day2Prov := firstSeenLivePayload(t, ctx, db, delayScopeDay2, firstSeenLiveGenFor(delayScopeDay2), delayCVE)
		rawDay2At, _ := day2Prov["first_seen_at"].(string)
		gotDay2At, err := time.Parse(time.RFC3339Nano, rawDay2At)
		if err != nil {
			t.Fatalf("parse day2 first_seen_at %q: %v", rawDay2At, err)
		}
		gotDay2Src, _ := day2Prov["selected_publish_source"].(string)
		if !gotDay2At.Equal(day1) || gotDay2Src != "ghsa" {
			t.Fatalf("day2 persisted stamp = (%v, %q), want inherited day1 (%v, ghsa)", gotDay2At, gotDay2Src, day1)
		}
		day2TableAt, day2TableSource := firstSeenLiveStampRow(t, ctx, db, day2StableKey)
		if !day2TableAt.Equal(day1) || day2TableSource != "ghsa" {
			t.Fatalf("day2 table stamp = (%v, %q), want inherited day1 (%v, ghsa)", day2TableAt, day2TableSource, day1)
		}
	})
}
