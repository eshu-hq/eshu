// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strings"
	"time"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu/go/internal/collector"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// HostScopeCursorKey is the per-claim Request.Config key carrying a scope's
// durable cursor state to opted-in collector extensions. Static activation
// config must not define it while Config.ScopeCursorStore is wired, and the
// host omits the key on cursor miss so non-opted-in satellites observe a
// byte-identical request.
const HostScopeCursorKey = "host_scope_cursor"

const (
	maxScopeCursorValueBytes        = 4096
	maxScopeCursorETagBytes         = 512
	maxScopeCursorSerialBytes       = 256
	maxScopeCursorMetadataEntries   = 16
	maxScopeCursorMetadataKeyBytes  = 64
	maxScopeCursorMetadataValBytes  = 256
	maxScopeCursorMetadataJSONBytes = 4096
)

var errSingleCallCursorUnsupported = errors.New(
	"extension result carries a cursor envelope but the runner does not support paged cursor results",
)

// ScopeCursorState is the durable per-scope cursor snapshot returned by
// ScopeCursorStore.GetScopeCursor and injected into Request.Config under
// HostScopeCursorKey when present.
type ScopeCursorState struct {
	CursorValue string
	ETag        string
	Serial      string
	WatermarkAt *time.Time
	Metadata    map[string]string
	CASVersion  int64
	UpdatedAt   time.Time
}

// ScopeCursorUpdate is the optional additive top-level "cursor" JSON object
// emitted on a single-shot collector-sdk/v1alpha1 result or the final page of a
// collector-sdk/v1alpha3 result decoded by a PagedRunner (ProcessRunner /
// OCIRunner). Legacy non-paged RunCollector fails closed on "cursor".
type ScopeCursorUpdate struct {
	CursorValue string            `json:"cursor_value,omitempty"`
	ETag        string            `json:"etag,omitempty"`
	Serial      string            `json:"serial,omitempty"`
	WatermarkAt string            `json:"watermark_at,omitempty"`
	Metadata    map[string]string `json:"metadata,omitempty"`
	Hold        bool              `json:"hold,omitempty"`
}

// ScopeCursorCommit is the validated, host-normalized cursor update handed to
// ScopeCursorStore.CompareAndAdvanceWriter.
type ScopeCursorCommit struct {
	CursorValue  string
	ETag         string
	Serial       string
	WatermarkAt  *time.Time
	Metadata     map[string]string
	GenerationID string
	Outcome      string
	ObservedAt   time.Time
}

// ScopeCursorWriteOptions configures CAS-conflict handling and telemetry
// callbacks for ScopeCursorStore writers.
type ScopeCursorWriteOptions struct {
	// AllowCASConflictHold causes a stale-version CAS conflict to hold the
	// newer stored cursor untouched and return nil rather than failing the
	// transaction. Set true for unchanged short-circuit and freshness-hint
	// skip writes; false for complete/partial fact commits.
	AllowCASConflictHold bool
	// OnCASConflict, when non-nil, is called when CompareAndAdvance or
	// TouchUnchanged encounters a stale cas_version so the host emits
	// eshu_dp_collector_cursor_decisions_total{outcome="cas_conflict"}.
	OnCASConflict func(context.Context)
	// OnApplied, when non-nil, is called after the cursor write applies inside
	// the commit transaction.
	OnApplied func(context.Context)
}

// ScopeCursorStore is the narrow host port for durable per-scope collector
// cursors (collector_scope_cursors). Production wiring adapts
// storage/postgres/collectorcursor to this interface without coupling
// extensionhost to Postgres directly.
type ScopeCursorStore interface {
	GetScopeCursor(ctx context.Context, instanceID string, kind scope.CollectorKind, scopeID string) (ScopeCursorState, bool, error)
	CompareAndAdvanceWriter(instanceID string, kind scope.CollectorKind, scopeID string, expectedVersion int64, update ScopeCursorCommit, opts ScopeCursorWriteOptions) collector.GenerationStateWriter
	TouchUnchangedWriter(instanceID string, kind scope.CollectorKind, scopeID string, expectedVersion int64, generationID string, observedAt time.Time, opts ScopeCursorWriteOptions) collector.GenerationStateWriter
}

type scopeCursorLookup struct {
	state ScopeCursorState
	found bool
}

// validateReservedConfigKeys fails Source construction closed whenever static
// activation config defines a host-owned per-claim key whose provider or store
// is wired. Error messages name only the key, never the configured value.
func validateReservedConfigKeys(config Config) error {
	if config.DerivedTargetResolver != nil {
		if _, reserved := config.Config[HostDerivedTargetKey]; reserved {
			return fmt.Errorf("extension config must not define %q when a derived target resolver is set", HostDerivedTargetKey)
		}
	}
	if config.TokenProvider != nil {
		if _, reserved := config.Config[HostMintedGitHubTokenKey]; reserved {
			return fmt.Errorf("extension config must not define %q when a host token provider is set", HostMintedGitHubTokenKey)
		}
	}
	if config.ScopeCursorStore != nil {
		if _, reserved := config.Config[HostScopeCursorKey]; reserved {
			return fmt.Errorf("extension config must not define %q when a scope cursor store is set", HostScopeCursorKey)
		}
	}
	return nil
}

// loadScopeCursor fetches the scope's stored cursor before satellite launch,
// returning the wire config object on hit or nil on miss. Store errors wrap
// ErrScopeCursorRead so nextClaimed fails retryable before launch.
func (s *Source) loadScopeCursor(ctx context.Context, item workflow.WorkItem) (scopeCursorLookup, map[string]any, error) {
	if s.scopeCursorStore == nil {
		return scopeCursorLookup{}, nil, nil
	}
	state, found, err := s.scopeCursorStore.GetScopeCursor(ctx, s.collectorInstanceID, item.CollectorKind, item.ScopeID)
	if err != nil {
		return scopeCursorLookup{}, nil, fmt.Errorf("%w: %w", ErrScopeCursorRead, err)
	}
	if !found {
		s.recordScopeCursorDecision(ctx, item.CollectorKind, telemetry.CollectorCursorOutcomeMiss)
		return scopeCursorLookup{}, nil, nil
	}
	s.recordScopeCursorDecision(ctx, item.CollectorKind, telemetry.CollectorCursorOutcomeInjected)
	return scopeCursorLookup{state: state, found: true}, scopeCursorConfigValue(state), nil
}

func scopeCursorConfigValue(state ScopeCursorState) map[string]any {
	value := map[string]any{
		"cas_version": state.CASVersion,
	}
	if state.CursorValue != "" {
		value["cursor_value"] = state.CursorValue
	}
	if state.ETag != "" {
		value["etag"] = state.ETag
	}
	if state.Serial != "" {
		value["serial"] = state.Serial
	}
	if state.WatermarkAt != nil && !state.WatermarkAt.IsZero() {
		value["watermark_at"] = state.WatermarkAt.UTC().Format(time.RFC3339Nano)
	}
	if len(state.Metadata) > 0 {
		value["metadata"] = maps.Clone(state.Metadata)
	}
	if !state.UpdatedAt.IsZero() {
		value["updated_at"] = state.UpdatedAt.UTC().Format(time.RFC3339Nano)
	}
	return value
}

// rejectCursorEnvelope fails a legacy single-call result carrying a top-level
// "cursor" field terminal with FailureClassInvalidResult, mirroring
// rejectPageEnvelope without echoing any raw cursor bytes.
func rejectCursorEnvelope(raw *json.RawMessage) error {
	if raw == nil {
		return nil
	}
	return extensionFailure{
		class:    FailureClassInvalidResult,
		terminal: true,
		cause:    errSingleCallCursorUnsupported,
	}
}

// validateScopeCursorUpdate enforces the bounded cursor wire contract without
// ever echoing raw satellite-supplied cursor values in error messages.
func validateScopeCursorUpdate(update *ScopeCursorUpdate) (*time.Time, error) {
	if update == nil {
		return nil, nil
	}
	if update.Hold {
		if update.CursorValue != "" || update.ETag != "" || update.Serial != "" || update.WatermarkAt != "" || len(update.Metadata) > 0 {
			return nil, errors.New("cursor update with hold=true must not carry cursor advance fields")
		}
		return nil, nil
	}
	if err := validateScopeCursorStrings(update); err != nil {
		return nil, err
	}
	watermark, err := parseScopeCursorWatermark(update.WatermarkAt)
	if err != nil {
		return nil, err
	}
	if err := validateScopeCursorMetadata(update.Metadata); err != nil {
		return nil, err
	}
	if strings.TrimSpace(update.CursorValue) == "" && strings.TrimSpace(update.ETag) == "" &&
		strings.TrimSpace(update.Serial) == "" && watermark == nil {
		return nil, errors.New("cursor update with hold=false requires at least one of cursor_value, etag, serial, or watermark_at")
	}
	return watermark, nil
}

func validateScopeCursorStrings(update *ScopeCursorUpdate) error {
	if len(update.CursorValue) > maxScopeCursorValueBytes {
		return fmt.Errorf("cursor.cursor_value exceeds %d bytes", maxScopeCursorValueBytes)
	}
	if strings.IndexByte(update.CursorValue, 0) >= 0 {
		return errors.New("cursor.cursor_value must not contain NUL bytes")
	}
	if len(update.ETag) > maxScopeCursorETagBytes {
		return fmt.Errorf("cursor.etag exceeds %d bytes", maxScopeCursorETagBytes)
	}
	if strings.ContainsAny(update.ETag, "\x00\r\n") {
		return errors.New("cursor.etag must not contain CR, LF, or NUL bytes")
	}
	if len(update.Serial) > maxScopeCursorSerialBytes {
		return fmt.Errorf("cursor.serial exceeds %d bytes", maxScopeCursorSerialBytes)
	}
	if strings.ContainsAny(update.Serial, "\x00\r\n") {
		return errors.New("cursor.serial must not contain CR, LF, or NUL bytes")
	}
	return nil
}

func parseScopeCursorWatermark(raw string) (*time.Time, error) {
	if raw == "" {
		return nil, nil
	}
	if strings.ContainsAny(raw, "\x00\r\n") {
		return nil, errors.New("cursor.watermark_at must be a valid RFC3339 timestamp")
	}
	parsed, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return nil, errors.New("cursor.watermark_at must be a valid RFC3339 timestamp")
	}
	utc := parsed.UTC()
	return &utc, nil
}

func validateScopeCursorMetadata(metadata map[string]string) error {
	if len(metadata) == 0 {
		return nil
	}
	if len(metadata) > maxScopeCursorMetadataEntries {
		return fmt.Errorf("cursor.metadata exceeds %d entries", maxScopeCursorMetadataEntries)
	}
	for k, v := range metadata {
		if len(k) == 0 || len(k) > maxScopeCursorMetadataKeyBytes {
			return fmt.Errorf("cursor.metadata key must be 1..%d bytes", maxScopeCursorMetadataKeyBytes)
		}
		if strings.IndexByte(k, 0) >= 0 {
			return errors.New("cursor.metadata key must not contain NUL bytes")
		}
		if len(v) > maxScopeCursorMetadataValBytes {
			return fmt.Errorf("cursor.metadata value exceeds %d bytes", maxScopeCursorMetadataValBytes)
		}
		if strings.IndexByte(v, 0) >= 0 {
			return errors.New("cursor.metadata value must not contain NUL bytes")
		}
	}
	encoded, err := json.Marshal(metadata)
	if err != nil {
		return errors.New("cursor.metadata cannot be JSON-encoded")
	}
	if len(encoded) > maxScopeCursorMetadataJSONBytes {
		return fmt.Errorf("cursor.metadata compact JSON exceeds %d bytes", maxScopeCursorMetadataJSONBytes)
	}
	return nil
}

// validatePageScopeCursor enforces page placement, result state, and payload
// bounds for an optional top-level "cursor" field on a paged satellite call.
func (s *Source) validatePageScopeCursor(ctx context.Context, collectorKind string, call CallResult) error {
	if call.Cursor == nil {
		return nil
	}
	invalid := func(cause error) error {
		s.recordScopeCursorDecision(ctx, scope.CollectorKind(collectorKind), telemetry.CollectorCursorOutcomeInvalidCursor)
		return extensionFailure{
			class:    FailureClassInvalidResult,
			terminal: true,
			cause:    cause,
		}
	}
	if call.Page != nil && call.Page.More {
		return invalid(errors.New("extension result must not carry a cursor on an intermediate page"))
	}
	switch call.Result.State {
	case sdkcollector.ResultComplete, sdkcollector.ResultPartial, sdkcollector.ResultUnchanged:
	case sdkcollector.ResultRetryable, sdkcollector.ResultTerminal:
		return invalid(errors.New("extension result must not carry a cursor on a retryable or terminal result"))
	default:
		return invalid(errors.New("extension result must not carry a cursor on an unsupported result state"))
	}
	if _, err := validateScopeCursorUpdate(call.Cursor); err != nil {
		return invalid(err)
	}
	return nil
}

// rejectFailureScopeCursor is a defense-in-depth guard ensuring a retryable or
// terminal result carrying a cursor never proceeds without terminal rejection.
func (s *Source) rejectFailureScopeCursor(ctx context.Context, item workflow.WorkItem, cursor *ScopeCursorUpdate) error {
	if cursor == nil {
		return nil
	}
	s.recordScopeCursorDecision(ctx, item.CollectorKind, telemetry.CollectorCursorOutcomeInvalidCursor)
	return extensionFailure{
		class:    FailureClassInvalidResult,
		terminal: true,
		cause:    errors.New("extension result must not carry a cursor on a retryable or terminal result"),
	}
}

// armFreshnessSkipCursorWriter builds the claim-fenced cursor writer for
// unchanged cursor updates and CollectedGeneration.FreshnessSkipStateWriter.
// Returns nil when unwired, cursor is nil, or hold is true.
func (s *Source) armFreshnessSkipCursorWriter(item workflow.WorkItem, result sdkcollector.Result, lookup scopeCursorLookup, cursor *ScopeCursorUpdate) collector.GenerationStateWriter {
	if s.scopeCursorStore == nil || cursor == nil || cursor.Hold {
		return nil
	}
	commit, ok := s.buildScopeCursorCommit(item, result, sdkcollector.ResultUnchanged, cursor)
	if !ok {
		return nil
	}
	opts := s.scopeCursorWriteOptions(item.CollectorKind, true)
	if !lookup.found || !scopeCursorFieldsEqual(lookup.state, commit) {
		return s.scopeCursorStore.CompareAndAdvanceWriter(
			s.collectorInstanceID, item.CollectorKind, item.ScopeID, expectedCursorVersion(lookup), commit, opts,
		)
	}
	return s.scopeCursorStore.TouchUnchangedWriter(
		s.collectorInstanceID, item.CollectorKind, item.ScopeID, expectedCursorVersion(lookup), commit.GenerationID, commit.ObservedAt, opts,
	)
}

func (s *Source) armUnchangedScopeCursorWriter(ctx context.Context, item workflow.WorkItem, result sdkcollector.Result, lookup scopeCursorLookup, cursor *ScopeCursorUpdate, collected *collector.CollectedGeneration) {
	if s.scopeCursorStore == nil {
		return
	}
	if cursor != nil && !cursor.Hold {
		collected.StateWriter = chainStateWriters(collected.StateWriter, s.armFreshnessSkipCursorWriter(item, result, lookup, cursor))
		s.recordScopeCursorDecision(ctx, item.CollectorKind, telemetry.CollectorCursorOutcomeUnchangedShortCircuit)
		return
	}
	if lookup.found {
		genID, observedAt := s.scopeCursorGenerationMeta(item, result)
		opts := s.scopeCursorWriteOptions(item.CollectorKind, true)
		writer := s.scopeCursorStore.TouchUnchangedWriter(
			s.collectorInstanceID, item.CollectorKind, item.ScopeID, expectedCursorVersion(lookup), genID, observedAt, opts,
		)
		collected.StateWriter = chainStateWriters(collected.StateWriter, writer)
	}
	if cursor != nil && cursor.Hold {
		s.recordScopeCursorDecision(ctx, item.CollectorKind, telemetry.CollectorCursorOutcomeHeld)
		return
	}
	s.recordScopeCursorDecision(ctx, item.CollectorKind, telemetry.CollectorCursorOutcomeUnchangedShortCircuit)
}

func (s *Source) armCollectedScopeCursorWriter(ctx context.Context, item workflow.WorkItem, result sdkcollector.Result, lookup scopeCursorLookup, cursor *ScopeCursorUpdate, collected *collector.CollectedGeneration) {
	if s.scopeCursorStore == nil || cursor == nil {
		return
	}
	if cursor.Hold {
		s.recordScopeCursorDecision(ctx, item.CollectorKind, telemetry.CollectorCursorOutcomeHeld)
		return
	}
	commit, ok := s.buildScopeCursorCommit(item, result, result.State, cursor)
	if !ok {
		return
	}
	opts := s.scopeCursorWriteOptions(item.CollectorKind, false)
	writer := s.scopeCursorStore.CompareAndAdvanceWriter(
		s.collectorInstanceID, item.CollectorKind, item.ScopeID, expectedCursorVersion(lookup), commit, opts,
	)
	collected.StateWriter = chainStateWriters(collected.StateWriter, writer)
	collected.FreshnessSkipStateWriter = chainStateWriters(
		collected.FreshnessSkipStateWriter,
		s.armFreshnessSkipCursorWriter(item, result, lookup, cursor),
	)
	s.recordScopeCursorDecision(ctx, item.CollectorKind, telemetry.CollectorCursorOutcomeAdvanced)
}

func (s *Source) buildScopeCursorCommit(item workflow.WorkItem, result sdkcollector.Result, outcome sdkcollector.ResultState, cursor *ScopeCursorUpdate) (ScopeCursorCommit, bool) {
	watermark, err := validateScopeCursorUpdate(cursor)
	if err != nil || cursor == nil || cursor.Hold {
		return ScopeCursorCommit{}, false
	}
	genID, observedAt := s.scopeCursorGenerationMeta(item, result)
	var metadata map[string]string
	if len(cursor.Metadata) > 0 {
		metadata = maps.Clone(cursor.Metadata)
	}
	return ScopeCursorCommit{
		CursorValue:  cursor.CursorValue,
		ETag:         cursor.ETag,
		Serial:       cursor.Serial,
		WatermarkAt:  watermark,
		Metadata:     metadata,
		GenerationID: genID,
		Outcome:      string(outcome),
		ObservedAt:   observedAt,
	}, true
}

func (s *Source) scopeCursorGenerationMeta(item workflow.WorkItem, result sdkcollector.Result) (string, time.Time) {
	genID := strings.TrimSpace(result.Generation.ID)
	if genID == "" {
		genID = strings.TrimSpace(item.GenerationID)
	}
	observedAt := result.Generation.ObservedAt.UTC()
	if observedAt.IsZero() {
		observedAt = s.clock().UTC()
	}
	return genID, observedAt
}

func (s *Source) scopeCursorWriteOptions(kind scope.CollectorKind, allowCASConflictHold bool) ScopeCursorWriteOptions {
	return ScopeCursorWriteOptions{
		AllowCASConflictHold: allowCASConflictHold,
		OnCASConflict: func(ctx context.Context) {
			s.recordScopeCursorDecision(ctx, kind, telemetry.CollectorCursorOutcomeCASConflict)
		},
	}
}

func (s *Source) observeSingleCallCursorRejection(ctx context.Context, kind scope.CollectorKind, err error) {
	if errors.Is(err, errSingleCallCursorUnsupported) {
		s.recordScopeCursorDecision(ctx, kind, telemetry.CollectorCursorOutcomeInvalidCursor)
	}
}

func (s *Source) recordScopeCursorDecision(ctx context.Context, kind scope.CollectorKind, outcome string) {
	if s.instruments == nil {
		return
	}
	s.instruments.RecordCollectorCursorDecision(ctx, string(kind), outcome)
}

func expectedCursorVersion(lookup scopeCursorLookup) int64 {
	if !lookup.found {
		return 0
	}
	return lookup.state.CASVersion
}

func scopeCursorFieldsEqual(stored ScopeCursorState, commit ScopeCursorCommit) bool {
	return stored.CursorValue == commit.CursorValue &&
		stored.ETag == commit.ETag &&
		stored.Serial == commit.Serial &&
		sameOptionalTime(stored.WatermarkAt, commit.WatermarkAt) &&
		maps.Equal(stored.Metadata, commit.Metadata)
}

func sameOptionalTime(a, b *time.Time) bool {
	aZero := a == nil || a.IsZero()
	bZero := b == nil || b.IsZero()
	if aZero || bZero {
		return aZero && bZero
	}
	return a.Equal(*b)
}
