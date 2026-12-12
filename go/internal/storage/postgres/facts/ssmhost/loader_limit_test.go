// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ssmhost

import (
	"context"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

func TestListSSMHostFactEnvelopesExactPageBoundaryLimit(t *testing.T) {
	t.Parallel()

	row1 := mustFakeRow(t, "fact-1", cloud.SSMHostApplicationFactKind, map[string]any{"instance_id": "i-1"})
	row2 := mustFakeRow(t, "fact-2", cloud.SSMHostApplicationFactKind, map[string]any{"instance_id": "i-1"})
	row3 := mustFakeRow(t, "fact-3", cloud.SSMHostApplicationFactKind, map[string]any{"instance_id": "i-1"})

	t.Run("exact fit without extra row", func(t *testing.T) {
		t.Parallel()
		exec := &fakeQueryExecutor{
			handler: func(call int, _ string, _ []any) (db.Rows, error) {
				if call == 0 {
					return &fakeRows{rows: []fakeRowData{row1, row2}}, nil
				}
				return &fakeRows{}, nil
			},
		}
		loader, err := NewLoader(exec)
		if err != nil {
			t.Fatalf("NewLoader: %v", err)
		}
		loader.pageSize = 2
		envs, truncated, err := loader.ListSSMHostFactEnvelopes(context.Background(), []string{"i-1"}, 2)
		if err != nil || truncated || len(envs) != 2 {
			t.Fatalf("got (len=%d, truncated=%v, err=%v), want (2, false, nil)", len(envs), truncated, err)
		}
	})

	t.Run("exact page boundary with third row triggers truncation", func(t *testing.T) {
		t.Parallel()
		exec := &fakeQueryExecutor{
			handler: func(call int, _ string, _ []any) (db.Rows, error) {
				if call == 0 {
					return &fakeRows{rows: []fakeRowData{row1, row2}}, nil
				}
				return &fakeRows{rows: []fakeRowData{row3}}, nil
			},
		}
		loader, err := NewLoader(exec)
		if err != nil {
			t.Fatalf("NewLoader: %v", err)
		}
		loader.pageSize = 2
		envs, truncated, err := loader.ListSSMHostFactEnvelopes(context.Background(), []string{"i-1"}, 2)
		if err != nil || !truncated || len(envs) != 2 {
			t.Fatalf("got (len=%d, truncated=%v, err=%v), want (2, true, nil)", len(envs), truncated, err)
		}
	})
}
