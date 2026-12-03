// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package wake

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"testing"
)

type recordedExec struct {
	query string
	args  []any
}

type fakeExecer struct {
	execs []recordedExec
	err   error
}

func (f *fakeExecer) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	f.execs = append(f.execs, recordedExec{query: query, args: args})
	if f.err != nil {
		return nil, f.err
	}
	return fakeSQLResult{}, nil
}

type fakeSQLResult struct{}

func (fakeSQLResult) LastInsertId() (int64, error) { return 0, nil }
func (fakeSQLResult) RowsAffected() (int64, error) { return 1, nil }

func TestNotifyCoalescesPerTransaction(t *testing.T) {
	t.Parallel()

	execer := &fakeExecer{}
	ctx := WithTxCoalescer(context.Background())

	if err := NotifyProjector(ctx, execer); err != nil {
		t.Fatalf("first NotifyProjector: %v", err)
	}
	if err := NotifyProjector(ctx, execer); err != nil {
		t.Fatalf("second NotifyProjector: %v", err)
	}
	if len(execer.execs) != 1 {
		t.Fatalf("exec count = %d, want 1 (coalesced per tx)", len(execer.execs))
	}
	if execer.execs[0].query != notifySingleChannelSQL || execer.execs[0].args[0] != ChannelProjector {
		t.Fatalf("unexpected notify exec: %+v", execer.execs[0])
	}

	if err := NotifyReducerDomains(ctx, execer, "supply_chain_impact", "supply_chain_impact"); err != nil {
		t.Fatalf("NotifyReducerDomains: %v", err)
	}
	if len(execer.execs) != 2 {
		t.Fatalf("exec count = %d, want 2", len(execer.execs))
	}
	gotMulti, ok := execer.execs[1].args[0].([]string)
	if !ok {
		t.Fatalf("expected []string arg for multi-channel notify, got %T", execer.execs[1].args[0])
	}
	wantMulti := ReducerNotifyChannels("supply_chain_impact")
	if !slices.Equal(gotMulti, wantMulti) {
		t.Fatalf("multi-channel args = %v, want %v", gotMulti, wantMulti)
	}

	// Second call with overlapping domain + one new domain notifies ONLY the new channel.
	if err := NotifyReducerDomains(ctx, execer, "supply_chain_impact", "code_call_materialization"); err != nil {
		t.Fatalf("second NotifyReducerDomains: %v", err)
	}
	if len(execer.execs) != 3 {
		t.Fatalf("exec count = %d, want 3", len(execer.execs))
	}
	if execer.execs[2].query != notifySingleChannelSQL || execer.execs[2].args[0] != ReducerLaneChannel("code_call_materialization") {
		t.Fatalf("expected single notify for new domain only, got %+v", execer.execs[2])
	}
}

func TestNotifyErrorDoesNotMarkChannelCoalesced(t *testing.T) {
	t.Parallel()

	execer := &fakeExecer{err: errors.New("boom")}
	ctx := WithTxCoalescer(context.Background())

	if err := NotifyProjector(ctx, execer); err == nil {
		t.Fatal("expected error from failing execer")
	}
	execer.err = nil
	if err := NotifyProjector(ctx, execer); err != nil {
		t.Fatalf("retry after error failed: %v", err)
	}
	if len(execer.execs) != 2 {
		t.Fatalf("exec count = %d, want 2", len(execer.execs))
	}
}
