// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"context"

	coordvuln "github.com/eshu-hq/eshu/go/internal/coordinator/vulnerability"
	vulnerabilitystore "github.com/eshu-hq/eshu/go/internal/storage/postgres/vulnerability"
)

// NVDBaselineTripLatchStore returns the durable NVD baseline trip latch store
// over the admin writer database so POST /api/v0/admin/nvd-baseline-trip/close
// invokes coordinator/vulnerability.CloseNVDBaselineTrip against Postgres.
func (s *postgresStore) NVDBaselineTripLatchStore() coordvuln.NVDBaselineTripLatchStore {
	if s.database == nil {
		return nil
	}
	return nvdBaselineTripLatchAdapter{
		store: vulnerabilitystore.NewNVDBaselineTripLatchStore(s.database),
	}
}

type nvdBaselineTripLatchAdapter struct {
	store vulnerabilitystore.NVDBaselineTripLatchStore
}

func (a nvdBaselineTripLatchAdapter) ReadNVDBaselineTripLatch(
	ctx context.Context,
	baselineRunID string,
) (coordvuln.NVDBaselineTripLatch, bool, error) {
	row, found, err := a.store.ReadNVDBaselineTripLatch(ctx, baselineRunID)
	if err != nil || !found {
		return coordvuln.NVDBaselineTripLatch{}, found, err
	}
	return coordvuln.NVDBaselineTripLatch{
		State: coordvuln.NVDBaselineTripState{
			Open:             row.Open,
			ConsecutiveHigh:  row.ConsecutiveHigh,
			Page:             row.Page,
			ReEnableSamples:  row.ReEnableSamples,
			ReEnableEligible: row.ReEnableEligible,
			SoftQuietStreak:  row.SoftQuietStreak,
		},
		SampledAt: row.SampledAt,
		Revision:  row.Revision,
	}, true, nil
}

func (a nvdBaselineTripLatchAdapter) WriteNVDBaselineTripLatch(
	ctx context.Context,
	baselineRunID string,
	next coordvuln.NVDBaselineTripLatch,
	expectedRevision int64,
) (bool, error) {
	return a.store.WriteNVDBaselineTripLatch(ctx, baselineRunID, vulnerabilitystore.NVDBaselineTripLatchRow{
		Open:             next.State.Open,
		ConsecutiveHigh:  next.State.ConsecutiveHigh,
		Page:             next.State.Page,
		ReEnableSamples:  next.State.ReEnableSamples,
		ReEnableEligible: next.State.ReEnableEligible,
		SoftQuietStreak:  next.State.SoftQuietStreak,
		SampledAt:        next.SampledAt,
	}, expectedRevision)
}
