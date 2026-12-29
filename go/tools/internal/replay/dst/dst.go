// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package dst

import (
	"errors"
	"fmt"
	"math/rand"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/contract/clock"
)

// ErrInvariant wraps every invariant violation reported by [Run].
var ErrInvariant = errors.New("dst invariant violated")

// ErrNotDrained is the drain-phase failure reported by [Run]; it wraps
// [ErrInvariant] so errors.Is(err, ErrInvariant) holds for it too.
var ErrNotDrained = fmt.Errorf("dst queue did not drain after faults healed: %w", ErrInvariant)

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
	// brokenFence is a TEST-ONLY fault hook: when true the model accepts
	// holder writes without the (token, epoch) fence, modelling a broken
	// guard. Unexported, so only this package's tests can set it.
	brokenFence bool
	// tokenNotAdvanced / attemptNotAdvanced are TEST-ONLY mutant hooks
	// mirroring specs/formal/mutants/MutantReducerTokenNotAdvanced.tla:
	// a claim that does not advance the token (or attempt_count) by one.
	tokenNotAdvanced   bool
	attemptNotAdvanced bool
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
	claims     int   // ghost ground truth: claims ever made on this row
	maxToken   int64
	maxAttempt int
	owed       bool // ghost: reopen debt awaiting a post-reopen claim
}

type worker struct {
	id     int
	alive  bool
	heldID int // held item id, or -1 when empty-handed (never a slice
	// index: resolve via byID so row removal, reorder, or
	// non-contiguous ids can never redirect a holder)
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
		// #nosec G404 -- deterministic seeded simulation replay: the seed is the
		// point (reproducible interleavings for the same seed), not cryptographic.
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
		s.workers = append(s.workers, &worker{id: i, alive: true, heldID: -1})
	}
	return s
}

// byID resolves a held item id to its row. Rows are never removed today,
// so this is the identity mapping; the lookup (not an index) is what keeps
// a future removal/reorder from silently redirecting a holder. A nil
// result means the row is gone: callers treat it as a lost lease.
func (s *sim) byID(id int) *item {
	for _, it := range s.items {
		if it.id == id {
			return it
		}
	}
	return nil
}

func (s *sim) logf(step int, format string, args ...any) {
	s.trace = append(s.trace, fmt.Sprintf("%d %s %s", step, s.clk.Now().Format("15:04:05"), fmt.Sprintf(format, args...)))
	if len(s.trace) > 120 {
		s.trace = s.trace[len(s.trace)-120:]
	}
}

// fenceAccepts mirrors the holder-side SQL fence: claimed, lease unexpired on
// the database clock view, and last_attempt_at = worker token. brokenFence
// drops the token/epoch comparison (the seeded mutant).
func (s *sim) fenceAccepts(w *worker, it *item) bool {
	if it.status != StatusClaimed || !s.clk.Now().Before(it.claimUntil) {
		return false
	}
	if s.cfg.brokenFence {
		return true
	}
	return w.wTok == it.token && w.wEpoch == it.rowEpoch
}

// holderWrite is the shared preamble for heartbeat/ack/fail: it reports
// whether the write was accepted and records the ghost stale flag when a
// superseded claim's write slips through (only possible with brokenFence).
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
	if !w.alive || w.heldID >= 0 {
		return
	}
	order := s.rng.Perm(len(s.items))
	for _, idx := range order {
		it := s.items[idx]
		if !s.claimable(it) {
			continue
		}
		// ClaimCommit: token and attempt each advance by exactly one on
		// every claim (the ghost claims count is ground truth; the
		// tokenNotAdvanced/attemptNotAdvanced mutants break this).
		s.epoch++
		it.claims++
		if !s.cfg.tokenNotAdvanced {
			it.token++
		}
		if !s.cfg.attemptNotAdvanced {
			it.attempt++
		}
		it.rowEpoch = s.epoch
		it.status = StatusClaimed
		it.claimUntil = s.clk.Now().Add(s.cfg.Lease)
		it.owed = false // a claim after the reopen pays the debt
		w.heldID, w.wTok, w.wEpoch = it.id, it.token, it.rowEpoch
		s.logf(step, "w%d claim item%d tok=%d attempt=%d epoch=%d", w.id, it.id, it.token, it.attempt, it.rowEpoch)
		return
	}
}

func (s *sim) doHeartbeat(step int, w *worker) {
	if !w.alive || w.heldID < 0 {
		return
	}
	it := s.byID(w.heldID)
	if it == nil {
		s.logf(step, "w%d heartbeat item%d refused (row gone)", w.id, w.heldID)
		w.heldID = -1 // the worker learns its lease is gone
		return
	}
	if s.holderWrite(w, it) {
		it.claimUntil = s.clk.Now().Add(s.cfg.Lease)
		s.logf(step, "w%d heartbeat item%d ok", w.id, it.id)
	} else {
		s.logf(step, "w%d heartbeat item%d refused (stale/expired)", w.id, it.id)
		w.heldID = -1 // the worker learns its lease is gone
	}
}

func (s *sim) doAck(step int, w *worker) {
	if !w.alive || w.heldID < 0 {
		return
	}
	it := s.byID(w.heldID)
	if it == nil {
		s.logf(step, "w%d ack item%d refused (row gone)", w.id, w.heldID)
		w.heldID = -1
		return
	}
	if !s.holderWrite(w, it) {
		s.logf(step, "w%d ack item%d refused (stale/expired)", w.id, it.id)
		w.heldID = -1
		return
	}
	// Flagged-ACK trigger (NoLostReopen): a replay flagged this row while it
	// was claimed, so the ack must not succeed it — the row returns to
	// pending, still owed, until a post-reopen claim pays the debt.
	if it.owed {
		it.status = StatusPending
		s.logf(step, "w%d ack item%d -> pending (reopen owed)", w.id, it.id)
		w.heldID = -1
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
	w.heldID = -1
}

func (s *sim) doFail(step int, w *worker) {
	if !w.alive || w.heldID < 0 {
		return
	}
	it := s.byID(w.heldID)
	if it == nil {
		s.logf(step, "w%d fail item%d refused (row gone)", w.id, w.heldID)
		w.heldID = -1
		return
	}
	if !s.holderWrite(w, it) {
		s.logf(step, "w%d fail item%d refused (stale/expired)", w.id, it.id)
		w.heldID = -1
		return
	}
	if it.attempt >= 8 {
		// ReducerLease.tla Fail: dead-letter also clears owed (owed'=FALSE);
		// the retrying branch (Retry) keeps owed.
		it.status = StatusDeadLetter
		it.owed = false
	} else {
		it.status = StatusRetrying
	}
	s.logf(step, "w%d fail item%d -> %s", w.id, it.id, it.status)
	w.heldID = -1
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
		w.alive, w.heldID = false, -1
		s.logf(step, "w%d crash", w.id)
	case r < 85: // respawn
		w.alive = true
		s.logf(step, "w%d respawn", w.id)
	case r < 90: // enqueue a (key, generation): insert-or-dedup (gen 3 is new)
		key := []string{"scope-a", "scope-b"}[s.rng.Intn(2)]
		s.enqueue(step, key, 1+s.rng.Intn(3))
	case r < 95: // replay / reproject any row; see doReopen
		s.doReopen(step, s.items[s.rng.Intn(len(s.items))])
	default:
		d := time.Duration(1+s.rng.Intn(20)) * time.Second
		s.clk.Advance(d)
		s.logf(step, "clock advance %s", d)
	}
}

// drain heals all faults and drives every item to a terminal status,
// checking invariants after each individual claim and ack.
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
		step := 1_000_000 + round
		// Ack held rows BEFORE advancing the clock, while their leases may
		// still be live (a flagged row goes back to pending here).
		for _, w := range s.workers {
			if w.heldID >= 0 {
				s.doAck(step, w)
				if err := s.checkInvariants(); err != nil {
					return err
				}
			}
		}
		// Expire lingering (crashed-holder) leases, then claim+ack.
		s.clk.Advance(s.cfg.Lease + time.Second)
		for _, w := range s.workers {
			s.doClaim(step, w)
			if err := s.checkInvariants(); err != nil {
				return err
			}
			if w.heldID >= 0 {
				s.doAck(step, w)
				if err := s.checkInvariants(); err != nil {
					return err
				}
			}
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
