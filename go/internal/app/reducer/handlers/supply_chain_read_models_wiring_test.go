// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package handlers

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer/catalog/service"
	"github.com/eshu-hq/eshu/go/internal/reducer/workload/correlation"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	pgrel "github.com/eshu-hq/eshu/go/internal/storage/postgres/relationship"
	pgsupply "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/readmodel"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// TestNewSupplyChainReadModelProjectorBindsTransactionalStore proves the
// production constructor main.go wires binds the #12257 read models to the
// Postgres store over a database that can open the transaction the store
// requires, with the instruments.
func TestNewSupplyChainReadModelProjectorBindsTransactionalStore(t *testing.T) {
	t.Parallel()

	database := &postgres.InstrumentedDB{Inner: postgres.SQLDB{}}
	inst := &telemetry.Instruments{}
	projector := NewSupplyChainReadModelProjector(database, inst)
	if projector.Instruments != inst {
		t.Fatal("supply-chain read model projector instruments were not wired")
	}
	store, ok := projector.Writer.(*pgsupply.Store)
	if !ok {
		t.Fatalf("projector writer = %T, want *readmodel.Store", projector.Writer)
	}
	if _, ok := store.DB.(db.Beginner); !ok {
		t.Fatalf("store database %T cannot begin a transaction", store.DB)
	}
}

func TestRestrictedFenceStoreSatisfiesCorrelationAndServiceContracts(t *testing.T) {
	t.Parallel()

	store := pgrel.NewRelationshipStore(postgres.SQLDB{})
	if _, ok := any(store).(correlation.RestrictedCorpusFencedResolvedRelationshipLoader); !ok {
		t.Fatal("store does not implement correlation.RestrictedCorpusFencedResolvedRelationshipLoader")
	}
	if _, ok := any(store).(correlation.FingerprintedRestrictedCorpusFencedResolvedRelationshipLoader); !ok {
		t.Fatal("store does not implement correlation.FingerprintedRestrictedCorpusFencedResolvedRelationshipLoader")
	}
	if _, ok := any(store).(service.RestrictedCorpusFencedResolvedRelationshipLoader); !ok {
		t.Fatal("store does not implement service.RestrictedCorpusFencedResolvedRelationshipLoader")
	}
	if _, ok := any(store).(service.FingerprintedRestrictedCorpusFencedResolvedRelationshipLoader); !ok {
		t.Fatal("store does not implement service.FingerprintedRestrictedCorpusFencedResolvedRelationshipLoader")
	}
}
