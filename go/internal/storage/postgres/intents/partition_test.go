// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package intents

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	sharedintent "github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/model"
)

func TestSharedIntentStoreListPendingAcceptanceUnitPartitionIntents(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC().Truncate(time.Microsecond)
	completedAt := now.Add(time.Second)
	database := &partitionIntentListTestDB{rows: []partitionIntentListRow{
		{
			row: sharedintent.Row{
				IntentID:         "si-other-partition",
				ProjectionDomain: reducercontract.DomainCodeCalls,
				PartitionKey:     "code-calls:v1:files:repo-a:other",
				RepositoryID:     "repo-a",
				SourceRunID:      "run-1",
				GenerationID:     "gen-1",
				Payload:          map[string]any{"repo_id": "repo-a"},
				CreatedAt:        now,
			},
			scopeID:          "scope-a",
			acceptanceUnitID: "repo-a",
		},
		{
			row: sharedintent.Row{
				IntentID:         "si-target-1",
				ProjectionDomain: reducercontract.DomainCodeCalls,
				PartitionKey:     "code-calls:v1:files:repo-a:target",
				RepositoryID:     "repo-a",
				SourceRunID:      "run-1",
				GenerationID:     "gen-1",
				Payload:          map[string]any{"repo_id": "repo-a"},
				CreatedAt:        now.Add(time.Millisecond),
			},
			scopeID:          "scope-a",
			acceptanceUnitID: "repo-a",
		},
		{
			row: sharedintent.Row{
				IntentID:         "si-target-completed",
				ProjectionDomain: reducercontract.DomainCodeCalls,
				PartitionKey:     "code-calls:v1:files:repo-a:target",
				RepositoryID:     "repo-a",
				SourceRunID:      "run-1",
				GenerationID:     "gen-1",
				Payload:          map[string]any{"repo_id": "repo-a"},
				CreatedAt:        now.Add(2 * time.Millisecond),
				CompletedAt:      &completedAt,
			},
			scopeID:          "scope-a",
			acceptanceUnitID: "repo-a",
		},
		{
			row: sharedintent.Row{
				IntentID:         "si-target-other-run",
				ProjectionDomain: reducercontract.DomainCodeCalls,
				PartitionKey:     "code-calls:v1:files:repo-a:target",
				RepositoryID:     "repo-a",
				SourceRunID:      "run-2",
				GenerationID:     "gen-2",
				Payload:          map[string]any{"repo_id": "repo-a"},
				CreatedAt:        now.Add(3 * time.Millisecond),
			},
			scopeID:          "scope-a",
			acceptanceUnitID: "repo-a",
		},
	}}
	store := NewSharedIntentStore(database)

	got, err := store.ListPendingAcceptanceUnitPartitionIntents(context.Background(), sharedintent.AcceptanceKey{
		ScopeID:          "scope-a",
		AcceptanceUnitID: "repo-a",
		SourceRunID:      "run-1",
	}, reducercontract.DomainCodeCalls, "code-calls:v1:files:repo-a:target", 100)
	if err != nil {
		t.Fatalf("ListPendingAcceptanceUnitPartitionIntents: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("len = %d, want 1 target pending row", len(got))
	}
	if got[0].IntentID != "si-target-1" {
		t.Fatalf("IntentID = %q, want si-target-1", got[0].IntentID)
	}
	if !strings.Contains(database.query, "partition_key = $5") {
		t.Fatalf("query = %q, want partition key predicate", database.query)
	}
}

type partitionIntentListRow struct {
	row              sharedintent.Row
	scopeID          string
	acceptanceUnitID string
}

type partitionIntentListTestDB struct {
	rows  []partitionIntentListRow
	query string
}

func (database *partitionIntentListTestDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, fmt.Errorf("unexpected exec")
}

func (database *partitionIntentListTestDB) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	database.query = query
	if !strings.Contains(query, "partition_key = $5") {
		return nil, fmt.Errorf("query missing partition key predicate: %s", query)
	}
	scopeID := args[0].(string)
	acceptanceUnitID := args[1].(string)
	runID := args[2].(string)
	domain := args[3].(string)
	partitionKey := args[4].(string)
	limit := args[5].(int)
	if limit < 1 {
		limit = 1
	}

	var rows [][]any
	for _, stored := range database.rows {
		intent := stored.row
		if stored.scopeID != scopeID || stored.acceptanceUnitID != acceptanceUnitID {
			continue
		}
		if intent.SourceRunID != runID || intent.ProjectionDomain != domain || intent.PartitionKey != partitionKey {
			continue
		}
		if intent.CompletedAt != nil {
			continue
		}
		payloadBytes, _ := json.Marshal(intent.Payload)
		rows = append(rows, []any{
			intent.IntentID,
			intent.ProjectionDomain,
			intent.PartitionKey,
			stored.scopeID,
			stored.acceptanceUnitID,
			intent.RepositoryID,
			intent.SourceRunID,
			intent.GenerationID,
			payloadBytes,
			intent.CreatedAt,
			nil,
		})
		if len(rows) >= limit {
			break
		}
	}
	return newSharedIntentRows(rows), nil
}
