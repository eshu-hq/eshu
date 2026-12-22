// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract/packet"
)

func TestReadinessQueryUsesPackageConsumptionKeys(t *testing.T) {
	t.Parallel()

	const (
		digest   = "sha256:pure-image-digest"
		imageRef = "registry.example.invalid/team/app:v1"
		advID    = "GHSA-13145-ws"
		repoID   = "repository:pure-image-13145"
		pkgID    = "npm://registry.npmjs.org/ws"
		cveID    = "CVE-2026-13145"
	)

	for _, tc := range []struct {
		name            string
		query           ReadinessQuery
		wantUsesKeys    bool
		wantNeedsTarget bool
	}{
		{
			name:            "pure subject_digest",
			query:           ReadinessQuery{SubjectDigest: digest},
			wantUsesKeys:    false,
			wantNeedsTarget: true,
		},
		{
			name:            "pure image_ref",
			query:           ReadinessQuery{ImageRef: imageRef},
			wantUsesKeys:    false,
			wantNeedsTarget: true,
		},
		{
			name:            "subject_digest plus image_ref",
			query:           ReadinessQuery{SubjectDigest: digest, ImageRef: imageRef},
			wantUsesKeys:    false,
			wantNeedsTarget: true,
		},
		{
			name:            "advisory_id alongside subject_digest",
			query:           ReadinessQuery{SubjectDigest: digest, AdvisoryID: advID},
			wantUsesKeys:    false,
			wantNeedsTarget: true,
		},
		{
			name:            "empty query",
			query:           ReadinessQuery{},
			wantUsesKeys:    false,
			wantNeedsTarget: false,
		},
		{
			name:            "repository_id only",
			query:           ReadinessQuery{RepositoryID: repoID},
			wantUsesKeys:    true,
			wantNeedsTarget: false,
		},
		{
			name:            "package_id only",
			query:           ReadinessQuery{PackageID: pkgID},
			wantUsesKeys:    true,
			wantNeedsTarget: true,
		},
		{
			name:            "cve_id only",
			query:           ReadinessQuery{CVEID: cveID},
			wantUsesKeys:    true,
			wantNeedsTarget: true,
		},
		{
			name:            "subject_digest plus repository_id",
			query:           ReadinessQuery{SubjectDigest: digest, RepositoryID: repoID},
			wantUsesKeys:    true,
			wantNeedsTarget: true,
		},
		{
			name:            "image_ref plus repository_id",
			query:           ReadinessQuery{ImageRef: imageRef, RepositoryID: repoID},
			wantUsesKeys:    true,
			wantNeedsTarget: true,
		},
		{
			name:            "subject_digest plus cve_id",
			query:           ReadinessQuery{SubjectDigest: digest, CVEID: cveID},
			wantUsesKeys:    true,
			wantNeedsTarget: true,
		},
		{
			name:            "subject_digest plus package_id",
			query:           ReadinessQuery{SubjectDigest: digest, PackageID: pkgID},
			wantUsesKeys:    true,
			wantNeedsTarget: true,
		},
		{
			name:            "whitespace-only cve_id matches raw SQL $9 <> ''",
			query:           ReadinessQuery{SubjectDigest: digest, CVEID: " "},
			wantUsesKeys:    true,
			wantNeedsTarget: true,
		},
		{
			name:            "whitespace-only package_id matches raw SQL $10 <> ''",
			query:           ReadinessQuery{SubjectDigest: digest, PackageID: " "},
			wantUsesKeys:    true,
			wantNeedsTarget: true,
		},
		{
			name:            "whitespace-only repository_id matches raw SQL $11 <> ''",
			query:           ReadinessQuery{SubjectDigest: digest, RepositoryID: " "},
			wantUsesKeys:    true,
			wantNeedsTarget: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := tc.query.usesPackageConsumptionKeys(); got != tc.wantUsesKeys {
				t.Errorf("usesPackageConsumptionKeys() = %t, want %t", got, tc.wantUsesKeys)
			}
			if got := tc.query.needsTargetResolution(); got != tc.wantNeedsTarget {
				t.Errorf("needsTargetResolution() = %t, want %t", got, tc.wantNeedsTarget)
			}
		})
	}
}

func TestReadinessPureImageSkipsConsumptionKeyGates(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	fresh := time.Now().UTC().Add(-time.Hour)

	for _, tc := range []struct {
		name           string
		query          ReadinessQuery
		preGroupSteps  int
		wantGroupNames []string
	}{
		{
			name:          "pure subject_digest skips readiness and ownership checks",
			query:         ReadinessQuery{SubjectDigest: "sha256:pure-image-digest"},
			preGroupSteps: 3, // authority probe, digest SBOM components, digest OS packages
			wantGroupNames: []string{
				readinessGroupSourceHealth,
				readinessGroupAdvisoryExploitability,
				readinessGroupImageScanTier,
				readinessGroupUnsupportedImage,
			},
		},
		{
			name:          "pure image_ref skips readiness and ownership checks",
			query:         ReadinessQuery{ImageRef: "registry.example.invalid/team/app:v1"},
			preGroupSteps: 4, // authority probe, image_ref digests, digest SBOM components, digest OS packages
			wantGroupNames: []string{
				readinessGroupSourceHealth,
				readinessGroupAdvisoryExploitability,
				readinessGroupImageScanTier,
				readinessGroupUnsupportedImage,
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tx := &cov8ImpactTx{queryFunc: func(sqlText string) cov8ImpactStep {
				switch {
				case strings.Contains(sqlText, "to_regclass"):
					return cov8AuthorityPresentStep()
				case strings.Contains(sqlText, "FROM container_image_identity_current_supports") &&
					!strings.Contains(sqlText, "WITH "):
					return cov8ImpactStep{rows: [][]any{{"sha256:pure-image-digest"}}}
				case strings.Contains(sqlText, "document.fact_kind = 'sbom.document'") &&
					!strings.Contains(sqlText, "WITH "):
					return cov8ImpactStep{rows: [][]any{{"", "pkg:npm/ws@8.18.0", "npm", "ws"}}}
				case strings.Contains(sqlText, "FROM os_package_active AS os_package") &&
					!strings.Contains(sqlText, "FROM sbom_component"):
					return cov8ImpactStep{}
				case strings.Contains(sqlText, "FROM vulnerability_advisory"):
					return cov8ImpactStep{rows: [][]any{
						cov8ReadinessRow(packet.EvidenceFamilyVulnerabilityAdvisory, 1, fresh, nil, nil, nil, nil, nil),
					}}
				case strings.Contains(sqlText, "FROM sbom_component"):
					return cov8ImpactStep{rows: [][]any{
						cov8ReadinessRow(packet.EvidenceFamilySBOMComponent, 1, fresh, nil, nil, nil, nil, nil),
					}}
				default:
					return cov8ImpactStep{}
				}
			}}
			store := NewPostgresReadinessStoreWithReadStore(&cov8ImpactReadStore{tx: tx})
			snapshot, err := store.ReadSupplyChainImpactReadiness(ctx, tc.query)
			if err != nil {
				t.Fatalf("ReadSupplyChainImpactReadiness() error = %v", err)
			}
			for i, sqlText := range tx.sqls {
				if strings.Contains(sqlText, "package_manifest_consumption_key_backfill_markers") ||
					strings.Contains(sqlText, "package_manifest_consumption_key_dirty_scopes") {
					t.Errorf("query %d unexpectedly checked consumption-key readiness: %s", i, sqlText)
				}
				if strings.Contains(sqlText, "package_registry_identity_keys") {
					t.Errorf("query %d unexpectedly checked registry identity key ownership: %s", i, sqlText)
				}
			}
			wantCount := tc.preGroupSteps + len(tc.wantGroupNames)
			if tx.queries != wantCount {
				t.Errorf("tx.queries = %d, want %d", tx.queries, wantCount)
			}
			if tx.commits != 1 {
				t.Errorf("tx.commits = %d, want 1", tx.commits)
			}
			if len(tx.sqls) == 0 || !strings.Contains(tx.sqls[0], "to_regclass") {
				t.Errorf("first query must be protected authority probe, got %v", tx.sqls)
			}
			if len(tx.sqls) >= tc.preGroupSteps {
				assertReadinessExecutedGroups(t, tx.sqls[tc.preGroupSteps:], tc.wantGroupNames, []string{
					"package_manifest_consumption_keys",
					"FROM package_manifest_dependency",
					"FROM package_registry_scoped",
					"package_dependency_gap_active",
					"govulncheck_scanner_state_candidates",
				})
			}
			if got := readinessFamilyFactCount(snapshot, packet.EvidenceFamilySBOMComponent); got != 1 {
				t.Errorf("sbom.component count = %d, want 1", got)
			}
			if got := readinessFamilyFactCount(snapshot, packet.EvidenceFamilyVulnerabilityAdvisory); got != 1 {
				t.Errorf("vulnerability.advisory count = %d, want 1", got)
			}
		})
	}
}

func TestReadinessConsumptionKeyAnchorsStillFailClosed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("unready consumption keys fail before target SQL", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name  string
			query ReadinessQuery
		}{
			{name: "CVEID", query: ReadinessQuery{CVEID: "CVE-2026-13145"}},
			{name: "PackageID", query: ReadinessQuery{PackageID: "npm://registry.npmjs.org/ws"}},
			{
				name:  "SubjectDigest+RepositoryID",
				query: ReadinessQuery{SubjectDigest: "sha256:pure-image-digest", RepositoryID: "repository:pure-image-13145"},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				tx := &cov8ImpactTx{steps: []cov8ImpactStep{
					{rows: [][]any{{false}}},
				}}
				store := NewPostgresReadinessStoreWithReadStore(&cov8ImpactReadStore{tx: tx})
				_, err := store.ReadSupplyChainImpactReadiness(ctx, tc.query)
				if !errors.Is(err, ErrReadinessConsumptionKeysNotReady) {
					t.Fatalf("error = %v, want %v", err, ErrReadinessConsumptionKeysNotReady)
				}
				if got := ReadinessUnavailableCause(err); got != ReadinessUnavailableCauseConsumptionKeys {
					t.Errorf("cause = %q, want %q", got, ReadinessUnavailableCauseConsumptionKeys)
				}
				if tx.queries != 1 {
					t.Errorf("tx.queries = %d, want 1 (must stop before target SQL)", tx.queries)
				}
				if len(tx.sqls) != 1 || !strings.Contains(tx.sqls[0], "package_manifest_consumption_key_backfill_markers") {
					t.Errorf("sqls = %v, want consumption-key readiness query", tx.sqls)
				}
			})
		}
	})

	t.Run("conflicting key owners fail before main readiness SQL", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name  string
			query ReadinessQuery
			steps []cov8ImpactStep
		}{
			{
				name:  "CVEID",
				query: ReadinessQuery{CVEID: "CVE-2026-13145"},
				steps: []cov8ImpactStep{
					{rows: [][]any{{true}}},
					// readinessAffectedPackageTargetQuery
					{rows: [][]any{{"", "pkg:npm/ws@8.18.0", "npm", "ws"}}},
					// readinessTargetKeyOwnersQuery -> false
					{rows: [][]any{{false}}},
				},
			},
			{
				name:  "PackageID",
				query: ReadinessQuery{PackageID: "npm://registry.npmjs.org/ws"},
				steps: []cov8ImpactStep{
					{rows: [][]any{{true}}},
					// loadReadinessRegistryKeysForPackageIDs -> empty
					{},
					// readinessTargetKeyOwnersQuery -> false
					{rows: [][]any{{false}}},
				},
			},
			{
				name:  "SubjectDigest+RepositoryID",
				query: ReadinessQuery{SubjectDigest: "sha256:pure-image-digest", RepositoryID: "repository:pure-image-13145"},
				steps: []cov8ImpactStep{
					{rows: [][]any{{true}}},
					cov8AuthorityPresentStep(),
					// readinessDigestComponentTargetQuery
					{rows: [][]any{{"", "pkg:npm/ws@8.18.0", "npm", "ws"}}},
					// readinessCurrentDigestOSPackageTargetQuery
					{},
					// readinessTargetKeyOwnersQuery -> false
					{rows: [][]any{{false}}},
				},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				tx := &cov8ImpactTx{steps: tc.steps}
				store := NewPostgresReadinessStoreWithReadStore(&cov8ImpactReadStore{tx: tx})
				_, err := store.ReadSupplyChainImpactReadiness(ctx, tc.query)
				if err == nil || !strings.Contains(err.Error(), "package manifest consumption key ownership is ambiguous or incomplete") {
					t.Fatalf("error = %v, want ambiguous ownership failure", err)
				}
				if tx.queries != len(tc.steps) {
					t.Errorf("tx.queries = %d, want %d (must stop before main readiness SQL)", tx.queries, len(tc.steps))
				}
				lastSQL := tx.sqls[len(tx.sqls)-1]
				if !strings.Contains(lastSQL, "package_registry_identity_keys") {
					t.Errorf("last query = %s, want ownership validation query", lastSQL)
				}
			})
		}
	})
}

func readinessFamilyFactCount(snapshot packet.ReadinessSnapshot, family string) int {
	for _, source := range snapshot.EvidenceSources {
		if source.Family == family {
			return source.FactCount
		}
	}
	return 0
}
