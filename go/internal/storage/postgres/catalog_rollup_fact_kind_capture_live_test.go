// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

// Live PostgreSQL 18 proofs for #12104: advisory_catalog_rollup dirty-scope
// capture fires on fact kind and existing rollup membership (not only
// scope_kind = 'vulnerability_intelligence') across activation, rotation,
// retirement, and deletion, with index-anchored EXPLAIN (ANALYZE, BUFFERS)
// plans and concurrent projectorqueue.ProjectorQueue.Ack throughput.

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/advisory/rollup"
)

func TestAdvisoryCatalogRollupNonCanonicalScopeCaptureLive(t *testing.T) {
	ctx, db, now := openAdvisoryRollupCaptureLiveDB(t, "adv_cap_12104")
	store := rollup.NewStore(db)
	store.BatchSize = 50

	// Seed a baseline canonical vulnerability_intelligence scope and complete the
	// initial full sweep so backfill_complete = true and dirty queue is empty.
	commitAndAckScopeGeneration(
		t, ctx, db, now,
		"vuln-intel://baseline/nvd",
		scope.KindVulnerabilityIntelligence,
		"vulnerability_intelligence",
		"gen:baseline-nvd-1",
		[]facts.Envelope{
			makeAdvisoryEnvelope(now, "vuln-intel://baseline/nvd", "gen:baseline-nvd-1",
				"base-cve-1", "vulnerability.cve", "vulnerability_intelligence", map[string]any{
					"cve_id":         "CVE-2026-10001",
					"source":         "nvd",
					"severity_label": "HIGH",
					"cvss_score":     7.5,
					"published_at":   "2026-01-01T00:00:00Z",
				}),
		},
	)
	sweepRes, err := store.RunFullSweep(ctx)
	if err != nil {
		t.Fatalf("initial RunFullSweep: %v", err)
	}
	if !sweepRes.Completed {
		t.Fatalf("initial RunFullSweep Completed = false, want true (%+v)", sweepRes)
	}
	if _, err := store.DrainDirtyScopes(ctx); err != nil {
		t.Fatalf("drain initial dirty marks: %v", err)
	}
	ready, err := rollup.IsReady(ctx, SQLDB{DB: db})
	if err != nil || !ready {
		t.Fatalf("IsReady after initial sweep = (%v, %v), want (true, nil)", ready, err)
	}
	if _, depth, err := store.DirtyQueueDepth(ctx); err != nil || depth != 0 {
		t.Fatalf("dirty queue depth after initial drain = (%d, %v), want (0, nil)", depth, err)
	}

	// 1. Unrelated non-canonical scopes (component + repository) must NOT enqueue dirty marks.
	t.Run("unrelated scopes stay quiet", func(t *testing.T) {
		commitAndAckScopeGeneration(
			t, ctx, db, now.Add(time.Second),
			"component://quiet/service-a",
			scope.ScopeKind("component"),
			"component_extension",
			"gen:quiet-comp-1",
			[]facts.Envelope{
				makeAdvisoryEnvelope(now, "component://quiet/service-a", "gen:quiet-comp-1",
					"quiet-fact-1", "file", "component_extension", map[string]any{"relative_path": "README.md"}),
			},
		)
		commitAndAckScopeGeneration(
			t, ctx, db, now.Add(2*time.Second),
			"repo://quiet/repo-a",
			scope.KindRepository,
			"git",
			"gen:quiet-repo-1",
			[]facts.Envelope{
				makeAdvisoryEnvelope(now, "repo://quiet/repo-a", "gen:quiet-repo-1",
					"quiet-repo-fact-1", "file", "git", map[string]any{"relative_path": "main.go"}),
			},
		)
		if _, depth, err := store.DirtyQueueDepth(ctx); err != nil || depth != 0 {
			t.Fatalf("dirty queue depth after unrelated scopes = (%d, %v), want (0, nil)", depth, err)
		}
		if _, err := db.ExecContext(ctx, `UPDATE scope_generations SET status = 'superseded' WHERE scope_id = 'repo://quiet/repo-a'`); err != nil {
			t.Fatalf("supersede quiet repo generation: %v", err)
		}
		if _, err := db.ExecContext(ctx, `DELETE FROM ingestion_scopes WHERE scope_id IN ('component://quiet/service-a', 'repo://quiet/repo-a')`); err != nil {
			t.Fatalf("delete quiet scopes: %v", err)
		}
		if _, depth, err := store.DirtyQueueDepth(ctx); err != nil || depth != 0 {
			t.Fatalf("dirty queue depth after retiring/deleting unrelated scopes = (%d, %v), want (0, nil)", depth, err)
		}
	})

	// 2. Non-canonical scope_kind='component' carrying vulnerability.cve activates after
	// completed sweep and appears in advisory_catalog_rollup after ONE drain.
	t.Run("component scope cve activation and rotation", func(t *testing.T) {
		const scopeID = "component://ext/advisory-cve-1"
		const cveKey = "CVE-2026-12104"
		commitAndAckScopeGeneration(
			t, ctx, db, now.Add(10*time.Second),
			scopeID,
			scope.ScopeKind("component"),
			"component_extension",
			"gen:ext-cve-1",
			[]facts.Envelope{
				makeAdvisoryEnvelope(now, scopeID, "gen:ext-cve-1",
					"ext-cve-1", "vulnerability.cve", "component_extension", map[string]any{
						"cve_id":         cveKey,
						"source":         "nvd",
						"severity_label": "CRITICAL",
						"cvss_score":     9.8,
						"published_at":   "2026-02-01T00:00:00Z",
					}),
			},
		)
		if _, depth, err := store.DirtyQueueDepth(ctx); err != nil || depth == 0 {
			t.Fatalf("dirty queue depth after component CVE activation = (%d, %v), want > 0", depth, err)
		}
		drainRes, err := store.DrainDirtyScopes(ctx)
		if err != nil {
			t.Fatalf("DrainDirtyScopes after component CVE activation: %v", err)
		}
		if drainRes.DirtyRowsDrained == 0 {
			t.Fatalf("expected DirtyRowsDrained > 0, got %+v", drainRes)
		}
		snap := readRollupRow(t, ctx, db, cveKey)
		if !snap.Found || snap.CVSSScore != 9.8 {
			t.Fatalf("rollup row for %s after one drain = %+v, want Found=true CVSS=9.8", cveKey, snap)
		}

		// Rotating the component scope to a new generation with NO vulnerability facts
		// must mark dirty and remove CVE-2026-12104 after one drain.
		commitAndAckScopeGeneration(
			t, ctx, db, now.Add(20*time.Second),
			scopeID,
			scope.ScopeKind("component"),
			"component_extension",
			"gen:ext-cve-2-empty",
			[]facts.Envelope{
				makeAdvisoryEnvelope(now, scopeID, "gen:ext-cve-2-empty",
					"ext-non-vuln-1", "file", "component_extension", map[string]any{"relative_path": "empty.txt"}),
			},
		)
		if _, depth, err := store.DirtyQueueDepth(ctx); err != nil || depth == 0 {
			t.Fatalf("dirty queue depth after rotating component scope to non-vuln gen = (%d, %v), want > 0", depth, err)
		}
		if _, err := store.DrainDirtyScopes(ctx); err != nil {
			t.Fatalf("DrainDirtyScopes after rotation to non-vuln gen: %v", err)
		}
		if afterRotate := readRollupRow(t, ctx, db, cveKey); afterRotate.Found {
			t.Fatalf("rollup row for %s still present after rotating to non-vuln gen: %+v", cveKey, afterRotate)
		}
	})

	// 3. Non-canonical component scopes carrying ONLY affected_package and ONLY known_exploited.
	t.Run("component scope affected_package and known_exploited", func(t *testing.T) {
		const pkgScope = "component://ext/advisory-pkg-1"
		const kevScope = "component://ext/advisory-kev-1"
		const baseKey = "CVE-2026-10001"

		commitAndAckScopeGeneration(
			t, ctx, db, now.Add(30*time.Second),
			pkgScope,
			scope.ScopeKind("component"),
			"component_extension",
			"gen:ext-pkg-1",
			[]facts.Envelope{
				makeAdvisoryEnvelope(now, pkgScope, "gen:ext-pkg-1",
					"ext-pkg-1", "vulnerability.affected_package", "component_extension", map[string]any{
						"cve_id":     baseKey,
						"source":     "nvd",
						"ecosystem":  "npm",
						"package_id": "pkg:npm/ext-comp-lib",
						"purl":       "pkg:npm/ext-comp-lib@1.0.0",
					}),
			},
		)
		if _, err := store.DrainDirtyScopes(ctx); err != nil {
			t.Fatalf("DrainDirtyScopes after component affected_package activation: %v", err)
		}
		snap := readRollupRow(t, ctx, db, baseKey)
		if !snap.Found || !slices.Contains(snap.PackageIDs, "pkg:npm/ext-comp-lib") || !slices.Contains(snap.Ecosystems, "npm") {
			t.Fatalf("rollup row for %s missing component affected_package: %+v", baseKey, snap)
		}

		commitAndAckScopeGeneration(
			t, ctx, db, now.Add(40*time.Second),
			kevScope,
			scope.ScopeKind("component"),
			"component_extension",
			"gen:ext-kev-1",
			[]facts.Envelope{
				makeAdvisoryEnvelope(now, kevScope, "gen:ext-kev-1",
					"ext-kev-1", "vulnerability.known_exploited", "component_extension", map[string]any{
						"cve_id": baseKey,
						"source": "cisa",
					}),
			},
		)
		if _, err := store.DrainDirtyScopes(ctx); err != nil {
			t.Fatalf("DrainDirtyScopes after component KEV activation: %v", err)
		}
		snap = readRollupRow(t, ctx, db, baseKey)
		if !snap.Found || !snap.KEV {
			t.Fatalf("rollup row for %s missing component KEV=true: %+v", baseKey, snap)
		}

		if _, err := db.ExecContext(ctx, `UPDATE scope_generations SET status = 'superseded' WHERE scope_id = $1`, kevScope); err != nil {
			t.Fatalf("supersede kev component scope: %v", err)
		}
		if _, err := db.ExecContext(ctx, `DELETE FROM ingestion_scopes WHERE scope_id = $1`, pkgScope); err != nil {
			t.Fatalf("delete pkg component scope: %v", err)
		}
		if _, err := store.DrainDirtyScopes(ctx); err != nil {
			t.Fatalf("DrainDirtyScopes after retiring KEV + deleting pkg component scopes: %v", err)
		}
		snap = readRollupRow(t, ctx, db, baseKey)
		if !snap.Found || snap.KEV || len(snap.PackageIDs) != 0 {
			t.Fatalf("rollup row for %s after removing component KEV/pkg = %+v, want Found=true KEV=false PackageIDs=[]", baseKey, snap)
		}
	})

	// 4. Retirement (generation superseded AND active_generation_id cleared) and deletion
	// (direct scope delete, generation delete, and post-fact-purge scope delete).
	t.Run("retirement and deletion of non-canonical scopes", func(t *testing.T) {
		cases := []struct {
			name     string
			scopeID  string
			genID    string
			cveKey   string
			teardown func(t *testing.T)
		}{
			{
				name:    "supersede scope_generations status",
				scopeID: "component://ext/retire-supersede",
				genID:   "gen:retire-supersede-1",
				cveKey:  "CVE-2026-12201",
				teardown: func(t *testing.T) {
					if _, err := db.ExecContext(ctx, `UPDATE scope_generations SET status = 'superseded' WHERE scope_id = $1`, "component://ext/retire-supersede"); err != nil {
						t.Fatalf("supersede generation: %v", err)
					}
				},
			},
			{
				name:    "deactivate ingestion_scopes active_generation_id",
				scopeID: "component://ext/retire-null-ptr",
				genID:   "gen:retire-null-ptr-1",
				cveKey:  "CVE-2026-12202",
				teardown: func(t *testing.T) {
					if _, err := db.ExecContext(ctx, `UPDATE ingestion_scopes SET active_generation_id = NULL WHERE scope_id = $1`, "component://ext/retire-null-ptr"); err != nil {
						t.Fatalf("null active_generation_id: %v", err)
					}
				},
			},
			{
				name:    "delete ingestion_scopes directly (cascade)",
				scopeID: "component://ext/delete-scope-direct",
				genID:   "gen:delete-scope-direct-1",
				cveKey:  "CVE-2026-12203",
				teardown: func(t *testing.T) {
					if _, err := db.ExecContext(ctx, `DELETE FROM ingestion_scopes WHERE scope_id = $1`, "component://ext/delete-scope-direct"); err != nil {
						t.Fatalf("delete ingestion_scopes: %v", err)
					}
				},
			},
			{
				name:    "delete active scope_generations directly",
				scopeID: "component://ext/delete-gen-direct",
				genID:   "gen:delete-gen-direct-1",
				cveKey:  "CVE-2026-12204",
				teardown: func(t *testing.T) {
					if _, err := db.ExecContext(ctx, `DELETE FROM scope_generations WHERE scope_id = $1`, "component://ext/delete-gen-direct"); err != nil {
						t.Fatalf("delete scope_generations: %v", err)
					}
				},
			},
			{
				name:    "purge facts before deleting ingestion_scopes",
				scopeID: "component://ext/delete-post-purge",
				genID:   "gen:delete-post-purge-1",
				cveKey:  "CVE-2026-12205",
				teardown: func(t *testing.T) {
					if _, err := db.ExecContext(ctx, `DELETE FROM fact_records WHERE scope_id = $1`, "component://ext/delete-post-purge"); err != nil {
						t.Fatalf("pre-delete fact_records: %v", err)
					}
					if _, err := db.ExecContext(ctx, `DELETE FROM ingestion_scopes WHERE scope_id = $1`, "component://ext/delete-post-purge"); err != nil {
						t.Fatalf("delete ingestion_scopes post-purge: %v", err)
					}
				},
			},
		}

		for idx, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				commitAndAckScopeGeneration(
					t, ctx, db, now.Add(time.Duration(50+idx)*time.Second),
					tc.scopeID,
					scope.ScopeKind("component"),
					"component_extension",
					tc.genID,
					[]facts.Envelope{
						makeAdvisoryEnvelope(now, tc.scopeID, tc.genID,
							tc.genID+"-cve", "vulnerability.cve", "component_extension", map[string]any{
								"cve_id":         tc.cveKey,
								"source":         "nvd",
								"severity_label": "HIGH",
								"cvss_score":     8.1,
								"published_at":   "2026-03-01T00:00:00Z",
							}),
					},
				)
				if _, err := store.DrainDirtyScopes(ctx); err != nil {
					t.Fatalf("DrainDirtyScopes activation (%s): %v", tc.name, err)
				}
				if got := readRollupRow(t, ctx, db, tc.cveKey); !got.Found {
					t.Fatalf("%s: expected %s in rollup after activation drain", tc.name, tc.cveKey)
				}

				tc.teardown(t)
				if _, depth, err := store.DirtyQueueDepth(ctx); err != nil || depth == 0 {
					t.Fatalf("%s: dirty queue depth after teardown = (%d, %v), want > 0", tc.name, depth, err)
				}
				if _, err := store.DrainDirtyScopes(ctx); err != nil {
					t.Fatalf("DrainDirtyScopes teardown (%s): %v", tc.name, err)
				}
				if got := readRollupRow(t, ctx, db, tc.cveKey); got.Found {
					t.Fatalf("%s: expected %s removed from rollup after teardown drain, still got %+v", tc.name, tc.cveKey, got)
				}
			})
		}
	})
}

func TestAdvisoryCatalogRollupCapturePlanAndAckThroughputLive(t *testing.T) {
	ctx, db, now := openAdvisoryRollupCaptureLiveDB(t, "adv_cap_perf_12104")
	seedAdvisoryCaptureScaleCorpus(t, ctx, db, now)

	store := rollup.NewStore(db)
	store.BatchSize = 500
	if _, err := store.RunFullSweep(ctx); err != nil {
		t.Fatalf("scale RunFullSweep: %v", err)
	}
	for _, table := range []string{
		"fact_records",
		"ingestion_scopes",
		"scope_generations",
		"advisory_catalog_rollup",
		"advisory_catalog_rollup_scope_keys",
	} {
		if _, err := db.ExecContext(ctx, "VACUUM ANALYZE "+table); err != nil {
			t.Fatalf("VACUUM ANALYZE %s: %v", table, err)
		}
	}

	// 1. Verify EXPLAIN (ANALYZE, BUFFERS) of every probe under both custom and generic plans.
	probes := []struct {
		name      string
		sql       string
		args      []any
		wantIdx   string
		forbidSub []string
	}{
		{
			name: "probe_cve_miss_repo",
			sql: `SELECT 1 FROM fact_records AS f
				WHERE f.scope_id = $1 AND f.generation_id = $2
				  AND f.fact_kind = 'vulnerability.cve' AND f.is_tombstone = FALSE
				ORDER BY f.fact_id ASC LIMIT 1`,
			args:      []any{"repo://scale/r-1", "gen:scale-r-1-1"},
			wantIdx:   "fact_records_vulnerability_cve_active_scan_idx",
			forbidSub: []string{"Seq Scan on fact_records", "fact_records_scope_generation_idx"},
		},
		{
			name: "probe_cve_hit_vuln",
			sql: `SELECT 1 FROM fact_records AS f
				WHERE f.scope_id = $1 AND f.generation_id = $2
				  AND f.fact_kind = 'vulnerability.cve' AND f.is_tombstone = FALSE
				ORDER BY f.fact_id ASC LIMIT 1`,
			args:      []any{"vuln-intel://scale/v-1", "gen:scale-v-1-1"},
			wantIdx:   "fact_records_vulnerability_cve_active_scan_idx",
			forbidSub: []string{"Seq Scan on fact_records", "fact_records_scope_generation_idx"},
		},
		{
			name: "probe_affected_package_miss_repo",
			sql: `SELECT 1 FROM fact_records AS f
				WHERE f.scope_id = $1 AND f.generation_id = $2
				  AND f.fact_kind = 'vulnerability.affected_package' AND f.is_tombstone = FALSE
				ORDER BY f.fact_id ASC LIMIT 1`,
			args:      []any{"repo://scale/r-1", "gen:scale-r-1-1"},
			wantIdx:   "fact_records_vulnerability_affected_package_active_scan_idx",
			forbidSub: []string{"Seq Scan on fact_records", "fact_records_scope_generation_idx"},
		},
		{
			name: "probe_known_exploited_miss_repo",
			sql: `SELECT 1 FROM fact_records AS f
				WHERE f.scope_id = $1 AND f.generation_id = $2
				  AND f.fact_kind = 'vulnerability.known_exploited' AND f.is_tombstone = FALSE
				ORDER BY f.fact_id ASC LIMIT 1`,
			args:      []any{"repo://scale/r-1", "gen:scale-r-1-1"},
			wantIdx:   "fact_records_vulnerability_known_exploited_active_scan_idx",
			forbidSub: []string{"Seq Scan on fact_records", "fact_records_scope_generation_idx"},
		},
		{
			name: "probe_scope_keys_miss_repo",
			sql: `SELECT 1 FROM advisory_catalog_rollup_scope_keys AS sk
				WHERE sk.scope_id = $1
				ORDER BY sk.advisory_key ASC LIMIT 1`,
			args:      []any{"repo://scale/r-1"},
			wantIdx:   "advisory_catalog_rollup_scope_keys_pkey",
			forbidSub: []string{"Seq Scan on advisory_catalog_rollup_scope_keys"},
		},
		{
			name: "probe_scope_keys_hit_vuln",
			sql: `SELECT 1 FROM advisory_catalog_rollup_scope_keys AS sk
				WHERE sk.scope_id = $1
				ORDER BY sk.advisory_key ASC LIMIT 1`,
			args:      []any{"vuln-intel://scale/v-1"},
			wantIdx:   "advisory_catalog_rollup_scope_keys_pkey",
			forbidSub: []string{"Seq Scan on advisory_catalog_rollup_scope_keys"},
		},
		{
			name: "probe_combined_three_kinds_miss_repo",
			sql: `SELECT
				EXISTS (SELECT 1 FROM (SELECT 1 FROM fact_records AS f WHERE f.scope_id = $1 AND f.generation_id = $2 AND f.fact_kind = 'vulnerability.cve' AND f.is_tombstone = FALSE ORDER BY f.fact_id ASC LIMIT 1) AS cve_hit)
				OR EXISTS (SELECT 1 FROM (SELECT 1 FROM fact_records AS f WHERE f.scope_id = $1 AND f.generation_id = $2 AND f.fact_kind = 'vulnerability.affected_package' AND f.is_tombstone = FALSE ORDER BY f.fact_id ASC LIMIT 1) AS pkg_hit)
				OR EXISTS (SELECT 1 FROM (SELECT 1 FROM fact_records AS f WHERE f.scope_id = $1 AND f.generation_id = $2 AND f.fact_kind = 'vulnerability.known_exploited' AND f.is_tombstone = FALSE ORDER BY f.fact_id ASC LIMIT 1) AS kev_hit)`,
			args:      []any{"repo://scale/r-1", "gen:scale-r-1-1"},
			wantIdx:   "fact_records_vulnerability_known_exploited_active_scan_idx",
			forbidSub: []string{"Seq Scan on fact_records", "fact_records_scope_generation_idx"},
		},
	}

	for _, p := range probes {
		for _, mode := range []string{"force_custom_plan", "force_generic_plan"} {
			plan := explainCaptureProbe(t, ctx, db, p.name, mode, p.sql, p.args...)
			if !strings.Contains(plan, p.wantIdx) {
				t.Fatalf("%s (%s) did not use %s:\n%s", p.name, mode, p.wantIdx, plan)
			}
			for _, bad := range p.forbidSub {
				if bad == "Seq Scan on fact_records" {
					if planSeqScansOwnedLeafOrRowReturningSibling(plan, "fact_records_supply_chain") {
						t.Fatalf("%s (%s) unexpectedly Seq-Scanned fact_records_supply_chain or a row-returning leaf:\n%s", p.name, mode, plan)
					}
					continue
				}
				if bad == "fact_records_scope_generation_idx" && strings.Contains(plan, "fact_records_supply_chain_scope_id_generation_id_") {
					t.Fatalf("%s (%s) unexpectedly used partitioned scope_generation index on supply_chain:\n%s", p.name, mode, plan)
				}
				if strings.Contains(plan, bad) {
					t.Fatalf("%s (%s) unexpectedly contained %q:\n%s", p.name, mode, bad, plan)
				}
			}
		}
	}

	// 2. Concurrent projectorqueue.ProjectorQueue.Ack throughput and latency under 8 concurrent workers
	// rotating all 200 repository scopes from gen-1 to gen-2 with zero added lock wait.
	runAdvisoryCaptureConcurrentAckBench(t, ctx, db, now, 8, 200)

	// 3. Re-applying bootstrap must be idempotent and preserve SECURITY DEFINER +
	// pinned search_path + revoked PUBLIC execute on all capture functions.
	if err := ApplyBootstrap(ctx, SQLDB{DB: db}); err != nil {
		t.Fatalf("second ApplyBootstrap idempotency: %v", err)
	}
	assertAdvisoryCaptureFunctionHardening(t, ctx, db)
}
