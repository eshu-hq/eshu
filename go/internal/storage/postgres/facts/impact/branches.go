// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factimpact

import (
	"fmt"
	"slices"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

func init() {
	for _, info := range Kinds() {
		if _, err := facts.DomainFamilyForFactKind(info.Kind); err != nil {
			panic(fmt.Errorf("factimpact: unmapped kind %q: %w", info.Kind, err))
		}
	}
}

// domainFamilyPredicate derives the fact_records LIST-partition pruning
// predicate for kinds from facts.DomainFamilyForFactKind (#13035). Single-family
// kind sets render an equality literal (`<col> = '<fam>'`); multi-family sets
// render a deterministically sorted IN list so PostgreSQL prunes partitions at
// plan time in both plan_cache_mode = auto and force_generic_plan.
func domainFamilyPredicate(column string, kinds []string) (string, error) {
	if len(kinds) == 0 {
		return "", fmt.Errorf("factimpact: cannot derive domain_family predicate for empty kind list")
	}
	seen := make(map[string]struct{}, len(kinds))
	families := make([]string, 0, len(kinds))
	for _, kind := range kinds {
		family, err := facts.DomainFamilyForFactKind(kind)
		if err != nil {
			return "", fmt.Errorf("factimpact: derive domain_family for kind %q: %w", kind, err)
		}
		if _, ok := seen[family]; ok {
			continue
		}
		seen[family] = struct{}{}
		families = append(families, family)
	}
	slices.Sort(families)
	if len(families) == 1 {
		return column + " = '" + families[0] + "'", nil
	}
	quoted := make([]string, 0, len(families))
	for _, family := range families {
		quoted = append(quoted, "'"+family+"'")
	}
	return column + " IN (" + strings.Join(quoted, ", ") + ")", nil
}

func mustDomainFamilyPredicate(column string, kinds []string) string {
	pred, err := domainFamilyPredicate(column, kinds)
	if err != nil {
		panic(err)
	}
	return pred
}

// Branch shapes.
const (
	// ShapeKeyProbe probes one payload key over growth kinds on a
	// key-leading index.
	ShapeKeyProbe = "key_probe"
	// ShapeScope probes the scopes resolved from a repository list.
	ShapeScope = "scope"
	// ShapeFullFilter evaluates every applicable arm over one bounded kind.
	ShapeFullFilter = "full_filter"
	// ShapeGuard evaluates the retired predicate over foreign-key rows.
	ShapeGuard = "guard"
)

// BranchVulnerabilityUpstreamCVEID names the key probe that reads the
// signal kinds for the CVE ids distro records name in their upstream lists.
const BranchVulnerabilityUpstreamCVEID = "vulnerability_upstream_cve_id"

// BranchAffectedPackagePackageID names the key probe that loads
// vulnerability.affected_package rows over the package_id list. Under the
// #11097 provenance bound the loader binds it to owned/exempt package_ids only,
// so a seed vulnerability's package_id never pulls unrelated vulnerabilities
// sharing that package.
const BranchAffectedPackagePackageID = "affected_package_package_id"

// BranchAffectedPackagePURL names the key probe that loads
// vulnerability.affected_package rows over the purl list. Under the #11097
// provenance bound the loader binds it to owned/exempt PURLs only.
const BranchAffectedPackagePURL = "affected_package_purl"

// BranchAffectedProductCriteria names the key probe that loads
// vulnerability.affected_product rows over the criteria list. Under the
// #11087 provenance bound the loader binds it to the component-origin
// criteria only, so a transitive row's criteria never pull another CVE's
// product rows.
const BranchAffectedProductCriteria = "affected_product_criteria"

// BranchForeignKeyGuard names the foreign-key guard statement. Under the
// #11087 and #11097 provenance bounds the loader rebinds its criteria arm to
// component-origin criteria and its package_id/purl arms to owned/exempt
// packages and PURLs: the guard covers affected_product and affected_package
// (kind class growth), so those arms would otherwise re-admit rows the probes
// exclude.
const BranchForeignKeyGuard = "foreign_key_guard"

// BranchSBOMComponentCPE names the key probe that loads sbom.component rows
// over the criteria list. Under the #11087 provenance bound the loader binds
// it to the union of component-origin and seed-CVE product-origin criteria,
// so a seeded CVE's criteria still discover in-scope components (hop B).
const BranchSBOMComponentCPE = "sbom_component_cpe"

// Branch is one id-resolution statement. Each returns (fact_id, fact_kind)
// for active, non-tombstone rows that satisfy one part of the retired
// predicate; the union over every branch the loader issues is exactly the
// retired row set (ruling 1.2-1.4, pinned by the live differential).
type Branch struct {
	// Name is the closed telemetry label.
	Name  string
	Shape string
	Kinds []string
	// ProbeKey is the payload key a key-probe or file repo_id branch
	// compares; empty for other shapes.
	ProbeKey string
	// Anchor is the index the statement must plan on.
	Anchor string
	// EquivalentAnchors lists other indexes the statement may plan on
	// instead: for a bounded kind, every index partial on that kind alone
	// (btree, or GIN through a full-index bitmap scan) yields the same set of
	// the kind's rows; for a resolved-scope probe, every index leading on
	// (scope_id, generation_id) bounds both. The planner picks the cheapest.
	EquivalentAnchors []string
	SQL               string
	// Params is the bind order of SQL's placeholders.
	Params []Param
	// RunWhen lists the inputs that gate the statement: the loader issues it
	// only when at least one is non-empty. An arm over empty lists matches
	// nothing, so skipping it is exact.
	RunWhen []Param
	// ReturnsSuppressions marks the one branch that returns
	// vulnerability.suppression rows, ordered by byte order and limited to
	// the cap plus one.
	ReturnsSuppressions bool
	// MaxListLength, when positive, is how many values of the statement's one
	// bound list a single execution carries. The loader issues as many
	// statements as the list needs and unions the rows, which is exact because
	// a row answers to one list entry.
	MaxListLength int
}

// anchored renders one branch statement in three steps; the first two are
// MATERIALIZED CTEs so the plan cannot depend on the planner's join
// estimates:
//
//  1. candidate reads fact_records only, through the anchor (kind list,
//     tombstone, the key or scope arm) and every arm filter. No arm reads the
//     joined scope row (see arm.resolvedScope), so no filter needs the join.
//     Inlined into the active-generation join, the planner misestimates that
//     two-column join at one row and loops fact_records_scope_generation_idx
//     over every active scope instead (55,127 buffers for 80 rows on the
//     #8880 fixture, ledger 8880-fixture-inlined-join-scope-walk-buffers).
//  2. active applies the retired active-generation join, verbatim, once per
//     distinct (scope_id, generation_id) pair among the candidates rather
//     than once per candidate row.
//  3. the outer query keeps the candidates whose pair survived.
//
// A candidate passes exactly when the retired join admits it: its scope's
// active generation is its generation and that generation's status is
// active. scope_id is the ingestion_scopes key, so active holds at most one
// row per pair and the join adds no duplicates.
func anchored(filters []string) string {
	return "WITH candidate AS MATERIALIZED (\n    SELECT fact.fact_id, fact.fact_kind, fact.scope_id, fact.generation_id\n" +
		"    FROM fact_records AS fact\n    WHERE " + strings.Join(filters, "\n      AND ") + "\n),\n" + `active AS MATERIALIZED (
    SELECT scope.scope_id, scope.active_generation_id
    FROM (SELECT DISTINCT candidate.scope_id, candidate.generation_id FROM candidate) AS fact
    JOIN ingestion_scopes AS scope
      ON scope.scope_id = fact.scope_id
     AND scope.active_generation_id = fact.generation_id
    JOIN scope_generations AS generation
      ON generation.scope_id = fact.scope_id
     AND generation.generation_id = fact.generation_id
    WHERE generation.status = 'active'
)
SELECT fact.fact_id, fact.fact_kind
FROM candidate AS fact
JOIN active AS scope
  ON scope.scope_id = fact.scope_id
 AND scope.active_generation_id = fact.generation_id`
}

func kindAnchor(kinds []string, filters ...string) []string {
	return append([]string{
		mustDomainFamilyPredicate("fact.domain_family", kinds),
		kindPredicate("fact.fact_kind", kinds),
		"fact.is_tombstone = FALSE",
	}, filters...)
}

func keyProbe(name, anchor, key string, param Param, kinds ...string) Branch {
	b := newBinder()
	sql := anchored(kindAnchor(kinds, "fact.payload->>'"+key+"' = ANY("+b.list(param)+")"))
	return Branch{
		Name: name, Shape: ShapeKeyProbe, Kinds: kinds, ProbeKey: key, Anchor: anchor,
		SQL: sql, Params: b.order, RunWhen: []Param{param},
	}
}

func fullFilter(name, anchor, kind string) Branch {
	b := newBinder()
	sql := anchored(kindAnchor([]string{kind}, kindDisjunction(b, kind)))
	branch := Branch{Name: name, Shape: ShapeFullFilter, Kinds: []string{kind}, Anchor: anchor}
	if kind == KindSuppression {
		sql += "\nORDER BY convert_to(fact.fact_id, 'UTF8')\nLIMIT " + b.ref(SuppressionLimit)
		branch.ReturnsSuppressions = true
	}
	branch.SQL, branch.Params, branch.RunWhen = sql, b.order, baseParams(b.order)
	return branch
}

// baseParams drops the derived lists from a bind order: a normalized twin is
// empty exactly when its base list is, and the cap is not an input
// (TestBranchRunWhenCoversEveryBoundInput).
func baseParams(order []Param) []Param {
	var base []Param
	for _, p := range order {
		if p.IsBase() {
			base = append(base, p)
		}
	}
	return base
}

// Branches returns the #8880 branch catalog in issue order. The kind list of
// every key probe equals or is a subset of its anchor's predicate list, or
// the partial index is not provable (TestBranchKindsAreProvableByAnchors).
func Branches() []Branch {
	return append(probeBranches(), guard())
}

// ProtectedStaticBranches omits target scopes and advisory kinds from legacy
// expansion. Protected advisory receipts are loaded separately in the same
// snapshot. The predicates are inside candidate, before suppression LIMIT.
// file_repo_id uses a recursive loose index scan over active_pairs rather than
// the candidate CTE, so it excludes derived scopes inside active_pairs instead
// of rewriting the repos CTE WHERE clause (#11990).
func ProtectedStaticBranches() []Branch {
	branches := Branches()
	for i := range branches {
		if branches[i].Name == "file_repo_id" {
			branches[i] = fileRepoID(true)
			continue
		}
		branches[i].SQL = strings.Replace(branches[i].SQL, "    WHERE ", `    WHERE fact.scope_id NOT LIKE 'image://derived/%'
      AND fact.fact_kind NOT IN ('vulnerability.cve', 'vulnerability.affected_package',
                                 'vulnerability.affected_product', 'vulnerability.epss_score',
                                 'vulnerability.known_exploited')
      AND `, 1)
	}
	return branches
}

// AssetOwnedFleetConsumerBranches lists the global foreign consumer expansion
// branches skipped when SupplyChainImpactFactFilter.AssetOwnedOnly is set
// (#11943 Stage 2B-1). Own/attached consumer probes (package_consumption_repository_id,
// sbom_component_document_id, repository_payload_scope_id, repository_scope, and
// file probes) remain active.
var AssetOwnedFleetConsumerBranches = map[string]bool{
	"package_consumption_package_id": true,
	"sbom_component_purl":            true,
	BranchSBOMComponentCPE:           true,
	"package_id":                     true,
	"package_version_purl":           true,
	"security_alert_cve_id":          true,
}

// AssetOwnedGuardSQL excludes fleet-wide foreign consumer kinds from
// foreign_key_guard during asset-owned evaluation (#11943 Stage 2B-1).
func AssetOwnedGuardSQL(branch Branch) string {
	if branch.Name != BranchForeignKeyGuard {
		return branch.SQL
	}
	return strings.Replace(
		branch.SQL,
		"fact.is_tombstone = FALSE",
		"fact.is_tombstone = FALSE AND fact.fact_kind NOT IN ('"+KindPackageConsumption+"', '"+KindSBOMComponent+"', '"+KindPackageVersion+"', '"+KindSecurityAlert+"')",
		1,
	)
}

// probeBranches is every branch except the guard, whose predicate is derived
// from the keys these branches probe.
func probeBranches() []Branch {
	vulnerability := []string{KindCVE, KindAffectedPackage, KindAffectedProduct, KindEPSSScore, KindKnownExploited}
	return []Branch{
		withMaxListLength(
			keyProbe("vulnerability_cve_id", IndexVulnerabilityCVEV2, "cve_id", CVEIDs, vulnerability...),
			MaxCVEIDsPerStatement),
		withMaxListLength(
			keyProbe(BranchVulnerabilityUpstreamCVEID, IndexVulnerabilityCVEV2, "cve_id", UpstreamCVEIDs, KindEPSSScore, KindKnownExploited),
			MaxCVEIDsPerStatement),
		// The alias arm loads the identity facts (cve_id, advisory_id,
		// status, edges) of every id a loaded record's aliases list names,
		// so the until-stable loop closes the load over the full alias
		// graph (#10407). Both probes reuse the 120-id chunk bound and the
		// indexes the #9994 measurement proved for the same probe shape;
		// no new index and no new probe shape ship here.
		withMaxListLength(
			keyProbe("vulnerability_alias_cve_id", IndexVulnerabilityCVEV2, "cve_id", AliasIDs, KindCVE),
			MaxCVEIDsPerStatement),
		withMaxListLength(
			keyProbe("vulnerability_alias_advisory_id", IndexVulnerabilityAdvisoryV2, "advisory_id", AliasIDs, KindCVE),
			MaxCVEIDsPerStatement),
		keyProbe("vulnerability_advisory_id", IndexVulnerabilityAdvisoryV2, "advisory_id", AdvisoryIDs, vulnerability...),
		keyProbe(BranchAffectedPackagePackageID, IndexAffectedPackagePackageID, "package_id", PackageIDs, KindAffectedPackage),
		keyProbe(BranchAffectedPackagePURL, IndexAffectedPackagePURL, "purl", PURLs, KindAffectedPackage),
		keyProbe(BranchAffectedProductCriteria, IndexAffectedProductCriteria, "criteria", ProductCriteria, KindAffectedProduct),
		keyProbe("sbom_component_purl", IndexSBOMComponentPURL, "purl", PURLs, KindSBOMComponent),
		keyProbe(BranchSBOMComponentCPE, IndexSBOMComponentCPE, "cpe", ProductCriteria, KindSBOMComponent),
		keyProbe("sbom_component_document_id", IndexSBOMComponentDocumentID, "document_id", DocumentIDs, KindSBOMComponent),
		keyProbe("package_id", IndexPackageID, "package_id", PackageIDs, packageIDKinds()...),
		keyProbe("package_version_purl", IndexPackageVersionPURL, "purl", PURLs, KindPackageVersion),
		keyProbe("security_alert_cve_id", IndexSecurityAlertCVEID, "cve_id", CVEIDs, KindSecurityAlert),
		keyProbe("vulnerability_hint_advisory_id", IndexVulnerabilityHintAdvisory, "advisory_id", AdvisoryIDs, KindVulnerabilityHint),
		keyProbe("oci_image_digest", IndexOCIImageDigest, "digest", SubjectDigests, KindOCIImageManifest, KindOCIImageIndex),
		keyProbe("oci_tag_resolved_digest", IndexOCITagResolvedDigest, "resolved_digest", SubjectDigests, KindOCIImageTagObservation),
		keyProbe("oci_referrer_subject_digest", IndexOCIReferrerSubject, "subject_digest", SubjectDigests, KindOCIImageReferrer),
		keyProbe("oci_referrer_referrer_digest", IndexOCIReferrerDigest, "referrer_digest", SubjectDigests, KindOCIImageReferrer),
		keyProbe("sbom_attachment_subject_digest", IndexAttachmentSubject, "subject_digest", SubjectDigests, KindSBOMAttachment),
		keyProbe("sbom_attachment_document_id", IndexAttachmentDocument, "document_id", DocumentIDs, KindSBOMAttachment),
		keyProbe("ci_cd_artifact_digest", IndexCICDArtifact, "artifact_digest", SubjectDigests, KindCICDRunCorrelation),
		keyProbe("ci_cd_image_ref", IndexCICDImageRef, "image_ref", ImageRefs, KindCICDRunCorrelation),
		keyProbe("ci_cd_repository_id", IndexCICDRepository, "repository_id", RepositoryIDs, KindCICDRunCorrelation),
		keyProbe("package_consumption_package_id", IndexConsumptionPackageID, "package_id", PackageIDs, KindPackageConsumption),
		keyProbe("package_consumption_repository_id", IndexConsumptionRepository, "repository_id", RepositoryIDs, KindPackageConsumption),
		keyProbe("repository_payload_scope_id", IndexRepositoryPayloadScopeID, "scope_id", RepositoryIDs, repositoryGrowthKinds()...),
		// fact_records_supply_chain_impact_repo_scope_probe_idx (#12011) is
		// partial on repositoryGrowthKinds() with leading columns (scope_id,
		// generation_id, fact_kind, fact_id), keeping repository_scope on a
		// small covering index under both custom and generic plans instead of
		// flipping onto fact_records_scope_generation_keyset_idx over monorepo
		// file/code rows.
		scopeProbe("repository_scope", IndexRepositoryScopeProbe, RepositoryScopeIDs, RepositoryGenerationIDs, repositoryGrowthKinds(), ""),
		fullFilter("vulnerability_suppression", IndexSuppressionActiveScan, KindSuppression),
		fullFilter("platform_materialization", IndexPlatformActiveScan, KindPlatformMaterialized),
		withEquivalentAnchors(fullFilter("workload_identity", IndexWorkloadIdentityScope, KindWorkloadIdentity),
			IndexWorkloadIdentityWorkload, IndexWorkloadIdentityEntityKeys),
		withEquivalentAnchors(fullFilter("service_catalog_correlation", IndexServiceCatalogEntity, KindServiceCatalog),
			IndexServiceCatalogRepository, IndexServiceCatalogService, IndexServiceCatalogOwner, IndexServiceCatalogWorkload,
			IndexServiceCatalogCandidateRepository),
		fileRepoID(false),
		// The JS/TS index carries (scope_id, generation_id) after repo_id and
		// holds only JS/TS file rows, so the resolved-scope probe scans it
		// without a heap fetch per non-JS/TS file (ruling 2.2; the fixture
		// planned it in both plan_cache_mode values).
		scopeProbe("file_scope", IndexJSTSReachabilityRepoFile, FileRepositoryScopeIDs, FileRepositoryGenerationIDs, []string{KindFile}, JSTSLanguagePredicate),
	}
}

func withMaxListLength(branch Branch, length int) Branch {
	branch.MaxListLength = length
	return branch
}

func withEquivalentAnchors(branch Branch, anchors ...string) Branch {
	branch.EquivalentAnchors = anchors
	return branch
}

// scopeProbe probes the resolved (scope_id, active_generation_id) pairs. The
// two lists are bound as separate arrays, so the anchor sees their cross
// product; that is safe only because scope_generations.generation_id is a
// primary key owned by exactly one scope, so a fact whose generation is in
// the list belongs to that generation's scope, and the active join still
// re-checks the pair. Do not narrow this to generation_id alone (scope_id is
// the leading index column) or widen it past the resolved pairs.
func scopeProbe(name, anchor string, scopes, generations Param, kinds []string, extra string) Branch {
	b := newBinder()
	filters := []string{"fact.scope_id = ANY(" + b.list(scopes) + ")", "fact.generation_id = ANY(" + b.list(generations) + ")"}
	if extra != "" {
		filters = append(filters, extra)
	}
	return Branch{
		Name: name, Shape: ShapeScope, Kinds: kinds, Anchor: anchor,
		SQL: anchored(kindAnchor(kinds, filters...)), Params: b.order, RunWhen: []Param{scopes},
	}
}

// fileRepoID resolves JS/TS file facts for FileRepositoryIDs via a recursive
// loose index scan plus active-generation 3-column index probe over
// fact_records_jsts_reachability_repo_file_idx (#11990). Probing on
// payload->>'repo_id' alone walks every retained superseded generation per
// repository; the recursive step discovers the distinct scope_ids per repo_id
// in O(scopes) index-only hops, resolves each scope's single active generation
// via primary-key lookups, and probes the index on all three leading columns
// ((payload->>'repo_id'), scope_id, generation_id).
func fileRepoID(protected bool) Branch {
	b := newBinder()
	fileFamily := mustDomainFamilyPredicate("fact.domain_family", []string{KindFile})
	derivedFilter := ""
	if protected {
		derivedFilter = "\n          AND scope.scope_id NOT LIKE 'image://derived/%'"
	}
	sql := "WITH RECURSIVE repos(repo_id) AS MATERIALIZED (\n" +
		"    SELECT DISTINCT r\n" +
		"    FROM unnest(" + b.list(FileRepositoryIDs) + ") AS t(r)\n" +
		"    WHERE r IS NOT NULL\n" +
		"),\n" +
		"repo_scopes(repo_id, scope_id) AS (\n" +
		"    SELECT r.repo_id, first_scope.scope_id\n" +
		"    FROM repos AS r\n" +
		"    CROSS JOIN LATERAL (\n" +
		"        SELECT fact.scope_id\n" +
		"        FROM fact_records AS fact\n" +
		"        WHERE " + fileFamily + "\n" +
		"          AND fact.fact_kind = 'file'\n" +
		"          AND fact.is_tombstone = FALSE\n" +
		"          AND " + JSTSLanguagePredicate + "\n" +
		"          AND fact.payload->>'repo_id' = r.repo_id\n" +
		"        ORDER BY fact.scope_id ASC LIMIT 1\n" +
		"    ) AS first_scope\n" +
		"    UNION ALL\n" +
		"    SELECT rs.repo_id, next_scope.scope_id\n" +
		"    FROM repo_scopes AS rs\n" +
		"    CROSS JOIN LATERAL (\n" +
		"        SELECT fact.scope_id\n" +
		"        FROM fact_records AS fact\n" +
		"        WHERE " + fileFamily + "\n" +
		"          AND fact.fact_kind = 'file'\n" +
		"          AND fact.is_tombstone = FALSE\n" +
		"          AND " + JSTSLanguagePredicate + "\n" +
		"          AND fact.payload->>'repo_id' = rs.repo_id\n" +
		"          AND fact.scope_id > rs.scope_id\n" +
		"        ORDER BY fact.scope_id ASC LIMIT 1\n" +
		"    ) AS next_scope\n" +
		"),\n" +
		"active_pairs AS MATERIALIZED (\n" +
		"    SELECT rs.repo_id, active_scope.scope_id, active_scope.active_generation_id\n" +
		"    FROM repo_scopes AS rs\n" +
		"    CROSS JOIN LATERAL (\n" +
		"        SELECT scope.scope_id, scope.active_generation_id\n" +
		"        FROM ingestion_scopes AS scope\n" +
		"        JOIN scope_generations AS generation\n" +
		"          ON generation.scope_id = scope.scope_id\n" +
		"         AND generation.generation_id = scope.active_generation_id\n" +
		"        WHERE scope.scope_id = rs.scope_id" + derivedFilter + "\n" +
		"          AND scope.active_generation_id IS NOT NULL\n" +
		"          AND generation.status = 'active'\n" +
		"        OFFSET 0\n" +
		"    ) AS active_scope\n" +
		")\n" +
		"SELECT fact.fact_id, fact.fact_kind\n" +
		"FROM active_pairs AS ap\n" +
		"CROSS JOIN LATERAL (\n" +
		"    SELECT fact.fact_id, fact.fact_kind\n" +
		"    FROM fact_records AS fact\n" +
		"    WHERE " + fileFamily + "\n" +
		"      AND fact.fact_kind = 'file'\n" +
		"      AND fact.is_tombstone = FALSE\n" +
		"      AND " + JSTSLanguagePredicate + "\n" +
		"      AND fact.payload->>'repo_id' = ap.repo_id\n" +
		"      AND fact.scope_id = ap.scope_id\n" +
		"      AND fact.generation_id = ap.active_generation_id\n" +
		"    OFFSET 0\n" +
		") AS fact"
	return Branch{
		Name: "file_repo_id", Shape: ShapeKeyProbe, Kinds: []string{KindFile}, ProbeKey: "repo_id",
		Anchor: IndexJSTSReachabilityRepoFile, SQL: sql, Params: b.order, RunWhen: []Param{FileRepositoryIDs},
	}
}

// guard is the foreign-key guard statement: rows the guard index admits, the
// #5237 file gate on FileRepositoryIDs, and the full retired predicate.
func guard() Branch {
	var kinds []string
	for _, info := range Kinds() {
		if info.Class != ClassBounded {
			kinds = append(kinds, info.Kind)
		}
	}
	b := newBinder()
	gate := "(fact.fact_kind <> 'file' OR COALESCE(cardinality(" + b.list(FileRepositoryIDs) + "), 0) > 0)"
	sql := anchored([]string{
		mustDomainFamilyPredicate("fact.domain_family", kinds),
		"fact.is_tombstone = FALSE",
		GuardPredicate(),
		gate,
		retiredDisjunction(b),
	})
	return Branch{
		Name: BranchForeignKeyGuard, Shape: ShapeGuard, Kinds: kinds, Anchor: IndexSupplyChainImpactKeyGuard,
		SQL: sql, Params: b.order, RunWhen: baseParams(b.order),
	}
}

// ScopeResolutionSQL resolves the active scopes a repository list names
// through the four scope arms of the retired predicate (fact.scope_id joins
// scope.scope_id, so scope_id covers that arm) and returns each scope's
// active generation. It runs in the same snapshot as the branches, so the
// scope branches probe exactly the active (scope, generation) pairs; their
// outer join still re-checks the pair.
const ScopeResolutionSQL = `SELECT scope.scope_id, scope.active_generation_id
FROM ingestion_scopes AS scope
WHERE scope.active_generation_id IS NOT NULL
  AND (
      scope.scope_id = ANY($1::text[])
      OR scope.source_key = ANY($1::text[])
      OR scope.payload->>'repo_id' = ANY($1::text[])
      OR scope.payload->>'id' = ANY($1::text[])
  )
ORDER BY scope.scope_id`

// PayloadPageSQL fetches one page of resolved facts for a single domain_family
// ($2) by primary key (domain_family, fact_id), with the sixteen columns the
// loader decodes. Binding a scalar domain_family enables PostgreSQL 18
// partition pruning under both plan_cache_mode = auto (plan-time) and
// force_generic_plan (execution-time, pruning the 7 non-matching leaves),
// whereas an array parameter (`= ANY($2::text[])`) disables execution-time
// pruning in generic plans (#13035).
const PayloadPageSQL = `SELECT
    fact.fact_id,
    fact.scope_id,
    fact.generation_id,
    fact.fact_kind,
    fact.stable_fact_key,
    fact.schema_version,
    fact.collector_kind,
    fact.fencing_token,
    fact.source_confidence,
    fact.source_system,
    fact.source_fact_key,
    COALESCE(fact.source_uri, '') AS source_uri,
    COALESCE(fact.source_record_id, '') AS source_record_id,
    fact.observed_at,
    fact.is_tombstone,
    fact.payload
FROM fact_records AS fact
WHERE fact.domain_family = $2
  AND fact.fact_id = ANY($1::text[])`

// PayloadPageOrderedSQL is PayloadPageSQL with the rows returned in the byte
// order the loader sorted the IDs in (the same convert_to ordering the
// suppression branch uses). The file-evidence fold reads rows one at a time in
// that order, so the result of the fold does not depend on page layout (#9781).
// It sorts at most one page of primary-key matches.
const PayloadPageOrderedSQL = PayloadPageSQL + `
ORDER BY convert_to(fact.fact_id, 'UTF8')`
