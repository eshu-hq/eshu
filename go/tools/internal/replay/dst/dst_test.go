// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package dst

import (
	"errors"
	"flag"
	"strings"
	"testing"
)

// dstSeed replays a single seed deterministically:
//
//	go test ./internal/replay/dst/... -run TestDSTSeedReplay -dst.seed=42
//
// Seed 0 is replayable too: [dstSeedSet] distinguishes "-dst.seed=0 was
// passed" from the flag's unset default.
var dstSeed = flag.Int64("dst.seed", 0, "replay a single DST seed, 0 included (unset = run the seed sweep)")

func dstSeedSet() bool {
	found := false
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "dst.seed" {
			found = true
		}
	})
	return found
}

func TestDSTSeedSweep(t *testing.T) {
	if dstSeedSet() {
		t.Skipf("dst.seed=%d set; use TestDSTSeedReplay", *dstSeed)
	}
	for seed := int64(1); seed <= 200; seed++ {
		if err := Run(seed, DefaultConfig()); err != nil {
			t.Fatalf("seed %d failed: %v", seed, err)
		}
	}
}

func TestDSTSeedReplay(t *testing.T) {
	seed := *dstSeed
	if !dstSeedSet() {
		seed = 42
	}
	if err := Run(seed, DefaultConfig()); err != nil {
		t.Fatalf("seed %d failed: %v", seed, err)
	}
	// Determinism: same seed, same outcome and trace.
	first := RunTrace(seed, DefaultConfig())
	second := RunTrace(seed, DefaultConfig())
	if strings.Join(first, "\n") != strings.Join(second, "\n") {
		t.Fatal("same seed produced different traces")
	}
}

func TestDSTBrokenGuardCaughtDeterministically(t *testing.T) {
	cfg := DefaultConfig()
	cfg.brokenFence = true // test-only fault hook: stale holder writes accepted
	// Search a small deterministic seed range; the broken guard must be
	// caught as a stale-write invariant violation, and the same seed must
	// reproduce it.
	var caughtSeed int64
	for seed := int64(1); seed <= 50 && caughtSeed == 0; seed++ {
		err := Run(seed, cfg)
		if err == nil {
			continue
		}
		if !errors.Is(err, ErrInvariant) {
			t.Fatalf("seed %d: error does not wrap ErrInvariant: %v", seed, err)
		}
		if !strings.Contains(err.Error(), "stale write accepted") {
			t.Fatalf("seed %d: error is not the stale-write violation: %v", seed, err)
		}
		caughtSeed = seed
	}
	if caughtSeed == 0 {
		t.Fatal("broken fence guard was not caught in seeds 1..50")
	}
	if err := Run(caughtSeed, cfg); err == nil {
		t.Fatalf("seed %d: broken guard not reproduced deterministically", caughtSeed)
	}
	if err := Run(caughtSeed, DefaultConfig()); err != nil {
		t.Fatalf("seed %d: correct guard must pass, got %v", caughtSeed, err)
	}
	t.Logf("broken guard caught at seed %d", caughtSeed)
}
