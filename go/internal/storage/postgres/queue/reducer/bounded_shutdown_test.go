// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"math"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/engine"
	queuestore "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue"
)

// Bounded shutdown-release classes, spelled out so these tests define the
// queue contract before (and independently of) the owning reducer constants.
const (
	boundedShutdownTestBoundedClass  = "reducer_handler_abandoned_at_shutdown_bounded"
	boundedShutdownTestOriginalClass = "reducer_handler_abandoned_at_shutdown"
)

// boundedShutdownTestError is a Retryable self-classifying shutdown-release
// error carrying the class under test.
type boundedShutdownTestError struct {
	class   string
	message string
}

func (e boundedShutdownTestError) Error() string        { return e.message }
func (boundedShutdownTestError) Retryable() bool        { return true }
func (e boundedShutdownTestError) FailureClass() string { return e.class }

// boundedShutdownTestCycle is the fixed repair-cycle anchor for marker tests.
var boundedShutdownTestCycle = time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC)

// boundedShutdownMarker renders one prior-release marker in the durable
// failure_details idiom, exactly as production must write and read it.
func boundedShutdownMarker(releases int, cycle time.Time) string {
	return "boom\nbounded-shutdown-release: releases=" + strconv.Itoa(releases) + " cycle-started-at=" + cycle.UTC().Format(time.RFC3339Nano)
}

// TestBoundedShutdownReleaseClassesMatchOwningConstants binds the literals
// above to the single source of truth in go/internal/reducer: the queue must
// never restate these class strings.
func TestBoundedShutdownReleaseClassesMatchOwningConstants(t *testing.T) {
	t.Parallel()

	if got := engine.HandlerAbandonedAtShutdownBoundedFailureClass; got != boundedShutdownTestBoundedClass {
		t.Fatalf("bounded constant = %q, want %q", got, boundedShutdownTestBoundedClass)
	}
	if got := engine.HandlerAbandonedAtShutdownFailureClass; got != boundedShutdownTestOriginalClass {
		t.Fatalf("original constant = %q, want %q", got, boundedShutdownTestOriginalClass)
	}
}

// TestBoundedShutdownReleaseIsNonCounting proves only the bounded variant is
// enrolled: non-counting, never parked (the retry timer is the only wake),
// with a ProvidingSave naming the next process generation and the handler
// bound as hang guard. The original class stays counting.
func TestBoundedShutdownReleaseIsNonCounting(t *testing.T) {
	t.Parallel()

	if !IsNonCountingReducerRetryFailureClass(boundedShutdownTestBoundedClass) {
		t.Fatalf("%s is not in the non-counting reducer retry set", boundedShutdownTestBoundedClass)
	}
	entry, ok := WaitingDeferralByClass()[boundedShutdownTestBoundedClass]
	if !ok {
		t.Fatalf("%s has no WaitingDeferralMap entry", boundedShutdownTestBoundedClass)
	}
	if entry.WakeSite != WaitingWakeSiteNotAWait {
		t.Fatalf("%s wake site = %q, want not-a-wait", boundedShutdownTestBoundedClass, entry.WakeSite)
	}
	if entry.Counting {
		t.Fatalf("%s Counting = true, want false (exempt from the retry budget)", boundedShutdownTestBoundedClass)
	}
	for _, want := range []string{"generation", "reducer_handler_timeout"} {
		if !strings.Contains(entry.ProvidingSave, want) {
			t.Fatalf("%s ProvidingSave = %q, want it to name %q", boundedShutdownTestBoundedClass, entry.ProvidingSave, want)
		}
	}
	if IsNonCountingReducerRetryFailureClass(boundedShutdownTestOriginalClass) {
		t.Fatalf("%s must stay a counting class", boundedShutdownTestOriginalClass)
	}
	if _, ok := WaitingDeferralByClass()[boundedShutdownTestOriginalClass]; ok {
		t.Fatalf("%s must have no WaitingDeferralMap entry", boundedShutdownTestOriginalClass)
	}
}

// boundedShutdownTestQueue returns a ReducerQueue with a fixed clock, no
// jitter (deterministic backoff), and maxAttempts budget.
func boundedShutdownTestQueue(db *fakeExecQueryer, now time.Time, maxAttempts int) ReducerQueue {
	return ReducerQueue{
		database:      db,
		LeaseOwner:    "reducer-1",
		LeaseDuration: time.Minute,
		RetryDelay:    2 * time.Minute,
		MaxRetryDelay: time.Hour,
		MaxAttempts:   maxAttempts,
		Now:           func() time.Time { return now },
	}
}

// TestFailIntentDefersBoundedReleasePastAttemptBudget proves a bounded
// shutdown release retries (never dead-letters) even with AttemptCount far
// past MaxAttempts, keeping the bounded class on the retrying row.
func TestFailIntentDefersBoundedReleasePastAttemptBudget(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC)
	db := &fakeExecQueryer{}
	queue := boundedShutdownTestQueue(db, now, 3)

	intent := reducercontract.Intent{IntentID: "intent-bounded-1", AttemptCount: 42, CycleStartedAt: boundedShutdownTestCycle}
	if err := queue.Fail(context.Background(), intent, boundedShutdownTestError{class: boundedShutdownTestBoundedClass, message: "abandoned at shutdown"}); err != nil {
		t.Fatalf("Fail() error = %v, want nil", err)
	}
	if got, want := len(db.queries), 1; got != want {
		t.Fatalf("query count = %d, want %d", got, want)
	}
	if query := db.queries[0].query; !strings.Contains(query, "status = 'retrying'") {
		t.Fatalf("bounded release past the budget took a non-retrying branch:\n%s", query)
	}
	if got, want := db.queries[0].args[1], boundedShutdownTestBoundedClass; got != want {
		t.Fatalf("failure class = %v, want %v", got, want)
	}
}

// TestFailIntentWritesConsecutiveBoundedMarker proves the first bounded
// release stamps releases=1 and a follow-up release on the same run stamps
// releases=2, while the attempt budget stays frozen (covered live).
func TestFailIntentWritesConsecutiveBoundedMarker(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC)

	firstDB := &fakeExecQueryer{}
	queue := boundedShutdownTestQueue(firstDB, now, 3)
	first := reducercontract.Intent{IntentID: "intent-bounded-marker", AttemptCount: 1, CycleStartedAt: boundedShutdownTestCycle}
	if err := queue.Fail(context.Background(), first, boundedShutdownTestError{class: boundedShutdownTestBoundedClass, message: "abandoned at shutdown"}); err != nil {
		t.Fatalf("first Fail() error = %v, want nil", err)
	}
	firstDetails, _ := firstDB.queries[0].args[3].(string)
	if !strings.Contains(firstDetails, "bounded-shutdown-release: releases=1 cycle-started-at=") {
		t.Fatalf("first release details = %q, want a releases=1 marker", firstDetails)
	}

	secondDB := &fakeExecQueryer{}
	queue = boundedShutdownTestQueue(secondDB, now, 3)
	second := reducercontract.Intent{
		IntentID:       "intent-bounded-marker",
		AttemptCount:   1,
		CycleStartedAt: boundedShutdownTestCycle,
		Failure:        &reducercontract.FailureRecord{FailureClass: boundedShutdownTestBoundedClass, Details: firstDetails},
	}
	if err := queue.Fail(context.Background(), second, boundedShutdownTestError{class: boundedShutdownTestBoundedClass, message: "abandoned at shutdown"}); err != nil {
		t.Fatalf("second Fail() error = %v, want nil", err)
	}
	if got, want := secondDB.queries[0].args[1], boundedShutdownTestBoundedClass; got != want {
		t.Fatalf("second release class = %v, want %v", got, want)
	}
	secondDetails, _ := secondDB.queries[0].args[3].(string)
	if !strings.Contains(secondDetails, "bounded-shutdown-release: releases=2 cycle-started-at=") {
		t.Fatalf("second release details = %q, want a releases=2 marker", secondDetails)
	}
}

// TestFailIntentResetsBoundedMarkerOnInterveningFailure proves an intervening
// non-shutdown failure breaks consecutiveness: the next bounded release
// restarts at releases=1.
func TestFailIntentResetsBoundedMarkerOnInterveningFailure(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC)
	db := &fakeExecQueryer{}
	queue := boundedShutdownTestQueue(db, now, 3)

	intent := reducercontract.Intent{
		IntentID:       "intent-bounded-reset",
		AttemptCount:   1,
		CycleStartedAt: boundedShutdownTestCycle,
		Failure:        &reducercontract.FailureRecord{FailureClass: "reducer_retryable", Details: "some transient"},
	}
	if err := queue.Fail(context.Background(), intent, boundedShutdownTestError{class: boundedShutdownTestBoundedClass, message: "abandoned at shutdown"}); err != nil {
		t.Fatalf("Fail() error = %v, want nil", err)
	}
	details, _ := db.queries[0].args[3].(string)
	if !strings.Contains(details, "bounded-shutdown-release: releases=1 cycle-started-at=") {
		t.Fatalf("post-intervening release details = %q, want a restarted releases=1 marker", details)
	}
}

// TestFailIntentKeepsBoundedRunWhenBoundRemoved proves the accepted
// bound-removed edge: a bounded run stays non-counting until the cap even
// when the release arrives as the original (unbounded) class, by rewriting
// it to bounded and continuing the marker.
func TestFailIntentKeepsBoundedRunWhenBoundRemoved(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC)
	db := &fakeExecQueryer{}
	queue := boundedShutdownTestQueue(db, now, 3)

	intent := reducercontract.Intent{
		IntentID:       "intent-bounded-sticky",
		AttemptCount:   1,
		CycleStartedAt: boundedShutdownTestCycle,
		Failure:        &reducercontract.FailureRecord{FailureClass: boundedShutdownTestBoundedClass, Details: boundedShutdownMarker(3, boundedShutdownTestCycle)},
	}
	if err := queue.Fail(context.Background(), intent, boundedShutdownTestError{class: boundedShutdownTestOriginalClass, message: "abandoned at shutdown"}); err != nil {
		t.Fatalf("Fail() error = %v, want nil", err)
	}
	if query := db.queries[0].query; !strings.Contains(query, "status = 'retrying'") {
		t.Fatalf("bound-removed release took a non-retrying branch:\n%s", query)
	}
	if got, want := db.queries[0].args[1], boundedShutdownTestBoundedClass; got != want {
		t.Fatalf("bound-removed release class = %v, want the sticky %v", got, want)
	}
	details, _ := db.queries[0].args[3].(string)
	if !strings.Contains(details, "bounded-shutdown-release: releases=4 cycle-started-at=") {
		t.Fatalf("bound-removed release details = %q, want a continued releases=4 marker", details)
	}
}

// TestFailIntentFlipsBoundedReleaseAtCapBoundary proves release 20 stays
// bounded while release 21 flips to the original counting class.
func TestFailIntentFlipsBoundedReleaseAtCapBoundary(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name         string
		prior        int
		wantClass    string
		wantReleases int
	}{
		{name: "release 20 stays bounded", prior: 19, wantClass: boundedShutdownTestBoundedClass, wantReleases: 20},
		{name: "release 21 flips to counting", prior: 20, wantClass: boundedShutdownTestOriginalClass, wantReleases: 21},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			db := &fakeExecQueryer{}
			queue := boundedShutdownTestQueue(db, now, 5)
			intent := reducercontract.Intent{
				IntentID:       "intent-bounded-cap",
				AttemptCount:   1,
				CycleStartedAt: boundedShutdownTestCycle,
				Failure:        &reducercontract.FailureRecord{FailureClass: boundedShutdownTestBoundedClass, Details: boundedShutdownMarker(tc.prior, boundedShutdownTestCycle)},
			}
			if err := queue.Fail(context.Background(), intent, boundedShutdownTestError{class: boundedShutdownTestBoundedClass, message: "abandoned at shutdown"}); err != nil {
				t.Fatalf("Fail() error = %v, want nil", err)
			}
			if query := db.queries[0].query; !strings.Contains(query, "status = 'retrying'") {
				t.Fatalf("release %d took a non-retrying branch with budget remaining:\n%s", tc.wantReleases, query)
			}
			if got := db.queries[0].args[1]; got != tc.wantClass {
				t.Fatalf("release %d class = %v, want %v", tc.wantReleases, got, tc.wantClass)
			}
			details, _ := db.queries[0].args[3].(string)
			if want := "bounded-shutdown-release: releases=" + strconv.Itoa(tc.wantReleases) + " cycle-started-at="; !strings.Contains(details, want) {
				t.Fatalf("release %d details = %q, want marker %q", tc.wantReleases, details, want)
			}
		})
	}
}

// TestFailIntentDeadLettersFlippedReleaseWhenBudgetSpent proves the cap flip
// runs the normal budget from the frozen attempt count: a release-21 flip
// with no budget left dead-letters under the original class, never bounded.
func TestFailIntentDeadLettersFlippedReleaseWhenBudgetSpent(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC)
	db := &fakeExecQueryer{}
	queue := boundedShutdownTestQueue(db, now, 3)

	intent := reducercontract.Intent{
		IntentID:       "intent-bounded-flip-dl",
		AttemptCount:   3,
		CycleStartedAt: boundedShutdownTestCycle,
		Failure:        &reducercontract.FailureRecord{FailureClass: boundedShutdownTestBoundedClass, Details: boundedShutdownMarker(20, boundedShutdownTestCycle)},
	}
	if err := queue.Fail(context.Background(), intent, boundedShutdownTestError{class: boundedShutdownTestBoundedClass, message: "abandoned at shutdown"}); err != nil {
		t.Fatalf("Fail() error = %v, want nil", err)
	}
	if query := db.queries[0].query; strings.Contains(query, "status = 'retrying'") {
		t.Fatalf("spent-budget flip retried, want a dead letter:\n%s", query)
	}
	if got, want := db.queries[0].args[1], boundedShutdownTestOriginalClass; got != want {
		t.Fatalf("dead-letter class = %v, want %v (never bounded)", got, want)
	}
}

// TestFailIntentEscalatesBoundedBackoff proves the bounded backoff uses
// max(frozen attempts, consecutive releases): it escalates with the run even
// though attempt_count is frozen, and never drops below the earned budget
// backoff. All other classes keep today's backoff byte-for-byte.
func TestFailIntentEscalatesBoundedBackoff(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name        string
		class       string
		attempts    int
		prior       int
		wantAttempt int
	}{
		{name: "frozen low attempt escalates with next release count", class: boundedShutdownTestBoundedClass, attempts: 1, prior: 2, wantAttempt: 3},
		{name: "frozen high attempt never drops below budget", class: boundedShutdownTestBoundedClass, attempts: 4, prior: 1, wantAttempt: 4},
		{name: "high consecutive count clamps to max retry delay", class: boundedShutdownTestBoundedClass, attempts: 1, prior: 5, wantAttempt: 6},
		{name: "first bounded release backs off as a fresh retry", class: boundedShutdownTestBoundedClass, attempts: 1, prior: 0, wantAttempt: 1},
		{name: "counting class keeps budget backoff", class: boundedShutdownTestOriginalClass, attempts: 2, prior: 0, wantAttempt: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			db := &fakeExecQueryer{}
			queue := boundedShutdownTestQueue(db, now, 30)
			intent := reducercontract.Intent{IntentID: "intent-bounded-backoff", AttemptCount: tc.attempts, CycleStartedAt: boundedShutdownTestCycle}
			if tc.prior > 0 {
				intent.Failure = &reducercontract.FailureRecord{FailureClass: boundedShutdownTestBoundedClass, Details: boundedShutdownMarker(tc.prior, boundedShutdownTestCycle)}
			}
			if err := queue.Fail(context.Background(), intent, boundedShutdownTestError{class: tc.class, message: "abandoned at shutdown"}); err != nil {
				t.Fatalf("Fail() error = %v, want nil", err)
			}
			visibleAt, ok := db.queries[0].args[4].(time.Time)
			if !ok {
				t.Fatalf("visible_at arg = %T, want time.Time", db.queries[0].args[4])
			}
			want := now.Add(queuestore.ComputeRetryDelay(2*time.Minute, time.Hour, 0, tc.wantAttempt, nil))
			if !visibleAt.Equal(want) {
				t.Fatalf("visible_at = %v, want %v (backoff attempt %d)", visibleAt, want, tc.wantAttempt)
			}
		})
	}
}

// TestFailIntentUnboundedShutdownReleaseStillCounts is the unbounded
// regression: the original class with no bounded run spends the attempt
// budget and dead-letters exactly as before.
func TestFailIntentUnboundedShutdownReleaseStillCounts(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC)
	db := &fakeExecQueryer{}
	queue := boundedShutdownTestQueue(db, now, 3)

	intent := reducercontract.Intent{IntentID: "intent-unbounded-1", AttemptCount: 3, CycleStartedAt: boundedShutdownTestCycle}
	if err := queue.Fail(context.Background(), intent, boundedShutdownTestError{class: boundedShutdownTestOriginalClass, message: "abandoned at shutdown"}); err != nil {
		t.Fatalf("Fail() error = %v, want nil", err)
	}
	if query := db.queries[0].query; strings.Contains(query, "status = 'retrying'") {
		t.Fatalf("spent-budget unbounded release retried, want a dead letter:\n%s", query)
	}
	if got, want := db.queries[0].args[1], boundedShutdownTestOriginalClass; got != want {
		t.Fatalf("dead-letter class = %v, want %v", got, want)
	}
}

// TestBoundedShutdownRunNextAndPriorBoundaries pins the cap boundary, native
// unbounded non-stamping, and math.MaxInt overflow saturation.
func TestBoundedShutdownRunNextAndPriorBoundaries(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC)
	db := &fakeExecQueryer{}
	queue := boundedShutdownTestQueue(db, now, 3)
	nativeRetry := reducercontract.Intent{IntentID: "intent-unbounded-retry", AttemptCount: 1, CycleStartedAt: boundedShutdownTestCycle}
	if err := queue.Fail(context.Background(), nativeRetry, boundedShutdownTestError{class: boundedShutdownTestOriginalClass, message: "abandoned at shutdown"}); err != nil {
		t.Fatalf("Fail() error = %v, want nil", err)
	}
	details, _ := db.queries[0].args[3].(string)
	if strings.Contains(details, boundedShutdownReleaseMarkerPrefix) {
		t.Fatalf("native unbounded retry details = %q, want no bounded-shutdown-release marker", details)
	}

	// Prior release boundary under original class: n == 20 is NOT capped (0); n == 21 IS sticky (21).
	for _, tc := range []struct {
		name  string
		class string
		prior int
		want  int
	}{
		{name: "original at exact cap is not sticky", class: boundedShutdownTestOriginalClass, prior: maxConsecutiveBoundedShutdownReleases, want: 0},
		{name: "original past cap stays sticky", class: boundedShutdownTestOriginalClass, prior: maxConsecutiveBoundedShutdownReleases + 1, want: maxConsecutiveBoundedShutdownReleases + 1},
		{name: "bounded at exact cap reads prior", class: boundedShutdownTestBoundedClass, prior: maxConsecutiveBoundedShutdownReleases, want: maxConsecutiveBoundedShutdownReleases},
		{name: "non-shutdown class ignores marker", class: "reducer_retryable", prior: maxConsecutiveBoundedShutdownReleases + 5, want: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			intent := reducercontract.Intent{
				CycleStartedAt: boundedShutdownTestCycle,
				Failure:        &reducercontract.FailureRecord{FailureClass: tc.class, Details: boundedShutdownMarker(tc.prior, boundedShutdownTestCycle)},
			}
			if got := boundedShutdownPriorReleases(intent); got != tc.want {
				t.Fatalf("boundedShutdownPriorReleases() = %d, want %d", got, tc.want)
			}
		})
	}

	// boundedShutdownRunNext direct checks including MaxInt saturation.
	if next, ok := boundedShutdownRunNext(nativeRetry, "reducer_retryable"); ok || next != 0 {
		t.Fatalf("non-shutdown class = (%d, %v), want (0, false)", next, ok)
	}
	if next, ok := boundedShutdownRunNext(nativeRetry, boundedShutdownTestOriginalClass); ok || next != 0 {
		t.Fatalf("native original with prior=0 = (%d, %v), want (0, false)", next, ok)
	}
	maxIntent := reducercontract.Intent{
		CycleStartedAt: boundedShutdownTestCycle,
		Failure:        &reducercontract.FailureRecord{FailureClass: boundedShutdownTestBoundedClass, Details: boundedShutdownMarker(math.MaxInt, boundedShutdownTestCycle)},
	}
	if next, ok := boundedShutdownRunNext(maxIntent, boundedShutdownTestOriginalClass); !ok || next != math.MaxInt {
		t.Fatalf("MaxInt saturation = (%d, %v), want (%d, true)", next, ok, math.MaxInt)
	}
	maxMinusOne := reducercontract.Intent{
		CycleStartedAt: boundedShutdownTestCycle,
		Failure:        &reducercontract.FailureRecord{FailureClass: boundedShutdownTestBoundedClass, Details: boundedShutdownMarker(math.MaxInt-1, boundedShutdownTestCycle)},
	}
	if next, ok := boundedShutdownRunNext(maxMinusOne, boundedShutdownTestOriginalClass); !ok || next != math.MaxInt {
		t.Fatalf("MaxInt-1 increment = (%d, %v), want (%d, true)", next, ok, math.MaxInt)
	}
}

// TestParseBoundedShutdownReleasesRejectsMalformedMarkers verifies every
// corruption and cycle-mismatch guard returns 0 so the run restarts cleanly.
func TestParseBoundedShutdownReleasesRejectsMalformedMarkers(t *testing.T) {
	t.Parallel()

	ts := boundedShutdownTestCycle.UTC().Format(time.RFC3339Nano)
	otherTS := boundedShutdownTestCycle.Add(time.Hour).UTC().Format(time.RFC3339Nano)

	for _, tc := range []struct {
		name    string
		details string
		cycle   time.Time
		want    int
	}{
		{name: "valid with trailing line", details: "err\n" + boundedShutdownReleaseMarkerPrefix + "7 cycle-started-at=" + ts + "\ntrailing", cycle: boundedShutdownTestCycle, want: 7},
		{name: "no marker", details: "plain failure details", cycle: boundedShutdownTestCycle, want: 0},
		{name: "too many fields with valid key prefix", details: boundedShutdownReleaseMarkerPrefix + "3 cycle-started-at=" + ts + " extra", cycle: boundedShutdownTestCycle, want: 0},
		{name: "two fields with wrong key prefix", details: boundedShutdownReleaseMarkerPrefix + "3 other-key=" + ts, cycle: boundedShutdownTestCycle, want: 0},
		{name: "negative releases", details: boundedShutdownReleaseMarkerPrefix + "-2 cycle-started-at=" + ts, cycle: boundedShutdownTestCycle, want: 0},
		{name: "zero releases", details: boundedShutdownReleaseMarkerPrefix + "0 cycle-started-at=" + ts, cycle: boundedShutdownTestCycle, want: 0},
		{name: "overflow releases (ErrRange)", details: boundedShutdownReleaseMarkerPrefix + "99999999999999999999999999999 cycle-started-at=" + ts, cycle: boundedShutdownTestCycle, want: 0},
		{name: "invalid timestamp even against zero cycle", details: boundedShutdownReleaseMarkerPrefix + "4 cycle-started-at=not-a-timestamp", cycle: time.Time{}, want: 0},
		{name: "valid timestamp from different cycle", details: boundedShutdownReleaseMarkerPrefix + "4 cycle-started-at=" + otherTS, cycle: boundedShutdownTestCycle, want: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := parseBoundedShutdownReleases(tc.details, tc.cycle); got != tc.want {
				t.Fatalf("parseBoundedShutdownReleases(%q) = %d, want %d", tc.details, got, tc.want)
			}
		})
	}
}

// TestAppendFailureDetailsMarkerBoundsAndUTF8 verifies empty-details handling,
// exact MaxFailureDetailsBytes sizing, oversized markers, and UTF-8 rune
// boundary preservation.
func TestAppendFailureDetailsMarkerBoundsAndUTF8(t *testing.T) {
	t.Parallel()

	const maxBytes = queuestore.MaxFailureDetailsBytes
	const marker = "bounded-shutdown-release: releases=1 cycle-started-at=2026-12-01T12:00:00Z"

	if got := appendFailureDetailsMarker("", marker); got != marker {
		t.Fatalf("empty details = %q, want %q", got, marker)
	}

	exactPrefix := strings.Repeat("a", maxBytes-1-len(marker))
	if got := appendFailureDetailsMarker(exactPrefix, marker); got != exactPrefix+"\n"+marker || len(got) != maxBytes {
		t.Fatalf("exact boundary len=%d, want %d with full prefix", len(got), maxBytes)
	}

	overByOne := exactPrefix + "b"
	if got := appendFailureDetailsMarker(overByOne, marker); got != exactPrefix+"\n"+marker || len(got) != maxBytes {
		t.Fatalf("over-by-one len=%d, want %d truncated by 1 byte", len(got), maxBytes)
	}

	exactMarkerNoKeep := strings.Repeat("m", maxBytes-1)
	if got := appendFailureDetailsMarker("details", exactMarkerNoKeep); got != exactMarkerNoKeep {
		t.Fatalf("keep==0 returned len=%d (prefix=%q), want marker alone without leading newline", len(got), got[:min(8, len(got))])
	}

	oversizedMarker := strings.Repeat("m", maxBytes+5)
	if got := appendFailureDetailsMarker("details", oversizedMarker); got != oversizedMarker {
		t.Fatalf("keep<0 returned len=%d, want marker alone", len(got))
	}

	// Place a 3-byte UTF-8 rune ("☃" = 0xe2 0x98 0x83) straddling keep so
	// truncation backs up to the rune start and keeps valid UTF-8.
	keep := maxBytes - 1 - len(marker)
	utf8Details := strings.Repeat("a", keep-1) + "☃" + "tail"
	gotUTF8 := appendFailureDetailsMarker(utf8Details, marker)
	if !utf8.ValidString(gotUTF8) {
		t.Fatalf("truncated UTF-8 result is invalid UTF-8")
	}
	wantUTF8 := strings.Repeat("a", keep-1) + "\n" + marker
	if gotUTF8 != wantUTF8 {
		t.Fatalf("UTF-8 truncation len=%d, want %d (backed up to rune boundary)", len(gotUTF8), len(wantUTF8))
	}

	// Leading continuation bytes force the loop to stop at keep==0 without underflowing.
	contBytes := strings.Repeat("\x80", maxBytes)
	gotCont := appendFailureDetailsMarker(contBytes, marker)
	if gotCont != "\n"+marker {
		t.Fatalf("continuation-only details len=%d, want %d (empty prefix + newline + marker)", len(gotCont), len("\n"+marker))
	}
}
