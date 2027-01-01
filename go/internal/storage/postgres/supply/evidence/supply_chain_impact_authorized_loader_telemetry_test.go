// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence_test

import (
	"context"
	"database/sql"
	"log/slog"
	"testing"

	factstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/store"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	factload "github.com/eshu-hq/eshu/go/internal/reducer/facts/load"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/evidence"
	supplyimpact "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/impact"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// disengagedPolicyDB answers the protection-engagement probe with no rows,
// the state of a store that never installed role policy, and rejects every
// other statement: the static expansion under test is a callback that reads
// nothing.
type disengagedPolicyDB struct{}

func (disengagedPolicyDB) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	if query == evidence.AuthorizedImpactProtectionEngagedQuery {
		return &fake.Rows{}, nil
	}
	return nil, sql.ErrConnDone
}

func (disengagedPolicyDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, sql.ErrConnDone
}

func (disengagedPolicyDB) BeginReadOnlyRepeatableRead(context.Context) (db.Transaction, error) {
	return nil, sql.ErrConnDone
}

// TestAuthorizedLoaderStaticExpansionCarriesTelemetry is the #9991 F2
// regression: the impact read swapped in a bare FactStore, so the manifest
// dependency read's histograms, delta-union counter, and WARN lines never
// recorded on the path #9991 was filed for. The FactStore the loader hands
// its static expansion must carry the wired instruments and logger.
func TestAuthorizedLoaderStaticExpansionCarriesTelemetry(t *testing.T) {
	t.Parallel()

	instruments, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider().Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	logger := slog.New(slog.DiscardHandler)
	loader := supplyimpact.NewAuthorizedSupplyChainImpactEvidenceLoaderWithTelemetry(disengagedPolicyDB{}, factstore.AuthorizedImpactFactStoreSeams(), instruments, logger)
	var seen *factstore.FactStore
	if _, err := loader.ListAuthorizedSupplyChainImpactEvidence(
		context.Background(),
		reducercontract.Intent{ScopeID: "scope", GenerationID: "gen", Domain: reducercontract.DomainSupplyChainImpact},
		func(_ context.Context, factLoader factload.FactLoader, _ []facts.Envelope) (supplychaincore.AuthorizedStaticSupplyChainImpactLoad, error) {
			seen, _ = factLoader.(*factstore.FactStore)
			return supplychaincore.AuthorizedStaticSupplyChainImpactLoad{Complete: true}, nil
		},
	); err != nil {
		t.Fatalf("ListAuthorizedSupplyChainImpactEvidence() error = %v", err)
	}
	if seen == nil {
		t.Fatal("static expansion FactLoader is not a *FactStore")
	}
	if seen.Instruments() != instruments || seen.Logger() != logger {
		t.Fatalf("static expansion FactStore instruments = %p logger = %p, want the wired ones", seen.Instruments(), seen.Logger())
	}
}
