// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iac

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #8927 pinned PostgreSQL 18.6 IaC inventory store proof; all three package roots passed in 0.07 to 0.12 seconds of test time on the unchanged source
//eshu:readiness:env ESHU_IAC_INVENTORY_LIVE ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	pgstore "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	_ "github.com/jackc/pgx/v5/stdlib"
)

// TestPostgresIaCInventoryStoreLive proves migration execution, generation
// rollover, duplicate collapse, authorization, stable keyset pagination, and
// cancellation against an explicitly selected disposable Postgres database.
func TestPostgresIaCInventoryStoreLive(t *testing.T) {
	if os.Getenv("ESHU_IAC_INVENTORY_LIVE") != "1" {
		t.Skip("set ESHU_IAC_INVENTORY_LIVE=1 and ESHU_POSTGRES_DSN to run")
	}
	dsn := os.Getenv("ESHU_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("ESHU_POSTGRES_DSN not set")
	}

	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open Postgres: %v", err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close Postgres: %v", err)
		}
	})
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("open dedicated connection: %v", err)
	}
	t.Cleanup(func() {
		if err := conn.Close(); err != nil {
			t.Errorf("close dedicated connection: %v", err)
		}
	})

	schema := fmt.Sprintf("iac_inventory_proof_%d", time.Now().UnixNano())
	if _, err := conn.ExecContext(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatalf("create proof schema: %v", err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		if _, err := conn.ExecContext(cleanupCtx, "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Errorf("drop proof schema: %v", err)
		}
	})
	if _, err := conn.ExecContext(ctx, "SET search_path TO "+schema); err != nil {
		t.Fatalf("set proof search path: %v", err)
	}
	if _, err := conn.ExecContext(ctx, `
CREATE TABLE scope_generations (
  scope_id text NOT NULL,
  generation_id text NOT NULL,
  status text NOT NULL,
  ingested_at timestamptz NOT NULL,
  PRIMARY KEY (scope_id, generation_id)
);
CREATE TABLE fact_records (
  fact_id text PRIMARY KEY,
  scope_id text NOT NULL,
  generation_id text NOT NULL,
  fact_kind text NOT NULL,
  is_tombstone boolean NOT NULL DEFAULT false,
  payload jsonb NOT NULL
)`); err != nil {
		t.Fatalf("create proof tables: %v", err)
	}
	for attempt := 1; attempt <= 2; attempt++ {
		if _, err := conn.ExecContext(ctx, pgstore.MigrationSQL("iac_active_inventory_index")); err != nil {
			t.Fatalf("apply IaC inventory migration attempt %d: %v", attempt, err)
		}
	}
	seedIaCInventoryLiveProof(t, ctx, conn)

	store := NewPostgresIaCInventoryStore(conn)
	access := issue5262ScopedAccess("repository:r1", "scope:s1")
	started := time.Now()
	first, err := store.SearchActive(ctx, InventorySearch{
		Kind:  resourceKindResource,
		Limit: 1,
	}, access)
	if err != nil {
		t.Fatalf("search first current page: %v", err)
	}
	if len(first) != 1 || first[0].ID != "content-entity:resource-app" {
		t.Fatalf("first page = %#v, want current app resource", first)
	}
	second, err := store.SearchActive(ctx, InventorySearch{
		Kind:      resourceKindResource,
		AfterName: first[0].Name,
		AfterID:   first[0].ID,
		Limit:     1,
	}, access)
	if err != nil {
		t.Fatalf("search second current page: %v", err)
	}
	if len(second) != 1 || second[0].ID != "content-entity:resource-logs" {
		t.Fatalf("second page = %#v, want current logs resource", second)
	}
	if first[0].ID == second[0].ID {
		t.Fatalf("stable pages repeated identity %q", first[0].ID)
	}

	search, err := store.SearchActive(ctx, InventorySearch{
		Kind:  resourceKindResource,
		Query: "logging.tf",
		Limit: 10,
	}, access)
	if err != nil {
		t.Fatalf("search current source path: %v", err)
	}
	if len(search) != 1 || search[0].ID != "content-entity:resource-logs" ||
		search[0].GenerationID != "generation:active" {
		t.Fatalf("source search = %#v, want active logs identity", search)
	}

	summary, err := store.Summary(ctx, access, 200)
	if err != nil {
		t.Fatalf("summarize current inventory: %v", err)
	}
	if summary.Total != 4 || summary.ByKind[resourceKindResource] != 2 ||
		summary.ByKind[resourceKindModule] != 1 ||
		summary.ByKind[resourceKindDataSource] != 1 {
		t.Fatalf("current summary = %#v, want total 4 with 2/1/1 kinds", summary)
	}

	allScopes := querycontract.RepositoryAccessFilter{AllScopes: true}
	newer, err := store.SearchActive(ctx, InventorySearch{
		Kind:  resourceKindResource,
		Query: "replacement",
		Limit: 10,
	}, allScopes)
	if err != nil {
		t.Fatalf("search duplicate replacement: %v", err)
	}
	if len(newer) != 1 || newer[0].ID != "content-entity:resource-app" ||
		newer[0].GenerationID != "generation:other" {
		t.Fatalf("cross-scope duplicate = %#v, want newest active generation", newer)
	}
	historical, err := store.SearchActive(ctx, InventorySearch{
		Kind:  resourceKindResource,
		Query: "historical",
		Limit: 10,
	}, allScopes)
	if err != nil {
		t.Fatalf("search historical inventory: %v", err)
	}
	if len(historical) != 0 {
		t.Fatalf("historical inventory leaked: %#v", historical)
	}
	unauthorized, err := store.SearchActive(ctx, InventorySearch{
		Kind:  resourceKindResource,
		Query: "private",
		Limit: 10,
	}, access)
	if err != nil {
		t.Fatalf("search out-of-grant inventory: %v", err)
	}
	if len(unauthorized) != 0 {
		t.Fatalf("out-of-grant inventory leaked: %#v", unauthorized)
	}
	literalWildcard, err := store.SearchActive(ctx, InventorySearch{
		Kind:  resourceKindResource,
		Query: "%",
		Limit: 10,
	}, access)
	if err != nil {
		t.Fatalf("search literal wildcard: %v", err)
	}
	if len(literalWildcard) != 0 {
		t.Fatalf("literal wildcard search matched inventory: %#v", literalWildcard)
	}

	cancelled, cancelNow := context.WithCancel(ctx)
	cancelNow()
	if _, err := store.SearchActive(cancelled, InventorySearch{
		Kind:  resourceKindResource,
		Limit: 10,
	}, allScopes); err == nil {
		t.Fatal("cancelled inventory search succeeded")
	}

	t.Run("state-resource real tfstatev1 cassette schema and shared-address pagination", func(t *testing.T) {
		stateSchema := fmt.Sprintf("iac_state_proof_%d", time.Now().UnixNano())
		if _, err := conn.ExecContext(ctx, "CREATE SCHEMA "+stateSchema); err != nil {
			t.Fatalf("create state proof schema: %v", err)
		}
		defer func() {
			cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cleanupCancel()
			_, _ = conn.ExecContext(cleanupCtx, "SET search_path TO "+schema)
			_, _ = conn.ExecContext(cleanupCtx, "DROP SCHEMA IF EXISTS "+stateSchema+" CASCADE")
		}()
		if _, err := conn.ExecContext(ctx, "SET search_path TO "+stateSchema); err != nil {
			t.Fatalf("set state proof search path: %v", err)
		}
		if _, err := conn.ExecContext(ctx, `
CREATE TABLE scope_generations (
  scope_id text NOT NULL,
  generation_id text NOT NULL,
  status text NOT NULL,
  ingested_at timestamptz NOT NULL,
  PRIMARY KEY (scope_id, generation_id)
);
CREATE TABLE fact_records (
  fact_id text PRIMARY KEY,
  scope_id text NOT NULL,
  generation_id text NOT NULL,
  fact_kind text NOT NULL,
  is_tombstone boolean NOT NULL DEFAULT false,
  payload jsonb NOT NULL
)`); err != nil {
			t.Fatalf("create state proof tables: %v", err)
		}
		if _, err := conn.ExecContext(ctx, pgstore.MigrationSQL("iac_active_inventory_index")); err != nil {
			t.Fatalf("apply IaC inventory migration in state schema: %v", err)
		}

		cassetteBytes, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "testdata", "cassettes", "terraformstate", "supply-chain-demo.json"))
		if err != nil {
			t.Fatalf("read terraformstate cassette: %v", err)
		}
		var cassette struct {
			Scopes []struct {
				ScopeID      string `json:"scope_id"`
				GenerationID string `json:"generation_id"`
				Facts        []struct {
					FactKind      string          `json:"fact_kind"`
					StableFactKey string          `json:"stable_fact_key"`
					Payload       json.RawMessage `json:"payload"`
				} `json:"facts"`
			} `json:"scopes"`
		}
		if err := json.Unmarshal(cassetteBytes, &cassette); err != nil {
			t.Fatalf("decode terraformstate cassette: %v", err)
		}
		for sIdx, sc := range cassette.Scopes {
			if _, err := conn.ExecContext(ctx, `
INSERT INTO scope_generations (scope_id, generation_id, status, ingested_at)
VALUES ($1, $2, 'active', '2026-06-25T00:00:00Z'::timestamptz)`, sc.ScopeID, sc.GenerationID); err != nil {
				t.Fatalf("insert cassette scope %s: %v", sc.ScopeID, err)
			}
			for fIdx, f := range sc.Facts {
				if _, err := conn.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, is_tombstone, payload)
VALUES ($1, $2, $3, $4, false, $5::jsonb)`,
					fmt.Sprintf("cassette:%d:%d:%s", sIdx, fIdx, f.StableFactKey),
					sc.ScopeID, sc.GenerationID, f.FactKind, []byte(f.Payload),
				); err != nil {
					t.Fatalf("insert cassette fact %s: %v", f.StableFactKey, err)
				}
			}
		}

		stateStore := NewPostgresIaCInventoryStore(conn)
		ecsRows, err := stateStore.SearchActive(ctx, InventorySearch{
			Kind:     resourceKindStateResource,
			Type:     "aws_ecs_cluster",
			Provider: "aws",
			Limit:    10,
		}, querycontract.RepositoryAccessFilter{AllScopes: true})
		if err != nil {
			t.Fatalf("search real tfstatev1 aws_ecs_cluster: %v", err)
		}
		if len(ecsRows) != 1 || ecsRows[0].Name != "module.ecs.aws_ecs_cluster.supply-chain-demo" {
			t.Fatalf("cassette state-resource search = %#v, want [module.ecs.aws_ecs_cluster.supply-chain-demo]", ecsRows)
		}

		// F2 proof: 3 scopes sharing aws_s3_bucket.logs (with duplicates inside a scope)
		// PLUS 70 scopes sharing aws_s3_bucket.lots (>64 cap) paged strictly with limit=1.
		seedSharedAddressScope := func(scopeID, genID, lineage, address string, extraFact bool) {
			t.Helper()
			if _, err := conn.ExecContext(ctx, `
INSERT INTO scope_generations (scope_id, generation_id, status, ingested_at)
VALUES ($1, $2, 'active', '2026-07-01T00:00:00Z'::timestamptz)`, scopeID, genID); err != nil {
				t.Fatalf("insert shared scope %s: %v", scopeID, err)
			}
			snapPayload, _ := json.Marshal(map[string]any{"lineage": lineage})
			resPayload, _ := json.Marshal(map[string]any{
				"address":  address,
				"type":     "aws_s3_bucket",
				"provider": `provider["registry.terraform.io/hashicorp/aws"]`,
			})
			if _, err := conn.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, is_tombstone, payload)
VALUES ($1, $2, $3, 'terraform_state_snapshot', false, $4::jsonb),
       ($5, $2, $3, 'terraform_state_resource', false, $6::jsonb)`,
				"snap:"+scopeID, scopeID, genID, snapPayload,
				"res:"+scopeID+":1", resPayload,
			); err != nil {
				t.Fatalf("insert shared facts for %s: %v", scopeID, err)
			}
			if extraFact {
				if _, err := conn.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, is_tombstone, payload)
VALUES ($1, $2, $3, 'terraform_state_resource', false, $4::jsonb)`,
					"res:"+scopeID+":2", scopeID, genID, resPayload,
				); err != nil {
					t.Fatalf("insert duplicate shared fact for %s: %v", scopeID, err)
				}
			}
		}

		wantLogs := make(map[string]struct{}, 3)
		for i, lineage := range []string{"lin-a", "lin-b", "lin-c"} {
			sc := fmt.Sprintf("state_snapshot:shared:logs:%d", i)
			seedSharedAddressScope(sc, "gen-logs", lineage, "aws_s3_bucket.logs", i == 0)
			wantLogs[terraformStateResourceUID(sc, lineage, "aws_s3_bucket.logs")] = struct{}{}
		}
		wantLots := make(map[string]struct{}, 70)
		for i := 0; i < 70; i++ {
			sc := fmt.Sprintf("state_snapshot:shared:lots:%03d", i)
			lineage := fmt.Sprintf("lin-lot-%03d", i)
			seedSharedAddressScope(sc, "gen-lots", lineage, "aws_s3_bucket.lots", false)
			wantLots[terraformStateResourceUID(sc, lineage, "aws_s3_bucket.lots")] = struct{}{}
		}

		// Page across ALL shared-address rows at limit=1; every single one of
		// the 3 logs + 70 lots rows must appear exactly once in strict (Name, ID) order.
		var seenLogs []string
		var seenLots []string
		var afterName, afterID string
		var prevName, prevID string
		for page := 0; page < 200; page++ {
			gotPage, err := stateStore.SearchActive(ctx, InventorySearch{
				Kind:      resourceKindStateResource,
				Type:      "aws_s3_bucket",
				Provider:  "aws",
				AfterName: afterName,
				AfterID:   afterID,
				Limit:     1,
			}, querycontract.RepositoryAccessFilter{AllScopes: true})
			if err != nil {
				t.Fatalf("page %d state-resource search: %v", page, err)
			}
			if len(gotPage) == 0 {
				break
			}
			row := gotPage[0]
			if prevName != "" && (row.Name < prevName || (row.Name == prevName && row.ID <= prevID)) {
				t.Fatalf("non-monotonic order at page %d: prev=(%q,%q) cur=(%q,%q)", page, prevName, prevID, row.Name, row.ID)
			}
			prevName, prevID = row.Name, row.ID
			afterName, afterID = row.Name, row.ID
			switch row.Name {
			case "aws_s3_bucket.logs":
				seenLogs = append(seenLogs, row.ID)
			case "aws_s3_bucket.lots":
				seenLots = append(seenLots, row.ID)
			}
		}
		if len(seenLogs) != len(wantLogs) {
			t.Fatalf("aws_s3_bucket.logs paged count = %d, want %d", len(seenLogs), len(wantLogs))
		}
		for _, id := range seenLogs {
			if _, ok := wantLogs[id]; !ok {
				t.Fatalf("unexpected logs uid %q", id)
			}
			delete(wantLogs, id)
		}
		if len(wantLogs) != 0 {
			t.Fatalf("missing logs uids: %v", wantLogs)
		}
		if len(seenLots) != 70 {
			t.Fatalf("aws_s3_bucket.lots paged count = %d, want 70 (exceeding old +64 cap)", len(seenLots))
		}
		for _, id := range seenLots {
			if _, ok := wantLots[id]; !ok {
				t.Fatalf("unexpected lots uid %q", id)
			}
			delete(wantLots, id)
		}
		if len(wantLots) != 0 {
			t.Fatalf("missing lots uids: %d missing", len(wantLots))
		}

		explainRows, err := conn.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT TEXT) "+stateResourceInventorySearchSQL,
			false, []string(nil), []string(nil), string(resourceKindStateResource), "", "aws_s3_bucket", "aws", "", "", "", 2)
		if err != nil {
			t.Fatalf("EXPLAIN stateResourceInventorySearchSQL: %v", err)
		}
		var planText strings.Builder
		for explainRows.Next() {
			var line string
			if err := explainRows.Scan(&line); err != nil {
				_ = explainRows.Close()
				t.Fatalf("scan EXPLAIN line: %v", err)
			}
			planText.WriteString(line)
			planText.WriteByte('\n')
		}
		_ = explainRows.Close()
		t.Logf("stateResourceInventorySearchSQL EXPLAIN (ANALYZE, BUFFERS):\n%s", planText.String())
	})

	var valid bool
	if err := conn.QueryRowContext(ctx, `
SELECT index.indisvalid
FROM pg_index AS index
JOIN pg_class AS relation ON relation.oid = index.indexrelid
WHERE relation.relname = 'fact_records_iac_active_inventory_idx'
`).Scan(&valid); err != nil {
		t.Fatalf("inspect IaC inventory index: %v", err)
	}
	if !valid {
		t.Fatal("IaC inventory index is not valid")
	}
	t.Logf("current IaC live proof completed in %s", time.Since(started))
}

func issue5262ScopedAccess(repositoryID, scopeID string) querycontract.RepositoryAccessFilter {
	return querycontract.RepositoryAccessFilter{
		AllowedRepositoryIDs: []string{repositoryID},
		AllowedScopeIDs:      []string{scopeID},
		Allowed: map[string]struct{}{
			repositoryID: {},
			scopeID:      {},
		},
	}
}

func seedIaCInventoryLiveProof(t *testing.T, ctx context.Context, conn *sql.Conn) {
	t.Helper()
	for _, generation := range []struct {
		scopeID, generationID, status, ingestedAt string
	}{
		{"scope:s1", "generation:old", "superseded", "2026-01-01T00:00:00Z"},
		{"scope:s1", "generation:active", "active", "2026-01-02T00:00:00Z"},
		{"scope:s2", "generation:other", "active", "2026-01-03T00:00:00Z"},
	} {
		if _, err := conn.ExecContext(ctx, `
INSERT INTO scope_generations (scope_id, generation_id, status, ingested_at)
VALUES ($1, $2, $3, $4::timestamptz)`, generation.scopeID, generation.generationID,
			generation.status, generation.ingestedAt); err != nil {
			t.Fatalf("insert generation %s: %v", generation.generationID, err)
		}
	}

	insertIaCFact := func(
		factID, scopeID, generationID, entityID, entityName, entityType,
		repositoryID, relativePath, itemType, provider string,
		tombstone bool,
	) {
		t.Helper()
		metadata := map[string]string{"provider": provider}
		if entityType == "TerraformDataSource" {
			metadata["data_type"] = itemType
		} else {
			metadata["resource_type"] = itemType
		}
		payload, err := json.Marshal(map[string]any{
			"entity_id":       entityID,
			"entity_name":     entityName,
			"entity_type":     entityType,
			"repo_id":         repositoryID,
			"relative_path":   relativePath,
			"entity_metadata": metadata,
		})
		if err != nil {
			t.Fatalf("marshal fact %s: %v", factID, err)
		}
		if _, err := conn.ExecContext(ctx, `
INSERT INTO fact_records (
  fact_id, scope_id, generation_id, fact_kind, is_tombstone, payload
) VALUES ($1, $2, $3, 'content_entity', $4, $5::jsonb)`, factID, scopeID,
			generationID, tombstone, payload); err != nil {
			t.Fatalf("insert fact %s: %v", factID, err)
		}
	}

	insertIaCFact("fact:old", "scope:s1", "generation:old", "content-entity:old",
		"aws_s3_bucket.historical", "TerraformResource", "repository:r1", "old.tf",
		"aws_s3_bucket", "aws", false)
	insertIaCFact("fact:app-a", "scope:s1", "generation:active", "content-entity:resource-app",
		"aws_s3_bucket.app", "TerraformResource", "repository:r1", "app.tf",
		"aws_s3_bucket", "aws", false)
	insertIaCFact("fact:app-b", "scope:s1", "generation:active", "content-entity:resource-app",
		"aws_s3_bucket.app", "TerraformResource", "repository:r1", "app.tf",
		"aws_s3_bucket", "aws", false)
	insertIaCFact("fact:logs", "scope:s1", "generation:active", "content-entity:resource-logs",
		"aws_s3_bucket.logs", "TerraformResource", "repository:r1", "logging.tf",
		"aws_s3_bucket", "aws", false)
	insertIaCFact("fact:module", "scope:s1", "generation:active", "content-entity:module",
		"network", "TerraformModule", "repository:r1", "modules/network/main.tf",
		"module", "", false)
	insertIaCFact("fact:data", "scope:s1", "generation:active", "content-entity:data",
		"data.aws_caller_identity.current", "TerraformDataSource", "repository:r1", "identity.tf",
		"aws_caller_identity", "aws", false)
	insertIaCFact("fact:tombstone", "scope:s1", "generation:active", "content-entity:tombstone",
		"aws_s3_bucket.deleted", "TerraformResource", "repository:r1", "deleted.tf",
		"aws_s3_bucket", "aws", true)
	insertIaCFact("fact:replacement", "scope:s2", "generation:other", "content-entity:resource-app",
		"aws_s3_bucket.replacement", "TerraformResource", "repository:r2", "replacement.tf",
		"aws_s3_bucket", "aws", false)
	insertIaCFact("fact:private", "scope:s2", "generation:other", "content-entity:private",
		"aws_s3_bucket.private", "TerraformResource", "repository:r2", "private.tf",
		"aws_s3_bucket", "aws", false)
}
