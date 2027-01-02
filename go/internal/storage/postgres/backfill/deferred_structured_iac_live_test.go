// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backfill_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #13844 disposable PostgreSQL 18 proof that arbitrary-path Crossplane and CloudFormation file facts whose v2 family predicate is not true still load through the sidecar UNION ALL arm and emit structured evidence; enrolled in the live-postgres-readiness runner; wall time is logged, not gated
//eshu:readiness:env ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/relationships"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	factkeys "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/keys"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/testfixtures"
)

func TestDeferredScopedQueryLoadsStructuredCrossplaneAndCloudFormationViaSidecarUnion(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the structured Crossplane/CloudFormation sidecar load proof")
	}

	ctx := context.Background()
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	defer func() { _ = db.Close() }()
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	schemaName := fmt.Sprintf("iac_sidecar_proof_%d", time.Now().UnixNano())
	if _, err := db.ExecContext(ctx, "CREATE SCHEMA "+schemaName); err != nil {
		t.Fatalf("create proof schema: %v", err)
	}
	defer func() { _, _ = db.ExecContext(context.Background(), "DROP SCHEMA "+schemaName+" CASCADE") }()
	if _, err := db.ExecContext(ctx, "SET search_path TO "+schemaName); err != nil {
		t.Fatalf("set search_path: %v", err)
	}
	if _, err := db.ExecContext(ctx, testfixtures.DeferredPartitionProofSchemaSQL); err != nil {
		t.Fatalf("create proof tables: %v", err)
	}

	observedAt := time.Date(2026, time.June, 1, 0, 0, 0, 0, time.UTC)
	cases := []struct {
		name         string
		scopeID      string
		generationID string
		factID       string
		sourceRepo   string
		relativePath string
		payload      map[string]any
		catalog      []relationships.CatalogEntry
		wantKind     relationships.EvidenceKind
		wantTarget   string
	}{
		{
			name:         "providers.yaml Crossplane package",
			scopeID:      "git-repository-scope:platform-gitops",
			generationID: "gen-platform-gitops",
			factID:       "fact-crossplane-providers",
			sourceRepo:   "platform-gitops",
			relativePath: "providers.yaml",
			payload: map[string]any{
				"repo_id":       "platform-gitops",
				"relative_path": "providers.yaml",
				"parsed_file_data": map[string]any{
					"crossplane_packages": []any{
						map[string]any{
							"kind":         "Provider",
							"package":      "ghcr.io/example-org/configuration-platform:v1.4.0",
							"package_kind": "Provider",
							"object_name":  "provider-aws",
							"ref_kind":     "crossplane_package_install",
						},
					},
				},
			},
			catalog: []relationships.CatalogEntry{
				{RepoID: "platform-gitops", Aliases: []string{"platform-gitops"}},
				{RepoID: "configuration-platform", Aliases: []string{"configuration-platform", "example-org/configuration-platform"}},
			},
			wantKind:   relationships.EvidenceKindCrossplanePackageInstall,
			wantTarget: "configuration-platform",
		},
		{
			name:         "infra/stack.yaml CloudFormation template",
			scopeID:      "git-repository-scope:platform-stack",
			generationID: "gen-platform-stack",
			factID:       "fact-cfn-stack",
			sourceRepo:   "platform-stack",
			relativePath: "infra/stack.yaml",
			payload: map[string]any{
				"repo_id":       "platform-stack",
				"relative_path": "infra/stack.yaml",
				"parsed_file_data": map[string]any{
					"cloudformation_resources": []any{
						map[string]any{
							"name":          "ServerlessApp",
							"resource_type": "AWS::Serverless::Application",
							"template_url":  "https://github.com/acme/shared-lambda-templates/app.yaml",
						},
					},
				},
			},
			catalog: []relationships.CatalogEntry{
				{RepoID: "platform-stack", Aliases: []string{"platform-stack"}},
				{RepoID: "shared-lambda-templates", Aliases: []string{"shared-lambda-templates"}},
			},
			wantKind:   relationships.EvidenceKindCloudFormationTemplateURL,
			wantTarget: "shared-lambda-templates",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := db.ExecContext(ctx,
				"INSERT INTO ingestion_scopes (scope_id, partition_key, active_generation_id) VALUES ($1, $2, $3)",
				tc.scopeID, tc.sourceRepo, tc.generationID); err != nil {
				t.Fatalf("seed scope: %v", err)
			}
			if _, err := db.ExecContext(ctx,
				"INSERT INTO scope_generations (generation_id, scope_id, ingested_at) VALUES ($1, $2, $3)",
				tc.generationID, tc.scopeID, observedAt); err != nil {
				t.Fatalf("seed generation: %v", err)
			}

			payloadJSON, err := json.Marshal(tc.payload)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records
  (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
VALUES ($1, $2, $3, 'file', $1, 'git', $1, $4, $4, $5::jsonb)`,
				tc.factID, tc.scopeID, tc.generationID, observedAt, payloadJSON); err != nil {
				t.Fatalf("seed file fact: %v", err)
			}

			var familyMatch sql.NullBool
			predicateSQL := `SELECT (` + backfill.DeferredRelationshipFamilyCandidatePredicateSQL + `) FROM fact_records AS fact WHERE fact.fact_id = $1`
			if err := db.QueryRowContext(ctx, predicateSQL, tc.factID).Scan(&familyMatch); err != nil {
				t.Fatalf("evaluate family predicate: %v", err)
			}
			if familyMatch.Valid && familyMatch.Bool {
				t.Fatal("structured fixture unexpectedly matched the v2 family predicate; sidecar arm would not be isolated")
			}

			envelope := facts.Envelope{
				FactID:       tc.factID,
				ScopeID:      tc.scopeID,
				GenerationID: tc.generationID,
				FactKind:     "file",
				Payload:      tc.payload,
			}
			if err := factkeys.RefreshRelationshipReferenceCandidateKeys(ctx, postgres.SQLDB{DB: db}, []facts.Envelope{envelope}); err != nil {
				t.Fatalf("write sidecar row: %v", err)
			}

			loaded := loadDeferredSidecarFacts(t, ctx, db, tc.catalog, tc.scopeID, tc.generationID)
			if len(loaded) != 1 || loaded[0].FactID != tc.factID {
				t.Fatalf("deferred load = %#v, want [%s] via sidecar UNION ALL", loaded, tc.factID)
			}
			evidence := relationships.DiscoverEvidence(loaded, tc.catalog)
			found := false
			for _, item := range evidence {
				if item.EvidenceKind == tc.wantKind && item.TargetRepoID == tc.wantTarget {
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("DiscoverEvidence after deferred load = %#v, want %s -> %s", evidence, tc.wantKind, tc.wantTarget)
			}
		})
	}

	t.Run("empty structured buckets stay unloaded", func(t *testing.T) {
		const (
			scopeID      = "git-repository-scope:empty-yaml"
			generationID = "gen-empty-yaml"
			factID       = "fact-empty-yaml"
			sourceRepo   = "empty-yaml"
		)
		if _, err := db.ExecContext(ctx,
			"INSERT INTO ingestion_scopes (scope_id, partition_key, active_generation_id) VALUES ($1, $2, $3)",
			scopeID, sourceRepo, generationID); err != nil {
			t.Fatalf("seed empty scope: %v", err)
		}
		if _, err := db.ExecContext(ctx,
			"INSERT INTO scope_generations (generation_id, scope_id, ingested_at) VALUES ($1, $2, $3)",
			generationID, scopeID, observedAt); err != nil {
			t.Fatalf("seed empty generation: %v", err)
		}
		payload := map[string]any{
			"repo_id":       sourceRepo,
			"relative_path": "providers.yaml",
			// Include a catalog alias token so matched_fact_ids would admit this
			// row if either sidecar bit were erroneously set to TRUE.
			"description": "notes mentioning configuration-platform",
			"parsed_file_data": map[string]any{
				"crossplane_packages":      []any{},
				"cloudformation_resources": []any{},
			},
		}
		payloadJSON, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records
  (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
VALUES ($1, $2, $3, 'file', $1, 'git', $1, $4, $4, $5::jsonb)`,
			factID, scopeID, generationID, observedAt, payloadJSON); err != nil {
			t.Fatalf("seed empty file fact: %v", err)
		}
		envelope := facts.Envelope{
			FactID:       factID,
			ScopeID:      scopeID,
			GenerationID: generationID,
			FactKind:     "file",
			Payload:      payload,
		}
		if err := factkeys.RefreshRelationshipReferenceCandidateKeys(ctx, postgres.SQLDB{DB: db}, []facts.Envelope{envelope}); err != nil {
			t.Fatalf("write empty sidecar row: %v", err)
		}
		var crossplaneFlag, cloudFormationFlag bool
		if err := db.QueryRowContext(ctx, `
SELECT crossplane_packages_nonempty, cloudformation_nonempty
FROM relationship_reference_candidate_keys
WHERE fact_id = $1`, factID).Scan(&crossplaneFlag, &cloudFormationFlag); err != nil {
			t.Fatalf("query empty sidecar flags: %v", err)
		}
		if crossplaneFlag || cloudFormationFlag {
			t.Fatalf("empty sidecar flags = (crossplane=%v, cloudformation=%v), want (false, false)", crossplaneFlag, cloudFormationFlag)
		}
		catalog := []relationships.CatalogEntry{
			{RepoID: sourceRepo, Aliases: []string{sourceRepo}},
			{RepoID: "configuration-platform", Aliases: []string{"configuration-platform"}},
		}
		loaded := loadDeferredSidecarFacts(t, ctx, db, catalog, scopeID, generationID)
		if len(loaded) != 0 {
			t.Fatalf("empty structured buckets loaded %#v, want none", loaded)
		}
	})
}
