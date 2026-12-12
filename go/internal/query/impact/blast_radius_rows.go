// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"context"
	"fmt"
	"log/slog"
	"sort"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// This file holds the pure row-shaping helpers for blast-radius results
// (dedup, sort, distinct-value extraction, tier-ambiguity grouping). They
// issue no graph queries, so they live apart from blast_radius.go to keep
// that dispatcher file under the 500-line cap without moving any
// query-owner symbol the queryplan manifest keys on (blastRadiusAffected,
// enrichBlastRadiusTiers).

// incomingRepositoryImpactEdgeTypes and outgoingRepositoryImpactEdgeTypes
// are the ONE shared directional definition of repository impact edges for
// blast radius and change surface. The sets are built from the STORED
// directions the writers use (relationships/models.go and the
// deployable-unit correlation writer):
//
//   - DEPENDS_ON, USES_MODULE, READS_CONFIG_FROM: consumer->provider.
//   - CORRELATES_DEPLOYABLE_UNIT: workload repository -> deployment
//     repository (app-a -> hub).
//   - DEPLOYS_FROM, DISCOVERS_CONFIG_IN: deployment repository -> workload
//     repository (the hub deploys artifacts from, and discovers config in,
//     the app repository).
//   - PROVISIONS_DEPENDENCY_FOR: provider->consumer (terraform-stack ->
//     search-api).
//
// A changed repository impacts the repositories that consume what it
// provides, deploys, or provisions, so the consumer->provider and
// app->hub types are read INCOMING and the hub->app and
// provider->consumer types are read OUTGOING. The sets are disjoint by
// construction. Walking the pure dependency types outgoing reports the
// anchor's own upstream dependencies as impacted (F1), walking
// PROVISIONS_DEPENDENCY_FOR incoming reports a consumer's provisioner
// (F2), and putting any type in BOTH sets lets a sibling app leak through
// a shared hub: with app-a -[:CORRELATES_DEPLOYABLE_UNIT]-> hub and
// hub -[:DEPLOYS_FROM]-> app-b, CORRELATES_DEPLOYABLE_UNIT in the outgoing
// set walks app-a -> hub -> app-b, and DEPLOYS_FROM in the incoming set
// reports the hub itself when app-a changes (F7). Changing the hub still
// impacts app-a and app-b: they sit on its incoming
// CORRELATES_DEPLOYABLE_UNIT edges and its outgoing DEPLOYS_FROM edges.
// The Cypher constants stay string literals for the #5335 gate;
// gitops_traversal_test.go pins their token sets to these maps.
var incomingRepositoryImpactEdgeTypes = map[string]struct{}{
	"DEPENDS_ON":                 {},
	"USES_MODULE":                {},
	"READS_CONFIG_FROM":          {},
	"CORRELATES_DEPLOYABLE_UNIT": {},
}

var outgoingRepositoryImpactEdgeTypes = map[string]struct{}{
	"PROVISIONS_DEPENDENCY_FOR": {},
	"DEPLOYS_FROM":              {},
	"DISCOVERS_CONFIG_IN":       {},
}

// repositoryImpactConsumerEdgeTypes is the incoming set the change-surface
// consumers branch admits, plus SATISFIED_BY for Crossplane consumer paths.
func repositoryImpactConsumerEdgeTypes() map[string]struct{} {
	out := make(map[string]struct{}, len(incomingRepositoryImpactEdgeTypes)+1)
	for edgeType := range incomingRepositoryImpactEdgeTypes {
		out[edgeType] = struct{}{}
	}
	out["SATISFIED_BY"] = struct{}{}
	return out
}

// repositoryImpactUpstreamEdgeTypes is the incoming-only subset: the
// dependency and app->hub correlation edges an outgoing walk must reject
// because they reach the anchor's own upstream dependencies or its
// deployment hub (and, one hop further, sibling apps), not repositories
// it impacts. The two sets are disjoint, so this is the whole incoming
// set; it stays computed so a future shared type cannot silently reopen
// the F7 sibling bounce on the change-surface outgoing branch.
func repositoryImpactUpstreamEdgeTypes() map[string]struct{} {
	out := make(map[string]struct{}, len(incomingRepositoryImpactEdgeTypes))
	for edgeType := range incomingRepositoryImpactEdgeTypes {
		if _, outgoing := outgoingRepositoryImpactEdgeTypes[edgeType]; !outgoing {
			out[edgeType] = struct{}{}
		}
	}
	return out
}

// blastRadiusRepositoryOutgoingCypher returns the deployment targets a hub
// or provider repository points at through its own outgoing repository
// edges (outgoingRepositoryImpactEdgeTypes only). A GitOps control
// repository or a provisioning stack impacts the repositories it deploys,
// discovers config for, or provisions for; the incoming query alone reports
// zero for such a hub (#12644). The consumer->provider dependency types and
// CORRELATES_DEPLOYABLE_UNIT (stored app->hub) are deliberately absent:
// walking them outgoing would report the hub's own upstream dependencies,
// or walk an app out to its hub and on to sibling apps (F7). Same
// single-clause, typed, bounded shape as the incoming query.
const blastRadiusRepositoryOutgoingCypher = `MATCH path=(s:Repository)-[:DEPLOYS_FROM|DISCOVERS_CONFIG_IN|PROVISIONS_DEPENDENCY_FOR*1..5]->(a:Repository)
WHERE s.name CONTAINS $target_name AND a <> s%s
RETURN a.name AS repo, a.id AS repo_id, min(length(path)) AS hops
ORDER BY hops, repo, repo_id
LIMIT $limit`

// BlastRadiusRepositoryOutgoingQuery binds the caller's grant predicate on
// the affected repository into the outgoing hub traversal.
func BlastRadiusRepositoryOutgoingQuery(access querycontract.RepositoryAccessFilter) string {
	return fmt.Sprintf(blastRadiusRepositoryOutgoingCypher, access.GraphPredicateOnProperty("a", "id"))
}

// blastRadiusDependentsOutgoingByIDCypher is the by-id outgoing twin of
// blastRadiusDependentsByIDCypher, used for terraform_module source repos.
const blastRadiusDependentsOutgoingByIDCypher = `MATCH path=(s:Repository)-[:DEPLOYS_FROM|DISCOVERS_CONFIG_IN|PROVISIONS_DEPENDENCY_FOR*1..5]->(a:Repository)
WHERE s.id IN $repo_ids AND a <> s%s
RETURN a.name AS repo, a.id AS repo_id, min(length(path)) AS hops
ORDER BY hops, repo, repo_id
LIMIT $limit`

// BlastRadiusDependentsOutgoingByIDQuery binds the grant predicate into the
// by-id outgoing dependents traversal.
func BlastRadiusDependentsOutgoingByIDQuery(access querycontract.RepositoryAccessFilter) string {
	return fmt.Sprintf(blastRadiusDependentsOutgoingByIDCypher, access.GraphPredicateOnProperty("a", "id"))
}

// blastRadiusRepositoryCrossplaneCypher resolves repositories whose
// Crossplane claims are satisfied by an XRD defined in the target repository
// (target repo -> file -> XRD <- claim <- file <- consumer repo). A change to
// the XRD's repository impacts every claiming repository even though no
// repository-to-repository edge connects them (#12644). Repos collapse to one
// row via min(claim.name), mirroring blastRadiusCrossplaneCypher, and report
// hop 1 because the claim consumes the XRD directly.
const blastRadiusRepositoryCrossplaneCypher = `MATCH (s:Repository)-[:REPO_CONTAINS]->(:File)-[:CONTAINS]->(xrd:CrossplaneXRD)
WHERE s.name CONTAINS $target_name
MATCH (claim:K8sResource)-[:SATISFIED_BY]->(xrd)
MATCH (cf:File)-[:CONTAINS]->(claim)
MATCH (impacted:Repository)-[:REPO_CONTAINS]->(cf)
WHERE impacted <> s%s
RETURN impacted.name AS repo, impacted.id AS repo_id, 1 AS hops, min(claim.name) AS claim
ORDER BY repo, repo_id
LIMIT $limit`

// BlastRadiusRepositoryCrossplaneQuery binds the grant predicate on the
// claiming repository into the repository Crossplane traversal. The grant
// rides the existing impacted WHERE as a leading-AND predicate.
func BlastRadiusRepositoryCrossplaneQuery(access querycontract.RepositoryAccessFilter) string {
	return fmt.Sprintf(blastRadiusRepositoryCrossplaneCypher, access.GraphPredicateOnProperty("impacted", "id"))
}

// blastRadiusRepositoryAffected merges the three repository blast-radius
// reads (incoming consumers, outgoing hub targets, Crossplane claim
// consumers), drops the anchor repository itself when a cycle reaches it,
// and de-duplicates by repo_id keeping the minimum hop distance.
func (h *Handler) blastRadiusRepositoryAffected(ctx context.Context, target string, limit int, access querycontract.RepositoryAccessFilter) ([]map[string]any, error) {
	params := access.GraphParams(map[string]any{"target_name": target, "limit": limit})
	var affected []map[string]any
	for _, cypher := range []string{BlastRadiusRepositoryQuery(access), BlastRadiusRepositoryOutgoingQuery(access), BlastRadiusRepositoryCrossplaneQuery(access)} {
		rows, err := h.Neo4j.Run(ctx, cypher, params)
		if err != nil {
			return nil, err
		}
		affected = append(affected, rows...)
	}
	kept := affected[:0]
	for _, row := range affected {
		if querycontract.StringVal(row, "repo") == target {
			continue
		}
		kept = append(kept, row)
	}
	return mergeBlastRadiusRows(kept), nil
}

// blastRadiusDependentsAffected merges the incoming and outgoing by-id
// dependents reads for terraform_module source repositories, dropping the
// source repositories themselves when a cycle reaches them.
func (h *Handler) blastRadiusDependentsAffected(ctx context.Context, ids []string, limit int, access querycontract.RepositoryAccessFilter) ([]map[string]any, error) {
	params := access.GraphParams(map[string]any{"repo_ids": ids, "limit": limit})
	sources := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		sources[id] = struct{}{}
	}
	var affected []map[string]any
	for _, cypher := range []string{blastRadiusDependentsByIDQuery(access), BlastRadiusDependentsOutgoingByIDQuery(access)} {
		rows, err := h.Neo4j.Run(ctx, cypher, params)
		if err != nil {
			return nil, err
		}
		affected = append(affected, rows...)
	}
	kept := affected[:0]
	for _, row := range affected {
		if _, isSource := sources[querycontract.StringVal(row, "repo_id")]; isSource {
			continue
		}
		kept = append(kept, row)
	}
	return kept, nil
}

// blastRadiusQueryFailedMessage is the fixed 500 body for a failed blast-radius
// read; it lives here because blast_radius.go is at the file cap. The backend
// error goes to the request span, never the body (#7674).
const blastRadiusQueryFailedMessage = "blast radius query failed"

// distinctRepoIDs returns the unique non-empty repo ids from the rows. Used to
// anchor the terraform_module dependents traversal on concrete source-repo ids
// rather than names, so same-named-but-unrelated repos are not pulled in.
func distinctRepoIDs(rows []map[string]any) []string {
	return distinctFieldValues(rows, "repo_id")
}

// distinctFieldValues returns the unique non-empty values of key across rows,
// preserving first-seen order.
func distinctFieldValues(rows []map[string]any, key string) []string {
	seen := make(map[string]bool, len(rows))
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		v := querycontract.StringVal(row, key)
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}

// mergeBlastRadiusRows de-duplicates affected rows by repo_id, keeping the
// minimum hop distance (so a repo reachable both directly and transitively, or
// a source repo that is also a dependent, is reported at its shortest path) and
// preserving the first-seen repo/claim metadata. Distinct repo_ids sharing a
// short repo name (org-a/shared-svc vs org-b/shared-svc) stay separate rows;
// collapsing by name alone silently drops one of them (#12676). Rows without
// a repo_id carry no identity, so they fold into the first group with the same
// repo name and only form a name-keyed group when no group carries the name
// yet. Results are sorted by (hops asc, repo asc, repo_id asc) to match the
// removed Cypher ORDER BY. This is where per-repo min-hop lives now that the
// affected queries can no longer fold it across the UNION/two-query merge.
func mergeBlastRadiusRows(rows []map[string]any) []map[string]any {
	byKey := make(map[string]map[string]any, len(rows))
	order := make([]string, 0, len(rows))
	// keysByName lists, per repo display name, the dedup keys of groups
	// carrying that name in first-seen order.
	keysByName := make(map[string][]string)
	// nameless marks keys of groups that started without a repo_id; an
	// identified row with the same display name adopts such a group instead
	// of forking a duplicate beside it.
	nameless := make(map[string]bool)
	mergeInto := func(dst, row map[string]any) {
		if hops := querycontract.IntVal(row, "hops"); hops < querycontract.IntVal(dst, "hops") {
			dst["hops"] = hops
		}
		if querycontract.StringVal(dst, "repo_id") == "" {
			if v := querycontract.StringVal(row, "repo_id"); v != "" {
				dst["repo_id"] = v
			}
		}
		if querycontract.StringVal(dst, "claim") == "" {
			if v := querycontract.StringVal(row, "claim"); v != "" {
				dst["claim"] = v
			}
		}
	}
	add := func(key, name string, row map[string]any) {
		merged := map[string]any{"repo": name}
		if v := querycontract.StringVal(row, "repo_id"); v != "" {
			merged["repo_id"] = v
		} else {
			nameless[key] = true
		}
		if v := querycontract.StringVal(row, "claim"); v != "" {
			merged["claim"] = v
		}
		merged["hops"] = querycontract.IntVal(row, "hops")
		byKey[key] = merged
		order = append(order, key)
		keysByName[name] = append(keysByName[name], key)
	}
	// adopt renames the nameless same-named group to the identified key so a
	// nameless row seen before the identified row still collapses into it.
	// It reports whether such a group existed.
	adopt := func(name, key string, row map[string]any) bool {
		for i, candidate := range keysByName[name] {
			if !nameless[candidate] {
				continue
			}
			group := byKey[candidate]
			mergeInto(group, row)
			group["repo_id"] = querycontract.StringVal(row, "repo_id")
			delete(byKey, candidate)
			delete(nameless, candidate)
			byKey[key] = group
			for j, ordered := range order {
				if ordered == candidate {
					order[j] = key
				}
			}
			keysByName[name][i] = key
			return true
		}
		return false
	}
	for _, row := range rows {
		name := querycontract.StringVal(row, "repo")
		if name == "" {
			continue
		}
		if id := querycontract.StringVal(row, "repo_id"); id != "" {
			key := "id\x00" + id
			if existing, ok := byKey[key]; ok {
				mergeInto(existing, row)
				continue
			}
			if adopt(name, key, row) {
				continue
			}
			add(key, name, row)
			continue
		}
		if keys := keysByName[name]; len(keys) > 0 {
			mergeInto(byKey[keys[0]], row)
			continue
		}
		add("name\x00"+name, name, row)
	}
	merged := make([]map[string]any, 0, len(order))
	for _, key := range order {
		merged = append(merged, byKey[key])
	}
	sortBlastRadiusRows(merged)
	return merged
}

// sortBlastRadiusRows orders affected rows by ascending hop distance then repo
// name, matching the ORDER BY the affected Cypher applied before it was moved to
// Go (min-hop dedup can no longer rely on the query's ordering).
func sortBlastRadiusRows(rows []map[string]any) {
	sort.SliceStable(rows, func(i, j int) bool {
		hi, hj := querycontract.IntVal(rows[i], "hops"), querycontract.IntVal(rows[j], "hops")
		if hi != hj {
			return hi < hj
		}
		if ri, rj := querycontract.StringVal(rows[i], "repo"), querycontract.StringVal(rows[j], "repo"); ri != rj {
			return ri < rj
		}
		return querycontract.StringVal(rows[i], "repo_id") < querycontract.StringVal(rows[j], "repo_id")
	})
}

// blastRadiusRepoTier is one resolved (tier, risk) pair for a repository.
type blastRadiusRepoTier struct {
	tier string
	risk string
}

// blastRadiusRepoTiers groups blastRadiusTierLookupCypher rows per repo_id
// and resolves each group to a single (tier, risk) pair, or withholds it
// (#6590). The statement has no enforced per-repo cardinality (see its doc
// comment in blast_radius.go), so a repo whose rows disagree -- more than
// one DISTINCT (tier, risk) pair -- is ambiguous: it is left out of the
// returned map entirely (the caller then sets no tier/risk key), and logged
// so an operator can see which repo and how many candidates. Duplicate
// identical rows for the same repo collapse silently; they are the same
// fact observed more than once, not ambiguity, and still resolve normally.
func blastRadiusRepoTiers(rows []map[string]any, logger *slog.Logger) map[string]blastRadiusRepoTier {
	candidatesByRepo := make(map[string][]blastRadiusRepoTier, len(rows))
	for _, row := range rows {
		id := querycontract.StringVal(row, "repo_id")
		if id == "" {
			continue
		}
		candidate := blastRadiusRepoTier{
			tier: querycontract.StringVal(row, "tier"),
			risk: querycontract.StringVal(row, "risk"),
		}
		duplicate := false
		for _, existing := range candidatesByRepo[id] {
			if existing == candidate {
				duplicate = true
				break
			}
		}
		if !duplicate {
			candidatesByRepo[id] = append(candidatesByRepo[id], candidate)
		}
	}
	tiers := make(map[string]blastRadiusRepoTier, len(candidatesByRepo))
	for id, candidates := range candidatesByRepo {
		if len(candidates) > 1 {
			if logger != nil {
				logger.Warn("blast-radius tier enrichment ambiguous; withholding tier",
					"repo_id", id, "tier_candidates", len(candidates))
			}
			continue
		}
		tiers[id] = candidates[0]
	}
	return tiers
}
