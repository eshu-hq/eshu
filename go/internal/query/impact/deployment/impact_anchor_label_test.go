// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package deployment

import (
	"fmt"
	"strings"
	"testing"
)

// assertNoImpactLabelDisjunction fails when a by-id anchor uses the label
// disjunction (`A|B|C`), which matches zero rows on the pinned NornicDB build.
func assertNoImpactLabelDisjunction(t *testing.T, cypher string) {
	t.Helper()
	if strings.Contains(cypher, impactAnchorLabelDisjunction) {
		t.Fatalf("by-id anchor must use per-label inline-property anchors, not the label disjunction: %s", cypher)
	}
}

// TestImpactAnchorResolveCypherIsPerLabelUnion guards the #5286 fix: the by-id
// label resolver must be a CALL{UNION} of per-label inline-property anchors, not
// a label-disjunction anchor (which matches zero rows on the pinned NornicDB).
func TestImpactAnchorResolveCypherIsPerLabelUnion(t *testing.T) {
	t.Parallel()

	// The resolver must be a CALL{UNION} of per-label inline-property anchors,
	// never the label disjunction, and never a `WHERE n.id` predicate that would
	// reintroduce the disjunction-shaped scan.
	resolve := impactAnchorResolveCypher("start_id")
	if !strings.Contains(resolve, "coalesce(n.resource_type, '') <> 'aws_appsync_api_key' AND coalesce(n.data_type, '') <> 'aws_appsync_api_key'") {
		t.Fatalf("CloudResource anchor resolution must suppress legacy API keys: %s", resolve)
	}
	assertNoImpactLabelDisjunction(t, resolve)
	if !strings.Contains(resolve, "CALL {") {
		t.Errorf("resolve must wrap the per-label union in CALL {}: %s", resolve)
	}
	if strings.Contains(resolve, "WHERE") && strings.Contains(resolve, ".id =") {
		t.Errorf("resolve must anchor by inline property, not a WHERE id predicate: %s", resolve)
	}
	// Every high-cardinality label must anchor only on properties backed by a
	// schema index or uniqueness constraint (#12461) — never unindexed {id:}
	// scans on uid-keyed labels or unindexed {name:} scans.
	wantMatches := []string{
		"MATCH (n:CloudResource {uid: $start_id})",
		"MATCH (n:CloudResource {arn: $start_id})",
		"MATCH (n:CloudResource {resource_id: $start_id})",
		"MATCH (n:CloudResource {name: $start_id})",
		"MATCH (n:ContainerImage {uid: $start_id})",
		"MATCH (n:ContainerImage {digest: $start_id})",
		"MATCH (n:TerraformStateResource {uid: $start_id})",
		"MATCH (n:TerraformStateResource {address: $start_id})",
		"MATCH (n:TerraformStateResource {name: $start_id})",
		"MATCH (n:TerraformResource {uid: $start_id})",
		"MATCH (n:TerraformResource {name: $start_id})",
		"MATCH (n:KubernetesWorkload {uid: $start_id})",
		"MATCH (n:Workload {id: $start_id})",
		"MATCH (n:Workload {name: $start_id})",
		"MATCH (n:WorkloadInstance {id: $start_id})",
		"MATCH (n:Repository {id: $start_id})",
		"MATCH (n:Repository {name: $start_id})",
		"MATCH (n:DNSRecord {uid: $start_id})",
		"MATCH (n:DNSRecord {record_name: $start_id})",
		"MATCH (n:DNSRecord {normalized_record_name: $start_id_normalized})",
	}
	for _, want := range wantMatches {
		if !strings.Contains(resolve, want) {
			t.Errorf("resolve missing indexed anchor %q:\n%s", want, resolve)
		}
	}
	forbiddenUnindexed := []string{
		"MATCH (n:CloudResource {id:",
		"MATCH (n:ContainerImage {id:",
		"MATCH (n:ContainerImage {name:",
		"MATCH (n:TerraformStateResource {id:",
		"MATCH (n:TerraformResource {id:",
		"MATCH (n:TerraformModule {id:",
		"MATCH (n:TerraformModule {name:",
		"MATCH (n:TerraformOutput {id:",
		"MATCH (n:TerraformOutput {name:",
		"MATCH (n:KubernetesWorkload {id:",
		"MATCH (n:KubernetesWorkload {name:",
		"MATCH (n:WorkloadInstance {name:",
		"MATCH (n:DataAsset {id:",
		"MATCH (n:DataAsset {name:",
		"MATCH (n:Endpoint {name:",
		"MATCH (n:EvidenceArtifact {name:",
		"MATCH (n:CloudAction {name:",
		"MATCH (n:Platform {name:",
	}
	for _, forbidden := range forbiddenUnindexed {
		if strings.Contains(resolve, forbidden) {
			t.Errorf("resolve must not emit unindexed label scan %q:\n%s", forbidden, resolve)
		}
	}
	candidates := impactAnchorCandidatesCypher("start_id")
	for _, branch := range strings.Split(candidates, "\nUNION\n") {
		if !strings.Contains(branch, "LIMIT $candidate_limit") {
			t.Errorf("candidate union branch must bound per-branch fan-out with LIMIT $candidate_limit:\n%s", branch)
		}
		if strings.Contains(branch, "coalesce(n.uid, n.id, '') AS uid") {
			t.Errorf("candidate union branch must project raw n.uid AS uid without coalescing n.id (uid-less nodes must keep {id:} anchoring):\n%s", branch)
		}
		if !strings.Contains(branch, "n.uid AS uid") {
			t.Errorf("candidate union branch must project raw n.uid AS uid:\n%s", branch)
		}
	}
	if strings.Contains(resolve, "coalesce(n.uid, n.id, '') AS uid") {
		t.Errorf("single-row anchor resolve must project raw n.uid AS uid without coalescing n.id:\n%s", resolve)
	}

	// The traversal anchors a single resolved label inline (no disjunction) and
	// projects the raw relationships(path) list to a Repository target.
	traversal := fmt.Sprintf(ImpactRepoPathCypher, "(start:Repository {id: $start_id})", 8)
	assertNoImpactLabelDisjunction(t, traversal)
	if strings.Count(traversal, "MATCH") != 1 {
		t.Errorf("traversal must be a single anchoring MATCH: %s", traversal)
	}
	if !strings.Contains(traversal, "relationships(path) AS rels") || !strings.Contains(traversal, "(repo:Repository)") {
		t.Errorf("traversal must project relationships(path) to a Repository target: %s", traversal)
	}
}

// TestImpactAnchorLabelDisjunctionIncludesTerraformResource proves that
// TerraformResource is present in the impact anchor label disjunction.
// TerraformResource nodes are written with SET r.id = row.uid
// (go/internal/storage/cypher/tfstate_canonical_writer.go) so callers that
// pass a TerraformResource uid as start_id must resolve to a non-empty anchor.
// The prior unlabeled MATCH found them; the labeled disjunction must too.
func TestImpactAnchorLabelDisjunctionIncludesTerraformResource(t *testing.T) {
	t.Parallel()
	if !strings.Contains(impactAnchorLabelDisjunction, "TerraformResource") {
		t.Fatalf("impactAnchorLabelDisjunction must include TerraformResource (its .id is set to row.uid by tfstate_canonical_writer); got: %s", impactAnchorLabelDisjunction)
	}
}

// TestImpactAnchorLabelDisjunctionIncludesTerraformOutput proves TerraformOutput
// is present. TerraformOutput nodes are written with SET o.id = row.uid
// (go/internal/storage/cypher/tfstate_canonical_writer.go) so they share the
// same id-via-uid pattern as TerraformResource.
func TestImpactAnchorLabelDisjunctionIncludesTerraformOutput(t *testing.T) {
	t.Parallel()
	if !strings.Contains(impactAnchorLabelDisjunction, "TerraformOutput") {
		t.Fatalf("impactAnchorLabelDisjunction must include TerraformOutput (its .id is set to row.uid by tfstate_canonical_writer); got: %s", impactAnchorLabelDisjunction)
	}
}

// TestImpactAnchorLabelDisjunctionIncludesKubernetesWorkload proves
// KubernetesWorkload is present. KubernetesWorkload nodes are written with
// SET w.id = row.uid (go/internal/storage/cypher/kubernetes/workload.go)
// so callers that pass a KubernetesWorkload uid as start_id must resolve.
func TestImpactAnchorLabelDisjunctionIncludesKubernetesWorkload(t *testing.T) {
	t.Parallel()
	if !strings.Contains(impactAnchorLabelDisjunction, "KubernetesWorkload") {
		t.Fatalf("impactAnchorLabelDisjunction must include KubernetesWorkload (its .id is set to row.uid by kubernetes/workload.go); got: %s", impactAnchorLabelDisjunction)
	}
}
