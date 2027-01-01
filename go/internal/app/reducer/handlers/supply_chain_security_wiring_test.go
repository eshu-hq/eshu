// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package handlers

import (
	"context"
	"database/sql"
	"testing"

	factstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/store"

	appgraph "github.com/eshu-hq/eshu/go/internal/app/reducer/graph"
	"github.com/eshu-hq/eshu/go/internal/reducer/security/alert"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	supplyevidence "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/evidence"
	supplyimpact "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/impact"
)

// wiringTestDB opens read-only repeatable-read snapshots like the reducer's
// instrumented database, without touching a live cluster.
type wiringTestDB struct{ db.ExecQueryer }

func (wiringTestDB) Begin(context.Context) (db.Transaction, error) {
	return nil, sql.ErrConnDone
}

func (wiringTestDB) BeginReadOnlyRepeatableRead(context.Context) (db.Transaction, error) {
	return nil, sql.ErrConnDone
}

// wiringTestFence is an LSN-fenced standby reader for construction tests: the
// builder stores the fence without consulting it, so the fake only proves the
// rewire assignment runs without failing.
type wiringTestFence struct{}

func (wiringTestFence) ReadAtOrAfterLSN(context.Context, string, func(context.Context, db.Queryer) error) error {
	return nil
}

// TestSupplyChainSecurityHandlersWireTheAuthorizedLoader pins the loader half
// of BuildSupplyChainSecurityHandlers. A snapshot-capable database builds the
// loader and registers it; a nil database builds none (the rewire guard skips
// a nil loader); a fenced fact store rewires the loader instead of failing.
func TestSupplyChainSecurityHandlersWireTheAuthorizedLoader(t *testing.T) {
	t.Parallel()

	built := BuildSupplyChainSecurityHandlers(wiringTestDB{}, factstore.FactStore{}, nil, appgraph.EndpointPresenceWirings{}, nil)
	loader, ok := built.SupplyChainImpactAuthorizedEvidenceLoader.(*supplyevidence.AuthorizedSupplyChainImpactEvidenceLoader)
	if !ok || loader == nil {
		t.Fatalf("loader = %T, want *supplyevidence.AuthorizedSupplyChainImpactEvidenceLoader", built.SupplyChainImpactAuthorizedEvidenceLoader)
	}
	if !built.RequireSupplyChainImpactAuthorizedEvidenceLoader {
		t.Fatal("RequireSupplyChainImpactAuthorizedEvidenceLoader = false, want the loader registered")
	}

	fencedStore := factstore.FactStore{}.WithLSNFencedReader(wiringTestFence{})
	fenced := BuildSupplyChainSecurityHandlers(wiringTestDB{}, *fencedStore, nil, appgraph.EndpointPresenceWirings{}, nil)
	if fenced.SupplyChainImpactAuthorizedEvidenceLoader == nil {
		t.Fatal("fenced loader is nil, want the rewired loader")
	}

	bare := BuildSupplyChainSecurityHandlers(nil, factstore.FactStore{}, nil, appgraph.EndpointPresenceWirings{}, nil)
	if bare.SupplyChainImpactAuthorizedEvidenceLoader != nil {
		t.Fatalf("loader = %T with a nil database, want nil", bare.SupplyChainImpactAuthorizedEvidenceLoader)
	}

	writer, ok := built.SecurityAlertReconciliationWriter.(alert.PostgresSecurityAlertReconciliationWriter)
	if !ok {
		t.Fatalf("SecurityAlertReconciliationWriter = %T, want PostgresSecurityAlertReconciliationWriter", built.SecurityAlertReconciliationWriter)
	}
	if writer.ReadModel == nil {
		t.Fatal("SecurityAlertReconciliationWriter.ReadModel is nil for transactional database, want security_alert_reconciliations_current store wired")
	}
	bareWriter, ok := bare.SecurityAlertReconciliationWriter.(alert.PostgresSecurityAlertReconciliationWriter)
	if !ok || bareWriter.ReadModel != nil {
		t.Fatalf("bare SecurityAlertReconciliationWriter.ReadModel = %T, want nil", bareWriter.ReadModel)
	}

	if loader.FactStoreFactory == nil || loader.WithSnapshot == nil || loader.SnapshotDatabase == nil {
		t.Fatalf("authorized loader seams not wired: factory=%v snapshot=%v db=%v",
			loader.FactStoreFactory != nil, loader.WithSnapshot != nil, loader.SnapshotDatabase != nil)
	}
	probeDB := wiringTestDB{}
	wiredStore := loader.FactStoreFactory(probeDB, nil, nil, nil)
	if _, ok := wiredStore.(*factstore.FactStore); !ok {
		t.Fatalf("FactStoreFactory returned %T, want *factstore.FactStore", wiredStore)
	}
	if got := loader.SnapshotDatabase(wiredStore); got != probeDB {
		t.Fatalf("SnapshotDatabase(wiredStore) = %v, want %v", got, probeDB)
	}

	codeBuilt := BuildCodeEvidenceHandlers(wiringTestDB{}, factstore.FactStore{}, appgraph.CanonicalWriters{}, nil, nil)
	if _, ok := codeBuilt.AdvisoryGroupWinnersReader.(supplyimpact.WinnersReader); !ok {
		t.Fatalf("AdvisoryGroupWinnersReader = %T, want supplyimpact.WinnersReader", codeBuilt.AdvisoryGroupWinnersReader)
	}
}
