// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package registry

func packageRegistryPackagesCypher(packageID, ecosystem, name string, after *packageListCursor, limit int) (string, map[string]any) {
	params := map[string]any{"limit": limit}
	var match string
	if after == nil {
		switch {
		case packageID != "":
			match = "MATCH (p:Package {uid: $package_id})"
			params["package_id"] = packageID
		case name != "":
			match = "MATCH (p:Package {ecosystem: $ecosystem, normalized_name: $name})"
			params["ecosystem"] = ecosystem
			params["name"] = name
		default:
			match = "MATCH (p:Package {ecosystem: $ecosystem})"
			params["ecosystem"] = ecosystem
		}
	} else {
		cursorPred := applyPackageCursorPredicate(params, after)
		switch {
		case packageID != "":
			match = "MATCH (p:Package)\nWHERE p.uid = $package_id AND " + cursorPred
			params["package_id"] = packageID
		case name != "":
			match = "MATCH (p:Package)\nWHERE p.ecosystem = $ecosystem AND p.normalized_name = $name AND " + cursorPred
			params["ecosystem"] = ecosystem
			params["name"] = name
		default:
			match = "MATCH (p:Package)\nWHERE p.ecosystem = $ecosystem AND " + cursorPred
			params["ecosystem"] = ecosystem
		}
	}
	return match + `
RETURN p.uid AS package_id,
       p.ecosystem AS ecosystem,
       p.registry AS registry,
       p.namespace AS namespace,
       p.normalized_name AS normalized_name,
       p.purl AS purl,
       p.bom_ref AS bom_ref,
       p.package_manager AS package_manager,
       p.source_path AS source_path,
       p.source_specific_id AS source_specific_id,
       p.visibility AS visibility,
       p.source_confidence AS source_confidence
ORDER BY p.ecosystem, p.normalized_name, p.uid
LIMIT $limit`, params
}

func applyPackageCursorPredicate(params map[string]any, after *packageListCursor) string {
	params["after_package_id"] = after.PackageID
	if after.NameNull {
		return "(p.normalized_name IS NULL AND p.uid > $after_package_id)"
	}
	params["after_name"] = after.NormalizedName
	return "((p.normalized_name > $after_name OR (p.normalized_name = $after_name AND p.uid > $after_package_id)) OR p.normalized_name IS NULL)"
}

// packageRegistryVersionCountsCypher resolves version counts for an explicit
// page of package uids as its own single-clause, MATCH-only statement over
// PackageVersion nodes: `WHERE v.package_id IN $package_ids`, served by the
// package_version_package_id index (schema_tables_indexes.go). NornicDB's
// OPTIONAL MATCH + count(v) aggregate is kept out of the anchor reads because
// the pinned build ignores the ORDER BY/LIMIT that follow it (see
// docs/public/reference/nornicdb-aggregate-order-limit.md), so neither
// packageRegistryPackagesCypher, packageRegistryPackagesScopedEcosystemCypher,
// nor the code bundles read carries the count itself. Any package uid absent
// from this query's result has zero versions; the callers zero-fill it.
//
// This counts PackageVersion nodes by their package_id property, not
// HAS_VERSION edges. The canonical writer sets v.package_id on the node
// (canonicalPackageRegistryVersionUpsertCypher), but the HAS_VERSION edge is
// written in a deferred second write group after the node group commits
// (package_registry_edge_writer.go). Between those two groups a version node
// exists whose edge does not, so this count can briefly exceed an edge count
// mid-materialization. The edge write also MATCHes the owning Package node, so
// a version whose Package node is absent when the edge group runs keeps its
// node (and its package_id) but never gets an edge, and the property count then
// stays above the edge count until that generation reprojects. When the owning
// Package exists and both groups have committed the two agree (proven live by
// TestLiveSearchBundlesVersionCountEqualsEdgeCount). The previous
// UNWIND + HAS_VERSION statement was correct but measured about 260 ms at 51
// ids and 1 s at 201 ids uncached (p50, 3,000 packages); this one measures
// 3 ms and 6 ms.
//
// The post-aggregation null-key filter (WITH ... WHERE package_id IS NOT
// NULL) is load-bearing, not defensive: on the pinned NornicDB build a
// grouping aggregate over an empty match emits a phantom (NULL, 0) group
// row instead of zero rows, so a page whose ids all lack versions came
// back with a "" key and tripped the backend-diff quorum 1-vs-0 (#7816).
// Neo4j never emits that row and the filter is a no-op there. A package
// uid is never legitimately empty, so the filter drops only the phantom.
// See docs/public/reference/nornicdb-empty-group-phantom.md.
func packageRegistryVersionCountsCypher(packageIDs []string) (string, map[string]any) {
	return `MATCH (v:PackageVersion) WHERE v.package_id IN $package_ids
WITH v.package_id AS package_id, count(v) AS version_count
WHERE package_id IS NOT NULL
RETURN package_id, version_count`, map[string]any{"package_ids": packageIDs}
}

// packageRegistryPackagesScopedEcosystemCypher is the scoped-caller variant
// of the ecosystem-only browse branch of packageRegistryPackagesCypher: it
// adds a visibility='public' predicate so a scoped caller's ecosystem browse
// never returns private/unknown rows (correlation-augmented private-package
// inclusion in scoped browse is deferred; see the F-6/W5b decision doc).
//
// The ecosystem and visibility predicates are combined in ONE WHERE clause
// (`MATCH (p:Package) WHERE p.ecosystem = $ecosystem AND p.visibility =
// 'public'`) rather than keeping the ecosystem filter as an inline MATCH
// property with a trailing WHERE clause appended
// (`MATCH (p:Package {ecosystem: $ecosystem}) WHERE p.visibility =
// 'public'`). The latter shape is BROKEN on the pinned NornicDB build: it
// silently drops the inline pattern's ecosystem filter and falls back to an
// unfiltered :Package label scan, ignoring $ecosystem entirely -- verified
// against both the HTTP tx/commit endpoint and the real Bolt protocol
// (`MATCH (p:Package {ecosystem: $ecosystem}) WHERE p.visibility = 'public'
// RETURN count(p)` returned the SAME total regardless of $ecosystem's
// value). That is both a cross-ecosystem correctness leak and a latent
// full-scan performance regression. See
// docs/public/reference/nornicdb-pitfalls.md.
//
// This is deliberately an anchor-only read with NO version count column: the
// same OPTIONAL MATCH (p)-[:HAS_VERSION]->(v) ... count(v) shape that made
// packageRegistryPackagesCypher silently collapse every zero-version package
// out of its result set (see the "OPTIONAL MATCH + Aggregate Collapses Every
// Zero-Match Group Into One Row" pitfall) applies identically here -- a
// public package with zero versions would vanish from the ecosystem-browse
// page. The caller resolves version_count for the returned page via
// packageRegistryVersionCountsCypher/attachPackageVersionCounts, exactly like
// the unscoped packageRegistryPackagesCypher branches.
func packageRegistryPackagesScopedEcosystemCypher(ecosystem string, after *packageListCursor, limit int) (string, map[string]any) {
	params := map[string]any{"limit": limit, "ecosystem": ecosystem}
	whereClause := "WHERE p.ecosystem = $ecosystem AND p.visibility = 'public'"
	if after != nil {
		whereClause += " AND " + applyPackageCursorPredicate(params, after)
	}
	return "MATCH (p:Package)\n" + whereClause + `
RETURN p.uid AS package_id,
       p.ecosystem AS ecosystem,
       p.registry AS registry,
       p.namespace AS namespace,
       p.normalized_name AS normalized_name,
       p.purl AS purl,
       p.bom_ref AS bom_ref,
       p.package_manager AS package_manager,
       p.source_path AS source_path,
       p.source_specific_id AS source_specific_id,
       p.visibility AS visibility,
       p.source_confidence AS source_confidence
ORDER BY p.ecosystem, p.normalized_name, p.uid
LIMIT $limit`, params
}

func packageRegistryPackagesScopedNameCypher(ecosystem, name string, allowedPackageIDs []string, after *packageListCursor, limit int) (string, map[string]any) {
	params := map[string]any{
		"limit":               limit,
		"ecosystem":           ecosystem,
		"name":                name,
		"allowed_package_ids": allowedPackageIDs,
	}
	whereClause := "WHERE p.uid IN $allowed_package_ids AND p.ecosystem = $ecosystem AND p.normalized_name = $name"
	if after != nil {
		whereClause += " AND " + applyPackageCursorPredicate(params, after)
	}
	return "MATCH (p:Package)\n" + whereClause + `
RETURN p.uid AS package_id,
       p.ecosystem AS ecosystem,
       p.registry AS registry,
       p.namespace AS namespace,
       p.normalized_name AS normalized_name,
       p.purl AS purl,
       p.bom_ref AS bom_ref,
       p.package_manager AS package_manager,
       p.source_path AS source_path,
       p.source_specific_id AS source_specific_id,
       p.visibility AS visibility,
       p.source_confidence AS source_confidence
ORDER BY p.ecosystem, p.normalized_name, p.uid
LIMIT $limit`, params
}

// packageRegistryAnchorVisibilityCypher resolves one Package node's
// visibility by its indexed uid (uidConstraintLabels includes "Package"), so
// the scoped-access gate can decide public-vs-gated before running the full
// anchored read. Zero rows means the package does not exist.
const packageRegistryAnchorVisibilityCypher = `MATCH (p:Package {uid: $package_id}) RETURN p.visibility AS visibility`

// packageRegistryNameAnchorCandidateLimit is the defense-in-depth cap on how
// many Package nodes packageRegistryNameAnchorVisibilityCypher resolves for
// one {ecosystem, normalized_name} anchor, and packageRegistryNameAnchorCandidates'
// truncation-detection threshold. Not provably safe against every corpus
// shape -- see packageRegistryNameAnchorVisibilityCypher's doc comment.
const packageRegistryNameAnchorCandidateLimit = 50

// packageRegistryNameAnchorVisibilityCypher resolves every Package node's uid
// and visibility matching the {ecosystem, normalized_name} anchor the
// unscoped packages-by-name branch already uses
// (packageRegistryPackagesCypher). normalized_name is not a unique identity
// within an ecosystem -- distinct registries or namespaces can share it --
// so the caller MUST gate and return every row, not just the first.
//
// Bounded by packageRegistryNameAnchorCandidateLimit+1 (the established
// "fetch one past the limit to detect truncation" idiom this handler already
// uses for page limits): NOT because 50 colliding packages is provably the
// worst case for every corpus -- a large enterprise deployment with many
// private registries or namespaces could plausibly exceed it for a generic
// name -- but so that exceeding it is OBSERVABLE
// (packageRegistryNameAnchorCandidates detects the 51st row and
// packageRegistryPackagesGate forces the response truncated=true) instead of
// silently discarding grant-accessible candidates past the cap the same way
// the pre-fix single-row collapse did. Ordered by uid for determinism. No
// composite index backs this pair; it mirrors the existing production anchor
// rather than introducing a new query shape.
const packageRegistryNameAnchorVisibilityCypher = `MATCH (p:Package {ecosystem: $ecosystem, normalized_name: $name}) RETURN p.uid AS package_id, p.visibility AS visibility ORDER BY p.uid LIMIT 51`

// packageRegistryVersionAnchorPackageIDCypher resolves a PackageVersion's
// owning package id by its indexed uid (uidConstraintLabels includes
// "PackageVersion"), for the dependencies-by-version_id path that has no
// package_id anchor of its own.
const packageRegistryVersionAnchorPackageIDCypher = `MATCH (v:PackageVersion {uid: $version_id}) RETURN v.package_id AS package_id`

func packageRegistryVersionsCypher(packageID string, after *versionListCursor, limit int) (string, map[string]any) {
	params := map[string]any{
		"package_id": packageID,
		"limit":      limit,
	}
	matchClause := "MATCH (p:Package {uid: $package_id})-[:HAS_VERSION]->(v:PackageVersion)"
	if after != nil {
		params["after_version_id"] = after.VersionID
		var cursorPred string
		if after.VersionNull {
			cursorPred = "(v.version IS NULL AND v.uid > $after_version_id)"
		} else {
			params["after_version"] = after.Version
			cursorPred = "((v.version > $after_version OR (v.version = $after_version AND v.uid > $after_version_id)) OR v.version IS NULL)"
		}
		matchClause = "MATCH (p:Package)-[:HAS_VERSION]->(v:PackageVersion)\nWHERE p.uid = $package_id AND " + cursorPred
	}
	return matchClause + `
RETURN v.uid AS version_id,
       v.package_id AS package_id,
       v.version AS version,
       v.purl AS purl,
       v.bom_ref AS bom_ref,
       v.package_manager AS package_manager,
       v.published_at AS published_at,
       coalesce(v.is_yanked, false) AS is_yanked,
       coalesce(v.is_unlisted, false) AS is_unlisted,
       coalesce(v.is_deprecated, false) AS is_deprecated,
       coalesce(v.is_retracted, false) AS is_retracted
ORDER BY v.version, v.uid
LIMIT $limit`, params
}

// DependenciesCypher builds the Cypher and parameters for the
// package-native dependency-edge read. It is exported (rather than the
// package-private convention most of this file's Cypher builders follow) so
// root's queryplan_legacy_production_binding_test.go can drive the actual
// production statement through the legacy-vs-current query-plan comparison
// it runs for every handler family; a local duplicate there would prove the
// comparison against a copy instead of the real statement. The statement
// itself is unchanged by this rename (#6060 family move).
func DependenciesCypher(
	packageID,
	versionID,
	afterVersionID,
	afterDependencyID string,
	limit int,
) (string, map[string]any) {
	params := map[string]any{
		"after_dependency_id": afterDependencyID,
		"after_version_id":    afterVersionID,
		"limit":               limit,
		"package_id":          packageID,
		"version_id":          versionID,
	}
	var match string
	switch {
	case versionID != "":
		match = `MATCH (d:PackageDependency)-[:DEPENDS_ON_PACKAGE]->(target:Package)
WHERE d.version_id = $version_id`
	default:
		match = `MATCH (d:PackageDependency)-[:DEPENDS_ON_PACKAGE]->(target:Package)
WHERE d.package_id = $package_id`
	}
	return match + `
  AND d.uid IS NOT NULL AND d.uid <> ''
  AND d.package_id IS NOT NULL AND d.package_id <> ''
  AND d.version_id IS NOT NULL AND d.version_id <> ''
  AND target.uid IS NOT NULL AND target.uid <> ''
  AND ($package_id = '' OR d.package_id = $package_id)
  AND ($version_id = '' OR d.version_id = $version_id)
  AND ($after_version_id = '' OR d.version_id > $after_version_id OR (d.version_id = $after_version_id AND d.uid > $after_dependency_id))
RETURN d.uid AS dependency_id,
       d.package_id AS source_package_id,
       d.version_id AS source_version_id,
       d.version AS version,
       target.uid AS dependency_package_id,
       d.dependency_ecosystem AS dependency_ecosystem,
       d.dependency_registry AS dependency_registry,
       d.dependency_namespace AS dependency_namespace,
       d.dependency_normalized AS dependency_normalized,
       d.dependency_purl AS dependency_purl,
       d.dependency_bom_ref AS dependency_bom_ref,
       d.dependency_manager AS dependency_manager,
       d.dependency_range AS dependency_range,
       d.dependency_type AS dependency_type,
       d.target_framework AS target_framework,
       d.marker AS marker,
       coalesce(d.optional, false) AS optional,
       coalesce(d.excluded, false) AS excluded,
       d.source_confidence AS source_confidence,
       d.collector_kind AS collector_kind,
       d.collector_instance_id AS collector_instance_id,
       d.correlation_anchors AS correlation_anchors
ORDER BY d.version_id, d.uid
LIMIT $limit`, params
}
