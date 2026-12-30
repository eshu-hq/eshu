// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fanout

import (
	"context"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

// Handles returns the store's connection handles for the evidence leaf's
// holder reads.
func (s SupplyChainImpactFanOutStore) Handles() pgshared.FanOutHandles {
	return pgshared.FanOutHandles{
		Beginner:    s.Beginner,
		DB:          s.DB,
		Instruments: s.Instruments,
		ReadTimeout: s.ReadTimeout,
		LSNReader:   s.LSNReader,
		LeaseOwner:  s.LeaseOwner,
		Now:         s.Now,
	}
}

// ReadScopeIDs returns the scope ids one statement returns, sorted by the
// statement itself. It implements pgshared.ScopeIDReader for the evidence
// leaf.
func (s SupplyChainImpactFanOutStore) ReadScopeIDs(ctx context.Context, query string, args ...any) ([]string, error) {
	return s.readScopeIDs(ctx, query, args...)
}

// ReadScopeIDsFromSupports is ReadScopeIDs for a read that answers from the
// supports table under one repeatable-read snapshot, counted on the
// supports reads counter under reader. It implements
// pgshared.ScopeIDReader for the evidence leaf.
func (s SupplyChainImpactFanOutStore) ReadScopeIDsFromSupports(
	ctx context.Context,
	reader, query string,
	args ...any,
) ([]string, error) {
	return s.readScopeIDsFromSupports(ctx, reader, query, args...)
}
