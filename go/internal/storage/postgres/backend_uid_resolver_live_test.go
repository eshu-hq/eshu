// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/content"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
	coretfstate "github.com/eshu-hq/eshu/go/internal/tfstate"
)

func TestPostgresTerraformBackendUIDResolverRoundTripLive(t *testing.T) {
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		dsn = identitySupportProofDSN(t)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	database, _ := openReducerFairnessDBWithSchema(t, ctx, dsn)
	query := tfstate.PostgresTerraformBackendQuery{DB: SQLDB{DB: database}}

	seedUIDScope := func(scopeSuffix, factPayloadsRepo string, filePayloads map[string]string) {
		t.Helper()
		scopeID := "repo_snapshot:tf12220-" + scopeSuffix
		genID := "gen:tf12220-" + scopeSuffix
		repoID := "tf12220-" + scopeSuffix
		observed := time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC)

		if _, err := database.ExecContext(ctx, `DELETE FROM ingestion_scopes WHERE scope_id = $1`, scopeID); err != nil {
			t.Fatalf("delete prior scope %s: %v", scopeID, err)
		}
		t.Cleanup(func() {
			_, _ = database.ExecContext(context.Background(), `DELETE FROM ingestion_scopes WHERE scope_id = $1`, scopeID)
		})
		if _, err := database.ExecContext(ctx, `
INSERT INTO ingestion_scopes
    (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key,
     observed_at, ingested_at, status, active_generation_id)
VALUES ($1, 'repo_snapshot', 'git', $4, 'git', $4, $2, $2, 'active', $3)
`, scopeID, observed, genID, repoID); err != nil {
			t.Fatalf("insert scope %s: %v", scopeID, err)
		}
		if _, err := database.ExecContext(ctx, `
INSERT INTO scope_generations
    (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at)
VALUES ($1, $2, 'commit', $3, $3, 'active', $3)
`, genID, scopeID, observed); err != nil {
			t.Fatalf("insert generation %s: %v", genID, err)
		}
		insertFact := func(factID, kind, payload string) {
			t.Helper()
			if _, err := database.ExecContext(ctx, `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system,
     source_fact_key, observed_at, ingested_at, payload)
VALUES ($1, $2, $3, $4, fact_domain_family($4), $1, 'git', $1, $5, $5, $6::jsonb)
`, factID, scopeID, genID, kind, observed, payload); err != nil {
				t.Fatalf("insert fact %s: %v", factID, err)
			}
		}
		insertFact("fact:"+scopeID+":repo", "repository", factPayloadsRepo)
		for suffix, payload := range filePayloads {
			insertFact("fact:"+scopeID+":file:"+suffix, "file", payload)
		}
	}

	seedUIDScope("uid-unique", `{"repo_id":"tf12220-uid-unique","local_path":"/repos/tf12220-uid-unique","relative_path":"repo.json"}`, map[string]string{
		"main": `{"repo_id":"tf12220-uid-unique","relative_path":"envs/prod/backend.tf","parsed_file_data":{"terraform_backends":[{
			"backend_kind":"s3","bucket":"tf12220-uid-bucket","bucket_is_literal":true,
			"key":"prod/terraform.tfstate","key_is_literal":true,
			"region":"us-east-1","region_is_literal":true,
			"path":"/repos/tf12220-uid-unique/envs/prod/backend.tf","line_number":7
		}]}}`,
	})
	seedUIDScope("uid-dup", `{"repo_id":"tf12220-uid-dup","local_path":"/repos/tf12220-uid-dup","relative_path":"repo.json"}`, map[string]string{
		"a": `{"repo_id":"tf12220-uid-dup","relative_path":"envs/a/backend.tf","parsed_file_data":{"terraform_backends":[{
			"backend_kind":"s3","bucket":"tf12220-dup-bucket","bucket_is_literal":true,
			"key":"dup/terraform.tfstate","key_is_literal":true,
			"region":"us-east-1","region_is_literal":true,
			"path":"/repos/tf12220-uid-dup/envs/a/backend.tf","line_number":3
		}]}}`,
		"b": `{"repo_id":"tf12220-uid-dup","relative_path":"envs/b/backend.tf","parsed_file_data":{"terraform_backends":[{
			"backend_kind":"s3","bucket":"tf12220-dup-bucket","bucket_is_literal":true,
			"key":"dup/terraform.tfstate","key_is_literal":true,
			"region":"us-east-1","region_is_literal":true,
			"path":"/repos/tf12220-uid-dup/envs/b/backend.tf","line_number":5
		}]}}`,
	})
	seedUIDScope("uid-mixed", `{"repo_id":"tf12220-uid-mixed","local_path":"/repos/tf12220-uid-mixed","relative_path":"repo.json"}`, map[string]string{
		"a": `{"repo_id":"tf12220-uid-mixed","relative_path":"envs/a/backend.tf","parsed_file_data":{"terraform_backends":[{
			"backend_kind":"s3","bucket":"tf12220-mixed-bucket","bucket_is_literal":true,
			"key":"mixed/terraform.tfstate","key_is_literal":true,
			"region":"us-east-1","region_is_literal":true,
			"path":"/repos/tf12220-uid-mixed/envs/a/backend.tf","line_number":3
		}]}}`,
		"b": `{"repo_id":"tf12220-uid-mixed","relative_path":"envs/b/backend.tf","parsed_file_data":{"terraform_backends":[{
			"backend_kind":"s3","bucket":"tf12220-mixed-bucket","bucket_is_literal":true,
			"key":"mixed/terraform.tfstate","key_is_literal":true,
			"region":"us-east-1","region_is_literal":true
		}]}}`,
	})

	uniqueHash := coretfstate.ScopeLocatorHash(coretfstate.BackendS3, "s3://tf12220-uid-bucket/prod/terraform.tfstate")
	dupHash := coretfstate.ScopeLocatorHash(coretfstate.BackendS3, "s3://tf12220-dup-bucket/dup/terraform.tfstate")
	mixedHash := coretfstate.ScopeLocatorHash(coretfstate.BackendS3, "s3://tf12220-mixed-bucket/mixed/terraform.tfstate")
	wantUID := content.CanonicalEntityID("tf12220-uid-unique", "envs/prod/backend.tf", "TerraformBackend", "s3", 7)

	resolver := tfstatebackend.NewResolver(query)
	singleAnchor, err := resolver.ResolveConfigCommitForBackend(ctx, "s3", uniqueHash)
	if err != nil {
		t.Fatalf("ResolveConfigCommitForBackend(unique) error = %v", err)
	}
	if singleAnchor.RepoID != "tf12220-uid-unique" || singleAnchor.BackendUID != wantUID {
		t.Fatalf("singleAnchor = (%q, %q), want (tf12220-uid-unique, %q)", singleAnchor.RepoID, singleAnchor.BackendUID, wantUID)
	}

	kUnique := tfstatebackend.BackendLocatorKey{BackendKind: "s3", LocatorHash: uniqueHash}
	kDup := tfstatebackend.BackendLocatorKey{BackendKind: "s3", LocatorHash: dupHash}
	kMixed := tfstatebackend.BackendLocatorKey{BackendKind: "s3", LocatorHash: mixedHash}
	batch, err := resolver.ResolveConfigCommitsForBackends(ctx, []tfstatebackend.BackendLocatorKey{kUnique, kDup, kMixed})
	if err != nil {
		t.Fatalf("ResolveConfigCommitsForBackends error = %v", err)
	}
	if res := batch[kUnique]; res.Err != nil || res.Anchor.RepoID != "tf12220-uid-unique" || res.Anchor.BackendUID != wantUID {
		t.Fatalf("batch[kUnique] = %+v, want (tf12220-uid-unique, %q)", res, wantUID)
	}
	if res := batch[kDup]; res.Err != nil || res.Anchor.RepoID != "tf12220-uid-dup" || res.Anchor.BackendUID != "" {
		t.Fatalf("batch[kDup] = %+v, want (tf12220-uid-dup, empty BackendUID)", res)
	}
	if res := batch[kMixed]; res.Err != nil || res.Anchor.RepoID != "tf12220-uid-mixed" || res.Anchor.BackendUID != "" {
		t.Fatalf("batch[kMixed] = %+v, want (tf12220-uid-mixed, empty BackendUID)", res)
	}
}
