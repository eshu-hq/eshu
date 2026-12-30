// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate_test

import (
	"context"
	"strings"
	"testing"
	"time"

	canonicalwriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/canonical/writer"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/testkit"
	cyphertfstate "github.com/eshu-hq/eshu/go/internal/storage/cypher/tfstate"

	"github.com/eshu-hq/eshu/go/internal/content"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/projector/canonical"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
	coretfstate "github.com/eshu-hq/eshu/go/internal/tfstate"
)

type recordingConfigMatchResolver struct {
	queries []cyphertfstate.TerraformStateConfigMatchQuery
	counts  map[string]int
}

func (r *recordingConfigMatchResolver) CountConfigMatchCandidates(
	_ context.Context,
	queries []cyphertfstate.TerraformStateConfigMatchQuery,
) (map[string]int, error) {
	r.queries = append([]cyphertfstate.TerraformStateConfigMatchQuery(nil), queries...)
	out := make(map[string]int, len(queries))
	for _, q := range queries {
		out[q.UID] = r.counts[q.OwningRepoID+"\x00"+q.Address]
	}
	return out, nil
}

// TestCanonicalNodeWriterMatchesAndTracksStateAcceptance is the #12220
// acceptance proof covering:
//   - root resource -> MATCHES_STATE with resolution_method = "exact_address"
//   - local module + indexed resource -> MATCHES_STATE with normalized config address and resolution_method = "resolved_module_address"
//   - external registry module resource (count == 0) -> zero MATCHES_STATE rows
//   - multi-root monorepo collision (count > 1) -> zero MATCHES_STATE rows (fail closed)
//   - TRACKS_STATE linking the single owning TerraformBackend (no monorepo fan-out) to every resolved TerraformStateResource
func TestCanonicalNodeWriterMatchesAndTracksStateAcceptance(t *testing.T) {
	t.Parallel()

	prodLocator := "s3://mono-tfstate/envs/prod/terraform.tfstate"
	prodHash := coretfstate.ScopeLocatorHash(coretfstate.BackendS3, prodLocator)
	prodBackendUID := content.CanonicalEntityID("repo-mono", "envs/prod/backend.tf", "TerraformBackend", "s3", 2)
	observedAt := time.Date(2026, time.December, 7, 1, 0, 0, 0, time.UTC)

	backendQuery := tfstate.PostgresTerraformBackendQuery{
		DB: fakeBackendCanonicalQueryer{
			repoID:     "repo-mono",
			scopeID:    "repository:repo-mono",
			genID:      "gen-mono-1",
			observedAt: observedAt,
			localPath:  "/repos/repo-mono",
			rawContext: []byte(`{
				"terraform_backends":[
					{"name":"s3","backend_kind":"s3","path":"/repos/repo-mono/envs/dev/backend.tf","line_number":2,"bucket":"mono-tfstate","key":"envs/dev/terraform.tfstate","region":"us-east-1","bucket_is_literal":true,"key_is_literal":true,"region_is_literal":true},
					{"name":"s3","backend_kind":"s3","path":"/repos/repo-mono/envs/prod/backend.tf","line_number":2,"bucket":"mono-tfstate","key":"envs/prod/terraform.tfstate","region":"us-east-1","bucket_is_literal":true,"key_is_literal":true,"region_is_literal":true}
				],
				"terraform_variables":[],
				"terraform_locals":[]
			}`),
		},
	}
	ownershipAdapter := &crossPackageOwnershipAdapter{
		resolver: tfstatebackend.NewResolver(backendQuery),
	}
	matchResolver := &recordingConfigMatchResolver{
		counts: map[string]int{
			"repo-mono\x00aws_instance.root_web":   1,
			"repo-mono\x00aws_subnet.private":      1,
			"repo-mono\x00aws_s3_bucket.ambiguous": 2,
			"repo-mono\x00aws_iam_role.external":   0,
		},
	}

	sc, err := scope.NewTerraformStateSnapshotScope("repo-mono", "s3", prodLocator, nil)
	if err != nil {
		t.Fatalf("NewTerraformStateSnapshotScope() error = %v", err)
	}
	exec := &testkit.RecordingExecutor{}
	writer := canonicalwriter.NewCanonicalNodeWriter(exec, 500, nil).
		WithTerraformStateOwnershipResolver(ownershipAdapter).
		WithTerraformStateConfigMatchResolver(matchResolver)

	mat := canonical.CanonicalMaterialization{
		ScopeID:         sc.ScopeID,
		GenerationID:    "gen-state-1",
		FirstGeneration: true,
		TerraformStateResources: []canonical.TerraformStateResourceRow{
			{
				UID:              "uid-root",
				Address:          "aws_instance.root_web",
				Mode:             "managed",
				ResourceType:     "aws_instance",
				Name:             "root_web",
				BackendKind:      "s3",
				LocatorHash:      prodHash,
				ScopeLocatorHash: prodHash,
				SourceConfidence: facts.SourceConfidenceObserved,
				CollectorKind:    "terraform_state",
			},
			{
				UID:              "uid-module-indexed",
				Address:          `module.vpc["primary"].aws_subnet.private[index:1]`,
				Mode:             "managed",
				ResourceType:     "aws_subnet",
				Name:             "private",
				ModuleAddress:    `module.vpc["primary"]`,
				BackendKind:      "s3",
				LocatorHash:      prodHash,
				ScopeLocatorHash: prodHash,
				SourceConfidence: facts.SourceConfidenceObserved,
				CollectorKind:    "terraform_state",
			},
			{
				UID:              "uid-external-module",
				Address:          "module.eks.aws_iam_role.external[key:deadbeef]",
				Mode:             "managed",
				ResourceType:     "aws_iam_role",
				Name:             "external",
				ModuleAddress:    "module.eks",
				BackendKind:      "s3",
				LocatorHash:      prodHash,
				ScopeLocatorHash: prodHash,
				SourceConfidence: facts.SourceConfidenceObserved,
				CollectorKind:    "terraform_state",
			},
			{
				UID:              "uid-ambiguous",
				Address:          "module.app.aws_s3_bucket.ambiguous",
				Mode:             "managed",
				ResourceType:     "aws_s3_bucket",
				Name:             "ambiguous",
				ModuleAddress:    "module.app",
				BackendKind:      "s3",
				LocatorHash:      prodHash,
				ScopeLocatorHash: prodHash,
				SourceConfidence: facts.SourceConfidenceObserved,
				CollectorKind:    "terraform_state",
			},
		},
	}

	if err := writer.Write(context.Background(), mat); err != nil {
		t.Fatalf("Write() error = %v", err)
	}

	// Verify normalized addresses reached CountConfigMatchCandidates.
	gotQueried := map[string]string{}
	for _, q := range matchResolver.queries {
		gotQueried[q.UID] = q.Address
	}
	if gotQueried["uid-module-indexed"] != "aws_subnet.private" {
		t.Fatalf("normalized query address for uid-module-indexed = %q, want %q", gotQueried["uid-module-indexed"], "aws_subnet.private")
	}

	matchesRows := map[string]map[string]any{}
	tracksRows := map[string]map[string]any{}
	for _, stmt := range exec.Calls {
		if strings.Contains(stmt.Cypher, "MERGE (c)-[e:MATCHES_STATE]->(s)") {
			if !strings.Contains(stmt.Cypher, "resolution_method") {
				t.Fatalf("MATCHES_STATE Cypher missing resolution_method SET:\n%s", stmt.Cypher)
			}
			for _, row := range stmt.Parameters["rows"].([]map[string]any) {
				matchesRows[row["uid"].(string)] = row
			}
		}
		if strings.Contains(stmt.Cypher, "MERGE (b)-[e:TRACKS_STATE]->(s)") {
			for _, row := range stmt.Parameters["rows"].([]map[string]any) {
				tracksRows[row["uid"].(string)] = row
			}
		}
	}

	if len(matchesRows) != 2 {
		t.Fatalf("MATCHES_STATE emitted %d rows, want 2 (root + unique local module/indexed): %#v", len(matchesRows), matchesRows)
	}
	if got := matchesRows["uid-root"]["resolution_method"]; got != "exact_address" {
		t.Fatalf("uid-root resolution_method = %#v, want %q", got, "exact_address")
	}
	if got := matchesRows["uid-module-indexed"]["address"]; got != "aws_subnet.private" {
		t.Fatalf("uid-module-indexed config match address = %#v, want %q", got, "aws_subnet.private")
	}
	if got := matchesRows["uid-module-indexed"]["resolution_method"]; got != "resolved_module_address" {
		t.Fatalf("uid-module-indexed resolution_method = %#v, want %q", got, "resolved_module_address")
	}
	if _, leaked := matchesRows["uid-external-module"]; leaked {
		t.Fatalf("uid-external-module (count == 0) unexpectedly emitted MATCHES_STATE row")
	}
	if _, leaked := matchesRows["uid-ambiguous"]; leaked {
		t.Fatalf("uid-ambiguous (count == 2) unexpectedly emitted MATCHES_STATE row")
	}

	if len(tracksRows) != 4 {
		t.Fatalf("TRACKS_STATE emitted %d rows, want all 4 resolved state resources: %#v", len(tracksRows), tracksRows)
	}
	for uid, row := range tracksRows {
		if got := row["backend_uid"]; got != prodBackendUID {
			t.Fatalf("TRACKS_STATE row %s backend_uid = %#v, want %q (must anchor uniquely to prod backend without monorepo fan-out)", uid, got, prodBackendUID)
		}
	}
}

func TestRunTerraformStateExternalModuleMatchQueriesDeduplicatesAndGuardsCrossRepoLookup(t *testing.T) {
	t.Parallel()

	matcher := cyphertfstate.ExternalModuleSourceMatcher{
		IsExternalSource: tfstate.IsExternalModuleSource,
		ParseGitSource:   tfstate.ParseGitModuleSource,
		NormalizeGitURL:  tfstate.NormalizeGitRepoURL,
	}

	queries := []cyphertfstate.TerraformStateExternalModuleMatchQuery{
		{UID: "u-rds-0", OwningRepoID: "repo-owner", ModuleAddress: "module.rds", ModuleNames: []string{"rds"}, ResourceName: "aws_rds_cluster_instance.this"},
		{UID: "u-rds-1", OwningRepoID: "repo-owner", ModuleAddress: "module.rds", ModuleNames: []string{"rds"}, ResourceName: "aws_rds_cluster_instance.this"},
		{UID: "u-reg-0", OwningRepoID: "repo-owner", ModuleAddress: "module.db_cluster", ModuleNames: []string{"db_cluster"}, ResourceName: "aws_security_group.this"},
		{UID: "u-reg-1", OwningRepoID: "repo-owner", ModuleAddress: "module.db_cluster", ModuleNames: []string{"db_cluster"}, ResourceName: "aws_security_group.this"},
		{UID: "u-deleted", OwningRepoID: "repo-owner", ModuleAddress: "module.deleted_mod", ModuleNames: []string{"deleted_mod"}, ResourceName: "aws_s3_bucket.this"},
		{UID: "u-local", OwningRepoID: "repo-owner", ModuleAddress: "module.local_mod", ModuleNames: []string{"local_mod"}, ResourceName: "aws_s3_bucket.this"},
	}

	var calls []struct {
		query string
		rows  []map[string]any
	}
	runRead := func(_ context.Context, query string, params map[string]any) ([]map[string]any, error) {
		rows := params["rows"].([]map[string]any)
		calls = append(calls, struct {
			query string
			rows  []map[string]any
		}{query: query, rows: rows})

		if strings.Contains(query, "MATCH (m:TerraformModule") {
			return []map[string]any{
				{
					"owning_repo_id": "repo-owner",
					"module_name":    "rds",
					"target_uid":     "mod-rds",
					"module_source":  "https://git.corp.example/org/tf-rds.git//modules/cluster?ref=v1.0",
					"module_path":    "main.tf",
				},
				{
					"owning_repo_id": "repo-owner",
					"module_name":    "db_cluster",
					"target_uid":     "mod-db-cluster",
					"module_source":  "tfr://app.terraform.io/org/rds/aws",
					"module_path":    "main.tf",
				},
				{
					"owning_repo_id": "repo-owner",
					"module_name":    "local_mod",
					"target_uid":     "mod-local",
					"module_source":  "./modules/local",
					"module_path":    "main.tf",
				},
			}, nil
		}
		return []map[string]any{
			{
				"owning_repo_id":                    "repo-owner",
				"address":                           "aws_rds_cluster_instance.this",
				"target_uid":                        "res-rds-cluster-this",
				"target_repo_id":                    "repo-tf-rds",
				"target_relative_path":              "modules/cluster/main.tf",
				"target_repo_normalized_remote_url": "https://git.corp.example/org/tf-rds",
				"target_repo_remote_url":            "ssh://git@git.corp.example:22/org/tf-rds.git",
				"target_repo_slug":                  "org/tf-rds",
				"target_repo_name":                  "tf-rds",
			},
			{
				"owning_repo_id":                    "repo-owner",
				"address":                           "aws_rds_cluster_instance.this",
				"target_uid":                        "res-unrelated-repo",
				"target_repo_id":                    "repo-other",
				"target_relative_path":              "modules/cluster/main.tf",
				"target_repo_normalized_remote_url": "https://git.corp.example/org/other",
			},
		}, nil
	}

	got, err := cyphertfstate.RunTerraformStateExternalModuleMatchQueries(context.Background(), runRead, queries, matcher)
	if err != nil {
		t.Fatalf("cyphertfstate.RunTerraformStateExternalModuleMatchQueries() error = %v", err)
	}
	if len(calls) != 2 {
		t.Fatalf("Bolt read calls = %d, want 2 (declaration lookup first, then cross-repo resource lookup)", len(calls))
	}
	if !strings.Contains(calls[0].query, "MATCH (m:TerraformModule") {
		t.Fatalf("first Bolt query must be TerraformModule declaration lookup:\n%s", calls[0].query)
	}
	// 6 queries across 4 distinct (repo, module_name) pairs -> 4 deduplicated rows.
	if len(calls[0].rows) != 4 {
		t.Fatalf("declaration lookup rows = %d, want 4 deduplicated pairs: %+v", len(calls[0].rows), calls[0].rows)
	}
	// Only module.rds is an external git module; 2 instances share 1 (repo, address) pair -> 1 deduplicated row.
	if len(calls[1].rows) != 1 || calls[1].rows[0]["address"] != "aws_rds_cluster_instance.this" {
		t.Fatalf("resource lookup rows = %+v, want 1 deduplicated row for aws_rds_cluster_instance.this", calls[1].rows)
	}
	for _, uid := range []string{"u-rds-0", "u-rds-1"} {
		if got[uid].TargetKind != "TerraformResource" || got[uid].TargetUID != "res-rds-cluster-this" {
			t.Fatalf("%s = %+v, want TerraformResource res-rds-cluster-this", uid, got[uid])
		}
	}
	for _, uid := range []string{"u-reg-0", "u-reg-1"} {
		if got[uid].TargetKind != "TerraformModule" || got[uid].TargetUID != "mod-db-cluster" {
			t.Fatalf("%s = %+v, want TerraformModule mod-db-cluster", uid, got[uid])
		}
	}
	if _, exists := got["u-deleted"]; exists {
		t.Fatalf("u-deleted matched %+v, want absent", got["u-deleted"])
	}
	if _, exists := got["u-local"]; exists {
		t.Fatalf("u-local matched %+v, want absent", got["u-local"])
	}
}

func TestRunTerraformStateExternalModuleMatchQueriesPropagatesBackendPathScoping(t *testing.T) {
	t.Parallel()

	matcher := cyphertfstate.ExternalModuleSourceMatcher{
		IsExternalSource: tfstate.IsExternalModuleSource,
		ParseGitSource:   tfstate.ParseGitModuleSource,
		NormalizeGitURL:  tfstate.NormalizeGitRepoURL,
	}
	queries := []cyphertfstate.TerraformStateExternalModuleMatchQuery{
		{UID: "u-qa", OwningRepoID: "repo-mono", BackendUID: "backend-qa", ModuleAddress: "module.apigw", ModuleNames: []string{"apigw"}, ResourceName: "aws_apigatewayv2_api.this"},
		{UID: "u-prod", OwningRepoID: "repo-mono", BackendUID: "backend-prod", ModuleAddress: "module.apigw", ModuleNames: []string{"apigw"}, ResourceName: "aws_apigatewayv2_api.this"},
	}
	runRead := func(_ context.Context, _ string, _ map[string]any) ([]map[string]any, error) {
		return []map[string]any{
			{"owning_repo_id": "repo-mono", "backend_uid": "backend-qa", "backend_path": "environments/qa/backend.tf", "module_name": "apigw", "target_uid": "mod-qa", "module_source": "terraform-aws-modules/apigateway-v2/aws", "module_path": "environments/qa/resources.tf"},
			{"owning_repo_id": "repo-mono", "backend_uid": "backend-qa", "backend_path": "environments/qa/backend.tf", "module_name": "apigw", "target_uid": "mod-prod", "module_source": "terraform-aws-modules/apigateway-v2/aws", "module_path": "environments/prod/resources.tf"},
			{"owning_repo_id": "repo-mono", "backend_uid": "backend-prod", "backend_path": "environments/prod/backend.tf", "module_name": "apigw", "target_uid": "mod-qa", "module_source": "terraform-aws-modules/apigateway-v2/aws", "module_path": "environments/qa/resources.tf"},
			{"owning_repo_id": "repo-mono", "backend_uid": "backend-prod", "backend_path": "environments/prod/backend.tf", "module_name": "apigw", "target_uid": "mod-prod", "module_source": "terraform-aws-modules/apigateway-v2/aws", "module_path": "environments/prod/resources.tf"},
		}, nil
	}

	got, err := cyphertfstate.RunTerraformStateExternalModuleMatchQueries(context.Background(), runRead, queries, matcher)
	if err != nil {
		t.Fatalf("cyphertfstate.RunTerraformStateExternalModuleMatchQueries() error = %v", err)
	}
	if got["u-qa"].TargetUID != "mod-qa" || got["u-qa"].Ambiguous {
		t.Fatalf("u-qa = %+v, want unique mod-qa", got["u-qa"])
	}
	if got["u-prod"].TargetUID != "mod-prod" || got["u-prod"].Ambiguous {
		t.Fatalf("u-prod = %+v, want unique mod-prod", got["u-prod"])
	}
}
