// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package handlers

import (
	"testing"

	factstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/store"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	pgvault "github.com/eshu-hq/eshu/go/internal/storage/postgres/vault/readmodel"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// TestNewWorkItemReadModelWriterBindsTransactionalStore proves the
// production constructor binds work_items_current (#12262) to a store whose
// database can open the transaction the store requires.
func TestNewWorkItemReadModelWriterBindsTransactionalStore(t *testing.T) {
	t.Parallel()
	database := &postgres.InstrumentedDB{Inner: postgres.SQLDB{}}
	store := NewWorkItemReadModelWriter(database)
	if _, ok := store.DB.(db.Beginner); !ok {
		t.Fatalf("store database %T cannot begin a transaction", store.DB)
	}
}

// TestNewVaultInventoryProjectorBindsStoreLoaderAndInstruments proves the
// production constructor wires the vault_inventory_current store over a
// transactional database, the reducer fact store, and the instruments.
func TestNewVaultInventoryProjectorBindsStoreLoaderAndInstruments(t *testing.T) {
	t.Parallel()
	database := &postgres.InstrumentedDB{Inner: postgres.SQLDB{}}
	inst := &telemetry.Instruments{}
	facts := factstore.NewFactStore(database)
	projector := NewVaultInventoryProjector(database, facts, inst)
	if projector.Instruments != inst || projector.FactLoader != facts {
		t.Fatal("vault inventory projector dependencies were not wired")
	}
	store, ok := projector.Writer.(*pgvault.Store)
	if !ok {
		t.Fatalf("projector writer = %T, want *readmodel.Store", projector.Writer)
	}
	if _, ok := store.DB.(db.Beginner); !ok {
		t.Fatalf("store database %T cannot begin a transaction", store.DB)
	}
}

// TestNewGCPIAMBindingReadModelWriterBindsTransactionalStore proves the
// production constructor binds gcp_iam_bindings_current (#12262) to a store
// whose database can open the transaction the store requires.
func TestNewGCPIAMBindingReadModelWriterBindsTransactionalStore(t *testing.T) {
	t.Parallel()
	database := &postgres.InstrumentedDB{Inner: postgres.SQLDB{}}
	store := NewGCPIAMBindingReadModelWriter(database)
	if _, ok := store.DB.(db.Beginner); !ok {
		t.Fatalf("store database %T cannot begin a transaction", store.DB)
	}
}
