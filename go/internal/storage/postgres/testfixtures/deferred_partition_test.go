// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package testfixtures

import (
	"regexp"
	"strings"
	"testing"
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
