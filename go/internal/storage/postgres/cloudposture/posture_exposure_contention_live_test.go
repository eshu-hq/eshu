// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudposture_test

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudposture"
)

// TestPostureExposureReconcileLiveNoDeadlockAgainstPostureWrites runs complete
// posture writes (conflict updates plus prune deletes) against exposure
// reconciles on the same rows. The posture write locks conflict rows in input
// order and then prune rows in scan order, while the reconcile locks changed
// rows in primary-key order; without a shared lock those can cycle into a
// 40P01 deadlock. Both sides must finish every iteration without error.
func TestPostureExposureReconcileLiveNoDeadlockAgainstPostureWrites(t *testing.T) {
	ctx, database := openCloudPostureProofDB(t)
	store := cloudposture.NewPostureStore(postgres.SQLDB{DB: database})
	t0 := time.Date(2026, 12, 11, 13, 0, 0, 0, time.UTC)
	seedCloudPostureScope(ctx, t, database, exposureLiveScope, "gen-1", "gen-1", t0)

	const rowCount = 120
	ids := make([]string, rowCount)
	for i := range ids {
		ids[i] = fmt.Sprintf("i-%017x", i)
	}
	writePass := func(iter int) error {
		rows := make([]cloudposture.PostureRow, 0, rowCount)
		observed := t0.Add(time.Duration(iter) * time.Second)
		for i, id := range ids {
			if i%4 == iter%4 { // a rotating quarter is absent and gets pruned
				continue
			}
			rows = append(rows, exposureLivePostureRow(exposureLiveRegion, id, int64(iter+1), observed))
		}
		_, err := store.ReplaceScopeGeneration(ctx, cloudposture.PostureGenerationWrite{
			ScopeID: exposureLiveScope, GenerationID: "gen-1", Complete: true,
			FencingToken: int64(iter + 1), HasFencingToken: true, PruneWatermark: observed, Rows: rows,
		})
		return err
	}
	if err := writePass(0); err != nil {
		t.Fatalf("seed write: %v", err)
	}

	const iterations = 60
	var wg sync.WaitGroup
	errs := make(chan error, 2*iterations)
	wg.Add(2)
	go func() {
		defer wg.Done()
		for iter := 1; iter <= iterations; iter++ {
			if err := writePass(iter); err != nil {
				errs <- fmt.Errorf("posture write %d: %w", iter, err)
				return
			}
		}
	}()
	go func() {
		defer wg.Done()
		for iter := 0; iter < iterations; iter++ {
			tier := exposurePublicTier
			if iter%2 == 1 {
				tier = exposurePrivateTier
			}
			resolve := func(_ context.Context, _ string, keys []cloudposture.ExposureResourceKey) (map[cloudposture.ExposureResourceKey]cloudposture.ResourceExposure, error) {
				out := make(map[cloudposture.ExposureResourceKey]cloudposture.ResourceExposure, len(keys))
				for _, k := range keys {
					out[k] = cloudposture.ResourceExposure{ExposureTier: tier, OpenInternetPorts: []int32{443}}
				}
				return out, nil
			}
			if _, err := store.ReconcileExposure(ctx, exposureLiveAccount, exposureLiveRegion, resolve); err != nil {
				errs <- fmt.Errorf("reconcile %d: %w", iter, err)
				return
			}
		}
	}()
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}
