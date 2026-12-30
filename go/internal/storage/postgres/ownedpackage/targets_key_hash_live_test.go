// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownedpackage

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #9432 PostgreSQL 18.6 proof that the owned-package reader projects the same key_hash_low24 the window statement hashes with, so the vulnerability planner groups slot scopes on the reader's hash without rehashing in Go; #10007 PostgreSQL 18.7 proof that delta-active repositories preserve unchanged-manifest base targets in both clock-slot (VersionSpecific: false) and slot-progress (VersionSpecific: true, V=1024) shapes while respecting changed/deleted manifests, tombstones, retention-pruned base refusal, fast-path statement count, and EXPLAIN partition pruning; isolated bootstrap schema
//eshu:readiness:env ESHU_POSTGRES_DSN

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/deltachain"
	factoverlay "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/overlay"
	pgshared "github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"

	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/retention/generation"
	workflowcontrol "github.com/eshu-hq/eshu/go/internal/storage/postgres/workflow/control"
	"github.com/eshu-hq/eshu/go/internal/workflow"
	"github.com/eshu-hq/eshu/go/internal/workflow/vulnconfig"
)

// ownedPackageSlotKeyHashLow24 recomputes the reader statement's key hash
// for one (ecosystem, package, version) identity: sha256 of the
// pipe-joined slot key, low 24 bits in get_byte order. The test uses it as
// an independent oracle for the KeyHashLow24 column the reader returns; the
// planner itself never hashes.
func ownedPackageSlotKeyHashLow24(ecosystem, packageName, version string) uint32 {
	sum := sha256.Sum256([]byte(ecosystem + "|" + packageName + "|" + version))
	return uint32(sum[0]) | uint32(sum[1])<<8 | uint32(sum[2])<<16
}

// TestListOwnedPackageDependencyTargetsReportsKeyHashLive proves the
// planner's grouping input matches the statement's hash input: every target
// the reader returns carries the low 24 bits of sha256(eco|pkg|ver) the
// numbered_targets CTE computes for its slot.
func TestListOwnedPackageDependencyTargetsReportsKeyHashLive(t *testing.T) {
	db, ctx := openIsolatedLiveDB(t, "owned_keyhash_9432", "ESHU_POSTGRES_DSN is not set")
	if _, err := db.ExecContext(ctx, slotLiveFixture(4, 3)); err != nil {
		t.Fatalf("seed owned-package slot fixture: %v", err)
	}
	store := NewStore(pgshared.SQLDB{DB: db})

	page := readSlotLiveWindow(ctx, t, store, 0)
	if len(page.Targets) != 7 {
		t.Fatalf("window targets = %d, want 7 (P=1 holds the whole fixture)", len(page.Targets))
	}
	for _, target := range page.Targets {
		want := ownedPackageSlotKeyHashLow24(target.Ecosystem, target.PackageName, target.Version)
		if target.KeyHashLow24 != want {
			t.Errorf("KeyHashLow24 for %s|%s|%s = %d, want %d",
				target.Ecosystem, target.PackageName, target.Version, target.KeyHashLow24, want)
		}
	}
}

// ownedPackageRegistryKeyHashLow24 computes the package-level slot hash
// (VersionSpecific: false): sha256(eco|pkg), low 24 bits in get_byte order.
func ownedPackageRegistryKeyHashLow24(ecosystem, packageName string) uint32 {
	sum := sha256.Sum256([]byte(ecosystem + "|" + packageName))
	return uint32(sum[0]) | uint32(sum[1])<<8 | uint32(sum[2])<<16
}

// TestListOwnedPackageDependencyTargetsDeltaOverlayLive proves #10007 on live
// PostgreSQL 18.7: delta-active repositories preserve unchanged-manifest base
// packages in both registry (VersionSpecific: false, clock-slot) and
// vulnerability-intelligence (VersionSpecific: true, SlotProgress, V=1024)
// shapes, never resurrecting packages removed from changed/deleted manifests
// or explicitly tombstoned, refusing retention-pruned bases safely, and running
// zero overlay statements when no scope is delta-active.
func TestListOwnedPackageDependencyTargetsDeltaOverlayLive(t *testing.T) {
	db, ctx := openIsolatedLiveDB(t, "owned_delta_10007", "ESHU_POSTGRES_DSN is not set")
	ctx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()

	// Phase 1: Full-only corpus (zero delta-active scopes) — fast path proof.
	seedOwnedDeltaOverlayFullOnlyFixture(t, ctx, db)
	counter := &overlayCountingQueryer{SQLDB: pgshared.SQLDB{DB: db}}
	countedStore := NewStore(counter)
	fullPage, err := countedStore.ListOwnedPackageDependencyTargets(ctx, workflow.OwnedPackageDependencyTargetFilter{
		Ecosystems:                  []string{"npm", "maven"},
		Limit:                       50,
		TargetLimit:                 20,
		VersionSpecific:             false,
		ExpandPackageManagerAliases: true,
	})
	if err != nil {
		t.Fatalf("full-only fast-path read error = %v", err)
	}
	if fullPage.Window.TotalTargets != 2 {
		t.Fatalf("full-only total targets = %d, want 2", fullPage.Window.TotalTargets)
	}
	for i, q := range counter.queries {
		if strings.Contains(q, "active_delta") ||
			strings.Contains(q, "UNION ALL") ||
			q == deltachain.BaseQuery ||
			q == deltachain.BasePrunedQuery ||
			q == factoverlay.InputsQuery {
			t.Fatalf("full-only fast path executed overlay statement #%d:\n%s", i+1, q)
		}
	}

	// Phase 2: Seed delta-active repo (changed manifest A, unchanged manifest B,
	// deleted manifest C, explicit tombstone) + retention-pruned delta repo.
	seedOwnedDeltaOverlayDeltaFixture(t, ctx, db)
	store := NewStore(pgshared.SQLDB{DB: db})
	control := workflowcontrol.NewWorkflowControlStore(pgshared.SQLDB{DB: db})

	t.Run("registry shape (VersionSpecific false, clock-slot) overlays unchanged base manifests", func(t *testing.T) {
		const targetLimit = 4 // T=7 -> P=4
		wantKeys := []string{
			"maven|org.example:unchanged-gradle",
			"npm|express",
			"npm|full-only-pkg",
			"npm|lodash",
			"npm|pkg-a-added",
			"npm|pkg-a-updated",
			"npm|pruned-delta-pkg",
		}
		wantP := workflow.OwnedPackageTargetSlotCount(int64(len(wantKeys)), targetLimit)
		seen := map[string]workflow.OwnedPackageDependencyTarget{}
		for slot := int64(0); slot < wantP; slot++ {
			page, err := store.ListOwnedPackageDependencyTargets(ctx, workflow.OwnedPackageDependencyTargetFilter{
				Ecosystems:                  []string{"npm", "maven"},
				Limit:                       targetLimit + 1,
				TargetLimit:                 targetLimit,
				RotationBucket:              slot,
				VersionSpecific:             false,
				ExpandPackageManagerAliases: true,
			})
			if err != nil {
				t.Fatalf("clock slot %d read error = %v", slot, err)
			}
			if page.Window.TotalTargets != int64(len(wantKeys)) || page.Window.SlotCount != wantP {
				t.Fatalf("clock slot %d window T=%d P=%d, want T=%d P=%d",
					slot, page.Window.TotalTargets, page.Window.SlotCount, len(wantKeys), wantP)
			}
			for _, target := range page.Targets {
				key := target.Ecosystem + "|" + target.PackageName
				if _, dup := seen[key]; dup {
					t.Fatalf("duplicate registry target %q across clock slots", key)
				}
				seen[key] = target
				wantHash := ownedPackageRegistryKeyHashLow24(target.Ecosystem, target.PackageName)
				if target.KeyHashLow24 != wantHash {
					t.Fatalf("registry key_hash_low24(%s) = %d, want %d", key, target.KeyHashLow24, wantHash)
				}
				if gotSlot := int64(target.KeyHashLow24) % wantP; gotSlot != slot {
					t.Fatalf("registry target %s landed in slot %d, want %d", key, slot, gotSlot)
				}
			}
		}
		gotKeys := make([]string, 0, len(seen))
		for k := range seen {
			gotKeys = append(gotKeys, k)
		}
		slices.Sort(gotKeys)
		if !slices.Equal(gotKeys, wantKeys) {
			t.Fatalf("registry targets = %v, want %v", gotKeys, wantKeys)
		}
		if got := seen["npm|pkg-a-updated"].Version; got != "2.0.0" {
			t.Fatalf("pkg-a-updated version = %q, want 2.0.0 (delta must override base 1.0.0)", got)
		}
	})

	t.Run("vulnerability shape (VersionSpecific true, SlotProgress V=1024) overlays unchanged base manifests", func(t *testing.T) {
		const (
			targetLimit = 4 // T=8 -> P=4 -> V/P = 256 virtual slots per window
			instanceID  = "osv-delta-10007"
			baseBucket  = int64(500000)
		)
		wantKeys := []string{
			"maven|org.example:unchanged-gradle|1.2.3",
			"npm|express|4.19.2",
			"npm|full-only-pkg|1.0.0",
			"npm|lodash|4.17.20",
			"npm|lodash|4.17.21",
			"npm|pkg-a-added|3.0.0",
			"npm|pkg-a-updated|2.0.0",
			"npm|pruned-delta-pkg|1.0.0",
		}
		wantP := workflow.OwnedPackageTargetSlotCount(int64(len(wantKeys)), targetLimit)
		wantPerWindow := vulnconfig.OwnedPackageVirtualSlotCount / int(wantP)

		seen := map[string]workflow.OwnedPackageDependencyTarget{}
		var firstPage workflow.OwnedPackageDependencyTargetPage
		for w := int64(0); w < wantP; w++ {
			bucket := baseBucket + w
			windowStart := bucket * int64((30 * time.Minute).Seconds())
			selector := vulnconfig.OwnedTargetSlotSelector{
				CollectorInstanceID: instanceID,
				DerivationKind:      vulnconfig.SlotDerivationKindVulnerability,
				WindowStartUnix:     windowStart,
			}
			page, err := store.ListOwnedPackageDependencyTargets(ctx, workflow.OwnedPackageDependencyTargetFilter{
				Ecosystems:                  []string{"npm", "maven"},
				Limit:                       targetLimit + 1,
				TargetLimit:                 targetLimit,
				RotationBucket:              bucket,
				VersionSpecific:             true,
				ExpandPackageManagerAliases: true,
				IncludeSBTOwnedTargets:      true,
				SlotProgress:                selector,
			})
			if err != nil {
				t.Fatalf("slot-progress window %d read error = %v", w, err)
			}
			if page.Window.TotalTargets != int64(len(wantKeys)) || page.Window.SlotCount != wantP {
				t.Fatalf("slot-progress window %d T=%d P=%d, want T=%d P=%d",
					w, page.Window.TotalTargets, page.Window.SlotCount, len(wantKeys), wantP)
			}
			if page.Selection.Mode != vulnconfig.SlotSelectionOldest || len(page.Selection.PickedSlots) != wantPerWindow {
				t.Fatalf("slot-progress window %d mode=%q picked=%d, want oldest and %d",
					w, page.Selection.Mode, len(page.Selection.PickedSlots), wantPerWindow)
			}
			pickedSet := make(map[int]struct{}, len(page.Selection.PickedSlots))
			for _, vs := range page.Selection.PickedSlots {
				pickedSet[vs] = struct{}{}
			}
			for _, target := range page.Targets {
				key := target.Ecosystem + "|" + target.PackageName + "|" + target.Version
				if _, dup := seen[key]; dup {
					t.Fatalf("duplicate vulnerability target %q across slot-progress windows", key)
				}
				seen[key] = target
				wantHash := ownedPackageSlotKeyHashLow24(target.Ecosystem, target.PackageName, target.Version)
				if target.KeyHashLow24 != wantHash {
					t.Fatalf("vuln key_hash_low24(%s) = %d, want %d", key, target.KeyHashLow24, wantHash)
				}
				vslot := vulnconfig.VirtualSlotOfKeyHash(target.KeyHashLow24)
				if _, ok := pickedSet[vslot]; !ok {
					t.Fatalf("vuln target %s virtual slot %d not in picked slots", key, vslot)
				}
			}
			if w == 0 {
				firstPage = page
			}
			if _, err := control.AdvanceOwnedTargetSlotProgress(ctx, vulnconfig.OwnedTargetSlotAdvance{
				CollectorKind:       scope.CollectorVulnerabilityIntelligence,
				CollectorInstanceID: instanceID,
				DerivationKind:      vulnconfig.SlotDerivationKindVulnerability,
				WindowStartUnix:     windowStart,
				PlannedAt:           time.Now().UTC(),
				Slots:               page.Selection.AdvanceSlots,
			}); err != nil {
				t.Fatalf("advance slot progress window %d: %v", w, err)
			}
			if w == 0 {
				reuse, err := store.ListOwnedPackageDependencyTargets(ctx, workflow.OwnedPackageDependencyTargetFilter{
					Ecosystems:                  []string{"npm", "maven"},
					Limit:                       targetLimit + 1,
					TargetLimit:                 targetLimit,
					RotationBucket:              bucket,
					VersionSpecific:             true,
					ExpandPackageManagerAliases: true,
					IncludeSBTOwnedTargets:      true,
					SlotProgress:                selector,
				})
				if err != nil {
					t.Fatalf("same-bucket reuse read error = %v", err)
				}
				if reuse.Selection.Mode != vulnconfig.SlotSelectionSameBucketReuse ||
					!slices.Equal(reuse.Selection.PickedSlots, firstPage.Selection.PickedSlots) ||
					!slices.Equal(reuse.Targets, firstPage.Targets) {
					t.Fatalf("same-bucket reuse mismatch: mode=%q targets=%d vs %d",
						reuse.Selection.Mode, len(reuse.Targets), len(firstPage.Targets))
				}
			}
		}
		gotKeys := make([]string, 0, len(seen))
		for k := range seen {
			gotKeys = append(gotKeys, k)
		}
		slices.Sort(gotKeys)
		if !slices.Equal(gotKeys, wantKeys) {
			t.Fatalf("vulnerability targets = %v, want %v", gotKeys, wantKeys)
		}
	})

	t.Run("EXPLAIN (ANALYZE, BUFFERS) confirms partition pruning and index scans", func(t *testing.T) {
		// Seed 400 code dependency rows + 200 non-code supply_chain rows so
		// the PG 18.7 planner prefers index scans over tiny-table Seq Scans
		// and exercises LIST partition pruning across fact_records leaves.
		if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, collector_kind,
     source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
SELECT 'pad-code-' || n, 'scope-full-2', 'gen-full2-active', 'content_entity', 'dep:pad:' || n, 'git',
    'git', 'pad-code-' || n, '2026-11-01T10:01:00Z'::timestamptz, now(), FALSE,
    jsonb_build_object('repo_id', 'scope-full-2', 'relative_path', 'pad/package.json', 'entity_type', 'Variable',
      'entity_name', 'pad-pkg-' || lpad(n::text, 3, '0'),
      'entity_metadata', jsonb_build_object('config_kind', 'dependency', 'package_manager', 'npm', 'value', '1.0.0', 'lockfile', 'true')),
    fact_domain_family('content_entity')
FROM generate_series(1, 400) AS n
UNION ALL
SELECT 'pad-vuln-' || n, 'scope-full-2', 'gen-full2-active', 'vulnerability.cve', 'cve:pad:' || n, 'osv',
    'osv', 'pad-vuln-' || n, '2026-11-01T10:01:00Z'::timestamptz, now(), FALSE,
    jsonb_build_object('cve_id', 'CVE-2026-' || lpad(n::text, 4, '0')),
    fact_domain_family('vulnerability.cve')
FROM generate_series(1, 200) AS n;
ANALYZE ingestion_scopes; ANALYZE scope_generations; ANALYZE fact_records;
`); err != nil {
			t.Fatalf("seed EXPLAIN padding fixture: %v", err)
		}
		pms := ownedPackageManagerFilterValues([]string{"npm", "maven"}, true, true)
		baseQuery, err := factoverlay.DeriveBaseQuery(ownedPackageBaseCandidatesActiveQuery, ownedPackageBaseCandidatesScopeParam)
		if err != nil {
			t.Fatalf("deriveDeltaOverlayBaseQuery: %v", err)
		}
		overlaidClock, err := deriveOwnedPackageOverlaidQuery(ListDependencyTargetsQuery(false, true), true, 5)
		if err != nil {
			t.Fatalf("deriveOwnedPackageOverlaidQuery(clock): %v", err)
		}
		overlaidProg, err := deriveOwnedPackageOverlaidQuery(listOwnedPackageDependencySlotProgressQuery(true, true), true, 9)
		if err != nil {
			t.Fatalf("deriveOwnedPackageOverlaidQuery(slot_progress): %v", err)
		}
		explainCheck := func(label, q string, args []any, requireCodeOnly bool) {
			t.Helper()
			rows, err := db.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+q, args...)
			if err != nil {
				t.Fatalf("EXPLAIN %s: %v", label, err)
			}
			defer func() { _ = rows.Close() }()
			var lines []string
			for rows.Next() {
				var line string
				if err := rows.Scan(&line); err != nil {
					t.Fatalf("scan EXPLAIN %s: %v", label, err)
				}
				lines = append(lines, line)
			}
			plan := strings.Join(lines, "\n")
			t.Logf("EXPLAIN (%s):\n%s", label, plan)
			if strings.Contains(plan, "Seq Scan on fact_records_code") || strings.Contains(plan, "Seq Scan on fact_records_supply_chain") {
				t.Fatalf("%s fell back to Seq Scan on populated fact_records partition:\n%s", label, plan)
			}
			if requireCodeOnly {
				for _, other := range []string{
					"fact_records_cloud_infra", "fact_records_documentation", "fact_records_identity_secrets",
					"fact_records_kubernetes_runtime", "fact_records_operations", "fact_records_reducer_derived",
					"fact_records_supply_chain",
				} {
					if strings.Contains(plan, other) {
						t.Fatalf("%s failed partition pruning (touched %s):\n%s", label, other, plan)
					}
				}
			}
		}
		explainCheck("base-only clock", ListDependencyTargetsQuery(false, true), []any{pms, 50, int64(0), 50}, true)
		explainCheck("base-only slot-progress", listOwnedPackageDependencySlotProgressQuery(true, true), []any{pms, 50, int64(0), 50, int64(1024), "osv-delta-10007", vulnconfig.SlotDerivationKindVulnerability, int64(0)}, true)
		explainCheck("delta base-candidates", baseQuery, []any{pms, []string{"gen-delta1-base", "gen-pruned3-base"}}, true)
		explainCheck("delta overlaid clock", overlaidClock, []any{pms, 50, int64(0), 50, []string{"d1-base-b-lodash", "d1-base-b-express", "d1-base-b-gradle"}}, true)
		explainCheck("delta overlaid slot-progress", overlaidProg, []any{pms, 50, int64(0), 50, int64(1024), "osv-delta-10007", vulnconfig.SlotDerivationKindVulnerability, int64(0), []string{"d1-base-b-lodash", "d1-base-b-express", "d1-base-b-gradle"}}, true)
	})
}

func seedOwnedDeltaOverlayFullOnlyFixture(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes
    (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key,
     observed_at, ingested_at, status, active_generation_id)
VALUES ('scope-full-2', 'repository', 'git', 'repo-full-2', 'git', 'repository:full-2', now(), now(), 'active', 'gen-full2-active');
INSERT INTO scope_generations
    (generation_id, scope_id, trigger_kind, observed_at, ingested_at, activated_at, status, is_delta, source_commit_sha)
VALUES ('gen-full2-active', 'scope-full-2', 'snapshot', now(), now(), now(), 'active', false, 'commit-full-2');
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, collector_kind,
     source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
VALUES
    ('full2-pkg', 'scope-full-2', 'gen-full2-active', 'content_entity', 'dep:full2:only', 'git', 'git', 'full2-pkg',
     '2026-11-01T10:00:00Z', now(), FALSE,
     jsonb_build_object('repo_id', 'scope-full-2', 'relative_path', 'package.json', 'entity_type', 'Variable', 'entity_name', 'full-only-pkg',
       'entity_metadata', jsonb_build_object('config_kind', 'dependency', 'package_manager', 'npm', 'value', '1.0.0', 'lockfile', 'true', 'source_location', 'package.json')),
     fact_domain_family('content_entity')),
    ('full2-lodash', 'scope-full-2', 'gen-full2-active', 'content_entity', 'dep:full2:lodash', 'git', 'git', 'full2-lodash',
     '2026-11-01T10:00:01Z', now(), FALSE,
     jsonb_build_object('repo_id', 'scope-full-2', 'relative_path', 'package.json', 'entity_type', 'Variable', 'entity_name', 'lodash',
       'entity_metadata', jsonb_build_object('config_kind', 'dependency', 'package_manager', 'npm', 'value', '4.17.20', 'lockfile', 'true', 'source_location', 'package.json')),
     fact_domain_family('content_entity'));
`); err != nil {
		t.Fatalf("seed full-only fixture: %v", err)
	}
}

func seedOwnedDeltaOverlayDeltaFixture(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes
    (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key,
     observed_at, ingested_at, status, active_generation_id)
VALUES
    ('scope-delta-1', 'repository', 'git', 'repo-delta-1', 'git', 'repository:delta-1', now(), now(), 'active', 'gen-delta1-head'),
    ('scope-pruned-3', 'repository', 'git', 'repo-pruned-3', 'git', 'repository:pruned-3', now(), now(), 'active', 'gen-pruned3-head');
INSERT INTO scope_generations
    (generation_id, scope_id, trigger_kind, observed_at, ingested_at, activated_at, status, is_delta, source_commit_sha, delta_baseline_commit_sha, delta_union_base_commit_sha)
VALUES
    ('gen-delta1-base', 'scope-delta-1', 'snapshot', now() - interval '2 hour', now() - interval '2 hour', now() - interval '2 hour', 'superseded', false, 'commit-base-1', NULL, NULL),
    ('gen-delta1-head', 'scope-delta-1', 'delta', now(), now(), now(), 'active', true, 'commit-delta-1', 'commit-base-1', 'commit-base-1'),
    ('gen-pruned3-base', 'scope-pruned-3', 'snapshot', now() - interval '2 hour', now() - interval '2 hour', now() - interval '2 hour', 'superseded', false, 'commit-base-3', NULL, NULL),
    ('gen-pruned3-head', 'scope-pruned-3', 'delta', now(), now(), now(), 'active', true, 'commit-delta-3', 'commit-base-3', 'commit-base-3');
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, collector_kind,
     source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
VALUES
    -- Delta 1 base full generation: manifest A (changed), manifest B (unchanged), manifest C (deleted), manifest tomb (tombstoned by key)
    ('d1-base-a-upd', 'scope-delta-1', 'gen-delta1-base', 'content_entity', 'dep:d1:a:upd', 'git', 'git', 'd1-base-a-upd',
     '2026-11-01T09:00:00Z', now(), FALSE,
     jsonb_build_object('repo_id', 'scope-delta-1', 'relative_path', 'services/api/package.json', 'entity_type', 'Variable', 'entity_name', 'pkg-a-updated',
       'entity_metadata', jsonb_build_object('config_kind', 'dependency', 'package_manager', 'npm', 'value', '1.0.0', 'lockfile', 'true', 'source_location', 'services/api/package.json')),
     fact_domain_family('content_entity')),
    ('d1-base-a-rem', 'scope-delta-1', 'gen-delta1-base', 'content_entity', 'dep:d1:a:rem', 'git', 'git', 'd1-base-a-rem',
     '2026-11-01T09:00:01Z', now(), FALSE,
     jsonb_build_object('repo_id', 'scope-delta-1', 'relative_path', 'services/api/package.json', 'entity_type', 'Variable', 'entity_name', 'pkg-a-removed',
       'entity_metadata', jsonb_build_object('config_kind', 'dependency', 'package_manager', 'npm', 'value', '1.0.0', 'lockfile', 'true', 'source_location', 'services/api/package.json')),
     fact_domain_family('content_entity')),
    ('d1-base-tomb', 'scope-delta-1', 'gen-delta1-base', 'content_entity', 'dep:d1:tomb', 'git', 'git', 'd1-base-tomb',
     '2026-11-01T09:00:02Z', now(), FALSE,
     jsonb_build_object('repo_id', 'scope-delta-1', 'relative_path', 'services/tomb/package.json', 'entity_type', 'Variable', 'entity_name', 'pkg-a-tombstoned',
       'entity_metadata', jsonb_build_object('config_kind', 'dependency', 'package_manager', 'npm', 'value', '1.0.0', 'lockfile', 'true', 'source_location', 'services/tomb/package.json')),
     fact_domain_family('content_entity')),
    ('d1-base-b-lodash', 'scope-delta-1', 'gen-delta1-base', 'content_entity', 'dep:d1:b:lodash', 'git', 'git', 'd1-base-b-lodash',
     '2026-11-01T09:00:03Z', now(), FALSE,
     jsonb_build_object('repo_id', 'scope-delta-1', 'relative_path', 'services/worker/package.json', 'entity_type', 'Variable', 'entity_name', 'lodash',
       'entity_metadata', jsonb_build_object('config_kind', 'dependency', 'package_manager', 'npm', 'value', '4.17.21', 'lockfile', 'true', 'source_location', 'services/worker/package.json')),
     fact_domain_family('content_entity')),
    ('d1-base-b-express', 'scope-delta-1', 'gen-delta1-base', 'content_entity', 'dep:d1:b:express', 'git', 'git', 'd1-base-b-express',
     '2026-11-01T09:00:04Z', now(), FALSE,
     jsonb_build_object('repo_id', 'scope-delta-1', 'relative_path', 'services/worker/package.json', 'entity_type', 'Variable', 'entity_name', 'express',
       'entity_metadata', jsonb_build_object('config_kind', 'dependency', 'package_manager', 'npm', 'value', '4.19.2', 'lockfile', 'true', 'source_location', 'services/worker/package.json')),
     fact_domain_family('content_entity')),
    ('d1-base-b-gradle', 'scope-delta-1', 'gen-delta1-base', 'content_entity', 'dep:d1:b:gradle', 'git', 'git', 'd1-base-b-gradle',
     '2026-11-01T09:00:05Z', now(), FALSE,
     jsonb_build_object('repo_id', 'scope-delta-1', 'relative_path', 'services/worker/build.gradle', 'entity_type', 'Variable', 'entity_name', 'org.example:unchanged-gradle',
       'entity_metadata', jsonb_build_object('config_kind', 'dependency', 'package_manager', 'gradle', 'value', '1.2.3', 'lockfile', 'false', 'source_location', 'services/worker/build.gradle')),
     fact_domain_family('content_entity')),
    ('d1-base-c-del', 'scope-delta-1', 'gen-delta1-base', 'content_entity', 'dep:d1:c:del', 'git', 'git', 'd1-base-c-del',
     '2026-11-01T09:00:06Z', now(), FALSE,
     jsonb_build_object('repo_id', 'scope-delta-1', 'relative_path', 'services/deleted/package.json', 'entity_type', 'Variable', 'entity_name', 'pkg-c-deleted',
       'entity_metadata', jsonb_build_object('config_kind', 'dependency', 'package_manager', 'npm', 'value', '0.9.0', 'lockfile', 'true', 'source_location', 'services/deleted/package.json')),
     fact_domain_family('content_entity')),
    -- Delta 1 active delta generation: repo fact + manifest A updated/added + explicit tombstone
    ('d1-head-repo', 'scope-delta-1', 'gen-delta1-head', 'repository', 'repository:scope-delta-1', 'git', 'git', 'd1-head-repo',
     '2026-11-01T11:00:00Z', now(), FALSE,
     jsonb_build_object('path', '/repo-delta-1', 'delta_generation', TRUE,
       'delta_relative_paths', jsonb_build_array('services/api/package.json'),
       'delta_deleted_relative_paths', jsonb_build_array('services/deleted/package.json')),
     fact_domain_family('repository')),
    ('d1-head-a-upd', 'scope-delta-1', 'gen-delta1-head', 'content_entity', 'dep:d1:a:upd', 'git', 'git', 'd1-head-a-upd',
     '2026-11-01T11:00:01Z', now(), FALSE,
     jsonb_build_object('repo_id', 'scope-delta-1', 'relative_path', 'services/api/package.json', 'entity_type', 'Variable', 'entity_name', 'pkg-a-updated',
       'entity_metadata', jsonb_build_object('config_kind', 'dependency', 'package_manager', 'npm', 'value', '2.0.0', 'lockfile', 'true', 'source_location', 'services/api/package.json')),
     fact_domain_family('content_entity')),
    ('d1-head-a-add', 'scope-delta-1', 'gen-delta1-head', 'content_entity', 'dep:d1:a:add', 'git', 'git', 'd1-head-a-add',
     '2026-11-01T11:00:02Z', now(), FALSE,
     jsonb_build_object('repo_id', 'scope-delta-1', 'relative_path', 'services/api/package.json', 'entity_type', 'Variable', 'entity_name', 'pkg-a-added',
       'entity_metadata', jsonb_build_object('config_kind', 'dependency', 'package_manager', 'npm', 'value', '3.0.0', 'lockfile', 'true', 'source_location', 'services/api/package.json')),
     fact_domain_family('content_entity')),
    ('d1-head-tomb', 'scope-delta-1', 'gen-delta1-head', 'content_entity', 'dep:d1:tomb', 'git', 'git', 'd1-head-tomb',
     '2026-11-01T11:00:03Z', now(), TRUE,
     jsonb_build_object('repo_id', 'scope-delta-1', 'relative_path', 'services/tomb/package.json', 'entity_type', 'Variable', 'entity_name', 'pkg-a-tombstoned'),
     fact_domain_family('content_entity')),
    -- Pruned delta 3: superseded base has a retention event (must refuse base, keep delta)
    ('p3-base-pkg', 'scope-pruned-3', 'gen-pruned3-base', 'content_entity', 'dep:p3:base', 'git', 'git', 'p3-base-pkg',
     '2026-11-01T09:00:00Z', now(), FALSE,
     jsonb_build_object('repo_id', 'scope-pruned-3', 'relative_path', 'unchanged/package.json', 'entity_type', 'Variable', 'entity_name', 'pruned-base-pkg',
       'entity_metadata', jsonb_build_object('config_kind', 'dependency', 'package_manager', 'npm', 'value', '1.0.0', 'lockfile', 'true', 'source_location', 'unchanged/package.json')),
     fact_domain_family('content_entity')),
    ('p3-head-repo', 'scope-pruned-3', 'gen-pruned3-head', 'repository', 'repository:scope-pruned-3', 'git', 'git', 'p3-head-repo',
     '2026-11-01T11:00:00Z', now(), FALSE,
     jsonb_build_object('path', '/repo-pruned-3', 'delta_generation', TRUE,
       'delta_relative_paths', jsonb_build_array('changed/package.json'),
       'delta_deleted_relative_paths', '[]'::jsonb),
     fact_domain_family('repository')),
    ('p3-head-pkg', 'scope-pruned-3', 'gen-pruned3-head', 'content_entity', 'dep:p3:delta', 'git', 'git', 'p3-head-pkg',
     '2026-11-01T11:00:01Z', now(), FALSE,
     jsonb_build_object('repo_id', 'scope-pruned-3', 'relative_path', 'changed/package.json', 'entity_type', 'Variable', 'entity_name', 'pruned-delta-pkg',
       'entity_metadata', jsonb_build_object('config_kind', 'dependency', 'package_manager', 'npm', 'value', '1.0.0', 'lockfile', 'true', 'source_location', 'changed/package.json')),
     fact_domain_family('content_entity'));
`); err != nil {
		t.Fatalf("seed delta fixture: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO generation_retention_events
    (event_id, scope_id_hash, generation_id_hash, scope_class, policy_scope, policy_revision, reason, row_counts, pruned_at)
VALUES ('event-pruned-3', $1, $2, 'repository', 'default', 'r1', 'superseded', '{}'::jsonb, now())`,
		generation.RetentionHashID("scope", "scope-pruned-3"),
		generation.RetentionHashID("generation", "gen-pruned3-base"),
	); err != nil {
		t.Fatalf("seed prune event for scope-pruned-3: %v", err)
	}
	if _, err := db.ExecContext(ctx, `ANALYZE ingestion_scopes; ANALYZE scope_generations; ANALYZE fact_records; ANALYZE generation_retention_events`); err != nil {
		t.Fatalf("analyze delta fixture: %v", err)
	}
}
