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

	// Multi-scope, multi-pair overlap: two scopes share (account, us-east-1) while
	// each also writes a second region (us-west-2 / eu-west-1), exercising sorted
	// multi-pair advisory lock acquisition against concurrent reconciles on all regions.
	t.Run("multi_scope_shared_pair_sorted_locks", func(t *testing.T) {
		const (
			scopeA  = "aws:111111111111:multi-a:inspector2"
			scopeB  = "aws:111111111111:multi-b:inspector2"
			region2 = "us-west-2"
			region3 = "eu-west-1"
		)
		// ingestion_scopes.active_generation_id is unique across scopes, and the
		// outer test's scope already holds gen-1, so each scope gets its own.
		generationOf := map[string]string{scopeA: "gen-multi-a", scopeB: "gen-multi-b"}
		seedCloudPostureScope(ctx, t, database, scopeA, generationOf[scopeA], generationOf[scopeA], t0)
		seedCloudPostureScope(ctx, t, database, scopeB, generationOf[scopeB], generationOf[scopeB], t0)

		writeMulti := func(scope, regA, regB string, iter int) error {
			obs := t0.Add(time.Duration(iter+100) * time.Second)
			rows := make([]cloudposture.PostureRow, 0, 20)
			for i := 0; i < 10; i++ {
				if i%3 == iter%3 {
					continue
				}
				r1 := exposureLivePostureRow(regA, fmt.Sprintf("i-%s-a-%02d", scope[len(scope)-12:], i), int64(iter+1), obs)
				r1.ScopeID = scope
				r2 := exposureLivePostureRow(regB, fmt.Sprintf("i-%s-b-%02d", scope[len(scope)-12:], i), int64(iter+1), obs)
				r2.ScopeID = scope
				rows = append(rows, r1, r2)
			}
			_, err := store.ReplaceScopeGeneration(ctx, cloudposture.PostureGenerationWrite{
				ScopeID: scope, GenerationID: generationOf[scope], Complete: true,
				FencingToken: int64(iter + 1), HasFencingToken: true, PruneWatermark: obs, Rows: rows,
			})
			return err
		}
		if err := writeMulti(scopeA, exposureLiveRegion, region2, 0); err != nil {
			t.Fatalf("seed scopeA: %v", err)
		}
		if err := writeMulti(scopeB, region3, exposureLiveRegion, 0); err != nil {
			t.Fatalf("seed scopeB: %v", err)
		}

		const multiIters = 30
		var mwg sync.WaitGroup
		merrs := make(chan error, 5*multiIters)
		mwg.Add(5)
		go func() {
			defer mwg.Done()
			for i := 1; i <= multiIters; i++ {
				if err := writeMulti(scopeA, exposureLiveRegion, region2, i); err != nil {
					merrs <- fmt.Errorf("scopeA write %d: %w", i, err)
					return
				}
			}
		}()
		go func() {
			defer mwg.Done()
			for i := 1; i <= multiIters; i++ {
				if err := writeMulti(scopeB, region3, exposureLiveRegion, i); err != nil {
					merrs <- fmt.Errorf("scopeB write %d: %w", i, err)
					return
				}
			}
		}()
		for _, reg := range []string{exposureLiveRegion, region2, region3} {
			reg := reg
			go func() {
				defer mwg.Done()
				for i := 0; i < multiIters; i++ {
					tier := exposurePublicTier
					if i%2 == 1 {
						tier = exposurePrivateTier
					}
					resolve := func(_ context.Context, _ string, keys []cloudposture.ExposureResourceKey) (map[cloudposture.ExposureResourceKey]cloudposture.ResourceExposure, error) {
						out := make(map[cloudposture.ExposureResourceKey]cloudposture.ResourceExposure, len(keys))
						for _, k := range keys {
							out[k] = cloudposture.ResourceExposure{ExposureTier: tier, OpenInternetPorts: []int32{443}}
						}
						return out, nil
					}
					if _, err := store.ReconcileExposure(ctx, exposureLiveAccount, reg, resolve); err != nil {
						merrs <- fmt.Errorf("reconcile %s %d: %w", reg, i, err)
						return
					}
				}
			}()
		}
		mwg.Wait()
		close(merrs)
		for err := range merrs {
			t.Error(err)
		}
	})
}
