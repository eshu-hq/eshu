// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetes

import (
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/graph/edgetype"
)

// Graph grant parameters. Every graph read in this package binds all four,
// so one statement text serves scoped and unscoped callers:
//
//   - $all_scopes is true for an unscoped caller and short-circuits every
//     grant predicate;
//   - $grant_ids is the repository and scope id union, the set
//     RepositoryAccessFilter.AllowsRepositoryID and the Postgres
//     grantPredicate test a scope_id or repo_id against;
//   - $allowed_scope_ids and $allowed_repository_ids are the two halves, for
//     the DNSRecord arm, which splits them as the DNS read model does
//     (storage/postgres/cloud/dns/read.go), and the CloudResource scope arm,
//     which reads the scope half as the cloud resource read model's
//     fact.scope_id predicate does (query/cloud_resource_list_store.go).
const (
	paramAllScopes      = "all_scopes"
	paramGrantIDs       = "grant_ids"
	paramAllowedScopes  = "allowed_scope_ids"
	paramAllowedRepoIDs = "allowed_repository_ids"
)

// graphParams merges the grant parameters into params. The lists are never
// nil, because `x IN null` is null rather than false in Cypher.
func (g ResourceGrant) graphParams(params map[string]any) map[string]any {
	scopes, repos := cleanIDs(g.AllowedScopeIDs), cleanIDs(g.AllowedRepositoryIDs)
	params[paramAllScopes] = g.AllScopes
	params[paramAllowedScopes] = scopes
	params[paramAllowedRepoIDs] = repos
	params[paramGrantIDs] = cleanIDs(append(append([]string{}, scopes...), repos...))
	return params
}

// allowsID reports whether id is in the grant union; an unscoped grant
// allows every id. It is the Go form of `id IN $grant_ids`.
func (g ResourceGrant) allowsID(id string) bool {
	if g.AllScopes {
		return true
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return false
	}
	for _, ids := range [][]string{g.AllowedRepositoryIDs, g.AllowedScopeIDs} {
		for _, granted := range ids {
			if strings.TrimSpace(granted) == id {
				return true
			}
		}
	}
	return false
}

// cleanIDs returns the sorted, deduplicated non-empty trimmed ids, never nil.
func cleanIDs(ids []string) []string {
	seen := make(map[string]struct{}, len(ids))
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if _, dup := seen[id]; id == "" || dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// hopGrant is the ownership rule a topology neighbor is admitted by. Each
// rule renders one fixed predicate over the neighbor (m) and the hop's last
// edge (rl); grantPredicates holds them.
type hopGrant int

const (
	// grantAnchor admits a property-match neighbor (no edge) through the
	// anchor, which the grant-bound live-object lookup already admitted. The
	// hop matches cluster_id: a.cluster_id, and a live object's scope_id is a
	// function of its cluster_id (kuberneteslive ClusterScopeID), so the
	// neighbor is in the anchor's scope.
	grantAnchor hopGrant = iota
	// grantClusterEdge admits an in-cluster neighbor by its last edge's
	// scope_id, or its own where it carries one. KubernetesWorkload and
	// KubernetesNamespace carry no scope_id; every topology and correlation
	// edge does. RUNS_IMAGE uses this rule too: the image node shows only the
	// digest the anchor row already lists.
	grantClusterEdge
	// grantNodeScope admits a neighbor by its own scope_id
	// (SecretsIAMServiceAccount, written under the cluster scope).
	grantNodeScope
	// grantRepository admits a Repository by its id.
	grantRepository
	// grantWorkloadInstance admits a WorkloadInstance by repo_id, or by a
	// DEPLOYMENT_SOURCE edge to a granted Repository (ownership
	// ClassWorkloadInstance). The bridge edge's scope does not admit it.
	grantWorkloadInstance
	// grantCloudResource admits a CloudResource by the source cloud
	// collector scope_id its canonical writers stamp (#12427), tested
	// against $allowed_scope_ids only, or when a WorkloadInstance with a
	// granted repo_id USES it, mirroring ownership.CloudResourceOwnerCypher.
	// A node written before the stamp carries no scope_id and is admitted
	// through the USES arm alone. The scope is the #5007 owner-ledger
	// winner's, so a caller granted only a losing contributor's scope does
	// not see the node by scope. No writer sets CloudResource.owning_repo_id,
	// so the rule has no repository-property arm. The Kubernetes bridge
	// edge's scope never admits it.
	grantCloudResource
	// grantDNSRecord admits a DNSRecord by its scope_id, by a granted
	// owning_repo_id, or, only when owning_repo_id is unset, by a ROUTES_TO
	// target CloudResource with a granted USES owner. The owning_repo_id arm
	// is live: the DNS reducer copies the target or zone AWS resource's
	// eshu:repo_id tag into it (reducer/cloud/dns resolve.go, extract.go) and
	// the DNS writer sets it (storage/cypher/cloud/dns/writer.go). The other
	// ownership.DNSRecordOwnerCypher arms are not applied and fail closed.
	grantDNSRecord
)

// grantPredicates renders each rule over m and rl. The predicates are
// null-safe (coalesce, EXISTS), so NOT(predicate) is never null and a
// neighbor is always either admitted or withheld.
var grantPredicates = map[hopGrant]string{
	grantClusterEdge: "(coalesce(rl.scope_id, '') IN $grant_ids OR coalesce(m.scope_id, '') IN $grant_ids)",
	grantNodeScope:   "coalesce(m.scope_id, '') IN $grant_ids",
	grantRepository:  "coalesce(m.id, '') IN $grant_ids",
	grantWorkloadInstance: "(coalesce(m.repo_id, '') IN $grant_ids OR EXISTS { MATCH (m)-[:" + string(edgetype.DeploymentSource) +
		"]->(r:Repository) WHERE r.id IN $grant_ids })",
	grantCloudResource: "((coalesce(m.scope_id, '') <> '' AND coalesce(m.scope_id, '') IN $allowed_scope_ids) OR EXISTS { MATCH (m)<-[:" + string(edgetype.Uses) +
		"]-(owner:WorkloadInstance) WHERE owner.repo_id IN $grant_ids })",
	grantDNSRecord: "(coalesce(m.scope_id, '') IN $allowed_scope_ids" +
		" OR (coalesce(m.owning_repo_id, '') <> '' AND m.owning_repo_id IN $allowed_repository_ids)" +
		" OR (coalesce(m.owning_repo_id, '') = '' AND EXISTS { MATCH (m)-[:" + string(edgetype.RoutesTo) +
		"]->(:CloudResource)<-[:" + string(edgetype.Uses) + "]-(owner:WorkloadInstance) WHERE owner.repo_id IN $grant_ids }))",
}
