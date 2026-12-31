// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package winners_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #9299 disposable PostgreSQL proof that the disengaged impact load runs the full legacy expansion, so the os-package advisory evidence reaches the build and a finding is derived exactly as the unwired legacy path derives it
//eshu:readiness:env ESHU_POSTGRES_DSN ESHU_POSTGRES_DISPOSABLE

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	factstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/store"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	supplyimpact "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/impact"
	supplywinners "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/winners"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

// TestAuthorizedImpactLoaderDisengagedBuildsAdvisoryFindingLive is the
// corpus-0 regression: with no role policy installed, the disengaged load
// must run the full legacy expansion (not the static-only snapshot), so
// the os-package advisory evidence reaches the build and a finding is
// derived exactly as the unwired legacy path derives it. A static-only
// disengaged load starves the expansion stage: zero advisory facts, zero
// findings, and the write drains empty while the corpus baseline expects
// the CVE finding.
func TestAuthorizedImpactLoaderDisengagedBuildsAdvisoryFindingLive(t *testing.T) {
	adminDSN := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	optIn := os.Getenv("ESHU_POSTGRES_DISPOSABLE")
	if adminDSN == "" {
		t.Skip("set ESHU_POSTGRES_DSN and ESHU_POSTGRES_DISPOSABLE=1 to run the disengaged-build proof")
	}
	// Clones the process template (#10148 PR-A) instead of bootstrapping again.
	template := postgresproof.OpenBootstrapTemplate(t, adminDSN, optIn, 5*time.Minute,
		postgresproof.FlavourPublicBootstrap,
		func(ctx context.Context, database *sql.DB) error {
			return postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: database})
		})
	ctx, database := postgresproof.OpenBootstrapTemplateClone(t, adminDSN, optIn, 5*time.Minute, template)
	replaceSetSeedScope(t, ctx, database)
	cappedSeedIntelFact(t, ctx, database, "vuln-cve:disengaged", "vulnerability.cve",
		`{"cve_id":"CVE-2026-9299","advisory_id":"CVE-2026-9299","cvss_score":8.1,"aliases":["CVE-2026-9299"]}`)
	cappedSeedIntelFact(t, ctx, database, "vuln-affected:disengaged", "vulnerability.affected_package",
		`{"cve_id":"CVE-2026-9299","advisory_id":"CVE-2026-9299","package_id":"pkg:npm/disengaged",
		  "ecosystem":"npm","package_name":"disengaged","affected_versions":["1.2.3"],"fixed_versions":["1.3.0"]}`)
	cappedSeedIntelFact(t, ctx, database, "package-consumption:disengaged", "reducer_package_consumption_correlation",
		`{"package_id":"pkg:npm/disengaged","relationship_kind":"consumption","repository_id":"repo://example/disengaged",
		  "dependency_range":"1.2.3","canonical_writes":1,"evidence_fact_ids":["manifest-lock-1"]}`)
	capture := &capturingImpactWriter{inner: replaceSetWriter(database)}
	handler := supplychaincore.SupplyChainImpactHandler{
		FencingTokenIssuer:              supplywinners.PostgresSupplyChainImpactFencingTokenIssuer{DB: postgres.SQLDB{DB: database}},
		FactLoader:                      factstore.NewFactStore(postgres.SQLDB{DB: database}),
		AuthorizedEvidenceLoader:        supplyimpact.NewAuthorizedSupplyChainImpactEvidenceLoader(postgres.SQLDB{DB: database}, factstore.AuthorizedImpactFactStoreSeams()),
		RequireAuthorizedEvidenceLoader: true,
		Writer:                          capture,
	}
	result, err := handler.Handle(ctx, reducercontract.Intent{
		IntentID:     "intent:disengaged-build",
		ScopeID:      replaceSetLiveScope,
		GenerationID: replaceSetLiveGeneration,
		SourceSystem: "vulnerability_intelligence",
		Domain:       reducercontract.DomainSupplyChainImpact,
		Cause:        "synthetic #9299 disengaged-build proof",
	})
	if err != nil {
		t.Fatalf("Handle() without installed policy: %v", err)
	}
	t.Logf("disengaged subsignals: os_package_advisory_facts=%v scope_facts=%v active_evidence_facts=%v input_invalid_facts=%v evidence_findings=%v",
		result.SubSignals["os_package_advisory_facts"], result.SubSignals["scope_facts"],
		result.SubSignals["active_evidence_facts"], result.SubSignals["input_invalid_facts"],
		result.SubSignals["evidence_findings"])
	if len(capture.write.Findings) == 0 {
		t.Fatal("disengaged handler built 0 findings from advisory evidence: the plain path must run the full legacy expansion, not the static-only snapshot")
	}

	t.Run("scope_file_delegation_parity", func(t *testing.T) {
		runScopeFileDelegationLiveParity(t, adminDSN, optIn, template)
	})
}

func runScopeFileDelegationLiveParity(t *testing.T, adminDSN, optIn, template string) {
	ctx, database := postgresproof.OpenBootstrapTemplateClone(t, adminDSN, optIn, 3*time.Minute, template)
	replaceSetSeedScope(t, ctx, database)

	const (
		repoID    = "repository:r_13009_live"
		repoScope = "git-repository-scope:" + repoID
		repoGen   = "gen:13009:live"
	)
	if _, err := database.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
  scope_id, scope_kind, source_system, source_key, collector_kind,
  partition_key, observed_at, ingested_at, status, payload
) VALUES ($1, 'git_repository', 'git', $1, 'git', $1, $2, $2, 'active', '{}'::jsonb)`,
		repoScope, replaceSetLiveNow,
	); err != nil {
		t.Fatalf("insert repo scope: %v", err)
	}
	if _, err := database.ExecContext(ctx, `
INSERT INTO scope_generations (
  generation_id, scope_id, trigger_kind, observed_at, ingested_at,
  status, activated_at, payload
) VALUES ($1, $2, 'snapshot', $3, $3, 'active', $3, '{}'::jsonb)`,
		repoGen, repoScope, replaceSetLiveNow,
	); err != nil {
		t.Fatalf("insert repo generation: %v", err)
	}
	if _, err := database.ExecContext(ctx,
		`UPDATE ingestion_scopes SET active_generation_id = $1 WHERE scope_id = $2`,
		repoGen, repoScope,
	); err != nil {
		t.Fatalf("activate repo generation: %v", err)
	}
	seedRepoFact := func(factID, kind, payloadJSON string) {
		t.Helper()
		const q = `INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, schema_version, collector_kind, fencing_token, source_confidence, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family) VALUES ($1, $2, $3, $4, $1, '1.0.0', 'git', 0, 'reported', 'git', $1, $5, $5, FALSE, $6::jsonb, fact_domain_family($4))`
		if _, err := database.ExecContext(ctx, q, factID, repoScope, repoGen, kind, replaceSetLiveNow, payloadJSON); err != nil {
			t.Fatalf("seed repo fact %s: %v", factID, err)
		}
	}

	// Seed repository fact, package consumption seeds, and npm/PyPI/Maven manifest dependencies.
	seedRepoFact("repo-13009", "repository", fmt.Sprintf(`{"graph_id":%q,"repo_id":%q,"name":"r_13009_live"}`, repoID, repoID))
	seedRepoFact("cons-npm", "reducer_package_consumption_correlation", fmt.Sprintf(`{"package_id":"npm://registry.npmjs.org/axios","relationship_kind":"consumption","ecosystem":"npm","repository_id":%q,"dependency_range":"1.6.0","canonical_writes":1,"evidence_fact_ids":["dep-npm"]}`, repoID))
	seedRepoFact("cons-pypi", "reducer_package_consumption_correlation", fmt.Sprintf(`{"package_id":"pypi://pypi.org/requests","relationship_kind":"consumption","ecosystem":"pypi","repository_id":%q,"dependency_range":"2.31.0","canonical_writes":1,"evidence_fact_ids":["dep-pypi"]}`, repoID))
	seedRepoFact("dep-npm", "content_entity", fmt.Sprintf(`{"repo_id":%q,"relative_path":"package.json","entity_type":"Variable","entity_name":"axios","entity_metadata":{"config_kind":"dependency","package_manager":"npm","value":"1.6.0","installed_version":"1.6.0","lockfile":true}}`, repoID))
	seedRepoFact("dep-pypi", "content_entity", fmt.Sprintf(`{"repo_id":%q,"relative_path":"requirements.txt","entity_type":"Variable","entity_name":"requests","entity_metadata":{"config_kind":"dependency","package_manager":"pip","value":"2.31.0","installed_version":"2.31.0","lockfile":true}}`, repoID))
	seedRepoFact("dep-maven", "content_entity", fmt.Sprintf(`{"repo_id":%q,"relative_path":"pom.xml","entity_type":"Variable","entity_name":"org.apache.logging.log4j:log4j-core","entity_metadata":{"config_kind":"dependency","package_manager":"maven","value":"2.14.1","installed_version":"2.14.1","lockfile":true,"dependency_resolution_state":"resolved","package_api_identity_source":"pom_xml","package_api_packages":["org.apache.logging.log4j"]}}`, repoID))

	// Seed matching npm, PyPI, and Maven advisories in the vuln-intel scope.
	cappedSeedIntelFact(t, ctx, database, "cve-npm", "vulnerability.cve", `{"cve_id":"CVE-2026-1301","advisory_id":"CVE-2026-1301","cvss_score":8.0}`)
	cappedSeedIntelFact(t, ctx, database, "ap-npm", "vulnerability.affected_package", `{"cve_id":"CVE-2026-1301","advisory_id":"CVE-2026-1301","package_id":"npm://registry.npmjs.org/axios","purl":"pkg:npm/axios","ecosystem":"npm","package_name":"axios","affected_versions":["1.6.0"],"fixed_versions":["1.7.0"]}`)
	cappedSeedIntelFact(t, ctx, database, "cve-pypi", "vulnerability.cve", `{"cve_id":"CVE-2026-1302","advisory_id":"CVE-2026-1302","cvss_score":7.5}`)
	cappedSeedIntelFact(t, ctx, database, "ap-pypi", "vulnerability.affected_package", `{"cve_id":"CVE-2026-1302","advisory_id":"CVE-2026-1302","package_id":"pypi://pypi.org/requests","purl":"pkg:pypi/requests","ecosystem":"pypi","package_name":"requests","affected_versions":["2.31.0"],"fixed_versions":["2.32.0"]}`)
	cappedSeedIntelFact(t, ctx, database, "cve-maven", "vulnerability.cve", `{"cve_id":"CVE-2026-1303","advisory_id":"CVE-2026-1303","cvss_score":9.8}`)
	cappedSeedIntelFact(t, ctx, database, "ap-maven", "vulnerability.affected_package", `{"cve_id":"CVE-2026-1303","advisory_id":"CVE-2026-1303","package_id":"maven://repo1.maven.org/org.apache.logging.log4j/log4j-core","purl":"pkg:maven/org.apache.logging.log4j/log4j-core","ecosystem":"maven","package_name":"org.apache.logging.log4j:log4j-core","affected_versions":["2.14.1"],"fixed_versions":["2.17.1"]}`)

	// Seed 200 unrelated Go file facts plus 1 JS/TS, 1 Python, and 1 Java file fact.
	ballast := strings.Repeat("b", 4096)
	for i := range 200 {
		seedRepoFact(fmt.Sprintf("file-go-%03d", i), "file", fmt.Sprintf(`{"repo_id":%q,"relative_path":"pkg/mod_%d.go","language":"go","parsed_file_data":{"language":"go","functions":[%q]}}`, repoID, i, ballast))
	}
	seedRepoFact("file-ts-1", "file", fmt.Sprintf(`{"repo_id":%q,"relative_path":"src/client.ts","language":"typescript","parsed_file_data":{"language":"typescript","imports":[{"source":"axios","name":"axios","lang":"typescript"}]}}`, repoID))
	seedRepoFact("file-py-1", "file", fmt.Sprintf(`{"repo_id":%q,"relative_path":"src/fetch.py","language":"python","parsed_file_data":{"language":"python","imports":[{"name":"requests","lang":"python"}]}}`, repoID))
	seedRepoFact("file-java-1", "file", fmt.Sprintf(`{"repo_id":%q,"relative_path":"src/App.java","language":"java","parsed_file_data":{"lang":"java","imports":[{"full_import_name":"org.apache.logging.log4j.LogManager"}]}}`, repoID))

	// Compare delegated (*factstore.FactStore) vs non-delegated (legacy scope-load)
	// on the exact same live PostgreSQL 18 database to prove identical findings.
	store := factstore.NewFactStore(postgres.SQLDB{DB: database})
	capture := &capturingImpactWriter{inner: replaceSetWriter(database)}
	handler := supplychaincore.SupplyChainImpactHandler{
		FencingTokenIssuer:              supplywinners.PostgresSupplyChainImpactFencingTokenIssuer{DB: postgres.SQLDB{DB: database}},
		FactLoader:                      store,
		AuthorizedEvidenceLoader:        supplyimpact.NewAuthorizedSupplyChainImpactEvidenceLoader(postgres.SQLDB{DB: database}, factstore.AuthorizedImpactFactStoreSeams()),
		RequireAuthorizedEvidenceLoader: true,
		Writer:                          capture,
	}
	repoIntent := reducercontract.Intent{
		IntentID:     "intent:13009-live",
		ScopeID:      repoScope,
		GenerationID: repoGen,
		SourceSystem: "git",
		Domain:       reducercontract.DomainSupplyChainImpact,
		Cause:        "live #13009 scope file delegation parity",
	}
	result, err := handler.Handle(ctx, repoIntent)
	if err != nil {
		t.Fatalf("delegated Handle() error = %v", err)
	}
	if got := result.SubSignals["scope_files_delegated"]; got != 1 {
		t.Fatalf("SubSignals[scope_files_delegated] = %v, want 1", got)
	}
	if got := result.SubSignals["scope_facts"]; got != 2 {
		t.Fatalf("SubSignals[scope_facts] = %v, want 2 (203 file rows must be omitted from load_scope_facts)", got)
	}
	delegatedByCVE := make(map[string]string, len(capture.write.Findings))
	delegatedEvidence := make(map[string]string, len(capture.write.Findings))
	for _, f := range capture.write.Findings {
		delegatedByCVE[f.CVEID] = f.RuntimeReachability
		delegatedEvidence[f.CVEID] = strings.Join(f.EvidenceFactIDs, ",")
	}
	for cveID, wantReach := range map[string]string{
		"CVE-2026-1301": "package_api_import",
		"CVE-2026-1302": "python_parser_import",
	} {
		if delegatedByCVE[cveID] != wantReach {
			t.Fatalf("delegated %s RuntimeReachability = %q, want %q (all=%v)", cveID, delegatedByCVE[cveID], wantReach, delegatedByCVE)
		}
	}

	// Non-delegated baseline on the same corpus loads all 203 file rows in
	// load_scope_facts (scope_facts=205) and must produce identical reachability
	// and evidence fact IDs.
	legacyCapture := &capturingImpactWriter{inner: replaceSetWriter(database)}
	legacyHandler := supplychaincore.SupplyChainImpactHandler{
		FencingTokenIssuer: supplywinners.PostgresSupplyChainImpactFencingTokenIssuer{DB: postgres.SQLDB{DB: database}},
		FactLoader:         nonDelegatingFactLoader{store: store},
		Writer:             legacyCapture,
	}
	legacyRes, err := legacyHandler.Handle(ctx, repoIntent)
	if err != nil {
		t.Fatalf("legacy Handle() error = %v", err)
	}
	if got := legacyRes.SubSignals["scope_files_delegated"]; got != 0 {
		t.Fatalf("legacy SubSignals[scope_files_delegated] = %v, want 0", got)
	}
	if got := legacyRes.SubSignals["scope_facts"]; got != 205 {
		t.Fatalf("legacy SubSignals[scope_facts] = %v, want 205 (2 consumptions + 203 files)", got)
	}
	t.Logf("live #13009 differential (203 files): delegated load_scope_facts=%.4fs (scope_facts=%.0f) vs legacy load_scope_facts=%.4fs (scope_facts=%.0f)",
		result.SubDurations["load_scope_facts"], result.SubSignals["scope_facts"],
		legacyRes.SubDurations["load_scope_facts"], legacyRes.SubSignals["scope_facts"])
	legacyByCVE := make(map[string]string, len(legacyCapture.write.Findings))
	legacyEvidence := make(map[string]string, len(legacyCapture.write.Findings))
	for _, f := range legacyCapture.write.Findings {
		legacyByCVE[f.CVEID] = f.RuntimeReachability
		legacyEvidence[f.CVEID] = strings.Join(f.EvidenceFactIDs, ",")
	}
	if fmt.Sprint(delegatedByCVE) != fmt.Sprint(legacyByCVE) {
		t.Fatalf("delegated vs legacy reachability mismatch: delegated=%v legacy=%v", delegatedByCVE, legacyByCVE)
	}
	if fmt.Sprint(delegatedEvidence) != fmt.Sprint(legacyEvidence) {
		t.Fatalf("delegated vs legacy evidence fact IDs mismatch: delegated=%v legacy=%v", delegatedEvidence, legacyEvidence)
	}

	// Verify JVM reachability through ListActiveJVMReachabilityFacts on the
	// manifest-backed vuln-intel pass with scope_files_delegated=1.
	jvmCapture := &capturingImpactWriter{inner: replaceSetWriter(database)}
	handler.Writer = jvmCapture
	jvmRes, err := handler.Handle(ctx, reducercontract.Intent{
		IntentID:     "intent:13009-jvm",
		ScopeID:      replaceSetLiveScope,
		GenerationID: replaceSetLiveGeneration,
		SourceSystem: "vulnerability_intelligence",
		Domain:       reducercontract.DomainSupplyChainImpact,
		Cause:        "live #13009 jvm reachability parity",
	})
	if err != nil {
		t.Fatalf("jvm Handle() error = %v", err)
	}
	if got := jvmRes.SubSignals["scope_files_delegated"]; got != 1 {
		t.Fatalf("jvm SubSignals[scope_files_delegated] = %v, want 1", got)
	}
	jvmByCVE := make(map[string]string, len(jvmCapture.write.Findings))
	for _, f := range jvmCapture.write.Findings {
		jvmByCVE[f.CVEID] = f.RuntimeReachability
	}
	if jvmByCVE["CVE-2026-1303"] != "jvm_package_api_reachable" {
		t.Fatalf("CVE-2026-1303 RuntimeReachability = %q, want jvm_package_api_reachable (all=%v, manifest=%v, jvm_facts=%v, findings=%+v)",
			jvmByCVE["CVE-2026-1303"], jvmByCVE, jvmRes.SubSignals["manifest_dependency_facts"], jvmRes.SubSignals["jvm_reachability_facts"], jvmCapture.write.Findings)
	}
}

// nonDelegatingFactLoader wraps *factstore.FactStore exposing ListFacts /
// ListFactsByKind / ListActiveSupplyChainImpactFacts / ListActiveRepositoryFacts
// / ListActivePackageManifestDependencyFacts without pythonReachabilityFileFolder
// so the live differential test runs the pre-#13009 scope-file load on the same DB.
type nonDelegatingFactLoader struct{ store *factstore.FactStore }

func (l nonDelegatingFactLoader) ListFacts(ctx context.Context, s, g string) ([]facts.Envelope, error) {
	return l.store.ListFacts(ctx, s, g)
}

func (l nonDelegatingFactLoader) ListFactsByKind(ctx context.Context, s, g string, k []string) ([]facts.Envelope, error) {
	return l.store.ListFactsByKind(ctx, s, g, k)
}

func (l nonDelegatingFactLoader) ListActiveRepositoryFacts(ctx context.Context) ([]facts.Envelope, error) {
	return l.store.ListActiveRepositoryFacts(ctx)
}

func (l nonDelegatingFactLoader) ListActiveSupplyChainImpactFacts(ctx context.Context, f supplychaincore.SupplyChainImpactFactFilter) ([]facts.Envelope, bool, error) {
	return l.store.ListActiveSupplyChainImpactFacts(ctx, f)
}
