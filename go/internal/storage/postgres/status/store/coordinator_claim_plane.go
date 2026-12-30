// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"go.opentelemetry.io/otel/metric"

	workflowv1 "github.com/eshu-hq/eshu-sdk/workflowv1"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/scalars"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/status/summary"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/workflow/snapshot"

	statuspkg "github.com/eshu-hq/eshu/go/internal/status"
	"github.com/eshu-hq/eshu/go/internal/status/collector"
	"github.com/eshu-hq/eshu/go/internal/status/shared"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/workflow"
	"github.com/eshu-hq/eshu/go/internal/workflow/claimplane"
)

// CoordinatorStatusClient is the narrow claim-plane read the split-DB
// status path needs: one CoordinatorStatusSnapshot call. The
// claimplane.ClaimPlaneClient satisfies it; tests substitute a script.
type CoordinatorStatusClient interface {
	CoordinatorStatusSnapshot(ctx context.Context, req workflowv1.CoordinatorStatusSnapshotRequest) (workflowv1.CoordinatorStatusSnapshot, error)
}

// Core-owned inputs the workflow service's database cannot see, read beside
// the claim-plane snapshot. These statements are deliberately absent from
// coordinatorSummaryStatements: the stored coordinator_snapshot encoding
// and semantics are unchanged, so CoordinatorSummarySourceSHA256 must not
// move (#13558).
const (
	generationDeadLetterCountsQuery = `
SELECT collector_kind, source_system, COUNT(*) AS count
FROM collector_generation_dead_letters
WHERE status = 'dead_letter'
GROUP BY collector_kind, source_system
ORDER BY collector_kind ASC, source_system ASC
`
	generationDeadLetterFailureClassQuery = `
SELECT collector_kind, source_system, failure_class, COUNT(*) AS count
FROM collector_generation_dead_letters
WHERE status = 'dead_letter'
  AND COALESCE(failure_class, '') <> ''
GROUP BY collector_kind, source_system, failure_class
ORDER BY collector_kind ASC, source_system ASC, failure_class ASC
`
)

// claimPlaneSnapshotSource fetches the claim-plane snapshot at most once
// per status read, so the coordinator and registry sections of one
// ReadStatusSnapshotFiltered call share one HTTP round trip and one AsOf.
// A fetch error is memoized too: every consumer fails closed on it.
type claimPlaneSnapshotSource struct {
	client  CoordinatorStatusClient
	snap    *workflowv1.CoordinatorStatusSnapshot
	err     error
	fetched bool
}

// get returns the memoized snapshot, fetching it on first use.
func (s *claimPlaneSnapshotSource) get(ctx context.Context) (workflowv1.CoordinatorStatusSnapshot, error) {
	if s == nil || s.client == nil {
		return workflowv1.CoordinatorStatusSnapshot{}, fmt.Errorf("coordinator status claim-plane client is required")
	}
	if !s.fetched {
		snap, err := s.client.CoordinatorStatusSnapshot(ctx, coordinatorStatusRequest())
		if err != nil {
			s.err = fmt.Errorf("read coordinator status from claim plane: %w", err)
		} else {
			s.snap = &snap
		}
		s.fetched = true
	}
	if s.err != nil {
		return workflowv1.CoordinatorStatusSnapshot{}, s.err
	}
	return *s.snap, nil
}

// coordinatorStatusRequest is the one snapshot request both status paths
// send: the recent-failure window the core reader has always used.
func coordinatorStatusRequest() workflowv1.CoordinatorStatusSnapshotRequest {
	return workflowv1.CoordinatorStatusSnapshotRequest{
		RecentFailureWindowSeconds: int64(defaultCoordinatorRecentFailureWindow.Seconds()),
	}
}

// ReadCoordinatorSnapshotFromClaimPlane is ReadCoordinatorSnapshot for a
// split-DB deployment: every workflow-DB-owned section comes from the
// claim plane, and only core-owned rows (generation dead letters, terminal
// failure acknowledgements, source pacing) are read from queryer. A plane
// failure is returned wrapped, never masked by a core fallback.
func ReadCoordinatorSnapshotFromClaimPlane(
	ctx context.Context,
	queryer db.Queryer,
	client CoordinatorStatusClient,
	asOf time.Time,
	sourceBackpressure workflow.SourceBackpressureConfig,
) (*statuspkg.CoordinatorSnapshot, error) {
	source := &claimPlaneSnapshotSource{client: client}
	snap, err := source.get(ctx)
	if err != nil {
		return nil, err
	}
	return coordinatorSnapshotFromClaimPlane(ctx, queryer, snap, asOf, sourceBackpressure)
}

// coordinatorSnapshotFromClaimPlane maps one fetched snapshot plus the
// core-owned reads into the stored coordinator shape. It returns nil, nil
// under the same empty rule as readCoordinatorSnapshot.
func coordinatorSnapshotFromClaimPlane(
	ctx context.Context,
	queryer db.Queryer,
	snap workflowv1.CoordinatorStatusSnapshot,
	asOf time.Time,
	sourceBackpressure workflow.SourceBackpressureConfig,
) (*statuspkg.CoordinatorSnapshot, error) {
	asOf = asOf.UTC()
	instances := claimPlaneCollectorInstances(ctx, snap.CollectorInstances)
	backpressure, err := claimPlaneBackpressureWithDeadLetters(ctx, queryer, snap.CollectorBackpressure)
	if err != nil {
		return nil, err
	}
	sourcePacing, err := readSourcePacingStatus(ctx, queryer, asOf, sourceBackpressure)
	if err != nil {
		return nil, err
	}
	terminalFailures, err := claimPlaneTerminalFailures(ctx, queryer, instances, snap.UnresolvedTerminalFailures, asOf)
	if err != nil {
		return nil, err
	}
	oldestPendingAge := scalars.DurationFromSeconds(snap.OldestPendingAgeSeconds)
	runCounts := claimPlaneNamedCounts(snap.RunStatusCounts)
	workItemCounts := claimPlaneNamedCounts(snap.WorkItemStatusCounts)
	completenessCounts := claimPlaneNamedCounts(snap.CompletenessCounts)
	if len(instances) == 0 && len(runCounts) == 0 && len(workItemCounts) == 0 && len(completenessCounts) == 0 &&
		snap.ActiveClaims == 0 && snap.OverdueClaims == 0 && oldestPendingAge == 0 &&
		len(backpressure) == 0 && len(sourcePacing) == 0 {
		return nil, nil
	}
	return &statuspkg.CoordinatorSnapshot{
		CollectorInstances:        instances,
		RunStatusCounts:           runCounts,
		WorkItemStatusCounts:      workItemCounts,
		CompletenessCounts:        completenessCounts,
		CollectorBackpressure:     backpressure,
		SourcePacing:              sourcePacing,
		CollectorTerminalFailures: terminalFailures,
		ActiveClaims:              int(snap.ActiveClaims),
		OverdueClaims:             int(snap.OverdueClaims),
		OldestPendingAge:          oldestPendingAge,
		RecentFailures:            claimPlaneRecentFailures(snap.RecentFailures),
	}, nil
}

// claimPlaneCollectorInstances maps wire instances onto status summaries,
// deriving ExtensionHosted and ScanInterval from the configuration exactly
// as listCoordinatorCollectorInstances does from the stored row.
func claimPlaneCollectorInstances(ctx context.Context, wire []workflowv1.CollectorInstance) []collector.InstanceSummary {
	instances := make([]collector.InstanceSummary, 0, len(wire))
	var malformed []string
	for _, in := range wire {
		projection := pgshared.DeriveCollectorInstanceProjection(in.Configuration, scanIntervalValue(in.Configuration))
		if projection.ScanIntervalMalformed {
			malformed = append(malformed, in.InstanceID)
		}
		instances = append(instances, collector.InstanceSummary{
			InstanceID: in.InstanceID, CollectorKind: string(in.CollectorKind), Mode: string(in.Mode),
			Enabled: in.Enabled, Bootstrap: in.Bootstrap, ClaimsEnabled: in.ClaimsEnabled,
			DisplayName: in.DisplayName, LastObservedAt: in.LastObservedAt.UTC(),
			UpdatedAt: in.UpdatedAt.UTC(), DeactivatedAt: utcOrZero(in.DeactivatedAt),
			ScanInterval: projection.ScanInterval, ExtensionHosted: projection.ExtensionHosted,
		})
	}
	slices.SortFunc(instances, func(a, b collector.InstanceSummary) int {
		if c := strings.Compare(a.CollectorKind, b.CollectorKind); c != 0 {
			return c
		}
		return strings.Compare(a.InstanceID, b.InstanceID)
	})
	if len(malformed) > 0 {
		slog.DebugContext(ctx, "collector scan_interval unreadable; terminal failure window uses the floor",
			slog.Int("malformed_scan_interval_instances", len(malformed)),
			slog.Any("collector_instance_ids", malformed),
			slog.Duration("window_floor", defaultCoordinatorRecentFailureWindow))
	}
	return instances
}

// scanIntervalValue extracts the (configuration->'scan_interval')::text
// equivalent from a wire configuration document: the raw JSON value, or
// invalid when the key is absent or the document is not a JSON object.
func scanIntervalValue(configuration string) sql.NullString {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal([]byte(configuration), &doc); err != nil {
		return sql.NullString{}
	}
	raw, ok := doc["scan_interval"]
	if !ok {
		return sql.NullString{}
	}
	return sql.NullString{String: string(raw), Valid: true}
}

// utcOrZero normalizes a wire timestamp without turning a zero time into
// a located one that reads as set.
func utcOrZero(t time.Time) time.Time {
	if t.IsZero() {
		return time.Time{}
	}
	return t.UTC()
}

// claimPlaneNamedCounts maps wire counts, keeping wire order and returning
// an empty (non-nil) slice like listNamedCounts.
func claimPlaneNamedCounts(wire []workflowv1.NamedCount) []shared.NamedCount {
	counts := make([]shared.NamedCount, 0, len(wire))
	for _, c := range wire {
		counts = append(counts, shared.NamedCount{Name: c.Name, Count: int(c.Count)})
	}
	return counts
}

// claimPlaneRecentFailures maps the optional wire window; nil stays nil so
// callers fall back to cumulative counts, as with a core read that did not
// compute a window.
func claimPlaneRecentFailures(wire *workflowv1.CoordinatorRecentFailures) *statuspkg.CoordinatorRecentFailures {
	if wire == nil {
		return nil
	}
	return &statuspkg.CoordinatorRecentFailures{
		Window:              time.Duration(wire.WindowSeconds) * time.Second,
		FailedRuns:          int(wire.FailedRuns),
		BlockedCompleteness: int(wire.BlockedCompleteness),
		TerminalWorkItems:   int(wire.TerminalWorkItems),
	}
}

// claimPlaneBackpressureWithDeadLetters maps wire backpressure rows and
// merges the core-owned generation dead letters into them under the
// (collector_kind, "", source_system) key, reproducing the FULL OUTER JOIN
// and UNION ALL of the core statements: dead-letter-only keys become rows,
// overlapping keys gain the dead-letter count and its failure classes.
func claimPlaneBackpressureWithDeadLetters(
	ctx context.Context, queryer db.Queryer, wire []workflowv1.CollectorBackpressureRow,
) ([]collector.BackpressureSnapshot, error) {
	rows := make([]collector.BackpressureSnapshot, 0, len(wire))
	byKey := map[string]int{}
	for _, w := range wire {
		row := collector.BackpressureSnapshot{
			CollectorKind: string(w.CollectorKind), CollectorInstanceID: w.CollectorInstanceID,
			SourceSystem: w.SourceSystem, Pending: int(w.Pending), Claimed: int(w.Claimed),
			Retrying: int(w.Retrying), TerminalFailed: int(w.TerminalFailed), Expired: int(w.Expired),
			ActiveClaims: int(w.ActiveClaims), OverdueClaims: int(w.OverdueClaims),
			OldestPendingAge:   scalars.DurationFromSeconds(w.OldestPendingAgeSeconds),
			OldestRetryAge:     scalars.DurationFromSeconds(w.OldestRetryAgeSeconds),
			OldestClaimAge:     scalars.DurationFromSeconds(w.OldestClaimAgeSeconds),
			NextRetryDelay:     scalars.DurationFromSeconds(w.NextRetryDelaySeconds),
			FailureClassCounts: claimPlaneFailureClasses(w.FailureClassCounts),
		}
		byKey[collectorBackpressureKey(row.CollectorKind, row.CollectorInstanceID, row.SourceSystem)] = len(rows)
		rows = append(rows, row)
	}
	if err := mergeGenerationDeadLetters(ctx, queryer, &rows, byKey); err != nil {
		return nil, err
	}
	slices.SortFunc(rows, func(a, b collector.BackpressureSnapshot) int {
		return strings.Compare(
			collectorBackpressureKey(a.CollectorKind, a.CollectorInstanceID, a.SourceSystem),
			collectorBackpressureKey(b.CollectorKind, b.CollectorInstanceID, b.SourceSystem))
	})
	for i := range rows {
		slices.SortStableFunc(rows[i].FailureClassCounts, func(a, b shared.NamedCount) int {
			return strings.Compare(a.Name, b.Name)
		})
	}
	if len(rows) == 0 {
		return []collector.BackpressureSnapshot{}, nil
	}
	return rows, nil
}

// claimPlaneFailureClasses maps wire failure classes, or nil when absent.
func claimPlaneFailureClasses(wire []workflowv1.NamedCount) []shared.NamedCount {
	if len(wire) == 0 {
		return nil
	}
	return claimPlaneNamedCounts(wire)
}

// mergeGenerationDeadLetters folds both dead-letter aggregates into rows.
func mergeGenerationDeadLetters(
	ctx context.Context, queryer db.Queryer, rows *[]collector.BackpressureSnapshot, byKey map[string]int,
) error {
	deadRows, err := queryer.QueryContext(ctx, generationDeadLetterCountsQuery)
	if err != nil {
		return fmt.Errorf("read generation dead-letter backpressure: %w", err)
	}
	defer func() { _ = deadRows.Close() }()
	for deadRows.Next() {
		var kind, source string
		var count int64
		if err := deadRows.Scan(&kind, &source, &count); err != nil {
			return fmt.Errorf("read generation dead-letter backpressure: %w", err)
		}
		key := collectorBackpressureKey(kind, "", source)
		if idx, ok := byKey[key]; ok {
			(*rows)[idx].DeadLetter = int(count)
			continue
		}
		byKey[key] = len(*rows)
		*rows = append(*rows, collector.BackpressureSnapshot{
			CollectorKind: kind, SourceSystem: source, DeadLetter: int(count),
		})
	}
	if err := deadRows.Err(); err != nil {
		return fmt.Errorf("read generation dead-letter backpressure: %w", err)
	}
	classRows, err := queryer.QueryContext(ctx, generationDeadLetterFailureClassQuery)
	if err != nil {
		return fmt.Errorf("read generation dead-letter failure classes: %w", err)
	}
	defer func() { _ = classRows.Close() }()
	for classRows.Next() {
		var kind, source, failureClass string
		var count int64
		if err := classRows.Scan(&kind, &source, &failureClass, &count); err != nil {
			return fmt.Errorf("read generation dead-letter failure classes: %w", err)
		}
		idx, ok := byKey[collectorBackpressureKey(kind, "", source)]
		if !ok {
			continue
		}
		(*rows)[idx].FailureClassCounts = append((*rows)[idx].FailureClassCounts,
			shared.NamedCount{Name: failureClass, Count: int(count)})
	}
	if err := classRows.Err(); err != nil {
		return fmt.Errorf("read generation dead-letter failure classes: %w", err)
	}
	return nil
}

// ReadCoordinatorSummaryEntriesWithClient is ReadCoordinatorSummaryEntriesWithConfig
// for a split-DB deployment: with a client it encodes the claim-plane read
// (verified by a decode round trip, like the core path); a nil client
// delegates to the core Postgres read unchanged. That nil path is the
// single-DB fallback and its Deletion Leaf: once every deployment sets
// ESHU_WORKFLOW_CLAIM_PLANE_URL, delete the delegation and the core
// workflow-table status statements behind it.
func ReadCoordinatorSummaryEntriesWithClient(
	ctx context.Context,
	queryer db.Queryer,
	client CoordinatorStatusClient,
	asOf time.Time,
	sourceBackpressure workflow.SourceBackpressureConfig,
) ([]summary.Entry, error) {
	if client == nil {
		return ReadCoordinatorSummaryEntriesWithConfig(ctx, queryer, asOf, sourceBackpressure)
	}
	live, err := ReadCoordinatorSnapshotFromClaimPlane(ctx, queryer, client, asOf.UTC(), sourceBackpressure)
	if err != nil {
		return nil, err
	}
	entries, err := snapshot.Encode(live)
	if err != nil {
		return nil, err
	}
	if _, err := snapshot.Decode(entries); err != nil {
		return nil, fmt.Errorf("verify coordinator snapshot entries: %w", err)
	}
	return entries, nil
}

// liveCoordinatorSnapshot is the live leg of StatusStore.readCoordinator:
// the claim-plane read when a source is configured for this call, the core
// workflow-table read otherwise.
func (s StatusStore) liveCoordinatorSnapshot(
	ctx context.Context, queryer db.Queryer, asOf time.Time, source *claimPlaneSnapshotSource,
) (*statuspkg.CoordinatorSnapshot, error) {
	if source == nil {
		return ReadCoordinatorSnapshot(ctx, queryer, asOf, s.summaryReader.backpressureConfig())
	}
	snap, err := source.get(ctx)
	if err != nil {
		return nil, err
	}
	return coordinatorSnapshotFromClaimPlane(ctx, queryer, snap, asOf, s.summaryReader.backpressureConfig())
}

// registryCollectorsForRead is the registry leg of
// ReadStatusSnapshotFiltered: plane work counts merged with core warning
// counts when a source is configured, the core read otherwise.
func (s StatusStore) registryCollectorsForRead(
	ctx context.Context, queryer db.Queryer, asOf time.Time, source *claimPlaneSnapshotSource,
) ([]statuspkg.RegistryCollectorSnapshot, error) {
	if source == nil {
		return ReadRegistryCollectorSnapshots(ctx, queryer, asOf)
	}
	snap, err := source.get(ctx)
	if err != nil {
		return nil, err
	}
	return RegistryCollectorSnapshotsFromClaimPlane(ctx, queryer, snap, asOf)
}

// claimPlaneSourceForRead builds the per-call snapshot source, or nil when
// no claim-plane client is configured on the store.
func (s StatusStore) claimPlaneSourceForRead() *claimPlaneSnapshotSource {
	if s.claimPlaneClient == nil {
		return nil
	}
	return &claimPlaneSnapshotSource{client: s.claimPlaneClient}
}

// WithClaimPlaneClient returns a copy of the store whose live coordinator
// fallback and registry collector read come from the claim plane; a nil
// client leaves both on core Postgres (the single-DB fallback, removed
// once split-DB is the only deployment shape).
func (s StatusStore) WithClaimPlaneClient(client CoordinatorStatusClient) StatusStore {
	s.claimPlaneClient = client
	return s
}

// NewInstrumentedStatusStoreFromEnv builds an instrumented StatusStore from
// getenv (a nil getenv reads every variable as empty), wiring both the
// stored-summary reader and (when ESHU_WORKFLOW_CLAIM_PLANE_URL is set) a
// bounded claim-plane client with request metrics. Invalid configuration is
// recorded in StartupError and fails status reads closed rather than falling
// back to core tables.
func NewInstrumentedStatusStoreFromEnv(
	queryer db.Queryer,
	instruments *telemetry.Instruments,
	getenv func(string) string,
) StatusStore {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	store := NewStatusStore(queryer)
	store.Instruments = instruments
	store.summaryReader, store.startupErr = NewStatusSummaryReader(getenv)
	if store.startupErr != nil {
		return store
	}
	client, _, err := claimplane.NewClaimPlaneClientFromEnv(getenv, statusClaimPlaneObserver(instruments))
	if err != nil {
		store.startupErr = fmt.Errorf("status store: %w", err)
		return store
	}
	if client != nil {
		store.claimPlaneClient = client
	}
	return store
}

func statusClaimPlaneObserver(instruments *telemetry.Instruments) claimplane.ClaimPlaneObserver {
	if instruments == nil || instruments.WorkflowClaimPlaneRequests == nil ||
		instruments.WorkflowClaimPlaneRequestDuration == nil {
		return nil
	}
	return func(ctx context.Context, operation string, outcome claimplane.ClaimPlaneOutcome, elapsed time.Duration) {
		attrs := metric.WithAttributes(telemetry.AttrOperation(operation), telemetry.AttrOutcome(string(outcome)))
		instruments.WorkflowClaimPlaneRequests.Add(ctx, 1, attrs)
		instruments.WorkflowClaimPlaneRequestDuration.Record(ctx, elapsed.Seconds(), attrs)
	}
}
