// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownerstore_test

import (
	"strings"
	"testing"

	ownerstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/graph/owner"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
)

// TestGraphNodeOwnerSchemaSQLExtractsExactBaselineDDL pins the
// GraphNodeOwnerSchemaSQL contract: the CREATE TABLE statement plus its
// idempotent primary-key DO block, byte-identical to the v1 baseline
// (001_baseline.sql), so the ON CONFLICT (uid) upsert always has its unique
// index and the store never drifts from the baseline.
func TestGraphNodeOwnerSchemaSQLExtractsExactBaselineDDL(t *testing.T) {
	t.Parallel()

	ddl, err := ownerstore.GraphNodeOwnerSchemaSQL()
	if err != nil {
		t.Fatalf("GraphNodeOwnerSchemaSQL() error = %v, want nil", err)
	}

	var baseline string
	for _, def := range migrations.BootstrapDefinitions() {
		if def.Path == migrations.BaselinePath {
			baseline = def.SQL
		}
	}
	if baseline == "" {
		t.Fatal("001 baseline not found in bootstrap definitions")
	}

	// Independently recompute the expected statements with different
	// anchors than production (");" instead of "\n);\n"), so a production
	// slicing slip fails here instead of mirroring.
	const createMarker = "CREATE TABLE IF NOT EXISTS graph_node_owner ("
	createStart := strings.Index(baseline, createMarker)
	if createStart < 0 {
		t.Fatal("graph_node_owner table definition not found in 001 baseline")
	}
	if strings.Count(baseline, createMarker) != 1 {
		t.Fatalf("graph_node_owner table marker occurs %d times, want exactly 1",
			strings.Count(baseline, createMarker))
	}
	createEnd := strings.Index(baseline[createStart:], ");")
	wantCreate := baseline[createStart : createStart+createEnd+len(");")]

	const pkAnchor = "conname = 'graph_node_owner_pkey'"
	if strings.Count(baseline, pkAnchor) != 1 {
		t.Fatalf("graph_node_owner pkey anchor occurs %d times, want exactly 1",
			strings.Count(baseline, pkAnchor))
	}
	pkStart := strings.Index(baseline, "DO $baseline_guard$ BEGIN IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE "+pkAnchor)
	if pkStart < 0 {
		t.Fatal("graph_node_owner primary key block not found in 001 baseline")
	}
	pkEnd := strings.Index(baseline[pkStart:], "$baseline_guard$;")
	wantPK := baseline[pkStart : pkStart+pkEnd+len("$baseline_guard$;")]

	wantDDL := wantCreate + "\n" + wantPK + "\n"
	if ddl != wantDDL {
		t.Fatalf("GraphNodeOwnerSchemaSQL() differs from 001_baseline.sql:\n got: %q\nwant: %q", ddl, wantDDL)
	}

	for _, want := range []string{
		"CREATE TABLE IF NOT EXISTS graph_node_owner (",
		"uid text NOT NULL",
		"source_order_key text NOT NULL",
		"winning_row jsonb NOT NULL",
		"updated_at timestamp with time zone NOT NULL",
		"ADD CONSTRAINT graph_node_owner_pkey PRIMARY KEY (uid)",
	} {
		if !strings.Contains(ddl, want) {
			t.Fatalf("GraphNodeOwnerSchemaSQL() missing %q:\n%s", want, ddl)
		}
	}
	if !strings.HasSuffix(ddl, "$baseline_guard$;\n") {
		t.Fatalf("GraphNodeOwnerSchemaSQL() must end with the pkey guard terminator:\n%s", ddl)
	}
}
