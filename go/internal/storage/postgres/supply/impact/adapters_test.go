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
	t.Parallel()

	factoryCalled := false
	withSnapshotCalled := false
	snapshotDBCalled := false
	fullSeams := FactStoreSeams{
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
	}

	if got := NewAuthorizedSupplyChainImpactEvidenceLoader(nil, fullSeams); got != nil {
		t.Fatalf("NewAuthorizedSupplyChainImpactEvidenceLoader(nil, fullSeams) = %v, want nil", got)
	}
	if got := NewAuthorizedSupplyChainImpactEvidenceLoader(stubExecQueryer{}, fullSeams); got != nil {
		t.Fatalf("NewAuthorizedSupplyChainImpactEvidenceLoader(non-repeatable, fullSeams) = %v, want nil", got)
	}
	if got := NewAuthorizedSupplyChainImpactEvidenceLoaderWithTelemetry(nil, fullSeams, nil, nil); got != nil {
		t.Fatalf("NewAuthorizedSupplyChainImpactEvidenceLoaderWithTelemetry(nil, fullSeams) = %v, want nil", got)
	}

	incompleteCases := []struct {
		name  string
		seams FactStoreSeams
	}{
		{name: "zero", seams: FactStoreSeams{}},
		{name: "missing_factory", seams: FactStoreSeams{WithSnapshot: fullSeams.WithSnapshot, SnapshotDatabase: fullSeams.SnapshotDatabase}},
		{name: "missing_with_snapshot", seams: FactStoreSeams{FactStoreFactory: fullSeams.FactStoreFactory, SnapshotDatabase: fullSeams.SnapshotDatabase}},
		{name: "missing_snapshot_db", seams: FactStoreSeams{FactStoreFactory: fullSeams.FactStoreFactory, WithSnapshot: fullSeams.WithSnapshot}},
	}
	for _, tc := range incompleteCases {
		if got := NewAuthorizedSupplyChainImpactEvidenceLoader(stubRepeatableReadDB{}, tc.seams); got != nil {
			t.Fatalf("NewAuthorizedSupplyChainImpactEvidenceLoader(repeatable, %s) = %v, want nil", tc.name, got)
		}
		if got := NewAuthorizedSupplyChainImpactEvidenceLoaderWithTelemetry(stubRepeatableReadDB{}, tc.seams, nil, nil); got != nil {
			t.Fatalf("NewAuthorizedSupplyChainImpactEvidenceLoaderWithTelemetry(repeatable, %s) = %v, want nil", tc.name, got)
		}
	}

	plain := NewAuthorizedSupplyChainImpactEvidenceLoader(stubRepeatableReadDB{}, fullSeams)
	if plain == nil {
		t.Fatal("NewAuthorizedSupplyChainImpactEvidenceLoader(repeatable, fullSeams) = nil, want non-nil")
	}
	loader := NewAuthorizedSupplyChainImpactEvidenceLoaderWithTelemetry(stubRepeatableReadDB{}, fullSeams, nil, nil)
	if loader == nil {
		t.Fatal("NewAuthorizedSupplyChainImpactEvidenceLoaderWithTelemetry(repeatable, fullSeams) = nil, want non-nil")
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
