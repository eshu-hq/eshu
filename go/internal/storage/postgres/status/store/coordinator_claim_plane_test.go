// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	workflowv1 "github.com/eshu-hq/eshu-sdk/workflowv1"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/workflow"
	"github.com/eshu-hq/eshu/go/internal/workflow/claimplane"
)

// fakeCoordinatorStatusClient serves one scripted snapshot (or error) and
// records how the reader asked for it.
type fakeCoordinatorStatusClient struct {
	snap  workflowv1.CoordinatorStatusSnapshot
	err   error
	calls int
	req   workflowv1.CoordinatorStatusSnapshotRequest
}

// CoordinatorStatusSnapshot implements CoordinatorStatusClient.
func (f *fakeCoordinatorStatusClient) CoordinatorStatusSnapshot(
	_ context.Context, req workflowv1.CoordinatorStatusSnapshotRequest,
) (workflowv1.CoordinatorStatusSnapshot, error) {
	f.calls++
	f.req = req
	return f.snap, f.err
}

var claimPlaneAsOf = time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)

// claimPlaneGitInstance is one enabled git instance with a 10m scan interval.
func claimPlaneGitInstance() workflowv1.CollectorInstance {
	return workflowv1.CollectorInstance{
		InstanceID: "git-1", CollectorKind: "git", Mode: "continuous",
		Enabled: true, ClaimsEnabled: true,
		Configuration:  `{"targets": [{"org": "eshu-hq"}], "scan_interval": "10m"}`,
		LastObservedAt: claimPlaneAsOf.Add(-time.Minute),
		CreatedAt:      claimPlaneAsOf.Add(-time.Hour), UpdatedAt: claimPlaneAsOf.Add(-time.Minute),
	}
}

func TestCoordinatorSummarySourceSHA256Unchanged(t *testing.T) {
	t.Parallel()
	// Pinned before the claim-plane cutover (#13558): the stored
	// coordinator_snapshot format is unchanged, so eshu-api keeps decoding
	// rows this writer stores. Any drift here must be a deliberate format
	// change, never a side effect of the split-DB read.
	const want = "2caf4d871f4a523b386eaddd09eec9067d0ed42958d549ed061fd88945693f36"
	if got := CoordinatorSummarySourceSHA256(); got != want {
		t.Fatalf("CoordinatorSummarySourceSHA256() = %q, want pinned %q", got, want)
	}
}

func TestReadCoordinatorSnapshotFromClaimPlaneParity(t *testing.T) {
	t.Parallel()
	client := &fakeCoordinatorStatusClient{snap: workflowv1.CoordinatorStatusSnapshot{
		CollectorInstances:      []workflowv1.CollectorInstance{claimPlaneGitInstance()},
		RunStatusCounts:         []workflowv1.NamedCount{{Name: "running", Count: 2}},
		WorkItemStatusCounts:    []workflowv1.NamedCount{{Name: "pending", Count: 5}},
		CompletenessCounts:      []workflowv1.NamedCount{{Name: "complete", Count: 1}},
		ActiveClaims:            3,
		OverdueClaims:           1,
		OldestPendingAgeSeconds: 42,
		RecentFailures: &workflowv1.CoordinatorRecentFailures{
			WindowSeconds: 1800, FailedRuns: 1, BlockedCompleteness: 2, TerminalWorkItems: 3,
		},
		CollectorBackpressure: []workflowv1.CollectorBackpressureRow{{
			CollectorKind: "git", SourceSystem: "git", Pending: 5, Claimed: 1,
			OldestPendingAgeSeconds: 30,
			FailureClassCounts:      []workflowv1.NamedCount{{Name: "auth", Count: 2}},
		}},
		UnresolvedTerminalFailures: []workflowv1.UnresolvedTerminalFailure{
			{
				CollectorKind: "git", InstanceID: "git-1", ScopeID: "scope-hot", WorkItemID: "wi-hot",
				FailureClass: "auth", FailureOperation: "fetch", ObservedAt: claimPlaneAsOf.Add(-5 * time.Minute),
			},
			{
				CollectorKind: "git", InstanceID: "git-1", ScopeID: "scope-cold", WorkItemID: "wi-cold",
				FailureClass: "timeout", FailureOperation: "fetch", ObservedAt: claimPlaneAsOf.Add(-8 * time.Minute),
			},
		},
		AsOf: claimPlaneAsOf,
	}}
	queryer := &fakeQueryer{responses: []fakeRows{
		{rows: [][]any{{"git", "git", int64(3)}, {"jira", "jira", int64(4)}}},
		{rows: [][]any{
			{"git", "git", "auth", int64(1)},
			{"git", "git", "timeout", int64(2)},
			{"jira", "jira", "auth", int64(4)},
		}},
		{rows: [][]any{{
			"git", "git-1", "scope-hot", "auth",
			claimPlaneAsOf.Add(-6 * time.Minute), claimPlaneAsOf.Add(-4 * time.Minute),
		}}},
	}}
	got, err := ReadCoordinatorSnapshotFromClaimPlane(context.Background(), queryer, client,
		claimPlaneAsOf, workflow.SourceBackpressureConfig{})
	if err != nil {
		t.Fatalf("ReadCoordinatorSnapshotFromClaimPlane: %v", err)
	}
	if client.calls != 1 || client.req.RecentFailureWindowSeconds != 1800 {
		t.Fatalf("client calls=%d req=%+v, want one 1800s-window call", client.calls, client.req)
	}
	if got == nil {
		t.Fatal("snapshot = nil, want populated")
	}
	if len(got.CollectorInstances) != 1 || got.CollectorInstances[0].ScanInterval != 10*time.Minute ||
		got.CollectorInstances[0].ExtensionHosted {
		t.Fatalf("instances = %+v, want git-1 with 10m interval, not hosted", got.CollectorInstances)
	}
	if got.ActiveClaims != 3 || got.OverdueClaims != 1 || got.OldestPendingAge != 42*time.Second {
		t.Fatalf("claims/age = %d/%d/%s, want 3/1/42s", got.ActiveClaims, got.OverdueClaims, got.OldestPendingAge)
	}
	if got.RecentFailures == nil || got.RecentFailures.Window != 30*time.Minute || got.RecentFailures.FailedRuns != 1 {
		t.Fatalf("recent = %+v, want 30m window with 1 failed run", got.RecentFailures)
	}
	if len(got.RunStatusCounts) != 1 || got.RunStatusCounts[0].Count != 2 {
		t.Fatalf("run counts = %+v", got.RunStatusCounts)
	}
	if len(got.CollectorBackpressure) != 2 {
		t.Fatalf("backpressure = %+v, want git+jira rows", got.CollectorBackpressure)
	}
	gitRow, jiraRow := got.CollectorBackpressure[0], got.CollectorBackpressure[1]
	if gitRow.CollectorKind != "git" || gitRow.DeadLetter != 3 || gitRow.Pending != 5 {
		t.Fatalf("git backpressure = %+v, want dead_letter 3 pending 5", gitRow)
	}
	if len(gitRow.FailureClassCounts) != 3 || gitRow.FailureClassCounts[0].Name != "auth" ||
		gitRow.FailureClassCounts[2].Name != "timeout" {
		t.Fatalf("git failure classes = %+v, want sorted auth,auth,timeout", gitRow.FailureClassCounts)
	}
	if jiraRow.CollectorKind != "jira" || jiraRow.DeadLetter != 4 || len(jiraRow.FailureClassCounts) != 1 {
		t.Fatalf("jira backpressure = %+v, want dead-letter-only row", jiraRow)
	}
	if len(got.CollectorTerminalFailures) != 2 {
		t.Fatalf("terminal failures = %+v, want uncovered cold + acked hot", got.CollectorTerminalFailures)
	}
	uncovered, covered := got.CollectorTerminalFailures[0], got.CollectorTerminalFailures[1]
	if uncovered.WorkItemID != "wi-cold" || uncovered.Acknowledged {
		t.Fatalf("first terminal failure = %+v, want uncovered wi-cold", uncovered)
	}
	if covered.WorkItemID != "wi-hot" || !covered.Acknowledged ||
		!covered.AcknowledgedAt.Equal(claimPlaneAsOf.Add(-4*time.Minute)) {
		t.Fatalf("second terminal failure = %+v, want acked wi-hot", covered)
	}
	joined := strings.Join(queryer.queries, "\n")
	if !strings.Contains(joined, "collector_generation_dead_letters") ||
		!strings.Contains(joined, "collector_terminal_failure_acknowledgements") {
		t.Fatalf("core queries missing dead-letter/ack reads:\n%s", joined)
	}
	if strings.Contains(joined, "FROM workflow_work_items") || strings.Contains(joined, "FROM workflow_runs") {
		t.Fatalf("claim-plane path read workflow tables in core:\n%s", joined)
	}
}

func TestClaimPlaneTerminalFailureAckCovering(t *testing.T) {
	t.Parallel()
	failureAt := claimPlaneAsOf.Add(-10 * time.Minute)
	cases := []struct {
		name        string
		observed    time.Time
		class       string
		priorDone   time.Time
		wantCovered bool
	}{
		{"observed at or before failure_at", failureAt, "other", time.Time{}, true},
		{"same class, no recovery", failureAt.Add(5 * time.Minute), "auth", time.Time{}, true},
		{"same class, prior completion before ack", failureAt.Add(5 * time.Minute), "auth", failureAt.Add(-time.Minute), true},
		{"recovery after ack lapses", failureAt.Add(5 * time.Minute), "auth", failureAt.Add(time.Minute), false},
		{"different class lapses", failureAt.Add(5 * time.Minute), "timeout", time.Time{}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			client := &fakeCoordinatorStatusClient{snap: workflowv1.CoordinatorStatusSnapshot{
				CollectorInstances: []workflowv1.CollectorInstance{claimPlaneGitInstance()},
				UnresolvedTerminalFailures: []workflowv1.UnresolvedTerminalFailure{{
					CollectorKind: "git", InstanceID: "git-1", ScopeID: "s1", WorkItemID: "wi-1",
					FailureClass: tc.class, ObservedAt: tc.observed, PriorCompletedAt: tc.priorDone,
				}},
				AsOf: claimPlaneAsOf,
			}}
			queryer := &fakeQueryer{responses: []fakeRows{
				{rows: [][]any{}},
				{rows: [][]any{}},
				{rows: [][]any{{"git", "git-1", "s1", "auth", failureAt, claimPlaneAsOf.Add(-time.Minute)}}},
			}}
			got, err := ReadCoordinatorSnapshotFromClaimPlane(context.Background(), queryer, client,
				claimPlaneAsOf, workflow.SourceBackpressureConfig{})
			if err != nil {
				t.Fatalf("read: %v", err)
			}
			if len(got.CollectorTerminalFailures) != 1 {
				t.Fatalf("failures = %+v, want 1", got.CollectorTerminalFailures)
			}
			if got.CollectorTerminalFailures[0].Acknowledged != tc.wantCovered {
				t.Fatalf("acknowledged = %v, want %v", got.CollectorTerminalFailures[0].Acknowledged, tc.wantCovered)
			}
		})
	}
}

func TestReadCoordinatorSnapshotFromClaimPlaneEmptyAndCutoff(t *testing.T) {
	t.Parallel()
	empty := &fakeCoordinatorStatusClient{snap: workflowv1.CoordinatorStatusSnapshot{AsOf: claimPlaneAsOf}}
	got, err := ReadCoordinatorSnapshotFromClaimPlane(context.Background(),
		&fakeQueryer{responses: []fakeRows{{rows: [][]any{}}, {rows: [][]any{}}}},
		empty, claimPlaneAsOf, workflow.SourceBackpressureConfig{})
	if err != nil || got != nil {
		t.Fatalf("empty = %v, %v; want nil, nil", got, err)
	}
	stale := &fakeCoordinatorStatusClient{snap: workflowv1.CoordinatorStatusSnapshot{
		CollectorInstances: []workflowv1.CollectorInstance{claimPlaneGitInstance()},
		UnresolvedTerminalFailures: []workflowv1.UnresolvedTerminalFailure{{
			CollectorKind: "git", InstanceID: "git-1", ScopeID: "s1", WorkItemID: "wi-old",
			ObservedAt: claimPlaneAsOf.Add(-31 * time.Minute),
		}},
		AsOf: claimPlaneAsOf,
	}}
	got, err = ReadCoordinatorSnapshotFromClaimPlane(context.Background(),
		&fakeQueryer{responses: []fakeRows{{rows: [][]any{}}, {rows: [][]any{}}}},
		stale, claimPlaneAsOf, workflow.SourceBackpressureConfig{})
	if err != nil {
		t.Fatalf("stale read: %v", err)
	}
	if len(got.CollectorTerminalFailures) != 0 {
		t.Fatalf("stale failures = %+v, want none past cutoff", got.CollectorTerminalFailures)
	}
}

func TestReadCoordinatorSnapshotFromClaimPlaneFailsClosed(t *testing.T) {
	t.Parallel()
	boom := errors.New("plane unreachable")
	client := &fakeCoordinatorStatusClient{err: boom}
	queryer := &fakeQueryer{}
	_, err := ReadCoordinatorSnapshotFromClaimPlane(context.Background(), queryer, client,
		claimPlaneAsOf, workflow.SourceBackpressureConfig{})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want wrapped client error", err)
	}
	if len(queryer.queries) != 0 {
		t.Fatalf("queries ran after plane failure (silent fallback?): %v", queryer.queries)
	}
}

func TestReadCoordinatorSummaryEntriesWithClient(t *testing.T) {
	t.Parallel()
	client := &fakeCoordinatorStatusClient{snap: workflowv1.CoordinatorStatusSnapshot{
		RunStatusCounts: []workflowv1.NamedCount{{Name: "running", Count: 1}}, AsOf: claimPlaneAsOf,
	}}
	queryer := &fakeQueryer{responses: []fakeRows{{rows: [][]any{}}, {rows: [][]any{}}}}
	entries, err := ReadCoordinatorSummaryEntriesWithClient(context.Background(), queryer, client,
		claimPlaneAsOf, workflow.SourceBackpressureConfig{})
	if err != nil {
		t.Fatalf("entries: %v", err)
	}
	if len(entries) == 0 {
		t.Fatal("entries empty, want encoded coordinator snapshot")
	}
	entries, err = ReadCoordinatorSummaryEntriesWithClient(context.Background(), &fakeQueryer{}, nil,
		claimPlaneAsOf, workflow.SourceBackpressureConfig{})
	if err != nil {
		t.Fatalf("nil-client entries: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("nil-client entries = %v, want none from empty core", entries)
	}
}

func TestClaimPlaneSnapshotSourceFetchesOncePerRead(t *testing.T) {
	t.Parallel()
	client := &fakeCoordinatorStatusClient{snap: workflowv1.CoordinatorStatusSnapshot{AsOf: claimPlaneAsOf}}
	store := NewStatusStore(&fakeQueryer{}).WithClaimPlaneClient(client)
	source := store.claimPlaneSourceForRead()
	if source == nil {
		t.Fatal("claimPlaneSourceForRead() = nil with a configured client")
	}
	for range 2 { // coordinator leg + registry leg of one status read
		if _, err := source.get(context.Background()); err != nil {
			t.Fatalf("get: %v", err)
		}
	}
	if client.calls != 1 {
		t.Fatalf("client calls = %d, want 1 shared fetch per read", client.calls)
	}
	if NewStatusStore(&fakeQueryer{}).claimPlaneSourceForRead() != nil {
		t.Fatal("claimPlaneSourceForRead() != nil without a client, want core fallback")
	}
}

func TestRegistrySnapshotsFromClaimPlaneMergesSkipped(t *testing.T) {
	t.Parallel()
	snap := workflowv1.CoordinatorStatusSnapshot{
		RegistryCollectors: []workflowv1.RegistryCollectorWorkCounts{{
			CollectorKind: "package_registry", ConfiguredInstances: 1, ActiveScopes: 2,
			FailureClassCounts: []workflowv1.NamedCount{{Name: "auth", Count: 1}},
		}},
		RegistryMetadataTargets: []workflowv1.RegistryMetadataEcosystemCounts{{
			Ecosystem: "npm", Planned: 3, Completed: 1,
		}},
		AsOf: claimPlaneAsOf,
	}
	queryer := &fakeQueryer{responses: []fakeRows{
		{rows: [][]any{{"npm", int64(2)}, {"pypi", int64(5)}}},
	}}
	got, err := RegistryCollectorSnapshotsFromClaimPlane(context.Background(), queryer, snap, claimPlaneAsOf)
	if err != nil {
		t.Fatalf("registry: %v", err)
	}
	if !strings.Contains(strings.Join(queryer.queries, "\n"), "fact.domain_family = 'supply_chain'") {
		t.Fatalf("warning read must prune fact_records partitions by domain_family: %v", queryer.queries)
	}
	if len(got) != 2 || got[0].CollectorKind != "oci_registry" || got[1].CollectorKind != "package_registry" {
		t.Fatalf("registry = %+v, want oci+package rows", got)
	}
	targets := got[1].MetadataTargetCounts
	if len(targets) != 2 || targets[0].Ecosystem != "npm" || targets[0].Skipped != 2 || targets[0].Planned != 3 ||
		targets[1].Ecosystem != "pypi" || targets[1].Skipped != 5 || targets[1].Planned != 0 {
		t.Fatalf("targets = %+v, want npm merged + pypi warning-only", targets)
	}
}

// TestRegistrySnapshotsFromClaimPlanePreservesRowsAcrossReallocation pins F1:
// an extra CollectorKind before package_registry grows the cap-2 slice past
// its initial backing array, and neither package_registry counts nor
// MetadataTargetCounts may be lost to stale slice-element pointers.
func TestRegistrySnapshotsFromClaimPlanePreservesRowsAcrossReallocation(t *testing.T) {
	t.Parallel()
	snap := workflowv1.CoordinatorStatusSnapshot{
		RegistryCollectors: []workflowv1.RegistryCollectorWorkCounts{
			{CollectorKind: "custom_registry", ConfiguredInstances: 1},
			{
				CollectorKind: "package_registry", ConfiguredInstances: 2, ActiveScopes: 4,
				FailureClassCounts: []workflowv1.NamedCount{{Name: "zeta", Count: 1}, {Name: "alpha", Count: 3}},
			},
		},
		RegistryMetadataTargets: []workflowv1.RegistryMetadataEcosystemCounts{{
			Ecosystem: "npm", Planned: 5, Completed: 4,
		}},
		AsOf: claimPlaneAsOf,
	}
	queryer := &fakeQueryer{responses: []fakeRows{{rows: [][]any{{"npm", int64(1)}}}}}
	got, err := RegistryCollectorSnapshotsFromClaimPlane(context.Background(), queryer, snap, claimPlaneAsOf)
	if err != nil {
		t.Fatalf("registry: %v", err)
	}
	if len(got) != 3 || got[0].CollectorKind != "custom_registry" ||
		got[1].CollectorKind != "oci_registry" || got[2].CollectorKind != "package_registry" {
		t.Fatalf("registry = %+v, want [custom_registry oci_registry package_registry]", got)
	}
	pkg := got[2]
	if pkg.ConfiguredInstances != 2 || pkg.ActiveScopes != 4 {
		t.Fatalf("package_registry counts lost across reallocation: %+v", pkg)
	}
	if len(pkg.FailureClassCounts) != 2 || pkg.FailureClassCounts[0].Name != "alpha" || pkg.FailureClassCounts[1].Name != "zeta" {
		t.Fatalf("failure classes = %+v, want sorted [alpha zeta]", pkg.FailureClassCounts)
	}
	if len(pkg.MetadataTargetCounts) != 1 || pkg.MetadataTargetCounts[0].Ecosystem != "npm" || pkg.MetadataTargetCounts[0].Skipped != 1 {
		t.Fatalf("package_registry metadata targets lost across reallocation: %+v", pkg.MetadataTargetCounts)
	}
}

func TestNewInstrumentedStatusStoreFromEnvBindsClaimPlane(t *testing.T) {
	t.Parallel()
	nilEnv := NewInstrumentedStatusStoreFromEnv(&fakeQueryer{}, nil, nil)
	if nilEnv.StartupError() != nil || nilEnv.claimPlaneSourceForRead() != nil {
		t.Fatalf("nil getenv store: startupErr=%v source=%v, want nil/nil", nilEnv.StartupError(), nilEnv.claimPlaneSourceForRead())
	}

	unset := NewInstrumentedStatusStoreFromEnv(&fakeQueryer{}, nil, func(string) string { return "" })
	if unset.StartupError() != nil || unset.claimPlaneSourceForRead() != nil {
		t.Fatalf("unset store: startupErr=%v source=%v, want nil/nil", unset.StartupError(), unset.claimPlaneSourceForRead())
	}

	invalid := NewInstrumentedStatusStoreFromEnv(&fakeQueryer{}, nil, func(key string) string {
		if key == claimplane.EnvClaimPlaneURL {
			return "https://user:secret@claim-plane.internal"
		}
		return ""
	})
	if err := invalid.StartupError(); err == nil || errors.Unwrap(err) == nil || !strings.Contains(err.Error(), claimplane.EnvClaimPlaneURL) || strings.Contains(err.Error(), "secret") {
		t.Fatalf("invalid url StartupError = %v, want wrapped error naming %s without credentials", err, claimplane.EnvClaimPlaneURL)
	}
	if _, err := invalid.ReadStatusSnapshot(context.Background(), claimPlaneAsOf); err == nil || !strings.Contains(err.Error(), claimplane.EnvClaimPlaneURL) {
		t.Fatalf("invalid url ReadStatusSnapshot = %v, want fail-closed startup error", err)
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"as_of":"2026-04-20T12:00:00Z","active_claims":1}`))
	}))
	defer server.Close()

	reader := sdkmetric.NewManualReader()
	instruments, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	valid := NewInstrumentedStatusStoreFromEnv(&fakeQueryer{}, instruments, func(key string) string {
		if key == claimplane.EnvClaimPlaneURL {
			return server.URL
		}
		return ""
	})
	if valid.StartupError() != nil || valid.claimPlaneSourceForRead() == nil {
		t.Fatalf("valid url store: startupErr=%v source=%v, want nil error and bound claim plane", valid.StartupError(), valid.claimPlaneSourceForRead())
	}
	if _, err := valid.claimPlaneClient.CoordinatorStatusSnapshot(context.Background(), workflowv1.CoordinatorStatusSnapshotRequest{RecentFailureWindowSeconds: 1800}); err != nil {
		t.Fatalf("bound claimPlaneClient.CoordinatorStatusSnapshot() error = %v", err)
	}
	var collected metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &collected); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	seen := map[string]bool{}
	for _, sm := range collected.ScopeMetrics {
		for _, m := range sm.Metrics {
			seen[m.Name] = true
		}
	}
	for _, want := range []string{
		"eshu_dp_workflow_claim_plane_requests_total",
		"eshu_dp_workflow_claim_plane_request_duration_seconds",
	} {
		if !seen[want] {
			t.Fatalf("expected metric %s to be recorded by StatusStore claim-plane observer, got %v", want, seen)
		}
	}
}

func TestStatusClaimPlaneObserverNilGuards(t *testing.T) {
	t.Parallel()
	reader := sdkmetric.NewManualReader()
	full, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	if statusClaimPlaneObserver(nil) != nil {
		t.Fatal("statusClaimPlaneObserver(nil) != nil")
	}
	noRequests := *full
	noRequests.WorkflowClaimPlaneRequests = nil
	if statusClaimPlaneObserver(&noRequests) != nil {
		t.Fatal("statusClaimPlaneObserver(missing requests counter) != nil")
	}
	noDuration := *full
	noDuration.WorkflowClaimPlaneRequestDuration = nil
	if statusClaimPlaneObserver(&noDuration) != nil {
		t.Fatal("statusClaimPlaneObserver(missing duration histogram) != nil")
	}
	if statusClaimPlaneObserver(full) == nil {
		t.Fatal("statusClaimPlaneObserver(full) == nil")
	}
}
