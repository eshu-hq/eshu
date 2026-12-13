// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build live_nornicdb_answer_truth

package reverse

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/graph"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"
)

type supplyChainLiveReader struct {
	driver   neo4jdriver.DriverWithContext
	database string
}

func (r supplyChainLiveReader) Run(ctx context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	session := r.driver.NewSession(ctx, neo4jdriver.SessionConfig{AccessMode: neo4jdriver.AccessModeRead, DatabaseName: r.database})
	defer func() { _ = session.Close(ctx) }()
	res, err := session.Run(ctx, cypher, params)
	if err != nil {
		return nil, err
	}
	var rows []map[string]any
	for res.Next(ctx) {
		rows = append(rows, res.Record().AsMap())
	}
	if err := res.Err(); err != nil {
		return nil, err
	}
	return rows, nil
}

func (r supplyChainLiveReader) RunSingle(ctx context.Context, cypher string, params map[string]any) (map[string]any, error) {
	rows, err := r.Run(ctx, cypher, params)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return rows[0], nil
}

func (r supplyChainLiveReader) exec(ctx context.Context, t *testing.T, cypher string, params map[string]any) {
	t.Helper()
	session := r.driver.NewSession(ctx, neo4jdriver.SessionConfig{AccessMode: neo4jdriver.AccessModeWrite, DatabaseName: r.database})
	defer func() { _ = session.Close(ctx) }()
	res, err := session.Run(ctx, cypher, params)
	if err != nil {
		t.Fatalf("exec cypher: %v\n%s", err, cypher)
	}
	if _, err := res.Consume(ctx); err != nil {
		t.Fatalf("consume cypher: %v\n%s", err, cypher)
	}
}

type supplyChainSchemaExec struct {
	driver   neo4jdriver.DriverWithContext
	database string
}

func (e supplyChainSchemaExec) ExecuteCypher(ctx context.Context, stmt graph.CypherStatement) error {
	session := e.driver.NewSession(ctx, neo4jdriver.SessionConfig{AccessMode: neo4jdriver.AccessModeWrite, DatabaseName: e.database})
	defer func() { _ = session.Close(ctx) }()
	res, err := session.Run(ctx, stmt.Cypher, stmt.Parameters)
	if err != nil {
		return err
	}
	_, err = res.Consume(ctx)
	return err
}

func openSupplyChainLiveNeo4j(t *testing.T) (context.Context, supplyChainLiveReader) {
	t.Helper()
	uri := strings.TrimSpace(os.Getenv("ESHU_NEO4J_URI"))
	if uri == "" {
		t.Skip("ESHU_NEO4J_URI is not set")
	}
	database := strings.TrimSpace(os.Getenv("ESHU_LIVE_GRAPH_DATABASE"))
	if database == "" {
		database = "neo4j"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)

	driver, err := neo4jdriver.NewDriverWithContext(uri, neo4jdriver.NoAuth())
	if err != nil {
		t.Fatalf("open neo4j driver: %v", err)
	}
	t.Cleanup(func() { _ = driver.Close(context.Background()) })
	if err := driver.VerifyConnectivity(ctx); err != nil {
		t.Fatalf("verify neo4j connectivity: %v", err)
	}
	if err := graph.EnsureSchemaWithBackendStrict(ctx, supplyChainSchemaExec{driver: driver, database: database}, nil, graph.SchemaBackendNeo4j); err != nil {
		t.Fatalf("apply neo4j schema: %v", err)
	}
	return ctx, supplyChainLiveReader{driver: driver, database: database}
}

// TestLiveSupplyChainTwoTenantIsolationAndRealPackageEdges proves P0-1, P2-3,
// P1-3, and P2-5 on live Neo4j:
//   - A scoped token granted only tenant A on shared package lodash NEVER sees
//     tenant B's SBOMDocument, ContainerImage, or Workload, NEVER sees empty-
//     owner rows, and NEVER has its page starved by 30 earlier-sorting tenant B
//     rows before LIMIT.
//   - Package traversal and ownership admission resolve real written PUBLISHES
//     and PackageVersion->DECLARES_DEPENDENCY->PackageDependency->DEPENDS_ON_PACKAGE
//     edges.
func TestLiveSupplyChainTwoTenantIsolationAndRealPackageEdges(t *testing.T) {
	ctx, reader := openSupplyChainLiveNeo4j(t)
	const prefix = "sc-live-12259:"
	cleanup := func() {
		reader.exec(context.Background(), t, `MATCH (n) WHERE coalesce(n.test_prefix, '') = $p DETACH DELETE n`, map[string]any{"p": prefix})
	}
	cleanup()
	t.Cleanup(cleanup)

	// Seed shared lodash package, Tenant A (sorts late: zzz_tenant_a), and 30
	// Tenant B repos/images/SBOMs/workloads (sort early: aaa_tenant_b_01..30)
	// plus an unowned workload with empty repo_id.
	reader.exec(ctx, t, `
CREATE (p:Package {uid: $pkg_uid, name: 'lodash', normalized_name: 'lodash', ecosystem: 'npm', test_prefix: $p})
CREATE (ra:Repository {id: $repo_a, name: 'tenant-a-app', test_prefix: $p})
CREATE (imgA:ContainerImage {uid: $img_a, digest: 'sha256:aaa111', name: 'tenant-a/app', test_prefix: $p})
CREATE (sbomA:SBOMDocument {id: $sbom_a, document_digest: 'sha256:sbom-a', attachment_status: 'attached', test_prefix: $p})
CREATE (wA:Workload {id: $wl_a, name: 'tenant-a-svc', repo_id: $repo_a, test_prefix: $p})
CREATE (wiA:WorkloadInstance {id: $wi_a, repo_id: $repo_a, environment: 'prod', test_prefix: $p})
CREATE (imgA)-[:BUILT_FROM]->(ra)
CREATE (imgA)-[:CONTAINS_COMPONENT {document_id: $sbom_a}]->(p)
CREATE (imgA)-[:HAS_SBOM]->(sbomA)
CREATE (wiA)-[:RUNS_IMAGE]->(imgA)
CREATE (wiA)-[:INSTANCE_OF]->(wA)

CREATE (wUnowned:Workload {id: $wl_unowned, name: 'unowned-svc', repo_id: '', test_prefix: $p})
CREATE (wiUnowned:WorkloadInstance {id: $wi_unowned, repo_id: '', environment: 'prod', test_prefix: $p})
CREATE (imgUnowned:ContainerImage {uid: $img_unowned, digest: 'sha256:unowned', test_prefix: $p})
CREATE (sbomUnowned:SBOMDocument {id: $sbom_unowned, document_digest: 'sha256:sbom-unowned', test_prefix: $p})
CREATE (imgUnowned)-[:CONTAINS_COMPONENT {document_id: $sbom_unowned}]->(p)
CREATE (imgUnowned)-[:HAS_SBOM]->(sbomUnowned)
CREATE (wiUnowned)-[:RUNS_IMAGE]->(imgUnowned)
CREATE (wiUnowned)-[:INSTANCE_OF]->(wUnowned)
`, map[string]any{
		"p":            prefix,
		"pkg_uid":      prefix + "pkg:npm/lodash",
		"repo_a":       prefix + "repository:zzz_tenant_a",
		"img_a":        prefix + "img:tenant_a",
		"sbom_a":       prefix + "sbom:tenant_a",
		"wl_a":         prefix + "workload:tenant_a",
		"wi_a":         prefix + "wi:tenant_a",
		"wl_unowned":   prefix + "workload:unowned",
		"wi_unowned":   prefix + "wi:unowned",
		"img_unowned":  prefix + "img:unowned",
		"sbom_unowned": prefix + "sbom:unowned",
	})

	for i := 1; i <= 30; i++ {
		tag := fmt.Sprintf("%02d", i)
		reader.exec(ctx, t, `
MATCH (p:Package {uid: $pkg_uid})
CREATE (rb:Repository {id: $repo_b, name: $repo_b_name, test_prefix: $p})
CREATE (imgB:ContainerImage {uid: $img_b, digest: $digest_b, name: $repo_b_name, test_prefix: $p})
CREATE (sbomB:SBOMDocument {id: $sbom_b, document_digest: $sbom_digest_b, attachment_status: 'attached', test_prefix: $p})
CREATE (wB:Workload {id: $wl_b, name: $wl_b_name, repo_id: $repo_b, test_prefix: $p})
CREATE (wiB:WorkloadInstance {id: $wi_b, repo_id: $repo_b, environment: 'prod', test_prefix: $p})
CREATE (imgB)-[:BUILT_FROM]->(rb)
CREATE (imgB)-[:CONTAINS_COMPONENT {document_id: $sbom_b}]->(p)
CREATE (imgB)-[:HAS_SBOM]->(sbomB)
CREATE (wiB)-[:RUNS_IMAGE]->(imgB)
CREATE (wiB)-[:INSTANCE_OF]->(wB)
`, map[string]any{
			"p":             prefix,
			"pkg_uid":       prefix + "pkg:npm/lodash",
			"repo_b":        prefix + "repository:aaa_tenant_b_" + tag,
			"repo_b_name":   "tenant-b-app-" + tag,
			"img_b":         prefix + "img:aaa_tenant_b_" + tag,
			"digest_b":      "sha256:bbb" + tag,
			"sbom_b":        prefix + "sbom:aaa_tenant_b_" + tag,
			"sbom_digest_b": "sha256:sbom-b-" + tag,
			"wl_b":          prefix + "workload:aaa_tenant_b_" + tag,
			"wl_b_name":     "tenant-b-svc-" + tag,
			"wi_b":          prefix + "wi:aaa_tenant_b_" + tag,
		})
	}

	accessA := querycontract.RepositoryAccessFilter{
		AllowedRepositoryIDs: []string{prefix + "repository:zzz_tenant_a"},
	}

	// P0-1 & P2-3: Small limit=5 MUST still return Tenant A's repo, sbom, and
	// workload with Truncated=false and ZERO Tenant B or unowned rows.
	res, err := LoadSupplyChainTraceProvenance(ctx, reader, accessA, "Package", prefix+"pkg:npm/lodash", 5)
	if err != nil {
		t.Fatalf("LoadSupplyChainTraceProvenance(tenant A, lodash): %v", err)
	}
	if res.Truncated {
		t.Fatalf("Tenant A trace was falsely truncated by Tenant B rows: %+v", res)
	}
	if len(res.Paths) != 1 || res.Paths[0]["repo_id"] != prefix+"repository:zzz_tenant_a" {
		t.Fatalf("Tenant A paths = %#v, want solely tenant A repo", res.Paths)
	}
	if len(res.Workloads) != 1 || res.Workloads[0]["workload_id"] != prefix+"workload:tenant_a" {
		t.Fatalf("Tenant A workloads = %#v, want solely tenant A workload", res.Workloads)
	}
	sboms, _ := res.SupplyChainContext["sboms"].([]map[string]any)
	if len(sboms) != 1 || sboms[0]["id"] != prefix+"sbom:tenant_a" {
		t.Fatalf("Tenant A sboms = %#v, want solely tenant A sbom (must never leak tenant B SBOMDocument)", sboms)
	}
	if detail := querycontract.StringVal(sboms[0], "detail"); detail != "sha256:aaa111" {
		t.Fatalf("Tenant A sbom detail (image digest) = %q, want sha256:aaa111", detail)
	}

	// P2-5: AdmittedSupplyChainAnchorKeys admits lodash for Tenant A despite 30
	// earlier-sorting Tenant B owners, and denies an ungranted tenant C.
	admittedA, err := AdmittedSupplyChainAnchorKeys(ctx, reader, accessA, "Package", []string{prefix + "pkg:npm/lodash"})
	if err != nil {
		t.Fatalf("AdmittedSupplyChainAnchorKeys(tenant A): %v", err)
	}
	if _, ok := admittedA[prefix+"pkg:npm/lodash"]; !ok {
		t.Fatalf("expected lodash admitted for tenant A, got %v", admittedA)
	}
	accessC := querycontract.RepositoryAccessFilter{AllowedRepositoryIDs: []string{prefix + "repository:tenant_c"}}
	admittedC, err := AdmittedSupplyChainAnchorKeys(ctx, reader, accessC, "Package", []string{prefix + "pkg:npm/lodash"})
	if err != nil {
		t.Fatalf("AdmittedSupplyChainAnchorKeys(tenant C): %v", err)
	}
	if len(admittedC) != 0 {
		t.Fatalf("ungranted tenant C admitted %v, want empty", admittedC)
	}

	// P1-3: Seed real PUBLISHES and PackageVersion->DECLARES_DEPENDENCY->
	// PackageDependency->DEPENDS_ON_PACKAGE graph and prove both traversal and
	// admission find both publisher and consumer repos.
	reader.exec(ctx, t, `
CREATE (lib:Package {uid: $lib_uid, name: 'core-lib', normalized_name: 'core-lib', ecosystem: 'npm', test_prefix: $p})
CREATE (pubRepo:Repository {id: $pub_repo, name: 'core-lib-repo', test_prefix: $p})
CREATE (pubRepo)-[:PUBLISHES]->(lib)

CREATE (appPkg:Package {uid: $app_uid, name: 'checkout-app', normalized_name: 'checkout-app', ecosystem: 'npm', test_prefix: $p})
CREATE (appVer:PackageVersion {uid: $app_ver, package_id: $app_uid, version: '2.0.0', test_prefix: $p})
CREATE (dep:PackageDependency {uid: $dep_uid, package_id: $app_uid, version_id: $app_ver, dependency_normalized: 'core-lib', test_prefix: $p})
CREATE (consRepo:Repository {id: $cons_repo, name: 'checkout-repo', test_prefix: $p})
CREATE (consRepo)-[:PUBLISHES]->(appPkg)
CREATE (appPkg)-[:HAS_VERSION]->(appVer)
CREATE (appVer)-[:DECLARES_DEPENDENCY]->(dep)
CREATE (dep)-[:DEPENDS_ON_PACKAGE]->(lib)
`, map[string]any{
		"p":         prefix,
		"lib_uid":   prefix + "pkg:npm/core-lib",
		"pub_repo":  prefix + "repository:pub_repo",
		"app_uid":   prefix + "pkg:npm/checkout-app",
		"app_ver":   prefix + "pkgver:npm/checkout-app@2.0.0",
		"dep_uid":   prefix + "pkgdep:checkout-app->core-lib",
		"cons_repo": prefix + "repository:cons_repo",
	})

	accessBoth := querycontract.RepositoryAccessFilter{
		AllowedRepositoryIDs: []string{prefix + "repository:pub_repo", prefix + "repository:cons_repo"},
	}
	pkgTrace, err := LoadSupplyChainTraceProvenance(ctx, reader, accessBoth, "Package", prefix+"pkg:npm/core-lib", 25)
	if err != nil {
		t.Fatalf("LoadSupplyChainTraceProvenance(core-lib): %v", err)
	}
	foundRepos := map[string]bool{}
	for _, path := range pkgTrace.Paths {
		foundRepos[querycontract.StringVal(path, "repo_id")] = true
	}
	if !foundRepos[prefix+"repository:pub_repo"] || !foundRepos[prefix+"repository:cons_repo"] {
		t.Fatalf("core-lib trace paths = %#v, want both pub_repo (PUBLISHES) and cons_repo (DEPENDS_ON_PACKAGE)", pkgTrace.Paths)
	}

	for _, repoID := range []string{prefix + "repository:pub_repo", prefix + "repository:cons_repo"} {
		adm, err := AdmittedSupplyChainAnchorKeys(ctx, reader, querycontract.RepositoryAccessFilter{
			AllowedRepositoryIDs: []string{repoID},
		}, "Package", []string{prefix + "pkg:npm/core-lib"})
		if err != nil {
			t.Fatalf("AdmittedSupplyChainAnchorKeys(%s): %v", repoID, err)
		}
		if _, ok := adm[prefix+"pkg:npm/core-lib"]; !ok {
			t.Fatalf("expected core-lib admitted for %s via real PUBLISHES/PackageDependency edges", repoID)
		}
	}
}

// TestLiveSupplyChainNonStarvationWithHighAdvisoryAndPackageFanout proves P1-3
// and the advisories key fix on live Neo4j:
//   - A ContainerImage with 31 advisories + 1 repo + 1 workload queried at
//     limit=25 MUST NOT have its repo or workload starved by earlier-sorting
//     advisory rows, and exposes related advisories under "advisories".
//   - An SBOMDocument with 30 packages + 1 repo + 1 workload queried at
//     limit=25 MUST NOT have its repo or workload starved by package rows.
func TestLiveSupplyChainNonStarvationWithHighAdvisoryAndPackageFanout(t *testing.T) {
	ctx, reader := openSupplyChainLiveNeo4j(t)
	const prefix = "sc-live-starve-12259:"
	cleanup := func() {
		reader.exec(context.Background(), t, `MATCH (n) WHERE coalesce(n.test_prefix, '') = $p DETACH DELETE n`, map[string]any{"p": prefix})
	}
	cleanup()
	t.Cleanup(cleanup)

	repoID := prefix + "repository:payments"
	imgUID := prefix + "img:payments@sha256:starve"
	sbomID := prefix + "sbom:payments"
	wlID := prefix + "workload:payments"
	wiID := prefix + "wi:payments"

	reader.exec(ctx, t, `
CREATE (r:Repository {id: $repo_id, name: 'payments', test_prefix: $p})
CREATE (img:ContainerImage {uid: $img_uid, digest: 'sha256:starve', name: 'payments/api', test_prefix: $p})
CREATE (sbom:SBOMDocument {id: $sbom_id, document_digest: 'sha256:sbom-starve', attachment_status: 'attached', test_prefix: $p})
CREATE (w:Workload {id: $wl_id, name: 'payments-api', repo_id: $repo_id, test_prefix: $p})
CREATE (wi:WorkloadInstance {id: $wi_id, repo_id: $repo_id, environment: 'prod', test_prefix: $p})
CREATE (img)-[:BUILT_FROM]->(r)
CREATE (img)-[:HAS_SBOM]->(sbom)
CREATE (wi)-[:RUNS_IMAGE]->(img)
CREATE (wi)-[:INSTANCE_OF]->(w)
`, map[string]any{
		"p":       prefix,
		"repo_id": repoID,
		"img_uid": imgUID,
		"sbom_id": sbomID,
		"wl_id":   wlID,
		"wi_id":   wiID,
	})

	for i := 1; i <= 31; i++ {
		advID := fmt.Sprintf("%sadv:CVE-2026-%04d", prefix, i)
		cveID := fmt.Sprintf("CVE-2026-%04d", i)
		reader.exec(ctx, t, `
MATCH (img:ContainerImage {uid: $img_uid})
CREATE (g:AdvisoryGroup {id: $adv_id, cve_id: $cve_id, test_prefix: $p})
CREATE (img)-[:AFFECTED_BY_IMAGE]->(g)
`, map[string]any{
			"p":       prefix,
			"img_uid": imgUID,
			"adv_id":  advID,
			"cve_id":  cveID,
		})
	}

	for i := 1; i <= 30; i++ {
		pkgUID := fmt.Sprintf("%spkg:npm/dep-%02d", prefix, i)
		pkgName := fmt.Sprintf("dep-%02d", i)
		reader.exec(ctx, t, `
MATCH (img:ContainerImage {uid: $img_uid})
CREATE (pkg:Package {uid: $pkg_uid, name: $pkg_name, normalized_name: $pkg_name, ecosystem: 'npm', test_prefix: $p})
CREATE (img)-[:CONTAINS_COMPONENT {document_id: $sbom_id}]->(pkg)
`, map[string]any{
			"p":        prefix,
			"img_uid":  imgUID,
			"sbom_id":  sbomID,
			"pkg_uid":  pkgUID,
			"pkg_name": pkgName,
		})
	}

	grants := []struct {
		name   string
		access querycontract.RepositoryAccessFilter
	}{
		{name: "unscoped", access: querycontract.RepositoryAccessFilter{AllScopes: true}},
		{name: "scoped", access: querycontract.RepositoryAccessFilter{AllowedRepositoryIDs: []string{repoID}}},
	}

	for _, tc := range grants {
		t.Run(tc.name, func(t *testing.T) {
			imgRes, err := LoadSupplyChainTraceProvenance(ctx, reader, tc.access, "ContainerImage", imgUID, 25)
			if err != nil {
				t.Fatalf("LoadSupplyChainTraceProvenance(ContainerImage): %v", err)
			}
			if len(imgRes.Paths) == 0 || imgRes.Paths[0]["repo_id"] != repoID {
				t.Fatalf("ContainerImage paths = %#v, want repo %q (starved by 31 advisories)", imgRes.Paths, repoID)
			}
			if len(imgRes.Workloads) == 0 || imgRes.Workloads[0]["workload_id"] != wlID {
				t.Fatalf("ContainerImage workloads = %#v, want workload %q (starved by 31 advisories)", imgRes.Workloads, wlID)
			}
			if !imgRes.Truncated {
				t.Fatalf("ContainerImage trace with 31 advisories at limit=25 expected Truncated=true")
			}
			if _, wrongKey := imgRes.SupplyChainContext["advisorys"]; wrongKey {
				t.Fatalf("ContainerImage context used misspelled key 'advisorys': %#v", imgRes.SupplyChainContext)
			}
			advisories, _ := imgRes.SupplyChainContext["advisories"].([]map[string]any)
			if len(advisories) == 0 {
				t.Fatalf("ContainerImage context missing 'advisories': %#v", imgRes.SupplyChainContext)
			}

			sbomRes, err := LoadSupplyChainTraceProvenance(ctx, reader, tc.access, "SBOMDocument", sbomID, 25)
			if err != nil {
				t.Fatalf("LoadSupplyChainTraceProvenance(SBOMDocument): %v", err)
			}
			if len(sbomRes.Paths) == 0 || sbomRes.Paths[0]["repo_id"] != repoID {
				t.Fatalf("SBOMDocument paths = %#v, want repo %q (starved by 30 packages)", sbomRes.Paths, repoID)
			}
			if len(sbomRes.Workloads) == 0 || sbomRes.Workloads[0]["workload_id"] != wlID {
				t.Fatalf("SBOMDocument workloads = %#v, want workload %q (starved by 30 packages)", sbomRes.Workloads, wlID)
			}
			if !sbomRes.Truncated {
				t.Fatalf("SBOMDocument trace with 30 packages at limit=25 expected Truncated=true")
			}
			pkgs, _ := sbomRes.SupplyChainContext["packages"].([]map[string]any)
			if len(pkgs) == 0 {
				t.Fatalf("SBOMDocument context missing 'packages': %#v", sbomRes.SupplyChainContext)
			}
		})
	}
}

// TestLiveSupplyChainHighImageFanoutPerRepoDoesNotStarveOtherReposOrWorkloads
// proves two non-starvation invariants on live Neo4j:
//  1. A Package present in 40 distinct ContainerImages built from repo-a plus
//     1 image built from repo-z running a workload MUST collapse per (kind, id)
//     before branch LIMIT so at limit=25 BOTH repo-a and repo-z are returned
//     AND workloads == 1 (for both scoped and unscoped callers).
//  2. A Package present across 30 distinct repos (> limit=25) plus 1 running
//     workload MUST still return the workload because each kind receives its
//     own per-kind quota.
func TestLiveSupplyChainHighImageFanoutPerRepoDoesNotStarveOtherReposOrWorkloads(t *testing.T) {
	ctx, reader := openSupplyChainLiveNeo4j(t)
	const prefix = "sc-live-repofanout-12259:"
	cleanup := func() {
		reader.exec(context.Background(), t, `MATCH (n) WHERE coalesce(n.test_prefix, '') = $p DETACH DELETE n`, map[string]any{"p": prefix})
	}
	cleanup()
	t.Cleanup(cleanup)

	pkgUID := prefix + "pkg:npm/shared-core"
	repoA := prefix + "repository:repo-a"
	repoZ := prefix + "repository:repo-z"
	wlZ := prefix + "workload:wl-z"
	wiZ := prefix + "wi:wl-z"
	imgZ := prefix + "img:repo-z@sha256:zzz"

	reader.exec(ctx, t, `
CREATE (p:Package {uid: $pkg_uid, name: 'shared-core', normalized_name: 'shared-core', ecosystem: 'npm', test_prefix: $p})
CREATE (ra:Repository {id: $repo_a, name: 'repo-a', test_prefix: $p})
CREATE (rz:Repository {id: $repo_z, name: 'repo-z', test_prefix: $p})
CREATE (imgZ:ContainerImage {uid: $img_z, digest: 'sha256:zzz', name: 'repo-z/app', test_prefix: $p})
CREATE (wZ:Workload {id: $wl_z, name: 'repo-z-svc', repo_id: $repo_z, test_prefix: $p})
CREATE (wiZ:WorkloadInstance {id: $wi_z, repo_id: $repo_z, environment: 'prod', test_prefix: $p})
CREATE (imgZ)-[:BUILT_FROM]->(rz)
CREATE (imgZ)-[:CONTAINS_COMPONENT]->(p)
CREATE (wiZ)-[:RUNS_IMAGE]->(imgZ)
CREATE (wiZ)-[:INSTANCE_OF]->(wZ)
`, map[string]any{
		"p":       prefix,
		"pkg_uid": pkgUID,
		"repo_a":  repoA,
		"repo_z":  repoZ,
		"img_z":   imgZ,
		"wl_z":    wlZ,
		"wi_z":    wiZ,
	})

	// Seed 40 distinct ContainerImages built from repo-a, all containing pkgUID.
	reader.exec(ctx, t, `
MATCH (p:Package {uid: $pkg_uid}), (ra:Repository {id: $repo_a})
UNWIND range(1, 40) AS i
CREATE (img:ContainerImage {
  uid: $p + 'img:repo-a-' + toString(i),
  digest: 'sha256:aaa' + toString(i),
  name: 'repo-a/app',
  test_prefix: $p
})
CREATE (img)-[:BUILT_FROM]->(ra)
CREATE (img)-[:CONTAINS_COMPONENT]->(p)
`, map[string]any{
		"p":       prefix,
		"pkg_uid": pkgUID,
		"repo_a":  repoA,
	})

	// Also seed a second package with 30 distinct repos (> limit=25) + 1 workload
	// to prove >limit distinct repos cannot starve workload rows.
	manyPkgUID := prefix + "pkg:npm/many-repos"
	manyWL := prefix + "workload:many-wl-01"
	manyWI := prefix + "wi:many-wl-01"
	manyRepoIDs := make([]string, 0, 30)
	for i := 1; i <= 30; i++ {
		manyRepoIDs = append(manyRepoIDs, fmt.Sprintf("%srepository:many-%02d", prefix, i))
	}
	reader.exec(ctx, t, `
CREATE (p:Package {uid: $pkg_uid, name: 'many-repos', normalized_name: 'many-repos', ecosystem: 'npm', test_prefix: $p})
WITH p
UNWIND $repo_ids AS rid
CREATE (r:Repository {id: rid, name: rid, test_prefix: $p})
CREATE (img:ContainerImage {uid: rid + ':img', digest: 'sha256:' + rid, name: rid, test_prefix: $p})
CREATE (img)-[:BUILT_FROM]->(r)
CREATE (img)-[:CONTAINS_COMPONENT]->(p)
`, map[string]any{
		"p":        prefix,
		"pkg_uid":  manyPkgUID,
		"repo_ids": manyRepoIDs,
	})
	reader.exec(ctx, t, `
MATCH (img:ContainerImage {uid: $img_uid})
CREATE (w:Workload {id: $wl_id, name: 'many-svc', repo_id: $repo_id, test_prefix: $p})
CREATE (wi:WorkloadInstance {id: $wi_id, repo_id: $repo_id, environment: 'prod', test_prefix: $p})
CREATE (wi)-[:RUNS_IMAGE]->(img)
CREATE (wi)-[:INSTANCE_OF]->(w)
`, map[string]any{
		"p":       prefix,
		"img_uid": manyRepoIDs[0] + ":img",
		"repo_id": manyRepoIDs[0],
		"wl_id":   manyWL,
		"wi_id":   manyWI,
	})

	grants := []struct {
		name       string
		access     querycontract.RepositoryAccessFilter
		manyAccess querycontract.RepositoryAccessFilter
	}{
		{
			name:       "unscoped",
			access:     querycontract.RepositoryAccessFilter{AllScopes: true},
			manyAccess: querycontract.RepositoryAccessFilter{AllScopes: true},
		},
		{
			name:       "scoped",
			access:     querycontract.RepositoryAccessFilter{AllowedRepositoryIDs: []string{repoA, repoZ}},
			manyAccess: querycontract.RepositoryAccessFilter{AllowedRepositoryIDs: manyRepoIDs},
		},
	}

	for _, tc := range grants {
		t.Run(tc.name, func(t *testing.T) {
			res, err := LoadSupplyChainTraceProvenance(ctx, reader, tc.access, "Package", pkgUID, 25)
			if err != nil {
				t.Fatalf("LoadSupplyChainTraceProvenance(40-image fanout): %v", err)
			}
			foundRepos := map[string]bool{}
			for _, path := range res.Paths {
				foundRepos[querycontract.StringVal(path, "repo_id")] = true
			}
			if !foundRepos[repoA] || !foundRepos[repoZ] {
				t.Fatalf("paths = %#v, want BOTH %q and %q (40 images on repo-a starved repo-z)", res.Paths, repoA, repoZ)
			}
			if len(res.Workloads) != 1 || res.Workloads[0]["workload_id"] != wlZ {
				t.Fatalf("workloads = %#v, want 1 workload %q (40 images on repo-a starved workload)", res.Workloads, wlZ)
			}
			if res.Truncated {
				t.Fatalf("expected Truncated=false after collapsing 40 repo-a images to 1 row: %+v", res)
			}

			manyRes, err := LoadSupplyChainTraceProvenance(ctx, reader, tc.manyAccess, "Package", manyPkgUID, 25)
			if err != nil {
				t.Fatalf("LoadSupplyChainTraceProvenance(30 distinct repos): %v", err)
			}
			if len(manyRes.Paths) != 25 {
				t.Fatalf("30-repo paths len = %d, want 25", len(manyRes.Paths))
			}
			if len(manyRes.Workloads) != 1 || manyRes.Workloads[0]["workload_id"] != manyWL {
				t.Fatalf("30-repo workloads = %#v, want 1 workload %q (>limit distinct repos starved workload)", manyRes.Workloads, manyWL)
			}
			if !manyRes.Truncated {
				t.Fatalf("30-repo trace at limit=25 expected Truncated=true")
			}
		})
	}
}

// TestLiveSupplyChainWorkloadAllEnvironmentsPreserved proves that collapsing
// per (kind, id) for per-entity quotas preserves every distinct workload
// environment (dev, staging, prod) instead of collapsing them via min(extra).
func TestLiveSupplyChainWorkloadAllEnvironmentsPreserved(t *testing.T) {
	ctx, reader := openSupplyChainLiveNeo4j(t)
	const prefix = "sc-live-envs-12259:"
	cleanup := func() {
		reader.exec(context.Background(), t, `MATCH (n) WHERE coalesce(n.test_prefix, '') = $p DETACH DELETE n`, map[string]any{"p": prefix})
	}
	cleanup()
	t.Cleanup(cleanup)

	repoID := prefix + "repository:checkout"
	imgUID := prefix + "img:checkout@sha256:envs"
	wlID := prefix + "workload:checkout-api"

	reader.exec(ctx, t, `
CREATE (r:Repository {id: $repo_id, name: 'checkout', test_prefix: $p})
CREATE (img:ContainerImage {uid: $img_uid, digest: 'sha256:envs', name: 'checkout/api', test_prefix: $p})
CREATE (w:Workload {id: $wl_id, name: 'checkout-api', repo_id: $repo_id, test_prefix: $p})
CREATE (img)-[:BUILT_FROM]->(r)
WITH img, w
UNWIND ['dev', 'staging', 'prod'] AS env
CREATE (wi:WorkloadInstance {id: $p + 'wi:' + env, repo_id: $repo_id, environment: env, test_prefix: $p})
CREATE (wi)-[:RUNS_IMAGE]->(img)
CREATE (wi)-[:INSTANCE_OF]->(w)
`, map[string]any{
		"p":       prefix,
		"repo_id": repoID,
		"img_uid": imgUID,
		"wl_id":   wlID,
	})

	grants := []struct {
		name   string
		access querycontract.RepositoryAccessFilter
	}{
		{name: "unscoped", access: querycontract.RepositoryAccessFilter{AllScopes: true}},
		{name: "scoped", access: querycontract.RepositoryAccessFilter{AllowedRepositoryIDs: []string{repoID}}},
	}

	for _, tc := range grants {
		t.Run(tc.name, func(t *testing.T) {
			// Limit=2 proves that 1 distinct workload across 3 environments
			// returns all 3 environments without tripping per-entity truncation.
			res, err := LoadSupplyChainTraceProvenance(ctx, reader, tc.access, "ContainerImage", imgUID, 2)
			if err != nil {
				t.Fatalf("LoadSupplyChainTraceProvenance(ContainerImage): %v", err)
			}
			if res.Truncated {
				t.Fatalf("expected Truncated=false for 1 workload across 3 environments at limit=2: %+v", res)
			}
			gotEnvs := make([]string, 0, len(res.Workloads))
			for _, w := range res.Workloads {
				if querycontract.StringVal(w, "workload_id") != wlID {
					t.Fatalf("unexpected workload_id %q in %#v", querycontract.StringVal(w, "workload_id"), res.Workloads)
				}
				gotEnvs = append(gotEnvs, querycontract.StringVal(w, "environment"))
			}
			wantEnvs := []string{"dev", "prod", "staging"}
			if strings.Join(gotEnvs, ",") != strings.Join(wantEnvs, ",") {
				t.Fatalf("workload environments = %v, want %v (full workloads: %#v)", gotEnvs, wantEnvs, res.Workloads)
			}
		})
	}
}
