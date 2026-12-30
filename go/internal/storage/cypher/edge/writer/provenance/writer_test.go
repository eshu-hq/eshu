// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package provenance

import (
	"context"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/cypher/testkit"
)

func TestProvenanceEdgeWriterWritePublishesEmptyRowsIsNoOp(t *testing.T) {
	t.Parallel()

	executor := &testkit.RecordingExecutor{}
	writer := NewProvenanceEdgeWriter(executor, 0)

	if err := writer.WritePublishesEdges(context.Background(), nil, "scope-1", "gen-1", "reducer/package-ownership"); err != nil {
		t.Fatalf("WritePublishesEdges returned error: %v", err)
	}
	if len(executor.Calls) != 0 {
		t.Fatalf("len(calls) = %d, want 0 for empty rows", len(executor.Calls))
	}
}

func TestProvenanceEdgeWriterWritePublishesPackageMatchMatchMerge(t *testing.T) {
	t.Parallel()

	executor := &testkit.RecordingExecutor{}
	writer := NewProvenanceEdgeWriter(executor, 0)
	rows := []map[string]any{
		{"repository_id": "repo-1", "package_id": "pkg-1"},
	}

	if err := writer.WritePublishesEdges(context.Background(), rows, "scope-1", "gen-1", "reducer/package-ownership"); err != nil {
		t.Fatalf("WritePublishesEdges returned error: %v", err)
	}
	if len(executor.Calls) != 1 {
		t.Fatalf("len(calls) = %d, want 1", len(executor.Calls))
	}
	cypher := executor.Calls[0].Cypher
	if !strings.Contains(cypher, "UNWIND $rows AS row") {
		t.Fatalf("cypher missing UNWIND batch shape:\n%s", cypher)
	}
	if !strings.Contains(cypher, "MATCH (repo:Repository {id: row.repository_id})") {
		t.Fatalf("cypher must MATCH the repository by id:\n%s", cypher)
	}
	if !strings.Contains(cypher, "MATCH (target:Package {uid: row.package_id})") {
		t.Fatalf("cypher must MATCH the package by uid:\n%s", cypher)
	}
	if strings.Contains(cypher, "MERGE (repo:Repository") || strings.Contains(cypher, "MERGE (target:Package") {
		t.Fatalf("cypher must not MERGE (fabricate) endpoint nodes:\n%s", cypher)
	}
	if !strings.Contains(cypher, "MERGE (repo)-[rel:PUBLISHES {") ||
		!strings.Contains(cypher, "scope_id: row.scope_id") ||
		!strings.Contains(cypher, "evidence_source: row.evidence_source") {
		t.Fatalf("edge MERGE must identify PUBLISHES by scope_id+evidence_source:\n%s", cypher)
	}
	if strings.Contains(cypher, "rel.scope_id = row.scope_id") || strings.Contains(cypher, "rel.evidence_source = row.evidence_source") {
		t.Fatalf("identity properties must not be mutable SET assignments:\n%s", cypher)
	}

	rowsParam, ok := executor.Calls[0].Parameters["rows"].([]map[string]any)
	if !ok || len(rowsParam) != 1 {
		t.Fatalf("rows parameter = %#v, want one row", executor.Calls[0].Parameters["rows"])
	}
	row := rowsParam[0]
	if row["scope_id"] != "scope-1" || row["generation_id"] != "gen-1" || row["evidence_source"] != "reducer/package-ownership" {
		t.Fatalf("row provenance stamps missing: %#v", row)
	}
	if !strings.Contains(cypher, "rel.evidence_kinds = row.evidence_kinds") {
		t.Fatalf("cypher must SET evidence_kinds so the golden-corpus gate's evidence_kinds-based isolation (CountCorrelationWithEvidence) can narrow this shared-verb family:\n%s", cypher)
	}
	kinds, ok := row["evidence_kinds"].([]string)
	if !ok || len(kinds) != 1 || kinds[0] != "PACKAGE_OWNERSHIP_CORRELATION" {
		t.Fatalf("row evidence_kinds = %#v, want [PACKAGE_OWNERSHIP_CORRELATION]", row["evidence_kinds"])
	}
}

func TestProvenanceEdgeWriterStampsEvidenceKindsPerEvidenceSource(t *testing.T) {
	t.Parallel()

	cases := []struct {
		evidenceSource string
		wantKind       string
		wantSourceTool string
		builtFrom      bool
	}{
		{"reducer/package-ownership", "PACKAGE_OWNERSHIP_CORRELATION", "unknown", false},
		{"reducer/package-publication", "PACKAGE_PUBLICATION_CORRELATION", "unknown", false},
		{"reducer/container-image-identity", "CONTAINER_IMAGE_IDENTITY_EXACT_DIGEST", "oci", true},
		{"reducer/ci-cd-run-correlation/workflow-image", "CI_CD_RUN_WORKFLOW_IMAGE_CORRELATION", "github_actions", true},
	}
	for _, tc := range cases {
		t.Run(tc.evidenceSource, func(t *testing.T) {
			t.Parallel()

			executor := &testkit.RecordingExecutor{}
			writer := NewProvenanceEdgeWriter(executor, 0)
			var err error
			if tc.builtFrom {
				err = writer.WriteBuiltFromEdges(context.Background(), []map[string]any{
					{"digest": "sha256:deadbeef", "repository_id": "repo-1"},
				}, "scope-1", "gen-1", tc.evidenceSource)
			} else {
				err = writer.WritePublishesEdges(context.Background(), []map[string]any{
					{"repository_id": "repo-1", "package_id": "pkg-1"},
				}, "scope-1", "gen-1", tc.evidenceSource)
			}
			if err != nil {
				t.Fatalf("write returned error: %v", err)
			}
			if len(executor.Calls) != 1 {
				t.Fatalf("len(calls) = %d, want 1", len(executor.Calls))
			}
			rows, ok := executor.Calls[0].Parameters["rows"].([]map[string]any)
			if !ok || len(rows) != 1 {
				t.Fatalf("rows parameter = %#v, want one row", executor.Calls[0].Parameters["rows"])
			}
			kinds, ok := rows[0]["evidence_kinds"].([]string)
			if !ok || len(kinds) != 1 || kinds[0] != tc.wantKind {
				t.Fatalf("evidence_kinds = %#v, want [%s]", rows[0]["evidence_kinds"], tc.wantKind)
			}
			if got := rows[0]["source_tool"]; got != tc.wantSourceTool {
				t.Fatalf("source_tool = %#v, want %q", got, tc.wantSourceTool)
			}
		})
	}
}

func TestProvenanceEdgeWriterUnknownEvidenceSourceStampsUnknownSourceTool(t *testing.T) {
	t.Parallel()

	executor := &testkit.RecordingExecutor{}
	writer := NewProvenanceEdgeWriter(executor, 0)
	const evidenceSource = "reducer/future-provenance-writer"
	if err := writer.WritePublishesEdges(context.Background(), []map[string]any{
		{"repository_id": "repo-1", "package_id": "pkg-1"},
	}, "scope-1", "gen-1", evidenceSource); err != nil {
		t.Fatalf("WritePublishesEdges returned error: %v", err)
	}
	rows, ok := executor.Calls[0].Parameters["rows"].([]map[string]any)
	if !ok || len(rows) != 1 {
		t.Fatalf("rows parameter = %#v, want one row", executor.Calls[0].Parameters["rows"])
	}
	if got := rows[0]["source_tool"]; got != "unknown" {
		t.Fatalf("future provenance source_tool = %v, want explicit unknown fallback", got)
	}
}

func TestProvenanceEdgeWriterWritePublishesBucketsPackageVersionSeparately(t *testing.T) {
	t.Parallel()

	executor := &testkit.RecordingExecutor{}
	writer := NewProvenanceEdgeWriter(executor, 0)
	rows := []map[string]any{
		{"repository_id": "repo-1", "package_id": "pkg-1"},
		{"repository_id": "repo-2", "version_id": "ver-1"},
	}

	if err := writer.WritePublishesEdges(context.Background(), rows, "scope-1", "gen-1", "reducer/package-publication"); err != nil {
		t.Fatalf("WritePublishesEdges returned error: %v", err)
	}
	if len(executor.Calls) != 2 {
		t.Fatalf("len(calls) = %d, want 2 (one per target label)", len(executor.Calls))
	}

	var sawPackage, sawVersion bool
	for _, call := range executor.Calls {
		if !strings.Contains(call.Cypher, "MERGE (repo)-[rel:PUBLISHES {") ||
			!strings.Contains(call.Cypher, "scope_id: row.scope_id") ||
			!strings.Contains(call.Cypher, "evidence_source: row.evidence_source") {
			t.Fatalf("PUBLISHES statement must identify the assertion by scope_id+evidence_source:\n%s", call.Cypher)
		}
		if strings.Contains(call.Cypher, "MATCH (target:Package {uid: row.package_id})") {
			sawPackage = true
		}
		if strings.Contains(call.Cypher, "MATCH (target:PackageVersion {uid: row.version_id})") {
			sawVersion = true
		}
	}
	if !sawPackage {
		t.Fatal("expected one statement targeting Package")
	}
	if !sawVersion {
		t.Fatal("expected one statement targeting PackageVersion")
	}
}

func TestProvenanceEdgeWriterWriteBuiltFromMatchesByDigest(t *testing.T) {
	t.Parallel()

	executor := &testkit.RecordingExecutor{}
	writer := NewProvenanceEdgeWriter(executor, 0)
	rows := []map[string]any{
		{"digest": "sha256:deadbeef", "repository_id": "repo-1"},
	}

	if err := writer.WriteBuiltFromEdges(context.Background(), rows, "scope-1", "gen-1", "reducer/container-image-identity"); err != nil {
		t.Fatalf("WriteBuiltFromEdges returned error: %v", err)
	}
	if len(executor.Calls) != 1 {
		t.Fatalf("len(calls) = %d, want 1", len(executor.Calls))
	}
	cypher := executor.Calls[0].Cypher
	if !strings.Contains(cypher, "MATCH (img:ContainerImage {digest: row.digest})") {
		t.Fatalf("cypher must MATCH the container image by digest (no manifest uid on the decision):\n%s", cypher)
	}
	if !strings.Contains(cypher, "MATCH (repo:Repository {id: row.repository_id})") {
		t.Fatalf("cypher must MATCH the repository by id:\n%s", cypher)
	}
	if !strings.Contains(cypher, "MERGE (img)-[rel:BUILT_FROM {") ||
		!strings.Contains(cypher, "scope_id: row.scope_id") ||
		!strings.Contains(cypher, "evidence_source: row.evidence_source") {
		t.Fatalf("edge MERGE must identify BUILT_FROM by scope_id+evidence_source:\n%s", cypher)
	}
	if strings.Contains(cypher, "rel.scope_id = row.scope_id") || strings.Contains(cypher, "rel.evidence_source = row.evidence_source") {
		t.Fatalf("identity properties must not be mutable SET assignments:\n%s", cypher)
	}
	if !strings.Contains(cypher, "rel.source_tool = row.source_tool") {
		t.Fatalf("cypher must SET source_tool (#3997/#3999 provenance discipline, golden-corpus rc-165 requires it):\n%s", cypher)
	}

	rows, ok := executor.Calls[0].Parameters["rows"].([]map[string]any)
	if !ok || len(rows) != 1 {
		t.Fatalf("rows parameter = %#v, want one row", executor.Calls[0].Parameters["rows"])
	}
	if rows[0]["source_tool"] != "oci" {
		t.Fatalf("source_tool = %v, want oci", rows[0]["source_tool"])
	}
}

func TestProvenanceEdgeWriterWritePublishesStampsUnknownSourceTool(t *testing.T) {
	t.Parallel()

	executor := &testkit.RecordingExecutor{}
	writer := NewProvenanceEdgeWriter(executor, 0)
	rows := []map[string]any{
		{"repository_id": "repo-1", "package_id": "pkg-1"},
	}

	if err := writer.WritePublishesEdges(context.Background(), rows, "scope-1", "gen-1", "reducer/package-ownership"); err != nil {
		t.Fatalf("WritePublishesEdges returned error: %v", err)
	}
	rowsParam, ok := executor.Calls[0].Parameters["rows"].([]map[string]any)
	if !ok || len(rowsParam) != 1 {
		t.Fatalf("rows parameter = %#v, want one row", executor.Calls[0].Parameters["rows"])
	}
	if got := rowsParam[0]["source_tool"]; got != "unknown" {
		t.Fatalf("PUBLISHES source_tool = %v, want explicit unknown fallback", got)
	}
	if cypher := executor.Calls[0].Cypher; !strings.Contains(cypher, "rel.source_tool = row.source_tool") {
		t.Fatalf("PUBLISHES Cypher must persist the explicit source_tool fallback:\n%s", cypher)
	}
}

func TestProvenanceEdgeWriterRetractPublishesUsesSequentialExecuteNeverGroup(t *testing.T) {
	t.Parallel()

	executor := &testkit.RecordingGroupExecutor{}
	writer := NewProvenanceEdgeWriter(executor, 0)

	if err := writer.RetractPublishesEdges(context.Background(), "scope-1", "gen-1", "reducer/package-ownership"); err != nil {
		t.Fatalf("RetractPublishesEdges returned error: %v", err)
	}
	if len(executor.GroupCalls) != 0 {
		t.Fatalf("groupCalls = %d, want 0 -- retract must never use ExecuteGroup (NornicDB grouped-DELETE bug)", len(executor.GroupCalls))
	}
	if len(executor.ExecuteCalls) != 1 {
		t.Fatalf("executeCalls = %d, want 1", len(executor.ExecuteCalls))
	}
	cypher := executor.ExecuteCalls[0].Cypher
	if !strings.Contains(cypher, "rel.scope_id = $scope_id") || !strings.Contains(cypher, "rel.evidence_source = $evidence_source") {
		t.Fatalf("retract cypher must scope by scope_id+evidence_source:\n%s", cypher)
	}
	if executor.ExecuteCalls[0].Parameters["scope_id"] != "scope-1" {
		t.Fatalf("scope_id param = %v, want scope-1", executor.ExecuteCalls[0].Parameters["scope_id"])
	}
	if executor.ExecuteCalls[0].Parameters["evidence_source"] != "reducer/package-ownership" {
		t.Fatalf("evidence_source param = %v, want reducer/package-ownership", executor.ExecuteCalls[0].Parameters["evidence_source"])
	}
}

func TestProvenanceEdgeWriterRetractBuiltFromUsesSequentialExecuteNeverGroup(t *testing.T) {
	t.Parallel()

	executor := &testkit.RecordingGroupExecutor{}
	writer := NewProvenanceEdgeWriter(executor, 0)

	if err := writer.RetractBuiltFromEdges(context.Background(), "scope-1", "gen-1", "reducer/container-image-identity"); err != nil {
		t.Fatalf("RetractBuiltFromEdges returned error: %v", err)
	}
	if len(executor.GroupCalls) != 0 {
		t.Fatalf("groupCalls = %d, want 0 -- retract must never use ExecuteGroup (NornicDB grouped-DELETE bug)", len(executor.GroupCalls))
	}
	if len(executor.ExecuteCalls) != 1 {
		t.Fatalf("executeCalls = %d, want 1", len(executor.ExecuteCalls))
	}
	cypher := executor.ExecuteCalls[0].Cypher
	if !strings.Contains(cypher, ":ContainerImage") || !strings.Contains(cypher, ":BUILT_FROM") || !strings.Contains(cypher, ":Repository") {
		t.Fatalf("retract cypher must anchor ContainerImage-BUILT_FROM->Repository:\n%s", cypher)
	}
}

func TestProvenanceEdgeWriterRetractEmptyScopeIsNoOp(t *testing.T) {
	t.Parallel()

	executor := &testkit.RecordingExecutor{}
	writer := NewProvenanceEdgeWriter(executor, 0)

	if err := writer.RetractPublishesEdges(context.Background(), "", "gen-1", "reducer/package-ownership"); err != nil {
		t.Fatalf("RetractPublishesEdges returned error: %v", err)
	}
	if err := writer.RetractBuiltFromEdges(context.Background(), "", "gen-1", "reducer/container-image-identity"); err != nil {
		t.Fatalf("RetractBuiltFromEdges returned error: %v", err)
	}
	if len(executor.Calls) != 0 {
		t.Fatalf("len(calls) = %d, want 0 for empty scope", len(executor.Calls))
	}
}

func TestProvenanceEdgeWriterWriteUsesAtomicGroupWhenAvailable(t *testing.T) {
	t.Parallel()

	executor := &testkit.RecordingGroupExecutor{}
	writer := NewProvenanceEdgeWriter(executor, 0)
	rows := []map[string]any{
		{"repository_id": "repo-1", "package_id": "pkg-1"},
	}

	if err := writer.WritePublishesEdges(context.Background(), rows, "scope-1", "gen-1", "reducer/package-ownership"); err != nil {
		t.Fatalf("WritePublishesEdges returned error: %v", err)
	}
	if len(executor.GroupCalls) != 1 {
		t.Fatalf("groupCalls = %d, want 1", len(executor.GroupCalls))
	}
	if len(executor.ExecuteCalls) != 0 {
		t.Fatalf("executeCalls = %d, want 0 when GroupExecutor is available for upserts", len(executor.ExecuteCalls))
	}
}

// TestProvenancePublishesTemplatesShareMergeIdentity pins that the Package
// and PackageVersion upsert templates MERGE the identical PUBLISHES
// relationship identity: the same `-[rel:PUBLISHES {...}]->(target)` block,
// byte for byte. The materialized-edge registry holds the Package template
// as the publishes family's IdentityCypher and declares that identity once;
// a future edit giving the twin a different MERGE map would silently change
// half the family's identity while the registry kept asserting the other
// half, so it reds here instead.
func TestProvenancePublishesTemplatesShareMergeIdentity(t *testing.T) {
	t.Parallel()

	mergeBlock := func(cypher string) string {
		const marker = "MERGE (repo)-[rel:PUBLISHES"
		start := strings.Index(cypher, marker)
		if start < 0 {
			t.Fatalf("template has no PUBLISHES relationship MERGE:\n%s", cypher)
		}
		rest := cypher[start:]
		end := strings.Index(rest, "]->(target)")
		if end < 0 {
			t.Fatalf("PUBLISHES MERGE never closes on its target:\n%s", cypher)
		}
		return rest[:end+len("]->(target)")]
	}
	packageMerge := mergeBlock(canonicalProvenancePublishesPackageCypher)
	versionMerge := mergeBlock(canonicalProvenancePublishesPackageVersionCypher)
	if packageMerge != versionMerge {
		t.Fatalf("PUBLISHES templates MERGE different identity:\npackage: %q\nversion: %q", packageMerge, versionMerge)
	}
}
