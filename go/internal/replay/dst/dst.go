// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package dst

import (
	"errors"
	"fmt"
	"math/rand"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/clock"
)

// ErrInvariant wraps every invariant violation reported by [Run].
var ErrInvariant = errors.New("dst invariant violated")

// ErrNotDrained wraps a drain-phase failure reported by [Run].
var ErrNotDrained = errors.New("dst invariant violated: queue did not drain after faults healed")

// Status mirrors fact_work_items.status values in ReducerLease.tla, plus the
// projector-only superseded terminal status from ProjectorGeneration.tla.
type Status string

// Work-item statuses.
const (
	StatusPending    Status = "pending"
	StatusRetrying   Status = "retrying"
	StatusClaimed    Status = "claimed"
	StatusSucceeded  Status = "succeeded"
	StatusDeadLetter Status = "dead_letter"
	StatusSuperseded Status = "superseded"
)

func (s Status) terminal() bool {
	return s == StatusSucceeded || s == StatusDeadLetter || s == StatusSuperseded
}

// Config controls one simulation run.
type Config struct {
	Workers int
	Steps   int
	Lease   time.Duration
	// BrokenFence is a TEST-ONLY fault hook: when true the model accepts
	// holder writes without the (token, epoch) fence, modelling a broken
	// guard. Defaults to false; never set it outside this package's tests.
	BrokenFence bool
}

// DefaultConfig returns the standard harness configuration.
func DefaultConfig() Config {
	return Config{Workers: 3, Steps: 250, Lease: 10 * time.Second}
}

type item struct {
	id         int
	key        string // conflict key / scope
	generation int
	status     Status
	token      int64
	attempt    int
	claimUntil time.Time
	rowEpoch   int64 // ghost ground truth: epoch of the newest claim
	maxToken   int64
	maxAttempt int
	owed       bool // ghost: reopen debt awaiting a post-reopen claim
}

type worker struct {
	id     int
	alive  bool
	held   int // item index or -1
	wTok   int64
	wEpoch int64
}

type sim struct {
	cfg           Config
	rng           *rand.Rand
	clk           *clock.Simulated
	items         []*item
	workers       []*worker
	epoch         int64 // ghost: total claims
	staleAccepted bool  // ghost: a superseded claim's write was accepted
	activeGen     map[string]int
	maxActiveGen  map[string]int
	trace         []string
}

func newSim(seed int64, cfg Config) *sim {
	if cfg.Workers <= 0 {
		cfg.Workers = 3
	}
	if cfg.Steps <= 0 {
		cfg.Steps = 250
	}
	if cfg.Lease <= 0 {
		cfg.Lease = 10 * time.Second
	}
	s := &sim{
		cfg: cfg, rng: rand.New(rand.NewSource(seed)),
		clk:       clock.NewSimulated(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)),
		activeGen: map[string]int{}, maxActiveGen: map[string]int{},
	}
	spec := []struct {
		key string
		gen int
	}{{"scope-a", 1}, {"scope-a", 2}, {"scope-b", 1}, {"scope-b", 2}}
	for i, sp := range spec {
		s.items = append(s.items, &item{id: i, key: sp.key, generation: sp.gen, status: StatusPending})
	}
	for i := 0; i < cfg.Workers; i++ {
		s.workers = append(s.workers, &worker{id: i, alive: true, held: -1})
	}
	return s
}

func (s *sim) logf(step int, format string, args ...any) {
	s.trace = append(s.trace, fmt.Sprintf("%d %s %s", step, s.clk.Now().Format("15:04:05"), fmt.Sprintf(format, args...)))
	if len(s.trace) > 120 {
		s.trace = s.trace[len(s.trace)-120:]
	}
}

// fenceAccepts mirrors the holder-side SQL fence: claimed, lease unexpired on
// the database clock view, and last_attempt_at = worker token. BrokenFence
// drops the token/epoch comparison (the seeded mutant).
func (s *sim) fenceAccepts(w *worker, it *item) bool {
	if it.status != StatusClaimed || !s.clk.Now().Before(it.claimUntil) {
		return false
	}
	if s.cfg.BrokenFence {
		return true
	}
	return w.wTok == it.token && w.wEpoch == it.rowEpoch
}

// holderWrite is the shared preamble for heartbeat/ack/fail: it reports
// whether the write was accepted and records the ghost stale flag when a
// superseded claim's write slips through (only possible with BrokenFence).
func (s *sim) holderWrite(w *worker, it *item) bool {
	if !s.fenceAccepts(w, it) {
		return false
	}
	if w.wEpoch != it.rowEpoch {
		s.staleAccepted = true
	}
	return true
}

func (s *sim) claimable(it *item) bool {
	if it.status == StatusPending || it.status == StatusRetrying {
		// Conflict-key NOT EXISTS guard: no other live claimed row on the key.
		return s.keyFree(it)
	}
	// Expired claimed row (claimer's app-clock view). The unique live-lease
	// index still applies at commit, so the key must have no other live row.
	return it.status == StatusClaimed && !s.clk.Now().Before(it.claimUntil) && s.keyFree(it)
}

func (s *sim) keyFree(it *item) bool {
	for _, other := range s.items {
		if other.id != it.id && other.key == it.key && other.status == StatusClaimed &&
			s.clk.Now().Before(other.claimUntil) {
			return false
		}
	}
	return true
}

func (s *sim) doClaim(step int, w *worker) {
	if !w.alive || w.held >= 0 {
		return
	}
	order := s.rng.Perm(len(s.items))
	for _, idx := range order {
		it := s.items[idx]
		if !s.claimable(it) {
			continue
		}
		// ClaimCommit: token and attempt strictly increase on every claim.
		s.epoch++
		it.token++
		it.attempt++
		it.rowEpoch = s.epoch
		it.status = StatusClaimed
		it.claimUntil = s.clk.Now().Add(s.cfg.Lease)
		it.owed = false // a claim after the reopen pays the debt
		w.held, w.wTok, w.wEpoch = it.id, it.token, it.rowEpoch
		s.logf(step, "w%d claim item%d tok=%d attempt=%d epoch=%d", w.id, it.id, it.token, it.attempt, it.rowEpoch)
		return
	}
}

func (s *sim) doHeartbeat(step int, w *worker) {
	if !w.alive || w.held < 0 {
		return
	}
	it := s.items[w.held]
	if s.holderWrite(w, it) {
		it.claimUntil = s.clk.Now().Add(s.cfg.Lease)
		s.logf(step, "w%d heartbeat item%d ok", w.id, it.id)
	} else {
		s.logf(step, "w%d heartbeat item%d refused (stale/expired)", w.id, it.id)
		w.held = -1 // the worker learns its lease is gone
	}
}

func (s *sim) doAck(step int, w *worker) {
	if !w.alive || w.held < 0 {
		return
	}
	it := s.items[w.held]
	if !s.holderWrite(w, it) {
		s.logf(step, "w%d ack item%d refused (stale/expired)", w.id, it.id)
		w.held = -1
		return
	}
	// ProjectorGeneration Ack: activate unless a newer generation is active,
	// in which case this generation is superseded and never activates.
	if it.generation < s.activeGen[it.key] {
		it.status = StatusSuperseded
	} else {
		it.status = StatusSucceeded
		s.activeGen[it.key] = it.generation
	}
	s.logf(step, "w%d ack item%d -> %s", w.id, it.id, it.status)
	w.held = -1
}

func (s *sim) doFail(step int, w *worker) {
	if !w.alive || w.held < 0 {
		return
	}
	it := s.items[w.held]
	if !s.holderWrite(w, it) {
		s.logf(step, "w%d fail item%d refused (stale/expired)", w.id, it.id)
		w.held = -1
		return
	}
	if it.attempt >= 8 {
		it.status = StatusDeadLetter
	} else {
		it.status = StatusRetrying
	}
	s.logf(step, "w%d fail item%d -> %s", w.id, it.id, it.status)
	w.held = -1
}

func (s *sim) step(step int) {
	w := s.workers[s.rng.Intn(len(s.workers))]
	switch r := s.rng.Intn(100); {
	case r < 30:
		s.doClaim(step, w)
	case r < 45:
		s.doHeartbeat(step, w)
	case r < 65:
		s.doAck(step, w)
	case r < 75:
		s.doFail(step, w)
	case r < 80: // crash: worker forgets its hold; lease lingers until expiry
		w.alive, w.held = false, -1
		s.logf(step, "w%d crash", w.id)
	case r < 85: // respawn
		w.alive = true
		s.logf(step, "w%d respawn", w.id)
	case r < 90: // duplicate enqueue of an existing (key, generation): deduped
		it := s.items[s.rng.Intn(len(s.items))]
		s.logf(step, "duplicate-enqueue item%d deduped (status=%s)", it.id, it.status)
	case r < 95: // replay / reproject: terminal -> pending, attempt preserved
		it := s.items[s.rng.Intn(len(s.items))]
		if it.status == StatusSucceeded || it.status == StatusDeadLetter {
			it.status, it.owed = StatusPending, true
			// attempt_count and token are never lowered by a reopen.
			s.logf(step, "reopen item%d -> pending (attempt=%d preserved)", it.id, it.attempt)
		}
	default:
		d := time.Duration(1+s.rng.Intn(20)) * time.Second
		s.clk.Advance(d)
		s.logf(step, "clock advance %s", d)
	}
}

// checkInvariants verifies the four core invariants after every step.
func (s *sim) checkInvariants() error {
	liveByKey := map[string]int{}
	liveHolders := map[int]int{}
	for _, it := range s.items {
		if it.token < it.maxToken || it.attempt < it.maxAttempt {
			return fmt.Errorf("item%d token/attempt decreased (tok %d<%d or attempt %d<%d): %w",
				it.id, it.token, it.maxToken, it.attempt, it.maxAttempt, ErrInvariant)
		}
		it.maxToken, it.maxAttempt = it.token, it.attempt
		if it.owed && it.status == StatusSucceeded {
			return fmt.Errorf("item%d owing a reopen is succeeded: %w", it.id, ErrInvariant)
		}
		if it.status == StatusClaimed && s.clk.Now().Before(it.claimUntil) {
			liveByKey[it.key]++
			if liveByKey[it.key] > 1 {
				return fmt.Errorf("double live lease on conflict key %s: %w", it.key, ErrInvariant)
			}
		}
	}
	for _, w := range s.workers {
		if w.held >= 0 && w.wEpoch == s.items[w.held].rowEpoch &&
			s.items[w.held].status == StatusClaimed && s.clk.Now().Before(s.items[w.held].claimUntil) {
			liveHolders[w.held]++
			if liveHolders[w.held] > 1 {
				return fmt.Errorf("item%d has two live holders: %w", w.held, ErrInvariant)
			}
		}
	}
	for key, gen := range s.activeGen {
		if gen < s.maxActiveGen[key] {
			return fmt.Errorf("scope %s active generation moved backward %d<%d: %w", key, gen, s.maxActiveGen[key], ErrInvariant)
		}
		s.maxActiveGen[key] = gen
	}
	if s.staleAccepted {
		return fmt.Errorf("stale write accepted from a superseded claim: %w", ErrInvariant)
	}
	return nil
}

// drain heals all faults and drives every item to a terminal status.
func (s *sim) drain() error {
	for _, w := range s.workers {
		w.alive = true
	}
	for round := 0; round < 2000; round++ {
		done := true
		for _, it := range s.items {
			if !it.status.terminal() {
				done = false
			}
		}
		if done {
			return s.checkInvariants()
		}
		// Expire any lingering leases, then claim+ack one item per round.
		s.clk.Advance(s.cfg.Lease + time.Second)
		for _, w := range s.workers {
			if w.held >= 0 {
				s.doAck(1_000_000+round, w)
			}
		}
		for _, w := range s.workers {
			s.doClaim(1_000_000+round, w)
			if w.held >= 0 {
				s.doAck(1_000_000+round, w)
			}
		}
		if err := s.checkInvariants(); err != nil {
			return err
		}
	}
	return ErrNotDrained
}

func (s *sim) run(seed int64) error {
	for step := 0; step < s.cfg.Steps; step++ {
		s.step(step)
		if err := s.checkInvariants(); err != nil {
			return s.failure(seed, step, err)
		}
	}
	if err := s.drain(); err != nil {
		return s.failure(seed, s.cfg.Steps, err)
	}
	return nil
}

func (s *sim) failure(seed int64, step int, err error) error {
	tail := s.trace
	if len(tail) > 40 {
		tail = tail[len(tail)-40:]
	}
	return fmt.Errorf("seed=%d step=%d: %w\nreplay: go test ./internal/replay/dst/... -run TestDSTSeedReplay -dst.seed=%d\ntrace (last %d):\n%s",
		seed, step, err, seed, len(tail), strings.Join(tail, "\n"))
}

// Run executes one deterministic simulation for seed and returns a wrapped
// [ErrInvariant] (with seed and compact trace) on any invariant violation.
func Run(seed int64, cfg Config) error {
	return newSim(seed, cfg).run(seed)
}

// RunTrace executes one simulation and returns its compact transition trace,
// including a final error line when the run fails.
func RunTrace(seed int64, cfg Config) []string {
	s := newSim(seed, cfg)
	if err := s.run(seed); err != nil {
		return append(append([]string{}, s.trace...), "ERROR: "+firstLine(err.Error()))
	}
	return s.trace
}

func firstLine(v string) string {
	if i := strings.IndexByte(v, '\n'); i >= 0 {
		return v[:i]
	}
	return v
}
