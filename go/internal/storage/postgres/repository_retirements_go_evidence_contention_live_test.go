// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11357 real PostgreSQL 18 40-round concurrency proof interleaving repository retirement and ProjectorQueue.Fail with concurrent successor Ack and in-flight shared Go-scope lock holders: zero 40P01 deadlocks and zero lost holder reopens
//eshu:readiness:env ESHU_POSTGRES_DISPOSABLE ESHU_POSTGRES_DSN

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/projector"
	"github.com/eshu-hq/eshu/go/internal/projector/failure"
	projectorruntime "github.com/eshu-hq/eshu/go/internal/projector/runtime"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/coordination"
	projectorqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/projector"
	retirementstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/retirement/store"
	supplywinners "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/winners"
)

// TestGoEvidenceRetirementAndFail40RoundContentionLive proves AC3: 40 rounds
// interleaving repository retirement (even rounds) and ProjectorQueue.Fail
// (odd rounds) against both a concurrent successor Ack and an in-flight
// supply-chain impact pass holding the shared Go-scope advisory lock. Zero
// 40P01 deadlocks and zero lost holder reopens across all 40 rounds.
func TestGoEvidenceRetirementAndFail40RoundContentionLive(t *testing.T) {
	c := newGoEvidenceConvergence(t)
	plainWriter := c.handler.Writer
	fencer := wiredGoRetirementFencer(c.db)
	queue := wiredGoProjectorQueue(c.db, goFence11357LeaseOwner)

	const rounds = 40
	for round := range rounds {
		c.handler.Writer = plainWriter
		seed := seedGoEvidenceChain(c, fmt.Sprintf("11358%02d", round), 1)
		c.drain()
		settleSupplyChainImpactSupports(t, c.ctx, c.db)
		addHolderSecondAdvisory(c, seed, fmt.Sprintf("11358%02d", round))
		c.rerun(seed.holder)

		repoID := strings.TrimPrefix(seed.goScopes[0], "go-reachability://")
		isRetirement := round%2 == 0
		var gitScope string
		var failWork projector.ScopeGenerationWork
		if isRetirement {
			gitScope = seedRepoForGoRetirement(t, c.ctx, c.db, repoID)
		} else {
			failWork = seedClaimedGoProjectorWork(t, c.ctx, c.db,
				fmt.Sprintf("refinalize_%s_%s", seed.goScopes[0], seed.generations[0]),
				seed.goScopes[0], seed.generations[0], goFence11357LeaseOwner, 1)
		}
		succWork := seedPendingGoSuccessorWork(t, c.ctx, c.db,
			seed.goScopes[0], fmt.Sprintf("%s/succ-%d", seed.goScopes[0], round), goFence11357LeaseOwner)

		var (
			wg       sync.WaitGroup
			actorErr error
			ackErr   error
			passErr  error
			launched sync.Once
		)
		launchActors := func() {
			launched.Do(func() {
				wg.Add(2)
				go func() {
					defer wg.Done()
					for attempt := range 20 {
						err := queue.Ack(c.ctx, succWork, projectorruntime.Result{})
						if err == nil || errors.Is(err, failure.ErrWorkSuperseded) || errors.Is(err, projectorqueue.ErrProjectorClaimRejected) {
							return
						}
						if isDeadlockErr(err) {
							ackErr = err
							return
						}
						if errors.Is(err, failure.ErrWorkAckDeferred) || coordination.IsLockNotAvailable(err) {
							time.Sleep(time.Duration(attempt+1) * 10 * time.Millisecond)
							continue
						}
						ackErr = err
						return
					}
				}()
				go func() {
					defer wg.Done()
					if isRetirement {
						req := retirementstore.FenceRequest{
							Retirements:        []retirementstore.FenceRetirement{{RetirementID: fmt.Sprintf("rr_11357_r%02d", round), RepoID: repoID, ScopeID: gitScope}},
							ReasonCode:         retirementstore.RetirementReasonOperatorRetired,
							ActorClass:         "operator",
							IdempotencyKeyHash: fmt.Sprintf("key-11357-r%02d", round),
						}
						_, err := fencer.FenceRepository(c.ctx, req)
						actorErr = err
						return
					}
					for attempt := range 20 {
						err := queue.Fail(c.ctx, failWork, errors.New("concurrent terminal failure"))
						if err == nil {
							return
						}
						if isDeadlockErr(err) {
							actorErr = err
							return
						}
						if coordination.IsLockNotAvailable(err) {
							time.Sleep(time.Duration(attempt+1) * 10 * time.Millisecond)
							continue
						}
						actorErr = err
						return
					}
					actorErr = fmt.Errorf("fail never converged in 20 attempts")
				}()
			})
		}

		beginner := recheckHookBeginner{inner: supplywinners.SupplyChainImpactBeginner{Beginner: postgres.SQLDB{DB: c.db}}}
		switch round % 3 {
		case 0:
			beginner.beforeLock = func(context.Context) { launchActors(); wg.Wait() }
		case 1:
			beginner.beforeLock = func(context.Context) { launchActors() }
		default:
			beginner.hook = func(ctx context.Context) { launchActors(); time.Sleep(25 * time.Millisecond) }
		}
		c.handler.Writer = hookingWriter{
			inner: supplychaincore.PostgresSupplyChainImpactWriter{DB: beginner},
			after: func(write supplychaincore.SupplyChainImpactWrite, err error) {
				if write.ScopeID == seed.holder && err != nil {
					passErr = err
				}
			},
		}

		c.drain()
		launchActors()
		wg.Wait()
		c.handler.Writer = plainWriter
		c.drain()

		if isDeadlockErr(actorErr) || isDeadlockErr(ackErr) || isDeadlockErr(passErr) {
			t.Fatalf("round %d deadlock (40P01): actor=%v ack=%v pass=%v", round, actorErr, ackErr, passErr)
		}
		if actorErr != nil {
			t.Fatalf("round %d actor error (retirement=%v): %v", round, isRetirement, actorErr)
		}
		if ackErr != nil {
			t.Fatalf("round %d ack error: %v", round, ackErr)
		}
		if passErr != nil {
			var changed *supplychaincore.SupplyChainImpactGoEvidenceChangedError
			if !errors.As(passErr, &changed) {
				t.Fatalf("round %d pass error = %v, want nil or SupplyChainImpactGoEvidenceChangedError", round, passErr)
			}
		}
		ptr := readScopeActiveGen(t, c.ctx, c.db, seed.goScopes[0])
		if isRetirement && ptr.Valid {
			t.Fatalf("round %d retired go scope still active: %q", round, ptr.String)
		}
		if !ptr.Valid && holderSupportVerdictNotCalled(c, seed.holder) {
			t.Fatalf("round %d (retirement=%v): holder still carries stale not_called verdict with NULL go pointer", round, isRetirement)
		}
	}
}
