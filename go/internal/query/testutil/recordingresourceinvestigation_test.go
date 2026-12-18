// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package testutil

import (
	"context"
	"errors"
	"testing"
)

// TestRecordingResourceInvestigationGraphCloudDispatch pins the double's
// answers for the investigate_resource cloud reads: incoming cloud consumers
// and derived workflow deploy-target build repositories, including their
// error paths.
func TestRecordingResourceInvestigationGraphCloudDispatch(t *testing.T) {
	t.Parallel()

	consumerRows := []map[string]any{{"consumer_uid": "pool-1"}}
	buildRows := []map[string]any{{"repo_id": "repo:fn"}}
	graph := &RecordingResourceInvestigationGraph{
		CloudConsumerRows: consumerRows,
		DerivedBuildRows:  buildRows,
	}

	got, err := graph.Run(context.Background(), "MATCH (consumer:CloudResource)-[rel:AWS_cognito_user_pool_uses_lambda_trigger]->(resource:CloudResource)", nil)
	if err != nil || len(got) != 1 || got[0]["consumer_uid"] != "pool-1" {
		t.Fatalf("cloud consumer Run() = %v, %v; want pool-1 row", got, err)
	}
	got, err = graph.Run(context.Background(), "MATCH (resource:CloudResource)-[rel:DERIVED_OWNED_BY]->(repo:Repository)", nil)
	if err != nil || len(got) != 1 || got[0]["repo_id"] != "repo:fn" {
		t.Fatalf("derived build Run() = %v, %v; want repo:fn row", got, err)
	}
	if len(graph.RunCalls) != 2 {
		t.Fatalf("RunCalls = %d, want 2 recorded calls", len(graph.RunCalls))
	}

	boom := errors.New("boom")
	failing := &RecordingResourceInvestigationGraph{CloudConsumerErr: boom, DerivedBuildErr: boom}
	if _, err := failing.Run(context.Background(), "MATCH (consumer:CloudResource)-[rel:X]->(resource:CloudResource)", nil); !errors.Is(err, boom) {
		t.Fatalf("cloud consumer error = %v, want boom", err)
	}
	if _, err := failing.Run(context.Background(), "MATCH (resource:CloudResource)-[rel:DERIVED_OWNED_BY]->(repo:Repository)", nil); !errors.Is(err, boom) {
		t.Fatalf("derived build error = %v, want boom", err)
	}
}
