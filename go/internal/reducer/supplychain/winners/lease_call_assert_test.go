// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package winners_test

import (
	"context"
	"testing"
	"time"
)

// leaseCallBound is the per-call bound every lease claim, renewal, and
// release must carry (#12560). Tests assert this upper bound only.
const leaseCallBound = 10 * time.Second

// leaseCall is one claim, renewal, or release a fake lease store saw: the
// lease it named and the deadline and error of the context it ran on.
type leaseCall struct {
	release        bool
	domain         string
	partitionID    int
	partitionCount int
	owner          string
	hasDeadline    bool
	remaining      time.Duration
	ctxErr         error
}

func newLeaseCall(ctx context.Context, release bool, domain string, partitionID, partitionCount int, owner string) leaseCall {
	deadline, ok := ctx.Deadline()
	return leaseCall{
		release: release, domain: domain, partitionID: partitionID, partitionCount: partitionCount,
		owner: owner, hasDeadline: ok, remaining: time.Until(deadline), ctxErr: ctx.Err(),
	}
}

// assertLeaseCallsBoundedAndScoped requires every call to carry a deadline
// at most leaseCallBound away, and every release to run on a live context
// and name the same lease (domain, partition id, partition count, owner)
// as the claim it follows. A release that names another lease is an
// owner-scoped no-op in Postgres, so the real lease stays held until its
// TTL (#12560).
func assertLeaseCallsBoundedAndScoped(t *testing.T, calls []leaseCall) {
	t.Helper()
	var claim *leaseCall
	for i := range calls {
		call := calls[i]
		if !call.hasDeadline || call.remaining > leaseCallBound {
			t.Errorf("lease call %d (release=%v): deadline=%v remaining=%s, want a deadline at most %s away", i, call.release, call.hasDeadline, call.remaining, leaseCallBound)
		}
		if !call.release {
			claim = &calls[i]
			continue
		}
		if call.ctxErr != nil {
			t.Errorf("release %d ran on a done context (%v), want a live one", i, call.ctxErr)
		}
		if claim == nil {
			t.Errorf("release %d has no claim before it", i)
			continue
		}
		if call.domain != claim.domain || call.partitionID != claim.partitionID ||
			call.partitionCount != claim.partitionCount || call.owner != claim.owner {
			t.Errorf("release %d names %s/%d/%d/%s, want the claim it follows %s/%d/%d/%s", i,
				call.domain, call.partitionID, call.partitionCount, call.owner,
				claim.domain, claim.partitionID, claim.partitionCount, claim.owner)
		}
	}
}
