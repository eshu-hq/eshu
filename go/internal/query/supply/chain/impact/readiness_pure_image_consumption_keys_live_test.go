// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #13145 disposable PostgreSQL 18 proof that pure image readiness bypasses consumption-key readiness and ownership fences while all six Q3 shapes still fail closed
//eshu:readiness:env ESHU_PACKAGE_CONSUMPTION_SCOPE_PROOF_DISPOSABLE ESHU_PACKAGE_CONSUMPTION_SCOPE_PROOF_DSN

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract/packet"
	storagepostgres "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

const (
	pureImage13145Digest    = "sha256:1314500000000000000000000000000000000000000000000000000000000001"
	pureImage13145Ref       = "registry.example.invalid/team/app:v1"
	pureImage13145RepoID    = "repository:pure-image-13145"
	pureImage13145CVE       = "CVE-2026-13145"
	pureImage13145PackageID = "npm://registry.npmjs.org/ws"
)

// TestSupplyChainImpactReadinessPureImageConsumptionKeyFenceLive proves that
// pure image readiness queries (subject_digest or image_ref without cve_id,
// package_id, or repository_id) succeed even when consumption-key readiness is
// unready/dirty or private-registry owners conflict on (npm, ws), while all
// six Q3 shapes continue to fail closed.
func TestSupplyChainImpactReadinessPureImageConsumptionKeyFenceLive(t *testing.T) {
	dsn := os.Getenv("ESHU_PACKAGE_CONSUMPTION_SCOPE_PROOF_DSN")
	optIn := os.Getenv("ESHU_PACKAGE_CONSUMPTION_SCOPE_PROOF_DISPOSABLE")
	ctx, db := postgresproof.OpenDisposableDatabase(t, dsn, optIn, 2*time.Minute)
	if err := storagepostgres.ApplyBootstrap(ctx, storagepostgres.SQLDB{DB: db}); err != nil {
		t.Fatalf("ApplyBootstrap(): %v", err)
	}
	seedPureImage13145Fixture(t, ctx, db)
	store := NewPostgresReadinessStore(db)

	assertPureImageSuccess := func(t *testing.T, label string) {
		t.Helper()
		for _, tc := range []struct {
			name  string
			query ReadinessQuery
		}{
			{name: "pure subject_digest", query: ReadinessQuery{SubjectDigest: pureImage13145Digest}},
			{name: "pure image_ref", query: ReadinessQuery{ImageRef: pureImage13145Ref}},
		} {
			t.Run(label+"/"+tc.name, func(t *testing.T) {
				snapshot, err := store.ReadSupplyChainImpactReadiness(ctx, tc.query)
				if err != nil {
					t.Fatalf("ReadSupplyChainImpactReadiness(%+v) error = %v, want nil", tc.query, err)
				}
				if got := readinessFamilyFactCount(snapshot, packet.EvidenceFamilySBOMComponent); got != 1 {
					t.Errorf("sbom.component count = %d, want 1", got)
				}
				if got := readinessFamilyFactCount(snapshot, packet.EvidenceFamilyVulnerabilityAdvisory); got != 1 {
					t.Errorf("vulnerability.advisory count = %d, want 1", got)
				}
				if got := readinessFamilyFactCount(snapshot, packet.EvidenceFamilyPackageConsumption); got != 0 {
					t.Errorf("package.consumption count = %d, want 0", got)
				}
				if got := readinessFamilyFactCount(snapshot, packet.EvidenceFamilyPackageRegistry); got != 0 {
					t.Errorf("package.registry count = %d, want 0", got)
				}
			})
		}
	}

	assertUnreadyGate := func(t *testing.T, label string) {
		t.Helper()
		assertPureImageSuccess(t, label)
		t.Run(label+"/repository-only", func(t *testing.T) {
			snapshot, err := store.ReadSupplyChainImpactReadiness(ctx, ReadinessQuery{RepositoryID: pureImage13145RepoID})
			if err != nil {
				t.Fatalf("repository-only readiness error = %v, want nil", err)
			}
			if got := readinessFamilyFactCount(snapshot, packet.EvidenceFamilyPackageConsumption); got != 1 {
				t.Errorf("repository package.consumption count = %d, want 1", got)
			}
		})
		for _, tc := range []struct {
			name  string
			query ReadinessQuery
		}{
			{name: "package_id", query: ReadinessQuery{PackageID: pureImage13145PackageID}},
			{name: "cve_id", query: ReadinessQuery{CVEID: pureImage13145CVE}},
		} {
			t.Run(label+"/"+tc.name, func(t *testing.T) {
				_, err := store.ReadSupplyChainImpactReadiness(ctx, tc.query)
				if !errors.Is(err, ErrReadinessConsumptionKeysNotReady) {
					t.Fatalf("error = %v, want %v", err, ErrReadinessConsumptionKeysNotReady)
				}
				if got := ReadinessUnavailableCause(err); got != ReadinessUnavailableCauseConsumptionKeys {
					t.Errorf("cause = %q, want %q", got, ReadinessUnavailableCauseConsumptionKeys)
				}
			})
		}
	}

	assertQ3OwnershipFailClosed := func(t *testing.T, label string) {
		t.Helper()
		for _, tc := range []struct {
			name  string
			query ReadinessQuery
		}{
			{name: "PackageID", query: ReadinessQuery{PackageID: pureImage13145PackageID}},
			{name: "CVEID", query: ReadinessQuery{CVEID: pureImage13145CVE}},
			{name: "SubjectDigest+RepositoryID", query: ReadinessQuery{SubjectDigest: pureImage13145Digest, RepositoryID: pureImage13145RepoID}},
			{name: "ImageRef+RepositoryID", query: ReadinessQuery{ImageRef: pureImage13145Ref, RepositoryID: pureImage13145RepoID}},
			{name: "SubjectDigest+CVEID", query: ReadinessQuery{SubjectDigest: pureImage13145Digest, CVEID: pureImage13145CVE}},
			{name: "SubjectDigest+PackageID", query: ReadinessQuery{SubjectDigest: pureImage13145Digest, PackageID: pureImage13145PackageID}},
		} {
			t.Run(label+"/"+tc.name, func(t *testing.T) {
				_, err := store.ReadSupplyChainImpactReadiness(ctx, tc.query)
				if err == nil {
					t.Fatalf("ReadSupplyChainImpactReadiness(%+v) error = nil, want ambiguous ownership error", tc.query)
				}
				if !strings.Contains(err.Error(), "package manifest consumption key ownership is ambiguous or incomplete") {
					t.Fatalf("error = %v, want ambiguous ownership error", err)
				}
			})
		}
	}

	// 1. Backfill marker absent: pure image and repository-only succeed;
	// PackageID and CVEID return consumption_keys_not_ready.
	assertUnreadyGate(t, "marker-absent")

	// 2. Backfill with 1 conflicting private-registry owner for (npm, ws).
	if err := storagepostgres.BackfillPackageManifestConsumptionKeys(ctx, storagepostgres.SQLDB{DB: db}); err != nil {
		t.Fatalf("BackfillPackageManifestConsumptionKeys(1 owner): %v", err)
	}
	assertPureImageSuccess(t, "one-conflicting-owner")
	assertQ3OwnershipFailClosed(t, "one-conflicting-owner")

	// 3. Add a second conflicting private-registry owner for (npm, ws).
	seedPureImage13145RegistryOwner(t, ctx, db, "pure13145-private-owner-2", "npm://registry.private.invalid/other/ws")
	if err := storagepostgres.BackfillPackageManifestConsumptionKeys(ctx, storagepostgres.SQLDB{DB: db}); err != nil {
		t.Fatalf("BackfillPackageManifestConsumptionKeys(2 owners): %v", err)
	}
	assertPureImageSuccess(t, "two-conflicting-owners")
	assertQ3OwnershipFailClosed(t, "two-conflicting-owners")

	// 4. Dirty scope present in package_manifest_consumption_key_dirty_scopes:
	// pure image and repository-only succeed; PackageID and CVEID fail closed.
	if _, err := db.ExecContext(ctx, `
INSERT INTO package_manifest_consumption_key_dirty_scopes (scope_id)
VALUES ('pure13145-dirty-scope')
ON CONFLICT (scope_id) DO NOTHING`); err != nil {
		t.Fatalf("insert dirty scope: %v", err)
	}
	assertUnreadyGate(t, "dirty-scope-present")
}

func seedPureImage13145Fixture(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	seedReadinessManifestScope(t, ctx, db, "pure13145-repo", pureImage13145RepoID, "ws")
	seedPureImage13145ImageIdentity(t, ctx, db)
	seedPureImage13145SBOM(t, ctx, db)
	seedPureImage13145Advisory(t, ctx, db)
	seedPureImage13145RegistryOwner(t, ctx, db, "pure13145-private-owner-1", "npm://registry.private.invalid/team/ws")
}

func seedPureImage13145ImageIdentity(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	seedReadinessCollectorScope(t, ctx, db, "pure13145-img", "git")
	if _, err := db.ExecContext(ctx, `
INSERT INTO container_image_identity_support_sets (set_id, scope_id, content_hash, support_count)
VALUES (sha256('pure13145-img-set'::bytea), 'readiness-pure13145-img', sha256('pure13145-img-content'::bytea), 1)`); err != nil {
		t.Fatalf("seed pure13145 image identity support set: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO container_image_identity_supports (
    set_id, digest, support_id, image_ref, repository_id, outcome,
    identity_strength, canonical_writes, source_repository_ids, source_layers
) VALUES (
    sha256('pure13145-img-set'::bytea), $1, sha256('pure13145-img-support'::bytea), $2,
    'registry.example.invalid/team/app', 'exact_digest', 'digest', 1,
    ARRAY[$3::text], ARRAY['observed_resource']
)`, pureImage13145Digest, pureImage13145Ref, pureImage13145RepoID); err != nil {
		t.Fatalf("seed pure13145 image identity support: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
UPDATE container_image_identity_scope_state
SET active_set_id = sha256('pure13145-img-set'::bytea),
    last_set_id = sha256('pure13145-img-set'::bytea),
    last_set_hash = sha256('pure13145-img-content'::bytea),
    source_system = 'git',
    collector_kind = 'git',
    source_confidence = 'inferred',
    source_fact_key = 'pure13145-img-1',
    observed_at = clock_timestamp(),
    ingested_at = clock_timestamp()
WHERE scope_id = 'readiness-pure13145-img'`); err != nil {
		t.Fatalf("seed pure13145 image identity scope state: %v", err)
	}
}

func seedPureImage13145SBOM(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	seedReadinessSourceScope(t, ctx, db, "pure13145-sbom")
	for _, row := range []struct {
		factID string
		kind   string
		body   string
	}{
		{
			factID: "pure13145-sbom-document",
			kind:   "sbom.document",
			body:   `{"document_id":"pure13145-doc","subject_digest":"` + pureImage13145Digest + `"}`,
		},
		{
			factID: "pure13145-sbom-component",
			kind:   "sbom.component",
			body:   `{"document_id":"pure13145-doc","package_id":"","purl":"pkg:npm/ws@8.18.0","name":"ws"}`,
		},
	} {
		if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
     source_system, source_fact_key, observed_at, ingested_at,
     is_tombstone, payload, domain_family)
VALUES ($1, 'readiness-pure13145-sbom', 'readiness-pure13145-sbom-gen', $2, $1,
        'sbom', $1, clock_timestamp(), clock_timestamp(), FALSE, $3::jsonb, fact_domain_family($2))`,
			row.factID, row.kind, row.body); err != nil {
			t.Fatalf("seed %s: %v", row.kind, err)
		}
	}
}

func seedPureImage13145Advisory(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	seedReadinessSourceScope(t, ctx, db, "pure13145-advisory")
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
     source_system, source_fact_key, observed_at, ingested_at,
     is_tombstone, payload, domain_family)
VALUES ('pure13145-affected-ws', 'readiness-pure13145-advisory',
        'readiness-pure13145-advisory-gen', 'vulnerability.affected_package',
        'pure13145-affected-ws', 'vulnerability_intelligence',
        'pure13145-affected-ws', clock_timestamp(), clock_timestamp(),
        FALSE, jsonb_build_object(
            'advisory_id', 'GHSA-13145-ws',
            'cve_id', $1::text,
            'package_id', $2::text,
            'purl', 'pkg:npm/ws@8.18.0',
            'ecosystem', 'npm',
            'package_name', 'ws'
        ), fact_domain_family('vulnerability.affected_package'))`,
		pureImage13145CVE, pureImage13145PackageID); err != nil {
		t.Fatalf("seed pure13145 advisory: %v", err)
	}
}

func seedPureImage13145RegistryOwner(t *testing.T, ctx context.Context, db *sql.DB, suffix, packageID string) {
	t.Helper()
	seedReadinessCollectorScope(t, ctx, db, suffix, "package_registry")
	scopeID := "readiness-" + suffix
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
     source_system, source_fact_key, observed_at, ingested_at,
     is_tombstone, payload, domain_family)
VALUES ($1, $2, $3, 'package_registry.package', $1, 'registry', $1,
        clock_timestamp(), clock_timestamp(), FALSE,
        jsonb_build_object(
            'package_id', $4::text,
            'ecosystem', 'npm',
            'raw_name', 'ws',
            'normalized_name', 'ws'
        ), fact_domain_family('package_registry.package'))`,
		scopeID+"-package", scopeID, scopeID+"-gen", packageID); err != nil {
		t.Fatalf("seed pure13145 registry owner %s: %v", packageID, err)
	}
}
