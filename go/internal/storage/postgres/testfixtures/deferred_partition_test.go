// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package testfixtures

import (
	"context"
	"database/sql"
	"encoding/json"
	"regexp"
	"strings"
	"testing"
	"time"
)

// TestDeferredPartitionScopesCarryTheTopologyEpochColumns pins the hand-rolled
// ingestion_scopes table to the columns the kubernetes topology reopen epoch
// reads (#12231). Every correlation maintenance pass probes that epoch, so a
// fixture missing s.status or s.source_system fails every deferred-partition
// live proof with "column does not exist" instead of testing anything.
func TestDeferredPartitionScopesCarryTheTopologyEpochColumns(t *testing.T) {
	t.Parallel()

	table := regexp.MustCompile(`(?s)CREATE TABLE ingestion_scopes \((.*?)\n\);`).FindStringSubmatch(DeferredPartitionProofSchemaSQL)
	if table == nil {
		t.Fatal("DeferredPartitionProofSchemaSQL defines no ingestion_scopes table")
	}
	for _, column := range []string{"status", "source_system", "active_generation_id"} {
		if !regexp.MustCompile(`(?m)^\s+` + column + `\s`).MatchString(table[1]) {
			t.Errorf("ingestion_scopes lacks column %q:\n%s", column, strings.TrimSpace(table[1]))
		}
	}
}

// TestDeferredPartitionRelationshipReferenceCandidateKeysCarriesV3Columns pins
// the hand-rolled relationship_reference_candidate_keys fixture table to the v3
// columns written by CommitScopeGeneration (#12533). Missing columns fail live
// proofs with SQLSTATE 42703 instead of testing the commit path.
func TestDeferredPartitionRelationshipReferenceCandidateKeysCarriesV3Columns(t *testing.T) {
	t.Parallel()

	table := regexp.MustCompile(`(?s)CREATE TABLE relationship_reference_candidate_keys \((.*?)\n\);`).FindStringSubmatch(DeferredPartitionProofSchemaSQL)
	if table == nil {
		t.Fatal("DeferredPartitionProofSchemaSQL defines no relationship_reference_candidate_keys table")
	}
	for _, column := range []string{
		"keys_version",
		"fact_kind",
		"artifact_type_norm",
		"path_norm",
		"content_argocd_kind",
		"content_salt_gitfs",
		"flux_git_nonempty",
		"salt_gitfs_nonempty",
		"crossplane_packages_nonempty",
		"cloudformation_nonempty",
		"um_kind_application",
		"um_artifact_argocd",
		"um_argocd_applications",
		"um_argocd_applicationsets",
		"um_flux_git_repositories",
		"reference_tokens",
	} {
		if !regexp.MustCompile(`(?m)^\s+` + column + `\s`).MatchString(table[1]) {
			t.Errorf("relationship_reference_candidate_keys lacks column %q:\n%s", column, strings.TrimSpace(table[1]))
		}
	}
	if !strings.Contains(DeferredPartitionProofSchemaSQL, "CREATE UNIQUE INDEX fact_records_domain_family_fact_id_uniq") {
		t.Error("DeferredPartitionProofSchemaSQL lacks composite (domain_family, fact_id) unique arbiter")
	}
}

// TestDeferredPartitionScopesCarryOpenRetirementFilterSchema pins the
// hand-rolled fixture schema to the partition_key column and
// repository_retirements tombstone table + indexes read by the #10822 S2b
// deferred-backfill open-tombstone source filter.
func TestDeferredPartitionScopesCarryOpenRetirementFilterSchema(t *testing.T) {
	t.Parallel()

	scopes := regexp.MustCompile(`(?s)CREATE TABLE ingestion_scopes \((.*?)\n\);`).FindStringSubmatch(DeferredPartitionProofSchemaSQL)
	if scopes == nil {
		t.Fatal("DeferredPartitionProofSchemaSQL defines no ingestion_scopes table")
	}
	if !regexp.MustCompile(`(?m)^\s+partition_key\s`).MatchString(scopes[1]) {
		t.Errorf("ingestion_scopes lacks partition_key column:\n%s", strings.TrimSpace(scopes[1]))
	}
	retirements := regexp.MustCompile(`(?s)CREATE TABLE repository_retirements \((.*?)\n\);`).FindStringSubmatch(DeferredPartitionProofSchemaSQL)
	if retirements == nil {
		t.Fatal("DeferredPartitionProofSchemaSQL defines no repository_retirements table")
	}
	for _, column := range []string{"repo_id", "scope_id", "readmitted_at"} {
		if !regexp.MustCompile(`(?m)^\s+` + column + `\s`).MatchString(retirements[1]) {
			t.Errorf("repository_retirements lacks column %q:\n%s", column, strings.TrimSpace(retirements[1]))
		}
	}
	for _, idx := range []string{"repository_retirements_open_repo_idx", "repository_retirements_scope_idx"} {
		if !strings.Contains(DeferredPartitionProofSchemaSQL, idx) {
			t.Errorf("DeferredPartitionProofSchemaSQL lacks index %s", idx)
		}
	}
}

func TestSeedMemoProofScopesAndFactsSeedsStructuredTerraformReference(t *testing.T) {
	t.Parallel()

	state := &stubDriverState{}
	db := sql.OpenDB(stubDriverConnector{state: state})
	t.Cleanup(func() { _ = db.Close() })

	fixtures := []MemoProofFixture{
		{ScopeID: "scope-src", GenID: "gen-src", RepoID: "repo-src", RepoName: "src-svc"},
		{ScopeID: "scope-dst", GenID: "gen-dst", RepoID: "repo-dst", RepoName: "dst-svc"},
	}
	SeedMemoProofScopesAndFacts(
		t,
		context.Background(),
		db,
		fixtures,
		map[string]string{"repo-src": "dst-svc"},
		time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC),
	)

	var contentPayload []byte
	for _, call := range state.execs {
		if strings.Contains(call.query, "'content'") && len(call.args) >= 5 {
			if raw, ok := call.args[4].Value.([]byte); ok {
				contentPayload = raw
			}
		}
	}
	if len(contentPayload) == 0 {
		t.Fatalf("expected structured content fact insert, saw %d execs", len(state.execs))
	}

	var decoded struct {
		RepoID         string `json:"repo_id"`
		ArtifactType   string `json:"artifact_type"`
		RelativePath   string `json:"relative_path"`
		ParsedFileData struct {
			ArtifactType            string `json:"artifact_type"`
			Lang                    string `json:"lang"`
			TerraformRepoReferences []struct {
				Name    string `json:"name"`
				RefKind string `json:"ref_kind"`
				Value   string `json:"value"`
			} `json:"terraform_repo_references"`
		} `json:"parsed_file_data"`
	}
	if err := json.Unmarshal(contentPayload, &decoded); err != nil {
		t.Fatalf("unmarshal content payload: %v", err)
	}
	if decoded.RepoID != "repo-src" || decoded.ArtifactType != "terraform" || decoded.RelativePath != "main.tf" {
		t.Fatalf("unexpected content envelope: %+v", decoded)
	}
	if decoded.ParsedFileData.ArtifactType != "terraform_hcl" || decoded.ParsedFileData.Lang != "hcl" {
		t.Fatalf("unexpected parsed_file_data metadata: %+v", decoded.ParsedFileData)
	}
	if len(decoded.ParsedFileData.TerraformRepoReferences) != 1 ||
		decoded.ParsedFileData.TerraformRepoReferences[0].Value != "dst-svc" ||
		decoded.ParsedFileData.TerraformRepoReferences[0].RefKind != "app_repo" {
		t.Fatalf("unexpected terraform_repo_references: %+v", decoded.ParsedFileData.TerraformRepoReferences)
	}
}
