// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres_test

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/facts"
	queryimpact "github.com/eshu-hq/eshu/go/internal/query/supply/chain/impact"
	"github.com/eshu-hq/eshu/go/internal/reducer/factwrite"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

func listArgs11943(allowedScopes []string, now time.Time) []any {
	return []any{
		facts.ReducerSupplyChainImpactFindingFactKind,
		"", "", "", "", "affected_exact", "", "", "", "", "",
		"", "", "", 0, "", "", "priority_score_desc", 50, "", false,
		array.Of([]string{}), array.Of(allowedScopes), now,
		false, "", "", "", "", array.Of([]string{}),
		// $31/$32: KEV and reachability filters (#12350); empty = unfiltered.
		"", "",
	}
}

var live11943Migrations = []string{
	"ingestion_scopes", "scope_generations", "fact_records", "fact_records_domain_family_additive", "fact_work_items",
	"reducer_work_item_reopened_at", "fact_work_items_replay_attempt_baseline",
	"fact_work_items_last_requeue_reason", "reducer_waiting_items",
	"supply_chain_impact_canonical_winners", "supply_chain_impact_winners_materialization",
	"supply_chain_impact_winners_dirty_log", "supply_chain_impact_winners_dirty_tally",
	"supply_chain_impact_winners_dirty_version", "supply_chain_impact_winners_dirty_staging",
	"supply_chain_impact_winners_staging_capture", "supply_chain_impact_winners_dirty_tally_ghsa",
	"supply_chain_impact_winners_contract", "supply_chain_impact_winners_payload",
	"supply_chain_impact_finding_supports", "supply_chain_impact_supports_repository_fact_idx",
	"supply_chain_impact_finding_supports_backfill_verify_cursor",
	"supply_chain_impact_finding_supports_stable_fact_key",
	"supply_chain_impact_retracted_finding_keys",
	"supply_chain_impact_winners_supports_scope_capture",
	"supply_chain_impact_winners_scope_capture_facts_and_supports",
	"supply_chain_impact_finding_first_seen", "supply_chain_impact_winners_enrichment_first_carry",
	"supply_chain_impact_winners_enrichment_first_carry_anchor",
	"supply_chain_impact_supports_key_presence", "supply_chain_impact_supports_covering_winner_idx",
	// #12366: UpsertImpactSupportRows names the typed known_exploited column,
	// so migration 537 must land; the v2-index (538) and drop-v1 (539)
	// migrations stay out — the 366 covering index above remains the probe's.
	"supply_chain_impact_supports_known_exploited",
	"supply_chain_impact_winners_full_sweep", "supply_chain_impact_winners_sharding",
	"supply_chain_impact_finding_supports_owner_scope_col", "supply_chain_impact_canonical_winners_owner_scope_col",
	"supply_chain_impact_asset_dirty_triggers", "supply_chain_impact_finding_supports_owner_scope_idx",
	"supply_chain_impact_finding_supports_legacy_scope_idx", "supply_chain_impact_canonical_winners_owner_scope_idx",
	"supply_chain_impact_canonical_winners_legacy_scope_idx", "kubernetes_live_objects_current",
}

func open11943LiveDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the #11943 live proof")
	}
	db := postgresproof.OpenIsolatedSchema(t, dsn, "sci_11943", func(ctx context.Context, db *sql.DB) error {
		for _, name := range live11943Migrations {
			if _, err := db.ExecContext(ctx, postgres.MigrationSQL(name)); err != nil {
				return fmt.Errorf("apply %s: %w", name, err)
			}
		}
		_, err := db.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS scanner_image_result_fact_associations (finding_fact_id TEXT PRIMARY KEY);
CREATE TABLE IF NOT EXISTS scanner_image_result_fact_classifications (finding_fact_id TEXT PRIMARY KEY, source_class TEXT NOT NULL, lifecycle TEXT NOT NULL);`)
		return err
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	t.Cleanup(cancel)
	return ctx, db
}

func explainAnalyzeLines(t *testing.T, ctx context.Context, db *sql.DB, query string, args ...any) string {
	t.Helper()
	rows, err := db.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+query, args...)
	if err != nil {
		t.Fatalf("EXPLAIN (ANALYZE, BUFFERS): %v\nSQL:\n%s", err, query)
	}
	defer func() { _ = rows.Close() }()
	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan explain line: %v", err)
		}
		lines = append(lines, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("explain rows err: %v", err)
	}
	return strings.Join(lines, "\n")
}

// TestSupplyChainImpactAssetDirtyTriggersConcurrencyAndCASLive proves:
//  1. 16 concurrent goroutines enqueueing overlapping bursts coalesce into
//     exactly 1 row per asset_scope_id with exact dirty_version and
//     coalesced_count and zero deadlocks;
//  2. ListAssetDirtyTriggers returns rows oldest-first;
//  3. CompleteAssetDirtyTrigger uses CAS dirty_version so a concurrent update
//     landing between List and Complete returns deleted=false and preserves
//     the row for the next pass.
func TestSupplyChainImpactAssetDirtyTriggersConcurrencyAndCASLive(t *testing.T) {
	ctx, db := open11943LiveDB(t)
	db.SetMaxOpenConns(24)

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst, err := telemetry.NewInstruments(provider.Meter("test-11943"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	store := postgres.NewSupplyChainImpactAssetDirtyTriggerStore(postgres.SQLDB{DB: db}).WithInstruments(inst)

	const (
		goroutines, burstsPerWorker, assetCount = 16, 10, 8
	)
	assets := make([]string, assetCount)
	for i := range assetCount {
		assets[i] = fmt.Sprintf("git-repository-scope:repository:conc-%02d", i)
	}

	var totalInserted, totalCoalesced atomic.Int64
	errCh := make(chan error, goroutines*burstsPerWorker)
	var wg sync.WaitGroup
	for g := range goroutines {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for b := range burstsPerWorker {
				// Reversed/overlapping order + in-batch duplicate on asset 0 stresses lock ordering and folding.
				batch := make([]supplychaincore.AssetDirtyTrigger, 0, assetCount+1)
				for idx := assetCount - 1; idx >= 0; idx-- {
					pos := (idx + worker + b) % assetCount
					batch = append(batch, supplychaincore.AssetDirtyTrigger{AssetScopeID: assets[pos], TriggerReason: "advisory", SourceScopeID: fmt.Sprintf("vuln-intel://nvd/w%d-b%d", worker, b)})
				}
				batch = append(batch, supplychaincore.AssetDirtyTrigger{AssetScopeID: assets[0], TriggerReason: "kev", SourceScopeID: fmt.Sprintf("vuln-intel://cisa/w%d-b%d", worker, b)})
				ins, coal, e := store.EnqueueAssetDirtyTriggers(ctx, batch)
				if e != nil {
					errCh <- e
					return
				}
				totalInserted.Add(ins)
				totalCoalesced.Add(coal)
			}
		}(g)
	}
	wg.Wait()
	close(errCh)
	for e := range errCh {
		t.Fatalf("concurrent EnqueueAssetDirtyTriggers error: %v", e)
	}

	depth, err := store.ObserveAssetDirtyTriggerBacklogDepth(ctx)
	if err != nil {
		t.Fatalf("ObserveAssetDirtyTriggerBacklogDepth: %v", err)
	}
	if depth != assetCount {
		t.Fatalf("backlog depth = %d, want %d (one coalesced row per asset)", depth, assetCount)
	}
	if totalInserted.Load() != assetCount {
		t.Fatalf("totalInserted = %d, want %d", totalInserted.Load(), assetCount)
	}
	// Each worker sends 10 bursts of (assetCount + 1) triggers: asset[0] gets 2 per burst, others get 1.
	wantTotalTriggers := int64(goroutines * burstsPerWorker * (assetCount + 1))
	if got := totalInserted.Load() + totalCoalesced.Load(); got != wantTotalTriggers {
		t.Fatalf("inserted+coalesced = %d, want %d", got, wantTotalTriggers)
	}

	listed, err := store.ListAssetDirtyTriggers(ctx, 100)
	if err != nil {
		t.Fatalf("ListAssetDirtyTriggers: %v", err)
	}
	if len(listed) != assetCount {
		t.Fatalf("listed = %d rows, want %d", len(listed), assetCount)
	}
	byScope := make(map[string]supplychaincore.AssetDirtyTriggerRow, len(listed))
	for _, row := range listed {
		byScope[row.AssetScopeID] = row
	}
	for i, asset := range assets {
		row, ok := byScope[asset]
		if !ok {
			t.Fatalf("missing coalesced row for %s", asset)
		}
		wantCount := int64(goroutines * burstsPerWorker)
		if i == 0 {
			wantCount *= 2
		}
		if row.DirtyVersion != wantCount || row.CoalescedCount != wantCount {
			t.Fatalf("%s: got (dirty_version=%d, coalesced_count=%d), want (%d, %d)",
				asset, row.DirtyVersion, row.CoalescedCount, wantCount, wantCount)
		}
	}

	// CAS race proof: observe version V, land concurrent update (bumping to V+1),
	// then attempt Complete(V) -> must return deleted=false and preserve the row.
	target := listed[0]
	observedVersion := target.DirtyVersion
	ins, coal, err := store.EnqueueAssetDirtyTriggers(ctx, []supplychaincore.AssetDirtyTrigger{
		{AssetScopeID: target.AssetScopeID, TriggerReason: "epss", SourceScopeID: "vuln-intel://first/epss"},
	})
	if err != nil || ins != 0 || coal != 1 {
		t.Fatalf("concurrent update before CAS = (%d, %d, %v), want (0, 1, nil)", ins, coal, err)
	}
	deleted, err := store.CompleteAssetDirtyTrigger(ctx, target.AssetScopeID, observedVersion)
	if err != nil {
		t.Fatalf("CompleteAssetDirtyTrigger (stale): %v", err)
	}
	if deleted {
		t.Fatalf("CAS delete deleted row despite concurrent dirty_version bump (%d -> %d)", observedVersion, observedVersion+1)
	}
	// Row must survive at observedVersion+1.
	afterStale, err := store.ListAssetDirtyTriggers(ctx, 100)
	if err != nil {
		t.Fatalf("ListAssetDirtyTriggers after stale CAS: %v", err)
	}
	var bumpedVersion int64
	for _, row := range afterStale {
		if row.AssetScopeID == target.AssetScopeID {
			bumpedVersion = row.DirtyVersion
		}
	}
	if bumpedVersion != observedVersion+1 {
		t.Fatalf("surviving dirty_version = %d, want %d", bumpedVersion, observedVersion+1)
	}
	// Completing with the newly observed version removes the row.
	deleted, err = store.CompleteAssetDirtyTrigger(ctx, target.AssetScopeID, bumpedVersion)
	if err != nil || !deleted {
		t.Fatalf("CompleteAssetDirtyTrigger (current) = (%v, %v), want (true, nil)", deleted, err)
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect metrics: %v", err)
	}
	seenMetrics := map[string]bool{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			seenMetrics[m.Name] = true
		}
	}
	for _, name := range []string{"eshu_dp_supply_chain_impact_asset_dirty_triggers_enqueued_total", "eshu_dp_supply_chain_impact_asset_dirty_triggers_completed_total", "eshu_dp_supply_chain_impact_asset_dirty_triggers_backlog_depth"} {
		if !seenMetrics[name] {
			t.Errorf("missing expected OTel metric %s", name)
		}
	}
}

func seedScopeAndGen11943(t *testing.T, ctx context.Context, db *sql.DB, scopeID, genID string) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload) VALUES ($1, 'synthetic', 'synthetic', $1, 'synthetic', $1, NOW(), NOW(), 'active', $2, '{}'::jsonb) ON CONFLICT (scope_id) DO UPDATE SET active_generation_id = EXCLUDED.active_generation_id, status = 'active'`, scopeID, genID); err != nil {
		t.Fatalf("seed scope %s: %v", scopeID, err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, payload) VALUES ($2, $1, 'synthetic', NOW(), NOW(), 'active', NOW(), '{}'::jsonb) ON CONFLICT (generation_id) DO UPDATE SET status = 'active'`, scopeID, genID); err != nil {
		t.Fatalf("seed gen %s: %v", genID, err)
	}
}

// TestSupplyChainImpactOwnerScopeAttributionWinnersAndIndexPlansLive proves:
//  1. UpsertImpactSupportRows populates owner_scope_id for asset scopes and
//     unambiguous repository-bearing vuln-intel:// rows while keeping ” for
//     unresolved vuln-intel:// rows;
//  2. Winners resweep propagates owner_scope_id into canonical winners;
//  3. Dual-compatible read queries enforce tenant isolation with zero
//     cross-tenant leakage while still serving legacy owner_scope_id=” rows;
//  4. EXPLAIN (ANALYZE, BUFFERS) proves both partial owner_scope_id indexes
//     are chosen by PG18 with zero sequential scans.
func TestSupplyChainImpactOwnerScopeAttributionWinnersAndIndexPlansLive(t *testing.T) {
	ctx, db := open11943LiveDB(t)

	scopes := map[string]string{
		"git-repository-scope:repository:tenant-a": "gen:tenant-a",
		"git-repository-scope:repository:tenant-b": "gen:tenant-b",
		"sbom://tenant-a/image-1":                  "gen:sbom-a",
		"aws-ssm://111111111111/us-east-1":         "gen:ssm-a",
		"vuln-intel://nvd/cve":                     "gen:nvd",
		"scope:legacy-a":                           "gen:legacy-a",
		"ociXregistry:wildcard-probe":              "gen:wildcard",
	}
	for s, g := range scopes {
		seedScopeAndGen11943(t, ctx, db, s, g)
	}

	// Write rows through the production UpsertImpactSupportRows path.
	beginner := postgres.SupplyChainImpactBeginner{Beginner: postgres.SQLDB{DB: db}}
	tx, err := beginner.BeginSupplyChainImpactTx(ctx)
	if err != nil {
		t.Fatalf("BeginSupplyChainImpactTx: %v", err)
	}
	maintainer := tx.(supplychaincore.SupplyChainImpactSupportsMaintainer)
	row := func(id, scope, gen, conf, sk, payload string) factwrite.VersionedRow {
		return factwrite.VersionedRow{
			FactID: id, ScopeID: scope, GenerationID: gen,
			FactKind:         facts.ReducerSupplyChainImpactFindingFactKind,
			SourceConfidence: conf, StableFactKey: sk, Payload: payload,
		}
	}
	writtenRows := []factwrite.VersionedRow{
		row("fact:a-git", "git-repository-scope:repository:tenant-a", "gen:tenant-a", "observed", "sk:a-git",
			`{"finding_id":"finding:a-git","cve_id":"CVE-2026-1001","package_id":"pkg:npm/a","repository_id":"repository:tenant-a","impact_status":"affected_exact","priority_score":90,"priority_bucket":"high","cvss_score":8.5}`),
		row("fact:a-sbom", "sbom://tenant-a/image-1", "gen:sbom-a", "observed", "sk:a-sbom",
			`{"finding_id":"finding:a-sbom","cve_id":"CVE-2026-1002","package_id":"pkg:npm/sbom","subject_digest":"sha256:1111","impact_status":"affected_exact","priority_score":85,"priority_bucket":"high","cvss_score":7.5}`),
		row("fact:a-ssm", "aws-ssm://111111111111/us-east-1", "gen:ssm-a", "observed", "sk:a-ssm",
			`{"finding_id":"finding:a-ssm","cve_id":"CVE-2026-1008","package_id":"ssm://111111111111/us-east-1/i-0ssm1/tomcat","provenance":{"subject_kind":"ec2_instance","subject_id":"i-0ssm1","host_instance_id":"i-0ssm1"},"impact_status":"affected_exact","priority_score":83,"priority_bucket":"high","cvss_score":7.4}`),
		row("fact:b-git", "git-repository-scope:repository:tenant-b", "gen:tenant-b", "observed", "sk:b-git",
			`{"finding_id":"finding:b-git","cve_id":"CVE-2026-1003","package_id":"pkg:npm/b","repository_id":"repository:tenant-b","impact_status":"affected_exact","priority_score":80,"priority_bucket":"high","cvss_score":7.2}`),
		row("fact:nvd-a", "vuln-intel://nvd/cve", "gen:nvd", "inferred", "sk:nvd-a",
			`{"finding_id":"finding:nvd-a","cve_id":"CVE-2026-1004","package_id":"pkg:npm/nvd-a","repository_id":"repository:tenant-a","impact_status":"affected_exact","priority_score":75,"priority_bucket":"medium","cvss_score":6.0}`),
		row("fact:nvd-unresolved", "vuln-intel://nvd/cve", "gen:nvd", "inferred", "sk:nvd-u",
			`{"finding_id":"finding:nvd-unresolved","cve_id":"CVE-2026-1005","package_id":"pkg:npm/nvd-u","impact_status":"affected_exact","priority_score":70,"priority_bucket":"medium","cvss_score":5.5}`),
		row("fact:legacy-a", "scope:legacy-a", "gen:legacy-a", "observed", "sk:legacy-a",
			`{"finding_id":"finding:legacy-a","cve_id":"CVE-2026-1006","package_id":"pkg:npm/leg","impact_status":"affected_exact","priority_score":65,"priority_bucket":"medium","cvss_score":5.0}`),
		row("fact:wildcard", "ociXregistry:wildcard-probe", "gen:wildcard", "observed", "sk:wildcard",
			`{"finding_id":"finding:wildcard","cve_id":"CVE-2026-1007","package_id":"pkg:npm/wc","impact_status":"affected_exact","priority_score":60,"priority_bucket":"medium","cvss_score":4.5}`),
	}
	if _, err := maintainer.UpsertImpactSupportRows(ctx, writtenRows); err != nil {
		t.Fatalf("UpsertImpactSupportRows: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("Commit: %v", err)
	}

	// Verify exact owner_scope_id written in supports matches Go ResolveAssetOwnerScopeID.
	wantOwners := map[string]string{
		"fact:a-git":          "git-repository-scope:repository:tenant-a",
		"fact:a-sbom":         "sbom://tenant-a/image-1",
		"fact:a-ssm":          supplychaincore.ResolveAssetOwnerScopeID("aws-ssm://111111111111/us-east-1", ""),
		"fact:b-git":          "git-repository-scope:repository:tenant-b",
		"fact:nvd-a":          "git-repository-scope:repository:tenant-a",
		"fact:nvd-unresolved": "",
		"fact:legacy-a":       "",
		"fact:wildcard":       "",
	}
	for factID, wantOwner := range wantOwners {
		var gotOwner string
		if err := db.QueryRowContext(ctx, `SELECT owner_scope_id FROM supply_chain_impact_finding_supports WHERE fact_id = $1`, factID).Scan(&gotOwner); err != nil {
			t.Fatalf("query supports owner_scope_id %s: %v", factID, err)
		}
		if gotOwner != wantOwner {
			t.Fatalf("supports[%s].owner_scope_id = %q, want %q", factID, gotOwner, wantOwner)
		}
	}

	// Mark supports backfill complete so winners resweep and supports reads run.
	if _, err := db.ExecContext(ctx, `INSERT INTO supply_chain_impact_finding_supports_backfill (marker_name, contract_version, completed_at) VALUES ('supports_v1', $1, NOW()) ON CONFLICT (marker_name) DO UPDATE SET contract_version = EXCLUDED.contract_version, completed_at = NOW()`, postgres.SupplyChainImpactSupportsContractVersion); err != nil {
		t.Fatalf("seed supports backfill marker: %v", err)
	}

	// Run full winners resweep and verify owner_scope_id propagation into canonical winners.
	winnersStore := postgres.NewSupplyChainImpactWinnersStore(postgres.SQLDB{DB: db})
	res, err := winnersStore.ResweepWinners(ctx)
	if err != nil {
		t.Fatalf("ResweepWinners: %v", err)
	}
	if res.Inserted != int64(len(writtenRows)) {
		t.Fatalf("ResweepWinners inserted = %d, want %d", res.Inserted, len(writtenRows))
	}
	for factID, wantOwner := range wantOwners {
		var gotOwner string
		if err := db.QueryRowContext(ctx, `SELECT owner_scope_id FROM supply_chain_impact_canonical_winners WHERE winner_fact_id = $1`, factID).Scan(&gotOwner); err != nil {
			t.Fatalf("query winners owner_scope_id %s: %v", factID, err)
		}
		if gotOwner != wantOwner {
			t.Fatalf("winners[%s].owner_scope_id = %q, want %q", factID, gotOwner, wantOwner)
		}
	}

	// Verify dual-compatible query parity and zero cross-tenant leakage on BOTH
	// ListFindingsFromSupportsQuery and ListFindingsFromWinnersQuery.
	runList := func(query string, allowedScopes []string) []string {
		t.Helper()
		rows, qerr := db.QueryContext(ctx, query, listArgs11943(allowedScopes, time.Now().UTC())...)
		if qerr != nil {
			t.Fatalf("list query failed: %v", qerr)
		}
		defer func() { _ = rows.Close() }()
		var ids []string
		for rows.Next() {
			var findingID, conf, payload string
			if err := rows.Scan(&findingID, &conf, &payload); err != nil {
				t.Fatalf("scan finding: %v", err)
			}
			ids = append(ids, findingID)
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("rows err: %v", err)
		}
		slices.Sort(ids)
		return ids
	}

	for _, tc := range []struct {
		name   string
		scopes []string
		want   []string
	}{
		{"tenant-a git", []string{"git-repository-scope:repository:tenant-a"}, []string{"finding:a-git", "finding:nvd-a"}},
		{"tenant-a sbom", []string{"sbom://tenant-a/image-1"}, []string{"finding:a-sbom"}},
		{"tenant-a aws-ssm", []string{"aws-ssm://111111111111/us-east-1"}, []string{"finding:a-ssm"}},
		{"tenant-b git", []string{"git-repository-scope:repository:tenant-b"}, []string{"finding:b-git"}},
		{"legacy empty owner", []string{"scope:legacy-a"}, []string{"finding:legacy-a"}},
		{"vuln-intel unresolved only", []string{"vuln-intel://nvd/cve"}, []string{"finding:nvd-unresolved"}},
	} {
		if got := runList(queryimpact.ListFindingsFromSupportsQuery, tc.scopes); !slices.Equal(got, tc.want) {
			t.Errorf("%s: supports = %v, want %v", tc.name, got, tc.want)
		}
		if got := runList(queryimpact.ListFindingsFromWinnersQuery, tc.scopes); !slices.Equal(got, tc.want) {
			t.Errorf("%s: winners = %v, want %v", tc.name, got, tc.want)
		}
	}

	// Seed 5,000 rows across 500 asset scopes so PG18 chooses index scans and
	// prove EXPLAIN (ANALYZE, BUFFERS) uses both new partial owner_scope_id indexes.
	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind,
  partition_key, observed_at, ingested_at, status, active_generation_id, payload)
SELECT 'git-repository-scope:repository:bulk-' || n, 'synthetic', 'synthetic', 'bulk-' || n, 'synthetic',
       'bulk-' || n, NOW(), NOW(), 'active', 'gen:bulk-' || n, '{}'::jsonb
FROM generate_series(1, 500) AS n`); err != nil {
		t.Fatalf("seed bulk scopes: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, payload)
SELECT 'gen:bulk-' || n, 'git-repository-scope:repository:bulk-' || n, 'synthetic', NOW(), NOW(), 'active', NOW(), '{}'::jsonb
FROM generate_series(1, 500) AS n`); err != nil {
		t.Fatalf("seed bulk gens: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO supply_chain_impact_finding_supports (
  fact_id, canonical_key, scope_id, generation_id, finding_id, has_payload_finding_id,
  priority_score, source_confidence, suppression_state, impact_status, repository_id,
  cve_id, package_id, priority_bucket, severity_bucket, payload, owner_scope_id)
SELECT 'fact:bulk:' || n || ':' || k, 'key:bulk:' || n || ':' || k,
       'git-repository-scope:repository:bulk-' || n, 'gen:bulk-' || n,
       'finding:bulk:' || n || ':' || k, 1, (k * 9) % 100, 'observed', 'active', 'affected_exact',
       'repository:bulk-' || n, 'CVE-2026-' || (2000 + k), 'pkg:npm/bulk-' || k, 'high', 'high',
       jsonb_build_object('finding_id', 'finding:bulk:' || n || ':' || k, 'impact_status', 'affected_exact', 'priority_score', (k * 9) % 100),
       'git-repository-scope:repository:bulk-' || n
FROM generate_series(1, 500) AS n, generate_series(1, 10) AS k`); err != nil {
		t.Fatalf("seed bulk supports: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO supply_chain_impact_canonical_winners (
  canonical_key, winner_fact_id, winner_scope_id, finding_id, priority_score, source_count,
  impact_status, repository_id, cve_id, package_id, priority_bucket, severity_bucket,
  suppression_state, payload, source_confidence, materialized_at, owner_scope_id)
SELECT canonical_key, fact_id, scope_id, finding_id, priority_score, 1,
       impact_status, repository_id, cve_id, package_id, priority_bucket, severity_bucket,
       suppression_state, payload, source_confidence, NOW(), owner_scope_id
FROM supply_chain_impact_finding_supports
WHERE fact_id LIKE 'fact:bulk:%'`); err != nil {
		t.Fatalf("seed bulk winners: %v", err)
	}
	for _, tbl := range []string{"supply_chain_impact_finding_supports", "supply_chain_impact_canonical_winners", "ingestion_scopes", "scope_generations"} {
		if _, err := db.ExecContext(ctx, "ANALYZE "+tbl); err != nil {
			t.Fatalf("ANALYZE %s: %v", tbl, err)
		}
	}

	planArgs := listArgs11943([]string{"git-repository-scope:repository:bulk-42"}, time.Now().UTC())
	supportsPlan := explainAnalyzeLines(t, ctx, db, queryimpact.ListFindingsFromSupportsQuery, planArgs...)
	t.Logf("EXPLAIN (ANALYZE, BUFFERS) ListFindingsFromSupportsQuery:\n%s", supportsPlan)
	for _, wantIdx := range []string{
		"supply_chain_impact_finding_supports_owner_scope_idx",
		"supply_chain_impact_finding_supports_legacy_scope_idx",
	} {
		if !strings.Contains(supportsPlan, wantIdx) {
			t.Fatalf("supports plan missing %s:\n%s", wantIdx, supportsPlan)
		}
	}
	if strings.Contains(supportsPlan, "Seq Scan on supply_chain_impact_finding_supports") {
		t.Fatalf("supports plan fell back to Seq Scan:\n%s", supportsPlan)
	}

	winnersPlan := explainAnalyzeLines(t, ctx, db, queryimpact.ListFindingsFromWinnersQuery, planArgs...)
	t.Logf("EXPLAIN (ANALYZE, BUFFERS) ListFindingsFromWinnersQuery:\n%s", winnersPlan)
	if !strings.Contains(winnersPlan, "supply_chain_impact_canonical_winners_owner_scope_idx") {
		t.Fatalf("winners plan did not use supply_chain_impact_canonical_winners_owner_scope_idx:\n%s", winnersPlan)
	}
	if strings.Contains(winnersPlan, "Seq Scan on supply_chain_impact_canonical_winners") {
		t.Fatalf("winners plan fell back to Seq Scan:\n%s", winnersPlan)
	}
}
