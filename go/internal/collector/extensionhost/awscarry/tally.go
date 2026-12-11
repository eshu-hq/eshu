// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package awscarry

import "time"

// rowTally counts what one slice's or posture cut's source rows came to.
// reemitted rows are the ones a cut skips because the claim holds them itself.
// The oldest times are zero when no counted row had a known observed_at.
type rowTally struct {
	carried, expired, reemitted, denied int
	oldestCarried, oldestExpired        time.Time
}

// add counts one row observed at observed as expired or carried.
func (t *rowTally) add(observed time.Time, expired bool) {
	if expired {
		t.expired++
		t.oldestExpired = older(t.oldestExpired, observed)
		return
	}
	t.carried++
	t.oldestCarried = older(t.oldestCarried, observed)
}

// outcome names the decision on a slice or cut whose source generation is
// sourceGenerationID, with the rows it counts and the oldest observed_at among
// them: carried when any row carried, else expired, grant_denied,
// no_predecessor, or no_source_rows.
func (t rowTally) outcome(sourceGenerationID string) (outcome string, rows int, oldest time.Time) {
	switch {
	case t.carried > 0:
		return OutcomeCarried, t.carried, t.oldestCarried
	case t.expired > 0:
		return OutcomeExpired, t.expired, t.oldestExpired
	case t.denied > 0:
		return OutcomeGrantDenied, 0, time.Time{}
	case sourceGenerationID == "":
		return OutcomeNoPredecessor, 0, time.Time{}
	default:
		return OutcomeNoSourceRows, 0, time.Time{}
	}
}

// outlived reports whether a row observed at observed is past maxAge at now:
// strictly more than maxAge old, or with no observed_at, whose age cannot be
// known.
func outlived(observed, now time.Time, maxAge time.Duration) bool {
	return observed.IsZero() || now.Sub(observed) > maxAge
}

// older returns the earlier of two observed times, ignoring a zero one.
func older(current, observed time.Time) time.Time {
	if observed.IsZero() || (!current.IsZero() && !observed.Before(current)) {
		return current
	}
	return observed
}
