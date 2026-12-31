// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package liveness

import (
	"context"
	"fmt"
	"time"

	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/domain"
	factload "github.com/eshu-hq/eshu/go/internal/contract/fact/load"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/containerimage"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	activefacts "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/active"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

var (
	listActiveContainerImageIdentityFactsQuery         = activefacts.ListActiveContainerImageIdentityFactsQuery
	listActiveKubernetesCorrelationOCISourceFactsQuery = activefacts.ListActiveKubernetesCorrelationOCISourceFactsQuery
	probeIdentityEpochQuery                            = activefacts.ProbeIdentityEpochQuery
)

// testFactStore is the identity-cache test double for parent FactStore. It
// implements IdentityFactSource without importing storage/postgres.
type testFactStore struct {
	database             db.ExecQueryer
	identityCache        *IdentityEpochCache
	lsnReader            db.LSNFencedReader
	impactStaticSnapshot bool
}

func NewFactStore(database db.ExecQueryer) *testFactStore {
	return &testFactStore{database: database}
}

func NewFactStoreWithIdentityCache(database db.ExecQueryer, cache *IdentityEpochCache) *testFactStore {
	return &testFactStore{database: database, identityCache: cache}
}

func (s *testFactStore) env() activefacts.Env {
	return activefacts.Env{
		DB:             s.database,
		LSN:            s.lsnReader,
		StaticSnapshot: s.impactStaticSnapshot,
	}
}

func (s *testFactStore) WithLSNFencedReader(reader db.LSNFencedReader) *testFactStore {
	s.lsnReader = reader
	return s
}

func (s *testFactStore) ListActiveContainerImageIdentityFacts(ctx context.Context) ([]facts.Envelope, error) {
	if s.database == nil {
		return nil, fmt.Errorf("fact store database is required")
	}
	if s.identityCache != nil {
		return s.identityCache.Get(ctx, s)
	}
	return s.LoadIdentityFactsUncached(ctx)
}

func (s *testFactStore) LoadIdentityFactsUncached(ctx context.Context) ([]facts.Envelope, error) {
	return activefacts.LoadIdentityFactsUncached(ctx, s.env(), s.SupportsIdentityReadSnapshot())
}

func (s *testFactStore) ProbeIdentityEpoch(ctx context.Context) (Epoch, error) {
	epoch, err := containerimage.ProbeIdentityEpoch(ctx, s.env())
	if err != nil {
		return Epoch{}, err
	}
	return Epoch{Count: epoch.Count, MaxObservedAt: epoch.MaxObservedAt, ActiveFingerprint: epoch.ActiveFingerprint}, nil
}

func (s *testFactStore) ProbeContainerIdentityEpoch(ctx context.Context) (reducercontract.ContainerIdentityReopenEpoch, error) {
	return containerimage.ProbeContainerIdentityEpoch(ctx, s.env())
}

func (s *testFactStore) SupportsIdentityReadSnapshot() bool {
	if !s.impactStaticSnapshot && s.lsnReader != nil {
		return true
	}
	_, ok := s.database.(db.ReadOnlyRepeatableReadBeginner)
	return ok
}

func (s *testFactStore) LoadIdentityFactsWithEpochSnapshot(
	ctx context.Context,
	recordProbeDuration func(time.Duration),
) ([]facts.Envelope, Epoch, error) {
	loaded, epoch, err := containerimage.LoadIdentityFactsWithEpochSnapshot(ctx, s.env(), recordProbeDuration)
	if err != nil {
		return nil, Epoch{}, err
	}
	return loaded, Epoch{Count: epoch.Count, MaxObservedAt: epoch.MaxObservedAt, ActiveFingerprint: epoch.ActiveFingerprint}, nil
}

func (s *testFactStore) ListFactsByKind(ctx context.Context, scopeID, generationID string, kinds []string) ([]facts.Envelope, error) {
	_ = ctx
	_ = scopeID
	_ = generationID
	_ = kinds
	return nil, fmt.Errorf("ListFactsByKind is a parent FactStore method")
}

var _ = pgshared.SQLDB{}

func (s *testFactStore) ListFactsByKindForScopeGenerations(ctx context.Context, pairs []factload.ScopeGenerationPair, factKind string) ([]facts.Envelope, error) {
	return ListFactsByKindForScopeGenerations(ctx, s.database, s.impactStaticSnapshot, pairs, factKind)
}
