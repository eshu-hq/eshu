// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/semantic"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/status/summary"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/terraform/state"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/vulnerability"

	statuspkg "github.com/eshu-hq/eshu/go/internal/status"
	"github.com/eshu-hq/eshu/go/internal/status/collector"
	"github.com/eshu-hq/eshu/go/internal/status/generation"
	"github.com/eshu-hq/eshu/go/internal/status/shared"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/infra/inventory"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// SQLQueryer adapts a *sql.DB into the status query surface.
type SQLQueryer struct {
	DB *sql.DB
}

// QueryContext implements Queryer against a sql.DB.
func (q SQLQueryer) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return q.DB.QueryContext(ctx, query, args...)
}

// StatusStore reads live operator status aggregates from the Wave 2 schema.
//
// Instruments is exported and left nil by NewStatusStore (see
// AWSPaginationCheckpointStore for the identical pattern) so the ~30 existing
// NewStatusStore call sites across go/cmd/* stay source-compatible; a caller
// that wants the per-read eshu_dp_status_snapshot_read_duration_seconds
// signal sets the field, or uses NewInstrumentedStatusStore. Recording is
// nil-safe.
type StatusStore struct {
	queryer     db.Queryer
	Instruments *telemetry.Instruments
	// LedgerReadEnabled answers get_changed_since from the changed-since
	// link ledger when a link chain covers the requested window (#7127
	// PR-3c, ESHU_CHANGED_SINCE_LEDGER_READ_ENABLED). It defaults off: the
	// read path then issues no ledger SQL and serves the legacy
	// two-generation diff exactly as before. Every ledger miss falls back
	// to the legacy diff, so the wire contract never changes.
	LedgerReadEnabled bool
	// summaryReader is the process-wide stored-summary reader (#7009); nil
	// means the reader is off. startupErr is an invalid reader configuration.
	summaryReader *StatusSummaryReader
	startupErr    error
	// claimPlaneClient, when set via WithClaimPlaneClient or
	// NewInstrumentedStatusStoreFromEnv, serves the live coordinator fallback
	// and registry collectors from eshu-workflow (#13558).
	claimPlaneClient CoordinatorStatusClient
}

// NewStatusStore constructs a read-only status store with the stored-summary
// reader off and reads no environment. The API and MCP server build a store
// per snapshot transaction, so they attach one process-wide reader.
func NewStatusStore(queryer db.Queryer) StatusStore {
	return StatusStore{queryer: queryer}
}

// WithSummaryReader returns a copy of the store that reads the stored summary
// through the process-wide reader; nil leaves it off.
func (s StatusStore) WithSummaryReader(reader *StatusSummaryReader) StatusStore {
	s.summaryReader = reader
	return s
}

// StartupError reports an invalid stored-summary configuration found when the
// store was built from the environment; runtimes fail startup on it.
func (s StatusStore) StartupError() error {
	return s.startupErr
}

// NewInstrumentedStatusStore constructs a read-only status store with the
// shared meter-provider Instruments already wired, so every status snapshot
// read records eshu_dp_status_snapshot_read_duration_seconds labeled by read
// (see status_read_telemetry.go) wherever the store backs operator status and
// metrics surfaces: the hosted runtimes (app.NewHostedWithStatusServer /
// runtime.NewStatusAdminServer) and the API/MCP path wired by cmd/api and
// the MCP satellite's newStatusStore. instruments may be nil; recording is a no-op
// in that case.
func NewInstrumentedStatusStore(queryer db.Queryer, instruments *telemetry.Instruments) StatusStore {
	return NewInstrumentedStatusStoreFromEnv(queryer, instruments, os.Getenv)
}

// readDegradedDrilldown reads the two small degraded-state drilldown
// sections back to back: collector generation dead letters and the
// supply-chain stuck partial scopes (#10389). Both are bounded aggregate
// reads the degraded health branch consumes.
func (s StatusStore) readDegradedDrilldown(
	ctx context.Context,
	asOf time.Time,
) (collector.GenerationDeadLetterSnapshot, []statuspkg.SupplyChainStuckPartialScope, error) {
	q, done := s.read(ctx, statusReadCollectorGenerationDeadLetters)
	deadLetters, err := readCollectorGenerationDeadLetterSnapshot(ctx, q, asOf)
	if err = done(err); err != nil {
		return collector.GenerationDeadLetterSnapshot{}, nil, err
	}
	q, done = s.read(ctx, statusReadSupplyChainStuckPartials)
	stuckPartials, err := readSupplyChainStuckPartialScopes(ctx, q)
	if err = done(err); err != nil {
		return collector.GenerationDeadLetterSnapshot{}, nil, err
	}
	return deadLetters, stuckPartials, nil
}

// ReadRawSnapshot returns the raw aggregate snapshot needed by the operator
// status surface.
func (s StatusStore) ReadRawSnapshot(ctx context.Context, asOf time.Time) (statuspkg.RawSnapshot, error) {
	return s.ReadStatusSnapshot(ctx, asOf)
}

// ReadStatusSnapshot returns the full raw aggregate snapshot needed by the
// shared operator status surface. It delegates to ReadStatusSnapshotFiltered
// with FullSnapshotSelection() to preserve back-compatible behavior.
func (s StatusStore) ReadStatusSnapshot(ctx context.Context, asOf time.Time) (statuspkg.RawSnapshot, error) {
	return s.ReadStatusSnapshotFiltered(ctx, asOf, statuspkg.FullSnapshotSelection())
}

// ReadStatusSnapshotFiltered returns the raw aggregate snapshot, gathering only
// the optional sections requested by the selection. When the selection excludes
// collector fact evidence or registry collectors, it skips the corresponding
// fact_records aggregate queries and leaves those snapshot fields empty.
func (s StatusStore) ReadStatusSnapshotFiltered(
	ctx context.Context,
	asOf time.Time,
	selection statuspkg.SnapshotSelection,
) (statuspkg.RawSnapshot, error) {
	if err := selection.Validate(); err != nil {
		return statuspkg.RawSnapshot{}, err
	}
	if s.startupErr != nil {
		return statuspkg.RawSnapshot{}, s.startupErr
	}
	if s.queryer == nil {
		return statuspkg.RawSnapshot{}, fmt.Errorf("queryer is required")
	}
	if selection.Mode == statuspkg.SnapshotModeSemanticOnly {
		q, done := s.read(ctx, statusReadSemanticExtraction)
		semanticExtraction, err := semanticstore.ReadSemanticExtractionObservability(ctx, q)
		if err = done(err); err != nil {
			return statuspkg.RawSnapshot{}, err
		}
		return statuspkg.RawSnapshot{AsOf: asOf.UTC(), SemanticExtraction: semanticExtraction}, nil
	}
	// Each read is labeled and timed; done records its outcome from the
	// reader's own error, so scan and decode failures count (#6794).
	var (
		q    db.Queryer
		done func(error) error
	)

	q, done = s.read(ctx, statusReadScopeCounts)
	scopeCounts, err := listNamedCounts(ctx, q, scopeCountsQuery, "list scope counts")
	if err = done(err); err != nil {
		return statuspkg.RawSnapshot{}, err
	}
	q, done = s.read(ctx, statusReadGenerationCounts)
	generationCounts, err := listNamedCounts(ctx, q, generationCountsQuery, "list generation counts", asOf.UTC())
	if err = done(err); err != nil {
		return statuspkg.RawSnapshot{}, err
	}
	scopeActivity := scopeActivityFromCounts(scopeCounts, generationCounts)
	generationHistory := generationHistoryFromCounts(generationCounts)
	q, done = s.read(ctx, statusReadGenerationTransitions)
	generationTransitions, err := ListGenerationTransitions(ctx, q)
	if err = done(err); err != nil {
		return statuspkg.RawSnapshot{}, err
	}
	// The selection aggregate is one cheap GROUP BY over the observations
	// table (#8454); it rides every standard read alongside the scope and
	// generation counts, never the semantic-only read.
	q, done = s.read(ctx, statusReadRepositorySelection)
	repositorySelection, err := readRepositorySelectionCounts(ctx, q, asOf.UTC())
	if err = done(err); err != nil {
		return statuspkg.RawSnapshot{}, err
	}
	// Stage counts, domain backlog, queue snapshot, conflict blockages, and the
	// latest queue failure all come from one evaluation of
	// active_fact_work_items in a single round trip (#6794).
	activeWork, activeWorkSource, err := s.readActiveWork(ctx, asOf.UTC(), selection)
	if err != nil {
		return statuspkg.RawSnapshot{}, err
	}
	recordActiveWorkSummaryMode(ctx, activeWork)
	stageCounts := activeWork.StageCounts
	q, done = s.read(ctx, statusReadProducerActivity)
	producerActivity, err := readProducerActivitySnapshot(ctx, q, asOf.UTC())
	if err = done(err); err != nil {
		return statuspkg.RawSnapshot{}, err
	}
	collectorGenerationDeadLetters, stuckPartials, err := s.readDegradedDrilldown(ctx, asOf.UTC())
	if err != nil {
		return statuspkg.RawSnapshot{}, err
	}
	claimPlane := s.claimPlaneSourceForRead()
	coordinatorSnapshot, coordinatorSource, err := s.readCoordinator(ctx, asOf.UTC(), selection, claimPlane)
	if err != nil {
		return statuspkg.RawSnapshot{}, err
	}
	var registryCollectors []statuspkg.RegistryCollectorSnapshot
	if selection.IncludeRegistryCollectors {
		q, done = s.read(ctx, statusReadRegistryCollectors)
		registryCollectors, err = s.registryCollectorsForRead(ctx, q, asOf.UTC(), claimPlane)
		if err = done(err); err != nil {
			return statuspkg.RawSnapshot{}, err
		}
	}
	q, done = s.read(ctx, statusReadAWSCloudScans)
	awsCloudScans, awsCloudScansTruncated, err := readAWSCloudScanStatusesWithWarnings(ctx, q, selection.IncludeCollectorFactEvidence)
	if err = done(err); err != nil {
		return statuspkg.RawSnapshot{}, err
	}
	q, done = s.read(ctx, statusReadInfraInventory)
	infraInventory, err := readInfraInventoryStatus(ctx, q, asOf.UTC())
	if err = done(err); err != nil {
		return statuspkg.RawSnapshot{}, err
	}
	q, done = s.read(ctx, statusReadVulnerabilitySources)
	vulnerabilitySources, err := vulnerabilitystore.ReadVulnerabilitySourceStates(ctx, q, asOf.UTC())
	if err = done(err); err != nil {
		return statuspkg.RawSnapshot{}, err
	}
	var collectorFactEvidence []collector.FactEvidence
	if selection.IncludeCollectorFactEvidence {
		q, done = s.read(ctx, statusReadCollectorFactEvidence)
		collectorFactEvidence, err = readCollectorFactEvidence(ctx, q)
		if err = done(err); err != nil {
			return statuspkg.RawSnapshot{}, err
		}
	}
	var (
		terraformStateEvidence statestore.TerraformStateAdminEvidence
		terraformStateSource   statuspkg.ActiveWorkSource
	)
	if !selection.SkipTerraformStateEvidence {
		terraformStateEvidence, terraformStateSource, err = s.readTerraformState(ctx, asOf.UTC())
		if err != nil {
			return statuspkg.RawSnapshot{}, err
		}
	}
	q, done = s.read(ctx, statusReadSemanticExtraction)
	semanticExtraction, err := semanticstore.ReadSemanticExtractionObservability(ctx, q)
	if err = done(err); err != nil {
		return statuspkg.RawSnapshot{}, err
	}

	return statuspkg.RawSnapshot{
		AsOf:                           asOf.UTC(),
		ScopeCounts:                    scopeCounts,
		ScopeActivity:                  scopeActivity,
		GenerationCounts:               generationCounts,
		GenerationHistory:              generationHistory,
		GenerationTransitions:          generationTransitions,
		StageCounts:                    stageCounts,
		DomainBacklogs:                 activeWork.DomainBacklogs,
		ProducerActivity:               producerActivity,
		QueueBlockages:                 activeWork.Blockages,
		Queue:                          activeWork.Queue,
		LatestQueueFailure:             activeWork.LatestFailure,
		CollectorGenerationDeadLetters: collectorGenerationDeadLetters,
		SupplyChainStuckPartials:       stuckPartials,
		Coordinator:                    coordinatorSnapshot,
		RegistryCollectors:             registryCollectors,
		AWSCloudScans:                  awsCloudScans,
		InfraInventory:                 infraInventory,
		VulnerabilitySources:           vulnerabilitySources,
		CollectorFactEvidence:          collectorFactEvidence,
		RepositorySelection:            repositorySelection,
		AWSCloudScansTruncated:         awsCloudScansTruncated,
		AWSCloudScanLimit:              awsCloudScanStatusLimit,
		TerraformStateLastSerials:      terraformStateEvidence.LastSerials,
		TerraformStateRecentWarnings:   terraformStateEvidence.RecentWarnings,
		SemanticExtraction:             semanticExtraction,
		ActiveWorkSource:               activeWorkSource,
		TerraformStateSource:           terraformStateSource,
		CoordinatorSource:              coordinatorSource,
	}, nil
}

func scopeActivityFromCounts(scopeCounts []shared.NamedCount, generationCounts []shared.NamedCount) statuspkg.ScopeActivitySnapshot {
	activeScopes := namedCount(scopeCounts, "active")
	pendingGenerations := namedCount(generationCounts, "pending")
	if pendingGenerations > activeScopes {
		pendingGenerations = activeScopes
	}

	return statuspkg.ScopeActivitySnapshot{
		Active:    activeScopes,
		Changed:   pendingGenerations,
		Unchanged: scopeUnchangedCount(activeScopes, pendingGenerations),
	}
}

func scopeUnchangedCount(activeScopes int, changedScopes int) int {
	if activeScopes <= changedScopes {
		return 0
	}
	return activeScopes - changedScopes
}

func generationHistoryFromCounts(rows []shared.NamedCount) statuspkg.GenerationHistorySnapshot {
	history := statuspkg.GenerationHistorySnapshot{
		Active:     namedCount(rows, "active"),
		Pending:    namedCount(rows, "pending"),
		Completed:  namedCount(rows, "completed"),
		Superseded: namedCount(rows, "superseded"),
		Failed:     namedCount(rows, "failed"),
	}
	known := map[string]struct{}{
		"active":     {},
		"pending":    {},
		"completed":  {},
		"superseded": {},
		"failed":     {},
	}
	for _, row := range rows {
		name := strings.TrimSpace(row.Name)
		if name == "" {
			continue
		}
		if _, ok := known[name]; ok {
			continue
		}
		history.Other += row.Count
	}

	return history
}

func namedCount(rows []shared.NamedCount, name string) int {
	total := 0
	for _, row := range rows {
		if row.Name == name {
			total += row.Count
		}
	}

	return total
}

func listNamedCounts(
	ctx context.Context,
	queryer db.Queryer,
	query string,
	op string,
	args ...any,
) ([]shared.NamedCount, error) {
	rows, err := queryer.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	defer func() { _ = rows.Close() }()

	counts := []shared.NamedCount{}
	for rows.Next() {
		var name string
		var count int64
		if scanErr := rows.Scan(&name, &count); scanErr != nil {
			return nil, fmt.Errorf("%s: %w", op, scanErr)
		}
		counts = append(counts, shared.NamedCount{
			Name:  name,
			Count: int(count),
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}

	return counts, nil
}

// ListGenerationTransitions lists recent generation lifecycle transitions.
func ListGenerationTransitions(
	ctx context.Context,
	queryer db.Queryer,
) ([]generation.TransitionSnapshot, error) {
	rows, err := queryer.QueryContext(ctx, GenerationTransitionsQuery)
	if err != nil {
		return nil, fmt.Errorf("list generation transitions: %w", err)
	}
	defer func() { _ = rows.Close() }()

	transitions := []generation.TransitionSnapshot{}
	for rows.Next() {
		var row generation.TransitionSnapshot
		var freshnessHint string
		var observedAt time.Time
		var activatedAt sql.NullTime
		var supersededAt sql.NullTime
		if scanErr := rows.Scan(
			&row.ScopeID,
			&row.GenerationID,
			&row.Status,
			&row.TriggerKind,
			&freshnessHint,
			&observedAt,
			&activatedAt,
			&supersededAt,
			&row.CurrentActiveGenerationID,
		); scanErr != nil {
			return nil, fmt.Errorf("list generation transitions: %w", scanErr)
		}
		row.FreshnessHint = strings.TrimSpace(freshnessHint)
		row.ObservedAt = observedAt.UTC()
		if activatedAt.Valid {
			row.ActivatedAt = activatedAt.Time.UTC()
		}
		if supersededAt.Valid {
			row.SupersededAt = supersededAt.Time.UTC()
		}
		row.CurrentActiveGenerationID = strings.TrimSpace(row.CurrentActiveGenerationID)
		transitions = append(transitions, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list generation transitions: %w", err)
	}

	return transitions, nil
}

// readInfraInventoryStatus reports the infra read model's state for the admin
// status surface: one query for the rolling-upgrade fence marks
// (inventory.ReadFenceState).
func readInfraInventoryStatus(ctx context.Context, queryer db.Queryer, asOf time.Time) (statuspkg.InfraInventorySnapshot, error) {
	state, err := inventory.ReadFenceState(ctx, queryer, asOf)
	if err != nil {
		return statuspkg.InfraInventorySnapshot{}, err
	}
	return statuspkg.InfraInventorySnapshot{
		Reported:       true,
		State:          state.ReadModelState(),
		MarkerPresent:  state.MarkerPresent,
		DirtyRepos:     state.DirtyRepos,
		OldestDirtyAge: state.OldestDirtyAge,
	}, nil
}

// ActiveWorkSummarySourceSHA256 returns the hex SHA-256 of the exact
// active-work summary statement text this binary runs. The periodic status
// summary writer stores it with every model row and the summary reader
// compares it with its own value: a mismatch means the row came from another
// statement (a rolling upgrade), so the reader falls back to the live
// statement instead of decoding rows it did not produce (#7009).
func ActiveWorkSummarySourceSHA256() string {
	digest := sha256.Sum256([]byte(ActiveWorkSummaryQuery))
	return hex.EncodeToString(digest[:])
}

// ReadActiveWorkSummaryEntries runs the active-work summary statement, byte
// for byte the one the live status read runs, with asOf as $1, and returns
// its rows in statement order as status summary entries for the read model
// writer (#7009). Every row is first decoded with the live read's own
// decoder, so a row the reader could not decode is returned as an error and
// never stored. An empty result is an empty, non-nil slice.
func ReadActiveWorkSummaryEntries(ctx context.Context, queryer db.Queryer, asOf time.Time) ([]summary.Entry, error) {
	rows, err := queryer.QueryContext(ctx, ActiveWorkSummaryQuery, asOf.UTC())
	if err != nil {
		return nil, fmt.Errorf("read active work summary entries: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var decoded ActiveWorkSummary
	entries := []summary.Entry{}
	for rows.Next() {
		var entry summary.Entry
		if err := rows.Scan(&entry.Section, &entry.Ordinal, &entry.JSON); err != nil {
			return nil, fmt.Errorf("read active work summary entries: %w", err)
		}
		if err := decoded.Add(entry.Section, entry.JSON); err != nil {
			return nil, fmt.Errorf("read active work summary entries %s row %d: %w", entry.Section, entry.Ordinal, err)
		}
		entries = append(entries, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read active work summary entries: %w", err)
	}
	return entries, nil
}
