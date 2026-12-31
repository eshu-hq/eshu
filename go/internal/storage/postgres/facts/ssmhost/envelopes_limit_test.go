// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ssmhost

import (
	"context"
	"errors"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

func TestListSSMHostFactEnvelopesQueriesOnePastLimit(t *testing.T) {
	t.Parallel()

	row1 := mustFakeRow(t, "fact-1", cloud.SSMHostApplicationFactKind, map[string]any{"instance_id": "i-1"})
	row2 := mustFakeRow(t, "fact-2", cloud.SSMHostApplicationFactKind, map[string]any{"instance_id": "i-1"})
	row3 := mustFakeRow(t, "fact-3", cloud.SSMHostApplicationFactKind, map[string]any{"instance_id": "i-1"})

	exec := &fakeQueryExecutor{
		handler: func(_ int, _ string, args []any) (db.Rows, error) {
			if gotLimit, ok := args[len(args)-1].(int); !ok || gotLimit != 3 {
				return nil, errors.New("expected limit+1 (3) query limit")
			}
			return &fakeRows{rows: []fakeRowData{row1, row2, row3}}, nil
		},
	}

	envs, skipped, truncated, err := ListSSMHostFactEnvelopes(context.Background(), exec, []string{"i-1"}, 2)
	if err != nil {
		t.Fatalf("ListSSMHostFactEnvelopes: %v", err)
	}
	if skipped != 0 || !truncated || len(envs) != 2 {
		t.Fatalf("ListSSMHostFactEnvelopes = (len=%d skipped=%d trunc=%v), want (2, 0, true)", len(envs), skipped, truncated)
	}
}

func TestListSSMHostFactEnvelopesDropsBlankInstanceIDs(t *testing.T) {
	t.Parallel()

	exec := &fakeQueryExecutor{}
	envs, skipped, truncated, err := ListSSMHostFactEnvelopes(context.Background(), exec, []string{"", "  "}, 10)
	if err != nil || skipped != 0 || truncated || envs != nil {
		t.Fatalf("blank instanceIDs = (%v, %d, %v, %v), want (nil, 0, false, nil)", envs, skipped, truncated, err)
	}
	if len(exec.queries) != 0 {
		t.Fatalf("blank instanceIDs issued %d queries, want 0", len(exec.queries))
	}

	row := mustFakeRow(t, "fact-1", cloud.SSMHostPlatformFactKind, map[string]any{"instance_id": "i-1"})
	exec = &fakeQueryExecutor{
		handler: func(_ int, _ string, args []any) (db.Rows, error) {
			return &fakeRows{rows: []fakeRowData{row}}, nil
		},
	}
	envs, skipped, truncated, err = ListSSMHostFactEnvelopes(context.Background(), exec, []string{"", " i-1 ", "i-1"}, 10)
	if err != nil {
		t.Fatalf("mixed instanceIDs: %v", err)
	}
	if skipped != 0 || truncated || len(envs) != 1 || envs[0].FactID != "fact-1" {
		t.Fatalf("mixed instanceIDs = (len=%d skipped=%d trunc=%v), want (1, 0, false)", len(envs), skipped, truncated)
	}
	if len(exec.queries) != 1 {
		t.Fatalf("mixed instanceIDs issued %d queries, want 1", len(exec.queries))
	}
}
