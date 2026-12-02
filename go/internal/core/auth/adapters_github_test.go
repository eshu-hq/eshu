// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package auth

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/githublogin"
	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// countingExecQueryer is a fake db.ExecQueryer that counts execs so the
// adapter regression can prove validation passed and exactly one write ran.
type countingExecQueryer struct {
	execs []countingExecCall
}

// countingExecCall records one ExecContext invocation for assertions.
type countingExecCall struct {
	query string
	args  []any
}

// countingResult is a sql.Result reporting one affected row.
type countingResult struct{}

// LastInsertId returns zero; the login state insert does not use it.
func (countingResult) LastInsertId() (int64, error) { return 0, nil }

// RowsAffected returns one so CreateState treats the provider as active.
func (countingResult) RowsAffected() (int64, error) { return 1, nil }

// ExecContext records the call and reports one affected row.
func (f *countingExecQueryer) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	f.execs = append(f.execs, countingExecCall{query: query, args: append([]any(nil), args...)})
	return countingResult{}, nil
}

// QueryContext is unused on the CreateState path.
func (f *countingExecQueryer) QueryContext(_ context.Context, _ string, _ ...any) (db.Rows, error) {
	return nil, errors.New("countingExecQueryer: QueryContext not expected")
}

// TestGitHubAdapterCreateStateCarriesProviderHashes is the regression for
// the adapter omitting provider hashes: the postgres store validates those
// hashes before SQL, so an omission fails with zero execs.
func TestGitHubAdapterCreateStateCarriesProviderHashes(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 22, 11, 0, 0, 0, time.UTC)
	fake := &countingExecQueryer{}
	adapter := &corePostgresGitHubStoreAdapter{store: pgstatus.NewGitHubLoginStore(fake)}

	err := adapter.CreateState(context.Background(), githublogin.StateRecord{
		StateHash:        "sha256:state",
		ProviderConfigID: "github-dev",
		ProviderKeyHash:  "sha256:provider-key",
		BaseURLHash:      "sha256:base-url",
		ClientIDHash:     "sha256:client",
		TenantID:         "tenant_a",
		WorkspaceID:      "workspace_a",
		RedirectURIHash:  "sha256:redirect",
		ReturnToPath:     "/console",
		IssuedAt:         now,
		ExpiresAt:        now.Add(10 * time.Minute),
		UpdatedAt:        now,
	})
	if err != nil {
		t.Fatalf("CreateState() error = %v, want nil", err)
	}
	if len(fake.execs) != 1 {
		t.Fatalf("exec count = %d, want exactly 1", len(fake.execs))
	}
	args := fake.execs[0].args
	// Postgres CreateState arg order: state, provider id, provider key hash,
	// issuer hash, client id hash, tenant, workspace, redirect, ...
	want := map[int]string{
		2: "sha256:provider-key",
		3: "sha256:base-url",
		4: "sha256:client",
	}
	for idx, wantHash := range want {
		got, ok := args[idx].(string)
		if !ok || got != wantHash {
			t.Fatalf("exec arg[%d] = %#v, want %q (all args %#v)", idx, args[idx], wantHash, args)
		}
	}
}
