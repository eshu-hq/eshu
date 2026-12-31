// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"sync/atomic"

	factload "github.com/eshu-hq/eshu/go/internal/contract/fact/load"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	activefacts "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/active"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	supplyimpact "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/impact"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// AuthorizedImpactFactStoreSeams returns the explicit FactStore factory and
// repeatable-read snapshot hooks that callers pass to
// supply/impact.NewAuthorizedSupplyChainImpactEvidenceLoader*.
func AuthorizedImpactFactStoreSeams() supplyimpact.FactStoreSeams {
	return supplyimpact.FactStoreSeams{
		FactStoreFactory: func(database db.ExecQueryer, instruments *telemetry.Instruments, logger *slog.Logger, lsnReader db.LSNFencedReader) factload.FactLoader[facts.Envelope] {
			return NewFactStore(database).WithInstruments(instruments).WithLogger(logger).WithLSNFencedReader(lsnReader)
		},
		WithSnapshot: func(ctx context.Context, store factload.FactLoader[facts.Envelope], run func(factload.FactLoader[facts.Envelope]) error) error {
			factStore, ok := store.(*FactStore)
			if !ok {
				return fmt.Errorf("authorized impact snapshot fact store is unavailable")
			}
			return factStore.WithSupplyChainImpactSnapshot(ctx, run)
		},
		SnapshotDatabase: func(store factload.FactLoader[facts.Envelope]) db.ExecQueryer {
			factStore, ok := store.(*FactStore)
			if !ok {
				return nil
			}
			return factStore.database
		},
	}
}

// WithSupplyChainImpactSnapshot runs all existing impact expansion readers on
// one physical read-only repeatable-read snapshot. The callback receives a
// FactStore clone so optional FactStore loader interfaces remain available.
// The clone is valid only during the callback and does not use the identity
// cache, whose entries may have been read before this snapshot began.
func (s FactStore) WithSupplyChainImpactSnapshot(
	ctx context.Context,
	load func(factload.FactLoader[facts.Envelope]) error,
) error {
	if s.database == nil {
		return fmt.Errorf("fact store database is required")
	}
	if load == nil {
		return fmt.Errorf("supply chain impact snapshot callback is required")
	}
	return pgshared.WithReadOnlyRepeatableRead(ctx, s.database, func(queryer db.Queryer) error {
		bound := &impactSnapshotQueryer{queryer: queryer}
		bound.active.Store(true)
		defer bound.active.Store(false)
		clone := s
		clone.database = bound
		clone.identityCache = nil
		clone.lsnReader = nil
		clone.impactStaticSnapshot = true
		return load(&clone)
	})
}

type impactSnapshotQueryer struct {
	queryer db.Queryer
	active  atomic.Bool
}

func (q *impactSnapshotQueryer) QueryContext(
	ctx context.Context, statement string, args ...any,
) (db.Rows, error) {
	if !q.active.Load() {
		return nil, fmt.Errorf("supply chain impact snapshot has ended")
	}
	return q.queryer.QueryContext(ctx, statement, args...)
}

func (*impactSnapshotQueryer) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, fmt.Errorf("supply chain impact snapshot is read-only")
}

func (q *impactSnapshotQueryer) BeginReadOnlyRepeatableRead(context.Context) (db.Transaction, error) {
	if !q.active.Load() {
		return nil, fmt.Errorf("supply chain impact snapshot has ended")
	}
	return impactNestedReadTransaction{impactSnapshotQueryer: q}, nil
}

type impactNestedReadTransaction struct{ *impactSnapshotQueryer }

func (impactNestedReadTransaction) Commit() error   { return nil }
func (impactNestedReadTransaction) Rollback() error { return nil }

// protectedImpactStaticFactSQL places the derived-scope exclusion in each
// fact_records branch before its LIMIT. A changed query shape fails closed.
func (s FactStore) protectedImpactStaticFactSQL(statement string) (string, error) {
	return activefacts.ProtectedImpactStaticFactSQL(s.impactStaticSnapshot, statement)
}
