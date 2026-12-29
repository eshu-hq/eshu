// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cursor_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"sync"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu/go/internal/collector"
	"github.com/eshu-hq/eshu/go/internal/collector/extensionhost"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/collectorcursor"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/workflow"
	"github.com/eshu-hq/eshu/go/internal/workflow/component"
)

const (
	conformanceInstanceID = "conformance-tfstate-1"
	conformanceKind       = scope.CollectorTerraformState
	conformanceFactKind   = "terraform_state_snapshot"
)

// conformanceCursorAdapter mirrors cmd/collector-component-extension's thin
// ScopeCursorStore adapter over storage/postgres/collectorcursor.Store.
type conformanceCursorAdapter struct {
	store collectorcursor.Store
}

var _ extensionhost.ScopeCursorStore = conformanceCursorAdapter{}

func newConformanceCursorAdapter(database db.ExecQueryer) extensionhost.ScopeCursorStore {
	return conformanceCursorAdapter{store: collectorcursor.NewStore(database)}
}

func (a conformanceCursorAdapter) GetScopeCursor(
	ctx context.Context,
	instanceID string,
	kind scope.CollectorKind,
	scopeID string,
) (extensionhost.ScopeCursorState, bool, error) {
	cur, found, err := a.store.GetCursor(ctx, collectorcursor.Key{
		CollectorInstanceID: instanceID,
		CollectorKind:       string(kind),
		ScopeID:             scopeID,
	})
	if err != nil || !found {
		return extensionhost.ScopeCursorState{}, found, err
	}
	return extensionhost.ScopeCursorState{
		CursorValue: cur.CursorValue,
		ETag:        cur.ETag,
		Serial:      cur.Serial,
		WatermarkAt: cur.WatermarkAt,
		Metadata:    maps.Clone(cur.Metadata),
		CASVersion:  cur.CASVersion,
		UpdatedAt:   cur.UpdatedAt,
	}, true, nil
}

func (a conformanceCursorAdapter) CompareAndAdvanceWriter(
	instanceID string,
	kind scope.CollectorKind,
	scopeID string,
	expectedVersion int64,
	update extensionhost.ScopeCursorCommit,
	opts extensionhost.ScopeCursorWriteOptions,
) collector.GenerationStateWriter {
	key := collectorcursor.Key{
		CollectorInstanceID: instanceID,
		CollectorKind:       string(kind),
		ScopeID:             scopeID,
	}
	pgUpdate := collectorcursor.Update{
		CursorValue:  update.CursorValue,
		ETag:         update.ETag,
		Serial:       update.Serial,
		WatermarkAt:  update.WatermarkAt,
		Metadata:     maps.Clone(update.Metadata),
		GenerationID: update.GenerationID,
		Outcome:      collectorcursor.Outcome(update.Outcome),
		ObservedAt:   update.ObservedAt,
	}
	return func(ctx context.Context, exec collector.CommitExecutor) error {
		return collectorcursor.CompareAndAdvanceWriter(
			key, expectedVersion, pgUpdate, conformanceWriterOpts(ctx, opts)...,
		)(ctx, exec)
	}
}

func (a conformanceCursorAdapter) TouchUnchangedWriter(
	instanceID string,
	kind scope.CollectorKind,
	scopeID string,
	expectedVersion int64,
	generationID string,
	observedAt time.Time,
	opts extensionhost.ScopeCursorWriteOptions,
) collector.GenerationStateWriter {
	key := collectorcursor.Key{
		CollectorInstanceID: instanceID,
		CollectorKind:       string(kind),
		ScopeID:             scopeID,
	}
	return func(ctx context.Context, exec collector.CommitExecutor) error {
		return collectorcursor.TouchUnchangedWriter(
			key, expectedVersion, generationID, observedAt, conformanceWriterOpts(ctx, opts)...,
		)(ctx, exec)
	}
}

func conformanceWriterOpts(ctx context.Context, opts extensionhost.ScopeCursorWriteOptions) []collectorcursor.WriterOption {
	out := make([]collectorcursor.WriterOption, 0, 3)
	if opts.AllowCASConflictHold {
		out = append(out, collectorcursor.WithIgnoreCASConflict())
	}
	if opts.OnCASConflict != nil {
		out = append(out, collectorcursor.WithOnCASConflict(func() { opts.OnCASConflict(ctx) }))
	}
	if opts.OnApplied != nil {
		out = append(out, collectorcursor.WithOnSuccess(func(int64) { opts.OnApplied(ctx) }))
	}
	return out
}

func conformanceManifest() component.Manifest {
	return component.Manifest{
		APIVersion: "eshu.dev/v1alpha1",
		Kind:       "ComponentPackage",
		Metadata: component.Metadata{
			ID:        "dev.eshu.conformance.tfstate",
			Name:      "Terraform State Conformance",
			Publisher: "eshu-hq",
			Version:   "0.1.0",
		},
		Spec: component.Spec{
			CompatibleCore: ">=0.1.0",
			ComponentType:  component.ComponentTypeCollector,
			CollectorKinds: []string{string(conformanceKind)},
			Runtime: component.RuntimeContract{
				SDKProtocol: component.CollectorSDKProtocolV1Alpha3,
				Adapter:     component.RuntimeAdapterProcess,
			},
			Artifacts: []component.Artifact{{
				Platform: "linux/amd64",
				Image:    "ghcr.io/eshu-hq/tfstate-conformance@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			}},
			EmittedFacts: []component.FactFamily{{
				Kind:             conformanceFactKind,
				SchemaVersions:   []string{"1.0.0"},
				SourceConfidence: []string{"observed"},
			}},
			ConsumerContracts: component.ConsumerContracts{
				Reducer: component.ReducerContract{Phases: []string{"component_tfstate"}},
			},
			Telemetry: component.Telemetry{MetricsPrefix: "eshu_component_tfstate"},
		},
	}
}

func conformanceGrants(manifest component.Manifest, now time.Time) []component.ProducerGrant {
	expiry := time.Now().UTC().Add(24 * time.Hour)
	if candidate := now.UTC().Add(24 * time.Hour); candidate.After(expiry) {
		expiry = candidate
	}
	return []component.ProducerGrant{{
		ProducerID:     manifest.Metadata.ID,
		Version:        manifest.Metadata.Version,
		Kind:           conformanceFactKind,
		SchemaVersions: []string{"1.0.0"},
		Scope:          string(conformanceKind),
		ExpiresAt:      expiry,
	}}
}

func conformanceSDKFact(req extensionhost.Request, stableKey string, observedAt time.Time) sdkcollector.Fact {
	return sdkcollector.Fact{
		Kind:             conformanceFactKind,
		SchemaVersion:    "1.0.0",
		StableKey:        stableKey,
		SourceConfidence: sdkcollector.SourceConfidenceObserved,
		ObservedAt:       observedAt,
		SourceRef: sdkcollector.SourceRef{
			SourceSystem: req.Claim.SourceSystem,
			ScopeID:      req.Claim.Scope.ID,
			GenerationID: req.Claim.GenerationID,
			FactKey:      stableKey,
			URI:          "tfstate://" + req.Claim.Scope.ID,
			RecordID:     stableKey,
		},
		Payload: map[string]any{"serial": stableKey},
	}
}

func conformanceCompleteResult(req extensionhost.Request, observedAt time.Time, freshnessHint, stableKey string) sdkcollector.Result {
	return sdkcollector.Result{
		ProtocolVersion: req.ProtocolVersion,
		State:           sdkcollector.ResultComplete,
		Claim:           req.Claim,
		Generation: sdkcollector.Generation{
			ID:            req.Claim.GenerationID,
			ObservedAt:    observedAt,
			FreshnessHint: freshnessHint,
		},
		Facts:    []sdkcollector.Fact{conformanceSDKFact(req, stableKey, observedAt)},
		Statuses: []sdkcollector.Status{{Class: sdkcollector.StatusComplete, FactCount: 1}},
	}
}

func conformanceUnchangedResult(req extensionhost.Request, observedAt time.Time, freshnessHint string) sdkcollector.Result {
	return sdkcollector.Result{
		ProtocolVersion: req.ProtocolVersion,
		State:           sdkcollector.ResultUnchanged,
		Claim:           req.Claim,
		Generation: sdkcollector.Generation{
			ID:            req.Claim.GenerationID,
			ObservedAt:    observedAt,
			FreshnessHint: freshnessHint,
		},
		Statuses: []sdkcollector.Status{{Class: sdkcollector.StatusProgress, FactCount: 0}},
	}
}

type cursorMetricKey struct {
	kind    string
	outcome string
}

func newConformanceInstruments(t *testing.T) (*telemetry.Instruments, *sdkmetric.ManualReader) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst, err := telemetry.NewInstruments(provider.Meter("conformance-scope-cursor"))
	if err != nil {
		t.Fatalf("telemetry.NewInstruments(): %v", err)
	}
	return inst, reader
}

func readConformanceCursorMetrics(t *testing.T, reader *sdkmetric.ManualReader) map[cursorMetricKey]int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect(): %v", err)
	}
	out := make(map[cursorMetricKey]int64)
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "eshu_dp_collector_cursor_decisions_total" {
				continue
			}
			sum := m.Data.(metricdata.Sum[int64])
			for _, dp := range sum.DataPoints {
				var k cursorMetricKey
				for _, kv := range dp.Attributes.ToSlice() {
					switch string(kv.Key) {
					case telemetry.MetricDimensionCollectorKind:
						k.kind = kv.Value.AsString()
					case telemetry.MetricDimensionOutcome:
						k.outcome = kv.Value.AsString()
					}
				}
				out[k] += dp.Value
			}
		}
	}
	return out
}

// funcPagedRunner implements extensionhost.PagedRunner for deterministic
// satellite responses and concurrency barrier choreography.
type funcPagedRunner struct {
	mu       sync.Mutex
	requests []extensionhost.Request
	fn       func(context.Context, extensionhost.Request) (extensionhost.CallResult, error)
}

func (r *funcPagedRunner) RunCollector(ctx context.Context, req extensionhost.Request) (sdkcollector.Result, error) {
	call, err := r.RunPagedCollector(ctx, req)
	return call.Result, err
}

func (r *funcPagedRunner) RunPagedCollector(ctx context.Context, req extensionhost.Request) (extensionhost.CallResult, error) {
	r.mu.Lock()
	r.requests = append(r.requests, req)
	r.mu.Unlock()
	return r.fn(ctx, req)
}

// memCursorDB is a transactional in-memory SQL engine for collector_scope_cursors
// so fast conformance tests exercise the real collectorcursor.Store SQL + CAS
// + rollback behavior without external infrastructure.
type memCursorDB struct {
	mu      sync.Mutex
	cursors map[collectorcursor.Key]collectorcursor.Cursor
}

func newMemCursorDB() *memCursorDB {
	return &memCursorDB{cursors: make(map[collectorcursor.Key]collectorcursor.Cursor)}
}

func (m *memCursorDB) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	if query != collectorcursor.GetCursorQuery {
		return nil, fmt.Errorf("unexpected query in memCursorDB: %s", query)
	}
	key := collectorcursor.Key{
		CollectorInstanceID: args[0].(string),
		CollectorKind:       args[1].(string),
		ScopeID:             args[2].(string),
	}
	m.mu.Lock()
	cur, ok := m.cursors[key]
	m.mu.Unlock()
	if !ok {
		return &memCursorRows{}, nil
	}
	return &memCursorRows{row: &cur}, nil
}

func (m *memCursorDB) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return execCursorSQL(m.cursors, query, args...)
}

type memCursorTx struct {
	parent  *memCursorDB
	staged  map[collectorcursor.Key]collectorcursor.Cursor
	written bool
}

func (m *memCursorDB) beginCursorTx() *memCursorTx {
	m.mu.Lock()
	defer m.mu.Unlock()
	return &memCursorTx{parent: m, staged: maps.Clone(m.cursors)}
}

func (tx *memCursorTx) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	tx.written = true
	return execCursorSQL(tx.staged, query, args...)
}

func (tx *memCursorTx) commit() {
	if !tx.written {
		return
	}
	tx.parent.mu.Lock()
	defer tx.parent.mu.Unlock()
	tx.parent.cursors = tx.staged
}

func execCursorSQL(store map[collectorcursor.Key]collectorcursor.Cursor, query string, args ...any) (sql.Result, error) {
	switch query {
	case collectorcursor.InsertInitialCursorQuery:
		key := collectorcursor.Key{
			CollectorInstanceID: args[0].(string),
			CollectorKind:       args[1].(string),
			ScopeID:             args[2].(string),
		}
		if _, exists := store[key]; exists {
			return memSQLResult(0), nil
		}
		store[key] = buildMemCursor(key, 1, args[3:])
		return memSQLResult(1), nil
	case collectorcursor.CompareAndAdvanceCursorQuery:
		key := collectorcursor.Key{
			CollectorInstanceID: args[0].(string),
			CollectorKind:       args[1].(string),
			ScopeID:             args[2].(string),
		}
		expected := args[12].(int64)
		existing, exists := store[key]
		if !exists || existing.CASVersion != expected {
			return memSQLResult(0), nil
		}
		updated := buildMemCursor(key, expected+1, args[3:12])
		if updated.UpdatedAt.Before(existing.UpdatedAt) {
			updated.UpdatedAt = existing.UpdatedAt
		}
		if updated.LastUnchangedAt == nil {
			updated.LastUnchangedAt = existing.LastUnchangedAt
		}
		store[key] = updated
		return memSQLResult(1), nil
	case collectorcursor.TouchUnchangedCursorQuery:
		key := collectorcursor.Key{
			CollectorInstanceID: args[0].(string),
			CollectorKind:       args[1].(string),
			ScopeID:             args[2].(string),
		}
		observedAt := args[3].(time.Time).UTC()
		genID := args[4].(string)
		expected := args[5].(int64)
		existing, exists := store[key]
		if !exists || existing.CASVersion != expected {
			return memSQLResult(0), nil
		}
		if existing.LastUnchangedAt == nil || observedAt.After(*existing.LastUnchangedAt) {
			ts := observedAt
			existing.LastUnchangedAt = &ts
		}
		existing.LastGenerationID = genID
		existing.LastOutcome = collectorcursor.OutcomeUnchanged
		store[key] = existing
		return memSQLResult(1), nil
	default:
		return nil, fmt.Errorf("unexpected exec SQL in memCursorDB: %s", query)
	}
}

func buildMemCursor(key collectorcursor.Key, version int64, fields []any) collectorcursor.Cursor {
	cur := collectorcursor.Cursor{
		Key:              key,
		CursorValue:      fields[0].(string),
		ETag:             fields[1].(string),
		Serial:           fields[2].(string),
		CASVersion:       version,
		LastGenerationID: fields[5].(string),
		LastOutcome:      collectorcursor.Outcome(fields[6].(string)),
		UpdatedAt:        fields[7].(time.Time).UTC(),
	}
	if wm, ok := fields[3].(time.Time); ok {
		ts := wm.UTC()
		cur.WatermarkAt = &ts
	}
	var meta map[string]string
	_ = json.Unmarshal([]byte(fields[4].(string)), &meta)
	if len(meta) > 0 {
		cur.Metadata = meta
	}
	if lu, ok := fields[8].(time.Time); ok {
		ts := lu.UTC()
		cur.LastUnchangedAt = &ts
	}
	return cur
}

type memSQLResult int64

func (memSQLResult) LastInsertId() (int64, error)   { return 0, nil }
func (r memSQLResult) RowsAffected() (int64, error) { return int64(r), nil }

type memCursorRows struct {
	row  *collectorcursor.Cursor
	read bool
}

func (r *memCursorRows) Next() bool {
	if r.row == nil || r.read {
		return false
	}
	r.read = true
	return true
}

func (r *memCursorRows) Scan(dest ...any) error {
	c := r.row
	*dest[0].(*string) = c.Key.CollectorInstanceID
	*dest[1].(*string) = c.Key.CollectorKind
	*dest[2].(*string) = c.Key.ScopeID
	*dest[3].(*string) = c.CursorValue
	*dest[4].(*string) = c.ETag
	*dest[5].(*string) = c.Serial
	if c.WatermarkAt != nil {
		*dest[6].(*sql.NullTime) = sql.NullTime{Time: *c.WatermarkAt, Valid: true}
	}
	rawMeta, _ := json.Marshal(c.Metadata)
	if len(c.Metadata) == 0 {
		rawMeta = []byte("{}")
	}
	*dest[7].(*[]byte) = rawMeta
	*dest[8].(*int64) = c.CASVersion
	*dest[9].(*string) = c.LastGenerationID
	*dest[10].(*string) = string(c.LastOutcome)
	*dest[11].(*time.Time) = c.UpdatedAt
	if c.LastUnchangedAt != nil {
		*dest[12].(*sql.NullTime) = sql.NullTime{Time: *c.LastUnchangedAt, Valid: true}
	}
	return nil
}

func (*memCursorRows) Err() error   { return nil }
func (*memCursorRows) Close() error { return nil }

// memIngestionCommitter mirrors IngestionStore's atomic fact+cursor commit,
// freshness-hint skip, finalized replay skip, and unchanged-state fast path.
type memIngestionCommitter struct {
	mu                   sync.Mutex
	cursorDB             *memCursorDB
	generations          []scope.ScopeGeneration
	facts                []facts.Envelope
	projectorWork        []string
	activeFreshnessHints map[string]string
	finalizedGenerations map[string]bool
	failNextCommitErr    error
}

func newMemIngestionCommitter(cursorDB *memCursorDB) *memIngestionCommitter {
	return &memIngestionCommitter{
		cursorDB:             cursorDB,
		activeFreshnessHints: make(map[string]string),
		finalizedGenerations: make(map[string]bool),
	}
}

func (c *memIngestionCommitter) CommitScopeGeneration(context.Context, scope.IngestionScope, scope.ScopeGeneration, <-chan facts.Envelope) error {
	return errors.New("unclaimed commit unsupported in conformance harness")
}

func (c *memIngestionCommitter) CommitClaimedScopeGeneration(
	ctx context.Context,
	mut workflow.ClaimMutation,
	s scope.IngestionScope,
	g scope.ScopeGeneration,
	stream <-chan facts.Envelope,
) error {
	return c.CommitClaimedScopeGenerationWithState(ctx, mut, s, g, stream, nil, nil)
}

func (c *memIngestionCommitter) CommitClaimedScopeGenerationWithState(
	ctx context.Context,
	_ workflow.ClaimMutation,
	s scope.IngestionScope,
	g scope.ScopeGeneration,
	stream <-chan facts.Envelope,
	streamErr func() error,
	stateWriter collector.GenerationStateWriter,
) error {
	var drained []facts.Envelope
	for env := range stream {
		drained = append(drained, env)
	}
	if streamErr != nil {
		if err := streamErr(); err != nil {
			return err
		}
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if c.finalizedGenerations[g.GenerationID] {
		collector.MarkCommitFinalizedReplay(ctx)
		return nil
	}
	if hint := c.activeFreshnessHints[s.ScopeID]; hint != "" && g.FreshnessHint == hint {
		collector.MarkCommitUnchangedSkip(ctx)
		return nil
	}

	tx := c.cursorDB.beginCursorTx()
	if stateWriter != nil {
		if err := stateWriter(ctx, tx); err != nil {
			return err
		}
	}
	if c.failNextCommitErr != nil {
		err := c.failNextCommitErr
		c.failNextCommitErr = nil
		return err
	}
	tx.commit()
	c.generations = append(c.generations, g)
	c.facts = append(c.facts, drained...)
	c.projectorWork = append(c.projectorWork, g.GenerationID)
	if g.FreshnessHint != "" {
		c.activeFreshnessHints[s.ScopeID] = g.FreshnessHint
	}
	return nil
}

func (c *memIngestionCommitter) CommitClaimedUnchangedState(
	ctx context.Context,
	_ workflow.ClaimMutation,
	_ scope.IngestionScope,
	_ scope.ScopeGeneration,
	stateWriter collector.GenerationStateWriter,
) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	tx := c.cursorDB.beginCursorTx()
	if err := stateWriter(ctx, tx); err != nil {
		return err
	}
	tx.commit()
	return nil
}

func (c *memIngestionCommitter) counts() (gens, factRows, workItems int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.generations), len(c.facts), len(c.projectorWork)
}

type memClaimRecord struct {
	outcome      string
	failureClass string
	err          string
}

type memControlStore struct {
	mu      sync.Mutex
	queue   []workflow.WorkItem
	cancel  context.CancelFunc
	records map[string]memClaimRecord
	seq     int64
}

func newMemControlStore(cancel context.CancelFunc, items ...workflow.WorkItem) *memControlStore {
	return &memControlStore{
		queue:   append([]workflow.WorkItem(nil), items...),
		cancel:  cancel,
		records: make(map[string]memClaimRecord),
	}
}

func (s *memControlStore) ClaimNextEligible(
	_ context.Context,
	sel workflow.ClaimSelector,
	now time.Time,
	lease time.Duration,
) (workflow.WorkItem, workflow.Claim, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.queue) == 0 {
		if s.cancel != nil {
			s.cancel()
		}
		return workflow.WorkItem{}, workflow.Claim{}, false, nil
	}
	item := s.queue[0]
	s.queue = s.queue[1:]
	s.seq++
	item.Status = workflow.WorkItemStatusClaimed
	item.AttemptCount++
	item.CurrentClaimID = sel.ClaimID
	item.CurrentFencingToken = s.seq
	item.CurrentOwnerID = sel.OwnerID
	item.LeaseExpiresAt = now.Add(lease)
	claim := workflow.Claim{
		ClaimID:      sel.ClaimID,
		WorkItemID:   item.WorkItemID,
		FencingToken: s.seq,
		OwnerID:      sel.OwnerID,
		Status:       workflow.ClaimStatusActive,
	}
	return item, claim, true, nil
}

func (*memControlStore) HeartbeatClaim(context.Context, workflow.ClaimMutation) error { return nil }
func (s *memControlStore) CompleteClaim(_ context.Context, m workflow.ClaimMutation) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.records[m.WorkItemID] = memClaimRecord{outcome: "completed"}
	return nil
}

func (s *memControlStore) ReleaseClaim(_ context.Context, m workflow.ClaimMutation) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.records[m.WorkItemID] = memClaimRecord{outcome: "released"}
	return nil
}

func (s *memControlStore) FailClaimRetryable(_ context.Context, m workflow.ClaimMutation) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.records[m.WorkItemID] = memClaimRecord{outcome: "failed_retryable", failureClass: m.FailureClass, err: m.FailureMessage}
	return nil
}

func (s *memControlStore) FailClaimTerminal(_ context.Context, m workflow.ClaimMutation) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.records[m.WorkItemID] = memClaimRecord{outcome: "failed_terminal", failureClass: m.FailureClass, err: m.FailureMessage}
	return nil
}

func conformanceWorkItem(workItemID, scopeID, genID string, now time.Time) workflow.WorkItem {
	return workflow.WorkItem{
		WorkItemID:          workItemID,
		RunID:               "run-" + workItemID,
		CollectorKind:       conformanceKind,
		CollectorInstanceID: conformanceInstanceID,
		SourceSystem:        "terraform_state",
		ScopeID:             scopeID,
		TenantID:            "tenant-1",
		WorkspaceID:         "workspace-1",
		SubjectClass:        "state_snapshot",
		PolicyRevisionHash:  "policy-hash",
		AcceptanceUnitID:    scopeID,
		SourceRunID:         genID,
		GenerationID:        genID,
		FairnessKey:         "tfstate:" + scopeID,
		Status:              workflow.WorkItemStatusPending,
		VisibleAt:           now.Add(-time.Minute),
		CreatedAt:           now.Add(-2 * time.Minute),
		UpdatedAt:           now.Add(-time.Minute),
	}
}

func runMemClaim(
	t *testing.T,
	cursorDB *memCursorDB,
	committer *memIngestionCommitter,
	runner *funcPagedRunner,
	inst *telemetry.Instruments,
	now time.Time,
	item workflow.WorkItem,
) memClaimRecord {
	t.Helper()
	manifest := conformanceManifest()
	source, err := extensionhost.NewSource(extensionhost.Config{
		Manifest:            manifest,
		CollectorInstanceID: conformanceInstanceID,
		ScopeKind:           scope.KindStateSnapshot,
		ConfigHandle:        "cfg-conformance",
		Runner:              runner,
		Clock:               func() time.Time { return now },
		Grants:              conformanceGrants(manifest, now),
		ScopeCursorStore:    newConformanceCursorAdapter(cursorDB),
		Instruments:         inst,
	})
	if err != nil {
		t.Fatalf("NewSource(): %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ctrl := newMemControlStore(cancel, item)
	svc := collector.ClaimedService{
		ControlStore:        ctrl,
		Source:              source,
		Committer:           committer,
		CollectorKind:       conformanceKind,
		CollectorInstanceID: conformanceInstanceID,
		OwnerID:             "conformance-owner",
		ClaimIDFunc:         func() string { return "claim-" + item.WorkItemID },
		PollInterval:        time.Millisecond,
		ClaimLeaseTTL:       time.Minute,
		HeartbeatInterval:   30 * time.Second,
		MaxAttempts:         3,
		Clock:               func() time.Time { return now },
		Instruments:         inst,
	}
	if err := svc.Run(ctx); err != nil {
		t.Fatalf("ClaimedService.Run(%s): %v", item.WorkItemID, err)
	}
	return ctrl.records[item.WorkItemID]
}

// TestScopeCursorConformanceFast proves all five generic collector cursor
// conformance contracts end-to-end through real ClaimedService, extensionhost,
// and collectorcursor.Store over a fast transactional in-memory DB.
func TestScopeCursorConformanceFast(t *testing.T) {
	t.Parallel()

	t0 := time.Date(2026, time.December, 26, 18, 0, 0, 0, time.UTC)

	t.Run("1_first_claim_advances_and_2_unchanged_short_circuits_and_rotates", func(t *testing.T) {
		t.Parallel()
		cursorDB := newMemCursorDB()
		cursorStore := collectorcursor.NewStore(cursorDB)
		committer := newMemIngestionCommitter(cursorDB)
		inst, reader := newConformanceInstruments(t)
		scopeID := "tfstate://prod/network.tfstate"
		key := collectorcursor.Key{
			CollectorInstanceID: conformanceInstanceID,
			CollectorKind:       string(conformanceKind),
			ScopeID:             scopeID,
		}

		// Scenario 1: First claim -> cursor miss -> commits facts + cursor v1.
		runner1 := &funcPagedRunner{fn: func(_ context.Context, req extensionhost.Request) (extensionhost.CallResult, error) {
			if _, has := req.Config[extensionhost.HostScopeCursorKey]; has {
				t.Errorf("first claim unexpectedly received %q", extensionhost.HostScopeCursorKey)
			}
			return extensionhost.CallResult{
				Result: conformanceCompleteResult(req, t0, "hint-v1", "snap-1"),
				Cursor: &extensionhost.ScopeCursorUpdate{ETag: `W/"v1"`, Serial: "1"},
			}, nil
		}}
		rec1 := runMemClaim(t, cursorDB, committer, runner1, inst, t0, conformanceWorkItem("wi-1", scopeID, "gen-1", t0))
		if rec1.outcome != "completed" {
			t.Fatalf("claim 1 outcome = %+v, want completed", rec1)
		}
		gens, factRows, work := committer.counts()
		if gens != 1 || factRows != 1 || work != 1 {
			t.Fatalf("after claim 1 counts = (%d,%d,%d), want (1,1,1)", gens, factRows, work)
		}
		cur, found, err := cursorStore.GetCursor(context.Background(), key)
		if err != nil || !found || cur.CASVersion != 1 || cur.ETag != `W/"v1"` || cur.Serial != "1" {
			t.Fatalf("cursor after claim 1 = (%+v, found=%v, err=%v)", cur, found, err)
		}
		metrics := readConformanceCursorMetrics(t, reader)
		if metrics[cursorMetricKey{"terraform_state", telemetry.CollectorCursorOutcomeMiss}] != 1 ||
			metrics[cursorMetricKey{"terraform_state", telemetry.CollectorCursorOutcomeAdvanced}] != 1 {
			t.Fatalf("metrics after claim 1 = %v", metrics)
		}

		// Scenario 2a: Second claim unchanged -> zero new facts/gens/projector work, cas_version stays 1.
		t1 := t0.Add(5 * time.Minute)
		runner2 := &funcPagedRunner{fn: func(_ context.Context, req extensionhost.Request) (extensionhost.CallResult, error) {
			injected, ok := req.Config[extensionhost.HostScopeCursorKey].(map[string]any)
			if !ok || injected["etag"] != `W/"v1"` || injected["cas_version"] != int64(1) {
				t.Errorf("unchanged claim received host_scope_cursor = %#v", req.Config[extensionhost.HostScopeCursorKey])
			}
			return extensionhost.CallResult{Result: conformanceUnchangedResult(req, t1, "hint-v1")}, nil
		}}
		rec2 := runMemClaim(t, cursorDB, committer, runner2, inst, t1, conformanceWorkItem("wi-2", scopeID, "gen-2", t1))
		if rec2.outcome != "completed" {
			t.Fatalf("claim 2 outcome = %+v, want completed", rec2)
		}
		gens, factRows, work = committer.counts()
		if gens != 1 || factRows != 1 || work != 1 {
			t.Fatalf("after unchanged claim counts = (%d,%d,%d), want (1,1,1)", gens, factRows, work)
		}
		cur, _, _ = cursorStore.GetCursor(context.Background(), key)
		if cur.CASVersion != 1 || cur.ETag != `W/"v1"` || cur.LastUnchangedAt == nil || !cur.LastUnchangedAt.Equal(t1) {
			t.Fatalf("cursor after unchanged = %+v", cur)
		}

		// Scenario 2b: Unchanged with rotated ETag advances cas_version 1 -> 2 with zero new facts/gens/work.
		t2 := t0.Add(10 * time.Minute)
		runner3 := &funcPagedRunner{fn: func(_ context.Context, req extensionhost.Request) (extensionhost.CallResult, error) {
			return extensionhost.CallResult{
				Result: conformanceUnchangedResult(req, t2, "hint-v1"),
				Cursor: &extensionhost.ScopeCursorUpdate{ETag: `W/"v1-rotated"`, Serial: "1"},
			}, nil
		}}
		rec3 := runMemClaim(t, cursorDB, committer, runner3, inst, t2, conformanceWorkItem("wi-3", scopeID, "gen-3", t2))
		if rec3.outcome != "completed" {
			t.Fatalf("claim 3 outcome = %+v, want completed", rec3)
		}
		gens, factRows, work = committer.counts()
		if gens != 1 || factRows != 1 || work != 1 {
			t.Fatalf("after rotated unchanged counts = (%d,%d,%d), want (1,1,1)", gens, factRows, work)
		}
		cur, _, _ = cursorStore.GetCursor(context.Background(), key)
		if cur.CASVersion != 2 || cur.ETag != `W/"v1-rotated"` || cur.LastOutcome != collectorcursor.OutcomeUnchanged {
			t.Fatalf("cursor after rotated unchanged = %+v", cur)
		}
		metrics = readConformanceCursorMetrics(t, reader)
		if metrics[cursorMetricKey{"terraform_state", telemetry.CollectorCursorOutcomeInjected}] != 2 ||
			metrics[cursorMetricKey{"terraform_state", telemetry.CollectorCursorOutcomeUnchangedShortCircuit}] != 2 {
			t.Fatalf("metrics after unchanged claims = %v", metrics)
		}
	})

	t.Run("3_failed_rollback_and_finalized_replay_never_advance_cursor", func(t *testing.T) {
		t.Parallel()
		cursorDB := newMemCursorDB()
		cursorStore := collectorcursor.NewStore(cursorDB)
		committer := newMemIngestionCommitter(cursorDB)
		inst, _ := newConformanceInstruments(t)
		scopeID := "tfstate://prod/failures.tfstate"
		key := collectorcursor.Key{
			CollectorInstanceID: conformanceInstanceID,
			CollectorKind:       string(conformanceKind),
			ScopeID:             scopeID,
		}

		// Seed v1 first.
		seedRunner := &funcPagedRunner{fn: func(_ context.Context, req extensionhost.Request) (extensionhost.CallResult, error) {
			return extensionhost.CallResult{
				Result: conformanceCompleteResult(req, t0, "hint-v1", "snap-1"),
				Cursor: &extensionhost.ScopeCursorUpdate{ETag: `W/"v1"`},
			}, nil
		}}
		runMemClaim(t, cursorDB, committer, seedRunner, inst, t0, conformanceWorkItem("wi-seed", scopeID, "gen-seed", t0))

		assertCursorUntouched := func(step string) {
			t.Helper()
			cur, found, err := cursorStore.GetCursor(context.Background(), key)
			if err != nil || !found || cur.CASVersion != 1 || cur.ETag != `W/"v1"` {
				t.Fatalf("after %s cursor mutated: %+v (found=%v err=%v)", step, cur, found, err)
			}
		}

		// 3a: retryable, terminal, runner error, invalid cursor.
		for _, tc := range []struct {
			name string
			fn   func(context.Context, extensionhost.Request) (extensionhost.CallResult, error)
		}{
			{
				name: "retryable",
				fn: func(_ context.Context, req extensionhost.Request) (extensionhost.CallResult, error) {
					return extensionhost.CallResult{Result: sdkcollector.Result{
						ProtocolVersion: req.ProtocolVersion,
						State:           sdkcollector.ResultRetryable,
						Claim:           req.Claim,
						Generation:      sdkcollector.Generation{ID: req.Claim.GenerationID, ObservedAt: t0},
						Statuses:        []sdkcollector.Status{{Class: sdkcollector.StatusFailure, FailureClass: "rate_limited"}},
					}}, nil
				},
			},
			{
				name: "terminal",
				fn: func(_ context.Context, req extensionhost.Request) (extensionhost.CallResult, error) {
					return extensionhost.CallResult{Result: sdkcollector.Result{
						ProtocolVersion: req.ProtocolVersion,
						State:           sdkcollector.ResultTerminal,
						Claim:           req.Claim,
						Generation:      sdkcollector.Generation{ID: req.Claim.GenerationID, ObservedAt: t0},
						Statuses:        []sdkcollector.Status{{Class: sdkcollector.StatusFailure, FailureClass: "auth_denied"}},
					}}, nil
				},
			},
			{
				name: "runner_error",
				fn: func(_ context.Context, _ extensionhost.Request) (extensionhost.CallResult, error) {
					return extensionhost.CallResult{}, errors.New("satellite exited 1")
				},
			},
			{
				name: "invalid_cursor",
				fn: func(_ context.Context, req extensionhost.Request) (extensionhost.CallResult, error) {
					return extensionhost.CallResult{
						Result: conformanceCompleteResult(req, t0, "hint-bad", "snap-bad"),
						Cursor: &extensionhost.ScopeCursorUpdate{ETag: "bad\r\netag"},
					}, nil
				},
			},
		} {
			runMemClaim(t, cursorDB, committer, &funcPagedRunner{fn: tc.fn}, inst, t0, conformanceWorkItem("wi-"+tc.name, scopeID, "gen-"+tc.name, t0))
			assertCursorUntouched(tc.name)
		}

		// 3b: commit transaction rollback leaves cursor untouched.
		committer.failNextCommitErr = errors.New("simulated tx commit failure")
		rollbackRunner := &funcPagedRunner{fn: func(_ context.Context, req extensionhost.Request) (extensionhost.CallResult, error) {
			return extensionhost.CallResult{
				Result: conformanceCompleteResult(req, t0, "hint-rb", "snap-rb"),
				Cursor: &extensionhost.ScopeCursorUpdate{ETag: `W/"rolled-back"`},
			}, nil
		}}
		recRB := runMemClaim(t, cursorDB, committer, rollbackRunner, inst, t0, conformanceWorkItem("wi-rb", scopeID, "gen-rb", t0))
		if recRB.outcome != "failed_retryable" {
			t.Fatalf("rollback outcome = %+v, want failed_retryable", recRB)
		}
		assertCursorUntouched("commit_rollback")

		// 3c: finalized_generation_replay completes without touching cursor.
		committer.finalizedGenerations["gen-seed"] = true
		replayRunner := &funcPagedRunner{fn: func(_ context.Context, req extensionhost.Request) (extensionhost.CallResult, error) {
			return extensionhost.CallResult{
				Result: conformanceCompleteResult(req, t0, "hint-replay-other", "snap-replay"),
				Cursor: &extensionhost.ScopeCursorUpdate{ETag: `W/"replay-must-not-land"`},
			}, nil
		}}
		recReplay := runMemClaim(t, cursorDB, committer, replayRunner, inst, t0, conformanceWorkItem("wi-replay", scopeID, "gen-seed", t0))
		if recReplay.outcome != "completed" {
			t.Fatalf("finalized replay outcome = %+v, want completed", recReplay)
		}
		assertCursorUntouched("finalized_generation_replay")
	})

	t.Run("4_concurrent_cas_races_complete_and_unchanged", func(t *testing.T) {
		t.Parallel()
		cursorDB := newMemCursorDB()
		cursorStore := collectorcursor.NewStore(cursorDB)
		committer := newMemIngestionCommitter(cursorDB)
		inst, reader := newConformanceInstruments(t)
		scopeID := "tfstate://prod/race.tfstate"
		key := collectorcursor.Key{
			CollectorInstanceID: conformanceInstanceID,
			CollectorKind:       string(conformanceKind),
			ScopeID:             scopeID,
		}

		// Seed v1.
		seedRunner := &funcPagedRunner{fn: func(_ context.Context, req extensionhost.Request) (extensionhost.CallResult, error) {
			return extensionhost.CallResult{
				Result: conformanceCompleteResult(req, t0, "hint-v1", "snap-1"),
				Cursor: &extensionhost.ScopeCursorUpdate{ETag: `W/"v1"`},
			}, nil
		}}
		runMemClaim(t, cursorDB, committer, seedRunner, inst, t0, conformanceWorkItem("wi-seed", scopeID, "gen-seed", t0))

		// 4a: Claim A and Claim B both observe cas_version=1; A commits v1->v2; B fails retryable with zero stale facts.
		bObservedV1 := make(chan struct{})
		releaseB := make(chan struct{})
		var bRec memClaimRecord
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			runnerB := &funcPagedRunner{fn: func(_ context.Context, req extensionhost.Request) (extensionhost.CallResult, error) {
				close(bObservedV1)
				<-releaseB
				return extensionhost.CallResult{
					Result: conformanceCompleteResult(req, t0.Add(time.Minute), "hint-b", "snap-b"),
					Cursor: &extensionhost.ScopeCursorUpdate{ETag: `W/"stale-b"`},
				}, nil
			}}
			bRec = runMemClaim(t, cursorDB, committer, runnerB, inst, t0.Add(time.Minute), conformanceWorkItem("wi-race-b", scopeID, "gen-race-b", t0.Add(time.Minute)))
		}()

		<-bObservedV1
		runnerA := &funcPagedRunner{fn: func(_ context.Context, req extensionhost.Request) (extensionhost.CallResult, error) {
			return extensionhost.CallResult{
				Result: conformanceCompleteResult(req, t0.Add(time.Minute), "hint-v2", "snap-a"),
				Cursor: &extensionhost.ScopeCursorUpdate{ETag: `W/"v2"`},
			}, nil
		}}
		aRec := runMemClaim(t, cursorDB, committer, runnerA, inst, t0.Add(time.Minute), conformanceWorkItem("wi-race-a", scopeID, "gen-race-a", t0.Add(time.Minute)))
		if aRec.outcome != "completed" {
			t.Fatalf("Claim A outcome = %+v, want completed", aRec)
		}
		close(releaseB)
		wg.Wait()

		if bRec.outcome != "failed_retryable" {
			t.Fatalf("Claim B outcome = %+v, want failed_retryable on CAS conflict", bRec)
		}
		gens, factRows, work := committer.counts()
		if gens != 2 || factRows != 2 || work != 2 {
			t.Fatalf("counts after CAS race = (%d,%d,%d), want (2,2,2) with zero stale facts from Claim B", gens, factRows, work)
		}
		cur, _, _ := cursorStore.GetCursor(context.Background(), key)
		if cur.CASVersion != 2 || cur.ETag != `W/"v2"` {
			t.Fatalf("cursor after complete CAS race = %+v, want v2 W/\"v2\"", cur)
		}

		// 4b: Stale unchanged claim observes v2, concurrent writer advances v2->v3, unchanged holds v3 untouched and completes cleanly.
		unchObservedV2 := make(chan struct{})
		releaseUnch := make(chan struct{})
		var unchRec memClaimRecord
		wg.Add(1)
		go func() {
			defer wg.Done()
			runnerU := &funcPagedRunner{fn: func(_ context.Context, req extensionhost.Request) (extensionhost.CallResult, error) {
				close(unchObservedV2)
				<-releaseUnch
				return extensionhost.CallResult{Result: conformanceUnchangedResult(req, t0.Add(2*time.Minute), "hint-v2")}, nil
			}}
			unchRec = runMemClaim(t, cursorDB, committer, runnerU, inst, t0.Add(2*time.Minute), conformanceWorkItem("wi-unch-stale", scopeID, "gen-unch-stale", t0.Add(2*time.Minute)))
		}()
		<-unchObservedV2
		if _, err := cursorStore.CompareAndAdvance(context.Background(), key, 2, collectorcursor.Update{
			ETag:         `W/"v3"`,
			GenerationID: "gen-v3",
			Outcome:      collectorcursor.OutcomeComplete,
			ObservedAt:   t0.Add(2 * time.Minute),
		}); err != nil {
			t.Fatalf("concurrent v2->v3 advance: %v", err)
		}
		close(releaseUnch)
		wg.Wait()

		if unchRec.outcome != "completed" {
			t.Fatalf("stale unchanged outcome = %+v, want completed", unchRec)
		}
		cur, _, _ = cursorStore.GetCursor(context.Background(), key)
		if cur.CASVersion != 3 || cur.ETag != `W/"v3"` || cur.LastGenerationID != "gen-v3" {
			t.Fatalf("cursor after stale unchanged = %+v, want v3 untouched", cur)
		}
		metrics := readConformanceCursorMetrics(t, reader)
		if metrics[cursorMetricKey{"terraform_state", telemetry.CollectorCursorOutcomeCASConflict}] != 2 {
			t.Fatalf("cas_conflict metrics = %v, want 2", metrics)
		}
	})

	t.Run("5_freshness_hint_skip_day1_seeding", func(t *testing.T) {
		t.Parallel()
		cursorDB := newMemCursorDB()
		cursorStore := collectorcursor.NewStore(cursorDB)
		committer := newMemIngestionCommitter(cursorDB)
		inst, _ := newConformanceInstruments(t)
		scopeID := "tfstate://prod/day1-seed.tfstate"
		key := collectorcursor.Key{
			CollectorInstanceID: conformanceInstanceID,
			CollectorKind:       string(conformanceKind),
			ScopeID:             scopeID,
		}

		// Pre-existing active generation with freshness_hint = "hint-1" and NO cursor yet.
		committer.activeFreshnessHints[scopeID] = "hint-1"

		seedRunner := &funcPagedRunner{fn: func(_ context.Context, req extensionhost.Request) (extensionhost.CallResult, error) {
			return extensionhost.CallResult{
				Result: conformanceCompleteResult(req, t0, "hint-1", "snap-seed"),
				Cursor: &extensionhost.ScopeCursorUpdate{ETag: `W/"seed"`},
			}, nil
		}}
		rec := runMemClaim(t, cursorDB, committer, seedRunner, inst, t0, conformanceWorkItem("wi-day1", scopeID, "gen-day1", t0))
		if rec.outcome != "completed" {
			t.Fatalf("day-1 seed outcome = %+v, want completed", rec)
		}
		gens, factRows, work := committer.counts()
		if gens != 0 || factRows != 0 || work != 0 {
			t.Fatalf("counts on freshness-hint skip = (%d,%d,%d), want (0,0,0)", gens, factRows, work)
		}
		cur, found, err := cursorStore.GetCursor(context.Background(), key)
		if err != nil || !found || cur.CASVersion != 1 || cur.ETag != `W/"seed"` || cur.LastOutcome != collectorcursor.OutcomeUnchanged {
			t.Fatalf("seeded cursor = (%+v, found=%v, err=%v), want v1 W/\"seed\" unchanged", cur, found, err)
		}
	})
}
