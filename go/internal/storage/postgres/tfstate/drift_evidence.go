// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	tfconfigstate "github.com/eshu-hq/eshu/go/internal/contract/drift/tf"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	tfstatebackend "github.com/eshu-hq/eshu/go/internal/tfstate/resolver"
)

// PostgresDriftEvidenceLoader builds the per-address join the drift handler
// classifier consumes from four durable fact inputs:
//
//  1. Config-side parsed-HCL terraform_resources for anchor.ScopeID + CommitID.
//  2. Active terraform_state_resource rows for the state-snapshot scope.
//  3. Prior-generation terraform_state_resource rows when active serial > 0
//     and both snapshots carry lineage (enables removed_from_state).
//  4. Prior-config-snapshot addresses from the most recent PriorConfigDepth
//     repo-snapshot generations (activates removed_from_config).
//
// Emits one AddressedRow per address present in any input; classify.go filters
// aligned rows downstream. Leaf-value encoding must stay byte-identical between
// configRowFromParserEntry (drift_evidence_config_row.go) and
// flattenStateAttributes (drift_evidence_state_row.go) — see CoerceJSONString
// for the per-type contract and the float64 scientific-notation hazard.
// Operator-imported addresses never declared within the PriorConfigDepth window
// stay outside the prior-config set and surface as added_in_state (conservative
// outside-window fallback).
type PostgresDriftEvidenceLoader struct {
	DB db.Queryer
	// Tracer wraps LoadDriftEvidence in one span; optional (nil disables).
	Tracer trace.Tracer
	// Logger receives WARN logs on state-resource decode failures and missing
	// snapshot lineage/serial metadata, plus prior-config walk INFO logs.
	// Optional; nil drops logs.
	Logger *slog.Logger
	// PriorConfigDepth bounds the prior-generation walk (default 10 when <= 0;
	// set from ESHU_DRIFT_PRIOR_CONFIG_DEPTH in cmd/reducer).
	PriorConfigDepth int
	// Instruments reports unresolved module calls on
	// eshu_dp_drift_unresolved_module_calls_total. Optional; nil is a no-op.
	Instruments *telemetry.Instruments
	// OverlaidConfig, when non-nil, replaces the active-only current-config
	// load with the delta-overlay reader (issue #10006); nil keeps single-gen.
	OverlaidConfig func(ctx context.Context, scopeID, generationID string) (OverlaidConfig, error)
}

// LoadDriftEvidence implements tfconfigstate.DriftEvidenceLoader. The method
// returns one AddressedRow per address present in any of the four inputs;
// aligned addresses pass through and are filtered out downstream by the
// classifier rather than re-doing the classifier's dispatch order here.
//
// Failure modes:
//
//   - Missing terraform_state_snapshot fact (e.g. partial bootstrap) returns
//     ([], nil); the reducer handler logs the operator-actionable rejection.
//   - Active or prior snapshot missing lineage (NULL or empty) or serial (NULL)
//     logs a WARN (failure_class=state_snapshot_metadata_missing) and skips
//     prior-state comparison while still joining current state against config.
//   - Active snapshot with serial == 0 short-circuits prior-generation lookups.
//   - A prior snapshot whose lineage differs from the current generation's
//     marks every prior ResourceRow with LineageRotation = true so the
//     classifier suppresses removed_from_state (rotated state file).
func (l PostgresDriftEvidenceLoader) LoadDriftEvidence(
	ctx context.Context,
	stateScopeID string,
	anchor tfstatebackend.CommitAnchor,
) ([]tfconfigstate.AddressedRow, error) {
	if l.DB == nil {
		return nil, fmt.Errorf("drift evidence database is required")
	}
	stateScopeID = strings.TrimSpace(stateScopeID)
	if stateScopeID == "" {
		return nil, fmt.Errorf("state scope ID must not be blank")
	}
	configScopeID := strings.TrimSpace(anchor.ScopeID)
	configGenerationID := strings.TrimSpace(anchor.CommitID)
	if configScopeID == "" || configGenerationID == "" {
		return nil, fmt.Errorf("commit anchor must carry scope and commit id")
	}

	if l.Tracer != nil {
		var span trace.Span
		ctx, span = l.Tracer.Start(ctx, telemetry.SpanReducerDriftEvidenceLoad)
		defer span.End()
	}

	recorder := l.UnresolvedRecorder()
	var (
		prefixMap       modulePrefixMap
		configByAddress map[string]*tfconfigstate.ResourceRow
	)
	if l.OverlaidConfig != nil {
		overlaid, err := l.OverlaidConfig(ctx, configScopeID, configGenerationID)
		if err != nil {
			return nil, err
		}
		configByAddress = overlaid.byAddress
		prefixMap = overlaid.prefixMap
	} else {
		var err error
		var confidenceMap moduleResolutionConfidenceMap
		prefixMap, confidenceMap, err = l.BuildModulePrefixMap(ctx, configScopeID, configGenerationID, recorder)
		if err != nil {
			return nil, err
		}

		configByAddress, err = l.LoadConfigByAddress(ctx, configScopeID, configGenerationID, prefixMap, confidenceMap)
		if err != nil {
			return nil, err
		}
	}

	currentSnapshot, ok, err := l.loadActiveStateSnapshot(ctx, stateScopeID)
	if err != nil {
		return nil, err
	}
	if !ok {
		// No active state-snapshot fact yet; the join cannot run.
		return nil, nil
	}
	if !currentSnapshot.hasLineage() || !currentSnapshot.serialPresent {
		l.logIncompleteStateSnapshot(ctx, stateScopeID, "active", currentSnapshot)
	}

	stateByAddress, err := l.loadStateResources(ctx, stateScopeID, currentSnapshot.generationID, false)
	if err != nil {
		return nil, err
	}

	var priorByAddress map[string]*tfconfigstate.ResourceRow
	if currentSnapshot.serialPresent && currentSnapshot.serial > 0 && currentSnapshot.hasLineage() {
		priorSnapshot, priorOK, err := l.loadPriorStateSnapshot(ctx, stateScopeID, currentSnapshot.serial-1)
		if err != nil {
			return nil, err
		}
		if priorOK {
			if !priorSnapshot.hasLineage() || !priorSnapshot.serialPresent {
				l.logIncompleteStateSnapshot(ctx, stateScopeID, "prior", priorSnapshot)
			} else {
				lineageRotation := priorSnapshot.lineage != currentSnapshot.lineage
				priorByAddress, err = l.loadStateResources(ctx, stateScopeID, priorSnapshot.generationID, lineageRotation)
				if err != nil {
					return nil, err
				}
			}
		}
	}

	var priorConfigAddresses map[string]string
	if hasStateOnlyAddress(configByAddress, stateByAddress) {
		priorConfigAddresses, err = l.loadPriorConfigAddresses(ctx, configScopeID, configGenerationID, prefixMap, recorder)
		if err != nil {
			return nil, err
		}
	}

	merged := mergeDriftRows(configByAddress, stateByAddress, priorByAddress, priorConfigAddresses)
	l.logPriorConfigWalk(ctx, configScopeID, configGenerationID, priorConfigAddresses, merged)
	return merged, nil
}

// snapshotMetadata captures the lineage/serial/generation_id of one
// terraform_state_snapshot fact, preserving SQL NULL presence separately
// from empty-string lineage or serial == 0.
type snapshotMetadata struct {
	lineage        string
	lineagePresent bool
	serial         int64
	serialPresent  bool
	generationID   string
}

func (m snapshotMetadata) hasLineage() bool {
	return m.lineagePresent && strings.TrimSpace(m.lineage) != ""
}

func (m snapshotMetadata) lineageState() string {
	if !m.lineagePresent {
		return "null"
	}
	if strings.TrimSpace(m.lineage) == "" {
		return "empty"
	}
	return "present"
}

// LoadConfigByAddress returns the config resource rows for one scope
// generation keyed by canonical address, so the drift classifier can join
// config against state. Exported for the aws drift-evidence consumer in the
// parent package.
func (l PostgresDriftEvidenceLoader) LoadConfigByAddress(
	ctx context.Context,
	scopeID string,
	generationID string,
	prefixMap modulePrefixMap,
	confidenceMap moduleResolutionConfidenceMap,
) (map[string]*tfconfigstate.ResourceRow, error) {
	rows, err := l.DB.QueryContext(ctx, listConfigResourcesForCommitQuery, scopeID, generationID)
	if err != nil {
		return nil, fmt.Errorf("list config terraform_resources: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := map[string]*tfconfigstate.ResourceRow{}
	for rows.Next() {
		var raw []byte
		// relative_path is scanned in lockstep with the query; plain
		// addressing keys off entry `path` (emitConfigRowsForEntry), and
		// the subdir variant is the consumer that needs relative_path.
		var relativePath string
		if err := rows.Scan(&raw, &relativePath); err != nil {
			return nil, fmt.Errorf("scan config terraform_resources: %w", err)
		}
		_ = relativePath
		entries, err := decodeJSONArray(raw, "terraform_resources")
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			emitConfigRowsForEntry(entry, prefixMap, confidenceMap, out)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate config terraform_resources: %w", err)
	}
	return out, nil
}

// emitConfigRowsForEntry projects one parser-emitted terraform_resources entry
// into one or more ResourceRow values keyed by canonical address using
// longest-prefix module matching (0 prefixes -> root `<type>.<name>`,
// N prefixes -> 1->N fan-out, first-write-wins on duplicate address).
// ModuleResolutionReason is derived from moduleResolutionReasonForEntry by
// comparing match depths (drift_evidence_module_confidence.go); fan-out stays
// here so configRowFromParserEntry remains strictly 1:1.
func emitConfigRowsForEntry(
	entry map[string]any,
	prefixMap modulePrefixMap,
	confidenceMap moduleResolutionConfidenceMap,
	out map[string]*tfconfigstate.ResourceRow,
) {
	entryPath := strings.TrimSpace(CoerceJSONString(entry["path"]))
	prefixes, prefixDepth := prefixMap.modulePrefixForPathWithDepth(entryPath)
	moduleResolutionReason := moduleResolutionReasonForEntry(confidenceMap, entryPath, prefixDepth)
	if len(prefixes) == 0 {
		prefixes = []string{""}
	}
	for _, prefix := range prefixes {
		row, ok := configRowFromParserEntry(entry, prefix, moduleResolutionReason)
		if !ok {
			return
		}
		if _, exists := out[row.Address]; !exists {
			out[row.Address] = row
		}
	}
}

// UnresolvedRecorder returns the recorder the loader uses for module-call
// fallbacks. When Instruments is wired, the recorder both increments
// DriftUnresolvedModuleCalls and emits a structured log per call so
// operators have a per-intent signal outside metrics. When Instruments is
// nil (early bootstrap, fixtures without telemetry), the recorder is a
// no-op so the loader stays operable.
func (l PostgresDriftEvidenceLoader) UnresolvedRecorder() unresolvedRecorder {
	if l.Instruments == nil || l.Instruments.DriftUnresolvedModuleCalls == nil {
		return nopUnresolvedRecorder{}
	}
	return loggingUnresolvedRecorder{
		counter: l.Instruments.DriftUnresolvedModuleCalls,
		logger:  l.Logger,
	}
}

// loggingUnresolvedRecorder forwards every record call to the OTEL counter
// and (optionally) to the structured logger. Wraps the counter in a typed
// adapter so test paths can substitute a stub recorder without faking the
// OTEL surface.
//
// The log line is emitted at DEBUG (matching the first-wins truncation log
// in drift_evidence_state_row.go:110) because repos with many
// module blocks would otherwise flood steady-state output: the counter
// eshu_dp_drift_unresolved_module_calls_total{reason} is the operator-
// visible signal, and the per-call log is a diagnostic detail discoverable
// when an operator turns debug logging up.
type loggingUnresolvedRecorder struct {
	counter metric.Int64Counter
	logger  *slog.Logger
}

func (r loggingUnresolvedRecorder) record(ctx context.Context, reason string) {
	r.counter.Add(ctx, 1, metric.WithAttributes(
		attribute.String(telemetry.MetricDimensionDriftUnresolvedModuleReason, reason),
	))
	if r.logger != nil {
		r.logger.LogAttrs(
			ctx, slog.LevelDebug, "drift evidence loader skipped unresolvable module call",
			slog.String(telemetry.LogKeyFailureClass, reason),
		)
	}
}

func scanStateSnapshotMetadata(rows db.Rows, role string) (snapshotMetadata, bool, error) {
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return snapshotMetadata{}, false, fmt.Errorf("iterate %s state snapshot: %w", role, err)
		}
		return snapshotMetadata{}, false, nil
	}
	var lineage sql.NullString
	var serial sql.NullInt64
	var generationID string
	if err := rows.Scan(&lineage, &serial, &generationID); err != nil {
		return snapshotMetadata{}, false, fmt.Errorf("scan %s state snapshot: %w", role, err)
	}
	if err := rows.Err(); err != nil {
		return snapshotMetadata{}, false, fmt.Errorf("iterate %s state snapshot: %w", role, err)
	}
	return snapshotMetadata{
		lineage:        lineage.String,
		lineagePresent: lineage.Valid,
		serial:         serial.Int64,
		serialPresent:  serial.Valid,
		generationID:   generationID,
	}, true, nil
}

func (l PostgresDriftEvidenceLoader) loadActiveStateSnapshot(
	ctx context.Context,
	scopeID string,
) (snapshotMetadata, bool, error) {
	rows, err := l.DB.QueryContext(ctx, activeStateSnapshotMetadataQuery, scopeID)
	if err != nil {
		return snapshotMetadata{}, false, fmt.Errorf("read active state snapshot: %w", err)
	}
	defer func() { _ = rows.Close() }()
	return scanStateSnapshotMetadata(rows, "active")
}

func (l PostgresDriftEvidenceLoader) loadPriorStateSnapshot(
	ctx context.Context,
	scopeID string,
	priorSerial int64,
) (snapshotMetadata, bool, error) {
	rows, err := l.DB.QueryContext(ctx, priorStateSnapshotMetadataQuery, scopeID, priorSerial)
	if err != nil {
		return snapshotMetadata{}, false, fmt.Errorf("read prior state snapshot: %w", err)
	}
	defer func() { _ = rows.Close() }()
	return scanStateSnapshotMetadata(rows, "prior")
}

func (l PostgresDriftEvidenceLoader) loadStateResources(
	ctx context.Context,
	scopeID string,
	generationID string,
	lineageRotation bool,
) (map[string]*tfconfigstate.ResourceRow, error) {
	rows, err := l.DB.QueryContext(ctx, listStateResourcesForGenerationQuery, scopeID, generationID)
	if err != nil {
		return nil, fmt.Errorf("list state terraform_state_resource: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := map[string]*tfconfigstate.ResourceRow{}
	for rows.Next() {
		var address sql.NullString
		var payload []byte
		if err := rows.Scan(&address, &payload); err != nil {
			return nil, fmt.Errorf("scan state terraform_state_resource: %w", err)
		}
		row, ok := stateRowFromCollectorPayload(ctx, l.Logger, address.String, payload, lineageRotation)
		if !ok {
			l.logDecodeFailure(ctx, scopeID, generationID, address.String)
			continue
		}
		out[row.Address] = row
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate state terraform_state_resource: %w", err)
	}
	return out, nil
}

// logIncompleteStateSnapshot surfaces a terraform_state_snapshot missing
// lineage (NULL or empty) or serial (NULL) so operators can spot stale
// pre-PR-#15 satellite generations. Optional; nil drops logs.
func (l PostgresDriftEvidenceLoader) logIncompleteStateSnapshot(
	ctx context.Context, scopeID, role string, meta snapshotMetadata,
) {
	if l.Logger == nil {
		return
	}
	l.Logger.LogAttrs(
		ctx, slog.LevelWarn, "drift evidence loader encountered state snapshot with missing metadata",
		slog.String(telemetry.LogKeyScopeID, scopeID),
		slog.String(telemetry.LogKeyGenerationID, meta.generationID),
		slog.String("snapshot.role", role),
		slog.String("snapshot.lineage_state", meta.lineageState()),
		slog.Bool("snapshot.serial_present", meta.serialPresent),
		slog.String(telemetry.LogKeyFailureClass, "state_snapshot_metadata_missing"),
	)
}

// logDecodeFailure surfaces a corrupt state-resource payload as an
// operator-actionable WARN log. A decode failure indicates real corruption
// or a payload schema break in the collector pipeline upstream; the loader
// skips the row to keep the join bounded, but the row is real drift evidence
// that has gone dark. Without the log, the corruption is invisible.
//
// The loader deliberately continues past a decode failure rather than
// propagating it: drift detection is best-effort observability over
// committed facts, not a transactional invariant. One corrupt payload in a
// scope of thousands must not disable drift classification for every other
// address; the structured log gives operators the signal to remediate the
// corrupt fact while the rest of the join still runs. Reducer handlers that
// own transactional truth (e.g. canonical materialization) propagate
// upstream errors instead — drift does not, by design. Optional; nil drops logs.
func (l PostgresDriftEvidenceLoader) logDecodeFailure(ctx context.Context, scopeID, generationID, address string) {
	if l.Logger == nil {
		return
	}
	l.Logger.LogAttrs(
		ctx, slog.LevelWarn, "drift evidence loader skipped state resource",
		slog.String(telemetry.LogKeyScopeID, scopeID),
		slog.String(telemetry.LogKeyGenerationID, generationID),
		slog.String("state.address", address),
		slog.String(telemetry.LogKeyFailureClass, "state_resource_payload_decode"),
	)
}

// logPriorConfigWalk emits one INFO log per drift intent summarizing the
// prior-config walk that powers removed_from_config detection. Cardinality is
// per-intent (low); address-level detail stays out of metric labels, since
// they must stay low-cardinality. Optional; nil logger drops the line.
func (l PostgresDriftEvidenceLoader) logPriorConfigWalk(
	ctx context.Context,
	scopeID string,
	generationID string,
	priorConfig map[string]string,
	merged []tfconfigstate.AddressedRow,
) {
	if l.Logger == nil {
		return
	}
	stateOnly := 0
	promoted := 0
	for _, row := range merged {
		if row.Config == nil && row.State != nil {
			stateOnly++
			if row.State.PreviouslyDeclaredInConfig {
				promoted++
			}
		}
	}
	l.Logger.LogAttrs(
		ctx, slog.LevelInfo, "drift evidence loader walked prior config generations",
		slog.String(telemetry.LogKeyScopeID, scopeID),
		slog.String(telemetry.LogKeyGenerationID, generationID),
		slog.Int(telemetry.LogKeyDriftPriorConfigDepth, l.effectivePriorConfigDepth()),
		slog.Int(telemetry.LogKeyDriftPriorConfigAddresses, len(priorConfig)),
		slog.Int(telemetry.LogKeyDriftStateOnlyAddresses, stateOnly),
		slog.Int(telemetry.LogKeyDriftAddressesPromoted, promoted),
	)
}

// hasStateOnlyAddress, mergeDriftRows, decodeJSONArray, and CoerceJSONString
// were hoisted to drift_evidence_helpers.go (issue #169) to keep this
// loader file under the repo's 500-line cap after the module-aware-join
// extension.
