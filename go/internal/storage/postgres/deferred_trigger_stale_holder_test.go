// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"time"

	"github.com/eshu-hq/eshu/go/internal/coordinator/aws/freshness"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	awsfreshnessstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/freshness/aws"
)

const (
	// staleProbeEvery is how often a stale holder looks for the re-claim of
	// its abandoned rows. A re-claim by a healthy claimant holds the row for
	// a few milliseconds, so the probe is a single indexed read.
	staleProbeEvery = 2 * time.Millisecond
	// staleReclaimWait bounds how long a stale holder waits for a re-claim
	// before recording its rows as skipped.
	staleReclaimWait = 5 * time.Second
	// minStaleFired is the least number of rows whose stale handoff, deferral,
	// and failure writes must have run against a live re-claim. Below it the
	// negative assertion (no fenced write took effect) would be vacuous.
	minStaleFired = 5
)

// staleKinds names the three fenced completion writes a stale holder fires,
// in the order contentionHarness.staleFired counts them.
var staleKinds = [...]string{"handoff", "defer", "fail"}

// staleHolder is the claimant that abandoned a batch and comes back after the
// reaper took it. A fenced write from a holder whose claim merely ended is a
// no-op because the row is no longer 'claimed', fence or no fence; the fence
// only matters while a LATER owner holds the row. So the holder fires its
// handoff, deferral, and failure writes (with the stale tokens and sentinel
// timestamps) only against a row that is claimed right now under a higher
// fencing token, and only while it holds that row's lock: the probe locks
// the matching rows FOR UPDATE SKIP LOCKED in a transaction, runs the three
// writes through the production store inside it, and commits. The new owner
// cannot complete or lose the row between the check and the writes, so a
// missing claim_fencing_token predicate in any of the three statements
// changes the row and the audit replay names the sentinel. Rows whose
// re-claim is never caught within staleReclaimWait, or the proof's shutdown,
// are counted as skipped, not as proven.
func (h *contentionHarness) staleHolder(ctx context.Context, claims []freshness.StoredTrigger) {
	defer h.staleProbes.Done()
	pending := claims
	wait := time.NewTimer(staleReclaimWait)
	defer wait.Stop()
	last := false
	for len(pending) > 0 && ctx.Err() == nil {
		pending = h.fireStaleWrites(ctx, pending)
		if last || len(pending) == 0 {
			break
		}
		select {
		case <-h.staleStop:
			last = true
		case <-wait.C:
			last = true
		case <-time.After(staleProbeEvery):
		}
	}
	h.staleSkipped.Add(int64(len(pending)))
}

// fireStaleWrites runs the stale writes for every pending claim whose row is
// claimed under a higher fencing token at this moment, and returns the claims
// it did not fire.
func (h *contentionHarness) fireStaleWrites(ctx context.Context, pending []freshness.StoredTrigger) []freshness.StoredTrigger {
	ids, tokens := make(array.StringArray, len(pending)), make(array.StringArray, len(pending))
	for i, claim := range pending {
		ids[i], tokens[i] = claim.TriggerID, strconv.FormatInt(claim.ClaimFencingToken, 10)
	}
	const reclaimed = `
SELECT t.trigger_id
FROM aws_freshness_triggers AS t
JOIN unnest($1::text[], $2::text[]) AS held(trigger_id, token) ON held.trigger_id = t.trigger_id
WHERE t.status = 'claimed' AND t.claim_fencing_token > held.token::bigint`
	// Unlocked probe first: it is the cheap poll. Only a hit opens a transaction.
	var probe sql.NullString
	err := h.db.QueryRowContext(ctx, reclaimed+` LIMIT 1`, ids, tokens).Scan(&probe)
	if errors.Is(err, sql.ErrNoRows) {
		return pending
	}
	if err != nil {
		h.fail(ctx, "stale holder probe", err)
		return nil
	}
	tx, err := h.db.BeginTx(ctx, nil)
	if err != nil {
		h.fail(ctx, "stale holder begin", err)
		return nil
	}
	defer func() { _ = tx.Rollback() }()
	// SKIP LOCKED: this transaction never waits on a row lock, so it cannot
	// join a lock cycle with a claimant completing several rows at once. The
	// writes below are limited to the rows it locked.
	rows, err := tx.QueryContext(ctx, reclaimed+` FOR UPDATE OF t SKIP LOCKED`, ids, tokens)
	if err != nil {
		h.fail(ctx, "stale holder lock", err)
		return nil
	}
	locked := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			h.fail(ctx, "stale holder scan", err)
			return nil
		}
		locked[id] = true
	}
	if err := rows.Close(); err != nil {
		h.fail(ctx, "stale holder lock close", err)
		return nil
	}
	var fire, rest []freshness.StoredTrigger
	for _, claim := range pending {
		if locked[claim.TriggerID] {
			fire = append(fire, claim)
		} else {
			rest = append(rest, claim)
		}
	}
	if len(fire) == 0 {
		return rest
	}
	store := awsfreshnessstore.NewAWSFreshnessStore(SQLTx{Tx: tx})
	for _, write := range []struct {
		name string
		do   func() error
	}{
		{"stale handoff", func() error { return store.MarkTriggersHandedOff(ctx, fire, staleSentinelHandedOff) }},
		{"stale defer", func() error {
			return store.MarkTriggersDeferred(ctx, fire, staleSentinelHandedOff, staleSentinelNotBefore)
		}},
		{"stale failure", func() error {
			return store.MarkTriggersFailed(ctx, fire, staleSentinelHandedOff, "stale_holder", "fenced")
		}},
	} {
		if err := write.do(); err != nil {
			h.fail(ctx, write.name, err)
			return nil
		}
	}
	if err := tx.Commit(); err != nil {
		h.fail(ctx, "stale holder commit", err)
		return nil
	}
	for kind := range h.staleFired {
		h.staleFired[kind].Add(int64(len(fire)))
	}
	return rest
}
