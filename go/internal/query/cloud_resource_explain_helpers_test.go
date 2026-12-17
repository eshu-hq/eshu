// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
)

type explainPlanNode struct {
	NodeType           string            `json:"Node Type"`
	ParentRelationship string            `json:"Parent Relationship"`
	RelationName       string            `json:"Relation Name"`
	IndexName          string            `json:"Index Name"`
	SharedHit          int64             `json:"Shared Hit Blocks"`
	SharedRead         int64             `json:"Shared Read Blocks"`
	LocalHit           int64             `json:"Local Hit Blocks"`
	LocalRead          int64             `json:"Local Read Blocks"`
	TempRead           int64             `json:"Temp Read Blocks"`
	TempWritten        int64             `json:"Temp Written Blocks"`
	Plans              []explainPlanNode `json:"Plans"`
}

type explainBudgetSummary struct {
	ExecutionTime float64
	SharedHit     int64
	SharedRead    int64
	LocalHit      int64
	LocalRead     int64
	TempRead      int64
	TempWritten   int64
	TotalBuffers  int64
	UsedIndexes   map[string]bool
	SeqScans      []string
}

func evaluateLiveExplainBudgetJSON(
	label, raw string,
	wantIndexes, forbidSeqScan []string,
	maxSharedBuffers int64,
	maxExecMillis float64,
) (explainBudgetSummary, error) {
	var docs []struct {
		Plan          explainPlanNode `json:"Plan"`
		ExecutionTime float64         `json:"Execution Time"`
	}
	if err := json.Unmarshal([]byte(raw), &docs); err != nil || len(docs) == 0 {
		return explainBudgetSummary{}, fmt.Errorf("decode EXPLAIN JSON for %s: %w\n%s", label, err, raw)
	}
	usedIndexes := map[string]bool{}
	var seqScans []string
	var walk func(n explainPlanNode) int64
	walk = func(n explainPlanNode) int64 {
		if n.IndexName != "" {
			usedIndexes[n.IndexName] = true
		}
		if n.NodeType == "Seq Scan" && n.RelationName != "" {
			seqScans = append(seqScans, n.RelationName)
		}
		ownBlocks := n.SharedHit + n.SharedRead + n.LocalHit + n.LocalRead + n.TempRead + n.TempWritten
		var childBlocks int64
		for _, child := range n.Plans {
			childBlocks += walk(child)
		}
		return max(ownBlocks, childBlocks)
	}
	totalBuffers := walk(docs[0].Plan)
	summary := explainBudgetSummary{
		ExecutionTime: docs[0].ExecutionTime,
		SharedHit:     docs[0].Plan.SharedHit,
		SharedRead:    docs[0].Plan.SharedRead,
		LocalHit:      docs[0].Plan.LocalHit,
		LocalRead:     docs[0].Plan.LocalRead,
		TempRead:      docs[0].Plan.TempRead,
		TempWritten:   docs[0].Plan.TempWritten,
		TotalBuffers:  totalBuffers,
		UsedIndexes:   usedIndexes,
		SeqScans:      seqScans,
	}

	for _, idx := range wantIndexes {
		matched := usedIndexes[idx]
		if !matched && idx == "fact_records_scope_generation_idx" {
			for used := range usedIndexes {
				if strings.HasPrefix(used, "fact_records_") && strings.Contains(used, "_scope_id_generation_id_fact_") {
					matched = true
					break
				}
			}
		}
		if !matched {
			return summary, fmt.Errorf("%s did not use required index %s (used=%v):\n%s", label, idx, usedIndexes, raw)
		}
	}
	for _, rel := range forbidSeqScan {
		if slices.Contains(seqScans, rel) {
			return summary, fmt.Errorf("%s performed forbidden Seq Scan on %s (seq_scans=%v):\n%s", label, rel, seqScans, raw)
		}
	}
	if totalBuffers > maxSharedBuffers {
		return summary, fmt.Errorf("%s total buffers = %d, exceeds budget %d", label, totalBuffers, maxSharedBuffers)
	}
	if docs[0].ExecutionTime > maxExecMillis {
		return summary, fmt.Errorf("%s execution time = %.3fms, exceeds budget %.1fms", label, docs[0].ExecutionTime, maxExecMillis)
	}
	return summary, nil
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
	summary, err := evaluateLiveExplainBudgetJSON(label, raw, wantIndexes, forbidSeqScan, maxSharedBuffers, maxExecMillis)
	t.Logf("%s EXPLAIN: exec=%.3fms shared_hit=%d shared_read=%d local_hit=%d local_read=%d temp_read=%d temp_written=%d total_buffers=%d indexes=%v seq_scans=%v",
		label, summary.ExecutionTime, summary.SharedHit, summary.SharedRead, summary.LocalHit, summary.LocalRead, summary.TempRead, summary.TempWritten, summary.TotalBuffers, summary.UsedIndexes, summary.SeqScans)
	if err != nil {
		t.Fatal(err)
	}
}

func TestEvaluateLiveExplainBudgetJSON(t *testing.T) {
	t.Parallel()

	t.Run("nested child SharedHit overrun fails when root is zero", func(t *testing.T) {
		t.Parallel()
		raw := `[{
			"Execution Time": 1.2,
			"Plan": {
				"Node Type": "Limit",
				"Shared Hit Blocks": 0,
				"Shared Read Blocks": 0,
				"Plans": [{
					"Node Type": "Index Scan",
					"Index Name": "idx_required",
					"Shared Hit Blocks": 600,
					"Shared Read Blocks": 0
				}]
			}
		}]`
		summary, err := evaluateLiveExplainBudgetJSON("child-overrun", raw, []string{"idx_required"}, nil, 500, 100)
		if err == nil || !strings.Contains(err.Error(), "exceeds budget") {
			t.Fatalf("err = %v, want buffer budget failure (summary=%+v)", err, summary)
		}
		if summary.TotalBuffers != 600 {
			t.Fatalf("TotalBuffers = %d, want 600", summary.TotalBuffers)
		}
	})

	t.Run("temp and local blocks pushing total over budget fail", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name string
			raw  string
			want int64
		}{
			{
				name: "root temp and local blocks",
				raw: `[{
					"Execution Time": 2.0,
					"Plan": {
						"Node Type": "Sort",
						"Shared Hit Blocks": 100,
						"Local Hit Blocks": 150,
						"Temp Read Blocks": 150,
						"Temp Written Blocks": 150,
						"Plans": [{
							"Node Type": "Index Scan",
							"Index Name": "idx_required",
							"Shared Hit Blocks": 100
						}]
					}
				}]`,
				want: 550,
			},
			{
				name: "child temp spill with smaller root",
				raw: `[{
					"Execution Time": 2.0,
					"Plan": {
						"Node Type": "Hash Join",
						"Shared Hit Blocks": 50,
						"Plans": [{
							"Node Type": "Hash",
							"Index Name": "idx_required",
							"Local Read Blocks": 120,
							"Temp Read Blocks": 200,
							"Temp Written Blocks": 250
						}]
					}
				}]`,
				want: 570,
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				summary, err := evaluateLiveExplainBudgetJSON(tc.name, tc.raw, []string{"idx_required"}, nil, 500, 100)
				if err == nil || !strings.Contains(err.Error(), "exceeds budget") {
					t.Fatalf("err = %v, want buffer budget failure (summary=%+v)", err, summary)
				}
				if summary.TotalBuffers != tc.want {
					t.Fatalf("TotalBuffers = %d, want %d", summary.TotalBuffers, tc.want)
				}
			})
		}
	})

	t.Run("inclusive Postgres plan does not double-count child buffers", func(t *testing.T) {
		t.Parallel()
		raw := `[{
			"Execution Time": 3.5,
			"Plan": {
				"Node Type": "Limit",
				"Shared Hit Blocks": 265,
				"Shared Read Blocks": 0,
				"Plans": [{
					"Node Type": "Index Scan",
					"Index Name": "idx_required",
					"Shared Hit Blocks": 265,
					"Shared Read Blocks": 0
				}]
			}
		}]`
		summary, err := evaluateLiveExplainBudgetJSON("inclusive", raw, []string{"idx_required"}, []string{"fact_records"}, 500, 100)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if summary.TotalBuffers != 265 {
			t.Fatalf("TotalBuffers = %d, want 265 (no double-counting)", summary.TotalBuffers)
		}
	})

	t.Run("forbidden Seq Scan and missing index each fail", func(t *testing.T) {
		t.Parallel()
		seqRaw := `[{
			"Execution Time": 1.0,
			"Plan": {
				"Node Type": "Seq Scan",
				"Relation Name": "fact_records",
				"Shared Hit Blocks": 10
			}
		}]`
		if _, err := evaluateLiveExplainBudgetJSON("seq-scan", seqRaw, nil, []string{"fact_records"}, 500, 100); err == nil || !strings.Contains(err.Error(), "forbidden Seq Scan") {
			t.Fatalf("seq-scan err = %v, want forbidden Seq Scan error", err)
		}

		missingIdxRaw := `[{
			"Execution Time": 1.0,
			"Plan": {
				"Node Type": "Index Scan",
				"Index Name": "idx_other",
				"Shared Hit Blocks": 10
			}
		}]`
		if _, err := evaluateLiveExplainBudgetJSON("missing-idx", missingIdxRaw, []string{"idx_required"}, nil, 500, 100); err == nil || !strings.Contains(err.Error(), "did not use required index") {
			t.Fatalf("missing-idx err = %v, want missing required index error", err)
		}
	})
}
