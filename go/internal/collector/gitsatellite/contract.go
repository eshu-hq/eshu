// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gitsatellite

import (
	"os"
	"os/exec"
	"strings"
	"time"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
)

const (
	// BinaryEnv overrides the path to the eshu-collector-git-satellite binary.
	BinaryEnv = "ESHU_COLLECTOR_GIT_SATELLITE_BINARY"
	// DefaultBinaryPath is the fallback satellite binary path when BinaryEnv is unset.
	DefaultBinaryPath = "/usr/local/bin/eshu-collector-git-satellite"
	// ComponentID is the canonical component package ID for eshu-collector-git.
	ComponentID = "dev.eshu.collector.git"
	// DefaultMaxFrameBytes matches the satellite's 16 MiB NDJSON frame budget.
	DefaultMaxFrameBytes int64 = 16 << 20
	// DefaultStreamBuffer sizes the in-flight fact envelope channel between the
	// satellite stdout reader and the ingestion committer.
	DefaultStreamBuffer = 256
	// DefaultReadinessTimeout bounds `<binary> version --json` when ctx has no deadline.
	DefaultReadinessTimeout = 15 * time.Second
	// maxStderrCaptureBytes bounds stderr retained for error diagnostics.
	maxStderrCaptureBytes = 16 << 10
)

// ResolveBinaryPath resolves the satellite binary path from getenv. When
// unset or blank, it prefers DefaultBinaryPath if present on disk, then falls
// back to PATH lookup for eshu-collector-git-satellite, and finally returns
// DefaultBinaryPath so readiness fails closed with the canonical installed path.
func ResolveBinaryPath(getenv func(string) string) string {
	return resolveBinaryPathWith(getenv, os.Stat, exec.LookPath)
}

func resolveBinaryPathWith(
	getenv func(string) string,
	stat func(string) (os.FileInfo, error),
	lookPath func(string) (string, error),
) string {
	if getenv != nil {
		if configured := strings.TrimSpace(getenv(BinaryEnv)); configured != "" {
			return configured
		}
	}
	if stat != nil {
		if _, err := stat(DefaultBinaryPath); err == nil {
			return DefaultBinaryPath
		}
	}
	if lookPath != nil {
		if found, err := lookPath("eshu-collector-git-satellite"); err == nil && strings.TrimSpace(found) != "" {
			return found
		}
	}
	return DefaultBinaryPath
}

// DefaultContract returns the collector-sdk/v1alpha4 contract admitted for
// eshu-collector-git, matching the 47 fact families declared in its manifest.
func DefaultContract() sdkcollector.Contract {
	observed := []sdkcollector.SourceConfidence{sdkcollector.SourceConfidenceObserved}
	observedOrDerived := []sdkcollector.SourceConfidence{
		sdkcollector.SourceConfidenceObserved,
		sdkcollector.SourceConfidenceDerived,
	}
	v1 := []string{"1.0.0"}
	return sdkcollector.Contract{
		ProtocolVersion: sdkcollector.ProtocolVersionV1Alpha4,
		Facts: []sdkcollector.FactDeclaration{
			{Kind: "repository", SchemaVersions: v1, SourceConfidence: observed},
			{Kind: "file", SchemaVersions: v1, SourceConfidence: observed, TombstoneAllowed: true},
			{Kind: "content", SchemaVersions: v1, SourceConfidence: observed, TombstoneAllowed: true},
			{Kind: "content_entity", SchemaVersions: v1, SourceConfidence: observed},
			{Kind: "shared_followup", SchemaVersions: v1, SourceConfidence: observed},
			{Kind: "code_dataflow_scanned", SchemaVersions: v1, SourceConfidence: observed},
			{Kind: "code_dataflow_function", SchemaVersions: v1, SourceConfidence: observed},
			{Kind: "code_taint_evidence", SchemaVersions: v1, SourceConfidence: observed},
			{Kind: "code_interproc_evidence", SchemaVersions: v1, SourceConfidence: observed},
			{Kind: "code_function_summary", SchemaVersions: v1, SourceConfidence: observed},
			{Kind: "code_function_source", SchemaVersions: v1, SourceConfidence: observed},
			{Kind: "codeowners.ownership", SchemaVersions: v1, SourceConfidence: observed},
			{Kind: "submodule.pin", SchemaVersions: v1, SourceConfidence: observed},
			{Kind: "runtime_declaration.version", SchemaVersions: v1, SourceConfidence: observed},
			{Kind: "ci.workflow_image_evidence", SchemaVersions: v1, SourceConfidence: observed},
			{Kind: "terraform_state_candidate", SchemaVersions: v1, SourceConfidence: observed},
			{Kind: "terraform_state_warning", SchemaVersions: v1, SourceConfidence: observed},
			{Kind: "service_catalog.entity", SchemaVersions: v1, SourceConfidence: observed},
			{Kind: "service_catalog.ownership", SchemaVersions: v1, SourceConfidence: observed},
			{Kind: "service_catalog.repository_link", SchemaVersions: v1, SourceConfidence: observed},
			{Kind: "service_catalog.dependency", SchemaVersions: v1, SourceConfidence: observed},
			{Kind: "service_catalog.api_link", SchemaVersions: v1, SourceConfidence: observed},
			{Kind: "service_catalog.operational_link", SchemaVersions: v1, SourceConfidence: observed},
			{Kind: "service_catalog.scorecard_definition", SchemaVersions: v1, SourceConfidence: observed},
			{Kind: "service_catalog.scorecard_result", SchemaVersions: v1, SourceConfidence: observed},
			{Kind: "service_catalog.warning", SchemaVersions: v1, SourceConfidence: observed},
			{Kind: "documentation_source", SchemaVersions: v1, SourceConfidence: observed},
			{Kind: "documentation_document", SchemaVersions: v1, SourceConfidence: observed},
			{Kind: "documentation_section", SchemaVersions: []string{"1.1.0"}, SourceConfidence: observed},
			{Kind: "documentation_link", SchemaVersions: v1, SourceConfidence: observed},
			{Kind: "documentation_entity_mention", SchemaVersions: v1, SourceConfidence: observedOrDerived},
			{Kind: "documentation_claim_candidate", SchemaVersions: v1, SourceConfidence: observedOrDerived},
			{Kind: "documentation_finding", SchemaVersions: v1, SourceConfidence: observedOrDerived},
			{Kind: "documentation_evidence_packet", SchemaVersions: v1, SourceConfidence: observedOrDerived},
			{Kind: "observability.source_instance", SchemaVersions: v1, SourceConfidence: observed},
			{Kind: "observability.declared_folder", SchemaVersions: v1, SourceConfidence: observed},
			{Kind: "observability.declared_dashboard", SchemaVersions: v1, SourceConfidence: observed},
			{Kind: "observability.declared_datasource", SchemaVersions: v1, SourceConfidence: observed},
			{Kind: "observability.declared_alert_rule", SchemaVersions: v1, SourceConfidence: observed},
			{Kind: "observability.declared_scrape_config", SchemaVersions: v1, SourceConfidence: observed},
			{Kind: "observability.declared_metric_rule", SchemaVersions: v1, SourceConfidence: observed},
			{Kind: "observability.declared_metric_route", SchemaVersions: v1, SourceConfidence: observed},
			{Kind: "observability.declared_log_route", SchemaVersions: v1, SourceConfidence: observed},
			{Kind: "observability.declared_trace_route", SchemaVersions: v1, SourceConfidence: observed},
			{Kind: "observability.applied_resource", SchemaVersions: v1, SourceConfidence: observed},
			{Kind: "observability.applied_sync_state", SchemaVersions: v1, SourceConfidence: observed},
			{Kind: "observability.coverage_warning", SchemaVersions: v1, SourceConfidence: observed},
		},
	}
}
