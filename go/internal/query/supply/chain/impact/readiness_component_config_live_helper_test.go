// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract/packet"
	storagepostgres "github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

// runReadinessComponentConfigLive verifies #13144 Bug 2 on a live PostgreSQL 18
// database: eshu.component.instance.v1 vulnerability_intelligence instances
// unwrap component_config for derived ecosystems, static targets, NVD rolling
// window anchor suppression, and malformed-target validation; replace (never
// merge) top-level keys; fail closed on non-object component_config; preserve
// legacy instances unchanged; and never pin a component_id spelling.
func runReadinessComponentConfigLive(t *testing.T, ctx context.Context, db *sql.DB, now time.Time) {
	t.Helper()

	// Disable the fixture's pre-seeded legacy instance during this subtest so
	// every case observes only the collector_instances rows it seeds.
	if _, err := db.ExecContext(ctx, `UPDATE collector_instances SET enabled = FALSE WHERE instance_id = 'os-vuln-intel'`); err != nil {
		t.Fatalf("disable os-vuln-intel for component_config isolation: %v", err)
	}
	t.Cleanup(func() {
		_, _ = db.ExecContext(ctx, `DELETE FROM collector_instances WHERE instance_id LIKE 'v1-cfg-%'`)
		_, _ = db.ExecContext(ctx, `UPDATE collector_instances SET enabled = TRUE WHERE instance_id = 'os-vuln-intel'`)
	})

	store := NewPostgresReadinessStore(db)
	seedComponentConfigFixtureFacts(t, ctx, db, now)

	const (
		alpineDigest = "sha256:e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1"
		npmPkgID     = "npm://registry.npmjs.org/v1cfg-lodash"
		nvdCVE       = "CVE-2026-13144"
	)

	withInstance := func(t *testing.T, instanceID, configJSON string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, `DELETE FROM collector_instances WHERE instance_id LIKE 'v1-cfg-%'`); err != nil {
			t.Fatalf("cleanup v1-cfg instances: %v", err)
		}
		if _, err := db.ExecContext(ctx, `
INSERT INTO collector_instances
  (instance_id, collector_kind, mode, enabled, claims_enabled, configuration,
   last_observed_at, created_at, updated_at)
VALUES ($1, 'vulnerability_intelligence', 'continuous', TRUE, TRUE, $2::jsonb, $3, $3, $3)`,
			instanceID, configJSON, now); err != nil {
			t.Fatalf("insert collector_instance %s: %v", instanceID, err)
		}
	}

	t.Run("v1_component_config_derived_installed_and_owned_and_static_targets_and_rolling_nvd", func(t *testing.T) {
		const instID = "v1-cfg-full"
		seedComponentConfigSourceStates(t, ctx, db, instID, now)
		withInstance(t, instID, `{
			"schema_version": "eshu.component.instance.v1",
			"component_id": "dev.eshu.collector.vulnerability_intelligence",
			"component_config": {
				"targets": [
					{
						"scope_id": "vuln-intel://nvd/cve/13144",
						"source": "nvd",
						"cve_ids": ["CVE-2026-13144"]
					},
					{
						"scope_id": "vuln-intel://nvd/static-window-anchor",
						"source": "nvd",
						"modified_start": "2026-05-01T00:00:00Z",
						"modified_end": "2026-05-02T00:00:00Z"
					}
				],
				"derive_nvd_rolling_windows": {"enabled": true},
				"derive_from_installed_evidence": {"enabled": true, "sources": ["osv"], "ecosystems": ["alpine"]},
				"derive_from_owned_packages": {"enabled": true, "sources": ["osv"], "ecosystems": ["npm"]}
			}
		}`)

		// 1. Derived installed evidence (alpine) from v1 component_config.
		alpineSnap, err := store.ReadSupplyChainImpactReadiness(ctx, ReadinessQuery{SubjectDigest: alpineDigest})
		if err != nil {
			t.Fatalf("ReadSupplyChainImpactReadiness(alpine digest): %v", err)
		}
		if !hasSourceState(alpineSnap.SourceStates, "osv", "derived://osv/alpine", "fresh") {
			t.Fatalf("alpine source_states = %#v, want fresh derived://osv/alpine", alpineSnap.SourceStates)
		}

		// 2. Derived owned packages (npm) from v1 component_config.
		npmSnap, err := store.ReadSupplyChainImpactReadiness(ctx, ReadinessQuery{PackageID: npmPkgID})
		if err != nil {
			t.Fatalf("ReadSupplyChainImpactReadiness(npm package): %v", err)
		}
		if !hasSourceState(npmSnap.SourceStates, "osv", "derived://osv/npm", "fresh") {
			t.Fatalf("npm source_states = %#v, want fresh derived://osv/npm", npmSnap.SourceStates)
		}

		// 3. Static NVD CVE target surfaces AND static NVD window anchor is
		// suppressed because derive_nvd_rolling_windows.enabled = true inside
		// component_config.
		cveSnap, err := store.ReadSupplyChainImpactReadiness(ctx, ReadinessQuery{CVEID: nvdCVE})
		if err != nil {
			t.Fatalf("ReadSupplyChainImpactReadiness(CVE): %v", err)
		}
		if !hasSourceState(cveSnap.SourceStates, "nvd", "vuln-intel://nvd/cve/13144", "fresh") {
			t.Fatalf("CVE source_states = %#v, want fresh vuln-intel://nvd/cve/13144", cveSnap.SourceStates)
		}
		for _, state := range cveSnap.SourceStates {
			if state.ScopeID == "vuln-intel://nvd/static-window-anchor" {
				t.Fatalf("static NVD window anchor was NOT suppressed under v1 component_config: %#v", cveSnap.SourceStates)
			}
		}
	})

	t.Run("v1_component_id_agnostic", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			instID string
			extra  string
		}{
			{"dotted_underscore", "v1-cfg-cid-a", `"component_id": "dev.eshu.collector.vulnerability_intelligence",`},
			{"plural_hyphen", "v1-cfg-cid-b", `"component_id": "dev.eshu.collectors.vulnerability-intelligence",`},
			{"absent_component_id", "v1-cfg-cid-c", ``},
		} {
			t.Run(tc.name, func(t *testing.T) {
				seedComponentConfigSourceStates(t, ctx, db, tc.instID, now)
				withInstance(t, tc.instID, `{
					"schema_version": "eshu.component.instance.v1",
					`+tc.extra+`
					"component_config": {
						"derive_from_installed_evidence": {"enabled": true, "sources": ["osv"], "ecosystems": ["alpine"]}
					}
				}`)
				snap, err := store.ReadSupplyChainImpactReadiness(ctx, ReadinessQuery{SubjectDigest: alpineDigest})
				if err != nil {
					t.Fatalf("ReadSupplyChainImpactReadiness(%s): %v", tc.name, err)
				}
				if !hasSourceState(snap.SourceStates, "osv", "derived://osv/alpine", "fresh") {
					t.Fatalf("%s source_states = %#v, want fresh derived://osv/alpine", tc.name, snap.SourceStates)
				}
			})
		}
	})

	t.Run("v1_absent_or_null_component_config_replaces_top_level_and_never_falls_back", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			instID string
			cfg    string
		}{
			{
				name:   "absent_component_config",
				instID: "v1-cfg-absent",
				cfg: `{
					"schema_version": "eshu.component.instance.v1",
					"targets": [{"scope_id": "vuln-intel://nvd/cve/13144", "source": "nvd", "cve_ids": ["CVE-2026-13144"]}],
					"derive_from_installed_evidence": {"enabled": true, "sources": ["osv"], "ecosystems": ["alpine"]},
					"derive_from_owned_packages": {"enabled": true, "sources": ["osv"], "ecosystems": ["npm"]}
				}`,
			},
			{
				name:   "null_component_config",
				instID: "v1-cfg-null",
				cfg: `{
					"schema_version": "eshu.component.instance.v1",
					"component_config": null,
					"targets": "malformed-top-level-ignored-under-v1",
					"derive_from_installed_evidence": {"enabled": true, "sources": ["osv"], "ecosystems": ["alpine"]},
					"derive_from_owned_packages": {"enabled": true, "sources": ["osv"], "ecosystems": ["npm"]}
				}`,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				seedComponentConfigSourceStates(t, ctx, db, tc.instID, now)
				withInstance(t, tc.instID, tc.cfg)
				for _, q := range []ReadinessQuery{
					{SubjectDigest: alpineDigest},
					{PackageID: npmPkgID},
					{CVEID: nvdCVE},
				} {
					snap, err := store.ReadSupplyChainImpactReadiness(ctx, q)
					if err != nil {
						t.Fatalf("%s (%+v) returned unexpected error: %v", tc.name, q, err)
					}
					if len(snap.SourceStates) != 0 {
						t.Fatalf("%s (%+v) leaked top-level source_states = %#v, want empty", tc.name, q, snap.SourceStates)
					}
				}
			})
		}
	})

	t.Run("v1_non_object_component_config_fails_closed_malformed", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			val  string
		}{
			{"array", `[1]`},
			{"string", `"bad"`},
			{"number", `42`},
			{"boolean", `true`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				withInstance(t, "v1-cfg-bad-env-"+tc.name, `{
					"schema_version": "eshu.component.instance.v1",
					"component_config": `+tc.val+`
				}`)
				_, err := store.ReadSupplyChainImpactReadiness(ctx, ReadinessQuery{CVEID: nvdCVE})
				if !errors.Is(err, ErrReadinessSourceTargetsMalformed) {
					t.Fatalf("v1 component_config=%s err = %v, want ErrReadinessSourceTargetsMalformed", tc.val, err)
				}
				if got := ReadinessUnavailableCause(err); got != ReadinessUnavailableCauseTargetsMalformed {
					t.Fatalf("ReadinessUnavailableCause = %q, want %q", got, ReadinessUnavailableCauseTargetsMalformed)
				}
			})
		}
	})

	t.Run("v1_malformed_targets_inside_component_config_fails_closed", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			targets string
		}{
			{"non_array_targets", `"not-an-array"`},
			{"duplicate_scope_id", `[
				{"scope_id": "vuln-intel://nvd/dup", "source": "nvd", "cve_ids": ["CVE-2026-13144"]},
				{"scope_id": "vuln-intel://nvd/dup", "source": "nvd", "cve_ids": ["CVE-2026-13145"]}
			]`},
			{"bad_cve_ids_element_type", `[
				{"scope_id": "vuln-intel://nvd/bad-cve", "source": "nvd", "cve_ids": [123]}
			]`},
			{"blank_cve_ids_element", `[
				{"scope_id": "vuln-intel://nvd/blank-cve", "source": "nvd", "cve_ids": ["   "]}
			]`},
			{"bad_fallback_urls_element", `[
				{"scope_id": "vuln-intel://nvd/bad-fallback", "source": "nvd", "cve_ids": ["CVE-2026-13144"], "fallback_urls": [42]}
			]`},
			{"invalid_modified_start", `[
				{"scope_id": "vuln-intel://nvd/bad-start", "source": "nvd", "modified_start": "not-a-timestamp", "modified_end": "2026-05-02T00:00:00Z"}
			]`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				withInstance(t, "v1-cfg-bad-tgt-"+tc.name, `{
					"schema_version": "eshu.component.instance.v1",
					"component_config": {"targets": `+tc.targets+`}
				}`)
				_, err := store.ReadSupplyChainImpactReadiness(ctx, ReadinessQuery{CVEID: nvdCVE})
				if !errors.Is(err, ErrReadinessSourceTargetsMalformed) {
					t.Fatalf("v1 malformed %s err = %v, want ErrReadinessSourceTargetsMalformed", tc.name, err)
				}
			})
		}
	})

	t.Run("legacy_instances_preserve_top_level_configuration", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			instID string
			extra  string
		}{
			{"absent_schema_version_with_non_object_component_config_key", "v1-cfg-legacy-a", `"component_config": [1],`},
			{"non_v1_schema_version_with_object_component_config_key", "v1-cfg-legacy-b", `"schema_version": "legacy.v0", "component_config": {"targets": "ignored"},`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				seedComponentConfigSourceStates(t, ctx, db, tc.instID, now)
				withInstance(t, tc.instID, `{
					`+tc.extra+`
					"targets": [{"scope_id": "vuln-intel://nvd/cve/13144", "source": "nvd", "cve_ids": ["CVE-2026-13144"]}],
					"derive_from_installed_evidence": {"enabled": true, "sources": ["osv"], "ecosystems": ["alpine"]}
				}`)
				alpineSnap, err := store.ReadSupplyChainImpactReadiness(ctx, ReadinessQuery{SubjectDigest: alpineDigest})
				if err != nil {
					t.Fatalf("%s alpine err: %v", tc.name, err)
				}
				if !hasSourceState(alpineSnap.SourceStates, "osv", "derived://osv/alpine", "fresh") {
					t.Fatalf("%s alpine source_states = %#v, want fresh derived://osv/alpine", tc.name, alpineSnap.SourceStates)
				}
				cveSnap, err := store.ReadSupplyChainImpactReadiness(ctx, ReadinessQuery{CVEID: nvdCVE})
				if err != nil {
					t.Fatalf("%s CVE err: %v", tc.name, err)
				}
				if !hasSourceState(cveSnap.SourceStates, "nvd", "vuln-intel://nvd/cve/13144", "fresh") {
					t.Fatalf("%s CVE source_states = %#v, want fresh vuln-intel://nvd/cve/13144", tc.name, cveSnap.SourceStates)
				}
			})
		}
	})
}

func hasSourceState(states []packet.SourceState, source, scopeID, freshness string) bool {
	for _, s := range states {
		if s.Source == source && s.ScopeID == scopeID && s.FreshnessState == freshness {
			return true
		}
	}
	return false
}

func seedComponentConfigFixtureFacts(t *testing.T, ctx context.Context, db *sql.DB, now time.Time) {
	t.Helper()
	const alpineDigest = "sha256:e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1"
	for _, stmt := range []string{
		`INSERT INTO ingestion_scopes
  (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key,
   observed_at, ingested_at, status, active_generation_id)
VALUES
  ('v1cfg-alpine-scope', 'container_image', 'scanner_worker', 'v1cfg-alpine', 'scanner_worker', 'v1cfg-alpine', $1, $1, 'active', 'v1cfg-alpine-gen'),
  ('v1cfg-git-scope', 'repository', 'git', 'repository:v1cfg-repo', 'git', 'repository:v1cfg-repo', $1, $1, 'active', 'v1cfg-git-gen')`,
		`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
VALUES
  ('v1cfg-alpine-gen', 'v1cfg-alpine-scope', 'sync', $1, $1, 'active'),
  ('v1cfg-git-gen', 'v1cfg-git-scope', 'sync', $1, $1, 'active')`,
		`INSERT INTO fact_records
  (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system,
   source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
VALUES
  ('v1cfg-alpine-analysis', 'v1cfg-alpine-scope', 'v1cfg-alpine-gen', 'scanner_worker.analysis', 'v1cfg-alpine-analysis', 'scanner_worker',
   'v1cfg-alpine-analysis', $1, $1, FALSE,
   jsonb_build_object('analyzer', 'image_unpacking', 'target_kind', 'image', 'analysis_status', 'completed',
     'coverage_status', 'supported', 'image_reference', 'registry.example.invalid/team/v1cfg-alpine:3.20',
     'image_digest', '` + alpineDigest + `'),
   fact_domain_family('scanner_worker.analysis')),
  ('v1cfg-alpine-musl', 'v1cfg-alpine-scope', 'v1cfg-alpine-gen', 'vulnerability.os_package', 'v1cfg-alpine-musl', 'scanner_worker',
   'v1cfg-alpine-musl', $1, $1, FALSE,
   jsonb_build_object('distro', 'alpine', 'distro_version', '3.20', 'package_manager', 'apk', 'name', 'musl',
     'arch', 'x86_64', 'installed_version_raw', '1.2.5-r0', 'repository_class', 'vendor',
     'vendor_advisory_source', 'alpine', 'purl', 'pkg:apk/alpine/musl@1.2.5-r0?arch=x86_64'),
   fact_domain_family('vulnerability.os_package')),
  ('v1cfg-npm-dep', 'v1cfg-git-scope', 'v1cfg-git-gen', 'content_entity', 'v1cfg-npm-dep', 'git',
   'v1cfg-npm-dep', $1, $1, FALSE,
   jsonb_build_object('repo_id', 'repository:v1cfg-repo', 'entity_type', 'Variable', 'entity_name', 'v1cfg-lodash',
     'entity_metadata', jsonb_build_object('config_kind', 'dependency', 'package_manager', 'npm')),
   fact_domain_family('content_entity'))`,
	} {
		if _, err := db.ExecContext(ctx, stmt, now); err != nil {
			t.Fatalf("seed component_config fixture facts: %v", err)
		}
	}
	if err := storagepostgres.BackfillPackageManifestConsumptionKeys(ctx, storagepostgres.SQLDB{DB: db}); err != nil {
		t.Fatalf("backfill consumption keys for component_config fixture: %v", err)
	}
}

func seedComponentConfigSourceStates(t *testing.T, ctx context.Context, db *sql.DB, instanceID string, now time.Time) {
	t.Helper()
	for _, entry := range []struct {
		scopeID, source, ecosystem, keyEco, pkgName string
	}{
		{"vuln-intel://osv/alpine/musl?release=3.20", "osv", "alpine", "os", "musl"},
		{"vuln-intel://osv/npm/v1cfg-lodash", "osv", "npm", "npm", "v1cfg-lodash"},
		{"vuln-intel://nvd/cve/13144", "nvd", "", "", ""},
	} {
		if _, err := db.ExecContext(ctx, `
INSERT INTO vulnerability_source_states
  (collector_instance_id, scope_id, source, ecosystem, freshness_state, terminal_status,
   last_attempt_at, last_success_at, updated_at)
VALUES ($1, $2, $3, $4, 'fresh', 'succeeded', $5, $5, $5)
ON CONFLICT (collector_instance_id, scope_id) DO NOTHING`,
			instanceID, entry.scopeID, entry.source, entry.ecosystem, now); err != nil {
			t.Fatalf("seed source state %s/%s: %v", instanceID, entry.scopeID, err)
		}
		if strings.TrimSpace(entry.pkgName) != "" {
			if _, err := db.ExecContext(ctx, `
INSERT INTO vulnerability_source_state_packages
  (collector_instance_id, scope_id, ecosystem, package_name)
VALUES ($1, $2, $3, $4)
ON CONFLICT DO NOTHING`,
				instanceID, entry.scopeID, entry.keyEco, entry.pkgName); err != nil {
				t.Fatalf("seed source state package %s/%s: %v", instanceID, entry.pkgName, err)
			}
		}
	}
}
