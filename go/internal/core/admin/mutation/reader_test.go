// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation_test

import (
	"database/sql"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/core/admin/mutation"
)

func TestCollectorFailureReadGrantsAreSelectOnly(t *testing.T) {
	t.Parallel()
	grants := mutation.CollectorFailureReadGrants()
	if len(grants) == 0 {
		t.Fatal("CollectorFailureReadGrants() is empty")
	}
	checkManifestRules(t, "collector_failure_read", grants)
	units := 0
	for _, g := range grants {
		if g.Kind == mutation.ObjectSchema {
			units++
			continue
		}
		units += len(g.Columns)
		if g.Privilege != mutation.PrivilegeSelect {
			t.Fatalf("read manifest grants %s on %s; a reader holds SELECT only", g.Privilege, g.Table)
		}
		if g.Table == auditTable || g.Table == "admin_replay_requests" {
			t.Fatalf("read manifest touches %s", g.Table)
		}
		if g.Trigger != "" || g.RetiredBy != "" {
			t.Fatalf("read row on %s names trigger %q retired by %q", g.Table, g.Trigger, g.RetiredBy)
		}
		if g.Table == "collector_terminal_failure_acknowledgements" && slices.Contains(g.Columns, "actor_id_hash") {
			t.Fatal("read manifest grants actor_id_hash; no read returns it")
		}
	}
	if units != 26 {
		t.Fatalf("read manifest has %d column units, want 26", units)
	}
}

func TestCollectorFailureReadGrantsReturnsCopies(t *testing.T) {
	t.Parallel()
	grants := mutation.CollectorFailureReadGrants()
	original := grants[1].Columns[0]
	grants[1].Columns[0] = "tampered"
	grants[0].Schema = "tampered"
	again := mutation.CollectorFailureReadGrants()
	if again[1].Columns[0] != original || again[0].Schema == "tampered" {
		t.Fatal("CollectorFailureReadGrants() shares backing arrays with the manifest")
	}
}

// TestNewCollectorFailureReaderNilDB pins the literal nil, so apilib's
// nil-store 503 applies instead of a typed-nil store that panics.
func TestNewCollectorFailureReaderNilDB(t *testing.T) {
	t.Parallel()
	if store := mutation.NewCollectorFailureReader(nil); store != nil {
		t.Fatalf("NewCollectorFailureReader(nil) = %#v, want a literal nil", store)
	}
	db, err := sql.Open("pgx", "postgres://unused@127.0.0.1:1/unused")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer func() { _ = db.Close() }()
	if mutation.NewCollectorFailureReader(db) == nil {
		t.Fatal("NewCollectorFailureReader(db) = nil, want a store")
	}
}
