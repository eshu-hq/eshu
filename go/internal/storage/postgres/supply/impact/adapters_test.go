// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"context"
	"database/sql"
	"log/slog"
	"testing"

	factload "github.com/eshu-hq/eshu/go/internal/contract/fact/load"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

type stubExecQueryer struct{}

func (stubExecQueryer) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return &singleBoolRowsStub{}, nil
}

func (stubExecQueryer) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, nil
}

type stubRepeatableReadDB struct {
	stubExecQueryer
}

func (stubRepeatableReadDB) BeginReadOnlyRepeatableRead(context.Context) (db.Transaction, error) {
	return nil, nil
}

func TestAuthorizedSupplyChainImpactEvidenceLoaderConstructors(t *testing.T) {
	if got := NewAuthorizedSupplyChainImpactEvidenceLoader(nil); got != nil {
		t.Fatalf("NewAuthorizedSupplyChainImpactEvidenceLoader(nil) = %v, want nil", got)
	}
	if got := NewAuthorizedSupplyChainImpactEvidenceLoader(stubExecQueryer{}); got != nil {
		t.Fatalf("NewAuthorizedSupplyChainImpactEvidenceLoader(non-repeatable) = %v, want nil", got)
	}
	if got := NewAuthorizedSupplyChainImpactEvidenceLoaderWithTelemetry(nil, nil, nil); got != nil {
		t.Fatalf("NewAuthorizedSupplyChainImpactEvidenceLoaderWithTelemetry(nil) = %v, want nil", got)
	}

	prev := pgshared.GetAuthorizedImpactFactStoreSeams()
	t.Cleanup(func() { pgshared.RegisterAuthorizedImpactFactStoreSeams(prev) })

	factoryCalled := false
	withSnapshotCalled := false
	snapshotDBCalled := false
	pgshared.RegisterAuthorizedImpactFactStoreSeams(pgshared.AuthorizedImpactFactStoreSeams{
		FactStoreFactory: func(db.ExecQueryer, *telemetry.Instruments, *slog.Logger, db.LSNFencedReader) factload.FactLoader[facts.Envelope] {
			factoryCalled = true
			return nil
		},
		WithSnapshot: func(context.Context, factload.FactLoader[facts.Envelope], func(factload.FactLoader[facts.Envelope]) error) error {
			withSnapshotCalled = true
			return nil
		},
		SnapshotDatabase: func(factload.FactLoader[facts.Envelope]) db.ExecQueryer {
			snapshotDBCalled = true
			return nil
		},
	})

	loader := NewAuthorizedSupplyChainImpactEvidenceLoaderWithTelemetry(stubRepeatableReadDB{}, nil, nil)
	if loader == nil {
		t.Fatal("NewAuthorizedSupplyChainImpactEvidenceLoaderWithTelemetry(repeatable) = nil, want non-nil")
	}
	if loader.FactStoreFactory == nil || loader.WithSnapshot == nil || loader.SnapshotDatabase == nil {
		t.Fatalf("wired seams missing: factory=%v withSnapshot=%v snapshotDB=%v",
			loader.FactStoreFactory != nil, loader.WithSnapshot != nil, loader.SnapshotDatabase != nil)
	}
	_ = loader.FactStoreFactory(nil, nil, nil, nil)
	_ = loader.WithSnapshot(context.Background(), nil, nil)
	_ = loader.SnapshotDatabase(nil)
	if !factoryCalled || !withSnapshotCalled || !snapshotDBCalled {
		t.Fatalf("seams invoked = (%v, %v, %v), want all true", factoryCalled, withSnapshotCalled, snapshotDBCalled)
	}

	if got := SupplyChainImpactSupportsBackfillMarker; got != pgshared.SupplyChainImpactSupportsBackfillMarker {
		t.Fatalf("SupplyChainImpactSupportsBackfillMarker = %q, want %q", got, pgshared.SupplyChainImpactSupportsBackfillMarker)
	}
}
