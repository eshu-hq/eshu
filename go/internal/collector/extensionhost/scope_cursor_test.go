// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu/go/internal/collector"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/workflow"
	"github.com/eshu-hq/eshu/go/internal/workflow/component"
)

type recordedCursorAdvanceCall struct {
	instanceID      string
	kind            scope.CollectorKind
	scopeID         string
	expectedVersion int64
	update          ScopeCursorCommit
	opts            ScopeCursorWriteOptions
}

type recordedCursorTouchCall struct {
	instanceID      string
	kind            scope.CollectorKind
	scopeID         string
	expectedVersion int64
	generationID    string
	observedAt      time.Time
	opts            ScopeCursorWriteOptions
}

type fakeScopeCursorStore struct {
	state            ScopeCursorState
	found            bool
	getErr           error
	getCalls         int
	lastGetInstance  string
	lastGetKind      scope.CollectorKind
	lastGetScopeID   string
	advanceCalls     []recordedCursorAdvanceCall
	touchCalls       []recordedCursorTouchCall
	simulateConflict bool
	writerOrder      *[]string
}

func (f *fakeScopeCursorStore) GetScopeCursor(
	_ context.Context,
	instanceID string,
	kind scope.CollectorKind,
	scopeID string,
) (ScopeCursorState, bool, error) {
	f.getCalls++
	f.lastGetInstance = instanceID
	f.lastGetKind = kind
	f.lastGetScopeID = scopeID
	if f.getErr != nil {
		return ScopeCursorState{}, false, f.getErr
	}
	return f.state, f.found, nil
}

func (f *fakeScopeCursorStore) CompareAndAdvanceWriter(
	instanceID string,
	kind scope.CollectorKind,
	scopeID string,
	expectedVersion int64,
	update ScopeCursorCommit,
	opts ScopeCursorWriteOptions,
) collector.GenerationStateWriter {
	f.advanceCalls = append(f.advanceCalls, recordedCursorAdvanceCall{
		instanceID:      instanceID,
		kind:            kind,
		scopeID:         scopeID,
		expectedVersion: expectedVersion,
		update:          update,
		opts:            opts,
	})
	return func(ctx context.Context, _ collector.CommitExecutor) error {
		if f.writerOrder != nil {
			*f.writerOrder = append(*f.writerOrder, "scope_cursor_advance")
		}
		if f.simulateConflict {
			if opts.OnCASConflict != nil {
				opts.OnCASConflict(ctx)
			}
			if opts.AllowCASConflictHold {
				return nil
			}
			return errors.New("simulated cas conflict")
		}
		if opts.OnApplied != nil {
			opts.OnApplied(ctx)
		}
		return nil
	}
}

func (f *fakeScopeCursorStore) TouchUnchangedWriter(
	instanceID string,
	kind scope.CollectorKind,
	scopeID string,
	expectedVersion int64,
	generationID string,
	observedAt time.Time,
	opts ScopeCursorWriteOptions,
) collector.GenerationStateWriter {
	f.touchCalls = append(f.touchCalls, recordedCursorTouchCall{
		instanceID:      instanceID,
		kind:            kind,
		scopeID:         scopeID,
		expectedVersion: expectedVersion,
		generationID:    generationID,
		observedAt:      observedAt,
		opts:            opts,
	})
	return func(ctx context.Context, _ collector.CommitExecutor) error {
		if f.writerOrder != nil {
			*f.writerOrder = append(*f.writerOrder, "scope_cursor_touch")
		}
		if f.simulateConflict {
			if opts.OnCASConflict != nil {
				opts.OnCASConflict(ctx)
			}
			if opts.AllowCASConflictHold {
				return nil
			}
			return errors.New("simulated cas conflict")
		}
		if opts.OnApplied != nil {
			opts.OnApplied(ctx)
		}
		return nil
	}
}

type scopeCursorMetricKey struct {
	collectorKind string
	outcome       string
}

func newScopeCursorTestInstruments(t *testing.T) (*telemetry.Instruments, *sdkmetric.ManualReader) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst, err := telemetry.NewInstruments(provider.Meter("extensionhost-scope-cursor-test"))
	if err != nil {
		t.Fatalf("telemetry.NewInstruments() error = %v", err)
	}
	return inst, reader
}

func readScopeCursorMetrics(t *testing.T, reader *sdkmetric.ManualReader) map[scopeCursorMetricKey]int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	out := make(map[scopeCursorMetricKey]int64)
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "eshu_dp_collector_cursor_decisions_total" {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("data type = %T, want Int64 sum", m.Data)
			}
			for _, point := range sum.DataPoints {
				var key scopeCursorMetricKey
				for _, kv := range point.Attributes.ToSlice() {
					switch string(kv.Key) {
					case telemetry.MetricDimensionCollectorKind:
						key.collectorKind = kv.Value.AsString()
					case telemetry.MetricDimensionOutcome:
						key.outcome = kv.Value.AsString()
					default:
						t.Fatalf("unexpected label %q on eshu_dp_collector_cursor_decisions_total", kv.Key)
					}
				}
				out[key] += point.Value
			}
		}
	}
	return out
}

func scopeCursorTestManifest() component.Manifest {
	manifest := testManifestV1Alpha3()
	manifest.Spec.CollectorKinds = []string{string(scope.CollectorTerraformState)}
	return manifest
}

func scopeCursorTestWorkItem() workflow.WorkItem {
	item := testWorkItem()
	item.CollectorKind = scope.CollectorTerraformState
	item.SourceSystem = "terraform_state"
	item.ScopeID = "tfstate://bucket/prod.tfstate"
	return item
}

func mustNewScopeCursorSource(
	t *testing.T,
	runner Runner,
	store ScopeCursorStore,
	inst *telemetry.Instruments,
	policy ClaimCommitPolicy,
) *Source {
	t.Helper()
	source, err := NewSource(Config{
		Manifest:            scopeCursorTestManifest(),
		CollectorInstanceID: "scorecard-instance",
		ScopeKind:           scope.KindRepository,
		ConfigHandle:        "cfg-scorecard",
		Config:              map[string]any{"fixture": "tfstate"},
		Runner:              runner,
		Clock:               testObservedAt,
		ScopeCursorStore:    store,
		Instruments:         inst,
		ClaimCommitPolicy:   policy,
	})
	if err != nil {
		t.Fatalf("NewSource() error = %v", err)
	}
	return source
}

func unchangedResult(item workflow.WorkItem) sdkcollector.Result {
	result := baseResult(item, sdkcollector.ResultUnchanged)
	result.ProtocolVersion = collectorSDKProtocolV1Alpha3
	result.Statuses = []sdkcollector.Status{{
		Class:     sdkcollector.StatusProgress,
		FactCount: 0,
	}}
	return result
}

func partialResult(item workflow.WorkItem, facts ...sdkcollector.Fact) sdkcollector.Result {
	result := baseResult(item, sdkcollector.ResultPartial)
	result.ProtocolVersion = collectorSDKProtocolV1Alpha3
	result.Facts = facts
	result.Statuses = []sdkcollector.Status{{
		Class:     sdkcollector.StatusWarning,
		Partial:   true,
		FactCount: len(facts),
	}}
	return result
}

func retryableResult(item workflow.WorkItem) sdkcollector.Result {
	result := baseResult(item, sdkcollector.ResultRetryable)
	result.ProtocolVersion = collectorSDKProtocolV1Alpha3
	result.Statuses = []sdkcollector.Status{{
		Class:             sdkcollector.StatusFailure,
		FailureClass:      "rate_limited",
		RetryAfterSeconds: 30,
	}}
	return result
}

func terminalResult(item workflow.WorkItem) sdkcollector.Result {
	result := baseResult(item, sdkcollector.ResultTerminal)
	result.ProtocolVersion = collectorSDKProtocolV1Alpha3
	result.Statuses = []sdkcollector.Status{{
		Class:        sdkcollector.StatusFailure,
		FailureClass: "auth_denied",
	}}
	return result
}

func completeV1Alpha3Result(item workflow.WorkItem, facts ...sdkcollector.Fact) sdkcollector.Result {
	result := completeResult(item, facts...)
	result.ProtocolVersion = collectorSDKProtocolV1Alpha3
	return result
}

func TestNewSourceRejectsStaticHostScopeCursorWhenStoreSet(t *testing.T) {
	t.Parallel()

	secretCanary := "secret-forged-cursor-token-999"
	_, err := NewSource(Config{
		Manifest:            scopeCursorTestManifest(),
		CollectorInstanceID: "tfstate-instance",
		ScopeKind:           scope.KindStateSnapshot,
		ConfigHandle:        "cfg-tfstate",
		Config: map[string]any{
			HostScopeCursorKey: map[string]any{"cursor_value": secretCanary},
		},
		Runner:           &scriptRunner{},
		ScopeCursorStore: &fakeScopeCursorStore{},
	})
	if err == nil {
		t.Fatal("NewSource() error = nil, want rejection for static host_scope_cursor")
	}
	if !strings.Contains(err.Error(), HostScopeCursorKey) {
		t.Fatalf("error = %q, want it to name %q", err.Error(), HostScopeCursorKey)
	}
	if strings.Contains(err.Error(), secretCanary) {
		t.Fatalf("error = %q, must not echo static config value", err.Error())
	}

	// Without ScopeCursorStore, static config stays untouched.
	if _, err := NewSource(Config{
		Manifest:            scopeCursorTestManifest(),
		CollectorInstanceID: "tfstate-instance",
		ScopeKind:           scope.KindStateSnapshot,
		ConfigHandle:        "cfg-tfstate",
		Config: map[string]any{
			HostScopeCursorKey: "static-value",
		},
		Runner: &scriptRunner{},
	}); err != nil {
		t.Fatalf("NewSource() without ScopeCursorStore error = %v, want nil", err)
	}
}

func TestScopeCursorInjectionMissAndStoreError(t *testing.T) {
	t.Parallel()

	t.Run("hit injects host_scope_cursor and emits injected", func(t *testing.T) {
		t.Parallel()
		item := scopeCursorTestWorkItem()
		watermark := time.Date(2026, time.July, 8, 11, 30, 0, 0, time.UTC)
		updatedAt := time.Date(2026, time.July, 8, 11, 45, 0, 0, time.UTC)
		store := &fakeScopeCursorStore{
			found: true,
			state: ScopeCursorState{
				CursorValue: "opaque-token-1",
				ETag:        `W/"etag-1"`,
				Serial:      "42",
				WatermarkAt: &watermark,
				Metadata:    map[string]string{"lineage": "lin-1"},
				CASVersion:  3,
				UpdatedAt:   updatedAt,
			},
		}
		script := &scriptRunner{calls: []CallResult{{Result: completeV1Alpha3Result(item, testSDKFact(item))}}}
		inst, reader := newScopeCursorTestInstruments(t)
		source := mustNewScopeCursorSource(t, script, store, inst, nil)

		if _, ok, err := source.NextClaimed(context.Background(), item); err != nil || !ok {
			t.Fatalf("NextClaimed() ok=%t err=%v, want true nil", ok, err)
		}
		if store.getCalls != 1 || store.lastGetInstance != "scorecard-instance" ||
			store.lastGetKind != scope.CollectorTerraformState || store.lastGetScopeID != item.ScopeID {
			t.Fatalf("GetScopeCursor call = (%d, %q, %q, %q)", store.getCalls, store.lastGetInstance, store.lastGetKind, store.lastGetScopeID)
		}
		rawCursor, exists := script.requests[0].Config[HostScopeCursorKey]
		if !exists {
			t.Fatalf("Request.Config missing %q", HostScopeCursorKey)
		}
		gotCursor, ok := rawCursor.(map[string]any)
		if !ok {
			t.Fatalf("Request.Config[%q] = %T, want map[string]any", HostScopeCursorKey, rawCursor)
		}
		if gotCursor["cursor_value"] != "opaque-token-1" ||
			gotCursor["etag"] != `W/"etag-1"` ||
			gotCursor["serial"] != "42" ||
			gotCursor["watermark_at"] != "2026-07-08T11:30:00Z" ||
			gotCursor["updated_at"] != "2026-07-08T11:45:00Z" ||
			gotCursor["cas_version"] != int64(3) {
			t.Fatalf("injected cursor = %#v", gotCursor)
		}
		gotMeta, _ := gotCursor["metadata"].(map[string]string)
		if !maps.Equal(gotMeta, map[string]string{"lineage": "lin-1"}) {
			t.Fatalf("injected metadata = %#v", gotCursor["metadata"])
		}
		metrics := readScopeCursorMetrics(t, reader)
		want := map[scopeCursorMetricKey]int64{
			{"terraform_state", telemetry.CollectorCursorOutcomeInjected}: 1,
		}
		if !maps.Equal(metrics, want) {
			t.Fatalf("metrics = %v, want %v", metrics, want)
		}
	})

	t.Run("miss omits host_scope_cursor byte-identically and emits miss", func(t *testing.T) {
		t.Parallel()
		item := scopeCursorTestWorkItem()
		store := &fakeScopeCursorStore{found: false}
		scriptWithStore := &scriptRunner{calls: []CallResult{{Result: completeV1Alpha3Result(item, testSDKFact(item))}}}
		scriptLegacy := &scriptRunner{calls: []CallResult{{Result: completeV1Alpha3Result(item, testSDKFact(item))}}}
		inst, reader := newScopeCursorTestInstruments(t)

		sourceWithStore := mustNewScopeCursorSource(t, scriptWithStore, store, inst, nil)
		sourceLegacy := mustNewScopeCursorSource(t, scriptLegacy, nil, nil, nil)

		if _, ok, err := sourceWithStore.NextClaimed(context.Background(), item); err != nil || !ok {
			t.Fatalf("NextClaimed(withStore) ok=%t err=%v", ok, err)
		}
		if _, ok, err := sourceLegacy.NextClaimed(context.Background(), item); err != nil || !ok {
			t.Fatalf("NextClaimed(legacy) ok=%t err=%v", ok, err)
		}
		if _, present := scriptWithStore.requests[0].Config[HostScopeCursorKey]; present {
			t.Fatalf("Request.Config unexpectedly defines %q on miss", HostScopeCursorKey)
		}
		gotJSON, err := json.Marshal(scriptWithStore.requests[0])
		if err != nil {
			t.Fatalf("marshal withStore request: %v", err)
		}
		wantJSON, err := json.Marshal(scriptLegacy.requests[0])
		if err != nil {
			t.Fatalf("marshal legacy request: %v", err)
		}
		if string(gotJSON) != string(wantJSON) {
			t.Fatalf("miss request JSON diverged from legacy:\n got: %s\nwant: %s", gotJSON, wantJSON)
		}
		metrics := readScopeCursorMetrics(t, reader)
		want := map[scopeCursorMetricKey]int64{
			{"terraform_state", telemetry.CollectorCursorOutcomeMiss}: 1,
		}
		if !maps.Equal(metrics, want) {
			t.Fatalf("metrics = %v, want %v", metrics, want)
		}
	})

	t.Run("store error fails retryable launch_failure before satellite launch", func(t *testing.T) {
		t.Parallel()
		item := scopeCursorTestWorkItem()
		dbErr := errors.New("connection reset by peer")
		store := &fakeScopeCursorStore{getErr: dbErr}
		script := &scriptRunner{calls: []CallResult{{Result: completeV1Alpha3Result(item, testSDKFact(item))}}}
		inst, _ := newScopeCursorTestInstruments(t)
		source := mustNewScopeCursorSource(t, script, store, inst, nil)

		_, ok, err := source.NextClaimed(context.Background(), item)
		if err == nil || ok {
			t.Fatalf("NextClaimed() ok=%t err=%v, want false error", ok, err)
		}
		if len(script.requests) != 0 {
			t.Fatalf("runner calls = %d, want 0 (must fail before launch)", len(script.requests))
		}
		assertFailure(t, err, FailureClassLaunchFailure, false)
		if !errors.Is(err, ErrScopeCursorRead) {
			t.Fatalf("err = %v, want ErrScopeCursorRead in chain", err)
		}
		if !errors.Is(err, dbErr) {
			t.Fatalf("err = %v, want underlying dbErr preserved", err)
		}
		var failure extensionFailure
		if !errors.As(err, &failure) {
			t.Fatalf("err = %T, want extensionFailure", err)
		}
		if got := failure.FailureReason(); got != HostFailureReasonScopeCursorRead {
			t.Fatalf("FailureReason() = %q, want %q", got, HostFailureReasonScopeCursorRead)
		}
		if got := failure.FailureOperation(); got != "launch_"+HostFailureReasonScopeCursorRead {
			t.Fatalf("FailureOperation() = %q, want %q", got, "launch_"+HostFailureReasonScopeCursorRead)
		}
	})
}

func TestDecodeSDKResultAndPagedDecodeCursorContract(t *testing.T) {
	t.Parallel()

	item := scopeCursorTestWorkItem()
	rawBase := marshalResult(t, completeV1Alpha3Result(item, testSDKFact(item)))
	withCursor := injectTopLevelJSONField(t, rawBase, "cursor", map[string]any{
		"etag":         `W/"secret-etag-canary"`,
		"cursor_value": "secret-cursor-canary",
	})
	withNullCursor := injectTopLevelJSONField(t, rawBase, "cursor", nil)
	withUnknownCursorField := injectTopLevelJSONField(t, rawBase, "cursor", map[string]any{
		"etag":          `W/"v1"`,
		"unknown_field": true,
	})

	// Legacy single-call decode rejects top-level cursor with terminal invalid_result and no raw echo.
	if _, err := decodeSDKResult(withCursor); err == nil {
		t.Fatal("decodeSDKResult(withCursor) error = nil, want terminal invalid_result")
	} else {
		assertFailure(t, err, FailureClassInvalidResult, true)
		if strings.Contains(err.Error(), "secret-etag-canary") || strings.Contains(err.Error(), "secret-cursor-canary") {
			t.Fatalf("error = %q, must not echo raw cursor values", err.Error())
		}
	}

	// Null cursor on single-call path remains accepted (mirrors "page": null).
	if res, err := decodeSDKResult(withNullCursor); err != nil || res.State != sdkcollector.ResultComplete {
		t.Fatalf("decodeSDKResult(null cursor) = %+v, %v, want complete", res, err)
	}

	// Single-call runner through NextClaimed fails closed and emits invalid_cursor telemetry.
	inst, reader := newScopeCursorTestInstruments(t)
	source := mustNewScopeCursorSource(t, singleCallRunner{ociStdoutRunner(withCursor)}, &fakeScopeCursorStore{}, inst, nil)
	collected, ok, err := source.NextClaimed(context.Background(), item)
	if err == nil || ok {
		t.Fatalf("NextClaimed(singleCall cursor) ok=%t err=%v, want failure", ok, err)
	}
	assertFailure(t, err, FailureClassInvalidResult, true)
	if got := collectFacts(t, collected); len(got) != 0 {
		t.Fatalf("collected facts = %d, want 0", len(got))
	}
	metrics := readScopeCursorMetrics(t, reader)
	if metrics[scopeCursorMetricKey{"terraform_state", telemetry.CollectorCursorOutcomeInvalidCursor}] != 1 {
		t.Fatalf("metrics = %v, want invalid_cursor=1", metrics)
	}

	// Paged decode accepts top-level cursor and rejects unknown fields inside cursor.
	call, err := decodePagedSDKResult(withCursor)
	if err != nil {
		t.Fatalf("decodePagedSDKResult(withCursor) error = %v", err)
	}
	if call.Cursor == nil || call.Cursor.ETag != `W/"secret-etag-canary"` || call.Cursor.CursorValue != "secret-cursor-canary" {
		t.Fatalf("decoded cursor = %+v", call.Cursor)
	}
	if _, err := decodePagedSDKResult(withUnknownCursorField); err == nil || !errors.Is(err, ErrDecodeResult) {
		t.Fatalf("decodePagedSDKResult(unknown cursor field) err = %v, want ErrDecodeResult", err)
	}
}

func TestCollectPagesScopeCursorPlacementRules(t *testing.T) {
	t.Parallel()

	t.Run("final page cursor succeeds across multi-page run", func(t *testing.T) {
		t.Parallel()
		item := scopeCursorTestWorkItem()
		f1 := testSDKFact(item)
		f2 := testSDKFact(item)
		f2.StableKey = "scorecard:second"
		f2.SourceRef.FactKey = f2.StableKey

		page0 := completeV1Alpha3Result(item, f1)
		page1 := completeV1Alpha3Result(item, f2)
		script := &scriptRunner{
			calls: []CallResult{
				{Result: page0, Page: &ResultPage{Cursor: "page-tok-1", More: true, PageIndex: 0, TotalFacts: 2}},
				{
					Result: page1,
					Page:   &ResultPage{More: false, PageIndex: 1, TotalFacts: 2},
					Cursor: &ScopeCursorUpdate{ETag: `W/"multi-page-etag"`, Serial: "9"},
				},
			},
		}
		store := &fakeScopeCursorStore{found: false}
		inst, reader := newScopeCursorTestInstruments(t)
		source := mustNewScopeCursorSource(t, script, store, inst, nil)

		collected, ok, err := source.NextClaimed(context.Background(), item)
		if err != nil || !ok {
			t.Fatalf("NextClaimed() ok=%t err=%v", ok, err)
		}
		if got := collectFacts(t, collected); len(got) != 2 {
			t.Fatalf("collected facts = %d, want 2", len(got))
		}
		if collected.StateWriter == nil || collected.FreshnessSkipStateWriter == nil || len(store.advanceCalls) != 2 {
			t.Fatalf("expected commit + freshness-skip CompareAndAdvanceWriter armed, got writer=%v freshness=%v calls=%d",
				collected.StateWriter != nil, collected.FreshnessSkipStateWriter != nil, len(store.advanceCalls))
		}
		if store.advanceCalls[0].update.ETag != `W/"multi-page-etag"` || store.advanceCalls[0].update.Serial != "9" || store.advanceCalls[0].opts.AllowCASConflictHold {
			t.Fatalf("armed commit = %+v", store.advanceCalls[0])
		}
		if store.advanceCalls[1].update.ETag != `W/"multi-page-etag"` || store.advanceCalls[1].update.Serial != "9" ||
			!store.advanceCalls[1].opts.AllowCASConflictHold || store.advanceCalls[1].update.Outcome != string(sdkcollector.ResultUnchanged) {
			t.Fatalf("armed freshness skip = %+v", store.advanceCalls[1])
		}
		metrics := readScopeCursorMetrics(t, reader)
		want := map[scopeCursorMetricKey]int64{
			{"terraform_state", telemetry.CollectorCursorOutcomeMiss}:     1,
			{"terraform_state", telemetry.CollectorCursorOutcomeAdvanced}: 1,
		}
		if !maps.Equal(metrics, want) {
			t.Fatalf("metrics = %v, want %v", metrics, want)
		}
	})

	t.Run("intermediate page cursor fails closed immediately", func(t *testing.T) {
		t.Parallel()
		item := scopeCursorTestWorkItem()
		script := &scriptRunner{
			calls: []CallResult{
				{
					Result: completeV1Alpha3Result(item, testSDKFact(item)),
					Page:   &ResultPage{Cursor: "page-tok-1", More: true, PageIndex: 0, TotalFacts: 2},
					Cursor: &ScopeCursorUpdate{ETag: `W/"early-etag"`},
				},
			},
		}
		store := &fakeScopeCursorStore{found: false}
		inst, reader := newScopeCursorTestInstruments(t)
		source := mustNewScopeCursorSource(t, script, store, inst, nil)

		collected, ok, err := source.NextClaimed(context.Background(), item)
		if err == nil || ok {
			t.Fatalf("NextClaimed() ok=%t err=%v, want terminal invalid_result", ok, err)
		}
		assertFailure(t, err, FailureClassInvalidResult, true)
		if len(script.requests) != 1 {
			t.Fatalf("runner calls = %d, want 1", len(script.requests))
		}
		if got := collectFacts(t, collected); len(got) != 0 {
			t.Fatalf("collected facts = %d, want 0", len(got))
		}
		metrics := readScopeCursorMetrics(t, reader)
		if metrics[scopeCursorMetricKey{"terraform_state", telemetry.CollectorCursorOutcomeInvalidCursor}] != 1 {
			t.Fatalf("metrics = %v, want invalid_cursor=1", metrics)
		}
	})

	t.Run("cursor on retryable, terminal, or continuation verdict page fails closed", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name  string
			calls func(workflow.WorkItem) []CallResult
		}{
			{
				name: "single-page retryable with cursor",
				calls: func(item workflow.WorkItem) []CallResult {
					return []CallResult{{
						Result: retryableResult(item),
						Cursor: &ScopeCursorUpdate{ETag: `W/"retry-etag"`},
					}}
				},
			},
			{
				name: "single-page terminal with cursor",
				calls: func(item workflow.WorkItem) []CallResult {
					return []CallResult{{
						Result: terminalResult(item),
						Cursor: &ScopeCursorUpdate{Hold: true},
					}}
				},
			},
			{
				name: "continuation verdict page with cursor",
				calls: func(item workflow.WorkItem) []CallResult {
					return []CallResult{
						{
							Result: completeV1Alpha3Result(item, testSDKFact(item)),
							Page:   &ResultPage{Cursor: "page-tok-1", More: true, PageIndex: 0, TotalFacts: 2},
						},
						{
							Result: retryableResult(item),
							Cursor: &ScopeCursorUpdate{ETag: `W/"verdict-etag"`},
						},
					}
				},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				item := scopeCursorTestWorkItem()
				script := &scriptRunner{calls: tc.calls(item)}
				store := &fakeScopeCursorStore{found: false}
				inst, reader := newScopeCursorTestInstruments(t)
				source := mustNewScopeCursorSource(t, script, store, inst, nil)

				_, ok, err := source.NextClaimed(context.Background(), item)
				if err == nil || ok {
					t.Fatalf("NextClaimed() ok=%t err=%v, want terminal invalid_result", ok, err)
				}
				assertFailure(t, err, FailureClassInvalidResult, true)
				if len(store.advanceCalls) != 0 || len(store.touchCalls) != 0 {
					t.Fatalf("cursor writers unexpectedly armed: advance=%d touch=%d", len(store.advanceCalls), len(store.touchCalls))
				}
				metrics := readScopeCursorMetrics(t, reader)
				if metrics[scopeCursorMetricKey{"terraform_state", telemetry.CollectorCursorOutcomeInvalidCursor}] != 1 {
					t.Fatalf("metrics = %v, want invalid_cursor=1", metrics)
				}
			})
		}
	})
}

func TestValidateScopeCursorUpdateBoundsAndNoRawEcho(t *testing.T) {
	t.Parallel()

	rawCanary := "SENSITIVE_CURSOR_TOKEN_CANARY"

	badCases := []struct {
		name   string
		update *ScopeCursorUpdate
	}{
		{
			name:   "cursor_value exceeds 4096 bytes",
			update: &ScopeCursorUpdate{CursorValue: rawCanary + strings.Repeat("a", maxScopeCursorValueBytes-len(rawCanary)+1)},
		},
		{
			name:   "cursor_value contains NUL",
			update: &ScopeCursorUpdate{CursorValue: rawCanary + "\x00tail"},
		},
		{
			name:   "etag exceeds 512 bytes",
			update: &ScopeCursorUpdate{ETag: rawCanary + strings.Repeat("e", maxScopeCursorETagBytes-len(rawCanary)+1)},
		},
		{
			name:   "etag contains CR",
			update: &ScopeCursorUpdate{ETag: rawCanary + "\rbad"},
		},
		{
			name:   "etag contains LF",
			update: &ScopeCursorUpdate{ETag: rawCanary + "\nbad"},
		},
		{
			name:   "etag contains NUL",
			update: &ScopeCursorUpdate{ETag: rawCanary + "\x00bad"},
		},
		{
			name:   "serial exceeds 256 bytes",
			update: &ScopeCursorUpdate{Serial: rawCanary + strings.Repeat("9", maxScopeCursorSerialBytes-len(rawCanary)+1)},
		},
		{
			name:   "serial contains LF",
			update: &ScopeCursorUpdate{Serial: rawCanary + "\n9"},
		},
		{
			name:   "watermark_at not RFC3339",
			update: &ScopeCursorUpdate{WatermarkAt: rawCanary},
		},
		{
			name: "metadata exceeds 16 entries",
			update: &ScopeCursorUpdate{
				ETag: `W/"1"`,
				Metadata: func() map[string]string {
					m := make(map[string]string, 17)
					for i := range 17 {
						m[strings.Repeat("k", i+1)] = rawCanary
					}
					return m
				}(),
			},
		},
		{
			name:   "metadata empty key",
			update: &ScopeCursorUpdate{ETag: `W/"1"`, Metadata: map[string]string{"": rawCanary}},
		},
		{
			name:   "metadata key exceeds 64 bytes",
			update: &ScopeCursorUpdate{ETag: `W/"1"`, Metadata: map[string]string{rawCanary + strings.Repeat("k", 40): "v"}},
		},
		{
			name:   "metadata key contains NUL",
			update: &ScopeCursorUpdate{ETag: `W/"1"`, Metadata: map[string]string{rawCanary + "\x00": "v"}},
		},
		{
			name:   "metadata value exceeds 256 bytes",
			update: &ScopeCursorUpdate{ETag: `W/"1"`, Metadata: map[string]string{"k": rawCanary + strings.Repeat("v", 240)}},
		},
		{
			name:   "metadata value contains NUL",
			update: &ScopeCursorUpdate{ETag: `W/"1"`, Metadata: map[string]string{"k": rawCanary + "\x00"}},
		},
		{
			name: "metadata compact JSON exceeds 4096 bytes",
			update: &ScopeCursorUpdate{
				ETag: `W/"1"`,
				Metadata: func() map[string]string {
					// 16 entries * (64B key + 256B val + overhead) > 4096B
					m := make(map[string]string, 16)
					for i := range 16 {
						key := strings.Repeat("a", 50) + string(rune('a'+i))
						m[key] = rawCanary + strings.Repeat("v", 256-len(rawCanary))
					}
					return m
				}(),
			},
		},
		{
			name:   "hold true with etag",
			update: &ScopeCursorUpdate{Hold: true, ETag: rawCanary},
		},
		{
			name:   "hold true with metadata",
			update: &ScopeCursorUpdate{Hold: true, Metadata: map[string]string{"k": rawCanary}},
		},
		{
			name:   "hold false with all empty advance fields",
			update: &ScopeCursorUpdate{Hold: false},
		},
		{
			name:   "hold false with whitespace-only advance fields",
			update: &ScopeCursorUpdate{Hold: false, CursorValue: "   ", ETag: "\t"},
		},
	}

	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			item := scopeCursorTestWorkItem()
			script := &scriptRunner{calls: []CallResult{{
				Result: completeV1Alpha3Result(item, testSDKFact(item)),
				Cursor: tc.update,
			}}}
			store := &fakeScopeCursorStore{}
			inst, reader := newScopeCursorTestInstruments(t)
			source := mustNewScopeCursorSource(t, script, store, inst, nil)

			_, ok, err := source.NextClaimed(context.Background(), item)
			if err == nil || ok {
				t.Fatalf("NextClaimed() ok=%t err=%v, want terminal invalid_result", ok, err)
			}
			assertFailure(t, err, FailureClassInvalidResult, true)
			if strings.Contains(err.Error(), rawCanary) {
				t.Fatalf("error = %q, must never echo raw cursor value", err.Error())
			}
			metrics := readScopeCursorMetrics(t, reader)
			if metrics[scopeCursorMetricKey{"terraform_state", telemetry.CollectorCursorOutcomeInvalidCursor}] != 1 {
				t.Fatalf("metrics = %v, want invalid_cursor=1", metrics)
			}
		})
	}

	// Exact boundary valid cursor passes.
	boundary := &ScopeCursorUpdate{
		CursorValue: strings.Repeat("c", maxScopeCursorValueBytes),
		ETag:        strings.Repeat("e", maxScopeCursorETagBytes),
		Serial:      strings.Repeat("s", maxScopeCursorSerialBytes),
		WatermarkAt: "2026-07-08T12:00:00.123456Z",
		Metadata:    map[string]string{strings.Repeat("k", maxScopeCursorMetadataKeyBytes): strings.Repeat("v", maxScopeCursorMetadataValBytes)},
	}
	wm, err := validateScopeCursorUpdate(boundary)
	if err != nil {
		t.Fatalf("validateScopeCursorUpdate(boundary) error = %v", err)
	}
	if wm == nil || wm.Location() != time.UTC {
		t.Fatalf("parsed watermark = %v, want UTC timestamp", wm)
	}
}

func TestResolveResultScopeCursorArmingMatrix(t *testing.T) {
	t.Parallel()

	watermark := time.Date(2026, time.July, 8, 11, 0, 0, 0, time.UTC)
	stored := ScopeCursorState{
		CursorValue: "tok-1",
		ETag:        `W/"etag-1"`,
		Serial:      "10",
		WatermarkAt: &watermark,
		Metadata:    map[string]string{"mode": "etag"},
		CASVersion:  4,
		UpdatedAt:   watermark,
	}

	t.Run("complete without cursor never auto-writes from FreshnessHint", func(t *testing.T) {
		t.Parallel()
		item := scopeCursorTestWorkItem()
		res := completeV1Alpha3Result(item, testSDKFact(item))
		res.Generation.FreshnessHint = `W/"freshness-hint-should-not-write"`
		script := &scriptRunner{calls: []CallResult{{Result: res}}}
		store := &fakeScopeCursorStore{found: false}
		inst, reader := newScopeCursorTestInstruments(t)
		source := mustNewScopeCursorSource(t, script, store, inst, nil)

		collected, ok, err := source.NextClaimed(context.Background(), item)
		if err != nil || !ok {
			t.Fatalf("NextClaimed() ok=%t err=%v", ok, err)
		}
		if collected.StateWriter != nil || collected.FreshnessSkipStateWriter != nil || len(store.advanceCalls) != 0 || len(store.touchCalls) != 0 {
			t.Fatalf("expected nil StateWriter and FreshnessSkipStateWriter (explicit opt-in only), got writer=%v freshness=%v advance=%d touch=%d",
				collected.StateWriter != nil, collected.FreshnessSkipStateWriter != nil, len(store.advanceCalls), len(store.touchCalls))
		}
		metrics := readScopeCursorMetrics(t, reader)
		want := map[scopeCursorMetricKey]int64{
			{"terraform_state", telemetry.CollectorCursorOutcomeMiss}: 1,
		}
		if !maps.Equal(metrics, want) {
			t.Fatalf("metrics = %v, want %v", metrics, want)
		}
	})

	t.Run("complete with cursor hold=true arms nothing and emits held", func(t *testing.T) {
		t.Parallel()
		item := scopeCursorTestWorkItem()
		script := &scriptRunner{calls: []CallResult{{
			Result: completeV1Alpha3Result(item, testSDKFact(item)),
			Cursor: &ScopeCursorUpdate{Hold: true},
		}}}
		store := &fakeScopeCursorStore{found: true, state: stored}
		inst, reader := newScopeCursorTestInstruments(t)
		source := mustNewScopeCursorSource(t, script, store, inst, nil)

		collected, ok, err := source.NextClaimed(context.Background(), item)
		if err != nil || !ok {
			t.Fatalf("NextClaimed() ok=%t err=%v", ok, err)
		}
		if collected.StateWriter != nil || collected.FreshnessSkipStateWriter != nil || len(store.advanceCalls) != 0 || len(store.touchCalls) != 0 {
			t.Fatalf("expected nil StateWriter and FreshnessSkipStateWriter on hold=true")
		}
		metrics := readScopeCursorMetrics(t, reader)
		want := map[scopeCursorMetricKey]int64{
			{"terraform_state", telemetry.CollectorCursorOutcomeInjected}: 1,
			{"terraform_state", telemetry.CollectorCursorOutcomeHeld}:     1,
		}
		if !maps.Equal(metrics, want) {
			t.Fatalf("metrics = %v, want %v", metrics, want)
		}
	})

	t.Run("partial with cursor arms CompareAndAdvanceWriter AllowCASConflictHold=false and OnCASConflict telemetry", func(t *testing.T) {
		t.Parallel()
		item := scopeCursorTestWorkItem()
		script := &scriptRunner{calls: []CallResult{{
			Result: partialResult(item, testSDKFact(item)),
			Cursor: &ScopeCursorUpdate{ETag: `W/"etag-2"`, Serial: "11"},
		}}}
		store := &fakeScopeCursorStore{found: true, state: stored, simulateConflict: true}
		inst, reader := newScopeCursorTestInstruments(t)
		source := mustNewScopeCursorSource(t, script, store, inst, nil)

		collected, ok, err := source.NextClaimed(context.Background(), item)
		if err != nil || !ok {
			t.Fatalf("NextClaimed() ok=%t err=%v", ok, err)
		}
		if collected.StateWriter == nil || collected.FreshnessSkipStateWriter == nil || len(store.advanceCalls) != 2 {
			t.Fatalf("expected commit + freshness-skip CompareAndAdvanceWriter armed, got writer=%v freshness=%v calls=%d",
				collected.StateWriter != nil, collected.FreshnessSkipStateWriter != nil, len(store.advanceCalls))
		}
		call := store.advanceCalls[0]
		if call.expectedVersion != 4 || call.opts.AllowCASConflictHold || call.update.Outcome != string(sdkcollector.ResultPartial) {
			t.Fatalf("advance call = %+v", call)
		}
		freshnessCall := store.advanceCalls[1]
		if freshnessCall.expectedVersion != 4 || !freshnessCall.opts.AllowCASConflictHold || freshnessCall.update.Outcome != string(sdkcollector.ResultUnchanged) {
			t.Fatalf("freshness advance call = %+v", freshnessCall)
		}
		if err := collected.StateWriter(context.Background(), nil); err == nil {
			t.Fatal("StateWriter() on CAS conflict with AllowCASConflictHold=false returned nil, want error")
		}
		// FreshnessSkipStateWriter holds CAS conflict cleanly and emits cas_conflict.
		if err := collected.FreshnessSkipStateWriter(context.Background(), nil); err != nil {
			t.Fatalf("FreshnessSkipStateWriter() on CAS conflict returned %v, want nil", err)
		}
		metrics := readScopeCursorMetrics(t, reader)
		want := map[scopeCursorMetricKey]int64{
			{"terraform_state", telemetry.CollectorCursorOutcomeInjected}:    1,
			{"terraform_state", telemetry.CollectorCursorOutcomeAdvanced}:    1,
			{"terraform_state", telemetry.CollectorCursorOutcomeCASConflict}: 2,
		}
		if !maps.Equal(metrics, want) {
			t.Fatalf("metrics = %v, want %v", metrics, want)
		}
	})

	t.Run("complete with identical stored cursor arms CompareAndAdvance for commit and TouchUnchanged for freshness skip", func(t *testing.T) {
		t.Parallel()
		item := scopeCursorTestWorkItem()
		script := &scriptRunner{calls: []CallResult{{
			Result: completeV1Alpha3Result(item, testSDKFact(item)),
			Cursor: &ScopeCursorUpdate{
				CursorValue: "tok-1",
				ETag:        `W/"etag-1"`,
				Serial:      "10",
				WatermarkAt: "2026-07-08T11:00:00Z",
				Metadata:    map[string]string{"mode": "etag"},
			},
		}}}
		store := &fakeScopeCursorStore{found: true, state: stored}
		inst, reader := newScopeCursorTestInstruments(t)
		source := mustNewScopeCursorSource(t, script, store, inst, nil)

		collected, ok, err := source.NextClaimed(context.Background(), item)
		if err != nil || !ok {
			t.Fatalf("NextClaimed() ok=%t err=%v", ok, err)
		}
		if collected.StateWriter == nil || collected.FreshnessSkipStateWriter == nil {
			t.Fatalf("expected both StateWriter and FreshnessSkipStateWriter armed")
		}
		if len(store.advanceCalls) != 1 || store.advanceCalls[0].opts.AllowCASConflictHold || store.advanceCalls[0].expectedVersion != 4 {
			t.Fatalf("advanceCalls = %+v", store.advanceCalls)
		}
		if len(store.touchCalls) != 1 || !store.touchCalls[0].opts.AllowCASConflictHold || store.touchCalls[0].expectedVersion != 4 {
			t.Fatalf("touchCalls = %+v", store.touchCalls)
		}
		metrics := readScopeCursorMetrics(t, reader)
		want := map[scopeCursorMetricKey]int64{
			{"terraform_state", telemetry.CollectorCursorOutcomeInjected}: 1,
			{"terraform_state", telemetry.CollectorCursorOutcomeAdvanced}: 1,
		}
		if !maps.Equal(metrics, want) {
			t.Fatalf("metrics = %v, want %v", metrics, want)
		}
	})

	t.Run("unchanged with stored cursor and no cursor update arms TouchUnchangedWriter AllowCASConflictHold=true", func(t *testing.T) {
		t.Parallel()
		item := scopeCursorTestWorkItem()
		script := &scriptRunner{calls: []CallResult{{Result: unchangedResult(item)}}}
		store := &fakeScopeCursorStore{found: true, state: stored, simulateConflict: true}
		inst, reader := newScopeCursorTestInstruments(t)
		source := mustNewScopeCursorSource(t, script, store, inst, nil)

		collected, ok, err := source.NextClaimed(context.Background(), item)
		if err != nil || !ok || !collected.Unchanged {
			t.Fatalf("NextClaimed() ok=%t unchanged=%t err=%v", ok, collected.Unchanged, err)
		}
		if collected.StateWriter == nil || len(store.touchCalls) != 1 || len(store.advanceCalls) != 0 {
			t.Fatalf("expected 1 TouchUnchangedWriter, got touch=%d advance=%d", len(store.touchCalls), len(store.advanceCalls))
		}
		if !store.touchCalls[0].opts.AllowCASConflictHold || store.touchCalls[0].expectedVersion != 4 {
			t.Fatalf("touch call = %+v", store.touchCalls[0])
		}
		// CAS conflict on unchanged holds cleanly and emits cas_conflict.
		if err := collected.StateWriter(context.Background(), nil); err != nil {
			t.Fatalf("StateWriter() on unchanged CAS conflict err = %v, want nil", err)
		}
		metrics := readScopeCursorMetrics(t, reader)
		want := map[scopeCursorMetricKey]int64{
			{"terraform_state", telemetry.CollectorCursorOutcomeInjected}:              1,
			{"terraform_state", telemetry.CollectorCursorOutcomeUnchangedShortCircuit}: 1,
			{"terraform_state", telemetry.CollectorCursorOutcomeCASConflict}:           1,
		}
		if !maps.Equal(metrics, want) {
			t.Fatalf("metrics = %v, want %v", metrics, want)
		}
	})

	t.Run("unchanged with identical cursor fields arms TouchUnchangedWriter", func(t *testing.T) {
		t.Parallel()
		item := scopeCursorTestWorkItem()
		script := &scriptRunner{calls: []CallResult{{
			Result: unchangedResult(item),
			Cursor: &ScopeCursorUpdate{
				CursorValue: "tok-1",
				ETag:        `W/"etag-1"`,
				Serial:      "10",
				WatermarkAt: "2026-07-08T11:00:00Z",
				Metadata:    map[string]string{"mode": "etag"},
			},
		}}}
		store := &fakeScopeCursorStore{found: true, state: stored}
		inst, reader := newScopeCursorTestInstruments(t)
		source := mustNewScopeCursorSource(t, script, store, inst, nil)

		collected, ok, err := source.NextClaimed(context.Background(), item)
		if err != nil || !ok {
			t.Fatalf("NextClaimed() ok=%t err=%v", ok, err)
		}
		if collected.StateWriter == nil || len(store.touchCalls) != 1 || len(store.advanceCalls) != 0 {
			t.Fatalf("expected TouchUnchangedWriter for identical cursor, got touch=%d advance=%d", len(store.touchCalls), len(store.advanceCalls))
		}
		metrics := readScopeCursorMetrics(t, reader)
		if metrics[scopeCursorMetricKey{"terraform_state", telemetry.CollectorCursorOutcomeUnchangedShortCircuit}] != 1 {
			t.Fatalf("metrics = %v, want unchanged_short_circuit=1", metrics)
		}
	})

	t.Run("unchanged with rotated cursor fields arms CompareAndAdvanceWriter AllowCASConflictHold=true", func(t *testing.T) {
		t.Parallel()
		item := scopeCursorTestWorkItem()
		script := &scriptRunner{calls: []CallResult{{
			Result: unchangedResult(item),
			Cursor: &ScopeCursorUpdate{ETag: `W/"etag-rotated"`},
		}}}
		store := &fakeScopeCursorStore{found: true, state: stored}
		inst, reader := newScopeCursorTestInstruments(t)
		source := mustNewScopeCursorSource(t, script, store, inst, nil)

		collected, ok, err := source.NextClaimed(context.Background(), item)
		if err != nil || !ok {
			t.Fatalf("NextClaimed() ok=%t err=%v", ok, err)
		}
		if collected.StateWriter == nil || len(store.advanceCalls) != 1 || len(store.touchCalls) != 0 {
			t.Fatalf("expected CompareAndAdvanceWriter for rotated unchanged cursor, got advance=%d touch=%d", len(store.advanceCalls), len(store.touchCalls))
		}
		call := store.advanceCalls[0]
		if call.expectedVersion != 4 || !call.opts.AllowCASConflictHold || call.update.Outcome != string(sdkcollector.ResultUnchanged) {
			t.Fatalf("advance call = %+v", call)
		}
		metrics := readScopeCursorMetrics(t, reader)
		want := map[scopeCursorMetricKey]int64{
			{"terraform_state", telemetry.CollectorCursorOutcomeInjected}:              1,
			{"terraform_state", telemetry.CollectorCursorOutcomeUnchangedShortCircuit}: 1,
		}
		if !maps.Equal(metrics, want) {
			t.Fatalf("metrics = %v, want %v", metrics, want)
		}
	})

	t.Run("unchanged with hold=true over stored cursor touches and emits held", func(t *testing.T) {
		t.Parallel()
		item := scopeCursorTestWorkItem()
		script := &scriptRunner{calls: []CallResult{{
			Result: unchangedResult(item),
			Cursor: &ScopeCursorUpdate{Hold: true},
		}}}
		store := &fakeScopeCursorStore{found: true, state: stored}
		inst, reader := newScopeCursorTestInstruments(t)
		source := mustNewScopeCursorSource(t, script, store, inst, nil)

		collected, ok, err := source.NextClaimed(context.Background(), item)
		if err != nil || !ok {
			t.Fatalf("NextClaimed() ok=%t err=%v", ok, err)
		}
		if collected.StateWriter == nil || len(store.touchCalls) != 1 || len(store.advanceCalls) != 0 {
			t.Fatalf("expected TouchUnchangedWriter, got touch=%d advance=%d", len(store.touchCalls), len(store.advanceCalls))
		}
		metrics := readScopeCursorMetrics(t, reader)
		want := map[scopeCursorMetricKey]int64{
			{"terraform_state", telemetry.CollectorCursorOutcomeInjected}: 1,
			{"terraform_state", telemetry.CollectorCursorOutcomeHeld}:     1,
		}
		if !maps.Equal(metrics, want) {
			t.Fatalf("metrics = %v, want %v", metrics, want)
		}
	})

	t.Run("unchanged with no stored cursor and no cursor update keeps StateWriter nil", func(t *testing.T) {
		t.Parallel()
		item := scopeCursorTestWorkItem()
		script := &scriptRunner{calls: []CallResult{{Result: unchangedResult(item)}}}
		store := &fakeScopeCursorStore{found: false}
		inst, reader := newScopeCursorTestInstruments(t)
		source := mustNewScopeCursorSource(t, script, store, inst, nil)

		collected, ok, err := source.NextClaimed(context.Background(), item)
		if err != nil || !ok || !collected.Unchanged {
			t.Fatalf("NextClaimed() ok=%t unchanged=%t err=%v", ok, collected.Unchanged, err)
		}
		if collected.StateWriter != nil || len(store.touchCalls) != 0 || len(store.advanceCalls) != 0 {
			t.Fatalf("expected nil StateWriter on miss+unchanged without cursor")
		}
		metrics := readScopeCursorMetrics(t, reader)
		want := map[scopeCursorMetricKey]int64{
			{"terraform_state", telemetry.CollectorCursorOutcomeMiss}:                  1,
			{"terraform_state", telemetry.CollectorCursorOutcomeUnchangedShortCircuit}: 1,
		}
		if !maps.Equal(metrics, want) {
			t.Fatalf("metrics = %v, want %v", metrics, want)
		}
	})

	t.Run("unchanged with no stored cursor and non-hold cursor seeds CompareAndAdvanceWriter at version 0", func(t *testing.T) {
		t.Parallel()
		item := scopeCursorTestWorkItem()
		script := &scriptRunner{calls: []CallResult{{
			Result: unchangedResult(item),
			Cursor: &ScopeCursorUpdate{ETag: `W/"seed-etag"`},
		}}}
		store := &fakeScopeCursorStore{found: false}
		inst, _ := newScopeCursorTestInstruments(t)
		source := mustNewScopeCursorSource(t, script, store, inst, nil)

		collected, ok, err := source.NextClaimed(context.Background(), item)
		if err != nil || !ok {
			t.Fatalf("NextClaimed() ok=%t err=%v", ok, err)
		}
		if collected.StateWriter == nil || len(store.advanceCalls) != 1 || store.advanceCalls[0].expectedVersion != 0 || !store.advanceCalls[0].opts.AllowCASConflictHold {
			t.Fatalf("advanceCalls = %+v", store.advanceCalls)
		}
	})
}

type stubCommitPolicy struct {
	decision ClaimCommitDecision
	err      error
}

func (p stubCommitPolicy) CommitPolicy(_ workflow.WorkItem, _ time.Time, _ []facts.Envelope) (ClaimCommitDecision, error) {
	return p.decision, p.err
}

func TestScopeCursorChainsAfterCommitPolicyAndFreshnessSkipHelper(t *testing.T) {
	t.Parallel()

	item := scopeCursorTestWorkItem()
	var order []string
	store := &fakeScopeCursorStore{found: false, writerOrder: &order}
	policy := stubCommitPolicy{
		decision: ClaimCommitDecision{
			Handled: true,
			StateWriter: func(context.Context, collector.CommitExecutor) error {
				order = append(order, "commit_policy")
				return nil
			},
		},
	}
	script := &scriptRunner{calls: []CallResult{{
		Result: completeV1Alpha3Result(item, testSDKFact(item)),
		Cursor: &ScopeCursorUpdate{Serial: "77"},
	}}}
	inst, _ := newScopeCursorTestInstruments(t)
	source := mustNewScopeCursorSource(t, script, store, inst, policy)

	collected, ok, err := source.NextClaimed(context.Background(), item)
	if err != nil || !ok {
		t.Fatalf("NextClaimed() ok=%t err=%v", ok, err)
	}
	if collected.StateWriter == nil || collected.FreshnessSkipStateWriter == nil {
		t.Fatal("StateWriter and FreshnessSkipStateWriter must both be armed")
	}
	if err := collected.StateWriter(context.Background(), nil); err != nil {
		t.Fatalf("StateWriter() err = %v", err)
	}
	if !slices.Equal(order, []string{"commit_policy", "scope_cursor_advance"}) {
		t.Fatalf("writer order = %v, want [commit_policy scope_cursor_advance]", order)
	}
	if err := collected.FreshnessSkipStateWriter(context.Background(), nil); err != nil {
		t.Fatalf("FreshnessSkipStateWriter() err = %v", err)
	}
	if !slices.Equal(order, []string{"commit_policy", "scope_cursor_advance", "scope_cursor_advance"}) {
		t.Fatalf("writer order after freshness skip = %v", order)
	}

	// Wave 2A armFreshnessSkipCursorWriter helper: seeds on miss, touches on match, nil on hold/nil.
	res := completeV1Alpha3Result(item, testSDKFact(item))
	if w := source.armFreshnessSkipCursorWriter(item, res, scopeCursorLookup{}, nil); w != nil {
		t.Fatal("armFreshnessSkipCursorWriter(nil) != nil")
	}
	if w := source.armFreshnessSkipCursorWriter(item, res, scopeCursorLookup{}, &ScopeCursorUpdate{Hold: true}); w != nil {
		t.Fatal("armFreshnessSkipCursorWriter(hold) != nil")
	}
	store2 := &fakeScopeCursorStore{}
	source2 := mustNewScopeCursorSource(t, &scriptRunner{}, store2, inst, nil)
	if w := source2.armFreshnessSkipCursorWriter(item, res, scopeCursorLookup{}, &ScopeCursorUpdate{Serial: "88"}); w == nil {
		t.Fatal("armFreshnessSkipCursorWriter(miss) = nil, want CompareAndAdvanceWriter")
	}
	if len(store2.advanceCalls) != 1 || !store2.advanceCalls[0].opts.AllowCASConflictHold || store2.advanceCalls[0].expectedVersion != 0 {
		t.Fatalf("advanceCalls = %+v", store2.advanceCalls)
	}
	matchedLookup := scopeCursorLookup{
		found: true,
		state: ScopeCursorState{Serial: "88", CASVersion: 2},
	}
	if w := source2.armFreshnessSkipCursorWriter(item, res, matchedLookup, &ScopeCursorUpdate{Serial: "88"}); w == nil {
		t.Fatal("armFreshnessSkipCursorWriter(match) = nil, want TouchUnchangedWriter")
	}
	if len(store2.touchCalls) != 1 || !store2.touchCalls[0].opts.AllowCASConflictHold || store2.touchCalls[0].expectedVersion != 2 {
		t.Fatalf("touchCalls = %+v", store2.touchCalls)
	}
}

func injectTopLevelJSONField(t *testing.T, raw []byte, key string, value any) []byte {
	t.Helper()
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	obj[key] = value
	encoded, err := json.Marshal(obj)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	return encoded
}

// TestScopeCursorV1Alpha1WireAndLifecycle locks the collector-sdk/v1alpha1 +
// top-level "cursor" contract on PagedRunner so v1alpha1 satellites can adopt
// host-owned cursors without a protocol bump, while legacy single-call
// decodeSDKResult continues failing closed (arbiter Wave 0 ruling).
func TestScopeCursorV1Alpha1WireAndLifecycle(t *testing.T) {
	t.Parallel()

	item := scopeCursorTestWorkItem()
	v1Manifest := testManifest()
	v1Manifest.Spec.CollectorKinds = []string{string(scope.CollectorTerraformState)}

	newV1Source := func(t *testing.T, runner Runner, store ScopeCursorStore, inst *telemetry.Instruments) *Source {
		t.Helper()
		src, err := NewSource(Config{
			Manifest:            v1Manifest,
			CollectorInstanceID: item.CollectorInstanceID,
			ScopeKind:           scope.KindRepository,
			ConfigHandle:        "cfg-scorecard",
			Config:              map[string]any{"fixture": "tfstate"},
			Runner:              runner,
			Clock:               testObservedAt,
			ScopeCursorStore:    store,
			Instruments:         inst,
		})
		if err != nil {
			t.Fatalf("NewSource(v1alpha1) error = %v", err)
		}
		return src
	}

	completeV1 := baseResult(item, sdkcollector.ResultComplete)
	completeV1.ProtocolVersion = sdkcollector.ProtocolVersionV1Alpha1
	completeV1.Facts = []sdkcollector.Fact{testSDKFact(item)}
	completeV1.Statuses = []sdkcollector.Status{{Class: sdkcollector.StatusComplete, FactCount: 1}}

	partialV1 := baseResult(item, sdkcollector.ResultPartial)
	partialV1.ProtocolVersion = sdkcollector.ProtocolVersionV1Alpha1
	partialV1.Facts = []sdkcollector.Fact{testSDKFact(item)}
	partialV1.Statuses = []sdkcollector.Status{{Class: sdkcollector.StatusWarning, Partial: true, WarningCount: 1, FactCount: 1}}

	unchangedV1 := baseResult(item, sdkcollector.ResultUnchanged)
	unchangedV1.ProtocolVersion = sdkcollector.ProtocolVersionV1Alpha1
	unchangedV1.Statuses = []sdkcollector.Status{{Class: sdkcollector.StatusProgress, FactCount: 0}}

	t.Run("raw wire JSON decodes through decodePagedSDKResult and fails closed on decodeSDKResult", func(t *testing.T) {
		t.Parallel()
		rawBase, err := json.Marshal(completeV1)
		if err != nil {
			t.Fatalf("json.Marshal: %v", err)
		}
		wire := injectTopLevelJSONField(t, rawBase, "cursor", map[string]any{
			"cursor_value": "sha256:v1alpha1-digest",
			"etag":         `W/"v1"`,
			"serial":       "9",
		})
		call, err := decodePagedSDKResult(wire)
		if err != nil {
			t.Fatalf("decodePagedSDKResult(v1alpha1 + cursor) err = %v", err)
		}
		if call.Result.ProtocolVersion != sdkcollector.ProtocolVersionV1Alpha1 {
			t.Fatalf("ProtocolVersion = %q, want %q", call.Result.ProtocolVersion, sdkcollector.ProtocolVersionV1Alpha1)
		}
		if call.Page != nil {
			t.Fatalf("Page = %+v, want nil for v1alpha1", call.Page)
		}
		if call.Cursor == nil || call.Cursor.CursorValue != "sha256:v1alpha1-digest" || call.Cursor.ETag != `W/"v1"` || call.Cursor.Serial != "9" {
			t.Fatalf("Cursor = %+v", call.Cursor)
		}
		if _, err := decodeSDKResult(wire); !errors.Is(err, errSingleCallCursorUnsupported) {
			t.Fatalf("decodeSDKResult(v1alpha1 + cursor) err = %v, want %v", err, errSingleCallCursorUnsupported)
		}
	})

	t.Run("complete advances cursor", func(t *testing.T) {
		t.Parallel()
		store := &fakeScopeCursorStore{}
		inst, reader := newScopeCursorTestInstruments(t)
		runner := &scriptRunner{calls: []CallResult{{
			Result: completeV1,
			Cursor: &ScopeCursorUpdate{ETag: `W/"etag-1"`, Serial: "1"},
		}}}
		src := newV1Source(t, runner, store, inst)
		collected, ok, err := src.NextClaimed(context.Background(), item)
		if err != nil || !ok {
			t.Fatalf("NextClaimed(complete) ok=%t err=%v", ok, err)
		}
		if collected.StateWriter == nil || collected.FreshnessSkipStateWriter == nil ||
			len(store.advanceCalls) != 2 ||
			store.advanceCalls[0].update.ETag != `W/"etag-1"` ||
			store.advanceCalls[0].opts.AllowCASConflictHold ||
			!store.advanceCalls[1].opts.AllowCASConflictHold {
			t.Fatalf("advanceCalls = %+v", store.advanceCalls)
		}
		metrics := readScopeCursorMetrics(t, reader)
		if metrics[scopeCursorMetricKey{collectorKind: "terraform_state", outcome: "advanced"}] != 1 {
			t.Fatalf("metrics = %+v, want advanced=1", metrics)
		}
	})

	t.Run("unchanged short-circuits and touches stored cursor", func(t *testing.T) {
		t.Parallel()
		store := &fakeScopeCursorStore{
			found: true,
			state: ScopeCursorState{ETag: `W/"etag-1"`, Serial: "1", CASVersion: 2},
		}
		inst, reader := newScopeCursorTestInstruments(t)
		runner := &scriptRunner{calls: []CallResult{{
			Result: unchangedV1,
			Cursor: &ScopeCursorUpdate{ETag: `W/"etag-1"`, Serial: "1"},
		}}}
		src := newV1Source(t, runner, store, inst)
		collected, ok, err := src.NextClaimed(context.Background(), item)
		if err != nil || !ok {
			t.Fatalf("NextClaimed(unchanged) ok=%t err=%v", ok, err)
		}
		if !collected.Unchanged || collected.StateWriter == nil || len(store.touchCalls) != 1 || store.touchCalls[0].expectedVersion != 2 {
			t.Fatalf("unchanged=%t touchCalls=%+v", collected.Unchanged, store.touchCalls)
		}
		metrics := readScopeCursorMetrics(t, reader)
		if metrics[scopeCursorMetricKey{collectorKind: "terraform_state", outcome: "unchanged_short_circuit"}] != 1 {
			t.Fatalf("metrics = %+v, want unchanged_short_circuit=1", metrics)
		}
	})

	t.Run("partial with hold=true holds cursor without advancing", func(t *testing.T) {
		t.Parallel()
		store := &fakeScopeCursorStore{
			found: true,
			state: ScopeCursorState{ETag: `W/"etag-1"`, CASVersion: 2},
		}
		inst, reader := newScopeCursorTestInstruments(t)
		runner := &scriptRunner{calls: []CallResult{{
			Result: partialV1,
			Cursor: &ScopeCursorUpdate{Hold: true},
		}}}
		src := newV1Source(t, runner, store, inst)
		collected, ok, err := src.NextClaimed(context.Background(), item)
		if err != nil || !ok {
			t.Fatalf("NextClaimed(partial hold) ok=%t err=%v", ok, err)
		}
		if collected.StateWriter != nil || len(store.advanceCalls) != 0 || len(store.touchCalls) != 0 {
			t.Fatalf("partial hold must not arm cursor writes: advance=%d touch=%d", len(store.advanceCalls), len(store.touchCalls))
		}
		metrics := readScopeCursorMetrics(t, reader)
		if metrics[scopeCursorMetricKey{collectorKind: "terraform_state", outcome: "held"}] != 1 {
			t.Fatalf("metrics = %+v, want held=1", metrics)
		}
	})

	t.Run("retryable and terminal reject cursor", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name   string
			state  sdkcollector.ResultState
			status sdkcollector.Status
		}{
			{
				name:   "retryable",
				state:  sdkcollector.ResultRetryable,
				status: sdkcollector.Status{Class: sdkcollector.StatusFailure, FailureClass: "rate_limited", RetryAfterSeconds: 30},
			},
			{
				name:   "terminal",
				state:  sdkcollector.ResultTerminal,
				status: sdkcollector.Status{Class: sdkcollector.StatusFailure, FailureClass: "auth_denied"},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				res := baseResult(item, tc.state)
				res.ProtocolVersion = sdkcollector.ProtocolVersionV1Alpha1
				res.Statuses = []sdkcollector.Status{tc.status}
				store := &fakeScopeCursorStore{}
				inst, reader := newScopeCursorTestInstruments(t)
				runner := &scriptRunner{calls: []CallResult{{
					Result: res,
					Cursor: &ScopeCursorUpdate{Hold: true},
				}}}
				src := newV1Source(t, runner, store, inst)
				_, ok, err := src.NextClaimed(context.Background(), item)
				if err == nil || ok {
					t.Fatalf("NextClaimed(%s + cursor) ok=%t err=%v, want terminal rejection", tc.name, ok, err)
				}
				var failure extensionFailure
				if !errors.As(err, &failure) || failure.class != FailureClassInvalidResult || !failure.terminal {
					t.Fatalf("failure = %+v, want terminal invalid_result", err)
				}
				metrics := readScopeCursorMetrics(t, reader)
				if metrics[scopeCursorMetricKey{collectorKind: "terraform_state", outcome: "invalid_cursor"}] != 1 {
					t.Fatalf("metrics = %+v, want invalid_cursor=1", metrics)
				}
			})
		}
	})
}
