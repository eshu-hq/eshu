// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package control

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
)

// TestExpireStaleOpenRunsGuardsAndErrors covers the guard and error branches.
func TestExpireStaleOpenRunsGuardsAndErrors(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 2, 1, 12, 0, 0, 0, time.UTC)
	if _, err := NewWorkflowControlStore(nil).ExpireStaleOpenRuns(context.Background(), now, time.Hour); err == nil {
		t.Fatal("nil database = nil error, want error")
	}
	store := NewWorkflowControlStore(&fake.ExecQueryer{})
	if _, err := store.ExpireStaleOpenRuns(context.Background(), now, 0); err == nil {
		t.Fatal("zero max age = nil error, want error")
	}
	if _, err := store.ExpireStaleOpenRuns(context.Background(), now, -time.Minute); err == nil {
		t.Fatal("negative max age = nil error, want error")
	}
	sentinel := errors.New("expire query failed")
	failing := NewWorkflowControlStore(&fake.ExecQueryer{QueryResponses: []fake.Rows{{FailWith: sentinel}}})
	if _, err := failing.ExpireStaleOpenRuns(context.Background(), now, time.Hour); !errors.Is(err, sentinel) {
		t.Fatalf("query error = %v, want wrapped sentinel", err)
	}
	rows := fake.Rows{Data: [][]any{{"item-1", "scope-1", "run-1"}}}
	okStore := NewWorkflowControlStore(&fake.ExecQueryer{QueryResponses: []fake.Rows{rows}})
	expired, err := okStore.ExpireStaleOpenRuns(context.Background(), now, time.Hour)
	if err != nil || len(expired) != 1 || expired[0].WorkItemID != "item-1" {
		t.Fatalf("expired = %+v, %v; want one item-1", expired, err)
	}
	iterStore := NewWorkflowControlStore(&fake.ExecQueryer{QueryResponses: []fake.Rows{{Data: [][]any{{"item-1", "scope-1", "run-1"}}, IterErr: sentinel}}})
	if _, err := iterStore.ExpireStaleOpenRuns(context.Background(), now, time.Hour); !errors.Is(err, sentinel) {
		t.Fatalf("iteration error = %v, want wrapped sentinel", err)
	}
}
