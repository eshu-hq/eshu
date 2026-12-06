// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package index_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11943 Stage 2B-1 disposable PostgreSQL 18 bidirectional EXCEPT ALL = 0/0 parity proof across multi-ecosystem git+delta, SBOM+CPE, OCI, non-derived scanner_worker OS with and without subject_digest, security_alert, EPSS/KEV/retraction, and operator suppressions plus negative and lifecycle proofs
//eshu:readiness:env ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"fmt"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	projectorintent "github.com/eshu-hq/eshu/go/internal/projector/intent"
	projectorimpact "github.com/eshu-hq/eshu/go/internal/projector/supply/chain/impact"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	supplychainindex "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/chain/index"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

type winnerParityRow struct {
	canonicalKey     string
	cveID            string
	advisoryID       string
	packageID        string
	repositoryID     string
	subjectDigest    string
	impactStatus     string
	observedVersion  string
	matchReason      string
	suppressionState string
	priorityBucket   string
}

func seedMultiEcosystemCorpus(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()

	// 1. Vulnerability intelligence catalog scopes:
	// - npm (lodash) + pypi (pyyaml) + gomod (golang.org/x/net) + maven (log4j-core)
	// - NVD CPE version range (acme:widget < 2.0.0)
	// - Alpine apk_affected_range (openssl < 3.1.4-r2)
	// - EPSS + KEV + Operator suppression (suppressing CVE-2026-2002 on repo-git-delta)
	seedScopeGen(t, ctx, db, "vuln-intel://osv/multi", "vulnerability_intelligence", "vulnerability_intelligence", "gen-vi-multi-1", "", false, "", true)
	seedFact(t, ctx, db, "vuln-intel://osv/multi", "gen-vi-multi-1", "cve-npm-1", chain.VulnerabilityCVEFactKind, "vulnerability_intelligence", map[string]any{
		"cve_id": "CVE-2026-1001", "advisory_id": "GHSA-npm1-0001-0001", "source": "ghsa", "cvss_score": 8.2, "severity": "HIGH",
	}, false)
	seedFact(t, ctx, db, "vuln-intel://osv/multi", "gen-vi-multi-1", "aff-npm-1", chain.VulnerabilityAffectedPackageFactKind, "vulnerability_intelligence", map[string]any{
		"cve_id": "CVE-2026-1001", "advisory_id": "GHSA-npm1-0001-0001", "source": "ghsa",
		"ecosystem": "npm", "package_name": "lodash", "package_id": "npm://registry.npmjs.org/lodash", "purl": "pkg:npm/lodash",
		"affected_versions": []any{"4.17.20"}, "fixed_versions": []any{"4.17.21"},
		"affected_ranges": []any{map[string]any{"type": "SEMVER", "events": []any{map[string]any{"introduced": "0"}, map[string]any{"fixed": "4.17.21"}}}},
	}, false)

	seedFact(t, ctx, db, "vuln-intel://osv/multi", "gen-vi-multi-1", "cve-pypi-1", chain.VulnerabilityCVEFactKind, "vulnerability_intelligence", map[string]any{
		"cve_id": "CVE-2026-2002", "advisory_id": "GHSA-py01-0002-0002", "source": "ghsa", "cvss_score": 9.1, "severity": "CRITICAL",
	}, false)
	seedFact(t, ctx, db, "vuln-intel://osv/multi", "gen-vi-multi-1", "aff-pypi-1", chain.VulnerabilityAffectedPackageFactKind, "vulnerability_intelligence", map[string]any{
		"cve_id": "CVE-2026-2002", "advisory_id": "GHSA-py01-0002-0002", "source": "ghsa",
		"ecosystem": "pypi", "package_name": "pyyaml", "package_id": "pypi://pypi.org/pyyaml", "purl": "pkg:pypi/pyyaml",
		"affected_versions": []any{"5.3.1"}, "fixed_versions": []any{"5.4"},
		"affected_ranges": []any{map[string]any{"type": "ECOSYSTEM", "events": []any{map[string]any{"introduced": "0"}, map[string]any{"fixed": "5.4"}}}},
	}, false)

	seedFact(t, ctx, db, "vuln-intel://osv/multi", "gen-vi-multi-1", "cve-axios-1", chain.VulnerabilityCVEFactKind, "vulnerability_intelligence", map[string]any{
		"cve_id": "CVE-2026-3003", "advisory_id": "GHSA-ax01-0003-0003", "source": "ghsa", "cvss_score": 7.5, "severity": "HIGH",
	}, false)
	seedFact(t, ctx, db, "vuln-intel://osv/multi", "gen-vi-multi-1", "aff-axios-1", chain.VulnerabilityAffectedPackageFactKind, "vulnerability_intelligence", map[string]any{
		"cve_id": "CVE-2026-3003", "advisory_id": "GHSA-ax01-0003-0003", "source": "ghsa",
		"ecosystem": "npm", "package_name": "axios", "package_id": "npm://registry.npmjs.org/axios", "purl": "pkg:npm/axios",
		"affected_versions": []any{"0.21.1"}, "fixed_versions": []any{"0.21.2"},
		"affected_ranges": []any{map[string]any{"type": "SEMVER", "events": []any{map[string]any{"introduced": "0"}, map[string]any{"fixed": "0.21.2"}}}},
	}, false)

	// Go module advisory + Maven/sbt advisory (#11943 Stage 2B-1 multi-ecosystem parity).
	seedFact(t, ctx, db, "vuln-intel://osv/multi", "gen-vi-multi-1", "cve-go-1", chain.VulnerabilityCVEFactKind, "vulnerability_intelligence", map[string]any{
		"cve_id": "CVE-2026-6006", "advisory_id": "GO-2026-6006", "source": "osv", "cvss_score": 7.9, "severity": "HIGH",
	}, false)
	seedFact(t, ctx, db, "vuln-intel://osv/multi", "gen-vi-multi-1", "aff-go-1", chain.VulnerabilityAffectedPackageFactKind, "vulnerability_intelligence", map[string]any{
		"cve_id": "CVE-2026-6006", "advisory_id": "GO-2026-6006", "source": "osv",
		"ecosystem": "Go", "package_name": "golang.org/x/net", "package_id": "gomod://proxy.golang.org/golang.org/x/net", "purl": "pkg:golang/golang.org/x/net",
		"affected_versions": []any{"v0.19.0"}, "fixed_versions": []any{"v0.23.0"},
		"affected_ranges": []any{map[string]any{"type": "SEMVER", "events": []any{map[string]any{"introduced": "0"}, map[string]any{"fixed": "0.23.0"}}}},
	}, false)

	seedFact(t, ctx, db, "vuln-intel://osv/multi", "gen-vi-multi-1", "cve-mvn-1", chain.VulnerabilityCVEFactKind, "vulnerability_intelligence", map[string]any{
		"cve_id": "CVE-2026-7007", "advisory_id": "GHSA-mvn1-0007-0007", "source": "ghsa", "cvss_score": 8.1, "severity": "HIGH",
	}, false)
	seedFact(t, ctx, db, "vuln-intel://osv/multi", "gen-vi-multi-1", "aff-mvn-1", chain.VulnerabilityAffectedPackageFactKind, "vulnerability_intelligence", map[string]any{
		"cve_id": "CVE-2026-7007", "advisory_id": "GHSA-mvn1-0007-0007", "source": "ghsa",
		"ecosystem": "Maven", "package_name": "org.typelevel:cats-core", "package_id": "maven://repo1.maven.org/maven2/org.typelevel:cats-core", "purl": "pkg:maven/org.typelevel/cats-core",
		"affected_versions": []any{"2.9.0"}, "fixed_versions": []any{"2.10.0"},
		"affected_ranges": []any{map[string]any{"type": "ECOSYSTEM", "events": []any{map[string]any{"introduced": "0"}, map[string]any{"fixed": "2.10.0"}}}},
	}, false)

	seedFact(t, ctx, db, "vuln-intel://osv/multi", "gen-vi-multi-1", "cve-sbt-1", chain.VulnerabilityCVEFactKind, "vulnerability_intelligence", map[string]any{
		"cve_id": "CVE-2026-7008", "advisory_id": "GHSA-sbt1-0008-0008", "source": "ghsa", "cvss_score": 7.4, "severity": "HIGH",
	}, false)
	seedFact(t, ctx, db, "vuln-intel://osv/multi", "gen-vi-multi-1", "aff-sbt-1", chain.VulnerabilityAffectedPackageFactKind, "vulnerability_intelligence", map[string]any{
		"cve_id": "CVE-2026-7008", "advisory_id": "GHSA-sbt1-0008-0008", "source": "ghsa",
		"ecosystem": "Maven", "package_name": "org.slf4j:slf4j-api", "package_id": "maven://repo1.maven.org/maven2/org.slf4j:slf4j-api", "purl": "pkg:maven/org.slf4j/slf4j-api",
		"affected_versions": []any{"2.0.9"}, "fixed_versions": []any{"2.0.12"},
		"affected_ranges": []any{map[string]any{"type": "ECOSYSTEM", "events": []any{map[string]any{"introduced": "0"}, map[string]any{"fixed": "2.0.12"}}}},
	}, false)

	seedScopeGen(t, ctx, db, "vuln-intel://nvd/cpe", "vulnerability_intelligence", "vulnerability_intelligence", "gen-vi-nvd-1", "", false, "", true)
	seedFact(t, ctx, db, "vuln-intel://nvd/cpe", "gen-vi-nvd-1", "cve-cpe-1", chain.VulnerabilityCVEFactKind, "vulnerability_intelligence", map[string]any{
		"cve_id": "CVE-2026-4004", "advisory_id": "CVE-2026-4004", "source": "nvd", "cvss_score": 7.8, "severity": "HIGH",
	}, false)
	seedFact(t, ctx, db, "vuln-intel://nvd/cpe", "gen-vi-nvd-1", "aff-cpe-1", chain.VulnerabilityAffectedProductFactKind, "vulnerability_intelligence", map[string]any{
		"cve_id": "CVE-2026-4004", "advisory_id": "CVE-2026-4004", "source": "nvd",
		"criteria": "cpe:2.3:a:acme:widget:*:*:*:*:*:*:*:*", "vulnerable": true,
		"version_end_excluding": "2.0.0",
	}, false)

	seedScopeGen(t, ctx, db, "vuln-intel://alpine/secdb", "vulnerability_intelligence", "vulnerability_intelligence", "gen-vi-alpine-1", "", false, "", true)
	seedFact(t, ctx, db, "vuln-intel://alpine/secdb", "gen-vi-alpine-1", "cve-alp-1", chain.VulnerabilityCVEFactKind, "vulnerability_intelligence", map[string]any{
		"cve_id": "CVE-2026-5005", "advisory_id": "ALPINE-CVE-2026-5005", "source": "alpine", "cvss_score": 8.6, "severity": "HIGH",
	}, false)
	seedFact(t, ctx, db, "vuln-intel://alpine/secdb", "gen-vi-alpine-1", "aff-alp-1", chain.VulnerabilityAffectedPackageFactKind, "vulnerability_intelligence", map[string]any{
		"cve_id": "CVE-2026-5005", "advisory_id": "ALPINE-CVE-2026-5005", "source": "alpine",
		"ecosystem": "os", "package_name": "openssl", "package_id": "pkg:apk/alpine/openssl",
		"purl":           "pkg:apk/alpine/openssl?distro=alpine-3.19",
		"fixed_versions": []any{"3.1.4-r2"},
		"affected_ranges": []any{map[string]any{
			"type":     "ECOSYSTEM",
			"releases": []any{"alpine:3.19"},
			"events":   []any{map[string]any{"introduced": "0"}, map[string]any{"fixed": "3.1.4-r2"}},
		}},
	}, false)

	// EPSS & KEV enrichment
	seedScopeGen(t, ctx, db, "vuln-intel://first/epss", "vulnerability_intelligence", "vulnerability_intelligence", "gen-vi-epss-1", "", false, "", true)
	seedFact(t, ctx, db, "vuln-intel://first/epss", "gen-vi-epss-1", "epss-1001", chain.VulnerabilityEPSSScoreFactKind, "vulnerability_intelligence", map[string]any{
		"cve_id": "CVE-2026-1001", "probability": "0.85", "percentile": "0.99", "score_date": "2026-12-01",
	}, false)

	seedScopeGen(t, ctx, db, "vuln-intel://cisa/kev", "vulnerability_intelligence", "vulnerability_intelligence", "gen-vi-kev-1", "", false, "", true)
	seedFact(t, ctx, db, "vuln-intel://cisa/kev", "gen-vi-kev-1", "kev-1001", chain.VulnerabilityKnownExploitedFactKind, "vulnerability_intelligence", map[string]any{
		"cve_id": "CVE-2026-1001", "date_added": "2026-11-15",
	}, false)

	// Operator suppression on CVE-2026-2002 for repo-git-delta
	seedScopeGen(t, ctx, db, "operator:vulnerability_suppressions", "operator", "operator", "gen-op-1", "", false, "", true)
	seedFact(t, ctx, db, "operator:vulnerability_suppressions", "gen-op-1", "sup-2002", chain.VulnerabilitySuppressionFactKind, "operator", map[string]any{
		"suppression_id": "sup-2002",
		"source":         chain.VulnerabilitySuppressionSourcePolicy,
		"justification":  chain.VulnerabilitySuppressionJustificationAcceptedRisk,
		"reason":         "mitigated at edge",
		"author":         "secops@acme.test",
		"authored_at":    "2026-12-01T00:00:00Z",
		"scope": map[string]any{
			"cve_id":        "CVE-2026-2002",
			"repository_id": "repository:repo-git-delta",
		},
	}, false)

	// 2. Git repo with delta generation (#7797):
	// G1 (full @ commit-1): lodash@4.17.20 + axios@0.21.1
	// G2 (delta @ commit-2, base=commit-1): deletes axios/package-lock.json, adds requirements.txt with pyyaml@5.3.1
	seedScopeGen(t, ctx, db, "git-repository-scope:repository:repo-git-delta", "repository", "git", "gen-git-1", "commit-1", false, "", false)
	seedFact(t, ctx, db, "git-repository-scope:repository:repo-git-delta", "gen-git-1", "repo-delta-1", "repository", "git", map[string]any{
		"repo_id": "repository:repo-git-delta", "name": "repo-git-delta", "path": "/repos/repo-git-delta",
	}, false)
	seedFact(t, ctx, db, "git-repository-scope:repository:repo-git-delta", "gen-git-1", "dep-lodash-1", factload.FactKindContentEntity, "git", map[string]any{
		"repo_id": "repository:repo-git-delta", "relative_path": "package-lock.json",
		"entity_type": "Variable", "entity_name": "lodash",
		"entity_metadata": map[string]any{"config_kind": "dependency", "package_manager": "npm", "installed_version": "4.17.20", "lockfile": true},
	}, false)
	seedFact(t, ctx, db, "git-repository-scope:repository:repo-git-delta", "gen-git-1", "dep-axios-1", factload.FactKindContentEntity, "git", map[string]any{
		"repo_id": "repository:repo-git-delta", "relative_path": "axios/package-lock.json",
		"entity_type": "Variable", "entity_name": "axios",
		"entity_metadata": map[string]any{"config_kind": "dependency", "package_manager": "npm", "installed_version": "0.21.1", "lockfile": true},
	}, false)

	seedScopeGen(t, ctx, db, "git-repository-scope:repository:repo-git-delta", "repository", "git", "gen-git-2", "commit-2", true, "commit-1", true)
	seedFact(t, ctx, db, "git-repository-scope:repository:repo-git-delta", "gen-git-2", "repo-delta-2", "repository", "git", map[string]any{
		"repo_id": "repository:repo-git-delta", "name": "repo-git-delta", "path": "/repos/repo-git-delta",
		"delta_generation":             true,
		"delta_baseline_commit_sha":    "commit-1",
		"delta_relative_paths":         []string{"requirements.txt"},
		"delta_deleted_relative_paths": []string{"axios/package-lock.json"},
	}, false)
	seedFact(t, ctx, db, "git-repository-scope:repository:repo-git-delta", "gen-git-2", "dep-pyyaml-2", factload.FactKindContentEntity, "git", map[string]any{
		"repo_id": "repository:repo-git-delta", "relative_path": "requirements.txt",
		"entity_type": "Variable", "entity_name": "pyyaml",
		"entity_metadata": map[string]any{"config_kind": "dependency", "package_manager": "pypi", "installed_version": "5.3.1", "lockfile": true},
	}, false)
	seedFact(t, ctx, db, "git-repository-scope:repository:repo-git-delta", "gen-git-2", "dep-gomod-2", factload.FactKindContentEntity, "git", map[string]any{
		"repo_id": "repository:repo-git-delta", "relative_path": "go.mod",
		"entity_type": "Variable", "entity_name": "golang.org/x/net",
		"entity_metadata": map[string]any{"config_kind": "dependency", "package_manager": "gomod", "installed_version": "v0.19.0", "lockfile": true},
	}, false)
	seedFact(t, ctx, db, "git-repository-scope:repository:repo-git-delta", "gen-git-2", "dep-sbt-2", factload.FactKindContentEntity, "git", map[string]any{
		"repo_id": "repository:repo-git-delta", "relative_path": "build.sbt",
		"entity_type": "Variable", "entity_name": "org.slf4j:slf4j-api",
		"entity_metadata": map[string]any{"config_kind": "dependency", "package_manager": "sbt", "sbt_cross_version": "none", "installed_version": "2.0.9", "lockfile": true},
	}, false)
	seedFact(t, ctx, db, "git-repository-scope:repository:repo-git-delta", "gen-git-2", "dep-maven-2", factload.FactKindContentEntity, "git", map[string]any{
		"repo_id": "repository:repo-git-delta", "relative_path": "pom.xml",
		"entity_type": "Variable", "entity_name": "org.typelevel:cats-core",
		"entity_metadata": map[string]any{"config_kind": "dependency", "package_manager": "maven", "installed_version": "2.9.0", "lockfile": true},
	}, false)

	// 3. SBOM + CPE scopes (sbom:// and sbom-attestation:)
	seedScopeGen(t, ctx, db, "sbom://acme/web", "sbom", "sbom_attestation", "gen-sbom-1", "", false, "", true)
	seedFact(t, ctx, db, "sbom://acme/web", "gen-sbom-1", "sbom-comp-purl", chain.SBOMComponentFactKind, "sbom_attestation", map[string]any{
		"document_id": "doc-web-1", "name": "lodash", "package_id": "npm://registry.npmjs.org/lodash", "purl": "pkg:npm/lodash@4.17.20", "version": "4.17.20",
	}, false)
	seedFact(t, ctx, db, "sbom://acme/web", "gen-sbom-1", "sbom-comp-cpe", chain.SBOMComponentFactKind, "sbom_attestation", map[string]any{
		"document_id": "doc-web-1", "name": "widget", "cpe": "cpe:2.3:a:acme:widget:1.5.0:*:*:*:*:*:*:*", "version": "1.5.0",
	}, false)
	seedFact(t, ctx, db, "sbom://acme/web", "gen-sbom-1", "sbom-att-1", reducercontract.SBOMAttestationAttachmentFactKind, "reducer", map[string]any{
		"document_id": "doc-web-1", "subject_digest": "sha256:1111111111111111111111111111111111111111111111111111111111111111", "attachment_status": "attached_verified", "canonical_writes": 1,
	}, false)

	// 4. OCI registry scope attached to same digest
	seedScopeGen(t, ctx, db, "oci_registry:ghcr.io/acme/web", "oci_registry", "oci_registry", "gen-oci-1", "", false, "", true)
	seedFact(t, ctx, db, "oci_registry:ghcr.io/acme/web", "gen-oci-1", "oci-man-1", chain.OCIImageManifestFactKind, "oci_registry", map[string]any{
		"digest": "sha256:1111111111111111111111111111111111111111111111111111111111111111", "registry": "ghcr.io", "repository": "acme/web", "source_tag": "v1",
	}, false)
	seedFact(t, ctx, db, "oci_registry:ghcr.io/acme/web", "gen-oci-1", "oci-img-id-1", reducercontract.ContainerImageIdentityFactKind, "reducer", map[string]any{
		"digest":           "sha256:1111111111111111111111111111111111111111111111111111111111111111",
		"repository_id":    "oci-registry://ghcr.io/acme/web",
		"image_ref":        "ghcr.io/acme/web@sha256:1111111111111111111111111111111111111111111111111111111111111111",
		"identity_format":  "image_ref",
		"outcome":          string(reducercontract.ContainerImageIdentityExactDigest),
		"canonical_writes": 1,
	}, false)

	// 5. Non-derived scanner_worker OS scopes (with AND without subject_digest)
	seedScopeGen(t, ctx, db, "image:alpine:3.19", "image", "scanner_worker", "gen-img-1", "", false, "", true)
	seedFact(t, ctx, db, "image:alpine:3.19", "gen-img-1", "os-alp-with-digest", chain.VulnerabilityOSPackageFactKind, "scanner_worker", map[string]any{
		"distro": "alpine", "distro_version": "3.19", "package_manager": "apk", "name": "openssl", "arch": "x86_64",
		"repository_class": "vendor", "vendor_advisory_source": "alpine", "installed_version_raw": "3.1.4-r1",
		"purl": "pkg:apk/alpine/openssl@3.1.4-r1?arch=x86_64&distro=alpine-3.19",
	}, false)
	seedFact(t, ctx, db, "image:alpine:3.19", "gen-img-1", "sw-analysis-1", facts.ScannerWorkerAnalysisFactKind, "scanner_worker", map[string]any{
		"analyzer":            "os_packages",
		"target_kind":         "container_image",
		"target_locator_hash": "sha256:2222222222222222222222222222222222222222222222222222222222222222",
		"analysis_status":     "succeeded",
		"coverage_status":     "complete",
		"result_count":        1,
		"fact_count":          1,
		"image_digest":        "sha256:2222222222222222222222222222222222222222222222222222222222222222",
		"image_reference":     "ghcr.io/acme/alpine:3.19",
		"evidence_source":     "scanner_worker",
		"extraction_reason":   "completed",
	}, false)

	seedScopeGen(t, ctx, db, "scanner-worker:alpine-nodigest", "image", "scanner_worker", "gen-sw-1", "", false, "", true)
	seedFact(t, ctx, db, "scanner-worker:alpine-nodigest", "gen-sw-1", "os-alp-no-digest", chain.VulnerabilityOSPackageFactKind, "scanner_worker", map[string]any{
		"distro": "alpine", "distro_version": "3.19", "package_manager": "apk", "name": "openssl", "arch": "x86_64",
		"repository_class": "vendor", "vendor_advisory_source": "alpine", "installed_version_raw": "3.1.4-r1",
		"purl": "pkg:apk/alpine/openssl@3.1.4-r1?arch=x86_64&distro=alpine-3.19",
	}, false)

	// 6. Security alert scope
	seedScopeGen(t, ctx, db, "security_alert:acme/repo-git-delta", "security_alert", "github", "gen-alert-1", "", false, "", true)
	seedFact(t, ctx, db, "security_alert:acme/repo-git-delta", "gen-alert-1", "alert-1", facts.SecurityAlertRepositoryAlertFactKind, "github", map[string]any{
		"provider": "github_dependabot", "provider_alert_id": "101", "provider_state": "open", "severity": "high",
		"repository_id": "repository:repo-git-delta", "ecosystem": "npm", "package_name": "lodash",
		"package_id": "npm://registry.npmjs.org/lodash", "cve_id": "CVE-2026-1001", "cve_ids": []any{"CVE-2026-1001"},
		"vulnerable_range": "< 4.17.21", "patched_version": "4.17.21",
	}, false)

	// 7. Package registry scope
	seedScopeGen(t, ctx, db, "package_registry:npm/lodash", "package_registry", "npm", "gen-pkgreg-1", "", false, "", true)
	seedFact(t, ctx, db, "package_registry:npm/lodash", "gen-pkgreg-1", "pkgreg-1", chain.PackageRegistryPackageFactKind, "npm", map[string]any{
		"package_id": "npm://registry.npmjs.org/lodash", "ecosystem": "npm", "name": "lodash", "version": "4.17.20",
	}, false)
}

func readWinnerParityRows(t *testing.T, ctx context.Context, db *sql.DB) []winnerParityRow {
	t.Helper()
	rows, err := db.QueryContext(ctx, `
SELECT canonical_key, cve_id, advisory_id, package_id, repository_id, subject_digest,
       impact_status, observed_version, match_reason, suppression_state, priority_bucket
FROM supply_chain_impact_canonical_winners
ORDER BY canonical_key`)
	if err != nil {
		t.Fatalf("read winners: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var out []winnerParityRow
	for rows.Next() {
		var r winnerParityRow
		if err := rows.Scan(&r.canonicalKey, &r.cveID, &r.advisoryID, &r.packageID, &r.repositoryID, &r.subjectDigest,
			&r.impactStatus, &r.observedVersion, &r.matchReason, &r.suppressionState, &r.priorityBucket); err != nil {
			t.Fatalf("scan winner: %v", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate winners: %v", err)
	}
	return out
}

func assertExceptAllZeroZero(t *testing.T, ctx context.Context, legacyDB, stage2bDB *sql.DB, phase string) int {
	t.Helper()
	legacyRows := readWinnerParityRows(t, ctx, legacyDB)
	stage2bRows := readWinnerParityRows(t, ctx, stage2bDB)

	// Load both sets into temp tables in stage2bDB and run genuine PostgreSQL EXCEPT ALL in both directions.
	tx, err := stage2bDB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("%s: begin parity tx: %v", phase, err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, tbl := range []string{"parity_legacy_winners", "parity_stage2b_winners"} {
		if _, err := tx.ExecContext(ctx, `CREATE TEMP TABLE `+tbl+` (
			canonical_key TEXT, cve_id TEXT, advisory_id TEXT, package_id TEXT,
			repository_id TEXT, subject_digest TEXT, impact_status TEXT,
			observed_version TEXT, match_reason TEXT, suppression_state TEXT, priority_bucket TEXT
		) ON COMMIT DROP`); err != nil {
			t.Fatalf("%s: create temp %s: %v", phase, tbl, err)
		}
	}
	insertRows := func(tbl string, list []winnerParityRow) {
		for _, r := range list {
			if _, err := tx.ExecContext(ctx, `INSERT INTO `+tbl+` VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`,
				r.canonicalKey, r.cveID, r.advisoryID, r.packageID, r.repositoryID, r.subjectDigest,
				r.impactStatus, r.observedVersion, r.matchReason, r.suppressionState, r.priorityBucket); err != nil {
				t.Fatalf("%s: insert %s: %v", phase, tbl, err)
			}
		}
	}
	insertRows("parity_legacy_winners", legacyRows)
	insertRows("parity_stage2b_winners", stage2bRows)

	var legacyMinusStage2B, stage2BMinusLegacy int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM (SELECT * FROM parity_legacy_winners EXCEPT ALL SELECT * FROM parity_stage2b_winners) AS d`).Scan(&legacyMinusStage2B); err != nil {
		t.Fatalf("%s: EXCEPT ALL legacy-stage2b: %v", phase, err)
	}
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM (SELECT * FROM parity_stage2b_winners EXCEPT ALL SELECT * FROM parity_legacy_winners) AS d`).Scan(&stage2BMinusLegacy); err != nil {
		t.Fatalf("%s: EXCEPT ALL stage2b-legacy: %v", phase, err)
	}
	if legacyMinusStage2B != 0 || stage2BMinusLegacy != 0 {
		t.Fatalf("%s: EXCEPT ALL mismatch! legacy-stage2b=%d stage2b-legacy=%d\nlegacy(%d)=%+v\nstage2b(%d)=%+v",
			phase, legacyMinusStage2B, stage2BMinusLegacy, len(legacyRows), legacyRows, len(stage2bRows), stage2bRows)
	}
	if len(stage2bRows) == 0 {
		t.Fatalf("%s: winners set is empty (vacuous parity forbidden)", phase)
	}
	t.Logf("%s: PG18 EXCEPT ALL = %d/%d across %d canonical winners", phase, legacyMinusStage2B, stage2BMinusLegacy, len(stage2bRows))
	return len(stage2bRows)
}

func TestStage2B1ExceptAllParityLive(t *testing.T) {
	ctx, legacyDB := openStage2B1LiveDB(t, "s2b1_legacy")
	_, stage2bDB := openStage2B1LiveDB(t, "s2b1_cutover")

	seedMultiEcosystemCorpus(t, ctx, legacyDB)
	seedMultiEcosystemCorpus(t, ctx, stage2bDB)

	// --- Run LEGACY (ASSET_OWNED=false, CUTOVER=false) on legacyDB ---
	legacyHandler, _, _ := newImpactHandler(legacyDB, nil, false, false, false)
	for _, p := range [][2]string{
		{"vuln-intel://osv/multi", "gen-vi-multi-1"},
		{"vuln-intel://nvd/cpe", "gen-vi-nvd-1"},
		{"vuln-intel://alpine/secdb", "gen-vi-alpine-1"},
		{"vuln-intel://first/epss", "gen-vi-epss-1"},
		{"vuln-intel://cisa/kev", "gen-vi-kev-1"},
		{"operator:vulnerability_suppressions", "gen-op-1"},
		{"sbom://acme/web", "gen-sbom-1"},
		{"oci_registry:ghcr.io/acme/web", "gen-oci-1"},
		{"security_alert:acme/repo-git-delta", "gen-alert-1"},
		{"package_registry:npm/lodash", "gen-pkgreg-1"},
	} {
		runImpactIntent(t, ctx, legacyDB, legacyHandler, p[0], p[1], nil)
	}
	rebuildWinners(t, ctx, legacyDB)

	// --- Run STAGE 2B-1 (backfill -> ASSET_OWNED=true, CUTOVER=true) on stage2bDB ---
	reader := sdkmetric.NewManualReader()
	inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("stage2b1-parity"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	stage2bHandler, idxStore, _ := newImpactHandler(stage2bDB, inst, true, true, true)
	runStage2B1BackfillAndDrain(t, ctx, stage2bDB, idxStore, 10)
	if ready, err := idxStore.IsCutoverReady(ctx); err != nil || !ready {
		t.Fatalf("IsCutoverReady = (%v, %v), want (true, nil)", ready, err)
	}

	// Run vuln-intel cutover passes + operator suppression + all owned asset scopes (including git manifest marker!).
	for _, p := range [][2]string{
		{"vuln-intel://osv/multi", "gen-vi-multi-1"},
		{"vuln-intel://nvd/cpe", "gen-vi-nvd-1"},
		{"vuln-intel://alpine/secdb", "gen-vi-alpine-1"},
		{"vuln-intel://first/epss", "gen-vi-epss-1"},
		{"vuln-intel://cisa/kev", "gen-vi-kev-1"},
		{"operator:vulnerability_suppressions", "gen-op-1"},
	} {
		runImpactIntent(t, ctx, stage2bDB, stage2bHandler, p[0], p[1], nil)
	}
	// Git scope runs with the manifest_dependency marker payload to prove bypass works!
	runImpactIntent(t, ctx, stage2bDB, stage2bHandler, "git-repository-scope:repository:repo-git-delta", "gen-git-2",
		map[string]any{supplychaincore.PayloadKeyTrigger: supplychaincore.TriggerManifestDependency})
	for _, p := range [][2]string{
		{"sbom://acme/web", "gen-sbom-1"},
		{"oci_registry:ghcr.io/acme/web", "gen-oci-1"},
		{"image:alpine:3.19", "gen-img-1"},
		{"scanner-worker:alpine-nodigest", "gen-sw-1"},
		{"security_alert:acme/repo-git-delta", "gen-alert-1"},
		{"package_registry:npm/lodash", "gen-pkgreg-1"},
	} {
		runImpactIntent(t, ctx, stage2bDB, stage2bHandler, p[0], p[1], nil)
	}
	rebuildWinners(t, ctx, stage2bDB)

	// Verify Phase 1 bidirectional EXCEPT ALL = 0/0!
	count := assertExceptAllZeroZero(t, ctx, legacyDB, stage2bDB, "phase1-initial-multi-ecosystem")
	if count < 5 {
		t.Fatalf("expected >= 5 findings across multi-ecosystem corpus, got %d", count)
	}

	// Verify zero axios findings survived the delta deletion, zero vuln-intel:// winners exist, and every winner has owner_scope_id <> ''.
	var axiosCount, vulnIntelWinnerCount, emptyOwnerCount int
	if err := stage2bDB.QueryRowContext(ctx, `SELECT count(*) FROM supply_chain_impact_canonical_winners WHERE cve_id = 'CVE-2026-3003'`).Scan(&axiosCount); err != nil {
		t.Fatalf("count axios: %v", err)
	}
	if axiosCount != 0 {
		t.Fatalf("delta-deleted axios produced %d findings, want 0", axiosCount)
	}
	if err := stage2bDB.QueryRowContext(ctx, `SELECT count(*) FROM supply_chain_impact_canonical_winners WHERE LEFT(winner_scope_id, 13) = 'vuln-intel://'`).Scan(&vulnIntelWinnerCount); err != nil {
		t.Fatalf("count vuln-intel winners: %v", err)
	}
	if vulnIntelWinnerCount != 0 {
		t.Fatalf("stage2b cutover left %d vuln-intel:// winners, want 0", vulnIntelWinnerCount)
	}
	if err := stage2bDB.QueryRowContext(ctx, `SELECT count(*) FROM supply_chain_impact_canonical_winners WHERE owner_scope_id = ''`).Scan(&emptyOwnerCount); err != nil {
		t.Fatalf("count empty owner winners: %v", err)
	}
	if emptyOwnerCount != 0 {
		t.Fatalf("stage2b cutover left %d empty-owner winners, want 0", emptyOwnerCount)
	}

	// --- Phase 2: Advisory Retraction (retract CVE-2026-5005 on Alpine secdb) ---
	for _, targetDB := range []*sql.DB{legacyDB, stage2bDB} {
		seedScopeGen(t, ctx, targetDB, "vuln-intel://alpine/secdb", "vulnerability_intelligence", "vulnerability_intelligence", "gen-vi-alpine-2", "", false, "", true)
	}
	runImpactIntent(t, ctx, legacyDB, legacyHandler, "vuln-intel://alpine/secdb", "gen-vi-alpine-2", nil)
	rebuildWinners(t, ctx, legacyDB)

	// Clear dirty triggers before retraction so we prove set-based invalidation enqueues both Alpine scopes!
	if _, err := stage2bDB.ExecContext(ctx, `DELETE FROM supply_chain_impact_asset_dirty_triggers`); err != nil {
		t.Fatalf("clear dirty triggers: %v", err)
	}
	runImpactIntent(t, ctx, stage2bDB, stage2bHandler, "vuln-intel://alpine/secdb", "gen-vi-alpine-2", nil)
	triggers, err := postgres.ListAssetDirtyTriggers(ctx, postgres.SQLDB{DB: stage2bDB}, 100)
	if err != nil {
		t.Fatalf("ListAssetDirtyTriggers: %v", err)
	}
	invalidated := map[string]bool{}
	for _, tr := range triggers {
		invalidated[tr.AssetScopeID] = true
	}
	if !invalidated["image:alpine:3.19"] || !invalidated["scanner-worker:alpine-nodigest"] {
		t.Fatalf("retraction did not invalidate both alpine scopes: %+v", triggers)
	}
	if invalidated["image://derived/sha256:deadbeef"] {
		t.Fatalf("retraction leaked image://derived/ into dirty triggers: %+v", triggers)
	}
	// Re-evaluate invalidated scopes and verify EXCEPT ALL = 0/0 after retraction!
	runImpactIntent(t, ctx, stage2bDB, stage2bHandler, "image:alpine:3.19", "gen-img-1", nil)
	runImpactIntent(t, ctx, stage2bDB, stage2bHandler, "scanner-worker:alpine-nodigest", "gen-sw-1", nil)
	rebuildWinners(t, ctx, stage2bDB)
	assertExceptAllZeroZero(t, ctx, legacyDB, stage2bDB, "phase2-after-advisory-retraction")

	// --- Phase 3: EPSS & KEV Retractions under VULN_INTEL_CUTOVER_ENABLED=true (#11943 P1 #4) ---
	for _, targetDB := range []*sql.DB{legacyDB, stage2bDB} {
		seedScopeGen(t, ctx, targetDB, "vuln-intel://first/epss", "vulnerability_intelligence", "vulnerability_intelligence", "gen-vi-epss-2", "", false, "", true)
		seedScopeGen(t, ctx, targetDB, "vuln-intel://cisa/kev", "vulnerability_intelligence", "vulnerability_intelligence", "gen-vi-kev-2", "", false, "", true)
	}
	runImpactIntent(t, ctx, legacyDB, legacyHandler, "vuln-intel://first/epss", "gen-vi-epss-2", nil)
	runImpactIntent(t, ctx, legacyDB, legacyHandler, "vuln-intel://cisa/kev", "gen-vi-kev-2", nil)
	// Legacy Stage 1 relies on fan-out reopening holder scopes so they rescore without EPSS/KEV.
	for _, holder := range [][2]string{
		{"vuln-intel://osv/multi", "gen-vi-multi-1"},
		{"sbom://acme/web", "gen-sbom-1"},
		{"oci_registry:ghcr.io/acme/web", "gen-oci-1"},
		{"security_alert:acme/repo-git-delta", "gen-alert-1"},
		{"package_registry:npm/lodash", "gen-pkgreg-1"},
	} {
		runImpactIntent(t, ctx, legacyDB, legacyHandler, holder[0], holder[1], nil)
	}
	rebuildWinners(t, ctx, legacyDB)

	if _, err := stage2bDB.ExecContext(ctx, `DELETE FROM supply_chain_impact_asset_dirty_triggers`); err != nil {
		t.Fatalf("clear dirty triggers before epss/kev retraction: %v", err)
	}
	runImpactIntent(t, ctx, stage2bDB, stage2bHandler, "vuln-intel://first/epss", "gen-vi-epss-2", nil)
	epssTriggers, err := postgres.ListAssetDirtyTriggers(ctx, postgres.SQLDB{DB: stage2bDB}, 100)
	if err != nil {
		t.Fatalf("ListAssetDirtyTriggers(epss): %v", err)
	}
	if !triggerListContains(epssTriggers, "git-repository-scope:repository:repo-git-delta") {
		t.Fatalf("EPSS retraction did not enqueue dirty trigger for owning repo: %+v", epssTriggers)
	}
	if _, err := stage2bDB.ExecContext(ctx, `DELETE FROM supply_chain_impact_asset_dirty_triggers`); err != nil {
		t.Fatalf("clear dirty triggers before kev retraction: %v", err)
	}
	runImpactIntent(t, ctx, stage2bDB, stage2bHandler, "vuln-intel://cisa/kev", "gen-vi-kev-2", nil)
	kevTriggers, err := postgres.ListAssetDirtyTriggers(ctx, postgres.SQLDB{DB: stage2bDB}, 100)
	if err != nil {
		t.Fatalf("ListAssetDirtyTriggers(kev): %v", err)
	}
	if !triggerListContains(kevTriggers, "git-repository-scope:repository:repo-git-delta") {
		t.Fatalf("KEV retraction did not enqueue dirty trigger for owning repo: %+v", kevTriggers)
	}
	runImpactIntent(t, ctx, stage2bDB, stage2bHandler, "git-repository-scope:repository:repo-git-delta", "gen-git-2", nil)
	runImpactIntent(t, ctx, stage2bDB, stage2bHandler, "sbom://acme/web", "gen-sbom-1", nil)
	runImpactIntent(t, ctx, stage2bDB, stage2bHandler, "oci_registry:ghcr.io/acme/web", "gen-oci-1", nil)
	runImpactIntent(t, ctx, stage2bDB, stage2bHandler, "security_alert:acme/repo-git-delta", "gen-alert-1", nil)
	runImpactIntent(t, ctx, stage2bDB, stage2bHandler, "package_registry:npm/lodash", "gen-pkgreg-1", nil)
	rebuildWinners(t, ctx, stage2bDB)
	assertExceptAllZeroZero(t, ctx, legacyDB, stage2bDB, "phase3-after-epss-and-kev-retraction")
}

func triggerListContains(triggers []supplychaincore.AssetDirtyTriggerRow, scopeID string) bool {
	for _, tr := range triggers {
		if tr.AssetScopeID == scopeID {
			return true
		}
	}
	return false
}

func TestStage2B1NegativeAndLifecycleProofsLive(t *testing.T) {
	ctx, database := openStage2B1LiveDB(t, "s2b1_neg")
	seedMultiEcosystemCorpus(t, ctx, database)
	// Negative control: derived image scope MUST stay completely excluded from Stage 2B-1 indexes, triggers, and owner_scope_id!
	seedScopeGen(t, ctx, database, "image://derived/sha256:deadbeef", "image", "scanner_worker", "gen-derived-1", "", false, "", true)
	seedFact(t, ctx, database, "image://derived/sha256:deadbeef", "gen-derived-1", "os-derived-1", chain.VulnerabilityOSPackageFactKind, "scanner_worker", map[string]any{
		"distro": "alpine", "distro_version": "3.19", "package_manager": "apk", "name": "openssl", "arch": "x86_64",
		"repository_class": "vendor", "vendor_advisory_source": "alpine", "installed_version_raw": "3.1.4-r1",
		"purl": "pkg:apk/alpine/openssl@3.1.4-r1?arch=x86_64&distro=alpine-3.19",
	}, false)

	reader := sdkmetric.NewManualReader()
	inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("stage2b1-neg"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	handler, idxStore, _ := newImpactHandler(database, inst, true, true, true)

	// 1. Fail-closed cutover with incomplete index state refuses cutover.
	runImpactIntent(t, ctx, database, handler, "vuln-intel://osv/multi", "gen-vi-multi-1", nil)
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	refusedCount := int64(0)
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "eshu_dp_supply_chain_impact_evaluation_mode_total" {
				continue
			}
			if sum, ok := m.Data.(metricdata.Sum[int64]); ok {
				for _, dp := range sum.DataPoints {
					if v, ok := dp.Attributes.Value("mode"); ok && v.AsString() == telemetry.SupplyChainImpactEvalModeVulnIntelCutoverRefused {
						refusedCount += dp.Value
					}
				}
			}
		}
	}
	if refusedCount != 1 {
		t.Fatalf("expected vuln_intel_cutover_refused=1 while index state incomplete, got %d", refusedCount)
	}

	// 2. Derived image scope is refused by SyncAssetKeys and excluded by BackfillRunner.
	if _, _, err := idxStore.SyncAssetKeys(ctx, "image://derived/sha256:deadbeef", "gen-derived-1",
		[]supplychaincore.AssetDependencyKey{{KeyKind: supplychaincore.CatalogAssetKeyKindOSLookup, Ecosystem: "alpine", LookupKey: "pkg:apk/alpine/openssl"}}, nil); err == nil {
		t.Fatal("SyncAssetKeys accepted image://derived/ scope, want refusal")
	}

	// 3. Run backfill to populate asset_dependency_keys / asset_cpe_keys.
	runner := supplychainindex.BackfillRunner{Store: idxStore, ChunkSize: 20, AssetOwnedEvaluationEnabled: true}
	for i := 0; i < 30; i++ {
		rep, err := runner.RunStep(ctx)
		if err != nil {
			t.Fatalf("BackfillRunner.RunStep: %v", err)
		}
		if rep.Complete {
			break
		}
	}
	var derivedKeyCount int
	if err := database.QueryRowContext(ctx, `SELECT count(*) FROM asset_dependency_keys WHERE LEFT(asset_scope_id, 16) = 'image://derived/'`).Scan(&derivedKeyCount); err != nil {
		t.Fatalf("count derived keys: %v", err)
	}
	if derivedKeyCount != 0 {
		t.Fatalf("found %d asset_dependency_keys for image://derived/, want 0", derivedKeyCount)
	}

	// 4. DERIVED FK proof: 2d generation pruning of G1 (gen-git-1) MUST NOT delete
	// unchanged asset_dependency_keys active in G2 (gen-git-2), while phase-3 scope
	// retirement (DELETE FROM ingestion_scopes) MUST ON DELETE CASCADE delete them!
	var beforePrune int
	if err := database.QueryRowContext(ctx, `SELECT count(*) FROM asset_dependency_keys WHERE asset_scope_id = 'git-repository-scope:repository:repo-git-delta'`).Scan(&beforePrune); err != nil {
		t.Fatalf("count keys before G1 prune: %v", err)
	}
	if beforePrune == 0 {
		t.Fatal("expected > 0 asset_dependency_keys for git-repository-scope:repository:repo-git-delta")
	}
	if _, err := database.ExecContext(ctx, `DELETE FROM scope_generations WHERE generation_id = 'gen-git-1'`); err != nil {
		t.Fatalf("prune G1 generation: %v", err)
	}
	var afterPrune int
	if err := database.QueryRowContext(ctx, `SELECT count(*) FROM asset_dependency_keys WHERE asset_scope_id = 'git-repository-scope:repository:repo-git-delta'`).Scan(&afterPrune); err != nil {
		t.Fatalf("count keys after G1 prune: %v", err)
	}
	if afterPrune != beforePrune {
		t.Fatalf("2d generation prune of G1 deleted active asset_dependency_keys: before=%d after=%d", beforePrune, afterPrune)
	}

	// Phase 3 scope retirement: DELETE FROM ingestion_scopes MUST cascade delete asset_dependency_keys & asset_cpe_keys!
	if _, err := database.ExecContext(ctx, `DELETE FROM ingestion_scopes WHERE scope_id = 'sbom://acme/web'`); err != nil {
		t.Fatalf("retire sbom scope: %v", err)
	}
	var sbomDepAfter, sbomCPEAfter int
	if err := database.QueryRowContext(ctx, `SELECT count(*) FROM asset_dependency_keys WHERE asset_scope_id = 'sbom://acme/web'`).Scan(&sbomDepAfter); err != nil {
		t.Fatalf("count sbom dep keys after retirement: %v", err)
	}
	if err := database.QueryRowContext(ctx, `SELECT count(*) FROM asset_cpe_keys WHERE asset_scope_id = 'sbom://acme/web'`).Scan(&sbomCPEAfter); err != nil {
		t.Fatalf("count sbom cpe keys after retirement: %v", err)
	}
	if sbomDepAfter != 0 || sbomCPEAfter != 0 {
		t.Fatalf("scope retirement did not cascade-delete asset keys: dep=%d cpe=%d", sbomDepAfter, sbomCPEAfter)
	}

	// 5. Targeted owner_scope_fill_v2 (contract_version = 1) repairs pre-existing newly-widened supports
	// rows while keeping SupplyChainImpactSupportsReady = true (zero 503 outage).
	if _, err := database.ExecContext(ctx, `
INSERT INTO supply_chain_impact_finding_supports (
    fact_id, scope_id, generation_id, canonical_key, finding_id, has_payload_finding_id,
    cve_id, advisory_id, package_id, repository_id, subject_digest, impact_status,
    priority_score, source_confidence, suppression_state, payload, owner_scope_id
)
VALUES
    ('sup-pre-img', 'image:alpine:3.19', 'gen-img-1', 'ck-img', 'f-img', 1, 'CVE-2026-5005', 'ALPINE-CVE-2026-5005', 'pkg:apk/alpine/openssl', '', '', 'affected_exact', 80, '1.0', 'active', '{}'::jsonb, ''),
    ('sup-pre-der', 'image://derived/sha256:deadbeef', 'gen-derived-1', 'ck-der', 'f-der', 1, 'CVE-2026-5005', 'ALPINE-CVE-2026-5005', 'pkg:apk/alpine/openssl', '', '', 'affected_exact', 80, '1.0', 'active', '{}'::jsonb, '')
ON CONFLICT (fact_id) DO NOTHING`); err != nil {
		t.Fatalf("seed pre-existing supports rows: %v", err)
	}
	fillV2 := postgres.SupplyChainImpactOwnerScopeFill{
		DB:         postgres.SQLDB{DB: database},
		MarkerName: postgres.SupplyChainImpactOwnerScopeFillV2Marker,
	}
	for i := 0; i < 20; i++ {
		rep, err := fillV2.RunStep(ctx)
		if err != nil {
			t.Fatalf("owner_scope_fill_v2 RunStep(%d): %v", i, err)
		}
		if rep.Complete {
			break
		}
	}
	var imgOwner, derOwner string
	if err := database.QueryRowContext(ctx, `SELECT owner_scope_id FROM supply_chain_impact_finding_supports WHERE fact_id = 'sup-pre-img'`).Scan(&imgOwner); err != nil {
		t.Fatalf("read sup-pre-img: %v", err)
	}
	if err := database.QueryRowContext(ctx, `SELECT owner_scope_id FROM supply_chain_impact_finding_supports WHERE fact_id = 'sup-pre-der'`).Scan(&derOwner); err != nil {
		t.Fatalf("read sup-pre-der: %v", err)
	}
	if imgOwner != "image:alpine:3.19" || derOwner != "" {
		t.Fatalf("owner_scope_fill_v2 owners = (img=%q, derived=%q), want (image:alpine:3.19, '')", imgOwner, derOwner)
	}
	v2Ready, err := postgres.SupplyChainImpactOwnerScopeV2Ready(ctx, postgres.SQLDB{DB: database})
	if err != nil || !v2Ready {
		t.Fatalf("SupplyChainImpactOwnerScopeV2Ready = (%v, %v), want (true, nil)", v2Ready, err)
	}
	// Verify supports readiness stayed true (contract_version = 1 never triggers 503).
	var supportsReady bool
	if err := database.QueryRowContext(ctx, `
SELECT NOT EXISTS (
    SELECT 1 FROM supply_chain_impact_finding_supports_backfill
    WHERE contract_version > $1
)`, postgres.SupplyChainImpactSupportsContractVersion).Scan(&supportsReady); err != nil || !supportsReady {
		t.Fatalf("supports contract_version > %d found after owner_scope_fill_v2 (would 503!): err=%v", postgres.SupplyChainImpactSupportsContractVersion, err)
	}

	// 6. scanner_worker.warning never triggers a retracting supply_chain_impact intent.
	warnLookup := projectorintent.NewFactLookup([]facts.Envelope{
		{FactKind: facts.ScannerWorkerWarningFactKind, FactID: "sw-warn-1"},
	})
	if _, ok := projectorimpact.BuildSupplyChainImpactReducerIntent("image:alpine:3.19", "gen-img-warn", warnLookup); ok {
		t.Fatal("scanner_worker.warning enqueued a retracting supply_chain_impact intent")
	}

	// 7. Fail-closed IsCutoverReady negative proofs (#11943 P1 #6):
	//    IsCutoverReady MUST be false when owner_scope_fill_v2 is incomplete OR
	//    when stage2b1_backfill triggers are still undrained.
	ctxNeg, negDB := openStage2B1LiveDB(t, "s2b1_neg_cutover")
	negSQLDB := postgres.SQLDB{DB: negDB}
	negStore := supplychainindex.NewStore(negSQLDB)
	for _, m := range []string{
		supplychainindex.MarkerVulnCatalogIndexV1,
		supplychainindex.MarkerAssetKeyIndexV1,
		supplychainindex.MarkerAssetOwnedEvalV1,
	} {
		if err := negStore.MarkComplete(ctxNeg, m); err != nil {
			t.Fatalf("neg MarkComplete(%s): %v", m, err)
		}
	}
	if ready, err := negStore.IsCutoverReady(ctxNeg); err != nil || ready {
		t.Fatalf("IsCutoverReady without owner_scope_fill_v2 = (%v, %v), want (false, nil)", ready, err)
	}
	if _, err := negDB.ExecContext(ctxNeg, `
INSERT INTO supply_chain_impact_finding_supports_backfill (marker_name, contract_version, completed_at, updated_at)
VALUES ($1, 1, NOW(), NOW())
ON CONFLICT (marker_name) DO UPDATE SET contract_version = 1, completed_at = NOW()`,
		postgres.SupplyChainImpactOwnerScopeFillV2Marker); err != nil {
		t.Fatalf("seed owner_scope_fill_v2 complete: %v", err)
	}
	if _, err := negDB.ExecContext(ctxNeg, `
INSERT INTO supply_chain_impact_asset_dirty_triggers (asset_scope_id, dirty_version, trigger_reason, source_scope_id)
VALUES ('git-repository-scope:repository:pending-eval', 1, 'stage2b1_backfill', 'backfill://stage2b1')`); err != nil {
		t.Fatalf("seed undrained backfill dirty trigger: %v", err)
	}
	if ready, err := negStore.IsCutoverReady(ctxNeg); err != nil || ready {
		t.Fatalf("IsCutoverReady with undrained stage2b1_backfill dirty trigger = (%v, %v), want (false, nil)", ready, err)
	}
	if _, err := negDB.ExecContext(ctxNeg, `DELETE FROM supply_chain_impact_asset_dirty_triggers WHERE trigger_reason = 'stage2b1_backfill'`); err != nil {
		t.Fatalf("drain stage2b1_backfill trigger: %v", err)
	}
	if ready, err := negStore.IsCutoverReady(ctxNeg); err != nil || !ready {
		t.Fatalf("IsCutoverReady after v2 + trigger drain = (%v, %v), want (true, nil)", ready, err)
	}

	// 8. Asset-owned EvidenceBudget isolation proof (#11943 P1 #7):
	//    With EvidenceBudget=8 and 20 foreign repositories consuming lodash,
	//    evaluating one owned repo must NOT truncate on budget or set partial=1.
	ctxBud, budDB := openStage2B1LiveDB(t, "s2b1_budget")
	const ownedBudScope = "git-repository-scope:repository:owned-bud"
	seedScopeGen(t, ctxBud, budDB, "vuln-intel://bud/npm", "vulnerability_intelligence", "vulnerability_intelligence", "gen-bud-vi", "", false, "", true)
	seedFact(t, ctxBud, budDB, "vuln-intel://bud/npm", "gen-bud-vi", "cve-bud-1", chain.VulnerabilityCVEFactKind, "vulnerability_intelligence", map[string]any{
		"cve_id": "CVE-2026-8888", "advisory_id": "GHSA-bud1-0001-0001", "source": "ghsa", "cvss_score": 8.0, "severity": "HIGH",
	}, false)
	seedFact(t, ctxBud, budDB, "vuln-intel://bud/npm", "gen-bud-vi", "aff-bud-1", chain.VulnerabilityAffectedPackageFactKind, "vulnerability_intelligence", map[string]any{
		"cve_id": "CVE-2026-8888", "advisory_id": "GHSA-bud1-0001-0001", "source": "ghsa",
		"ecosystem": "npm", "package_name": "lodash", "package_id": "npm://registry.npmjs.org/lodash", "purl": "pkg:npm/lodash",
		"vulnerable_range": "< 4.17.21", "patched_version": "4.17.21",
	}, false)
	seedScopeGen(t, ctxBud, budDB, ownedBudScope, "repository", "git", "gen-bud-own", "sha-own", false, "", true)
	seedFact(t, ctxBud, budDB, ownedBudScope, "gen-bud-own", "repo-bud-own", "repository", "git", map[string]any{"repo_id": "repository:owned-bud"}, false)
	seedFact(t, ctxBud, budDB, ownedBudScope, "gen-bud-own", "dep-bud-own", factload.FactKindContentEntity, "git", map[string]any{
		"repo_id": "repository:owned-bud", "relative_path": "package-lock.json",
		"entity_type": "Variable", "entity_name": "lodash",
		"entity_metadata": map[string]any{"config_kind": "dependency", "package_manager": "npm", "dependency_name": "lodash"},
	}, false)
	for i := 0; i < 20; i++ {
		fScope := fmt.Sprintf("git-repository-scope:repository:foreign-bud-%02d", i)
		fGen := fmt.Sprintf("gen-fb-%02d", i)
		fRepo := fmt.Sprintf("repository:foreign-bud-%02d", i)
		seedScopeGen(t, ctxBud, budDB, fScope, "repository", "git", fGen, "sha-f", false, "", true)
		seedFact(t, ctxBud, budDB, fScope, fGen, fmt.Sprintf("cons-fb-%02d", i), "package.consumption", "git", map[string]any{
			"repository_id": fRepo, "ecosystem": "npm", "package_name": "lodash", "package_id": "npm://registry.npmjs.org/lodash",
		}, false)
	}
	budHandler, budIdxStore, _ := newImpactHandler(budDB, nil, true, true, true)
	budHandler.EvidenceBudget = 8
	runStage2B1BackfillAndDrain(t, ctxBud, budDB, budIdxStore, 50)
	resBud := runImpactIntent(t, ctxBud, budDB, budHandler, ownedBudScope, "gen-bud-own", nil)
	if resBud.SubSignals["evidence_truncated_budget"] != 0 || resBud.SubSignals["evidence_partial"] != 0 {
		t.Fatalf("asset-owned pass hit foreign consumer EvidenceBudget truncation: sub_signals=%+v", resBud.SubSignals)
	}
	rebuildWinners(t, ctxBud, budDB)
	var budFindings int
	if err := budDB.QueryRowContext(ctxBud, `SELECT count(*) FROM supply_chain_impact_canonical_winners WHERE owner_scope_id = $1 AND cve_id = 'CVE-2026-8888'`, ownedBudScope).Scan(&budFindings); err != nil || budFindings != 1 {
		t.Fatalf("owned asset findings with EvidenceBudget=8 = (%d, %v), want (1, nil)", budFindings, err)
	}
}
