// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	reducerroot "github.com/eshu-hq/eshu/go/internal/contract/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	queuestore "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue"
)

// Bounded shutdown-release triage (#11109): a shutdown abandonment on a
// domain with a configured handler bound arrives as
// reducerroot.HandlerAbandonedAtShutdownBoundedFailureClass, which is enrolled
// non-counting (WaitingDeferralMap, not-a-wait) because the bound's counting
// reducer_handler_timeout class is the hang guard. The triage below caps
// consecutive non-counting releases, escalates their backoff, and flips the
// cap overflow back to the original counting class — with zero claim-SQL
// changes (the existing nonCountingReducerRetryFailureClasses CASE freezes
// attempts automatically).
//
// Consecutive counting, reconciled with the reset rule: the marker counts
// consecutive SHUTDOWN releases (bounded or original class), because the cap
// must survive the flip it causes — if a flipped (original-class) release
// reset the run, release 22 would restart a fresh 20 and the worst case
// would be ~21x the remaining budget instead of 20 + remaining. The run
// resets (count 0) when the prior class is neither shutdown class, on a
// cycle mismatch (reopen/replay), or on an absent/corrupt marker.
//
// Accepted config-skew edges, stated here as the ruling requires:
//   - bound removed after a bounded release: the live run stays non-counting
//     until the cap (the original-class release is rewritten to bounded and
//     the marker continues), because the row's fate rides its marker, not
//     the current config. Past the cap the sticky cap-marker keeps every
//     later release counting.
//   - bound added later: old-class rows keep counting until their next
//     release, which arrives bounded with no live run and starts at 1.
//
// The claim-side freeze keys off the stored failure_class, never live
// config, so no retroactive rewrite ever happens: classification runs at
// release time from (incoming class, prior marker) only.

// maxConsecutiveBoundedShutdownReleases caps consecutive non-counting
// bounded shutdown releases at 20; release 21 flips to the original
// counting class. Not an env knob: deploy cadence, not operators, sets the
// loop this bounds, and a knob would let a rollout silently re-arm an
// infinite shutdown loop.
const maxConsecutiveBoundedShutdownReleases = 20

// boundedShutdownReleaseMarkerPrefix tags the machine-readable consecutive
// shutdown-release count written to fact_work_items.failure_details,
// mirroring the audit-wait deferral-marker idiom: the marker carries the
// per-cycle release count across claims without extra queries or schema
// changes, because non-counting classes freeze attempt_count.
const boundedShutdownReleaseMarkerPrefix = "bounded-shutdown-release: releases="

// unclassifiedRetrySentinel is the probe class failIntent uses to tell a
// self-classifying cause apart from one that does not classify:
// queuestore.QueueFailureMetadata only overrides the fallback when the error
// implements FailureClass(), so a returned value other than the sentinel
// means the cause curated its own class.
const unclassifiedRetrySentinel = "reducer_failed"

// resolveShutdownReleaseClass maps failIntent's probe class to the class the
// retry/dead-letter decision runs against. It is the identity for every
// class except the two shutdown-release classes:
//
//   - bounded with 20 or more prior consecutive releases flips to the
//     original counting class (release 21+); the caller then runs the
//     normal budget from the frozen attempt_count.
//   - original with a live bounded run (bound removed mid-run) is rewritten
//     to bounded, staying non-counting until the cap.
//   - original with no live run, and every other class, pass through
//     untouched.
func resolveShutdownReleaseClass(intent reducercontract.Intent, probeClass string) string {
	switch probeClass {
	case reducerroot.HandlerAbandonedAtShutdownBoundedFailureClass:
		// prior >= cap is release 21+: prior+1 > cap written
		// overflow-proof (a corrupt giant marker must still flip).
		if boundedShutdownPriorReleases(intent) >= maxConsecutiveBoundedShutdownReleases {
			return reducerroot.HandlerAbandonedAtShutdownFailureClass
		}
		return probeClass
	case reducerroot.HandlerAbandonedAtShutdownFailureClass:
		prior := boundedShutdownPriorReleases(intent)
		if prior == 0 {
			return probeClass
		}
		if prior >= maxConsecutiveBoundedShutdownReleases {
			return probeClass
		}
		return reducerroot.HandlerAbandonedAtShutdownBoundedFailureClass
	default:
		return probeClass
	}
}

// resolveDeadLetterShutdownClass rewrites a bounded shutdown class to the
// original counting class on the dead-letter path. The bounded variant is
// retry-only — non-counting, so it never reaches this path except through
// the cap flip with a spent budget — and terminal rows always carry the
// original class so existing QA queries keep finding them.
func resolveDeadLetterShutdownClass(failureClass string) string {
	if failureClass == reducerroot.HandlerAbandonedAtShutdownBoundedFailureClass {
		return reducerroot.HandlerAbandonedAtShutdownFailureClass
	}
	return failureClass
}

// retryFailureParams resolves the stored retry row for a failure failIntent
// will retry: the stored class (the triaged retryClass, or the generic
// reducer_retryable label when the cause does not self-classify), the
// bounded failure message/details, and the exponential backoff horizon.
// Extracted from failIntent so the shutdown-release marker and escalated
// backoff live beside the triage that owns them.
func (q ReducerQueue) retryFailureParams(intent reducercontract.Intent, cause error, retryClass string) (retryFailureClass, failureMessage, failureDetails string, backoff time.Duration) {
	// Preserve the cause's self-classified failure class on the retrying row.
	// Graph-write timeouts keep graph_write_timeout and readiness misses keep
	// their *_not_ready / *_n class, so producer write-timeout backpressure
	// (#3560) can scope its pressure signal to the graph-write class and never
	// throttle on a readiness backlog. A cause that does not self-classify
	// falls back to the generic reducer_retryable label.
	retryFailureClass = "reducer_retryable"
	if retryClass != unclassifiedRetrySentinel {
		retryFailureClass = retryClass
	}
	_, failureMessage, failureDetails = queuestore.QueueFailureMetadata(cause, retryFailureClass)
	backoffAttempt := effectiveRetryAttempts(intent)
	if next, ok := boundedShutdownRunNext(intent, retryFailureClass); ok {
		failureDetails = appendBoundedShutdownMarker(failureDetails, next, intent.CycleStartedAt)
		if retryFailureClass == reducerroot.HandlerAbandonedAtShutdownBoundedFailureClass {
			// #11184 reconciliation: the ruling's max(AttemptCount,
			// consecutive) is max(baseline-subtracted effective attempts,
			// consecutive) here, so a replayed row keeps its fresh backoff
			// while the frozen budget still escalates to retryMaxDelay via
			// the run count. Stored-original (flipped/capped) releases keep
			// today's budget backoff byte-for-byte.
			backoffAttempt = max(backoffAttempt, next)
		}
	}
	// #11184: the first failure after a replay backs off as a new
	// row's first failure does, not as the claim fence's attempt would.
	backoff = queuestore.ComputeRetryDelay(q.retryDelay(), q.retryMaxDelay(), q.JitterFraction, backoffAttempt, q.jitterSource())
	return retryFailureClass, failureMessage, failureDetails, backoff
}

// boundedShutdownRunNext returns the consecutive-release count to stamp on a
// retrying row of resolvedClass, or ok=false when the row carries no
// shutdown-run marker. Bounded rows always stamp (fresh runs start at 1);
// original rows stamp only with a live or capped run (the flip and the
// sticky cap refresh the count); native unbounded releases and every other
// class stamp nothing.
func boundedShutdownRunNext(intent reducercontract.Intent, resolvedClass string) (next int, ok bool) {
	switch resolvedClass {
	case reducerroot.HandlerAbandonedAtShutdownBoundedFailureClass,
		reducerroot.HandlerAbandonedAtShutdownFailureClass:
	default:
		return 0, false
	}
	prior := boundedShutdownPriorReleases(intent)
	if resolvedClass == reducerroot.HandlerAbandonedAtShutdownFailureClass && prior == 0 {
		return 0, false
	}
	if prior < math.MaxInt {
		return prior + 1, true
	}
	return prior, true
}

// boundedShutdownPriorReleases reads the consecutive shutdown-release count
// for intent's current repair cycle from intent.Failure. A fresh row, a
// prior class that is neither shutdown class, a reopened repair cycle, or
// an absent/corrupt marker returns 0 so the run restarts cleanly. A capped
// (> cap) marker under the original class returns its count so the cap stays
// sticky across the flip.
func boundedShutdownPriorReleases(intent reducercontract.Intent) int {
	if intent.Failure == nil {
		return 0
	}
	switch intent.Failure.FailureClass {
	case reducerroot.HandlerAbandonedAtShutdownBoundedFailureClass:
		return parseBoundedShutdownReleases(intent.Failure.Details, intent.CycleStartedAt)
	case reducerroot.HandlerAbandonedAtShutdownFailureClass:
		if n := parseBoundedShutdownReleases(intent.Failure.Details, intent.CycleStartedAt); n > maxConsecutiveBoundedShutdownReleases {
			return n
		}
		return 0
	default:
		return 0
	}
}

// parseBoundedShutdownReleases reads the stamped release count from
// failure_details, requiring the marker's cycle anchor to match the intent's
// current repair cycle. Any mismatch returns 0.
func parseBoundedShutdownReleases(details string, cycleStartedAt time.Time) int {
	idx := strings.LastIndex(details, boundedShutdownReleaseMarkerPrefix)
	if idx < 0 {
		return 0
	}
	rest := details[idx+len(boundedShutdownReleaseMarkerPrefix):]
	if nl := strings.IndexByte(rest, '\n'); nl >= 0 {
		rest = rest[:nl]
	}
	fields := strings.Fields(strings.TrimSpace(rest))
	if len(fields) != 2 || !strings.HasPrefix(fields[1], "cycle-started-at=") {
		return 0
	}
	releases, err := strconv.Atoi(fields[0])
	if err != nil || releases <= 0 {
		return 0
	}
	cycle, err := time.Parse(time.RFC3339Nano, strings.TrimPrefix(fields[1], "cycle-started-at="))
	if err != nil || !cycle.UTC().Equal(cycleStartedAt.UTC()) {
		return 0
	}
	return releases
}

// appendBoundedShutdownMarker appends the durable consecutive-release marker
// to failure_details while respecting queuestore.MaxFailureDetailsBytes.
func appendBoundedShutdownMarker(details string, releases int, cycleStartedAt time.Time) string {
	marker := fmt.Sprintf("%s%d cycle-started-at=%s",
		boundedShutdownReleaseMarkerPrefix, releases, cycleStartedAt.UTC().Format(time.RFC3339Nano))
	return appendFailureDetailsMarker(details, marker)
}

// appendFailureDetailsMarker appends a machine-readable marker line to
// failure_details while respecting queuestore.MaxFailureDetailsBytes (#7407)
// and preserving valid UTF-8 boundaries so the marker is never truncated
// off. Shared by the audit-wait deferral marker and the bounded
// shutdown-release marker so the truncation logic has one implementation.
func appendFailureDetailsMarker(details, marker string) string {
	if details == "" {
		return marker
	}
	if len(details)+1+len(marker) <= queuestore.MaxFailureDetailsBytes {
		return details + "\n" + marker
	}
	keep := queuestore.MaxFailureDetailsBytes - 1 - len(marker)
	if keep <= 0 {
		return marker
	}
	for keep > 0 && !utf8.RuneStart(details[keep]) {
		keep--
	}
	return details[:keep] + "\n" + marker
}
