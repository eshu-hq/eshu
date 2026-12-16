// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownership

import (
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/graph/edgetype"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

func TestAnchorCloudResourcesCypherIndexedAndBounded(t *testing.T) {
	t.Parallel()

	cypher, params := AnchorCloudResourcesCypher([]string{"arn:aws:ecr:us-east-1:123456789012:repository/orders"}, anchorBranchLimit, anchorTotalLimit)
	for _, want := range []string{
		"UNWIND $selectors AS target_selector",
		"MATCH (n:CloudResource {uid: target_selector})",
		"MATCH (n:CloudResource {arn: target_selector})",
		"MATCH (n:CloudResource {resource_id: target_selector})",
		"MATCH (n:CloudResource {name: target_selector})",
		"MATCH (n:OciRegistryRepository {uid: target_selector})",
		"CASE WHEN coalesce(n.display_name, '') <> '' THEN n.display_name ELSE coalesce(n.name, '') END AS name",
		"RETURN target_selector AS matched_selector",
		"LIMIT $branch_limit",
		"LIMIT $limit",
	} {
		if !strings.Contains(cypher, want) {
			t.Fatalf("AnchorCloudResourcesCypher missing %q:\n%s", want, cypher)
		}
	}
	returnSection := cypher[strings.LastIndex(cypher, "RETURN"):]
	if strings.Contains(returnSection, "AS target_selector") {
		t.Fatalf("AnchorCloudResourcesCypher must not reuse UNWIND variable as RETURN alias:\n%s", cypher)
	}
	if got := params["branch_limit"]; got != anchorBranchLimit {
		t.Fatalf("branch_limit = %v, want %d", got, anchorBranchLimit)
	}
	if got := params["limit"]; got != anchorTotalLimit {
		t.Fatalf("limit = %v, want %d", got, anchorTotalLimit)
	}
}

func TestCloudResourceProvenanceCypherIsolatesExactAndDerivedTiers(t *testing.T) {
	t.Parallel()

	cypher, params := CloudResourceProvenanceCypher([]string{"cr-1"}, []string{"oci-1"}, provenanceRowLimit)
	for _, want := range []string{
		"UNWIND $cloud_uids AS target_cloud_uid",
		"UNWIND $oci_uids AS target_oci_uid",
		"<-[:APPLIED_AS]-(:TerraformStateResource)<-[:MATCHES_STATE]-(t:TerraformResource)",
		"<-[:APPLIED_AS]-(:TerraformStateResource)<-[:TRACKS_STATE]-(b:TerraformBackend)",
		"WITH c WHERE coalesce(c.owning_repo_id, '') <> ''",
		"MATCH (c)-[:RUNS_IMAGE|AWS_lambda_function_uses_image]->(:ContainerImage)-[:BUILT_FROM]->(r:Repository)",
		"MATCH (c)-[rel:" + string(edgetype.DerivedOwnedBy) + "]->(r:Repository)",
		"coalesce(rel.source_confidence, 'derived') = 'derived'",
		"coalesce(rel.evidence_kinds, []) AS evidence_kinds",
		"WITH c WHERE coalesce(c.resource_type, '') = 'aws_ec2_instance'",
		"MATCH (c)-[:AWS_ec2_instance_uses_launch_template]->(p:CloudResource)",
		"WHERE coalesce(p.resource_type, '') = 'aws_ec2_launch_template'",
		"MATCH (c)<-[:AWS_autoscaling_group_contains_instance]-(p:CloudResource)",
		"WHERE coalesce(p.resource_type, '') = 'aws_autoscaling_group'",
		"MATCH (c)<-[:AWS_autoscaling_group_contains_instance]-(asg:CloudResource)",
		"WHERE coalesce(asg.resource_type, '') = 'aws_autoscaling_group'",
		"MATCH (asg)-[:AWS_autoscaling_group_uses_launch_template]->(p:CloudResource)",
		"'" + MatchBasisEC2LaunchTemplateOwner + "' AS match_basis",
		"'" + MatchBasisEC2AutoScalingGroupOwner + "' AS match_basis",
		"LIMIT $limit",
	} {
		if !strings.Contains(cypher, want) {
			t.Fatalf("CloudResourceProvenanceCypher missing %q:\n%s", want, cypher)
		}
	}
	if got := strings.Count(cypher, "WITH c WHERE coalesce(c.resource_type, '') = 'aws_ec2_instance'"); got != 9 {
		t.Fatalf("ec2 parent provenance guard count = %d, want 9:\n%s", got, cypher)
	}
	for _, wantRank := range []string{"65 AS tier_rank", "66 AS tier_rank", "67 AS tier_rank"} {
		if got := strings.Count(cypher, wantRank); got != 3 {
			t.Fatalf("parent tier %q count = %d, want 3:\n%s", wantRank, got, cypher)
		}
	}
	returnSection := cypher[strings.LastIndex(cypher, "RETURN"):]
	if strings.Contains(returnSection, "AS target_cloud_uid") || strings.Contains(returnSection, "AS target_oci_uid") {
		t.Fatalf("CloudResourceProvenanceCypher must not reuse UNWIND variables as RETURN aliases:\n%s", cypher)
	}
	if got := params["limit"]; got != provenanceRowLimit {
		t.Fatalf("limit = %v, want %d", got, provenanceRowLimit)
	}
}

func TestBatchRepositorySelectorsAndHydrateCodeownersCypher(t *testing.T) {
	t.Parallel()

	access := querycontract.RepositoryAccessFilter{
		AllowedRepositoryIDs: []string{"repository:r_a"},
	}
	repoCypher, repoParams := BatchRepositorySelectorsCypher([]string{"acme/orders"}, access, repositorySelectorRowLimit)
	for _, want := range []string{
		"MATCH (r:Repository)",
		"r.id IN $selectors",
		"r.repo_slug IN $selectors",
		"LIMIT $limit",
	} {
		if !strings.Contains(repoCypher, want) {
			t.Fatalf("BatchRepositorySelectorsCypher missing %q:\n%s", want, repoCypher)
		}
	}
	if _, ok := repoParams["selectors"]; !ok {
		t.Fatal("BatchRepositorySelectorsCypher missing selectors param")
	}

	coCypher, coParams := HydrateRepositoriesCodeownersCypher([]string{"repository:r_a"}, codeownersHydrationEdgeCap+1)
	for _, want := range []string{
		"UNWIND $repo_ids AS target_repo_id",
		"MATCH (repo:Repository {id: target_repo_id})",
		"OPTIONAL MATCH (repo)-[rel:DECLARES_CODEOWNER]->(team:CodeownerTeam)",
		"RETURN repo.id AS repository_id",
		"ORDER BY repository_id ASC, order_index ASC, pattern ASC, owner_ref ASC",
		"LIMIT $limit",
	} {
		if !strings.Contains(coCypher, want) {
			t.Fatalf("HydrateRepositoriesCodeownersCypher missing %q:\n%s", want, coCypher)
		}
	}
	returnSection := coCypher[strings.LastIndex(coCypher, "RETURN"):]
	if strings.Contains(returnSection, "AS target_repo_id") {
		t.Fatalf("HydrateRepositoriesCodeownersCypher must not reuse UNWIND variable as RETURN alias:\n%s", coCypher)
	}
	if got := coParams["limit"]; got != codeownersHydrationEdgeCap+1 {
		t.Fatalf("limit = %v, want %d", got, codeownersHydrationEdgeCap+1)
	}
}
