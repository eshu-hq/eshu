// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reverse

import (
	"context"
	"fmt"
	"sort"
	"strings"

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
			" OR EXISTS { MATCH (n)<-[:PUBLISHES]-(r:Repository) WHERE " + repoCond + " }" +
			" OR EXISTS { MATCH (n)-[:HAS_VERSION]->(:PackageVersion)<-[:PUBLISHES]-(r:Repository) WHERE " + repoCond + " }" +
			" OR EXISTS { MATCH (n)<-[:DEPENDS_ON_PACKAGE]-(:PackageDependency)<-[:DECLARES_DEPENDENCY]-(:PackageVersion)<-[:HAS_VERSION]-(:Package)<-[:PUBLISHES]-(r:Repository) WHERE " + repoCond + " }" +
			" OR EXISTS { MATCH (n)<-[:DEPENDS_ON_PACKAGE]-(:PackageDependency)<-[:DECLARES_DEPENDENCY]-(:PackageVersion)<-[:PUBLISHES]-(r:Repository) WHERE " + repoCond + " }" +
			" OR EXISTS { MATCH (n)<-[:CONTAINS_COMPONENT]-(img:ContainerImage)-[:BUILT_FROM]->(r:Repository) WHERE " + repoCond + " }" +
			" OR EXISTS { MATCH (n)<-[:CONTAINS_COMPONENT]-(img:ContainerImage)<-[:PRODUCES_IMAGE]-(:CIRun)<-[:RUNS_PIPELINE]-(r:Repository) WHERE " + repoCond + " }" +
			" OR EXISTS { MATCH (n)<-[:CONTAINS_COMPONENT]-(img:ContainerImage)<-[:RUNS_IMAGE]-(wi:WorkloadInstance) WHERE " + access.GraphConditionOnProperty("wi", "repo_id") + " })"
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
			" OR EXISTS { MATCH (n)<-[:AFFECTED_BY_IMAGE]-(img:ContainerImage)<-[:PRODUCES_IMAGE]-(:CIRun)<-[:RUNS_PIPELINE]-(r:Repository) WHERE " + repoCond + " }" +
			" OR EXISTS { MATCH (n)<-[:AFFECTED_BY_IMAGE]-(img:ContainerImage)<-[:RUNS_IMAGE]-(wi:WorkloadInstance) WHERE " + access.GraphConditionOnProperty("wi", "repo_id") + " }" +
			" OR EXISTS { MATCH (n)<-[:AFFECTED_BY_WORKLOAD]-(w:Workload) WHERE " + access.GraphConditionOnProperty("w", "repo_id") + " }" +
			" OR EXISTS { MATCH (n)<-[:AFFECTED_BY_WORKLOAD]-(w:Workload)<-[:DEFINES|DEPLOYS]-(r:Repository) WHERE " + repoCond + " })"
	default:
		return access.GraphPredicateOnProperty("n", "repo_id")
	}
}

// AdmittedSupplyChainAnchorKeys returns the subset of keys for label that link
// to at least one repository authorized by access. Grant predicates are pushed
// inside every UNION branch before LIMIT so popular shared anchors (e.g.
// lodash) cannot be starved by ungranted tenants' owners.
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
		cypher = buildPackageOwnerCypher(access)
	case "SBOMDocument":
		cypher = buildSBOMDocumentOwnerCypher(access)
	case "AdvisoryGroup":
		cypher = buildAdvisoryGroupOwnerCypher(access)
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
	params := access.GraphParams(map[string]any{
		"keys":      dedup,
		"row_limit": ownership.RowLimit,
	})
	rows, err := graph.Run(ctx, cypher, params)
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

// LoadSupplyChainTraceProvenance resolves bounded Wave 2 supply-chain graph
// paths and context for ContainerImage, Package, SBOMDocument, and
// AdvisoryGroup anchors. Scoped grants are pushed inside every UNION branch
// before LIMIT, and scoped callers fail closed on any empty or ungranted
// owner row.
func LoadSupplyChainTraceProvenance(
	ctx context.Context,
	graph querycontract.GraphQuery,
	access querycontract.RepositoryAccessFilter,
	label string,
	anchorValue string,
	limit int,
) (SupplyChainTraceResult, error) {
	if graph == nil || anchorValue == "" || !IsSupplyChainAnchorLabel(label) || (access.Scoped() && access.Empty()) {
		return SupplyChainTraceResult{}, nil
	}
	if limit <= 0 {
		limit = 25
	}
	var cypher string
	switch label {
	case "ContainerImage":
		cypher = buildContainerImageSupplyTraceCypher(access)
	case "SBOMDocument":
		cypher = buildSBOMDocumentSupplyTraceCypher(access)
	case "Package":
		cypher = buildPackageSupplyTraceCypher(access)
	case "AdvisoryGroup":
		cypher = buildAdvisoryGroupSupplyTraceCypher(access)
	}
	params := access.GraphParams(map[string]any{
		"anchor": anchorValue,
		"limit":  limit + 1,
	})
	rows, err := graph.Run(ctx, cypher, params)
	if err != nil {
		return SupplyChainTraceResult{}, fmt.Errorf("load supply-chain trace provenance (%s): %w", label, err)
	}

	var paths, workloads []map[string]any
	related := map[string][]map[string]any{}
	seenRepo := map[string]struct{}{}
	seenWorkload := map[string]struct{}{}
	seenWorkloadEnv := map[string]struct{}{}
	seenRelated := map[string]map[string]struct{}{}
	truncated := false
	for _, row := range rows {
		kind := querycontract.StringVal(row, "kind")
		id := querycontract.StringVal(row, "id")
		name := querycontract.StringVal(row, "name")
		repoID := querycontract.StringVal(row, "repo_id")
		relType := querycontract.StringVal(row, "rel_type")
		depth := querycontract.IntVal(row, "depth")
		extras := supplyChainRowExtras(row)
		if access.Scoped() && (repoID == "" || !access.AllowsRepositoryID(repoID)) {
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
			if len(paths) >= limit {
				truncated = true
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
			if id == "" {
				continue
			}
			if _, known := seenWorkload[id]; !known {
				if len(seenWorkload) >= limit {
					truncated = true
					continue
				}
				seenWorkload[id] = struct{}{}
			}
			envs := extras
			if len(envs) == 0 {
				envs = []string{""}
			}
			for _, env := range envs {
				key := id + "\x00" + env
				if _, dup := seenWorkloadEnv[key]; dup {
					continue
				}
				seenWorkloadEnv[key] = struct{}{}
				w := querycontract.CompactStringMap(map[string]any{
					"workload_id":       id,
					"workload_name":     name,
					"repo_id":           repoID,
					"relationship_type": relType,
					"environment":       env,
				})
				workloads = append(workloads, w)
			}
		default:
			if kind != "" && id != "" {
				if seenRelated[kind] == nil {
					seenRelated[kind] = map[string]struct{}{}
				}
				if _, dup := seenRelated[kind][id]; dup {
					continue
				}
				if len(related[kind]) >= limit {
					truncated = true
					continue
				}
				seenRelated[kind][id] = struct{}{}
				related[kind] = append(related[kind], querycontract.CompactStringMap(map[string]any{
					"id":                id,
					"name":              name,
					"relationship_type": relType,
					"detail":            strings.Join(extras, ", "),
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
		ctxMap[supplyChainRelatedContextKey(k)] = list
	}
	return SupplyChainTraceResult{
		Paths:              paths,
		Workloads:          workloads,
		SupplyChainContext: ctxMap,
		Truncated:          truncated,
	}, nil
}

func supplyChainRowExtras(row map[string]any) []string {
	raw := querycontract.StringSliceVal(row, "extras")
	if single := querycontract.StringVal(row, "extra"); single != "" {
		raw = append(raw, single)
	}
	if len(raw) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, v := range raw {
		if v == "" {
			continue
		}
		if _, dup := seen[v]; dup {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}

func supplyChainRelatedContextKey(kind string) string {
	switch kind {
	case "advisory":
		return "advisories"
	default:
		return kind + "s"
	}
}
