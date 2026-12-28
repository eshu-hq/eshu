// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"strings"
	"testing"
)

// TestTFStateQueriesPruneDomainFamily13038 pins the #13038 shape: git
// file/repository fact_records scans prune to the code partition while still
// admitting pre-backfill NULL domain_family rows, terraform_state_* scans
// prune to cloud_infra, canonical backend_generations scope to git
// collectors, and the five outer projections detoast the payload once via
// CROSS JOIN LATERAL ... OFFSET 0 plus jsonb_to_record while their WHERE
// clauses keep matching the partial indexes on fact.payload directly.
func TestTFStateQueriesPruneDomainFamily13038(t *testing.T) {
	t.Parallel()

	code := func(alias string) string {
		return "(" + alias + ".domain_family = 'code' OR " + alias + ".domain_family IS NULL)"
	}
	cloud := func(alias string) string {
		return "(" + alias + ".domain_family = 'cloud_infra' OR " + alias + ".domain_family IS NULL)"
	}
	cases := []struct {
		name string
		sql  string
		want []string
	}{
		{"canonical", listTerraformBackendCanonicalRowsQuery, []string{
			code("fact"), code("repository"), "scope.collector_kind = 'git'",
			"CROSS JOIN LATERAL (SELECT fact.payload #> '{}' AS payload OFFSET 0) AS detoasted",
			"jsonb_to_record", "fact.payload->'parsed_file_data'->'terraform_backends'",
		}},
		{"active canonical", ActiveTerraformBackendCanonicalQuery, []string{
			code("fact"), code("repository"), code("backend_fact"), "scope.collector_kind = 'git'",
			"CROSS JOIN LATERAL (SELECT backend_fact.payload #> '{}' AS payload OFFSET 0) AS detoasted",
			"jsonb_to_record", "backend_fact.payload->'parsed_file_data'->'terraform_backends'",
		}},
		{"backend facts", listTerraformBackendFactsQuery, []string{
			code("fact"), code("repository"),
			"CROSS JOIN LATERAL (SELECT fact.payload #> '{}' AS payload OFFSET 0) AS detoasted",
			"jsonb_to_record", "fact.payload->'parsed_file_data'->'terraform_backends'",
		}},
		{"active backend facts", ActiveTerraformBackendFactsQuery, []string{
			code("fact"), code("repository"),
			"CROSS JOIN LATERAL (SELECT fact.payload #> '{}' AS payload OFFSET 0) AS detoasted",
			"jsonb_to_record", "fact.payload->'parsed_file_data'->'terraform_backends'",
		}},
		{"backend facts by filter", listTerraformBackendFactsByFilterQuery, []string{
			code("fact"),
			"CROSS JOIN LATERAL (SELECT fact.payload #> '{}' AS payload OFFSET 0) AS detoasted",
			"jsonb_to_record", "fact.payload->'parsed_file_data'->'terraform_backends'",
		}},
		{"active backend facts by filter", ActiveTerraformBackendFactsByFilterQuery, []string{
			code("fact"), code("backend_fact"),
			"CROSS JOIN LATERAL (SELECT backend_fact.payload #> '{}' AS payload OFFSET 0) AS detoasted",
			"jsonb_to_record", "backend_fact.payload->'parsed_file_data'->'terraform_backends'",
		}},
		{"terragrunt", listTerragruntRemoteStateFactsQuery, []string{code("fact"), code("repository")}},
		{"active terragrunt", ActiveTerragruntRemoteStateFactsQuery, []string{code("fact"), code("repository")}},
		{"terragrunt by filter", listTerragruntRemoteStateFactsByFilterQuery, []string{code("fact"), code("repository")}},
		{"active terragrunt by filter", ActiveTerragruntRemoteStateFactsByFilterQuery, []string{code("fact"), code("repository")}},
		{"local candidates", listTerraformStateLocalCandidateFactsQuery, []string{
			code("repository"), cloud("candidate"),
		}},
		{"active local candidates", ActiveTerraformStateLocalCandidateFactsQuery, []string{
			code("repository"), cloud("fact"),
		}},
		{"git readiness", terraformStateGitReadinessQuery, []string{code("fact")}},
		{"prior snapshot", listTerraformStatePriorSnapshotMetadataQuery, []string{cloud("fact")}},
		{"remote state readers", listActiveTerraformRemoteStateReadersQuery, []string{
			code("fact"), "(fact.payload->'parsed_file_data'->'terraform_data_sources') @>",
		}},
		{"repo config overlay", ActiveRepoTerraformConfigForOverlayQuery, []string{code("fact")}},
		{"repo local path", SelectRepoLocalPathQuery, []string{code("repository")}},
		{"config overlay", ActiveConfigResourcesForOverlayQuery, []string{code("fact")}},
		{"module calls overlay", ActiveModuleCallsForOverlayQuery, []string{code("fact")}},
		{"backend var inputs overlay", ActiveBackendVarInputFilesForOverlayQuery, []string{code("fact"), "fact.fact_kind IN ('file', 'content')"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			for _, want := range tc.want {
				if !strings.Contains(tc.sql, want) {
					t.Errorf("missing %q", want)
				}
			}
		})
	}
	if strings.Contains(listTerraformStatePriorSnapshotMetadataQuery, "collector_kind = 'git'") {
		t.Error("prior snapshot query must not filter collector_kind = 'git'")
	}
	for name, sql := range map[string]string{
		"canonical":                listTerraformBackendCanonicalRowsQuery,
		"active canonical":         ActiveTerraformBackendCanonicalQuery,
		"backend facts":            listTerraformBackendFactsQuery,
		"active facts":             ActiveTerraformBackendFactsQuery,
		"repo config":              ActiveRepoTerraformConfigForOverlayQuery,
		"config overlay":           ActiveConfigResourcesForOverlayQuery,
		"module overlay":           ActiveModuleCallsForOverlayQuery,
		"remote readers":           listActiveTerraformRemoteStateReadersQuery,
		"local candidates":         listTerraformStateLocalCandidateFactsQuery,
		"active local candidates":  ActiveTerraformStateLocalCandidateFactsQuery,
		"terragrunt":               listTerragruntRemoteStateFactsQuery,
		"active terragrunt":        ActiveTerragruntRemoteStateFactsQuery,
		"terragrunt filter":        listTerragruntRemoteStateFactsByFilterQuery,
		"active terragrunt filter": ActiveTerragruntRemoteStateFactsByFilterQuery,
		"prior snapshot":           listTerraformStatePriorSnapshotMetadataQuery,
		"facts by filter":          listTerraformBackendFactsByFilterQuery,
		"active facts by filter":   ActiveTerraformBackendFactsByFilterQuery,
		"git readiness":            terraformStateGitReadinessQuery,
		"repo local path":          SelectRepoLocalPathQuery,
	} {
		idx := strings.Index(sql, "\nWHERE ")
		if idx >= 0 && strings.Contains(sql[idx:], "detoasted.") {
			t.Errorf("%s: WHERE payload predicates must stay on the fact alias, not the lateral alias", name)
		}
	}
}

// TestTFStateCrossStackDriftPruneDomainFamily13119 pins the #13119 shape:
// cross-stack and drift-evidence fact_records scans prune by domain_family
// while still admitting pre-backfill NULL rows (cloud_infra for
// terraform_state_* scans, code for git file scans).
func TestTFStateCrossStackDriftPruneDomainFamily13119(t *testing.T) {
	t.Parallel()

	code := func(alias string) string {
		return "(" + alias + ".domain_family = 'code' OR " + alias + ".domain_family IS NULL)"
	}
	cloud := func(alias string) string {
		return "(" + alias + ".domain_family = 'cloud_infra' OR " + alias + ".domain_family IS NULL)"
	}
	cases := []struct {
		name string
		sql  string
		want []string
	}{
		{"arn probe", crossStackARNProbeSQL, []string{cloud("fact"), cloud("s")}},
		{"id anchor probe", crossStackIDAndAnchorSQL, []string{cloud("fact"), cloud("s")}},
		{"tag state resources", crossStackTagStateResourcesSQL, []string{cloud("fact"), cloud("s")}},
		{"tag observations", crossStackTagObservationsSQL, []string{cloud("fact")}},
		{"remote state", crossStackRemoteStateSQL, []string{cloud("fact"), cloud("s")}},
		{"remote state data sources", listRemoteStateDataSourcesForCommitQuery, []string{code("fact")}},
		{"backend var inputs", listBackendVarInputFilesForGenerationsQuery, []string{code("fact"), "fact.fact_kind IN ('file', 'content')"}},
		{"module calls", listModuleCallsForCommitQuery, []string{code("fact")}},
		{"config resources", listConfigResourcesForCommitQuery, []string{code("fact")}},
		{"prior config addresses", listPriorConfigAddressesQuery, []string{code("fact")}},
		{"active snapshot metadata", activeStateSnapshotMetadataQuery, []string{cloud("fact")}},
		{"state resources for generation", listStateResourcesForGenerationQuery, []string{cloud("fact")}},
		{"prior snapshot metadata", priorStateSnapshotMetadataQuery, []string{cloud("fact")}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			for _, want := range tc.want {
				if !strings.Contains(tc.sql, want) {
					t.Errorf("missing %q", want)
				}
			}
		})
	}
}
