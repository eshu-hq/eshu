// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package winners_test

import (
	"context"
	"sync"
	"testing"
	"time"

	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	intentsstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/intents"
	supplywinners "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/winners"
)

// Contract proofs for #11117 A on live Postgres: two maintainers sharing one
// database, the real lease store and the real resweep lock.

// countingWinners wraps the store as every maintainer port and counts the
// fulls that committed and the keyed ticks that ran.
type countingWinners struct {
	store       supplywinners.SupplyChainImpactWinnersStore
	mu          sync.Mutex
	fullCommits int
	keyedTicks  int
}

func (c *countingWinners) countFull(r supplychaincore.SupplyChainImpactWinnersResweep, err error) (supplychaincore.SupplyChainImpactWinnersResweep, error) {
	if err == nil && !r.Skipped {
		c.mu.Lock()
		c.fullCommits++
		c.mu.Unlock()
	}
	return r, err
}

func (c *countingWinners) ResweepWinners(ctx context.Context) (supplychaincore.SupplyChainImpactWinnersResweep, error) {
	return c.countFull(c.store.ResweepWinners(ctx))
}

func (c *countingWinners) ResweepWinnersUnlessCurrent(ctx context.Context) (supplychaincore.SupplyChainImpactWinnersResweep, error) {
	return c.countFull(c.store.ResweepWinnersUnlessCurrent(ctx))
}

func (c *countingWinners) ResweepWinnersUnlessNewer(ctx context.Context) (supplychaincore.SupplyChainImpactWinnersResweep, error) {
	return c.countFull(c.store.ResweepWinnersUnlessNewer(ctx))
}

func (c *countingWinners) ResweepWinnersKeyed(ctx context.Context) (supplychaincore.SupplyChainImpactWinnersResweep, error) {
	r, err := c.store.ResweepWinnersKeyed(ctx)
	if err == nil && !r.Skipped {
		c.mu.Lock()
		c.keyedTicks++
		c.mu.Unlock()
	}
	return r, err
}

func (c *countingWinners) WinnersContract(ctx context.Context) (supplychaincore.SupplyChainImpactWinnersContract, error) {
	return c.store.WinnersContract(ctx)
}

func (c *countingWinners) counts() (fulls, keyed int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.fullCommits, c.keyedTicks
}

// TestSupplyChainImpactWinnersResweepContractRunsOneFullAcrossMaintainersLive
// proves a contract that is missing, NULL or lower runs exactly one full
// across two concurrent maintainers, records the binary's contract, and then
// both maintainers run keyed ticks.
func TestSupplyChainImpactWinnersResweepContractRunsOneFullAcrossMaintainersLive(t *testing.T) {
	for _, tc := range []struct {
		name string
		seed string
	}{
		{"no watermark row", ""},
		{"null contract version", `INSERT INTO supply_chain_impact_winners_materialization (singleton, materialized_at) VALUES (1, clock_timestamp() - interval '1 hour')`},
		{"lower contract version", `INSERT INTO supply_chain_impact_winners_materialization (singleton, materialized_at, contract_version, contract_hash) VALUES (1, clock_timestamp() - interval '1 hour', 0, 'older')`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newKeyedHarness(t, "#11117 one full across maintainers proof")
			h.seedScope("vuln-intel://11117/contract", "vuln-intel://11117/contract/g1")
			h.write("vuln-intel://11117/contract", "vuln-intel://11117/contract/g1", chunkedFindings("contract", 4, 2, 0)...)
			if tc.seed != "" {
				h.exec(tc.seed)
			}
			// The guarded full runs as the bounded sweep, which writes
			// nothing while the supports gate is closed (#11119). The
			// marker completes before every seeded watermark, so the
			// supports-ready full is never owed and the only full is the
			// contract full.
			openWinnersSupportsGateLive(t, h.ctx, h.db, time.Now().Add(-2*time.Hour))
			winners := &countingWinners{store: h.store}
			leases := intentsstore.NewSharedIntentStore(postgres.SQLDB{DB: h.db})
			maintainer := func(owner string) supplychaincore.SupplyChainImpactWinnersMaintainer {
				return supplychaincore.SupplyChainImpactWinnersMaintainer{
					// The production wiring reads the supports gate on
					// every tick (cmd/reducer/main.go), so the loop runs
					// the same gate, contract and keyed routes.
					SupportsGate: h.store,
					Rebuilder:    winners, KeyedRebuilder: winners, Contract: winners,
					LeaseManager: leases, LeaseOwner: owner, Interval: 20 * time.Millisecond,
				}
			}
			ctx, cancel := context.WithCancel(h.ctx)
			var wg sync.WaitGroup
			for _, owner := range []string{"winners-11117-a", "winners-11117-b"} {
				wg.Add(1)
				go func() {
					defer wg.Done()
					if err := maintainer(owner).Run(ctx); err != nil {
						t.Errorf("maintainer %s: %v", owner, err)
					}
				}()
			}
			deadline := time.After(90 * time.Second)
			for {
				if _, keyed := winners.counts(); keyed >= 6 {
					break
				}
				select {
				case <-deadline:
					cancel()
					wg.Wait()
					fulls, keyed := winners.counts()
					t.Fatalf("after 90s: fulls %d, keyed ticks %d; want keyed ticks after one full", fulls, keyed)
				case <-time.After(20 * time.Millisecond):
				}
			}
			cancel()
			wg.Wait()
			if fulls, _ := winners.counts(); fulls != 1 {
				t.Fatalf("committed fulls across both maintainers = %d, want exactly 1", fulls)
			}
			got, err := h.store.WinnersContract(h.ctx)
			if err != nil {
				t.Fatalf("read contract: %v", err)
			}
			if !got.Present || !got.HasVersion || got.StoredVersion != got.BinaryVersion || got.StoredHash != got.BinaryHash {
				t.Fatalf("stored contract = %+v, want the binary's version and hash", got)
			}
			// A tick cancelled mid-flight rolls back asynchronously
			// (database/sql), so its resweep lock can outlive Run by a moment.
			awaitWinnersResweepLockFree(h)
			h.assertParity("after the single full and keyed ticks")
		})
	}
}

// awaitWinnersResweepLockFree waits up to 10 s until no session in this
// database holds the two-key resweep advisory lock.
func awaitWinnersResweepLockFree(h *keyedHarness) {
	h.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		n := h.count(`SELECT count(*) FROM pg_locks
WHERE locktype = 'advisory' AND objsubid = 2
  AND database = (SELECT oid FROM pg_database WHERE datname = current_database())
  AND classid::bigint = (hashtext('supply_chain_impact_winners')::bigint & 4294967295)
  AND objid::bigint = (hashtext('resweep')::bigint & 4294967295)`)
		if n == 0 {
			return
		}
		if time.Now().After(deadline) {
			h.t.Fatalf("resweep advisory lock still held %d time(s) after 10s", n)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
