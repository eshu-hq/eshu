// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"
)

// contentionAuditDDL installs a row-level observer on aws_freshness_triggers
// in the disposable proof database. Every UPDATE of a trigger row is recorded
// with its before and after state, in the same transaction as the write, so
// the proof reads what the claim, reap, and completion statements did rather
// than what the goroutines believe they did. seq is drawn from a sequence
// while the row lock is held, so per-trigger seq order is the order the row
// versions were produced in.
const contentionAuditDDL = `
CREATE TABLE aws_freshness_trigger_audit (
    seq BIGSERIAL PRIMARY KEY,
    trigger_id TEXT NOT NULL,
    old_status TEXT NOT NULL,
    new_status TEXT NOT NULL,
    old_token BIGINT NOT NULL,
    new_token BIGINT NOT NULL,
    old_not_before TIMESTAMPTZ NULL,
    new_not_before TIMESTAMPTZ NULL,
    old_claim_expires_at TIMESTAMPTZ NULL,
    new_claimed_at TIMESTAMPTZ NULL,
    new_updated_at TIMESTAMPTZ NULL,
    new_handed_off_at TIMESTAMPTZ NULL
);

CREATE FUNCTION aws_freshness_trigger_audit_fn() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO aws_freshness_trigger_audit (
        trigger_id, old_status, new_status, old_token, new_token,
        old_not_before, new_not_before, old_claim_expires_at,
        new_claimed_at, new_updated_at, new_handed_off_at
    ) VALUES (
        OLD.trigger_id, OLD.status, NEW.status, OLD.claim_fencing_token, NEW.claim_fencing_token,
        OLD.not_before, NEW.not_before, OLD.claim_expires_at,
        NEW.claimed_at, NEW.updated_at, NEW.handed_off_at
    );
    RETURN NULL;
END
$$;

CREATE TRIGGER aws_freshness_trigger_audit_trg
    AFTER UPDATE ON aws_freshness_triggers
    FOR EACH ROW EXECUTE FUNCTION aws_freshness_trigger_audit_fn();
`

// Stale-holder sentinels mark writes issued by holders that lost their claim.
// Real writers never use them, so any trace in the audit log proves a fenced
// write took effect.
var (
	staleSentinelHandedOff = time.Date(2001, time.January, 1, 0, 0, 0, 0, time.UTC)
	staleSentinelNotBefore = time.Date(2100, time.January, 1, 0, 0, 0, 0, time.UTC)
)

// auditEntry is one recorded UPDATE of a trigger row.
type auditEntry struct {
	seq                                        int64
	triggerID, oldStatus, newStatus            string
	oldToken, newToken                         int64
	oldNotBefore, newNotBefore, oldLeaseEnd    sql.NullTime
	newClaimedAt, newUpdatedAt, newHandedOffAt sql.NullTime
}

// triggerHistory counts one trigger's transitions, split at the
// phase-1/phase-2 boundary (index 0 is phase 1, index 1 is phase 2).
type triggerHistory struct {
	claims, reaps, handoffs, defers [2]int
}

// replayAudit reads the audit log and replays it per trigger against the
// claim lifecycle, failing the test on any transition the lifecycle forbids.
// phase1MaxSeq is the highest audit seq written during phase 1.
//
// The lifecycle it enforces:
//   - a claim is queued -> claimed, bumps the fencing token by exactly one,
//     and never takes a row whose not_before is later than the claim time;
//   - a claimed row leaves only by handoff, defer, or reap; each keeps the
//     token (the next claim bumps it), and a reap only takes an expired lease;
//   - every record continues the previous one, so a row is never claimed
//     while claimed (no two owners hold it at once);
//   - no write carries a stale-holder sentinel.
func replayAudit(ctx context.Context, t *testing.T, database *sql.DB, phase1MaxSeq int64) map[string]*triggerHistory {
	t.Helper()
	rows, err := database.QueryContext(ctx, `
SELECT seq, trigger_id, old_status, new_status, old_token, new_token,
       old_not_before, new_not_before, old_claim_expires_at,
       new_claimed_at, new_updated_at, new_handed_off_at
FROM aws_freshness_trigger_audit
ORDER BY trigger_id, seq`)
	if err != nil {
		t.Fatalf("read trigger audit: %v", err)
	}
	defer func() { _ = rows.Close() }()

	histories := map[string]*triggerHistory{}
	var prev *auditEntry
	violations := 0
	fail := func(e auditEntry, format string, args ...any) {
		violations++
		if violations <= 10 {
			t.Errorf("audit seq %d trigger %s: %s", e.seq, e.triggerID, fmt.Sprintf(format, args...))
		}
	}
	for rows.Next() {
		var e auditEntry
		if err := rows.Scan(&e.seq, &e.triggerID, &e.oldStatus, &e.newStatus, &e.oldToken, &e.newToken,
			&e.oldNotBefore, &e.newNotBefore, &e.oldLeaseEnd,
			&e.newClaimedAt, &e.newUpdatedAt, &e.newHandedOffAt); err != nil {
			t.Fatalf("scan trigger audit: %v", err)
		}
		history := histories[e.triggerID]
		if history == nil {
			history = &triggerHistory{}
			histories[e.triggerID] = history
		}
		wantStatus, wantToken := "queued", int64(0)
		if prev != nil && prev.triggerID == e.triggerID {
			wantStatus, wantToken = prev.newStatus, prev.newToken
		}
		if e.oldStatus != wantStatus || e.oldToken != wantToken {
			fail(e, "record starts from %s/token %d, previous record left %s/token %d: a write was lost or two owners wrote at once",
				e.oldStatus, e.oldToken, wantStatus, wantToken)
		}
		phase := 0
		if e.seq > phase1MaxSeq {
			phase = 1
		}
		classifyAuditEntry(e, history, phase, fail)
		if (e.newHandedOffAt.Valid && staleSentinelHandedOff.Equal(e.newHandedOffAt.Time)) ||
			(e.newNotBefore.Valid && staleSentinelNotBefore.Equal(e.newNotBefore.Time)) {
			fail(e, "a stale holder's fenced write took effect")
		}
		prev = &e
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate trigger audit: %v", err)
	}
	if violations > 0 {
		t.Fatalf("%d lifecycle violations in the audit log", violations)
	}
	return histories
}

func classifyAuditEntry(e auditEntry, history *triggerHistory, phase int, fail func(auditEntry, string, ...any)) {
	switch {
	case e.oldStatus == "queued" && e.newStatus == "claimed":
		history.claims[phase]++
		if e.newToken != e.oldToken+1 {
			fail(e, "claim moved the fencing token %d -> %d, want +1", e.oldToken, e.newToken)
		}
		if e.oldNotBefore.Valid && e.oldNotBefore.Time.After(e.newClaimedAt.Time) {
			fail(e, "claimed at %s while not_before %s was still in the future", e.newClaimedAt.Time, e.oldNotBefore.Time)
		}
	case e.oldStatus == "claimed" && e.newStatus == "handed_off":
		history.handoffs[phase]++
		if e.newToken != e.oldToken {
			fail(e, "handoff changed the fencing token")
		}
	case e.oldStatus == "claimed" && e.newStatus == "queued":
		if e.newToken != e.oldToken {
			fail(e, "requeue changed the fencing token")
		}
		if e.newNotBefore.Valid && (!e.oldNotBefore.Valid || !e.newNotBefore.Time.Equal(e.oldNotBefore.Time)) {
			history.defers[phase]++
			if !e.newNotBefore.Time.After(e.newUpdatedAt.Time) {
				fail(e, "deferred with not_before %s at or before the deferral time %s", e.newNotBefore.Time, e.newUpdatedAt.Time)
			}
			return
		}
		history.reaps[phase]++
		if !e.oldLeaseEnd.Valid || !e.oldLeaseEnd.Time.Before(e.newUpdatedAt.Time) {
			fail(e, "reaped a claim whose lease %v had not expired at %s", e.oldLeaseEnd.Time, e.newUpdatedAt.Time)
		}
	default:
		fail(e, "forbidden transition %s -> %s", e.oldStatus, e.newStatus)
	}
}
