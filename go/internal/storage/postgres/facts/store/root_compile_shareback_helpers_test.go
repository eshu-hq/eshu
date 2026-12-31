// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/projector/runtime"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/winners"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

const generationRetentionMigratedSchemaRequiredEnv = "ESHU_REQUIRE_RETENTION_MIGRATED_SCHEMA_PROOF"

var (
	buildWinnersKeyedNarrowSQL      = winners.BuildWinnersKeyedNarrowSQL
	buildWinnersKeyedScopeIdentsSQL = winners.BuildWinnersKeyedScopeIdentsSQL
	buildWinnersKeyedActiveFactsSQL = winners.BuildWinnersKeyedActiveFactsSQL
	addWinnersKeyedOperatorFactsSQL = winners.AddWinnersKeyedOperatorFactsSQL
)

func openGenerationRetentionMigratedSchema(t *testing.T) (*sql.DB, context.Context) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_TEST_DSN"))
	if dsn == "" {
		dsn = strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	}
	if dsn == "" {
		if os.Getenv(generationRetentionMigratedSchemaRequiredEnv) == "1" {
			t.Fatalf("%s=1 but neither ESHU_POSTGRES_TEST_DSN nor ESHU_POSTGRES_DSN is set", generationRetentionMigratedSchemaRequiredEnv)
		}
		t.Skip("set ESHU_POSTGRES_TEST_DSN or ESHU_POSTGRES_DSN to run the migrated-schema retention proof")
	}
	admin, err := postgresproof.WithDatabase(dsn, "postgres")
	if err != nil {
		t.Fatalf("derive Postgres administrative DSN: %v", err)
	}
	optIn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DISPOSABLE"))
	if optIn != "1" {
		if os.Getenv(generationRetentionMigratedSchemaRequiredEnv) == "1" {
			t.Fatalf("%s=1 but ESHU_POSTGRES_DISPOSABLE is not 1: the migrated-schema proof clones a database and cannot run half-isolated", generationRetentionMigratedSchemaRequiredEnv)
		}
		t.Skip("set ESHU_POSTGRES_DISPOSABLE=1 to run the migrated-schema retention proof on a cloned database")
	}
	template := postgresproof.OpenIsolatedBootstrapTemplate(t, admin, optIn, 5*time.Minute,
		func(ctx context.Context, database *sql.DB) error {
			return ApplyBootstrap(ctx, SQLDB{DB: database})
		})
	_, database := postgresproof.OpenIsolatedBootstrapTemplateClone(t, admin, optIn, 5*time.Minute, template)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	t.Cleanup(cancel)
	return database, ctx
}

func remainingScopeGenerations(t *testing.T, ctx context.Context, database *sql.DB, ids []string) map[string]bool {
	t.Helper()
	remaining := make(map[string]bool, len(ids))
	rows, err := database.QueryContext(ctx, `SELECT generation_id FROM scope_generations WHERE generation_id = ANY($1::text[])`, ids)
	if err != nil {
		t.Fatalf("query remaining generations: %v", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatalf("scan remaining generation: %v", err)
		}
		remaining[id] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("query remaining generations: %v", err)
	}
	return remaining
}

func mustQueryInt(t *testing.T, ctx context.Context, db *sql.DB, query string, args ...any) int {
	t.Helper()
	var n int
	if err := db.QueryRowContext(ctx, query, args...).Scan(&n); err != nil {
		t.Fatalf("query int (%s): %v", query, err)
	}
	return n
}

func migrationChecksum(statement string) string {
	return migrations.Checksum(statement)
}

func openDisposablePublicBootstrapCloneDB(
	t *testing.T,
	dsn, optIn, skipMessage string,
	flavour string,
	timeout time.Duration,
	apply func(context.Context, *sql.DB) error,
) (context.Context, *sql.DB) {
	t.Helper()
	if dsn == "" {
		t.Skip(skipMessage)
	}
	if optIn != "1" {
		t.Skip("set the family disposable opt-in to 1 to run this proof on a disposable PostgreSQL database (absent opt-in skips, never fails)")
	}
	template := postgresproof.OpenBootstrapTemplate(t, dsn, optIn, timeout, flavour, apply)
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	t.Cleanup(cancel)
	db, cleanup, err := postgresproof.CloneBootstrapTemplate(ctx, dsn, optIn, template)
	if err != nil {
		t.Fatalf("clone bootstrap template database: %v", err)
	}
	t.Cleanup(cleanup)
	return ctx, db
}

func containsSQLForTest(s, substr string) bool {
	normalize := func(x string) string {
		return strings.Join(strings.Fields(strings.ToLower(x)), " ")
	}
	return strings.Contains(normalize(s), normalize(substr))
}

func explainAnalyzeBuffersMetrics(t *testing.T, raw string) (totalBlocks, factBlocks int64, execMS float64) {
	t.Helper()
	type bufNode struct {
		RelationName string    `json:"Relation Name"`
		SharedHit    int64     `json:"Shared Hit Blocks"`
		SharedRead   int64     `json:"Shared Read Blocks"`
		Plans        []bufNode `json:"Plans"`
	}
	var top []struct {
		ExecutionTime float64 `json:"Execution Time"`
		Plan          bufNode `json:"Plan"`
	}
	if err := json.Unmarshal([]byte(raw), &top); err != nil || len(top) == 0 {
		t.Fatalf("decode EXPLAIN buffers JSON: err=%v len=%d\n%s", err, len(top), raw)
	}
	var walk func(n bufNode)
	walk = func(n bufNode) {
		if n.RelationName == "fact_records" || strings.HasPrefix(n.RelationName, "fact_records_") {
			factBlocks += n.SharedHit + n.SharedRead
		}
		for _, child := range n.Plans {
			walk(child)
		}
	}
	walk(top[0].Plan)
	return top[0].Plan.SharedHit + top[0].Plan.SharedRead, factBlocks, top[0].ExecutionTime
}

type explainPlanNode struct {
	NodeType          string            `json:"Node Type"`
	RelationName      string            `json:"Relation Name"`
	IndexName         string            `json:"Index Name"`
	ActualRows        float64           `json:"Actual Rows"`
	RowsRemovedFilter float64           `json:"Rows Removed by Filter"`
	SharedHitBlocks   float64           `json:"Shared Hit Blocks"`
	SharedReadBlocks  float64           `json:"Shared Read Blocks"`
	Plans             []explainPlanNode `json:"Plans"`
}

func flattenExplainPlanNodes(t *testing.T, raw string) []explainPlanNode {
	t.Helper()
	var top []struct {
		Plan explainPlanNode `json:"Plan"`
	}
	if err := json.Unmarshal([]byte(raw), &top); err != nil {
		t.Fatalf("decode EXPLAIN JSON: %v\n%s", err, raw)
	}
	var out []explainPlanNode
	var walk func(n explainPlanNode)
	walk = func(n explainPlanNode) {
		out = append(out, n)
		for _, child := range n.Plans {
			walk(child)
		}
	}
	for _, item := range top {
		walk(item.Plan)
	}
	return out
}

func legacyReducerWorkItemID(intent runtime.ReducerIntent) string {
	parts := []string{intent.ScopeID, intent.GenerationID, string(intent.Domain), intent.EntityKey}
	sanitized := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		part = strings.ReplaceAll(part, ":", "_")
		part = strings.ReplaceAll(part, "/", "_")
		sanitized = append(sanitized, part)
	}
	return "reducer_" + strings.Join(sanitized, "_")
}
