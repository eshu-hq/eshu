// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package materializededges

import (
	"fmt"
	"path/filepath"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	awscloud "github.com/eshu-hq/eshu/go/internal/reducer/aws/cloud"
	"github.com/eshu-hq/eshu/go/tools/internal/ifa"
)

// cloudResourceContainerImageFamily is the materialized-edge family key this
// guard asserts (#6228), matching the key registered in
// cypher.singleTypeMaterializedEdgeFamilies and the domain
// `eshu-ifa assert-edges -domain <family>` addresses.
const cloudResourceContainerImageFamily = "cloud_resource_container_image"

// cloudResourceContainerImageRawToGraphType maps closed extractor row
// relationship_type tokens to the graph relationship types
// CloudResourceContainerImageEdgeWriter materializes.
var cloudResourceContainerImageRawToGraphType = map[string]string{
	"lambda_function_uses_image": "AWS_lambda_function_uses_image",
	"RUNS_IMAGE":                 "RUNS_IMAGE",
}

// cloudResourceContainerImageResolutionMode is the writer's only resolution
// mode, stamped on every row: the two-MATCH-MERGE target is always an exact
// registry+repository@digest reference, never a derived or tag-resolved one.
// Pinning the single mode catches a future second mode silently changing
// what the rows claim.
const cloudResourceContainerImageResolutionMode = "container_image_digest"

// cloudResourceContainerImageExpectedEdgesRelPath is the family's
// hand-derived expected-edge fixture, repoRoot-anchored.
const cloudResourceContainerImageExpectedEdgesRelPath = "go/tools/internal/ifa/testdata/cloudresourcecontainerimage/ifa-cloud-resource-container-image-family-expected-edges.json"

// cloudResourceContainerImageExpectedEdgesPath joins repoRoot onto the
// family's expected-edge fixture.
func cloudResourceContainerImageExpectedEdgesPath(repoRoot string) string {
	return filepath.Join(repoRoot, cloudResourceContainerImageExpectedEdgesRelPath)
}

// resolveCloudResourceContainerImageMaterializedEdges is
// cloud_resource_container_image's named vacuity guard (#6228).
//
// Like s3_logs_to, this family's extractor already emits exactly the rows
// the write template UNWINDs, so the rows-to-edges mapping is one-for-one
// with no routing predicate to reproduce. What the fixture proves instead
// is the extractor's resolution behaviour: two Lambda functions resolve the
// same exact digest reference against scanned nodes — fanning out to one
// edge per function since the dedup key is (source, target) — while a
// tag-only ECS reference (EXACT-ONLY policy), a digest-less zip function, an
// unparseable tag-only ref, an unscanned ghost function, and a foreign verb
// each resolve to nothing rather than to a fabricated edge. The raw verb
// and the resolution mode are pinned on every row (closed-vocabulary and
// single-mode contracts).
//
// The Odù's facts are partitioned by fact kind with the same two-case split
// the handler's own load uses (resources vs relationships, everything else
// dropped), not a guard-side copy of richer logic. A quarantined fact is
// fatal rather than skipped, for the same reason as every sibling guard: a
// fixture that stopped decoding against the aws_resource / aws_relationship
// contract cannot prove the set it names, and the surviving facts would
// understate its own claim.
func resolveCloudResourceContainerImageMaterializedEdges(odu ifa.Odu, expectedEdgesPath string) (bool, string) {
	expected, registry, problem := loadDirectFamilyExpectedEdges(
		expectedEdgesPath, cloudResourceContainerImageFamily, odu.Name,
	)
	if problem != "" {
		return false, problem
	}

	if len(odu.Facts) == 0 {
		return false, fmt.Sprintf("odù %q: carries no facts", odu.Name)
	}
	var resources, relationships []facts.Envelope
	for _, env := range odu.Facts {
		switch env.FactKind {
		case cloud.AWSResourceFactKind:
			resources = append(resources, env)
		case cloud.AWSRelationshipFactKind:
			relationships = append(relationships, env)
		}
	}
	rows, _, quarantined, err := awscloud.ExtractAWSCloudImageEdgeRows(resources, relationships)
	if err != nil {
		return false, fmt.Sprintf("odù %q: ExtractAWSCloudImageEdgeRows failed: %v", odu.Name, err)
	}
	if len(quarantined) > 0 {
		return false, fmt.Sprintf("odù %q: %d fact(s) quarantined by the decoder; the fixture no longer validates against the aws_resource / aws_relationship contract, so any edge set derived from the survivors understates what it claims to prove", odu.Name, len(quarantined))
	}
	if len(rows) == 0 {
		return false, fmt.Sprintf("odù %q: ExtractAWSCloudImageEdgeRows produced zero rows; this fixture cannot prove anything", odu.Name)
	}
	for index, row := range rows {
		rawType := anyToStringValue(row["relationship_type"])
		if _, ok := cloudResourceContainerImageRawToGraphType[rawType]; !ok {
			return false, fmt.Sprintf("odù %q: row %d carries relationship_type %q, outside closed cloud_resource_container_image vocabulary; the writer would reject it at write time rather than materialize it", odu.Name, index, rawType)
		}
		if got := anyToStringValue(row["resolution_mode"]); got != cloudResourceContainerImageResolutionMode {
			return false, fmt.Sprintf("odù %q: row %d carries resolution_mode %q, want %q (the writer's single-mode contract)", odu.Name, index, got, cloudResourceContainerImageResolutionMode)
		}
	}

	actual := cloudResourceContainerImageRowsToExpectedEdges(rows)
	if mismatch := compareDirectFamilyExpectedEdges(odu.Name, cloudResourceContainerImageFamily, expected, actual); mismatch != "" {
		return false, mismatch
	}
	return true, fmt.Sprintf(
		"odù %q: ExtractAWSCloudImageEdgeRows reproduces the expected %d-edge set exactly across all %d registry type(s) and %d fact envelope(s); the tag-only, digest-less, unparseable, ghost-source and foreign-verb facts produced no spurious rows",
		odu.Name, len(expected), len(registry), len(odu.Facts),
	)
}

func cloudResourceContainerImageRowsToExpectedEdges(rows []map[string]any) []ExpectedEdge {
	edges := make([]ExpectedEdge, 0, len(rows))
	for _, row := range rows {
		rawType := anyToStringValue(row["relationship_type"])
		graphType := cloudResourceContainerImageRawToGraphType[rawType]
		edge := ExpectedEdge{
			RelationshipType: graphType,
			SourceEntityID:   anyToStringValue(row["source_uid"]),
			TargetEntityID:   anyToStringValue(row["target_uid"]),
			Properties: map[string]string{
				"resolution_mode": anyToStringValue(row["resolution_mode"]),
			},
		}
		edges = append(edges, edge)
	}
	return edges
}
