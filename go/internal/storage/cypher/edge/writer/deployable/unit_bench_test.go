// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package deployable_test

import (
	"context"
	"fmt"
	"testing"

	edgewriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/testkit"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	sharedintent "github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/model"
)

func benchDeployableUnitEdgeRows(n int) []sharedintent.Row {
	rows := make([]sharedintent.Row, 0, n)
	for i := 0; i < n; i++ {
		repoID := fmt.Sprintf("repo-service-%d", i)
		unitKey := fmt.Sprintf("service-%d", i)
		rows = append(rows, sharedintent.Row{
			IntentID:     fmt.Sprintf("intent-%d", i),
			RepositoryID: repoID,
			GenerationID: "generation-1",
			Payload: map[string]any{
				"repo_id":             repoID,
				"deployment_repo_id":  fmt.Sprintf("repo-deployments-%d", i%100),
				"deployable_unit_key": unitKey,
				"correlation_key":     repoID + ":" + unitKey,
				"confidence":          0.94,
				"evidence_count":      9,
				"evidence_kinds":      []string{"argocd", "deployment_repo", "deployable_unit_key", "repository_identity"},
				"generation_id":       "generation-1",
				"rule_pack":           "argocd",
				"admission_state":     "admitted",
				"reason":              "admitted deployable unit correlation",
			},
		})
	}
	return rows
}

// BenchmarkDeployableUnitCorrelationEdgeWriter measures the statement
// construction and batching cost for deployable-unit graph truth. The executor
// is a no-op, so the benchmark isolates Eshu-owned row shaping from graph round
// trips and compares directly with the existing shared edgewriter.EdgeWriter baselines.
func BenchmarkDeployableUnitCorrelationEdgeWriter(b *testing.B) {
	rows := benchDeployableUnitEdgeRows(5000)
	writer := edgewriter.NewEdgeWriter(testkit.NoopGroupExecutor{}, 500)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := writer.WriteEdges(ctx, reducercontract.DomainDeployableUnitEdges, rows, "reducer/deployable-unit-correlation"); err != nil {
			b.Fatalf("WriteEdges: %v", err)
		}
	}
}
