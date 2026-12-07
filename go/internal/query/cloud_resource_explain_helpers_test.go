// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	storagepostgres "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

func openCloudResourceDisposableQueryLiveDB(t *testing.T) (*sql.DB, context.Context) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_TEST_CONTENT_INDEX_POSTGRES_DSN"))
	optIn := strings.TrimSpace(os.Getenv("ESHU_TEST_CONTENT_INDEX_POSTGRES_DISPOSABLE"))
	if dsn == "" {
		dsn = strings.TrimSpace(os.Getenv("ESHU_TEST_DOCUMENTATION_INDEX_POSTGRES_DSN"))
		optIn = strings.TrimSpace(os.Getenv("ESHU_TEST_DOCUMENTATION_INDEX_POSTGRES_DISPOSABLE"))
	}
	if dsn == "" {
		dsn = strings.TrimSpace(os.Getenv("ESHU_POSTGRES_TEST_DSN"))
		optIn = strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DISPOSABLE"))
	}
	adminDSN := dsn
	if adminDSN != "" {
		var err error
		adminDSN, err = postgresproof.WithDatabase(adminDSN, "postgres")
		if err != nil {
			t.Fatalf("derive admin DSN: %v", err)
		}
	}
	_, database := postgresproof.OpenDisposableBootstrapDatabase(t, adminDSN, optIn, 5*time.Minute, func(ctx context.Context, database *sql.DB) error {
		return storagepostgres.ApplyBootstrap(ctx, storagepostgres.SQLDB{DB: database})
	})
	database.SetMaxOpenConns(8)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	return database, ctx
}

type explainPlanNode struct {
	NodeType     string            `json:"Node Type"`
	RelationName string            `json:"Relation Name"`
	IndexName    string            `json:"Index Name"`
	SharedHit    int64             `json:"Shared Hit Blocks"`
	SharedRead   int64             `json:"Shared Read Blocks"`
	Plans        []explainPlanNode `json:"Plans"`
}

func assertLiveExplainBudget(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	label, query string,
	args []any,
	wantIndexes []string,
	forbidSeqScan []string,
	maxSharedBuffers int64,
	maxExecMillis float64,
) {
	t.Helper()
	var raw string
	if err := db.QueryRowContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+query, args...).Scan(&raw); err != nil {
		t.Fatalf("EXPLAIN %s: %v", label, err)
	}
	var docs []struct {
		Plan          explainPlanNode `json:"Plan"`
		ExecutionTime float64         `json:"Execution Time"`
	}
	if err := json.Unmarshal([]byte(raw), &docs); err != nil || len(docs) == 0 {
		t.Fatalf("decode EXPLAIN JSON for %s: %v\n%s", label, err, raw)
	}
	usedIndexes := map[string]bool{}
	var seqScans []string
	var walk func(n explainPlanNode)
	walk = func(n explainPlanNode) {
		if n.IndexName != "" {
			usedIndexes[n.IndexName] = true
		}
		if n.NodeType == "Seq Scan" && n.RelationName != "" {
			seqScans = append(seqScans, n.RelationName)
		}
		for _, child := range n.Plans {
			walk(child)
		}
	}
	walk(docs[0].Plan)
	totalBuffers := docs[0].Plan.SharedHit + docs[0].Plan.SharedRead
	t.Logf("%s EXPLAIN: exec=%.3fms shared_hit=%d shared_read=%d total_buffers=%d indexes=%v seq_scans=%v",
		label, docs[0].ExecutionTime, docs[0].Plan.SharedHit, docs[0].Plan.SharedRead, totalBuffers, usedIndexes, seqScans)

	for _, idx := range wantIndexes {
		if !usedIndexes[idx] {
			t.Fatalf("%s did not use required index %s (used=%v):\n%s", label, idx, usedIndexes, raw)
		}
	}
	for _, rel := range forbidSeqScan {
		if slices.Contains(seqScans, rel) {
			t.Fatalf("%s performed forbidden Seq Scan on %s (seq_scans=%v):\n%s", label, rel, seqScans, raw)
		}
	}
	if totalBuffers > maxSharedBuffers {
		t.Fatalf("%s shared buffers = %d, exceeds budget %d", label, totalBuffers, maxSharedBuffers)
	}
	if docs[0].ExecutionTime > maxExecMillis {
		t.Fatalf("%s execution time = %.3fms, exceeds budget %.1fms", label, docs[0].ExecutionTime, maxExecMillis)
	}
}
