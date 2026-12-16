// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownership

import (
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/graph/edgetype"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

const (
	// anchorBranchLimit bounds each indexed UNION arm per selector in Leg 1
	// (MaxCandidates + 2) so high-fanout resource names never explode row counts.
	anchorBranchLimit = MaxCandidates + 2
	// anchorTotalLimit caps total rows returned by Leg 1 across a 100-selector batch.
	anchorTotalLimit = MaxResources * anchorBranchLimit
	// provenanceRowLimit caps total provenance rows returned by Leg 2 across a batch.
	provenanceRowLimit = 5000
	// repositorySelectorRowLimit bounds Leg 3 graph repository selector fallback reads.
	repositorySelectorRowLimit = 1000
	// codeownersHydrationEdgeCap bounds Leg 4 DECLARES_CODEOWNER edge hydration
	// (probed with +1 so overflow is explicitly detected).
	codeownersHydrationEdgeCap = 10000
)

// AnchorCloudResourcesCypher builds the Leg 1 batched indexed anchor lookup
// across CloudResource (uid, arn, resource_id, name) and OciRegistryRepository
// (uid). Every UNION branch anchors strictly on a schema-backed uniqueness
// constraint or property index (go/internal/graph/schema_tables*.go) and bounds
// per-selector fan-out via $branch_limit.
func AnchorCloudResourcesCypher(
	selectors []string,
	branchLimit int,
	totalLimit int,
) (string, map[string]any) {
	params := map[string]any{
		"selectors":    selectors,
		"branch_limit": branchLimit,
		"limit":        totalLimit,
	}
	return `UNWIND $selectors AS target_selector
CALL {
  WITH target_selector
  MATCH (n:CloudResource {uid: target_selector})
  RETURN 'CloudResource' AS node_label,
         n.uid AS uid,
         coalesce(n.resource_type, '') AS resource_type,
         CASE WHEN coalesce(n.display_name, '') <> '' THEN n.display_name ELSE coalesce(n.name, '') END AS name,
         coalesce(n.arn, '') AS arn,
         coalesce(n.resource_id, '') AS resource_id,
         coalesce(n.account_id, '') AS account_id,
         coalesce(n.region, '') AS region,
         coalesce(n.owning_repo_id, '') AS owning_repo_id
  LIMIT $branch_limit
  UNION
  WITH target_selector
  MATCH (n:CloudResource {arn: target_selector})
  RETURN 'CloudResource' AS node_label,
         n.uid AS uid,
         coalesce(n.resource_type, '') AS resource_type,
         CASE WHEN coalesce(n.display_name, '') <> '' THEN n.display_name ELSE coalesce(n.name, '') END AS name,
         coalesce(n.arn, '') AS arn,
         coalesce(n.resource_id, '') AS resource_id,
         coalesce(n.account_id, '') AS account_id,
         coalesce(n.region, '') AS region,
         coalesce(n.owning_repo_id, '') AS owning_repo_id
  LIMIT $branch_limit
  UNION
  WITH target_selector
  MATCH (n:CloudResource {resource_id: target_selector})
  RETURN 'CloudResource' AS node_label,
         n.uid AS uid,
         coalesce(n.resource_type, '') AS resource_type,
         CASE WHEN coalesce(n.display_name, '') <> '' THEN n.display_name ELSE coalesce(n.name, '') END AS name,
         coalesce(n.arn, '') AS arn,
         coalesce(n.resource_id, '') AS resource_id,
         coalesce(n.account_id, '') AS account_id,
         coalesce(n.region, '') AS region,
         coalesce(n.owning_repo_id, '') AS owning_repo_id
  LIMIT $branch_limit
  UNION
  WITH target_selector
  MATCH (n:CloudResource {name: target_selector})
  RETURN 'CloudResource' AS node_label,
         n.uid AS uid,
         coalesce(n.resource_type, '') AS resource_type,
         CASE WHEN coalesce(n.display_name, '') <> '' THEN n.display_name ELSE coalesce(n.name, '') END AS name,
         coalesce(n.arn, '') AS arn,
         coalesce(n.resource_id, '') AS resource_id,
         coalesce(n.account_id, '') AS account_id,
         coalesce(n.region, '') AS region,
         coalesce(n.owning_repo_id, '') AS owning_repo_id
  LIMIT $branch_limit
  UNION
  WITH target_selector
  MATCH (n:OciRegistryRepository {uid: target_selector})
  RETURN 'OciRegistryRepository' AS node_label,
         n.uid AS uid,
         'oci_registry_repository' AS resource_type,
         coalesce(n.name, n.repository_name, '') AS name,
         coalesce(n.arn, '') AS arn,
         coalesce(n.repository_name, n.uid, '') AS resource_id,
         coalesce(n.account_id, '') AS account_id,
         coalesce(n.region, '') AS region,
         '' AS owning_repo_id
  LIMIT $branch_limit
}
RETURN target_selector AS matched_selector,
       node_label,
       uid,
       resource_type,
       name,
       arn,
       resource_id,
       account_id,
       region,
       owning_repo_id
ORDER BY matched_selector ASC, node_label ASC, uid ASC
LIMIT $limit`, params
}

const cloudResourceProvenanceCypherTemplate = `CALL {
  UNWIND $cloud_uids AS target_cloud_uid
  MATCH (c:CloudResource {uid: target_cloud_uid})
  CALL {
    WITH c
    MATCH (c)<-[:APPLIED_AS]-(:TerraformStateResource)<-[:MATCHES_STATE]-(t:TerraformResource)
    OPTIONAL MATCH (t)<-[:CONTAINS]-(:File)<-[:REPO_CONTAINS|CONTAINS]-(fr:Repository)
    WITH c, coalesce(fr.id, t.repo_id, '') AS candidate_repo_id, fr
    WHERE candidate_repo_id <> ''
    OPTIONAL MATCH (r:Repository {id: candidate_repo_id})
    RETURN c.uid AS resource_uid,
           'CloudResource' AS resource_label,
           %d AS tier_rank,
           '%s' AS match_basis,
           '%s' AS confidence,
           candidate_repo_id AS repository_id,
           coalesce(r.repo_slug, fr.repo_slug, '') AS repo_slug,
           coalesce(r.name, fr.name, '') AS repository_name,
           coalesce(r.remote_url, fr.remote_url, '') AS remote_url,
           [] AS evidence_kinds
    UNION
    WITH c
    MATCH (c)<-[:APPLIED_AS]-(:TerraformStateResource)<-[:TRACKS_STATE]-(b:TerraformBackend)
    OPTIONAL MATCH (b)<-[:CONTAINS]-(:File)<-[:REPO_CONTAINS|CONTAINS]-(fr:Repository)
    WITH c, coalesce(fr.id, b.repo_id, '') AS candidate_repo_id, fr
    WHERE candidate_repo_id <> ''
    OPTIONAL MATCH (r:Repository {id: candidate_repo_id})
    RETURN c.uid AS resource_uid,
           'CloudResource' AS resource_label,
           %d AS tier_rank,
           '%s' AS match_basis,
           '%s' AS confidence,
           candidate_repo_id AS repository_id,
           coalesce(r.repo_slug, fr.repo_slug, '') AS repo_slug,
           coalesce(r.name, fr.name, '') AS repository_name,
           coalesce(r.remote_url, fr.remote_url, '') AS remote_url,
           [] AS evidence_kinds
    UNION
    WITH c
    WITH c WHERE coalesce(c.owning_repo_id, '') <> ''
    OPTIONAL MATCH (r:Repository {id: c.owning_repo_id})
    RETURN c.uid AS resource_uid,
           'CloudResource' AS resource_label,
           %d AS tier_rank,
           '%s' AS match_basis,
           '%s' AS confidence,
           c.owning_repo_id AS repository_id,
           coalesce(r.repo_slug, '') AS repo_slug,
           coalesce(r.name, '') AS repository_name,
           coalesce(r.remote_url, '') AS remote_url,
           [] AS evidence_kinds
    UNION
    WITH c
    MATCH (c)-[:RUNS_IMAGE|AWS_lambda_function_uses_image]->(:ContainerImage)-[:BUILT_FROM]->(r:Repository)
    WHERE coalesce(r.id, '') <> ''
    RETURN c.uid AS resource_uid,
           'CloudResource' AS resource_label,
           %d AS tier_rank,
           '%s' AS match_basis,
           '%s' AS confidence,
           r.id AS repository_id,
           coalesce(r.repo_slug, '') AS repo_slug,
           coalesce(r.name, '') AS repository_name,
           coalesce(r.remote_url, '') AS remote_url,
           [] AS evidence_kinds
    UNION
    WITH c
    MATCH (c)-[:BUILT_FROM]->(r:Repository)
    WHERE coalesce(r.id, '') <> ''
    RETURN c.uid AS resource_uid,
           'CloudResource' AS resource_label,
           %d AS tier_rank,
           '%s' AS match_basis,
           '%s' AS confidence,
           r.id AS repository_id,
           coalesce(r.repo_slug, '') AS repo_slug,
           coalesce(r.name, '') AS repository_name,
           coalesce(r.remote_url, '') AS remote_url,
           [] AS evidence_kinds
    UNION
    WITH c
    MATCH (c)-[rel:%s]->(r:Repository)
    WHERE coalesce(r.id, '') <> ''
      AND coalesce(rel.source_confidence, 'derived') = 'derived'
    RETURN c.uid AS resource_uid,
           'CloudResource' AS resource_label,
           %d AS tier_rank,
           coalesce(rel.match_basis, '%s') AS match_basis,
           '%s' AS confidence,
           r.id AS repository_id,
           coalesce(r.repo_slug, '') AS repo_slug,
           coalesce(r.name, '') AS repository_name,
           coalesce(r.remote_url, '') AS remote_url,
           coalesce(rel.evidence_kinds, []) AS evidence_kinds%s
  }
  RETURN resource_uid,
         resource_label,
         tier_rank,
         match_basis,
         confidence,
         repository_id,
         repo_slug,
         repository_name,
         remote_url,
         evidence_kinds
  UNION
  UNWIND $oci_uids AS target_oci_uid
  MATCH (oci:OciRegistryRepository {uid: target_oci_uid})
  CALL {
    WITH oci
    MATCH (oci)-[:BUILT_FROM]->(r:Repository)
    WHERE coalesce(r.id, '') <> ''
    RETURN oci.uid AS resource_uid,
           'OciRegistryRepository' AS resource_label,
           %d AS tier_rank,
           '%s' AS match_basis,
           '%s' AS confidence,
           r.id AS repository_id,
           coalesce(r.repo_slug, '') AS repo_slug,
           coalesce(r.name, '') AS repository_name,
           coalesce(r.remote_url, '') AS remote_url,
           [] AS evidence_kinds
    UNION
    WITH oci
    MATCH (oci)-[rel:%s]->(r:Repository)
    WHERE coalesce(r.id, '') <> ''
      AND coalesce(rel.source_confidence, 'derived') = 'derived'
    RETURN oci.uid AS resource_uid,
           'OciRegistryRepository' AS resource_label,
           %d AS tier_rank,
           coalesce(rel.match_basis, '%s') AS match_basis,
           '%s' AS confidence,
           r.id AS repository_id,
           coalesce(r.repo_slug, '') AS repo_slug,
           coalesce(r.name, '') AS repository_name,
           coalesce(r.remote_url, '') AS remote_url,
           coalesce(rel.evidence_kinds, []) AS evidence_kinds
  }
  RETURN resource_uid,
         resource_label,
         tier_rank,
         match_basis,
         confidence,
         repository_id,
         repo_slug,
         repository_name,
         remote_url,
         evidence_kinds
}
RETURN resource_uid,
       resource_label,
       tier_rank,
       match_basis,
       confidence,
       repository_id,
       repo_slug,
       repository_name,
       remote_url,
       evidence_kinds
ORDER BY resource_uid ASC, tier_rank ASC, repository_id ASC, match_basis ASC
LIMIT $limit`

// CloudResourceProvenanceCypher builds the Leg 2 batched provenance read for
// matched CloudResource and OciRegistryRepository UIDs. Exact ownership legs
// (Tier 1a terraform_state_match, Tier 1b terraform_state_backend, Tier 2
// owning_repo_id, Tier 3 built_from) stay strictly tagged separately from
// Tier 6 DERIVED_OWNED_BY edges (edgetype.DerivedOwnedBy) so exact ownership
// always beats derived ownership in Go.
func CloudResourceProvenanceCypher(
	cloudUIDs []string,
	ociUIDs []string,
	rowLimit int,
) (string, map[string]any) {
	if cloudUIDs == nil {
		cloudUIDs = []string{}
	}
	if ociUIDs == nil {
		ociUIDs = []string{}
	}
	params := map[string]any{
		"cloud_uids": cloudUIDs,
		"oci_uids":   ociUIDs,
		"limit":      rowLimit,
	}
	derivedEdge := string(edgetype.DerivedOwnedBy)
	cypher := fmt.Sprintf(cloudResourceProvenanceCypherTemplate,
		tierTerraformStateMatch, MatchBasisTerraformStateMatch, ConfidenceExact,
		tierTerraformStateBackend, MatchBasisTerraformStateBackend, ConfidenceExact,
		tierOwningRepoID, MatchBasisOwningRepoID, ConfidenceExact,
		tierBuiltFrom, MatchBasisBuiltFrom, ConfidenceExact,
		tierBuiltFrom, MatchBasisBuiltFrom, ConfidenceExact,
		derivedEdge, tierDerived, MatchBasisDerivedOwnedBy, ConfidenceDerived,
		ec2ParentProvenanceUnionArms(),
		tierBuiltFrom, MatchBasisBuiltFrom, ConfidenceExact,
		derivedEdge, tierDerived, MatchBasisDerivedOwnedBy, ConfidenceDerived,
	)
	return cypher, params
}

// ec2ParentProvenanceUnionArms emits derived-tier UNION arms for ephemeral EC2
// instances inheriting exact Terraform/IaC ownership from their Launch Template
// or Auto Scaling Group (#12878). Every arm short-circuits non-EC2 resources
// before expanding edges, chains hop-by-hop WITH/WHERE clauses so Neo4j always
// plans Argument -> Expand(All) with zero NodeIndexScan/NodeHashJoin, runs
// strictly below direct exact and direct derived ownership
// (tierDerivedParent* > tierDerived), and marks confidence='derived'.
func ec2ParentProvenanceUnionArms() string {
	type parentPath struct {
		hopPrefix     string
		matchBasis    string
		evidenceKinds []string
	}
	paths := []parentPath{
		{
			hopPrefix: `    MATCH (c)-[:AWS_ec2_instance_uses_launch_template]->(p:CloudResource)
    WHERE coalesce(p.resource_type, '') = 'aws_ec2_launch_template'`,
			matchBasis:    MatchBasisEC2LaunchTemplateOwner,
			evidenceKinds: []string{"ec2_instance_uses_launch_template"},
		},
		{
			hopPrefix: `    MATCH (c)<-[:AWS_autoscaling_group_contains_instance]-(p:CloudResource)
    WHERE coalesce(p.resource_type, '') = 'aws_autoscaling_group'`,
			matchBasis:    MatchBasisEC2AutoScalingGroupOwner,
			evidenceKinds: []string{"autoscaling_group_contains_instance"},
		},
		{
			hopPrefix: `    MATCH (c)<-[:AWS_autoscaling_group_contains_instance]-(asg:CloudResource)
    WHERE coalesce(asg.resource_type, '') = 'aws_autoscaling_group'
    WITH c, asg
    MATCH (asg)-[:AWS_autoscaling_group_uses_launch_template]->(p:CloudResource)
    WHERE coalesce(p.resource_type, '') = 'aws_ec2_launch_template'`,
			matchBasis:    MatchBasisEC2LaunchTemplateOwner,
			evidenceKinds: []string{"autoscaling_group_contains_instance", "autoscaling_group_uses_launch_template"},
		},
	}

	var b strings.Builder
	for _, path := range paths {
		stateMatchKinds := cypherStringList(append(append([]string(nil), path.evidenceKinds...), MatchBasisTerraformStateMatch))
		stateBackendKinds := cypherStringList(append(append([]string(nil), path.evidenceKinds...), MatchBasisTerraformStateBackend))
		owningRepoKinds := cypherStringList(append(append([]string(nil), path.evidenceKinds...), MatchBasisOwningRepoID))

		fmt.Fprintf(&b, `
    UNION
    WITH c
    WITH c WHERE coalesce(c.resource_type, '') = 'aws_ec2_instance'
%s
    WITH c, p
    MATCH (p)<-[:APPLIED_AS]-(:TerraformStateResource)<-[:MATCHES_STATE]-(t:TerraformResource)
    OPTIONAL MATCH (t)<-[:CONTAINS]-(:File)<-[:REPO_CONTAINS|CONTAINS]-(fr:Repository)
    WITH c, coalesce(fr.id, t.repo_id, '') AS candidate_repo_id, fr
    WHERE candidate_repo_id <> ''
    OPTIONAL MATCH (r:Repository {id: candidate_repo_id})
    RETURN c.uid AS resource_uid,
           'CloudResource' AS resource_label,
           %d AS tier_rank,
           '%s' AS match_basis,
           '%s' AS confidence,
           candidate_repo_id AS repository_id,
           coalesce(r.repo_slug, fr.repo_slug, '') AS repo_slug,
           coalesce(r.name, fr.name, '') AS repository_name,
           coalesce(r.remote_url, fr.remote_url, '') AS remote_url,
           %s AS evidence_kinds
    UNION
    WITH c
    WITH c WHERE coalesce(c.resource_type, '') = 'aws_ec2_instance'
%s
    WITH c, p
    MATCH (p)<-[:APPLIED_AS]-(:TerraformStateResource)<-[:TRACKS_STATE]-(b:TerraformBackend)
    OPTIONAL MATCH (b)<-[:CONTAINS]-(:File)<-[:REPO_CONTAINS|CONTAINS]-(fr:Repository)
    WITH c, coalesce(fr.id, b.repo_id, '') AS candidate_repo_id, fr
    WHERE candidate_repo_id <> ''
    OPTIONAL MATCH (r:Repository {id: candidate_repo_id})
    RETURN c.uid AS resource_uid,
           'CloudResource' AS resource_label,
           %d AS tier_rank,
           '%s' AS match_basis,
           '%s' AS confidence,
           candidate_repo_id AS repository_id,
           coalesce(r.repo_slug, fr.repo_slug, '') AS repo_slug,
           coalesce(r.name, fr.name, '') AS repository_name,
           coalesce(r.remote_url, fr.remote_url, '') AS remote_url,
           %s AS evidence_kinds
    UNION
    WITH c
    WITH c WHERE coalesce(c.resource_type, '') = 'aws_ec2_instance'
%s
    WITH c, p WHERE coalesce(p.owning_repo_id, '') <> ''
    OPTIONAL MATCH (r:Repository {id: p.owning_repo_id})
    RETURN c.uid AS resource_uid,
           'CloudResource' AS resource_label,
           %d AS tier_rank,
           '%s' AS match_basis,
           '%s' AS confidence,
           p.owning_repo_id AS repository_id,
           coalesce(r.repo_slug, '') AS repo_slug,
           coalesce(r.name, '') AS repository_name,
           coalesce(r.remote_url, '') AS remote_url,
           %s AS evidence_kinds`,
			path.hopPrefix, tierDerivedParentStateMatch, path.matchBasis, ConfidenceDerived, stateMatchKinds,
			path.hopPrefix, tierDerivedParentStateBackend, path.matchBasis, ConfidenceDerived, stateBackendKinds,
			path.hopPrefix, tierDerivedParentOwningRepoID, path.matchBasis, ConfidenceDerived, owningRepoKinds,
		)
	}
	return b.String()
}

func cypherStringList(items []string) string {
	quoted := make([]string, len(items))
	for i, item := range items {
		quoted[i] = "'" + item + "'"
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}

// BatchRepositorySelectorsCypher builds the Leg 3 graph fallback query that
// resolves direct Repository selectors (canonical ID, name, org/repo slug,
// path, remote_url) when no ContentStore catalog is wired.
func BatchRepositorySelectorsCypher(
	selectors []string,
	access querycontract.RepositoryAccessFilter,
	limit int,
) (string, map[string]any) {
	params := map[string]any{
		"selectors": selectors,
		"limit":     limit,
	}
	var b strings.Builder
	b.WriteString("MATCH (r:Repository)\n")
	b.WriteString("WHERE (\n")
	b.WriteString("  r.id IN $selectors\n")
	b.WriteString("  OR r.name IN $selectors\n")
	b.WriteString("  OR r.path IN $selectors\n")
	b.WriteString("  OR r.local_path IN $selectors\n")
	b.WriteString("  OR r.remote_url IN $selectors\n")
	b.WriteString("  OR r.repo_slug IN $selectors\n")
	b.WriteString(")")
	if pred := access.GraphPredicate("r"); pred != "" {
		b.WriteString("\n " + pred)
	}
	b.WriteString("\nRETURN r.id AS id,\n       coalesce(r.name, '') AS name,\n       coalesce(r.path, '') AS path,\n       coalesce(r.local_path, '') AS local_path,\n       coalesce(r.remote_url, '') AS remote_url,\n       coalesce(r.repo_slug, '') AS repo_slug\nORDER BY r.id ASC\nLIMIT $limit")
	return b.String(), access.GraphParams(params)
}

// HydrateRepositoriesCodeownersCypher builds the Leg 4 batched query that
// hydrates Repository metadata and DECLARES_CODEOWNER rules for already-granted
// resolved repository IDs, anchored on the Repository.id uniqueness constraint.
func HydrateRepositoriesCodeownersCypher(
	repoIDs []string,
	edgeLimit int,
) (string, map[string]any) {
	params := map[string]any{
		"repo_ids": repoIDs,
		"limit":    edgeLimit,
	}
	return `UNWIND $repo_ids AS target_repo_id
MATCH (repo:Repository {id: target_repo_id})
WITH repo
OPTIONAL MATCH (repo)-[rel:DECLARES_CODEOWNER]->(team:CodeownerTeam)
WHERE coalesce(team.ref, '') <> ''
  AND coalesce(rel.pattern, '') <> ''
  AND coalesce(rel.source_path, '') <> ''
RETURN repo.id AS repository_id,
       coalesce(repo.name, '') AS repository_name,
       coalesce(repo.repo_slug, '') AS repo_slug,
       coalesce(repo.remote_url, '') AS remote_url,
       coalesce(rel.pattern, '') AS pattern,
       coalesce(rel.source_path, '') AS source_path,
       coalesce(rel.order_index, 0) AS order_index,
       coalesce(team.ref, '') AS owner_ref
ORDER BY repository_id ASC, order_index ASC, pattern ASC, owner_ref ASC
LIMIT $limit`, params
}
