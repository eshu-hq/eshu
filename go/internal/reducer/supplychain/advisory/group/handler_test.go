// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package group

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

type fakeWinnersReader struct {
	rowsByGroup map[string][]WinnerRow
	watermark   time.Time
	sweepState  WinnersFullSweepState
	readErr     error
	markErr     error
	sweepErr    error
	readGroups  []string
	sweepCalls  int
}

func (f *fakeWinnersReader) QualifyingAdvisoryGroupWinners(_ context.Context, groupID string) ([]WinnerRow, error) {
	f.readGroups = append(f.readGroups, groupID)
	if f.readErr != nil {
		return nil, f.readErr
	}
	return f.rowsByGroup[groupID], nil
}

func (f *fakeWinnersReader) AdvisoryGroupWinnersWatermark(_ context.Context) (time.Time, error) {
	return f.watermark, f.markErr
}

func (f *fakeWinnersReader) AdvisoryGroupWinnersFullSweepState(_ context.Context) (WinnersFullSweepState, error) {
	f.sweepCalls++
	return f.sweepState, f.sweepErr
}

type fakeWriter struct {
	groups []Group
	stats  WriteStats
	err    error
}

func (f *fakeWriter) ReconcileAdvisoryGroup(_ context.Context, group Group) (WriteStats, error) {
	f.groups = append(f.groups, group)
	return f.stats, f.err
}

var handlerTestEnqueuedAt = time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)

func advisoryGroupIntent(entityKeys ...string) reducercontract.Intent {
	return reducercontract.Intent{
		IntentID:        "intent-advisory-group",
		ScopeID:         "scope:vuln",
		GenerationID:    "gen:vuln",
		SourceSystem:    "vulnerability_intelligence",
		Domain:          reducercontract.DomainAdvisoryGroupProjection,
		Cause:           "supply_chain_impact_winners_touch",
		AttemptCount:    1,
		EntityKeys:      entityKeys,
		RelatedScopeIDs: []string{"scope:vuln"},
		Status:          reducercontract.IntentStatusClaimed,
		EnqueuedAt:      handlerTestEnqueuedAt,
		AvailableAt:     handlerTestEnqueuedAt,
		CycleStartedAt:  handlerTestEnqueuedAt,
	}
}

func TestAdvisoryGroupHandlerRejectsWrongDomainAndMissingPorts(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	fresh := &fakeWinnersReader{watermark: handlerTestEnqueuedAt}
	writer := &fakeWriter{}

	wrong := advisoryGroupIntent(EntityKey("CVE-2026-0001"))
	wrong.Domain = reducercontract.DomainSupplyChainImpact
	if _, err := (Handler{Winners: fresh, Writer: writer}).Handle(ctx, wrong); err == nil {
		t.Fatal("wrong domain: want error")
	}
	if _, err := (Handler{Writer: writer}).Handle(ctx, advisoryGroupIntent(EntityKey("CVE-2026-0001"))); err == nil {
		t.Fatal("nil winners reader: want error")
	}
	if _, err := (Handler{Winners: fresh}).Handle(ctx, advisoryGroupIntent(EntityKey("CVE-2026-0001"))); err == nil {
		t.Fatal("nil writer: want error")
	}
	if _, err := (Handler{Winners: fresh, Writer: writer}).Handle(ctx, advisoryGroupIntent()); err == nil {
		t.Fatal("no entity keys: want error")
	}
	if _, err := (Handler{Winners: fresh, Writer: writer}).Handle(ctx, advisoryGroupIntent("repository:abc")); err == nil {
		t.Fatal("entity key without the advisory_group prefix: want error")
	}
}

func TestAdvisoryGroupHandlerDefersUntilWinnersWatermarkPassesEnqueue(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	stale := &fakeWinnersReader{watermark: handlerTestEnqueuedAt.Add(-time.Second)}
	writer := &fakeWriter{}
	handler := Handler{Winners: stale, Writer: writer, Now: func() time.Time { return handlerTestEnqueuedAt.Add(time.Minute) }}
	_, err := handler.Handle(ctx, advisoryGroupIntent(EntityKey("CVE-2026-0001")))
	if err == nil {
		t.Fatal("stale watermark: want a deferral error")
	}
	if !reducercontract.IsRetryable(err) {
		t.Fatalf("stale watermark error must be retryable: %v", err)
	}
	if !reducercontract.IsExpectedWait(err) {
		t.Fatalf("stale watermark error must be an expected wait: %v", err)
	}
	var classified interface{ FailureClass() string }
	if !errors.As(err, &classified) || classified.FailureClass() != WinnersWatermarkNotReadyFailureClass {
		t.Fatalf("failure class = %v, want %q (the non-counting class)", err, WinnersWatermarkNotReadyFailureClass)
	}
	if len(writer.groups) != 0 {
		t.Fatalf("writer reconciled %d groups behind a stale watermark", len(writer.groups))
	}

	// A reopened row's cycle start is the bound, not the original enqueue:
	// a watermark past the first enqueue but before the reopen still waits.
	reopened := advisoryGroupIntent(EntityKey("CVE-2026-0001"))
	reopened.CycleStartedAt = handlerTestEnqueuedAt.Add(10 * time.Minute)
	between := &fakeWinnersReader{watermark: handlerTestEnqueuedAt.Add(5 * time.Minute)}
	handler = Handler{Winners: between, Writer: writer, Now: func() time.Time { return handlerTestEnqueuedAt.Add(11 * time.Minute) }}
	if _, err := handler.Handle(ctx, reopened); !reducercontract.IsExpectedWait(err) {
		t.Fatalf("watermark before cycle start: want expected wait, got %v", err)
	}
}

func TestAdvisoryGroupHandlerWatermarkWaitEventuallyCountsAttempts(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// Past the bounded post-claim deferral the wait stops being an expected
	// wait and counts against the retry budget, so a dead winners maintainer
	// dead-letters visibly instead of the intent waiting in silence. The
	// marker dates the cycle's first deferral 31 minutes back (#11075): the
	// stale clock measures from the first deferral, not from enqueue.
	stale := &fakeWinnersReader{watermark: handlerTestEnqueuedAt.Add(-time.Hour)}
	intent := advisoryGroupIntent(EntityKey("CVE-2026-0001"))
	intent.Failure = &reducercontract.FailureRecord{
		FailureClass: WinnersWatermarkNotReadyFailureClass,
		Message:      "prior deferral",
		Details: "advisory group projection waiting for supply chain impact winners rebuilt at 2026-11-09T11:00:00Z " +
			"to reach the intent enqueue time 2026-11-09T12:00:00Z\n" +
			"winners-watermark-deferral: first-deferred-at=2026-11-09T12:00:00Z cycle-started-at=2026-11-09T12:00:00Z",
	}
	handler := Handler{
		Winners: stale,
		Writer:  &fakeWriter{},
		Now:     func() time.Time { return handlerTestEnqueuedAt.Add(winnersWatermarkMaxWait + time.Minute) },
	}
	_, err := handler.Handle(ctx, intent)
	if err == nil {
		t.Fatal("stale watermark past the bound: want error")
	}
	if reducercontract.IsExpectedWait(err) {
		t.Fatalf("past the bound the wait must stop being an expected wait: %v", err)
	}
	if !reducercontract.IsRetryable(err) {
		t.Fatalf("past the bound the error stays retryable so the budget, not the wait, ends it: %v", err)
	}
	var classified interface{ FailureClass() string }
	if !errors.As(err, &classified) || classified.FailureClass() == WinnersWatermarkNotReadyFailureClass {
		t.Fatalf("past the bound the failure class must leave the non-counting class: %v", err)
	}
}

// TestAdvisoryGroupHandlerBornStaleUnderBacklogDefersNotReady is the
// #11075 phase-2 failing-first regression for candidate (a): an attempt-1
// intent whose pre-claim queue residency already exceeds the 30-minute bound
// must defer in the non-counting not_ready class, never stale. The intent
// models a reopened row (ancient enqueue, recent cycle start per
// COALESCE(reopened_at, created_at)): the lag numerator is the cycle start,
// not created_at, and the bound keys on the cycle start, not the original
// enqueue. The watermark below is hours behind the bound while the maintainer
// ticks (the phase-1 stall/slow regime); a single evaluation cannot tell
// slow-but-advancing from stalled, so the clock — not the watermark age —
// decides: zero deferrals performed means not_ready.
func TestAdvisoryGroupHandlerBornStaleUnderBacklogDefersNotReady(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	createdAt := handlerTestEnqueuedAt.Add(-8 * 24 * time.Hour)
	cycleStart := handlerTestEnqueuedAt
	now := cycleStart.Add(45 * time.Minute)
	intent := advisoryGroupIntent(EntityKey("CVE-2026-born-stale"))
	intent.EnqueuedAt = createdAt
	intent.CycleStartedAt = cycleStart
	intent.AttemptCount = 1
	claimedAt := cycleStart.Add(44 * time.Minute)
	intent.ClaimedAt = &claimedAt
	// Watermark older than the cycle start: still waiting, but the row has
	// performed zero deferrals.
	winners := &fakeWinnersReader{watermark: cycleStart.Add(-time.Hour)}
	handler := Handler{Winners: winners, Writer: &fakeWriter{}, Now: func() time.Time { return now }}
	_, err := handler.Handle(ctx, intent)
	if err == nil {
		t.Fatal("born-stale under backlog: want a deferral error")
	}
	if !reducercontract.IsExpectedWait(err) {
		t.Fatalf("attempt-1 with 45min pre-claim lag: want expected wait (not_ready), got %v", err)
	}
	var classified interface{ FailureClass() string }
	if !errors.As(err, &classified) || classified.FailureClass() != WinnersWatermarkNotReadyFailureClass {
		t.Fatalf("failure class = %v, want %q (pre-claim residency must not consume the stale bound)", err, WinnersWatermarkNotReadyFailureClass)
	}
}

// TestAdvisoryGroupHandlerRecentDeferralWithOldWatermarkDefersNotReady pins
// that the stale clock measures post-claim deferral, not row age: a row the
// handler first deferred 5 minutes ago stays not_ready even though the row
// is 45 minutes old and the watermark is 85 minutes old. A watermark age
// alone never trips stale; only sustained deferral does.
func TestAdvisoryGroupHandlerRecentDeferralWithOldWatermarkDefersNotReady(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	cycleStart := handlerTestEnqueuedAt
	now := cycleStart.Add(45 * time.Minute)
	intent := advisoryGroupIntent(EntityKey("CVE-2026-recent-deferral"))
	intent.AttemptCount = 1
	claimedAt := cycleStart.Add(44 * time.Minute)
	intent.ClaimedAt = &claimedAt
	intent.Failure = &reducercontract.FailureRecord{
		FailureClass: WinnersWatermarkNotReadyFailureClass,
		Message:      "prior deferral",
		Details: "advisory group projection waiting for supply chain impact winners rebuilt at 2026-11-09T11:20:00Z " +
			"to reach the intent enqueue time 2026-11-09T12:00:00Z\n" +
			"winners-watermark-deferral: first-deferred-at=2026-11-09T12:40:00Z cycle-started-at=2026-11-09T12:00:00Z",
	}
	winners := &fakeWinnersReader{watermark: cycleStart.Add(-40 * time.Minute)}
	handler := Handler{Winners: winners, Writer: &fakeWriter{}, Now: func() time.Time { return now }}
	_, err := handler.Handle(ctx, intent)
	if err == nil {
		t.Fatal("recent deferral: want a deferral error")
	}
	if !reducercontract.IsExpectedWait(err) {
		t.Fatalf("5min post-claim deferral with 85min-old watermark: want expected wait (not_ready), got %v", err)
	}
	var classified interface{ FailureClass() string }
	if !errors.As(err, &classified) || classified.FailureClass() != WinnersWatermarkNotReadyFailureClass {
		t.Fatalf("failure class = %v, want %q", err, WinnersWatermarkNotReadyFailureClass)
	}
}

// TestAdvisoryGroupHandlerSustainedDeferralPastBoundCountsAttempts guards the
// dead-maintainer property the bound exists to guarantee (#11075): a row
// deferred for 45 minutes past its first deferral still waiting on a stuck
// watermark must classify stale — retryable but counting, so the budget, not
// the wait, ends it and the intent dead-letters visibly.
func TestAdvisoryGroupHandlerSustainedDeferralPastBoundCountsAttempts(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	cycleStart := handlerTestEnqueuedAt
	now := cycleStart.Add(45 * time.Minute)
	intent := advisoryGroupIntent(EntityKey("CVE-2026-dead-maintainer"))
	intent.AttemptCount = 1
	claimedAt := cycleStart.Add(44 * time.Minute)
	intent.ClaimedAt = &claimedAt
	intent.Failure = &reducercontract.FailureRecord{
		FailureClass: WinnersWatermarkNotReadyFailureClass,
		Message:      "prior deferral",
		Details: "advisory group projection waiting for supply chain impact winners rebuilt at 2026-11-09T11:20:00Z " +
			"to reach the intent enqueue time 2026-11-09T12:00:00Z\n" +
			"winners-watermark-deferral: first-deferred-at=2026-11-09T12:00:00Z cycle-started-at=2026-11-09T12:00:00Z",
	}
	winners := &fakeWinnersReader{watermark: cycleStart.Add(-40 * time.Minute)}
	handler := Handler{Winners: winners, Writer: &fakeWriter{}, Now: func() time.Time { return now }}
	_, err := handler.Handle(ctx, intent)
	if err == nil {
		t.Fatal("sustained deferral past the bound: want an error")
	}
	if reducercontract.IsExpectedWait(err) {
		t.Fatalf("45min post-claim deferral: the wait must stop being an expected wait, got %v", err)
	}
	if !reducercontract.IsRetryable(err) {
		t.Fatalf("past the bound the error stays retryable so the budget, not the wait, ends it: %v", err)
	}
	var classified interface{ FailureClass() string }
	if !errors.As(err, &classified) || classified.FailureClass() != WinnersWatermarkStaleFailureClass {
		t.Fatalf("failure class = %v, want %q (dead maintainer must surface visibly)", err, WinnersWatermarkStaleFailureClass)
	}
}

// TestAdvisoryGroupHandlerStaleMarkerFromPriorCycleStartsFresh pins the
// cycle scoping of the deferral marker: a reopen resets the stale clock even
// when a prior cycle's marker is still readable, so a freshly reopened row
// never inherits an expired deferral window.
func TestAdvisoryGroupHandlerStaleMarkerFromPriorCycleStartsFresh(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	cycleStart := handlerTestEnqueuedAt
	now := cycleStart.Add(45 * time.Minute)
	intent := advisoryGroupIntent(EntityKey("CVE-2026-reopened"))
	intent.EnqueuedAt = handlerTestEnqueuedAt.Add(-8 * 24 * time.Hour)
	intent.CycleStartedAt = cycleStart
	intent.AttemptCount = 1
	claimedAt := cycleStart.Add(44 * time.Minute)
	intent.ClaimedAt = &claimedAt
	intent.Failure = &reducercontract.FailureRecord{
		FailureClass: WinnersWatermarkNotReadyFailureClass,
		Message:      "prior cycle deferral",
		Details: "advisory group projection waiting for supply chain impact winners rebuilt at 2026-11-01T11:20:00Z " +
			"to reach the intent enqueue time 2026-11-01T12:00:00Z\n" +
			"winners-watermark-deferral: first-deferred-at=2026-11-01T12:00:00Z cycle-started-at=2026-11-01T12:00:00Z",
	}
	winners := &fakeWinnersReader{watermark: cycleStart.Add(-time.Hour)}
	handler := Handler{Winners: winners, Writer: &fakeWriter{}, Now: func() time.Time { return now }}
	_, err := handler.Handle(ctx, intent)
	if err == nil {
		t.Fatal("reopened row: want a deferral error")
	}
	if !reducercontract.IsExpectedWait(err) {
		t.Fatalf("marker from a prior cycle: want expected wait (fresh clock), got %v", err)
	}
	var classified interface{ FailureClass() string }
	if !errors.As(err, &classified) || classified.FailureClass() != WinnersWatermarkNotReadyFailureClass {
		t.Fatalf("failure class = %v, want %q", err, WinnersWatermarkNotReadyFailureClass)
	}
}

func TestAdvisoryGroupHandlerProjectsGroupFromWinners(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	reader := &fakeWinnersReader{
		watermark: handlerTestEnqueuedAt,
		rowsByGroup: map[string][]WinnerRow{
			"CVE-2026-0001": {
				{
					RepositoryID: "repo:a", PackageID: "pkg:npm/lib@1", Ecosystem: "npm",
					PURL: "pkg:npm/lib@1.0.0", CVEID: "CVE-2026-0001", AdvisoryID: "GHSA-aaaa",
					Members: []string{"GHSA-aaaa", "CVE-2026-0001", "DEBIAN-CVE-2026-0001", "DSA-6000-1"},
				},
				{
					RepositoryID: "repo:a", PackageID: "pkg:npm/lib@1", Ecosystem: "npm",
					PURL: "pkg:npm/lib@1.0.1", CVEID: "CVE-2026-0001", AdvisoryID: "GHSA-aaaa",
					Members: []string{"cve-2026-0002"},
				},
				{
					RepositoryID: "repo:b", PackageID: "pkg:deb/lib", Ecosystem: "deb",
					PURL: "pkg:deb/debian/lib@2", CVEID: "", AdvisoryID: "DEBIAN-CVE-2026-0001",
					Members: []string{" CVE-2026-0003 "},
				},
				{
					// Defensive: a row with no repository contributes members
					// but no edge.
					RepositoryID: "", PackageID: "pkg:npm/orphan", AdvisoryID: "GHSA-orphan",
				},
			},
		},
	}
	writer := &fakeWriter{stats: WriteStats{NodesCreated: 1, EdgesCreated: 2, PropertiesSet: 5}}
	handler := Handler{Winners: reader, Writer: writer, Now: func() time.Time { return handlerTestEnqueuedAt.Add(time.Second) }}

	result, err := handler.Handle(ctx, advisoryGroupIntent(EntityKey("CVE-2026-0001")))
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if result.Status != reducercontract.ResultStatusSucceeded {
		t.Fatalf("status = %q, want succeeded", result.Status)
	}
	if result.Domain != reducercontract.DomainAdvisoryGroupProjection {
		t.Fatalf("domain = %q", result.Domain)
	}
	if result.CanonicalWrites != 3 {
		t.Fatalf("CanonicalWrites = %d, want EdgesCreated+NodesCreated = 3", result.CanonicalWrites)
	}
	if len(writer.groups) != 1 {
		t.Fatalf("reconciled %d groups, want 1", len(writer.groups))
	}
	group := writer.groups[0]
	if group.ID != "CVE-2026-0001" {
		t.Fatalf("group id = %q", group.ID)
	}
	// DEBIAN-CVE-* and DSA-* are advisory class, never CVE class; a
	// lower-case cve- member canonicalizes like upstreamCVEKey.
	wantCVEs := []string{"CVE-2026-0001", "CVE-2026-0002", "CVE-2026-0003"}
	if !reflect.DeepEqual(group.CVEIDs, wantCVEs) {
		t.Fatalf("CVEIDs = %v, want %v", group.CVEIDs, wantCVEs)
	}
	wantAdvisories := []string{"DEBIAN-CVE-2026-0001", "DSA-6000-1", "GHSA-aaaa", "GHSA-orphan"}
	if !reflect.DeepEqual(group.AdvisoryIDs, wantAdvisories) {
		t.Fatalf("AdvisoryIDs = %v, want %v", group.AdvisoryIDs, wantAdvisories)
	}
	// The (repo:a, pkg:npm/lib@1) disagreement keeps the lowest PURL.
	wantEdges := []Edge{
		{RepositoryID: "repo:a", PackageID: "pkg:npm/lib@1", Ecosystem: "npm", PURL: "pkg:npm/lib@1.0.0"},
		{RepositoryID: "repo:b", PackageID: "pkg:deb/lib", Ecosystem: "deb", PURL: "pkg:deb/debian/lib@2"},
	}
	if !reflect.DeepEqual(group.Edges, wantEdges) {
		t.Fatalf("Edges = %+v, want %+v", group.Edges, wantEdges)
	}
}

func TestAdvisoryGroupHandlerSingletonGroupCarriesBothIDs(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	reader := &fakeWinnersReader{
		watermark: handlerTestEnqueuedAt,
		rowsByGroup: map[string][]WinnerRow{
			"GHSA-solo": {{
				RepositoryID: "repo:a", PackageID: "pkg:gem/solo", Ecosystem: "rubygems",
				PURL: "pkg:gem/solo@1", CVEID: "CVE-2026-7777", AdvisoryID: "GHSA-solo",
			}},
		},
	}
	writer := &fakeWriter{stats: WriteStats{EdgesCreated: 1}}
	handler := Handler{Winners: reader, Writer: writer}
	if _, err := handler.Handle(ctx, advisoryGroupIntent(EntityKey("GHSA-solo"))); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	group := writer.groups[0]
	if !reflect.DeepEqual(group.CVEIDs, []string{"CVE-2026-7777"}) {
		t.Fatalf("CVEIDs = %v, want the row's own CVE even with no Members", group.CVEIDs)
	}
	if !reflect.DeepEqual(group.AdvisoryIDs, []string{"GHSA-solo"}) {
		t.Fatalf("AdvisoryIDs = %v, want the row's own advisory id", group.AdvisoryIDs)
	}
}

func TestAdvisoryGroupHandlerEmptyWinnersReconcilesDeletion(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	reader := &fakeWinnersReader{watermark: handlerTestEnqueuedAt, rowsByGroup: map[string][]WinnerRow{}}
	writer := &fakeWriter{stats: WriteStats{NodesDeleted: 1, EdgesDeleted: 3}}
	handler := Handler{Winners: reader, Writer: writer}
	result, err := handler.Handle(ctx, advisoryGroupIntent(EntityKey("CVE-2026-gone")))
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if len(writer.groups) != 1 {
		t.Fatalf("reconciled %d groups, want 1 (the delete)", len(writer.groups))
	}
	group := writer.groups[0]
	if group.ID != "CVE-2026-gone" || len(group.Edges) != 0 || len(group.CVEIDs) != 0 || len(group.AdvisoryIDs) != 0 {
		t.Fatalf("delete group = %+v, want id only with no members or edges", group)
	}
	if result.CanonicalWrites != 0 {
		t.Fatalf("CanonicalWrites = %d, want 0 for a pure deletion", result.CanonicalWrites)
	}
}

func TestAdvisoryGroupHandlerOversizedMemberUnionProjectsInFull(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	members := make([]string, 0, 40)
	for i := 0; i < 40; i++ {
		members = append(members, fmt.Sprintf("GHSA-%04d", i))
	}
	reader := &fakeWinnersReader{
		watermark: handlerTestEnqueuedAt,
		rowsByGroup: map[string][]WinnerRow{
			"CVE-2026-wide": {{
				RepositoryID: "repo:a", PackageID: "pkg:npm/wide", Ecosystem: "npm",
				PURL: "pkg:npm/wide@1", CVEID: "CVE-2026-wide", Members: members,
			}},
		},
	}
	writer := &fakeWriter{}
	handler := Handler{Winners: reader, Writer: writer}
	if _, err := handler.Handle(ctx, advisoryGroupIntent(EntityKey("CVE-2026-wide"))); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	group := writer.groups[0]
	if len(group.AdvisoryIDs) != 40 {
		t.Fatalf("AdvisoryIDs = %d, want all 40: an oversized union is counted, never truncated", len(group.AdvisoryIDs))
	}
	if got := group.AdvisoryIDs[0]; got != "GHSA-0000" {
		t.Fatalf("AdvisoryIDs not byte-sorted: first = %q", got)
	}
}

func TestAdvisoryGroupHandlerReadAndWriteErrorsSurface(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	boom := errors.New("boom")

	reader := &fakeWinnersReader{watermark: handlerTestEnqueuedAt, markErr: boom}
	if _, err := (Handler{Winners: reader, Writer: &fakeWriter{}}).Handle(ctx, advisoryGroupIntent(EntityKey("CVE-1"))); !errors.Is(err, boom) {
		t.Fatalf("watermark error = %v, want wrapped boom", err)
	}
	reader = &fakeWinnersReader{watermark: handlerTestEnqueuedAt, readErr: boom}
	if _, err := (Handler{Winners: reader, Writer: &fakeWriter{}}).Handle(ctx, advisoryGroupIntent(EntityKey("CVE-1"))); !errors.Is(err, boom) {
		t.Fatalf("winner read error = %v, want wrapped boom", err)
	}
	reader = &fakeWinnersReader{watermark: handlerTestEnqueuedAt, rowsByGroup: map[string][]WinnerRow{}}
	if _, err := (Handler{Winners: reader, Writer: &fakeWriter{err: boom}}).Handle(ctx, advisoryGroupIntent(EntityKey("CVE-1"))); !errors.Is(err, boom) {
		t.Fatalf("reconcile error = %v, want wrapped boom", err)
	}
}

func TestAdvisoryGroupDefinitionIsValid(t *testing.T) {
	t.Parallel()
	definition := Definition()
	if definition.Domain != reducercontract.DomainAdvisoryGroupProjection {
		t.Fatalf("domain = %q", definition.Domain)
	}
	if err := definition.Validate(); err != nil {
		t.Fatalf("Definition().Validate(): %v", err)
	}
	if definition.TruthContract.CanonicalKind != "advisory_group" {
		t.Fatalf("canonical kind = %q", definition.TruthContract.CanonicalKind)
	}
}

// TestAdvisoryGroupHandlerPackageLessWinnersReportEdgeless pins the
// edgeless_with_winners outcome semantics (#10411): winners that qualify
// but resolve to no (repository, package) pair — an empty package id —
// delete the anchor and report edgeless_with_winners, distinct from the
// plain deleted outcome of an empty winner set.
// TestAdvisoryGroupHandlerLagStartsAtCycleBound pins the #10566 lag
// disposition: a coalesced touch advances the winners-watermark bound to
// max(EnqueuedAt, CycleStartedAt), and the lag signal must measure from
// that same bound. Measuring from EnqueuedAt alone would understate the
// true wait whenever a retouch moved the bound after the first enqueue.
func TestAdvisoryGroupHandlerLagStartsAtCycleBound(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	reader := sdkmetric.NewManualReader()
	inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	cycleStart := handlerTestEnqueuedAt.Add(10 * time.Minute)
	winners := &fakeWinnersReader{watermark: cycleStart}
	writer := &fakeWriter{}
	intent := advisoryGroupIntent(EntityKey("CVE-2026-lag"))
	intent.CycleStartedAt = cycleStart
	handler := Handler{
		Winners:     winners,
		Writer:      writer,
		Instruments: inst,
		Now:         func() time.Time { return cycleStart.Add(time.Minute) },
	}
	if _, err := handler.Handle(ctx, intent); err != nil {
		t.Fatalf("Handle: %v", err)
	}

	var metrics metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &metrics); err != nil {
		t.Fatalf("collect: %v", err)
	}
	for _, scope := range metrics.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "eshu_dp_advisory_group_projection_lag_seconds" {
				continue
			}
			hist, ok := m.Data.(metricdata.Histogram[float64])
			if !ok {
				continue
			}
			for _, point := range hist.DataPoints {
				if point.Count != 1 {
					continue
				}
				// From the cycle bound: 60s. From the enqueue: 660s.
				if point.Sum < 59 || point.Sum > 61 {
					t.Fatalf("lag sum = %v, want ~60s from max(EnqueuedAt, CycleStartedAt), not 660s from EnqueuedAt", point.Sum)
				}
				return
			}
		}
	}
	t.Fatal("no lag_seconds sample: the handler did not record projection lag")
}

// TestAdvisoryGroupHandlerWatermarkWaitTelemetrySplitsPreAndPostClaim pins
// the #11075 wait split: one deferral verdict emits the pre-claim queue
// residency, the post-claim deferral, the watermark age and bound gap, and
// a verdict count by failure class and attempt bucket.
func TestAdvisoryGroupHandlerWatermarkWaitTelemetrySplitsPreAndPostClaim(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	reader := sdkmetric.NewManualReader()
	inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	cycleStart := handlerTestEnqueuedAt
	now := cycleStart.Add(45 * time.Minute)
	claimedAt := cycleStart.Add(44 * time.Minute)
	watermark := cycleStart.Add(-time.Hour)
	intent := advisoryGroupIntent(EntityKey("CVE-2026-telemetry"))
	intent.EnqueuedAt = cycleStart.Add(-8 * 24 * time.Hour)
	intent.CycleStartedAt = cycleStart
	intent.ClaimedAt = &claimedAt
	handler := Handler{
		Winners:     &fakeWinnersReader{watermark: watermark},
		Writer:      &fakeWriter{},
		Instruments: inst,
		Now:         func() time.Time { return now },
	}
	if _, err := handler.Handle(ctx, intent); err == nil {
		t.Fatal("wait telemetry: want a deferral error")
	}

	wantHist := map[string]float64{
		"eshu_dp_advisory_group_projection_first_claim_lag_seconds":     44 * 60,
		"eshu_dp_advisory_group_projection_post_claim_deferral_seconds": 0,
		"eshu_dp_advisory_group_projection_watermark_age_seconds":       105 * 60,
		"eshu_dp_advisory_group_projection_watermark_gap_seconds":       60 * 60,
	}
	var metrics metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &metrics); err != nil {
		t.Fatalf("collect: %v", err)
	}
	seen := map[string]bool{}
	for _, scope := range metrics.ScopeMetrics {
		for _, m := range scope.Metrics {
			want, ok := wantHist[m.Name]
			if !ok {
				continue
			}
			hist, ok := m.Data.(metricdata.Histogram[float64])
			if !ok {
				t.Fatalf("%s: want histogram data, got %T", m.Name, m.Data)
			}
			if len(hist.DataPoints) != 1 || hist.DataPoints[0].Count != 1 {
				t.Fatalf("%s: want exactly one sample, got %+v", m.Name, hist.DataPoints)
			}
			if got := hist.DataPoints[0].Sum; got < want-1 || got > want+1 {
				t.Fatalf("%s sum = %v, want ~%v", m.Name, got, want)
			}
			seen[m.Name] = true
		}
	}
	for name := range wantHist {
		if !seen[name] {
			t.Fatalf("no %s sample: the wait verdict did not record the full split", name)
		}
	}
	foundWait := false
	for _, scope := range metrics.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "eshu_dp_advisory_group_projection_watermark_waits_total" {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				continue
			}
			for _, point := range sum.DataPoints {
				class, _ := point.Attributes.Value(attribute.Key("failure_class"))
				attempt, _ := point.Attributes.Value(attribute.Key("attempt"))
				if class.AsString() == WinnersWatermarkNotReadyFailureClass &&
					attempt.AsString() == telemetry.AttemptBucketFirst && point.Value == 1 {
					foundWait = true
				}
			}
		}
	}
	if !foundWait {
		t.Fatal("no watermark_waits_total{not_ready, attempt=1} sample: the verdict count is missing")
	}
}

func TestAdvisoryGroupHandlerPackageLessWinnersReportEdgeless(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	reader := sdkmetric.NewManualReader()
	inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	winners := &fakeWinnersReader{
		watermark: handlerTestEnqueuedAt,
		rowsByGroup: map[string][]WinnerRow{
			"CVE-2026-packageless": {
				{RepositoryID: "repository:acme/api", PackageID: "", Ecosystem: "npm", CVEID: "CVE-2026-packageless"},
			},
		},
	}
	writer := &fakeWriter{stats: WriteStats{NodesDeleted: 1}}
	handler := Handler{Winners: winners, Writer: writer, Instruments: inst}
	if _, err := handler.Handle(ctx, advisoryGroupIntent(EntityKey("CVE-2026-packageless"))); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if len(writer.groups) != 1 || len(writer.groups[0].Edges) != 0 {
		t.Fatalf("groups = %+v, want one edgeless group", writer.groups)
	}

	var metrics metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &metrics); err != nil {
		t.Fatalf("collect: %v", err)
	}
	found := false
	for _, scope := range metrics.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "eshu_dp_advisory_group_projection_groups_total" {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				continue
			}
			for _, point := range sum.DataPoints {
				if outcome, ok := point.Attributes.Value(attribute.Key("outcome")); ok &&
					outcome.AsString() == telemetry.AdvisoryGroupProjectionOutcomeEdgelessWithWinners && point.Value == 1 {
					found = true
				}
			}
		}
	}
	if !found {
		t.Fatal("no groups_total sample with outcome=edgeless_with_winners: the package-less winner was mislabeled")
	}
}
