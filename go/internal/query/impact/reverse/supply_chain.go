// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reverse

import (
	"context"
	"fmt"
	"sort"

	"github.com/eshu-hq/eshu/go/internal/query/impact/deployment"
	"github.com/eshu-hq/eshu/go/internal/query/impact/ownership"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// IsSupplyChainAnchorLabel reports whether label is one of the supply-chain
// graph anchors supported by investigate_resource and trace_resource_to_code
// (#12259).
func IsSupplyChainAnchorLabel(label string) bool {
	switch label {
	case "ContainerImage", "Package", "SBOMDocument", "AdvisoryGroup":
		return true
	default:
		return false
	}
}

// SupplyChainSelectorPredicates returns the Cypher predicates for resolving a
// supply-chain anchor label in investigate_resource.
func SupplyChainSelectorPredicates(label string, exact bool) []string {
	switch label {
	case "ContainerImage":
		if exact {
			return []string{"n.uid = $selector", "n.digest = $selector", "coalesce(n.name, '') = $selector"}
		}
		return []string{"coalesce(n.digest, '') CONTAINS $selector", "coalesce(n.name, '') CONTAINS $selector"}
	case "Package":
		if exact {
			return []string{"n.uid = $selector", "n.normalized_name = $selector", "coalesce(n.name, '') = $selector"}
		}
		return []string{"coalesce(n.name, '') CONTAINS $selector", "coalesce(n.normalized_name, '') CONTAINS $selector"}
	case "SBOMDocument":
		if exact {
			return []string{"n.id = $selector", "coalesce(n.document_digest, '') = $selector", "coalesce(n.subject_digest, '') = $selector"}
		}
		return []string{"coalesce(n.id, '') CONTAINS $selector", "coalesce(n.subject_digest, '') CONTAINS $selector"}
	case "AdvisoryGroup":
		if exact {
			return []string{"n.id = $selector", "coalesce(n.cve_id, '') = $selector"}
		}
		return []string{"coalesce(n.id, '') CONTAINS $selector", "coalesce(n.cve_id, '') CONTAINS $selector"}
	default:
		return nil
	}
}

// SupplyChainAnchorKey returns the canonical lookup key for a supply-chain label.
func SupplyChainAnchorKey(label, uid, id string) string {
	if label == "SBOMDocument" || label == "AdvisoryGroup" {
		return id
	}
	return querycontract.FirstNonEmptyString(uid, id)
}

// SupplyChainSelectorAccessClause returns the pre-LIMIT Cypher grant clause for
// scoped callers resolving a supply-chain anchor in investigate_resource.
func SupplyChainSelectorAccessClause(label string, access querycontract.RepositoryAccessFilter) string {
	if !access.Scoped() {
		return ""
	}
	direct := access.GraphConditionOnProperty("n", "repo_id")
	repoCond := access.GraphConditionOnProperty("r", "id")
	switch label {
	case "ContainerImage":
		return "\n  AND (" + direct +
			" OR EXISTS { MATCH (n)-[:BUILT_FROM]->(r:Repository) WHERE " + repoCond + " }" +
			" OR EXISTS { MATCH (r:Repository)-[:RUNS_PIPELINE]->(:CIRun)-[:PRODUCES_IMAGE]->(n) WHERE " + repoCond + " }" +
			" OR EXISTS { MATCH (n)<-[:RUNS_IMAGE]-(wi:WorkloadInstance) WHERE " + access.GraphConditionOnProperty("wi", "repo_id") + " })"
	case "Package":
		return "\n  AND (" + direct +
			" OR EXISTS { MATCH (n)<-[:DEPENDS_ON_PACKAGE|PUBLISHES_PACKAGE|OWNS_PACKAGE]-(r:Repository) WHERE " + repoCond + " }" +
			" OR EXISTS { MATCH (n)<-[:CONTAINS_COMPONENT]-(img:ContainerImage)-[:BUILT_FROM]->(r:Repository) WHERE " + repoCond + " })"
	case "SBOMDocument":
		return "\n  AND (" + direct +
			" OR EXISTS { MATCH (n)<-[:HAS_SBOM]-(img:ContainerImage)-[:BUILT_FROM]->(r:Repository) WHERE " + repoCond + " }" +
			" OR EXISTS { MATCH (n)<-[:HAS_SBOM]-(img:ContainerImage)<-[:PRODUCES_IMAGE]-(:CIRun)<-[:RUNS_PIPELINE]-(r:Repository) WHERE " + repoCond + " }" +
			" OR EXISTS { MATCH (n)<-[:HAS_SBOM]-(img:ContainerImage)<-[:RUNS_IMAGE]-(wi:WorkloadInstance) WHERE " + access.GraphConditionOnProperty("wi", "repo_id") + " })"
	case "AdvisoryGroup":
		return "\n  AND (" + direct +
			" OR EXISTS { MATCH (n)<-[:AFFECTED_BY]-(r:Repository) WHERE " + repoCond + " }" +
			" OR EXISTS { MATCH (n)<-[:REFERENCES_ADVISORY]-(:SecurityAlert)-[:FLAGS_REPOSITORY]->(r:Repository) WHERE " + repoCond + " }" +
			" OR EXISTS { MATCH (n)<-[:AFFECTED_BY_IMAGE]-(img:ContainerImage)-[:BUILT_FROM]->(r:Repository) WHERE " + repoCond + " }" +
			" OR EXISTS { MATCH (n)<-[:AFFECTED_BY_WORKLOAD]-(w:Workload)<-[:DEFINES|DEPLOYS]-(r:Repository) WHERE " + repoCond + " })"
	default:
		return access.GraphPredicateOnProperty("n", "repo_id")
	}
}

const packageOwnerCypher = `UNWIND $keys AS k
MATCH (p:Package {uid: k})
CALL {
  WITH p
  MATCH (p)<-[:CONTAINS_COMPONENT]-(img:ContainerImage)-[:BUILT_FROM]->(r:Repository)
  RETURN r.id AS repo_id
  UNION
  WITH p
  MATCH (p)<-[:DEPENDS_ON_PACKAGE|PUBLISHES_PACKAGE|OWNS_PACKAGE]-(r:Repository)
  RETURN r.id AS repo_id
}
RETURN DISTINCT coalesce(p.uid, p.id, '') AS anchor_key, repo_id
ORDER BY anchor_key, repo_id
LIMIT $row_limit`

const sbomDocumentOwnerCypher = `UNWIND $keys AS k
MATCH (d:SBOMDocument {id: k})
CALL {
  WITH d
  MATCH (d)<-[:HAS_SBOM]-(img:ContainerImage)-[:BUILT_FROM]->(r:Repository)
  RETURN r.id AS repo_id
  UNION
  WITH d
  MATCH (d)<-[:HAS_SBOM]-(img:ContainerImage)<-[:PRODUCES_IMAGE]-(:CIRun)<-[:RUNS_PIPELINE]-(r:Repository)
  RETURN r.id AS repo_id
  UNION
  WITH d
  MATCH (d)<-[:HAS_SBOM]-(img:ContainerImage)<-[:RUNS_IMAGE]-(wi:WorkloadInstance)
  WHERE coalesce(wi.repo_id, '') <> ''
  RETURN wi.repo_id AS repo_id
}
RETURN DISTINCT d.id AS anchor_key, repo_id
ORDER BY anchor_key, repo_id
LIMIT $row_limit`

const advisoryGroupOwnerCypher = `UNWIND $keys AS k
MATCH (g:AdvisoryGroup {id: k})
CALL {
  WITH g
  MATCH (g)<-[:AFFECTED_BY]-(r:Repository)
  RETURN r.id AS repo_id
  UNION
  WITH g
  MATCH (g)<-[:REFERENCES_ADVISORY]-(:SecurityAlert)-[:FLAGS_REPOSITORY]->(r:Repository)
  RETURN r.id AS repo_id
  UNION
  WITH g
  MATCH (g)<-[:AFFECTED_BY_IMAGE]-(img:ContainerImage)-[:BUILT_FROM]->(r:Repository)
  RETURN r.id AS repo_id
  UNION
  WITH g
  MATCH (g)<-[:AFFECTED_BY_WORKLOAD]-(w:Workload)
  WHERE coalesce(w.repo_id, '') <> ''
  RETURN w.repo_id AS repo_id
}
RETURN DISTINCT g.id AS anchor_key, repo_id
ORDER BY anchor_key, repo_id
LIMIT $row_limit`

// AdmittedSupplyChainAnchorKeys returns the subset of keys for label that link
// to at least one repository authorized by access.
func AdmittedSupplyChainAnchorKeys(
	ctx context.Context,
	graph querycontract.GraphQuery,
	access querycontract.RepositoryAccessFilter,
	label string,
	keys []string,
) (map[string]struct{}, error) {
	if graph == nil || len(keys) == 0 || (access.Scoped() && access.Empty()) {
		return map[string]struct{}{}, nil
	}
	if label == "ContainerImage" {
		return admittedContainerImageUIDs(ctx, graph, access, keys)
	}
	var cypher string
	switch label {
	case "Package":
		cypher = packageOwnerCypher
	case "SBOMDocument":
		cypher = sbomDocumentOwnerCypher
	case "AdvisoryGroup":
		cypher = advisoryGroupOwnerCypher
	default:
		return nil, nil
	}
	asked := make(map[string]struct{}, len(keys))
	dedup := make([]string, 0, len(keys))
	for _, k := range keys {
		if k == "" {
			continue
		}
		if _, dup := asked[k]; dup {
			continue
		}
		asked[k] = struct{}{}
		dedup = append(dedup, k)
	}
	if len(dedup) == 0 {
		return nil, nil
	}
	if len(dedup) > deployment.ImpactAnchorCandidateLimit {
		dedup = dedup[:deployment.ImpactAnchorCandidateLimit]
	}
	rows, err := graph.Run(ctx, cypher, map[string]any{
		"keys":      dedup,
		"row_limit": ownership.RowLimit,
	})
	if err != nil {
		return nil, fmt.Errorf("impact ownership check %s: %w", label, err)
	}
	admitted := make(map[string]struct{}, len(dedup))
	for _, row := range rows {
		key := querycontract.StringVal(row, "anchor_key")
		if _, ok := asked[key]; !ok {
			continue
		}
		if owner := querycontract.StringVal(row, "repo_id"); owner != "" && access.AllowsRepositoryID(owner) {
			admitted[key] = struct{}{}
		}
	}
	return admitted, nil
}

// SupplyChainTraceResult holds bounded repository paths, affected workloads,
// and Wave 2 supply-chain graph context for ContainerImage, Package,
// SBOMDocument, and AdvisoryGroup anchors.
type SupplyChainTraceResult struct {
	Paths              []map[string]any
	Workloads          []map[string]any
	SupplyChainContext map[string]any
	Truncated          bool
}

const containerImageSupplyTraceCypher = `MATCH (img:ContainerImage {uid: $anchor})
CALL {
  WITH img
  MATCH (img)-[:BUILT_FROM]->(r:Repository)
  RETURN 'repo' AS kind, r.id AS id, coalesce(r.name, r.id, '') AS name, r.id AS repo_id, 'BUILT_FROM' AS rel_type, 1 AS depth, '' AS extra
  UNION
  WITH img
  MATCH (img)<-[:PRODUCES_IMAGE]-(run:CIRun)<-[:RUNS_PIPELINE]-(r:Repository)
  RETURN 'repo' AS kind, r.id AS id, coalesce(r.name, r.id, '') AS name, r.id AS repo_id, 'PRODUCES_IMAGE<-RUNS_PIPELINE' AS rel_type, 2 AS depth, coalesce(run.id, '') AS extra
  UNION
  WITH img
  MATCH (img)<-[:RUNS_IMAGE]-(wi:WorkloadInstance)-[:INSTANCE_OF]->(w:Workload)
  RETURN 'workload' AS kind, w.id AS id, coalesce(w.name, w.id, '') AS name, coalesce(w.repo_id, wi.repo_id, '') AS repo_id, 'RUNS_IMAGE' AS rel_type, 1 AS depth, coalesce(wi.environment, '') AS extra
  UNION
  WITH img
  MATCH (img)-[:HAS_SBOM]->(d:SBOMDocument)
  RETURN 'sbom' AS kind, d.id AS id, coalesce(d.document_digest, d.id, '') AS name, '' AS repo_id, 'HAS_SBOM' AS rel_type, 1 AS depth, coalesce(d.attachment_status, '') AS extra
  UNION
  WITH img
  MATCH (img)-[:HAS_ATTESTATION]->(a:Attestation)
  RETURN 'attestation' AS kind, a.id AS id, coalesce(a.predicate_type, a.id, '') AS name, '' AS repo_id, 'HAS_ATTESTATION' AS rel_type, 1 AS depth, coalesce(a.verification_status, '') AS extra
  UNION
  WITH img
  MATCH (img)-[:AFFECTED_BY_IMAGE]->(g:AdvisoryGroup)
  RETURN 'advisory' AS kind, g.id AS id, coalesce(g.cve_id, g.id, '') AS name, '' AS repo_id, 'AFFECTED_BY_IMAGE' AS rel_type, 1 AS depth, '' AS extra
}
RETURN DISTINCT kind, id, name, repo_id, rel_type, depth, extra
ORDER BY kind, depth, id
LIMIT $limit`

const sbomDocumentSupplyTraceCypher = `MATCH (d:SBOMDocument {id: $anchor})
CALL {
  WITH d
  MATCH (d)<-[:HAS_SBOM]-(img:ContainerImage)-[:BUILT_FROM]->(r:Repository)
  RETURN 'repo' AS kind, r.id AS id, coalesce(r.name, r.id, '') AS name, r.id AS repo_id, 'HAS_SBOM<-BUILT_FROM' AS rel_type, 2 AS depth, coalesce(img.digest, img.uid, '') AS extra
  UNION
  WITH d
  MATCH (d)<-[:HAS_SBOM]-(img:ContainerImage)<-[:PRODUCES_IMAGE]-(:CIRun)<-[:RUNS_PIPELINE]-(r:Repository)
  RETURN 'repo' AS kind, r.id AS id, coalesce(r.name, r.id, '') AS name, r.id AS repo_id, 'HAS_SBOM<-PRODUCES_IMAGE<-RUNS_PIPELINE' AS rel_type, 3 AS depth, coalesce(img.digest, img.uid, '') AS extra
  UNION
  WITH d
  MATCH (d)<-[:HAS_SBOM]-(img:ContainerImage)<-[:RUNS_IMAGE]-(wi:WorkloadInstance)-[:INSTANCE_OF]->(w:Workload)
  RETURN 'workload' AS kind, w.id AS id, coalesce(w.name, w.id, '') AS name, coalesce(w.repo_id, wi.repo_id, '') AS repo_id, 'HAS_SBOM<-RUNS_IMAGE' AS rel_type, 2 AS depth, coalesce(wi.environment, '') AS extra
  UNION
  WITH d
  MATCH (d)<-[:HAS_SBOM]-(img:ContainerImage)-[:CONTAINS_COMPONENT {document_id: d.id}]->(p:Package)
  RETURN 'package' AS kind, coalesce(p.uid, p.id, '') AS id, coalesce(p.name, p.uid, '') AS name, '' AS repo_id, 'CONTAINS_COMPONENT' AS rel_type, 2 AS depth, coalesce(p.ecosystem, '') AS extra
}
RETURN DISTINCT kind, id, name, repo_id, rel_type, depth, extra
ORDER BY kind, depth, id
LIMIT $limit`

const packageSupplyTraceCypher = `MATCH (p:Package {uid: $anchor})
CALL {
  WITH p
  MATCH (p)<-[:CONTAINS_COMPONENT]-(img:ContainerImage)-[:BUILT_FROM]->(r:Repository)
  RETURN 'repo' AS kind, r.id AS id, coalesce(r.name, r.id, '') AS name, r.id AS repo_id, 'CONTAINS_COMPONENT<-BUILT_FROM' AS rel_type, 2 AS depth, coalesce(img.digest, img.uid, '') AS extra
  UNION
  WITH p
  MATCH (p)<-[rel:DEPENDS_ON_PACKAGE|PUBLISHES_PACKAGE|OWNS_PACKAGE]-(r:Repository)
  RETURN 'repo' AS kind, r.id AS id, coalesce(r.name, r.id, '') AS name, r.id AS repo_id, type(rel) AS rel_type, 1 AS depth, '' AS extra
  UNION
  WITH p
  MATCH (p)<-[:CONTAINS_COMPONENT]-(img:ContainerImage)<-[:RUNS_IMAGE]-(wi:WorkloadInstance)-[:INSTANCE_OF]->(w:Workload)
  RETURN 'workload' AS kind, w.id AS id, coalesce(w.name, w.id, '') AS name, coalesce(w.repo_id, wi.repo_id, '') AS repo_id, 'CONTAINS_COMPONENT<-RUNS_IMAGE' AS rel_type, 2 AS depth, coalesce(wi.environment, '') AS extra
  UNION
  WITH p
  MATCH (p)<-[:CONTAINS_COMPONENT]-(img:ContainerImage)-[:HAS_SBOM]->(d:SBOMDocument)
  RETURN 'sbom' AS kind, d.id AS id, coalesce(d.document_digest, d.id, '') AS name, '' AS repo_id, 'HAS_SBOM' AS rel_type, 2 AS depth, coalesce(img.digest, '') AS extra
}
RETURN DISTINCT kind, id, name, repo_id, rel_type, depth, extra
ORDER BY kind, depth, id
LIMIT $limit`

const advisoryGroupSupplyTraceCypher = `MATCH (g:AdvisoryGroup {id: $anchor})
CALL {
  WITH g
  MATCH (g)<-[:AFFECTED_BY]-(r:Repository)
  RETURN 'repo' AS kind, r.id AS id, coalesce(r.name, r.id, '') AS name, r.id AS repo_id, 'AFFECTED_BY' AS rel_type, 1 AS depth, '' AS extra
  UNION
  WITH g
  MATCH (g)<-[:REFERENCES_ADVISORY]-(a:SecurityAlert)-[:FLAGS_REPOSITORY]->(r:Repository)
  RETURN 'repo' AS kind, r.id AS id, coalesce(r.name, r.id, '') AS name, r.id AS repo_id, 'REFERENCES_ADVISORY<-FLAGS_REPOSITORY' AS rel_type, 2 AS depth, coalesce(a.alert_kind, '') AS extra
  UNION
  WITH g
  MATCH (g)<-[:AFFECTED_BY_IMAGE]-(img:ContainerImage)-[:BUILT_FROM]->(r:Repository)
  RETURN 'repo' AS kind, r.id AS id, coalesce(r.name, r.id, '') AS name, r.id AS repo_id, 'AFFECTED_BY_IMAGE<-BUILT_FROM' AS rel_type, 2 AS depth, coalesce(img.digest, img.uid, '') AS extra
  UNION
  WITH g
  MATCH (g)<-[:AFFECTED_BY_WORKLOAD]-(w:Workload)
  RETURN 'workload' AS kind, w.id AS id, coalesce(w.name, w.id, '') AS name, coalesce(w.repo_id, '') AS repo_id, 'AFFECTED_BY_WORKLOAD' AS rel_type, 1 AS depth, '' AS extra
  UNION
  WITH g
  MATCH (g)<-[:REFERENCES_ADVISORY]-(a:SecurityAlert)
  RETURN 'security_alert' AS kind, a.id AS id, coalesce(a.rule_id, a.secret_type, a.provider_alert_id, a.id, '') AS name, coalesce(a.repository_id, '') AS repo_id, 'REFERENCES_ADVISORY' AS rel_type, 1 AS depth, coalesce(a.alert_kind, '') AS extra
}
RETURN DISTINCT kind, id, name, repo_id, rel_type, depth, extra
ORDER BY kind, depth, id
LIMIT $limit`

// LoadSupplyChainTraceProvenance resolves bounded Wave 2 supply-chain graph
// paths and context for ContainerImage, Package, SBOMDocument, and
// AdvisoryGroup anchors.
func LoadSupplyChainTraceProvenance(
	ctx context.Context,
	graph querycontract.GraphQuery,
	access querycontract.RepositoryAccessFilter,
	label string,
	anchorValue string,
	limit int,
) (SupplyChainTraceResult, error) {
	if graph == nil || anchorValue == "" || !IsSupplyChainAnchorLabel(label) {
		return SupplyChainTraceResult{}, nil
	}
	if limit <= 0 {
		limit = 25
	}
	var cypher string
	switch label {
	case "ContainerImage":
		cypher = containerImageSupplyTraceCypher
	case "SBOMDocument":
		cypher = sbomDocumentSupplyTraceCypher
	case "Package":
		cypher = packageSupplyTraceCypher
	case "AdvisoryGroup":
		cypher = advisoryGroupSupplyTraceCypher
	}
	rows, err := graph.Run(ctx, cypher, map[string]any{
		"anchor": anchorValue,
		"limit":  limit + 1,
	})
	if err != nil {
		return SupplyChainTraceResult{}, fmt.Errorf("load supply-chain trace provenance (%s): %w", label, err)
	}
	truncated := len(rows) > limit
	if truncated {
		rows = rows[:limit]
	}

	var paths, workloads []map[string]any
	related := map[string][]map[string]any{}
	seenRepo := map[string]struct{}{}
	for _, row := range rows {
		kind := querycontract.StringVal(row, "kind")
		id := querycontract.StringVal(row, "id")
		name := querycontract.StringVal(row, "name")
		repoID := querycontract.StringVal(row, "repo_id")
		relType := querycontract.StringVal(row, "rel_type")
		depth := querycontract.IntVal(row, "depth")
		extra := querycontract.StringVal(row, "extra")
		if access.Scoped() && repoID != "" && !access.AllowsRepositoryID(repoID) {
			continue
		}
		switch kind {
		case "repo":
			if id == "" {
				continue
			}
			if _, dup := seenRepo[id]; dup {
				continue
			}
			seenRepo[id] = struct{}{}
			paths = append(paths, map[string]any{
				"repo_id":   id,
				"repo_name": name,
				"depth":     max(depth, 1),
				"hops":      []map[string]any{{"type": relType, "reason": "supply_chain_graph"}},
			})
		case "workload":
			w := querycontract.CompactStringMap(map[string]any{
				"workload_id":       id,
				"workload_name":     name,
				"repo_id":           repoID,
				"relationship_type": relType,
				"environment":       extra,
			})
			workloads = append(workloads, w)
		default:
			if kind != "" && id != "" {
				related[kind] = append(related[kind], querycontract.CompactStringMap(map[string]any{
					"id":                id,
					"name":              name,
					"relationship_type": relType,
					"detail":            extra,
				}))
			}
		}
	}
	sort.Slice(paths, func(i, j int) bool {
		return querycontract.StringVal(paths[i], "repo_id") < querycontract.StringVal(paths[j], "repo_id")
	})

	ctxMap := map[string]any{
		"anchor_label": label,
		"anchor_key":   anchorValue,
	}
	for k, list := range related {
		ctxMap[k+"s"] = list
	}
	return SupplyChainTraceResult{
		Paths:              paths,
		Workloads:          workloads,
		SupplyChainContext: ctxMap,
		Truncated:          truncated,
	}, nil
}
