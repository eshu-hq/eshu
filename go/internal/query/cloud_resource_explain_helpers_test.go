// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"testing"
)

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
