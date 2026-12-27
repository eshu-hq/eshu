// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	pgtfstate "github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
)

// bootstrapCallerFakeDB satisfies bootstrapDB without touching storage: the
// wiring test below only asserts the labels the helper stamps.
type bootstrapCallerFakeDB struct{}

func (bootstrapCallerFakeDB) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return nil, errors.New("bootstrap caller probe: no queries")
}

func (bootstrapCallerFakeDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, errors.New("bootstrap caller probe: no execs")
}

func (bootstrapCallerFakeDB) Close() error { return nil }

// TestBootstrapWiringCarriesBackendCallerLabel proves bootstrap-index's
// #10102 wiring: the ingestion store buildBootstrapCollector commits through
// carries caller=bootstrap-index. Deleting the Caller assignment in
// terraform_backend_caller_wiring.go fails this test; the emission itself
// (field to histogram sample) is proven in internal/storage/postgres
// (ingestion_backfill_caller_test.go).
func TestBootstrapWiringCarriesBackendCallerLabel(t *testing.T) {
	t.Parallel()

	store := newBootstrapIngestionStore(bootstrapCallerFakeDB{}, nil, nil)
	if store.TerraformBackendCaller != pgtfstate.TerraformBackendCallerBootstrapIndex {
		t.Fatalf("TerraformBackendCaller = %q, want %q", store.TerraformBackendCaller, pgtfstate.TerraformBackendCallerBootstrapIndex)
	}
}
