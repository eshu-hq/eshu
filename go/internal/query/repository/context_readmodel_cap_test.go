// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package repository

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract/repository"
	"github.com/eshu-hq/eshu/go/internal/query/testutil"
	"github.com/eshu-hq/eshu/go/internal/query/testutil/content"
	"github.com/eshu-hq/eshu/go/internal/query/testutil/graph"
)

// readModelCapRows builds n rows for one direction in reverse sort order so the
// cap must sort before it slices.
func readModelCapRows(direction string, n int) []map[string]any {
	rows := make([]map[string]any, 0, n)
	for i := n - 1; i >= 0; i-- {
		other := fmt.Sprintf("repository:other-%04d", i)
		row := map[string]any{
			"direction": direction, "type": "DEPENDS_ON",
			"source_id": "repository:repo-a", "source_name": "repo-a",
			"target_id": other, "target_name": fmt.Sprintf("other-%04d", i),
		}
		if direction == "incoming" {
			row["source_id"], row["source_name"] = other, fmt.Sprintf("other-%04d", i)
			row["target_id"], row["target_name"] = "repository:repo-a", "repo-a"
		}
		rows = append(rows, row)
	}
	return rows
}

func TestCapRepositoryRelationshipReadModelBelowCapIsUnchanged(t *testing.T) {
	t.Parallel()

	in := &repository.RepositoryRelationshipReadModel{
		Available:     true,
		Relationships: append(readModelCapRows("outgoing", 3), readModelCapRows("incoming", 2)...),
		Consumers:     []map[string]any{{"id": "z", "name": "z"}, {"id": "a", "name": "a"}},
	}
	got, caps := capRepositoryRelationshipReadModel(in)
	if caps.outgoingTruncated || caps.incomingTruncated || caps.consumersTruncated {
		t.Fatalf("caps = %+v, want none truncated", caps)
	}
	if len(got.Relationships) != 5 || got.Consumers[0]["id"] != "z" {
		t.Fatalf("below-cap rows reordered or dropped: %#v", got)
	}
}

func TestCapRepositoryRelationshipReadModelCapsEachDirectionAfterSorting(t *testing.T) {
	t.Parallel()

	in := &repository.RepositoryRelationshipReadModel{
		Available: true,
		Relationships: append(
			readModelCapRows("outgoing", repoDependenciesLimit+7),
			readModelCapRows("incoming", repoRelationshipOverviewDirectionLimit+3)...,
		),
		Consumers: readModelCapRows("incoming", repoConsumersLimit+5),
	}
	for _, row := range in.Consumers {
		row["id"], row["name"] = row["source_id"], row["source_name"]
	}
	got, caps := capRepositoryRelationshipReadModel(in)
	if !caps.outgoingTruncated || !caps.incomingTruncated || !caps.consumersTruncated {
		t.Fatalf("caps = %+v, want all truncated", caps)
	}
	outgoing, incoming := 0, 0
	for _, row := range got.Relationships {
		if row["direction"] == "incoming" {
			incoming++
		} else {
			outgoing++
		}
	}
	if outgoing != repoDependenciesLimit || incoming != repoRelationshipOverviewDirectionLimit {
		t.Fatalf("outgoing=%d incoming=%d, want %d/%d", outgoing, incoming, repoDependenciesLimit, repoRelationshipOverviewDirectionLimit)
	}
	if len(got.Consumers) != repoConsumersLimit {
		t.Fatalf("consumers = %d, want %d", len(got.Consumers), repoConsumersLimit)
	}
	// Kept rows are the lowest in graph ORDER BY (type, name, id), so the cap is stable.
	if first := got.Relationships[0]["target_name"]; first != "other-0000" {
		t.Fatalf("first kept outgoing target_name = %v, want other-0000", first)
	}
	if first := got.Consumers[0]["name"]; first != "other-0000" {
		t.Fatalf("first kept consumer name = %v, want other-0000", first)
	}
	if len(in.Relationships) != repoDependenciesLimit+7+repoRelationshipOverviewDirectionLimit+3 {
		t.Fatal("cap mutated the input read model")
	}
}

func TestRepositoryContextReadModelPathCapsAndDiscloses(t *testing.T) {
	t.Parallel()

	reader := graph.FakeGraphReader{
		RunSingleFn: func(_ context.Context, _ string, _ map[string]any) (map[string]any, error) {
			return map[string]any{"id": "repository:repo-a", "name": "repo-a"}, nil
		},
		RunFn: func(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
			return []map[string]any{}, nil
		},
	}
	consumers := readModelCapRows("incoming", repoConsumersLimit+2)
	for _, row := range consumers {
		row["id"], row["name"] = row["source_id"], row["source_name"]
	}
	store := content.FakePortContentStore{
		RelationshipReadModel: repository.RepositoryRelationshipReadModel{
			Available: true,
			Relationships: append(
				readModelCapRows("outgoing", repoDependenciesLimit+2),
				readModelCapRows("incoming", repoRelationshipOverviewDirectionLimit+2)...,
			),
			Consumers: consumers,
		},
	}
	handler := &Handler{Neo4j: reader, Content: store}
	req := httptest.NewRequest(http.MethodGet, "/api/v0/repositories/repository:repo-a/context", nil)
	req.SetPathValue("repo_id", "repository:repo-a")
	rec := httptest.NewRecorder()
	handler.getRepositoryContext(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	body := decodeRepositoryAuthzBody(t, rec)
	if got := len(body["relationships"].([]any)); got != repoDependenciesLimit {
		t.Errorf("relationships = %d, want %d", got, repoDependenciesLimit)
	}
	if got := len(body["consumers"].([]any)); got != repoConsumersLimit {
		t.Errorf("consumers = %d, want %d", got, repoConsumersLimit)
	}
	overview := body["relationship_overview"].(map[string]any)
	if got := overview["relationship_count"]; got != float64(repoDependenciesLimit+repoRelationshipOverviewDirectionLimit) {
		t.Errorf("relationship_overview.relationship_count = %v, want %d", got, repoDependenciesLimit+repoRelationshipOverviewDirectionLimit)
	}
	reasons := testutil.RequireStringAnySlice(t, body, "partial_reasons")
	for _, reason := range []string{relationshipsTruncatedReason, relationshipOverviewTruncatedReason, consumersTruncatedReason} {
		if !testutil.AnySliceContains(reasons, reason) {
			t.Errorf("partial_reasons = %#v, want %q", reasons, reason)
		}
	}
}
