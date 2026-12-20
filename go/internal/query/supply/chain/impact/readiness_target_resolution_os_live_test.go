// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #13075 disposable PostgreSQL 18 proof that image-anchored readiness resolves vulnerability.os_package binary and source targets with scan-tier authorization, multi-digest rescan isolation, and derived OSV coverage; reads ESHU_POSTGRES_DSN and ESHU_POSTGRES_DISPOSABLE
//eshu:readiness:env ESHU_POSTGRES_DISPOSABLE ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract/packet"
	storagepostgres "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

func TestSupplyChainImpactReadinessImageOSPackageTargetResolutionLive(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("ESHU_POSTGRES_DSN is not set; skipping #13075 OS-package readiness target resolution live proof")
	}
	admin, err := postgresproof.WithDatabase(dsn, "postgres")
	if err != nil {
		t.Fatalf("derive administrative DSN: %v", err)
	}
	ctx, db := postgresproof.OpenDisposableBootstrapDatabase(
		t, admin, os.Getenv("ESHU_POSTGRES_DISPOSABLE"), 3*time.Minute,
		func(ctx context.Context, database *sql.DB) error {
			return storagepostgres.ApplyBootstrap(ctx, storagepostgres.SQLDB{DB: database})
		},
	)

	now := time.Now().UTC().Truncate(time.Second)
	if _, err := db.ExecContext(ctx, `
INSERT INTO package_manifest_consumption_key_backfill_markers (marker_name, completed_at)
VALUES ($1, $2)`, storagepostgres.PackageManifestConsumptionKeyBackfillMarker, now); err != nil {
		t.Fatalf("seed consumption key backfill marker: %v", err)
	}

	seedOSReadinessSourceAndAdvisories(t, ctx, db, now)
	store := NewPostgresReadinessStore(db)

	t.Run("scan_only_image_resolves_binary_and_source_package_advisories_and_derived_osv", func(t *testing.T) {
		digest := "sha256:" + strings.Repeat("a1", 32)
		seedScanOnlyImageFixture(t, ctx, db, now, digest)

		snapshot, err := store.ReadSupplyChainImpactReadiness(ctx, ReadinessQuery{SubjectDigest: digest})
		if err != nil {
			t.Fatalf("ReadSupplyChainImpactReadiness(scan-only digest): %v", err)
		}
		counts := evidenceFamilyCounts(snapshot)
		if counts[packet.EvidenceFamilyScannerWorkerAnalysis] != 1 {
			t.Fatalf("scanner_worker.analysis = %d, want 1", counts[packet.EvidenceFamilyScannerWorkerAnalysis])
		}
		if counts[packet.EvidenceFamilyVulnerabilityOSPackage] != 2 {
			t.Fatalf("vulnerability.os_package = %d, want 2", counts[packet.EvidenceFamilyVulnerabilityOSPackage])
		}
		// 1 advisory on os://debian/curl (binary match) + 1 advisory on os://debian/openssl (source_package of libssl3).
		if counts[packet.EvidenceFamilyVulnerabilityAdvisory] != 2 {
			t.Fatalf("vulnerability.advisory = %d, want 2 (binary curl + source_package openssl)", counts[packet.EvidenceFamilyVulnerabilityAdvisory])
		}
		if len(snapshot.SourceStates) == 0 {
			t.Fatalf("source_states empty, want derived OSV state for Debian OS packages")
		}
		var sawDerivedFresh bool
		for _, state := range snapshot.SourceStates {
			if state.Source == "osv" && state.ScopeID == "derived://osv/debian" && state.FreshnessState == "fresh" {
				sawDerivedFresh = true
			}
		}
		if !sawDerivedFresh {
			t.Fatalf("source_states = %#v, want fresh derived://osv/debian state", snapshot.SourceStates)
		}
		envelope := packet.BuildReadiness(packet.TargetScope{SubjectDigest: digest}, nil, false, snapshot)
		if envelope.State != packet.ReadinessStateReadyZeroFindings {
			t.Fatalf("readiness state = %q, want %q (missing=%v reasons=%v)", envelope.State, packet.ReadinessStateReadyZeroFindings, envelope.MissingEvidence, envelope.IncompleteReasons)
		}
		if packet.ReadinessMissingContains(envelope.MissingEvidence, packet.MissingEvidenceAdvisorySources) {
			t.Fatalf("missing_evidence = %#v, must not contain advisory_sources", envelope.MissingEvidence)
		}
		if len(envelope.MissingEvidence) != 0 {
			t.Fatalf("missing_evidence = %#v, want empty", envelope.MissingEvidence)
		}

		// Image-ref-only scan-only read also resolves OS targets through the
		// single-digest image_reference arm and surfaces fresh derived OSV state.
		refSnap, err := store.ReadSupplyChainImpactReadiness(ctx, ReadinessQuery{ImageRef: "registry.example.invalid/team/scan-only:12"})
		if err != nil {
			t.Fatalf("ReadSupplyChainImpactReadiness(scan-only image_ref): %v", err)
		}
		var sawRefDerivedFresh bool
		for _, state := range refSnap.SourceStates {
			if state.Source == "osv" && state.ScopeID == "derived://osv/debian" && state.FreshnessState == "fresh" {
				sawRefDerivedFresh = true
			}
		}
		if !sawRefDerivedFresh {
			t.Fatalf("image_ref-only source_states = %#v, want fresh derived://osv/debian state", refSnap.SourceStates)
		}
	})

	t.Run("single_digest_superseded_analysis_and_superseded_only_os_rows", func(t *testing.T) {
		splitDigest := "sha256:" + strings.Repeat("b1", 32)
		supOnlyDigest := "sha256:" + strings.Repeat("b2", 32)
		seedSupersededSplitFixtures(t, ctx, db, now, splitDigest, supOnlyDigest)

		// Single-digest scope with superseded analysis and active os_package resolves active OS target.
		splitSnap, err := store.ReadSupplyChainImpactReadiness(ctx, ReadinessQuery{SubjectDigest: splitDigest})
		if err != nil {
			t.Fatalf("ReadSupplyChainImpactReadiness(splitDigest): %v", err)
		}
		if got := evidenceFamilyCounts(splitSnap)[packet.EvidenceFamilyVulnerabilityAdvisory]; got != 1 {
			t.Fatalf("split-generation single-digest vulnerability.advisory = %d, want 1", got)
		}

		// Superseded-only os_package rows must never resolve as advisory targets.
		supSnap, err := store.ReadSupplyChainImpactReadiness(ctx, ReadinessQuery{SubjectDigest: supOnlyDigest})
		if err != nil {
			t.Fatalf("ReadSupplyChainImpactReadiness(supOnlyDigest): %v", err)
		}
		if got := evidenceFamilyCounts(supSnap)[packet.EvidenceFamilyVulnerabilityAdvisory]; got != 0 {
			t.Fatalf("superseded-only vulnerability.advisory = %d, want 0", got)
		}
	})

	t.Run("rescanned_multi_digest_scope_isolates_old_digest_and_digest_plus_ref", func(t *testing.T) {
		oldDigest := "sha256:" + strings.Repeat("c1", 32)
		newDigest := "sha256:" + strings.Repeat("c2", 32)
		const sharedRef = "registry.example.invalid/team/os-rescan:prod"
		seedRescannedOSPackageFixture(t, ctx, db, now, oldDigest, newDigest, sharedRef)

		// #9685: old digest on multi-digest scope resolves 0 OS targets.
		oldSnap, err := store.ReadSupplyChainImpactReadiness(ctx, ReadinessQuery{SubjectDigest: oldDigest})
		if err != nil {
			t.Fatalf("ReadSupplyChainImpactReadiness(oldDigest): %v", err)
		}
		if got := evidenceFamilyCounts(oldSnap)[packet.EvidenceFamilyVulnerabilityAdvisory]; got != 0 {
			t.Fatalf("old digest vulnerability.advisory = %d, want 0", got)
		}

		// #9691: old digest + shared image_ref resolves 0 OS targets.
		oldRefSnap, err := store.ReadSupplyChainImpactReadiness(ctx, ReadinessQuery{SubjectDigest: oldDigest, ImageRef: sharedRef})
		if err != nil {
			t.Fatalf("ReadSupplyChainImpactReadiness(oldDigest+ref): %v", err)
		}
		if got := evidenceFamilyCounts(oldRefSnap)[packet.EvidenceFamilyVulnerabilityAdvisory]; got != 0 {
			t.Fatalf("old digest+ref vulnerability.advisory = %d, want 0", got)
		}

		// #9691: new digest + shared image_ref resolves only the matching active generation.
		newRefSnap, err := store.ReadSupplyChainImpactReadiness(ctx, ReadinessQuery{SubjectDigest: newDigest, ImageRef: sharedRef})
		if err != nil {
			t.Fatalf("ReadSupplyChainImpactReadiness(newDigest+ref): %v", err)
		}
		if got := evidenceFamilyCounts(newRefSnap)[packet.EvidenceFamilyVulnerabilityAdvisory]; got != 1 {
			t.Fatalf("new digest+ref vulnerability.advisory = %d, want 1", got)
		}
	})

	t.Run("cross_tenant_hosted_scan_blocked_and_legacy_layout_fallback", func(t *testing.T) {
		tenantBDigest := "sha256:" + strings.Repeat("d1", 32)
		seedHostedTenantBScanFixture(t, ctx, db, now, tenantBDigest)

		tenantACtx := auth.ContextWithAuthContext(ctx, auth.AuthContext{
			Mode:               auth.AuthModeScoped,
			TenantID:           "os-tenant-a",
			WorkspaceID:        "os-workspace",
			SubjectClass:       "collector",
			PolicyRevisionHash: "os-policy",
			AllowedScopeIDs:    []string{"os-source-a"},
		})
		blockedSnap, err := store.ReadSupplyChainImpactReadiness(tenantACtx, ReadinessQuery{SubjectDigest: tenantBDigest})
		if err != nil {
			t.Fatalf("ReadSupplyChainImpactReadiness(tenantA -> tenantB digest): %v", err)
		}
		blockedCounts := evidenceFamilyCounts(blockedSnap)
		if blockedCounts[packet.EvidenceFamilyVulnerabilityAdvisory] != 0 ||
			blockedCounts[packet.EvidenceFamilyVulnerabilityOSPackage] != 0 ||
			blockedCounts[packet.EvidenceFamilyScannerWorkerAnalysis] != 0 {
			t.Fatalf("cross-tenant counts leaked: %#v, want 0 across advisory/os_package/analysis", blockedCounts)
		}

		// Legacy-layout fallback: without eshu_security.role_policy_state,
		// readinessAuthorityLayoutPresent returns false and OS target resolution
		// falls back to the legacy statement.
		if _, err := db.ExecContext(ctx, `DROP TABLE eshu_security.role_policy_state`); err != nil {
			t.Fatalf("drop role_policy_state for legacy fallback check: %v", err)
		}
		present, err := readinessAuthorityLayoutPresent(ctx, readinessSQLQueryer{database: db})
		if err != nil || present {
			t.Fatalf("readinessAuthorityLayoutPresent() = (%v, %v), want (false, nil)", present, err)
		}
		legacySnap, err := store.ReadSupplyChainImpactReadiness(ctx, ReadinessQuery{SubjectDigest: tenantBDigest})
		if err != nil {
			t.Fatalf("ReadSupplyChainImpactReadiness(legacy layout): %v", err)
		}
		if got := evidenceFamilyCounts(legacySnap)[packet.EvidenceFamilyVulnerabilityAdvisory]; got != 1 {
			t.Fatalf("legacy-layout vulnerability.advisory = %d, want 1", got)
		}
	})
}

func evidenceFamilyCounts(snapshot packet.ReadinessSnapshot) map[string]int {
	counts := make(map[string]int, len(snapshot.EvidenceSources))
	for _, source := range snapshot.EvidenceSources {
		counts[source.Family] = source.FactCount
	}
	return counts
}

func seedOSReadinessSourceAndAdvisories(t *testing.T, ctx context.Context, db *sql.DB, now time.Time) {
	t.Helper()
	for _, stmt := range []string{
		`INSERT INTO collector_instances
  (instance_id, collector_kind, mode, enabled, claims_enabled, configuration,
   last_observed_at, created_at, updated_at)
VALUES (
  'os-vuln-intel', 'vulnerability_intelligence', 'continuous', TRUE, TRUE,
  '{"targets":[],"derive_from_installed_evidence":{"enabled":true,"sources":["osv"],"ecosystems":["debian"]}}'::jsonb,
  $1, $1, $1
)`,
		`INSERT INTO ingestion_scopes
  (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key,
   observed_at, ingested_at, status, active_generation_id)
VALUES
  ('os-adv-scope', 'vulnerability_source', 'osv', 'os-adv', 'vulnerability_intelligence', 'os-adv', $1, $1, 'active', 'os-adv-gen')`,
		`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
VALUES ('os-adv-gen', 'os-adv-scope', 'sync', $1, $1, 'active')`,
	} {
		if _, err := db.ExecContext(ctx, stmt, now); err != nil {
			t.Fatalf("seed advisory collector and scope: %v", err)
		}
	}
	advisories := []struct {
		id, cve, pkgID, pkgName, purl string
	}{
		{"adv-openssl", "CVE-2026-13075", "os://debian/openssl", "openssl", "pkg:deb/debian/openssl?arch=source"},
		{"adv-curl", "CVE-2026-13076", "os://debian/curl", "curl", "pkg:deb/debian/curl?arch=source"},
		{"adv-sup-only", "CVE-2026-13077", "os://debian/sup-only-pkg", "sup-only-pkg", "pkg:deb/debian/sup-only-pkg"},
		{"adv-rescan-old", "CVE-2026-13078", "os://debian/rescan-old-pkg", "rescan-old-pkg", "pkg:deb/debian/rescan-old-pkg"},
		{"adv-rescan-new", "CVE-2026-13079", "os://debian/rescan-new-pkg", "rescan-new-pkg", "pkg:deb/debian/rescan-new-pkg"},
		{"adv-tenant-b", "CVE-2026-13080", "os://debian/tenant-b-pkg", "tenant-b-pkg", "pkg:deb/debian/tenant-b-pkg"},
	}
	for _, adv := range advisories {
		if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records
  (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system,
   source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
VALUES
  ($1, 'os-adv-scope', 'os-adv-gen', 'vulnerability.affected_package', $1, 'osv', $1, $2, $2, FALSE,
   jsonb_build_object('cve_id', $3::text, 'advisory_id', 'DSA-' || $1::text, 'osv_id', 'DSA-' || $1::text,
     'source', 'osv', 'ecosystem', 'os', 'package_id', $4::text, 'package_name', $5::text, 'purl', $6::text),
   fact_domain_family('vulnerability.affected_package'))
`, adv.id, now, adv.cve, adv.pkgID, adv.pkgName, adv.purl); err != nil {
			t.Fatalf("seed advisory %s: %v", adv.id, err)
		}
	}
	for _, pkgName := range []string{"libssl3", "openssl", "curl"} {
		scopeID := "vuln-intel://osv/debian/" + pkgName + "?version=1.0"
		if _, err := db.ExecContext(ctx, `
INSERT INTO vulnerability_source_states
  (collector_instance_id, scope_id, source, ecosystem, freshness_state, terminal_status,
   last_attempt_at, last_success_at, updated_at)
VALUES ('os-vuln-intel', $1, 'osv', 'debian', 'fresh', 'succeeded', $2, $2, $2)`, scopeID, now); err != nil {
			t.Fatalf("seed OSV source state for %s: %v", pkgName, err)
		}
		if _, err := db.ExecContext(ctx, `
INSERT INTO vulnerability_source_state_packages
  (collector_instance_id, scope_id, ecosystem, package_name)
VALUES ('os-vuln-intel', $1, 'os', $2)`, scopeID, pkgName); err != nil {
			t.Fatalf("seed OSV source state package for %s: %v", pkgName, err)
		}
	}
}

func seedScanOnlyImageFixture(t *testing.T, ctx context.Context, db *sql.DB, now time.Time, digest string) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes
  (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key,
   observed_at, ingested_at, status, active_generation_id)
VALUES ('scan-only-scope', 'container_image', 'scanner_worker', 'scan-only', 'scanner_worker', 'scan-only', $1, $1, 'active', 'scan-only-gen')`, now); err != nil {
		t.Fatalf("seed scan-only scope: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
VALUES ('scan-only-gen', 'scan-only-scope', 'sync', $1, $1, 'active')`, now); err != nil {
		t.Fatalf("seed scan-only generation: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records
  (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system,
   source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
VALUES
  ('scan-only-analysis', 'scan-only-scope', 'scan-only-gen', 'scanner_worker.analysis', 'scan-only-analysis', 'scanner_worker',
   'scan-only-analysis', $1, $1, FALSE,
   jsonb_build_object('analyzer', 'image_unpacking', 'target_kind', 'image', 'analysis_status', 'completed',
     'coverage_status', 'supported', 'image_reference', 'registry.example.invalid/team/scan-only:12', 'image_digest', $2::text),
   fact_domain_family('scanner_worker.analysis')),
  ('scan-only-libssl3', 'scan-only-scope', 'scan-only-gen', 'vulnerability.os_package', 'scan-only-libssl3', 'scanner_worker',
   'scan-only-libssl3', $1, $1, FALSE,
   jsonb_build_object('distro', 'debian', 'distro_version', '12', 'package_manager', 'dpkg', 'name', 'libssl3',
     'source_package', 'openssl', 'arch', 'amd64', 'installed_version_raw', '3.0.11-1~deb12u2',
     'repository_class', 'vendor', 'vendor_advisory_source', 'debian',
     'purl', 'pkg:deb/debian/libssl3@3.0.11-1~deb12u2?arch=amd64'),
   fact_domain_family('vulnerability.os_package')),
  ('scan-only-curl', 'scan-only-scope', 'scan-only-gen', 'vulnerability.os_package', 'scan-only-curl', 'scanner_worker',
   'scan-only-curl', $1, $1, FALSE,
   jsonb_build_object('distro', 'debian', 'distro_version', '12', 'package_manager', 'dpkg', 'name', 'curl',
     'arch', 'amd64', 'installed_version_raw', '7.88.1-10',
     'repository_class', 'vendor', 'vendor_advisory_source', 'debian'),
   fact_domain_family('vulnerability.os_package'))`, now, digest); err != nil {
		t.Fatalf("seed scan-only facts: %v", err)
	}
}

func seedSupersededSplitFixtures(t *testing.T, ctx context.Context, db *sql.DB, now time.Time, splitDigest, supOnlyDigest string) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes
  (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key,
   observed_at, ingested_at, status, active_generation_id)
VALUES
  ('split-scope', 'container_image', 'scanner_worker', 'split', 'scanner_worker', 'split', $1, $1, 'active', 'split-gen-2'),
  ('sup-only-scope', 'container_image', 'scanner_worker', 'sup-only', 'scanner_worker', 'sup-only', $1, $1, 'active', 'sup-only-gen-2')`, now); err != nil {
		t.Fatalf("seed superseded split scopes: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
VALUES
  ('split-gen-1', 'split-scope', 'sync', $1, $1, 'superseded'),
  ('split-gen-2', 'split-scope', 'sync', $1, $1, 'active'),
  ('sup-only-gen-1', 'sup-only-scope', 'sync', $1, $1, 'superseded'),
  ('sup-only-gen-2', 'sup-only-scope', 'sync', $1, $1, 'active')`, now); err != nil {
		t.Fatalf("seed superseded split generations: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records
  (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system,
   source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
VALUES
  ('split-analysis', 'split-scope', 'split-gen-1', 'scanner_worker.analysis', 'split-analysis', 'scanner_worker',
   'split-analysis', $1, $1, FALSE,
   jsonb_build_object('analyzer', 'image_unpacking', 'target_kind', 'image', 'analysis_status', 'completed', 'image_digest', $2::text),
   fact_domain_family('scanner_worker.analysis')),
  ('split-curl', 'split-scope', 'split-gen-2', 'vulnerability.os_package', 'split-curl', 'scanner_worker',
   'split-curl', $1, $1, FALSE,
   jsonb_build_object('distro', 'debian', 'distro_version', '12', 'package_manager', 'dpkg', 'name', 'curl',
     'arch', 'amd64', 'installed_version_raw', '7.88.1-10', 'vendor_advisory_source', 'debian',
     'purl', 'pkg:deb/debian/curl@7.88.1-10?arch=amd64'),
   fact_domain_family('vulnerability.os_package')),
  ('sup-only-analysis', 'sup-only-scope', 'sup-only-gen-1', 'scanner_worker.analysis', 'sup-only-analysis', 'scanner_worker',
   'sup-only-analysis', $1, $1, FALSE,
   jsonb_build_object('analyzer', 'image_unpacking', 'target_kind', 'image', 'analysis_status', 'completed', 'image_digest', $3::text),
   fact_domain_family('scanner_worker.analysis')),
  ('sup-only-pkg', 'sup-only-scope', 'sup-only-gen-1', 'vulnerability.os_package', 'sup-only-pkg', 'scanner_worker',
   'sup-only-pkg', $1, $1, FALSE,
   jsonb_build_object('distro', 'debian', 'distro_version', '12', 'package_manager', 'dpkg', 'name', 'sup-only-pkg',
     'arch', 'amd64', 'installed_version_raw', '1.0', 'vendor_advisory_source', 'debian',
     'purl', 'pkg:deb/debian/sup-only-pkg@1.0'),
   fact_domain_family('vulnerability.os_package'))`, now, splitDigest, supOnlyDigest); err != nil {
		t.Fatalf("seed superseded split facts: %v", err)
	}
}

func seedRescannedOSPackageFixture(t *testing.T, ctx context.Context, db *sql.DB, now time.Time, oldDigest, newDigest, sharedRef string) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes
  (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key,
   observed_at, ingested_at, status, active_generation_id)
VALUES ('os-rescan-scope', 'container_image', 'scanner_worker', 'os-rescan', 'scanner_worker', 'os-rescan', $1, $1, 'active', 'os-rescan-gen-new')`, now); err != nil {
		t.Fatalf("seed rescanned scope: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
VALUES
  ('os-rescan-gen-old', 'os-rescan-scope', 'sync', $1, $1, 'superseded'),
  ('os-rescan-gen-new', 'os-rescan-scope', 'sync', $1, $1, 'active')`, now); err != nil {
		t.Fatalf("seed rescanned generations: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records
  (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system,
   source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
VALUES
  ('os-rescan-analysis-old', 'os-rescan-scope', 'os-rescan-gen-old', 'scanner_worker.analysis', 'os-rescan-analysis-old', 'scanner_worker',
   'os-rescan-analysis-old', $1, $1, FALSE,
   jsonb_build_object('analyzer', 'image_unpacking', 'target_kind', 'image', 'analysis_status', 'completed',
     'image_reference', $4::text, 'image_digest', $2::text),
   fact_domain_family('scanner_worker.analysis')),
  ('os-rescan-analysis-new', 'os-rescan-scope', 'os-rescan-gen-new', 'scanner_worker.analysis', 'os-rescan-analysis-new', 'scanner_worker',
   'os-rescan-analysis-new', $1, $1, FALSE,
   jsonb_build_object('analyzer', 'image_unpacking', 'target_kind', 'image', 'analysis_status', 'completed',
     'image_reference', $4::text, 'image_digest', $3::text),
   fact_domain_family('scanner_worker.analysis')),
  ('os-rescan-pkg-old', 'os-rescan-scope', 'os-rescan-gen-old', 'vulnerability.os_package', 'os-rescan-pkg-old', 'scanner_worker',
   'os-rescan-pkg-old', $1, $1, FALSE,
   jsonb_build_object('distro', 'debian', 'distro_version', '12', 'package_manager', 'dpkg', 'name', 'rescan-old-pkg',
     'arch', 'amd64', 'installed_version_raw', '1.0', 'vendor_advisory_source', 'debian',
     'purl', 'pkg:deb/debian/rescan-old-pkg@1.0'),
   fact_domain_family('vulnerability.os_package')),
  ('os-rescan-pkg-new', 'os-rescan-scope', 'os-rescan-gen-new', 'vulnerability.os_package', 'os-rescan-pkg-new', 'scanner_worker',
   'os-rescan-pkg-new', $1, $1, FALSE,
   jsonb_build_object('distro', 'debian', 'distro_version', '12', 'package_manager', 'dpkg', 'name', 'rescan-new-pkg',
     'arch', 'amd64', 'installed_version_raw', '2.0', 'vendor_advisory_source', 'debian',
     'purl', 'pkg:deb/debian/rescan-new-pkg@2.0'),
   fact_domain_family('vulnerability.os_package')),
  ('os-rescan-id-old', 'os-rescan-scope', 'os-rescan-gen-new', 'reducer_container_image_identity', 'os-rescan-id-old', 'reducer',
   'os-rescan-id-old', $1, $1, FALSE,
   jsonb_build_object('digest', $2::text, 'image_ref', $4::text),
   fact_domain_family('reducer_container_image_identity')),
  ('os-rescan-id-new', 'os-rescan-scope', 'os-rescan-gen-new', 'reducer_container_image_identity', 'os-rescan-id-new', 'reducer',
   'os-rescan-id-new', $1, $1, FALSE,
   jsonb_build_object('digest', $3::text, 'image_ref', $4::text),
   fact_domain_family('reducer_container_image_identity'))`, now, oldDigest, newDigest, sharedRef); err != nil {
		t.Fatalf("seed rescanned facts: %v", err)
	}
}

func seedHostedTenantBScanFixture(t *testing.T, ctx context.Context, db *sql.DB, now time.Time, digest string) {
	t.Helper()
	for _, stmt := range []string{
		`INSERT INTO tenants (tenant_id, status, policy_revision_hash, created_at, updated_at)
VALUES ('os-tenant-a', 'active', 'os-policy', $1, $1),
       ('os-tenant-b', 'active', 'os-policy', $1, $1)`,
		`INSERT INTO workspaces (tenant_id, workspace_id, status, policy_revision_hash, created_at, updated_at)
VALUES ('os-tenant-a', 'os-workspace', 'active', 'os-policy', $1, $1),
       ('os-tenant-b', 'os-workspace', 'active', 'os-policy', $1, $1)`,
		`INSERT INTO ingestion_scopes
  (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key,
   observed_at, ingested_at, status, active_generation_id)
VALUES
  ('os-target-b', 'container_image', 'scanner_worker', 'os-target-b', 'scanner_worker', 'os-target-b', $1, $1, 'active', 'os-scan-b')`,
		`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
VALUES ('os-scan-b', 'os-target-b', 'sync', $1, $1, 'active')`,
	} {
		if _, err := db.ExecContext(ctx, stmt, now); err != nil {
			t.Fatalf("seed hosted tenant B base fixture: %v", err)
		}
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO scanner_image_targets
  (scan_scope_id, authorization_namespace, tenant_id, workspace_id, subject_class, authorization_domain, manifest_digest)
VALUES
  ('os-target-b', 'hosted', 'os-tenant-b', 'os-workspace', 'collector', 'os-domain', $1::text)`, digest); err != nil {
		t.Fatalf("seed hosted tenant B scanner target: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records
  (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system,
   source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
VALUES
  ('os-analysis-b', 'os-target-b', 'os-scan-b', 'scanner_worker.analysis', 'os-analysis-b', 'scanner_worker',
   'os-analysis-b', $1, $1, FALSE,
   jsonb_build_object('analyzer', 'image_unpacking', 'target_kind', 'image', 'analysis_status', 'completed', 'image_digest', $2::text),
   fact_domain_family('scanner_worker.analysis')),
  ('os-pkg-b', 'os-target-b', 'os-scan-b', 'vulnerability.os_package', 'os-pkg-b', 'scanner_worker',
   'os-pkg-b', $1, $1, FALSE,
   jsonb_build_object('distro', 'debian', 'distro_version', '12', 'package_manager', 'dpkg', 'name', 'tenant-b-pkg',
     'arch', 'amd64', 'installed_version_raw', '1.0', 'vendor_advisory_source', 'debian',
     'purl', 'pkg:deb/debian/tenant-b-pkg@1.0'),
   fact_domain_family('vulnerability.os_package'))`, now, digest); err != nil {
		t.Fatalf("seed hosted tenant B facts: %v", err)
	}
}
