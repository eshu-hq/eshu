// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package supplychain

import (
	graphmodel "github.com/eshu-hq/eshu/go/internal/contract/model/supply"
)

// labelContainerImageIndex is the OCI writer's label for a multi-arch image
// index (oci_registry_canonical_writer.go). A single-platform manifest is a
// :ContainerImage; an exact image digest anchors on either.
const labelContainerImageIndex = "ContainerImageIndex"

// anchorKeys names the exact identity property each anchor label is matched
// on. Every one is backed by a unique constraint or an index in
// internal/graph: ContainerImage.digest (container_image_digest index; digest
// is content identity, so every node with the digest is the same image),
// ContainerImageIndex.digest (container_image_index_digest index),
// Repository.id, Environment.name, AdvisoryGroup.id, Package.uid.
// PackageVersion is matched on package_id and version with an ambiguity
// guard; see componentVersionMergeCypher.
var anchorKeys = map[string]string{
	graphmodel.AnchorContainerImage: "digest",
	labelContainerImageIndex:        "digest",
	graphmodel.AnchorRepository:     "id",
	graphmodel.AnchorEnvironment:    "name",
	graphmodel.AnchorAdvisoryGroup:  "id",
	graphmodel.AnchorPackage:        "uid",
}

// edgeSpec is one edge a node label owns. Inbound edges run from the anchor
// to the node; outbound edges run from the node to the anchor.
type edgeSpec struct {
	rel         string
	targetLabel string
	inbound     bool
}

// labelSpec is the closed vocabulary of one node label: the only property
// keys the writer will store (the metadata-only redaction fence) and the only
// edges the node owns.
type labelSpec struct {
	label      string
	family     string
	properties map[string]struct{}
	edges      []edgeSpec
}

func keys(names ...string) map[string]struct{} {
	out := make(map[string]struct{}, len(names))
	for _, name := range names {
		out[name] = struct{}{}
	}
	return out
}

// labelSpecs is ordered: the writer processes a family's labels in this
// order, which keeps lock acquisition order stable across writes.
var labelSpecs = []labelSpec{
	{
		label:  graphmodel.LabelSBOMDocument,
		family: graphmodel.FamilySBOMAttestation,
		properties: keys("attachment_status", "document_digest", "format", "spec_version",
			"verification_status", "parse_status", "subject_digest"),
		edges: []edgeSpec{{rel: graphmodel.RelHasSBOM, targetLabel: graphmodel.AnchorContainerImage, inbound: true}},
	},
	{
		label:  graphmodel.LabelAttestation,
		family: graphmodel.FamilySBOMAttestation,
		properties: keys("attachment_status", "document_digest", "format", "spec_version",
			"verification_status", "parse_status", "subject_digest", "predicate_type", "builder_id"),
		edges: []edgeSpec{{rel: graphmodel.RelHasAttestation, targetLabel: graphmodel.AnchorContainerImage, inbound: true}},
	},
	{
		label:  graphmodel.LabelCIRun,
		family: graphmodel.FamilyCICD,
		properties: keys("provider", "run_id", "run_attempt", "run_number", "repository_id", "workflow_name",
			"workflow_path", "event", "status", "result", "branch", "commit_sha", "url", "started_at", "updated_at"),
		edges: []edgeSpec{
			{rel: graphmodel.RelRunsPipeline, targetLabel: graphmodel.AnchorRepository, inbound: true},
			{rel: graphmodel.RelProducesImage, targetLabel: graphmodel.AnchorContainerImage},
		},
	},
	{
		label:  graphmodel.LabelCIDeployment,
		family: graphmodel.FamilyCICD,
		properties: keys("provider", "deployment_id", "repository_id", "environment", "original_environment",
			"commit_sha", "ref", "task", "state", "status_id", "production_environment", "transient_environment",
			"created_at", "updated_at"),
		edges: []edgeSpec{
			{rel: graphmodel.RelRunsPipeline, targetLabel: graphmodel.AnchorRepository, inbound: true},
			{rel: graphmodel.RelDeployedToEnvironment, targetLabel: graphmodel.AnchorEnvironment},
		},
	},
	{
		label:  graphmodel.LabelSecurityAlert,
		family: graphmodel.FamilySecurityAlert,
		// Metadata only. No summary, description, message, snippet, secret
		// value, or free-text comment key exists here, so the writer refuses
		// a node that carries one.
		properties: keys("alert_kind", "provider", "repository_id", "provider_repository_id", "provider_alert_id", "provider_alert_number",
			"state", "severity", "package_id", "package_name", "ecosystem", "manifest_path", "dependency_scope",
			"vulnerable_range", "patched_version", "cve_ids", "ghsa_ids", "source_url", "created_at", "updated_at",
			"fixed_at", "dismissed_at", "rule_id", "rule_name", "rule_severity", "cwes", "tool_name",
			"tool_version", "category", "dismissed_reason", "file_path", "start_line", "end_line", "commit_sha",
			"ref", "secret_type", "secret_type_display_name", "validity", "resolution",
			"push_protection_bypassed", "publicly_leaked", "multi_repo", "location_type", "resolved_at"),
		edges: []edgeSpec{
			{rel: graphmodel.RelFlagsRepository, targetLabel: graphmodel.AnchorRepository},
			{rel: graphmodel.RelReferencesAdvisory, targetLabel: graphmodel.AnchorAdvisoryGroup},
		},
	},
}

func specFor(label string) (labelSpec, bool) {
	for _, spec := range labelSpecs {
		if spec.label == label {
			return spec, true
		}
	}
	return labelSpec{}, false
}

func (s labelSpec) edge(rel, targetLabel string) (edgeSpec, bool) {
	for _, e := range s.edges {
		if e.rel == rel && e.targetLabel == targetLabel {
			return e, true
		}
	}
	return edgeSpec{}, false
}

func (s labelSpec) relTypes() []string {
	out := make([]string, 0, len(s.edges))
	for _, e := range s.edges {
		out = append(out, e.rel)
	}
	return out
}

// imageTargets returns the physical labels an edge's anchor label is seeked
// on. An image digest anchor is seeked on :ContainerImage and on
// :ContainerImageIndex, one explicit statement per label, each through its
// own digest index, so a multi-arch digest is anchored and no statement
// scans a label. Every other anchor has one label.
func imageTargets(targetLabel string) []string {
	if targetLabel == graphmodel.AnchorContainerImage {
		return []string{graphmodel.AnchorContainerImage, labelContainerImageIndex}
	}
	return []string{targetLabel}
}
