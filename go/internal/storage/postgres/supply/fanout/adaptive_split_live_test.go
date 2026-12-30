// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fanout_test

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	supplyfanout "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/fanout"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

const (
	adaptSplitOwn   = "adapt:own"
	adaptSplitTomb  = "adapt:tomb-only"
	adaptSplitHot   = "CVE-2026-9901"
	adaptSplitWarm  = "CVE-2026-9902"
	adaptSplitCold1 = "CVE-2026-9903"
	adaptSplitCold2 = "CVE-2026-9904"
	adaptSplitCold3 = "CVE-2026-9905"
	adaptSplitMbr   = "GHSA-adapt-9901"
)

// adaptSplitSeedFixture seeds a hot-CVE holder fan-out fixture: a hot CVE
// with 2,000 live holder rows, a warm CVE, a member-flavored id, three cold
// ids, and the exclusion edges (own-scope live rows, tombstoned hot rows).
// Background rows carry distinct ids so only the named ids concentrate.
func adaptSplitSeedFixture(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	holders := []string{"adapt:hold-a", "adapt:hold-b", "adapt:hold-c"}
	fanOutSeedScope(t, ctx, db, adaptSplitOwn, "g1")
	fanOutSeedScope(t, ctx, db, adaptSplitTomb, "g1")
	for _, scope := range holders {
		fanOutSeedScope(t, ctx, db, scope, "g1")
	}

	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, schema_version, collector_kind,
  source_confidence, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
SELECT 'adapt:bg:' || scopes.scope_id || ':' || g, scopes.scope_id, scopes.active_generation_id, $1, fact_domain_family($1),
  'adapt:bg:' || g, '1.0.0', 'synthetic', 'reported', 'synthetic', 'adapt:bg', now(), now(), false,
  jsonb_build_object(
    'cve_id', 'CVE-2026-' || lpad((g % 40000)::text, 5, '0'),
    'advisory_id', 'GHSA-adapt-' || lpad((g % 40000)::text, 5, '0'),
    'impact_status', 'active')
FROM (SELECT scope_id, active_generation_id FROM ingestion_scopes WHERE scope_id LIKE 'adapt:%') scopes
CROSS JOIN generate_series(1, 8000) g`, facts.ReducerSupplyChainImpactFindingFactKind); err != nil {
		t.Fatalf("seed background findings: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, schema_version, collector_kind,
  source_confidence, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
SELECT 'adapt:hot:' || scopes.scope_id || ':' || g, scopes.scope_id, scopes.active_generation_id, $1, fact_domain_family($1),
  'adapt:hot:' || g, '1.0.0', 'synthetic', 'reported', 'synthetic', 'adapt:hot', now(), now(), false,
  jsonb_build_object(
    'cve_id', $2::text,
    'advisory_id', 'GHSA-adapt-distinct-' || lpad(g::text, 5, '0'),
    'impact_status', 'active')
FROM (SELECT scope_id, active_generation_id FROM ingestion_scopes WHERE scope_id IN ('adapt:hold-a', 'adapt:hold-b')) scopes
CROSS JOIN generate_series(1, 1000) g`, facts.ReducerSupplyChainImpactFindingFactKind, adaptSplitHot); err != nil {
		t.Fatalf("seed hot CVE findings: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, schema_version, collector_kind,
  source_confidence, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
SELECT 'adapt:warm:' || scopes.scope_id || ':' || g, scopes.scope_id, scopes.active_generation_id, $1, fact_domain_family($1),
  'adapt:warm:' || g, '1.0.0', 'synthetic', 'reported', 'synthetic', 'adapt:warm', now(), now(), false,
  jsonb_build_object(
    'cve_id', $2::text,
    'advisory_id', 'GHSA-adapt-distinct-w-' || lpad(g::text, 5, '0'),
    'impact_status', 'active')
FROM (SELECT scope_id, active_generation_id FROM ingestion_scopes WHERE scope_id IN ('adapt:hold-a', 'adapt:hold-c')) scopes
CROSS JOIN generate_series(1, 35) g`, facts.ReducerSupplyChainImpactFindingFactKind, adaptSplitWarm); err != nil {
		t.Fatalf("seed warm CVE findings: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, schema_version, collector_kind,
  source_confidence, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
SELECT 'adapt:mbr:' || scopes.scope_id || ':' || g, scopes.scope_id, scopes.active_generation_id, $1, fact_domain_family($1),
  'adapt:mbr:' || g, '1.0.0', 'synthetic', 'reported', 'synthetic', 'adapt:mbr', now(), now(), false,
  jsonb_build_object(
    'cve_id', 'CVE-2026-distinct-m-' || lpad(g::text, 5, '0'),
    'advisory_id', 'GHSA-adapt-distinct-m-' || lpad(g::text, 5, '0'),
    'impact_status', 'active',
    'provenance', jsonb_build_object('advisory_group_members', jsonb_build_array($2::text)))
FROM (SELECT scope_id, active_generation_id FROM ingestion_scopes WHERE scope_id = 'adapt:hold-b') scopes
CROSS JOIN generate_series(1, 100) g`, facts.ReducerSupplyChainImpactFindingFactKind, adaptSplitMbr); err != nil {
		t.Fatalf("seed member findings: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, schema_version, collector_kind,
  source_confidence, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
SELECT 'adapt:cold:' || s.scope_id || ':' || g, s.scope_id, s.active_generation_id, $1, fact_domain_family($1),
  'adapt:cold:' || g, '1.0.0', 'synthetic', 'reported', 'synthetic', 'adapt:cold', now(), now(), false,
  jsonb_build_object(
    'cve_id', (ARRAY[$2::text, $3::text, $4::text])[((g - 1) % 3) + 1],
    'advisory_id', 'GHSA-adapt-distinct-c-' || lpad(g::text, 5, '0'),
    'impact_status', 'active')
FROM (SELECT scope_id, active_generation_id FROM ingestion_scopes WHERE scope_id = 'adapt:hold-c') s
CROSS JOIN generate_series(1, 6) g`, facts.ReducerSupplyChainImpactFindingFactKind,
		adaptSplitCold1, adaptSplitCold2, adaptSplitCold3); err != nil {
		t.Fatalf("seed cold findings: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, schema_version, collector_kind,
  source_confidence, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
SELECT 'adapt:edge:' || s.scope_id || ':' || g, s.scope_id, s.active_generation_id, $1, fact_domain_family($1),
  'adapt:edge:' || g, '1.0.0', 'synthetic', 'reported', 'synthetic', 'adapt:edge', now(), now(),
  s.scope_id = $3,
  jsonb_build_object('cve_id', $2::text, 'advisory_id', 'GHSA-adapt-edge', 'impact_status', 'active')
FROM (SELECT scope_id, active_generation_id FROM ingestion_scopes
      WHERE scope_id IN ($4, $3)) s
CROSS JOIN generate_series(1, 5) g`, facts.ReducerSupplyChainImpactFindingFactKind,
		adaptSplitHot, adaptSplitTomb, adaptSplitOwn); err != nil {
		t.Fatalf("seed exclusion edges: %v", err)
	}
	if _, err := db.ExecContext(ctx, `VACUUM (ANALYZE) fact_records`); err != nil {
		t.Fatalf("vacuum analyze: %v", err)
	}
}

// TestHolderAdaptiveSplitRowIdentityLive is the #10643 row-identity proof:
// the scope set of one 5-id holder statement equals the union of the five
// singleton statements, in both EXCEPT directions, on a hot-CVE fixture with
// the exclusion edges. Both sides call the shipped
// FindSupplyChainImpactHoldersQuery constant — the singleton side by parameter
// restriction, so a change to the query shape cannot skew one side — and the
// byte-prefix guard pins the MATERIALIZED premise the proof relies on.
func TestHolderAdaptiveSplitRowIdentityLive(t *testing.T) {
	ctx, db := fanOutLiveDB(t)
	trimmed := strings.TrimSpace(supplyfanout.FindSupplyChainImpactHoldersQuery)
	if !strings.HasPrefix(trimmed, holderCoveringCTEHead) {
		t.Fatal("derived split is not a byte-prefix of the shipped constant")
	}
	// The fixture plants frozen finding facts, so it runs in a scoped
	// postgresproof.SeedFindingFacts window: the proof database stays armed
	// and the holder reads under test run armed.
	postgresproof.SeedFindingFacts(t, db, func() {
		adaptSplitSeedFixture(t, ctx, db)
	})
	// The statement answers from the supports table (#11197): settle them.
	settleSupplyChainImpactSupports(t, ctx, db)

	ids := []string{adaptSplitHot, adaptSplitWarm, adaptSplitCold1, adaptSplitCold2, adaptSplitCold3}
	startMulti := time.Now()
	want := queryScopes(t, ctx, db, supplyfanout.FindSupplyChainImpactHoldersQuery, ids, adaptSplitOwn)
	multiElapsed := time.Since(startMulti)

	var singles []string
	var singleElapsed, singleMax time.Duration
	for _, id := range ids {
		start := time.Now()
		got := queryScopes(t, ctx, db, supplyfanout.FindSupplyChainImpactHoldersQuery, []string{id}, adaptSplitOwn)
		elapsed := time.Since(start)
		singleElapsed += elapsed
		if elapsed > singleMax {
			singleMax = elapsed
		}
		if len(got) > 0 {
			singles = append(singles, got...)
		}
	}
	slices.Sort(singles)
	got := slices.Compact(singles)
	t.Logf("holder adaptive split timing: multi-id %v, %d singleton statements in %v total (max single %v)",
		multiElapsed, len(ids), singleElapsed, singleMax)
	if !slices.Equal(got, want) {
		t.Fatalf("scope sets differ: multi=%v singles-union=%v", want, got)
	}
	if len(want) != 3 {
		t.Fatalf("holder scopes = %v, want the 3 holder scopes", want)
	}
	for _, tc := range []struct {
		name        string
		first, rest []string
	}{
		{"multi EXCEPT singles", want, got},
		{"singles EXCEPT multi", got, want},
	} {
		var missing int
		rows, err := db.QueryContext(ctx,
			`SELECT count(*) FROM ((SELECT unnest($1::text[]) AS s) EXCEPT (SELECT unnest($2::text[]) AS s)) d`,
			tc.first, tc.rest)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if rows.Next() {
			if err := rows.Scan(&missing); err != nil {
				_ = rows.Close()
				t.Fatal(err)
			}
		}
		_ = rows.Close()
		if err := rows.Err(); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if missing != 0 {
			t.Fatalf("%s = %d rows, want bidirectional row identity (multi=%v singles=%v)", tc.name, missing, want, got)
		}
	}
	t.Logf("holder adaptive split row identity: %d scopes identical multi vs split-single %v", len(want), want)
}

// TestHolderMassProbeLive proves the #10643 mass probe: one row per requested
// id with its live finding-row count, zero for an unknown id, on the hot
// fixture. The probe counts live rows without the active-generation join, so
// the hot count includes the 5 own-scope edge rows and excludes the 5
// tombstoned rows.
func TestHolderMassProbeLive(t *testing.T) {
	ctx, db := fanOutLiveDB(t)
	// The fixture plants frozen finding facts, so it runs in a scoped
	// postgresproof.SeedFindingFacts window: the proof database stays armed
	// and the holder reads under test run armed.
	postgresproof.SeedFindingFacts(t, db, func() {
		adaptSplitSeedFixture(t, ctx, db)
	})

	store := fanOutLiveStore(db)
	masses, err := store.EstimateHolderMasses(ctx, []string{
		adaptSplitHot, adaptSplitWarm, adaptSplitCold1, "CVE-2026-nope",
	})
	if err != nil {
		t.Fatalf("EstimateHolderMasses() error = %v", err)
	}
	if len(masses) != 4 {
		t.Fatalf("EstimateHolderMasses() returned %d ids, want one row per requested id: %v", len(masses), masses)
	}
	t.Logf("holder mass probe: %v", masses)
	if masses[adaptSplitHot] != int64(supplychaincore.HolderMassProbeCap) {
		t.Fatalf("hot mass = %d, want the cap %d (2000+ cheap rows saturate above K=100 per the Shape-B ruling: still hot, runs singleton)", masses[adaptSplitHot], supplychaincore.HolderMassProbeCap)
	}
	if masses[adaptSplitWarm] != 70 {
		t.Fatalf("warm mass = %d, want 70", masses[adaptSplitWarm])
	}
	if masses[adaptSplitCold1] != 2 {
		t.Fatalf("cold mass = %d, want 2", masses[adaptSplitCold1])
	}
	if masses["CVE-2026-nope"] != 0 {
		t.Fatalf("unknown mass = %d, want 0", masses["CVE-2026-nope"])
	}
	if empty, err := store.EstimateHolderMasses(ctx, nil); err != nil || len(empty) != 0 {
		t.Fatalf("EstimateHolderMasses(nil) = %v, %v, want empty", empty, err)
	}

	startProbe := time.Now()
	if _, err := store.EstimateHolderMasses(ctx, []string{adaptSplitHot}); err != nil {
		t.Fatalf("EstimateHolderMasses() error = %v", err)
	}
	t.Logf("holder mass probe latency: %v", time.Since(startProbe))
}

const (
	capProbeOwn        = "cap:own"
	capProbeHotMember  = "GHSA-cap-hot-0001"
	capProbeWarmCVE    = "CVE-2026-9801"
	capProbeColdMember = "GHSA-cap-cold-0001"
	capProbeMidMember  = "GHSA-cap-mid-0001"
	capProbeDual       = "CVE-2026-9802"
	capProbeCrossCVE   = "CVE-2026-9803"
	capProbeCrossAdv   = "GHSA-cap-cross-0001"
	capProbeSuperseded = "CVE-2026-9804"
	capProbeTombOnly   = "CVE-2026-9805"
	capProbeUnknown    = "CVE-2026-nope"
)

// capProbeSeedFixture seeds a production-shape mass fixture: one member id
// with 26k live group-member rows (the arm-3 shape that brushed the 10 s
// guard), cold ids with exact small counts on every arm, the overestimate
// edges (a dual-arm row, a cross-id row, superseded-generation rows), and the
// exclusion edges (tombstoned rows, an unknown id).
func capProbeSeedFixture(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	fanOutSeedScope(t, ctx, db, capProbeOwn, "g1")
	fanOutSeedScope(t, ctx, db, "cap:hold-a", "g1")
	fanOutSeedScope(t, ctx, db, "cap:hold-b", "g1")
	fanOutSeedScope(t, ctx, db, "cap:old", "g2", "g1")

	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, schema_version, collector_kind,
  source_confidence, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
SELECT 'cap:bg:' || scopes.scope_id || ':' || g, scopes.scope_id, scopes.active_generation_id, $1, fact_domain_family($1),
  'cap:bg:' || g, '1.0.0', 'synthetic', 'reported', 'synthetic', 'cap:bg', now(), now(), false,
  jsonb_build_object(
    'cve_id', 'CVE-2026-bg-' || lpad(g::text, 5, '0'),
    'advisory_id', 'GHSA-cap-bg-' || lpad(g::text, 5, '0'),
    'impact_status', 'active')
FROM (SELECT scope_id, active_generation_id FROM ingestion_scopes WHERE scope_id LIKE 'cap:%') scopes
CROSS JOIN generate_series(1, 4000) g`, facts.ReducerSupplyChainImpactFindingFactKind); err != nil {
		t.Fatalf("seed background findings: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, schema_version, collector_kind,
  source_confidence, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
SELECT 'cap:hot:' || s.scope_id || ':' || g, s.scope_id, s.active_generation_id, $1, fact_domain_family($1),
  'cap:hot:' || g, '1.0.0', 'synthetic', 'reported', 'synthetic', 'cap:hot', now(), now(), false,
  jsonb_build_object(
    'cve_id', 'CVE-2026-h' || lpad(g::text, 6, '0'),
    'advisory_id', 'GHSA-cap-distinct-' || lpad(g::text, 6, '0'),
    'impact_status', 'active',
    'provenance', jsonb_build_object('advisory_group_members', jsonb_build_array($2::text)))
FROM (SELECT scope_id, active_generation_id FROM ingestion_scopes WHERE scope_id IN ('cap:hold-a', 'cap:hold-b')) s
CROSS JOIN generate_series(1, 26000) g
WHERE (g % 2 = 0 AND s.scope_id = 'cap:hold-a') OR (g % 2 = 1 AND s.scope_id = 'cap:hold-b')`,
		facts.ReducerSupplyChainImpactFindingFactKind, capProbeHotMember); err != nil {
		t.Fatalf("seed hot member findings: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, schema_version, collector_kind,
  source_confidence, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
SELECT 'cap:warm:' || g, 'cap:hold-a',
  (SELECT active_generation_id FROM ingestion_scopes WHERE scope_id = 'cap:hold-a'), $1, fact_domain_family($1),
  'cap:warm:' || g, '1.0.0', 'synthetic', 'reported', 'synthetic', 'cap:warm', now(), now(), false,
  jsonb_build_object(
    'cve_id', $2::text,
    'advisory_id', 'GHSA-cap-distinct-w-' || lpad(g::text, 5, '0'),
    'impact_status', 'active')
FROM generate_series(1, 70) g`, facts.ReducerSupplyChainImpactFindingFactKind, capProbeWarmCVE); err != nil {
		t.Fatalf("seed warm CVE findings: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, schema_version, collector_kind,
  source_confidence, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
SELECT 'cap:cold:' || g, 'cap:hold-b',
  (SELECT active_generation_id FROM ingestion_scopes WHERE scope_id = 'cap:hold-b'), $1, fact_domain_family($1),
  'cap:cold:' || g, '1.0.0', 'synthetic', 'reported', 'synthetic', 'cap:cold', now(), now(), g > 100,
  jsonb_build_object(
    'cve_id', 'CVE-2026-distinct-c-' || lpad(g::text, 5, '0'),
    'advisory_id', 'GHSA-cap-distinct-c-' || lpad(g::text, 5, '0'),
    'impact_status', 'active',
    'provenance', jsonb_build_object('advisory_group_members', jsonb_build_array($2::text)))
FROM generate_series(1, 105) g`, facts.ReducerSupplyChainImpactFindingFactKind, capProbeColdMember); err != nil {
		t.Fatalf("seed cold member findings: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, schema_version, collector_kind,
  source_confidence, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
SELECT 'cap:mid:' || g, 'cap:hold-b',
  (SELECT active_generation_id FROM ingestion_scopes WHERE scope_id = 'cap:hold-b'), $1, fact_domain_family($1),
  'cap:mid:' || g, '1.0.0', 'synthetic', 'reported', 'synthetic', 'cap:mid', now(), now(), false,
  jsonb_build_object(
    'cve_id', 'CVE-2026-distinct-m-' || lpad(g::text, 5, '0'),
    'advisory_id', 'GHSA-cap-distinct-m-' || lpad(g::text, 5, '0'),
    'impact_status', 'active',
    'provenance', jsonb_build_object('advisory_group_members', jsonb_build_array($2::text)))
FROM generate_series(1, 250) g`, facts.ReducerSupplyChainImpactFindingFactKind, capProbeMidMember); err != nil {
		t.Fatalf("seed mid-band member findings: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, schema_version, collector_kind,
  source_confidence, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
SELECT 'cap:dual:' || g, 'cap:hold-a',
  (SELECT active_generation_id FROM ingestion_scopes WHERE scope_id = 'cap:hold-a'), $1, fact_domain_family($1),
  'cap:dual:' || g, '1.0.0', 'synthetic', 'reported', 'synthetic', 'cap:dual', now(), now(), false,
  jsonb_build_object(
    'cve_id', $2::text,
    'advisory_id', $2::text,
    'impact_status', 'active')
FROM generate_series(1, 3) g`, facts.ReducerSupplyChainImpactFindingFactKind, capProbeDual); err != nil {
		t.Fatalf("seed dual-arm findings: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, schema_version, collector_kind,
  source_confidence, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
SELECT 'cap:cross:' || g, 'cap:hold-a',
  (SELECT active_generation_id FROM ingestion_scopes WHERE scope_id = 'cap:hold-a'), $1, fact_domain_family($1),
  'cap:cross:' || g, '1.0.0', 'synthetic', 'reported', 'synthetic', 'cap:cross', now(), now(), false,
  jsonb_build_object(
    'cve_id', CASE WHEN g <= 5 THEN $2::text ELSE 'CVE-2026-distinct-x-' || g::text END,
    'advisory_id', CASE WHEN g >= 5 THEN $3::text ELSE 'GHSA-cap-distinct-x-' || g::text END,
    'impact_status', 'active')
FROM generate_series(1, 7) g`,
		facts.ReducerSupplyChainImpactFindingFactKind, capProbeCrossCVE, capProbeCrossAdv); err != nil {
		t.Fatalf("seed cross-id findings: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, schema_version, collector_kind,
  source_confidence, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
SELECT 'cap:sup:' || g, 'cap:old', 'cap:old/g1', $1, fact_domain_family($1),
  'cap:sup:' || g, '1.0.0', 'synthetic', 'reported', 'synthetic', 'cap:sup', now(), now(), false,
  jsonb_build_object('cve_id', $2::text, 'advisory_id', 'GHSA-cap-edge', 'impact_status', 'active')
FROM generate_series(1, 7) g`, facts.ReducerSupplyChainImpactFindingFactKind, capProbeSuperseded); err != nil {
		t.Fatalf("seed superseded findings: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, schema_version, collector_kind,
  source_confidence, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
SELECT 'cap:tomb:' || g, 'cap:hold-a',
  (SELECT active_generation_id FROM ingestion_scopes WHERE scope_id = 'cap:hold-a'), $1, fact_domain_family($1),
  'cap:tomb:' || g, '1.0.0', 'synthetic', 'reported', 'synthetic', 'cap:tomb', now(), now(), true,
  jsonb_build_object('cve_id', $2::text, 'advisory_id', 'GHSA-cap-edge', 'impact_status', 'active')
FROM generate_series(1, 5) g`, facts.ReducerSupplyChainImpactFindingFactKind, capProbeTombOnly); err != nil {
		t.Fatalf("seed tombstoned findings: %v", err)
	}
	if _, err := db.ExecContext(ctx, `VACUUM (ANALYZE) fact_records`); err != nil {
		t.Fatalf("vacuum analyze: %v", err)
	}
}

// TestHolderMassProbeCappedLive is the #10681 bounded-cost proof: on a
// production-shape fixture (26k live group-member rows on one id) the probe
// reports exactly the cap for the hot id — never cold, so the split decision
// cannot flip — while every cold id stays exact, including the overestimate
// edges (a row matching two arms counts twice, a row matching two ids in one
// chunk counts toward both, superseded-generation rows count) and the
// exclusion edges (tombstoned rows and unknown ids read zero). The EXPLAIN
// plan of the shipped probe text must carry the Limit node that bounds the
// member arm. It fails on the uncapped probe (hot reads 26k).
func TestHolderMassProbeCappedLive(t *testing.T) {
	ctx, db := fanOutLiveDB(t)
	// The fixture plants frozen finding facts, so it runs in a scoped
	// postgresproof.SeedFindingFacts window: the proof database stays armed
	// and the probe reads under test run armed.
	postgresproof.SeedFindingFacts(t, db, func() {
		capProbeSeedFixture(t, ctx, db)
	})

	store := fanOutLiveStore(db)
	cap := int64(supplychaincore.HolderMassProbeCap)
	startProbe := time.Now()
	masses, err := store.EstimateHolderMasses(ctx, []string{
		capProbeHotMember, capProbeWarmCVE, capProbeColdMember, capProbeDual, capProbeCrossCVE, capProbeMidMember,
	})
	if err != nil {
		t.Fatalf("EstimateHolderMasses() error = %v", err)
	}
	rest, err := store.EstimateHolderMasses(ctx, []string{
		capProbeCrossAdv, capProbeSuperseded, capProbeTombOnly, capProbeUnknown,
	})
	if err != nil {
		t.Fatalf("EstimateHolderMasses() error = %v", err)
	}
	probeElapsed := time.Since(startProbe)
	for id, m := range rest {
		masses[id] = m
	}
	t.Logf("capped mass probe: %v in %v", masses, probeElapsed)
	if len(masses) != 10 {
		t.Fatalf("EstimateHolderMasses() returned %d ids, want one row per requested id: %v", len(masses), masses)
	}
	if masses[capProbeHotMember] != cap {
		t.Fatalf("hot mass = %d, want exactly the cap %d (26000 member rows bounded, still hot)", masses[capProbeHotMember], cap)
	}
	if masses[capProbeMidMember] != cap {
		t.Fatalf("mid-band mass = %d, want exactly the cap %d (250 live member rows saturate above K=100, split-safe)", masses[capProbeMidMember], cap)
	}
	for id, want := range map[string]int64{
		capProbeWarmCVE:    70,
		capProbeColdMember: 100,
		capProbeDual:       6,
		capProbeCrossCVE:   5,
		capProbeCrossAdv:   3,
		capProbeSuperseded: 7,
		capProbeTombOnly:   0,
		capProbeUnknown:    0,
	} {
		if masses[id] != want {
			t.Fatalf("mass[%q] = %d, want %d (cold ids stay exact under the cap)", id, masses[id], want)
		}
	}

	startExplain := time.Now()
	rows, err := db.QueryContext(ctx, `EXPLAIN (ANALYZE, BUFFERS) `+supplyfanout.HolderMassProbeQuery,
		[]string{capProbeHotMember, capProbeWarmCVE, capProbeColdMember, capProbeDual, capProbeCrossCVE})
	if err != nil {
		t.Fatalf("EXPLAIN the probe: %v", err)
	}
	var plan strings.Builder
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			_ = rows.Close()
			t.Fatalf("scan the plan: %v", err)
		}
		plan.WriteString(line + "\n")
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatalf("read the plan: %v", err)
	}
	explainElapsed := time.Since(startExplain)
	t.Logf("capped probe EXPLAIN (ANALYZE, BUFFERS) in %v:\n%s", explainElapsed, plan.String())
	if !strings.Contains(plan.String(), "Limit") {
		t.Fatalf("probe plan carries no Limit node: the member arm is unbounded:\n%s", plan.String())
	}
}
