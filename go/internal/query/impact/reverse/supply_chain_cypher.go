// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reverse

import (
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

func repoGrantWhere(alias string, access querycontract.RepositoryAccessFilter) string {
	if !access.Scoped() {
		return ""
	}
	return "\n  WHERE " + access.GraphConditionOnProperty(alias, "id")
}

func repoGrantAnd(alias, prop string, access querycontract.RepositoryAccessFilter) string {
	if !access.Scoped() {
		return ""
	}
	return "\n    AND " + access.GraphConditionOnProperty(alias, prop)
}

func imageOwnerWithWhere(keepVars, imgAlias, extraOwnerExpr string, access querycontract.RepositoryAccessFilter) string {
	if !access.Scoped() {
		return ""
	}
	return fmt.Sprintf(`
  WITH %s,
    [x IN ([%s, coalesce(%s.repo_id, '')] +
      [(%s)-[:BUILT_FROM]->(ownerRepo:Repository) | ownerRepo.id] +
      [(%s)<-[:PRODUCES_IMAGE]-(:CIRun)<-[:RUNS_PIPELINE]-(ownerRepo:Repository) | ownerRepo.id] +
      [(%s)<-[:RUNS_IMAGE]-(ownerWI:WorkloadInstance) | coalesce(ownerWI.repo_id, '')])
     WHERE x <> '' AND (x IN $allowed_repository_ids OR x IN $allowed_scope_ids)][0] AS owner_repo_id
  WHERE owner_repo_id IS NOT NULL`, keepVars, extraOwnerExpr, imgAlias, imgAlias, imgAlias, imgAlias)
}

func workloadOwnerWithWhere(keepVars, wAlias, wiAlias string, access querycontract.RepositoryAccessFilter) string {
	if !access.Scoped() {
		return ""
	}
	direct := fmt.Sprintf("coalesce(%s.repo_id, '')", wAlias)
	if wiAlias != "" {
		direct = fmt.Sprintf("coalesce(%s.repo_id, ''), coalesce(%s.repo_id, '')", wAlias, wiAlias)
	}
	return fmt.Sprintf(`
  WITH %s,
    [x IN ([%s] +
      [(%s)<-[:DEFINES]-(ownerRepo:Repository) | ownerRepo.id])
     WHERE x <> '' AND (x IN $allowed_repository_ids OR x IN $allowed_scope_ids)][0] AS owner_repo_id
  WHERE owner_repo_id IS NOT NULL`, keepVars, direct, wAlias)
}

func alertOwnerWithWhere(keepVars, aAlias string, access querycontract.RepositoryAccessFilter) string {
	if !access.Scoped() {
		return ""
	}
	return fmt.Sprintf(`
  WITH %s,
    [x IN ([coalesce(%s.repository_id, '')] +
      [(%s)-[:FLAGS_REPOSITORY]->(ownerRepo:Repository) | ownerRepo.id])
     WHERE x <> '' AND (x IN $allowed_repository_ids OR x IN $allowed_scope_ids)][0] AS owner_repo_id
  WHERE owner_repo_id IS NOT NULL`, keepVars, aAlias, aAlias)
}

func buildContainerImageOwnerCypher(access querycontract.RepositoryAccessFilter) string {
	repoWhere := repoGrantWhere("r", access)
	wiAnd := repoGrantAnd("wi", "repo_id", access)
	return `UNWIND $uids AS u
MATCH (img:ContainerImage {uid: u})
CALL {
  WITH img
  MATCH (img)-[:BUILT_FROM]->(r:Repository)` + repoWhere + `
  RETURN r.id AS repo_id
  UNION
  WITH img
  MATCH (img)<-[:PRODUCES_IMAGE]-(:CIRun)<-[:RUNS_PIPELINE]-(r:Repository)` + repoWhere + `
  RETURN r.id AS repo_id
  UNION
  WITH img
  MATCH (img)<-[:RUNS_IMAGE]-(wi:WorkloadInstance)
  WHERE coalesce(wi.repo_id, '') <> ''` + wiAnd + `
  RETURN wi.repo_id AS repo_id
}
RETURN DISTINCT coalesce(img.uid, img.id, '') AS uid, repo_id
ORDER BY uid, repo_id
LIMIT $row_limit`
}

func buildPackageOwnerCypher(access querycontract.RepositoryAccessFilter) string {
	repoWhere := repoGrantWhere("r", access)
	wiAnd := repoGrantAnd("wi", "repo_id", access)
	return `UNWIND $keys AS k
MATCH (p:Package {uid: k})
CALL {
  WITH p
  MATCH (p)<-[:CONTAINS_COMPONENT]-(img:ContainerImage)-[:BUILT_FROM]->(r:Repository)` + repoWhere + `
  RETURN r.id AS repo_id
  UNION
  WITH p
  MATCH (p)<-[:CONTAINS_COMPONENT]-(img:ContainerImage)<-[:PRODUCES_IMAGE]-(:CIRun)<-[:RUNS_PIPELINE]-(r:Repository)` + repoWhere + `
  RETURN r.id AS repo_id
  UNION
  WITH p
  MATCH (p)<-[:CONTAINS_COMPONENT]-(img:ContainerImage)<-[:RUNS_IMAGE]-(wi:WorkloadInstance)
  WHERE coalesce(wi.repo_id, '') <> ''` + wiAnd + `
  RETURN wi.repo_id AS repo_id
  UNION
  WITH p
  MATCH (p)<-[:PUBLISHES]-(r:Repository)` + repoWhere + `
  RETURN r.id AS repo_id
  UNION
  WITH p
  MATCH (p)-[:HAS_VERSION]->(:PackageVersion)<-[:PUBLISHES]-(r:Repository)` + repoWhere + `
  RETURN r.id AS repo_id
  UNION
  WITH p
  MATCH (p)<-[:DEPENDS_ON_PACKAGE]-(:PackageDependency)<-[:DECLARES_DEPENDENCY]-(:PackageVersion)<-[:HAS_VERSION]-(:Package)<-[:PUBLISHES]-(r:Repository)` + repoWhere + `
  RETURN r.id AS repo_id
  UNION
  WITH p
  MATCH (p)<-[:DEPENDS_ON_PACKAGE]-(:PackageDependency)<-[:DECLARES_DEPENDENCY]-(:PackageVersion)<-[:PUBLISHES]-(r:Repository)` + repoWhere + `
  RETURN r.id AS repo_id
}
RETURN DISTINCT coalesce(p.uid, p.id, '') AS anchor_key, repo_id
ORDER BY anchor_key, repo_id
LIMIT $row_limit`
}

func buildSBOMDocumentOwnerCypher(access querycontract.RepositoryAccessFilter) string {
	repoWhere := repoGrantWhere("r", access)
	wiAnd := repoGrantAnd("wi", "repo_id", access)
	return `UNWIND $keys AS k
MATCH (d:SBOMDocument {id: k})
CALL {
  WITH d
  MATCH (d)<-[:HAS_SBOM]-(img:ContainerImage)-[:BUILT_FROM]->(r:Repository)` + repoWhere + `
  RETURN r.id AS repo_id
  UNION
  WITH d
  MATCH (d)<-[:HAS_SBOM]-(img:ContainerImage)<-[:PRODUCES_IMAGE]-(:CIRun)<-[:RUNS_PIPELINE]-(r:Repository)` + repoWhere + `
  RETURN r.id AS repo_id
  UNION
  WITH d
  MATCH (d)<-[:HAS_SBOM]-(img:ContainerImage)<-[:RUNS_IMAGE]-(wi:WorkloadInstance)
  WHERE coalesce(wi.repo_id, '') <> ''` + wiAnd + `
  RETURN wi.repo_id AS repo_id
}
RETURN DISTINCT d.id AS anchor_key, repo_id
ORDER BY anchor_key, repo_id
LIMIT $row_limit`
}

func buildAdvisoryGroupOwnerCypher(access querycontract.RepositoryAccessFilter) string {
	repoWhere := repoGrantWhere("r", access)
	wAnd := repoGrantAnd("w", "repo_id", access)
	wiAnd := repoGrantAnd("wi", "repo_id", access)
	return `UNWIND $keys AS k
MATCH (g:AdvisoryGroup {id: k})
CALL {
  WITH g
  MATCH (g)<-[:AFFECTED_BY]-(r:Repository)` + repoWhere + `
  RETURN r.id AS repo_id
  UNION
  WITH g
  MATCH (g)<-[:REFERENCES_ADVISORY]-(:SecurityAlert)-[:FLAGS_REPOSITORY]->(r:Repository)` + repoWhere + `
  RETURN r.id AS repo_id
  UNION
  WITH g
  MATCH (g)<-[:AFFECTED_BY_IMAGE]-(img:ContainerImage)-[:BUILT_FROM]->(r:Repository)` + repoWhere + `
  RETURN r.id AS repo_id
  UNION
  WITH g
  MATCH (g)<-[:AFFECTED_BY_IMAGE]-(img:ContainerImage)<-[:PRODUCES_IMAGE]-(:CIRun)<-[:RUNS_PIPELINE]-(r:Repository)` + repoWhere + `
  RETURN r.id AS repo_id
  UNION
  WITH g
  MATCH (g)<-[:AFFECTED_BY_IMAGE]-(img:ContainerImage)<-[:RUNS_IMAGE]-(wi:WorkloadInstance)
  WHERE coalesce(wi.repo_id, '') <> ''` + wiAnd + `
  RETURN wi.repo_id AS repo_id
  UNION
  WITH g
  MATCH (g)<-[:AFFECTED_BY_WORKLOAD]-(w:Workload)
  WHERE coalesce(w.repo_id, '') <> ''` + wAnd + `
  RETURN w.repo_id AS repo_id
  UNION
  WITH g
  MATCH (g)<-[:AFFECTED_BY_WORKLOAD]-(:Workload)<-[:DEFINES]-(r:Repository)` + repoWhere + `
  RETURN r.id AS repo_id
}
RETURN DISTINCT g.id AS anchor_key, repo_id
ORDER BY anchor_key, repo_id
LIMIT $row_limit`
}

const (
	supplyTraceBranchTail = `
  WITH kind, id,
       min(name) AS name,
       coalesce(min(CASE WHEN repo_id <> '' THEN repo_id END), '') AS repo_id,
       min(rel_type) AS rel_type,
       min(depth) AS depth,
       [x IN collect(DISTINCT extra) WHERE x <> ''] AS extras
  ORDER BY depth ASC, id ASC
  LIMIT $limit
  RETURN kind, id, name, repo_id, rel_type, depth, extras`

	supplyTraceOuterTail = `
WITH kind, id, name, repo_id, rel_type, depth, extras
ORDER BY depth ASC, rel_type ASC, CASE WHEN repo_id = '' THEN 1 ELSE 0 END ASC, repo_id ASC, name ASC, id ASC
WITH kind, id,
     collect({name: name, repo_id: repo_id, rel_type: rel_type, depth: depth})[0] AS best,
     reduce(acc = [], xs IN collect(extras) | acc + xs) AS all_extras
WITH kind, id, best.name AS name, best.repo_id AS repo_id, best.rel_type AS rel_type, best.depth AS depth, all_extras
UNWIND CASE WHEN size(all_extras) = 0 THEN [null] ELSE all_extras END AS ex
WITH kind, id, name, repo_id, rel_type, depth, ex
ORDER BY kind ASC, id ASC, ex ASC
WITH kind, id, name, repo_id, rel_type, depth,
     [x IN collect(DISTINCT ex) WHERE x IS NOT NULL AND x <> ''] AS extras
ORDER BY CASE kind WHEN 'repo' THEN 0 WHEN 'workload' THEN 1 ELSE 2 END, kind ASC, depth ASC, id ASC
WITH kind, collect({id: id, name: name, repo_id: repo_id, rel_type: rel_type, depth: depth, extras: extras})[0..$limit] AS rows
UNWIND rows AS trace_item
RETURN kind, trace_item.id AS id, trace_item.name AS name, trace_item.repo_id AS repo_id, trace_item.rel_type AS rel_type, trace_item.depth AS depth, trace_item.extras AS extras
ORDER BY CASE kind WHEN 'repo' THEN 0 WHEN 'workload' THEN 1 ELSE 2 END, kind ASC, depth ASC, id ASC`
)

func buildContainerImageSupplyTraceCypher(access querycontract.RepositoryAccessFilter) string {
	repoWhere := repoGrantWhere("r", access)
	wRepoExpr := "coalesce(w.repo_id, wi.repo_id, '')"
	sbomRepoExpr, attRepoExpr, advRepoExpr := "''", "''", "''"
	if access.Scoped() {
		wRepoExpr = "owner_repo_id"
		sbomRepoExpr = "owner_repo_id"
		attRepoExpr = "owner_repo_id"
		advRepoExpr = "owner_repo_id"
	}
	return `MATCH (img:ContainerImage {uid: $anchor})
CALL {
  WITH img
  MATCH (img)-[:BUILT_FROM]->(r:Repository)` + repoWhere + `
  WITH 'repo' AS kind, r.id AS id, coalesce(r.name, r.id, '') AS name, r.id AS repo_id, 'BUILT_FROM' AS rel_type, 1 AS depth, '' AS extra` + supplyTraceBranchTail + `
  UNION
  WITH img
  MATCH (img)<-[:PRODUCES_IMAGE]-(run:CIRun)<-[:RUNS_PIPELINE]-(r:Repository)` + repoWhere + `
  WITH 'repo' AS kind, r.id AS id, coalesce(r.name, r.id, '') AS name, r.id AS repo_id, 'PRODUCES_IMAGE<-RUNS_PIPELINE' AS rel_type, 2 AS depth, coalesce(run.id, '') AS extra` + supplyTraceBranchTail + `
  UNION
  WITH img
  MATCH (img)<-[:RUNS_IMAGE]-(wi:WorkloadInstance)-[:INSTANCE_OF]->(w:Workload)` + workloadOwnerWithWhere("wi, w", "w", "wi", access) + `
  WITH 'workload' AS kind, w.id AS id, coalesce(w.name, w.id, '') AS name, ` + wRepoExpr + ` AS repo_id, 'RUNS_IMAGE' AS rel_type, 1 AS depth, coalesce(wi.environment, '') AS extra` + supplyTraceBranchTail + `
  UNION
  WITH img
  MATCH (img)-[:HAS_SBOM]->(d:SBOMDocument)` + imageOwnerWithWhere("img, d", "img", "coalesce(d.repo_id, '')", access) + `
  WITH 'sbom' AS kind, d.id AS id, coalesce(d.document_digest, d.id, '') AS name, ` + sbomRepoExpr + ` AS repo_id, 'HAS_SBOM' AS rel_type, 1 AS depth, coalesce(d.attachment_status, '') AS extra` + supplyTraceBranchTail + `
  UNION
  WITH img
  MATCH (img)-[:HAS_ATTESTATION]->(a:Attestation)` + imageOwnerWithWhere("img, a", "img", "coalesce(a.repo_id, '')", access) + `
  WITH 'attestation' AS kind, a.id AS id, coalesce(a.predicate_type, a.id, '') AS name, ` + attRepoExpr + ` AS repo_id, 'HAS_ATTESTATION' AS rel_type, 1 AS depth, coalesce(a.verification_status, '') AS extra` + supplyTraceBranchTail + `
  UNION
  WITH img
  MATCH (img)-[:AFFECTED_BY_IMAGE]->(g:AdvisoryGroup)` + imageOwnerWithWhere("img, g", "img", "''", access) + `
  WITH 'advisory' AS kind, g.id AS id, coalesce(g.cve_id, g.id, '') AS name, ` + advRepoExpr + ` AS repo_id, 'AFFECTED_BY_IMAGE' AS rel_type, 1 AS depth, '' AS extra` + supplyTraceBranchTail + `
}` + supplyTraceOuterTail
}

func buildSBOMDocumentSupplyTraceCypher(access querycontract.RepositoryAccessFilter) string {
	repoWhere := repoGrantWhere("r", access)
	wRepoExpr := "coalesce(w.repo_id, wi.repo_id, '')"
	pkgRepoExpr := "''"
	if access.Scoped() {
		wRepoExpr = "owner_repo_id"
		pkgRepoExpr = "owner_repo_id"
	}
	return `MATCH (d:SBOMDocument {id: $anchor})
CALL {
  WITH d
  MATCH (d)<-[:HAS_SBOM]-(img:ContainerImage)-[:BUILT_FROM]->(r:Repository)` + repoWhere + `
  WITH 'repo' AS kind, r.id AS id, coalesce(r.name, r.id, '') AS name, r.id AS repo_id, 'HAS_SBOM<-BUILT_FROM' AS rel_type, 2 AS depth, coalesce(img.digest, img.uid, '') AS extra` + supplyTraceBranchTail + `
  UNION
  WITH d
  MATCH (d)<-[:HAS_SBOM]-(img:ContainerImage)<-[:PRODUCES_IMAGE]-(:CIRun)<-[:RUNS_PIPELINE]-(r:Repository)` + repoWhere + `
  WITH 'repo' AS kind, r.id AS id, coalesce(r.name, r.id, '') AS name, r.id AS repo_id, 'HAS_SBOM<-PRODUCES_IMAGE<-RUNS_PIPELINE' AS rel_type, 3 AS depth, coalesce(img.digest, img.uid, '') AS extra` + supplyTraceBranchTail + `
  UNION
  WITH d
  MATCH (d)<-[:HAS_SBOM]-(img:ContainerImage)<-[:RUNS_IMAGE]-(wi:WorkloadInstance)-[:INSTANCE_OF]->(w:Workload)` + workloadOwnerWithWhere("wi, w", "w", "wi", access) + `
  WITH 'workload' AS kind, w.id AS id, coalesce(w.name, w.id, '') AS name, ` + wRepoExpr + ` AS repo_id, 'HAS_SBOM<-RUNS_IMAGE' AS rel_type, 2 AS depth, coalesce(wi.environment, '') AS extra` + supplyTraceBranchTail + `
  UNION
  WITH d
  MATCH (d)<-[:HAS_SBOM]-(img:ContainerImage)-[:CONTAINS_COMPONENT {document_id: d.id}]->(p:Package)` + imageOwnerWithWhere("d, img, p", "img", "coalesce(d.repo_id, '')", access) + `
  WITH 'package' AS kind, coalesce(p.uid, p.id, '') AS id, coalesce(p.name, p.uid, '') AS name, ` + pkgRepoExpr + ` AS repo_id, 'CONTAINS_COMPONENT' AS rel_type, 2 AS depth, coalesce(p.ecosystem, '') AS extra` + supplyTraceBranchTail + `
}` + supplyTraceOuterTail
}

func buildPackageSupplyTraceCypher(access querycontract.RepositoryAccessFilter) string {
	repoWhere := repoGrantWhere("r", access)
	wRepoExpr := "coalesce(w.repo_id, wi.repo_id, '')"
	sbomRepoExpr := "''"
	if access.Scoped() {
		wRepoExpr = "owner_repo_id"
		sbomRepoExpr = "owner_repo_id"
	}
	return `MATCH (p:Package {uid: $anchor})
CALL {
  WITH p
  MATCH (p)<-[:CONTAINS_COMPONENT]-(img:ContainerImage)-[:BUILT_FROM]->(r:Repository)` + repoWhere + `
  WITH 'repo' AS kind, r.id AS id, coalesce(r.name, r.id, '') AS name, r.id AS repo_id, 'CONTAINS_COMPONENT<-BUILT_FROM' AS rel_type, 2 AS depth, coalesce(img.digest, img.uid, '') AS extra` + supplyTraceBranchTail + `
  UNION
  WITH p
  MATCH (p)<-[:CONTAINS_COMPONENT]-(img:ContainerImage)<-[:PRODUCES_IMAGE]-(:CIRun)<-[:RUNS_PIPELINE]-(r:Repository)` + repoWhere + `
  WITH 'repo' AS kind, r.id AS id, coalesce(r.name, r.id, '') AS name, r.id AS repo_id, 'CONTAINS_COMPONENT<-PRODUCES_IMAGE<-RUNS_PIPELINE' AS rel_type, 3 AS depth, coalesce(img.digest, img.uid, '') AS extra` + supplyTraceBranchTail + `
  UNION
  WITH p
  MATCH (p)<-[:PUBLISHES]-(r:Repository)` + repoWhere + `
  WITH 'repo' AS kind, r.id AS id, coalesce(r.name, r.id, '') AS name, r.id AS repo_id, 'PUBLISHES' AS rel_type, 1 AS depth, '' AS extra` + supplyTraceBranchTail + `
  UNION
  WITH p
  MATCH (p)-[:HAS_VERSION]->(v:PackageVersion)<-[:PUBLISHES]-(r:Repository)` + repoWhere + `
  WITH 'repo' AS kind, r.id AS id, coalesce(r.name, r.id, '') AS name, r.id AS repo_id, 'HAS_VERSION<-PUBLISHES' AS rel_type, 2 AS depth, coalesce(v.version, v.uid, '') AS extra` + supplyTraceBranchTail + `
  UNION
  WITH p
  MATCH (p)<-[:DEPENDS_ON_PACKAGE]-(d:PackageDependency)<-[:DECLARES_DEPENDENCY]-(v:PackageVersion)<-[:HAS_VERSION]-(src:Package)<-[:PUBLISHES]-(r:Repository)` + repoWhere + `
  WITH 'repo' AS kind, r.id AS id, coalesce(r.name, r.id, '') AS name, r.id AS repo_id, 'DEPENDS_ON_PACKAGE<-DECLARES_DEPENDENCY<-PUBLISHES' AS rel_type, 3 AS depth, coalesce(src.uid, src.name, '') AS extra` + supplyTraceBranchTail + `
  UNION
  WITH p
  MATCH (p)<-[:DEPENDS_ON_PACKAGE]-(d:PackageDependency)<-[:DECLARES_DEPENDENCY]-(v:PackageVersion)<-[:PUBLISHES]-(r:Repository)` + repoWhere + `
  WITH 'repo' AS kind, r.id AS id, coalesce(r.name, r.id, '') AS name, r.id AS repo_id, 'DEPENDS_ON_PACKAGE<-DECLARES_DEPENDENCY<-PUBLISHES' AS rel_type, 2 AS depth, coalesce(v.version, v.uid, '') AS extra` + supplyTraceBranchTail + `
  UNION
  WITH p
  MATCH (p)<-[:CONTAINS_COMPONENT]-(img:ContainerImage)<-[:RUNS_IMAGE]-(wi:WorkloadInstance)-[:INSTANCE_OF]->(w:Workload)` + workloadOwnerWithWhere("wi, w", "w", "wi", access) + `
  WITH 'workload' AS kind, w.id AS id, coalesce(w.name, w.id, '') AS name, ` + wRepoExpr + ` AS repo_id, 'CONTAINS_COMPONENT<-RUNS_IMAGE' AS rel_type, 2 AS depth, coalesce(wi.environment, '') AS extra` + supplyTraceBranchTail + `
  UNION
  WITH p
  MATCH (p)<-[:CONTAINS_COMPONENT]-(img:ContainerImage)-[:HAS_SBOM]->(d:SBOMDocument)` + imageOwnerWithWhere("img, d", "img", "coalesce(d.repo_id, '')", access) + `
  WITH 'sbom' AS kind, d.id AS id, coalesce(d.document_digest, d.id, '') AS name, ` + sbomRepoExpr + ` AS repo_id, 'HAS_SBOM' AS rel_type, 2 AS depth, coalesce(img.digest, '') AS extra` + supplyTraceBranchTail + `
}` + supplyTraceOuterTail
}

func buildAdvisoryGroupSupplyTraceCypher(access querycontract.RepositoryAccessFilter) string {
	repoWhere := repoGrantWhere("r", access)
	wRepoExpr := "coalesce(w.repo_id, '')"
	alertRepoExpr := "coalesce(a.repository_id, '')"
	if access.Scoped() {
		wRepoExpr = "owner_repo_id"
		alertRepoExpr = "owner_repo_id"
	}
	return `MATCH (g:AdvisoryGroup {id: $anchor})
CALL {
  WITH g
  MATCH (g)<-[:AFFECTED_BY]-(r:Repository)` + repoWhere + `
  WITH 'repo' AS kind, r.id AS id, coalesce(r.name, r.id, '') AS name, r.id AS repo_id, 'AFFECTED_BY' AS rel_type, 1 AS depth, '' AS extra` + supplyTraceBranchTail + `
  UNION
  WITH g
  MATCH (g)<-[:REFERENCES_ADVISORY]-(a:SecurityAlert)-[:FLAGS_REPOSITORY]->(r:Repository)` + repoWhere + `
  WITH 'repo' AS kind, r.id AS id, coalesce(r.name, r.id, '') AS name, r.id AS repo_id, 'REFERENCES_ADVISORY<-FLAGS_REPOSITORY' AS rel_type, 2 AS depth, coalesce(a.alert_kind, '') AS extra` + supplyTraceBranchTail + `
  UNION
  WITH g
  MATCH (g)<-[:AFFECTED_BY_IMAGE]-(img:ContainerImage)-[:BUILT_FROM]->(r:Repository)` + repoWhere + `
  WITH 'repo' AS kind, r.id AS id, coalesce(r.name, r.id, '') AS name, r.id AS repo_id, 'AFFECTED_BY_IMAGE<-BUILT_FROM' AS rel_type, 2 AS depth, coalesce(img.digest, img.uid, '') AS extra` + supplyTraceBranchTail + `
  UNION
  WITH g
  MATCH (g)<-[:AFFECTED_BY_IMAGE]-(img:ContainerImage)<-[:PRODUCES_IMAGE]-(:CIRun)<-[:RUNS_PIPELINE]-(r:Repository)` + repoWhere + `
  WITH 'repo' AS kind, r.id AS id, coalesce(r.name, r.id, '') AS name, r.id AS repo_id, 'AFFECTED_BY_IMAGE<-PRODUCES_IMAGE<-RUNS_PIPELINE' AS rel_type, 3 AS depth, coalesce(img.digest, img.uid, '') AS extra` + supplyTraceBranchTail + `
  UNION
  WITH g
  MATCH (g)<-[:AFFECTED_BY_WORKLOAD]-(w:Workload)` + workloadOwnerWithWhere("w", "w", "", access) + `
  WITH 'workload' AS kind, w.id AS id, coalesce(w.name, w.id, '') AS name, ` + wRepoExpr + ` AS repo_id, 'AFFECTED_BY_WORKLOAD' AS rel_type, 1 AS depth, '' AS extra` + supplyTraceBranchTail + `
  UNION
  WITH g
  MATCH (g)<-[:REFERENCES_ADVISORY]-(a:SecurityAlert)` + alertOwnerWithWhere("a", "a", access) + `
  WITH 'security_alert' AS kind, a.id AS id, coalesce(a.rule_id, a.secret_type, a.provider_alert_id, a.id, '') AS name, ` + alertRepoExpr + ` AS repo_id, 'REFERENCES_ADVISORY' AS rel_type, 1 AS depth, coalesce(a.alert_kind, '') AS extra` + supplyTraceBranchTail + `
}` + supplyTraceOuterTail
}
