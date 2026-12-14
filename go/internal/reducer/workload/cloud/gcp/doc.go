// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package gcp extracts canonical (WorkloadInstance)-[:USES]->(CloudResource)
// rows from gcp_cloud_resource facts (#12263). The reducer's workload cloud
// relationship handler calls [ExtractRows] next to its aws_resource
// extractor and writes both through the same MATCH-only edge writer.
//
// The anchor is the resource's own labels attribute and nothing else: the
// eshu-workload label names the workload (as the workload:<name> handle) and
// eshu-environment names the environment. Both values must match the GCP
// label grammar ^[a-z0-9][a-z0-9_-]{0,62}$; a collector redaction marker or
// any other value is skipped as anchor_redacted_or_invalid. A labels value
// that is not a string map quarantines the fact as input_invalid.
//
// Facts are grouped by CloudResource uid, computed the way the GCP resource
// materialization computes it. A uid whose facts name more than one workload
// or environment is ambiguous_anchor and writes nothing. Rows carry
// relationship_basis gcp_resource_label_anchor, resolution_mode
// explicit_workload_anchor, and service_anchor_source label:eshu-workload, and
// never workload_repository_id.
package gcp
