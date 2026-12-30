// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package overlay

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"reflect"
	"strings"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/deltachain"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

func factRow(factID, scopeID, genID, factKind, stableKey string, observedAt time.Time, tombstone bool, payloadJSON string) []any {
	return []any{
		factID, scopeID, genID, factKind, stableKey,
		"1.0.0", "git", int64(1), "high", "git",
		"src-" + factID, "file:///repo/" + factID, "rec-" + factID,
		observedAt, tombstone, []byte(payloadJSON),
	}
}

func TestWithSnapshotCachesTargetsNestsAndRefusesWrites(t *testing.T) {
	t.Parallel()

	q := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			{Data: [][]any{{"scope-1", "delta-1", "base-sha", "union-sha", `["base-a","base-b"]`, false}}},
		},
	}
	var gotFirst, gotSecond []Target
	err := WithSnapshot(context.Background(), Env{DB: q}, func(outer *Snapshot) error {
		var err error
		gotFirst, err = outer.DeltaTargets(context.Background())
		if err != nil {
			return err
		}
		gotSecond, err = outer.DeltaTargets(context.Background())
		if err != nil {
			return err
		}
		if _, execErr := outer.Env().DB.ExecContext(context.Background(), "DELETE FROM fact_records"); execErr == nil {
			t.Fatal("expected read-only snapshot to reject ExecContext")
		}
		return WithSnapshot(context.Background(), outer.Env(), func(inner *Snapshot) error {
			if inner.Env().DB == nil {
				t.Fatal("nested snapshot DB is nil")
			}
			return nil
		})
	})
	if err != nil {
		t.Fatalf("WithSnapshot() error = %v", err)
	}
	if q.BeginReadOnlyRepeatableReadCalls != 1 {
		t.Fatalf("BeginReadOnlyRepeatableReadCalls = %d, want 1", q.BeginReadOnlyRepeatableReadCalls)
	}
	if len(q.Queries) != 1 || q.Queries[0].Query != TargetsQuery {
		t.Fatalf("queries = %d, want 1 TargetsQuery", len(q.Queries))
	}
	if !reflect.DeepEqual(gotFirst, gotSecond) || len(gotFirst) != 1 || gotFirst[0].ScopeID != "scope-1" {
		t.Fatalf("targets = %+v / %+v", gotFirst, gotSecond)
	}
	if gotFirst[0].Commits.Baseline != "base-sha" || gotFirst[0].Commits.UnionBase != "union-sha" {
		t.Fatalf("commits = %+v", gotFirst[0].Commits)
	}
	if !reflect.DeepEqual(gotFirst[0].BaseCandidates, []string{"base-a", "base-b"}) {
		t.Fatalf("base candidates = %v", gotFirst[0].BaseCandidates)
	}
}

func TestReadTargetsErrors(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("boom")
	if _, err := ReadTargets(context.Background(), &fake.ExecQueryer{
		QueryResponses: []fake.Rows{{FailWith: sentinel}},
	}); !errors.Is(err, sentinel) {
		t.Fatalf("query err = %v, want %v", err, sentinel)
	}
	if _, err := ReadTargets(context.Background(), &fake.ExecQueryer{
		QueryResponses: []fake.Rows{{Data: [][]any{{"only-one-col"}}}},
	}); err == nil {
		t.Fatal("expected scan error")
	}
	if _, err := ReadTargets(context.Background(), &fake.ExecQueryer{
		QueryResponses: []fake.Rows{{Data: [][]any{{"s1", "g1", "", "", "not-json", false}}}},
	}); err == nil {
		t.Fatal("expected invalid JSON decode error")
	}
	if _, err := ReadTargets(context.Background(), &fake.ExecQueryer{
		QueryResponses: []fake.Rows{{Data: [][]any{{"s1", "g1", "", "", "[]", false}}, IterErr: sentinel}},
	}); !errors.Is(err, sentinel) {
		t.Fatalf("iter err = %v, want %v", err, sentinel)
	}

	// Snapshot propagates ReadTargets error.
	if err := WithSnapshot(context.Background(), Env{DB: &fake.ExecQueryer{
		QueryResponses: []fake.Rows{{FailWith: sentinel}},
	}}, func(s *Snapshot) error {
		_, err := s.DeltaTargets(context.Background())
		return err
	}); !errors.Is(err, sentinel) {
		t.Fatalf("snapshot DeltaTargets err = %v, want %v", err, sentinel)
	}
}

func TestResolveLegacyBases(t *testing.T) {
	t.Parallel()

	if _, err := ResolveLegacyBases(context.Background(), Env{}, nil); err == nil {
		t.Fatal("expected nil DB error")
	}
	qEmpty := &fake.ExecQueryer{}
	if res, err := ResolveLegacyBases(context.Background(), Env{DB: qEmpty}, nil); err != nil || len(res) != 0 || len(qEmpty.Queries) != 0 {
		t.Fatalf("empty = (%v, %v, queries=%d)", res, err, len(qEmpty.Queries))
	}

	reqs := []LegacyBaseRequest{
		{ScopeID: "s1", GenerationID: "d1", Commits: deltachain.CommitsFor("c1", "")},
		{ScopeID: "s2", GenerationID: "d2", Commits: deltachain.CommitsFor("c2", "")},
		{ScopeID: "s3", GenerationID: "d3", Commits: deltachain.CommitsFor("c3-fence", "c3")},
		{ScopeID: "s4", GenerationID: "d4", Commits: deltachain.CommitsFor("c4", "")},
	}
	if _, err := ResolveLegacyBases(context.Background(), Env{DB: qEmpty}, []LegacyBaseRequest{reqs[0], reqs[0]}); err == nil {
		t.Fatal("expected duplicate scope error")
	}

	sentinel := errors.New("lookup down")
	if _, err := ResolveLegacyBases(context.Background(), Env{DB: &fake.ExecQueryer{
		QueryResponses: []fake.Rows{{FailWith: sentinel}},
	}}, reqs[:1]); !errors.Is(err, sentinel) {
		t.Fatalf("lookup err = %v, want %v", err, sentinel)
	}

	// Active + superseded pruned + superseded intact + missing.
	q := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			{Data: [][]any{
				{"s1", "b1", "active"},
				{"s2", "b2", "superseded"},
				{"s3", "b3", "superseded"},
			}},
			{Data: [][]any{{deltachain.RetentionHashID("scope", "s2")}}},
		},
	}
	resolved, err := ResolveLegacyBases(context.Background(), Env{DB: q}, reqs)
	if err != nil {
		t.Fatalf("ResolveLegacyBases() error = %v", err)
	}
	if resolved["s1"].BaseID != "b1" || resolved["s1"].Refused != nil {
		t.Fatalf("s1 = %+v", resolved["s1"])
	}
	if resolved["s2"].Refused == nil || resolved["s2"].BaseID != "" {
		t.Fatalf("s2 = %+v, want pruned refusal", resolved["s2"])
	}
	if resolved["s3"].BaseID != "b3" || resolved["s3"].Refused != nil {
		t.Fatalf("s3 = %+v, want intact superseded base", resolved["s3"])
	}
	if resolved["s4"].Refused == nil {
		t.Fatalf("s4 = %+v, want missing refusal", resolved["s4"])
	}

	// Probe failure logs at debug and sets ProbeErr + Refused on superseded only.
	probeErr := errors.New("probe down")
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	qProbe := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			{Data: [][]any{{"s1", "b1", "active"}, {"s2", "b2", "superseded"}}},
			{FailWith: probeErr},
		},
	}
	resProbe, err := ResolveLegacyBases(context.Background(), Env{DB: qProbe, Logger: logger}, reqs[:2])
	if err != nil {
		t.Fatalf("probe failure err = %v, want nil", err)
	}
	if resProbe["s1"].BaseID != "b1" || resProbe["s2"].Refused == nil || !errors.Is(resProbe["s2"].ProbeErr, probeErr) {
		t.Fatalf("resProbe = %+v", resProbe)
	}
	if !strings.Contains(logs.String(), "delta union retention probe failed") {
		t.Fatalf("expected debug log, got %q", logs.String())
	}
}

func TestBaseAndBaseWithRefusalsLegacyAndIncremental(t *testing.T) {
	t.Parallel()

	t1 := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	t2 := t1.Add(time.Second)
	t3 := t2.Add(time.Second)

	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst, err := telemetry.NewInstruments(mp.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	spanExporter := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(spanExporter))
	ctx, span := tp.Tracer("test").Start(context.Background(), "overlay-op")

	sink := Telemetry{
		Read:      "plain",
		Subject:   "test overlay",
		SpanEvent: "test.delta_union",
		Counter:   inst.PackageManifestDependencyReadDeltaUnion,
	}

	// Unreached target returns active untouched without queries.
	activeOnly := []facts.Envelope{{FactID: "f-a", ScopeID: "s-other", GenerationID: "g-other"}}
	gotUnreached, refusals, err := BaseWithRefusals(ctx, Env{DB: &fake.ExecQueryer{}}, sink, []Target{
		{ScopeID: "s-unused", GenerationID: "d-1", Commits: deltachain.CommitsFor("c1", "")},
	}, activeOnly, nil)
	if err != nil || len(refusals) != 0 || !reflect.DeepEqual(gotUnreached, activeOnly) {
		t.Fatalf("unreached = (%+v, %+v, %v)", gotUnreached, refusals, err)
	}

	// Legacy: no baseline, missing base (with warn), unmatched base, scope mismatch, and base found with sort+dedupe.
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn}))
	targets := []Target{
		{ScopeID: "s-nobase", GenerationID: "d-nobase"},
		{ScopeID: "s-missing", GenerationID: "d-missing", Commits: deltachain.CommitsFor("c-miss", "")},
		{ScopeID: "s-unmatched", GenerationID: "d-unmatched", Commits: deltachain.CommitsFor("c-unm", "")},
		{ScopeID: "s-mismatch", GenerationID: "d-mismatch", Commits: deltachain.CommitsFor("c-mis", "")},
		{ScopeID: "s-found", GenerationID: "d-found", Commits: deltachain.CommitsFor("c-ok", "")},
	}
	activeRows := []facts.Envelope{
		{FactID: "fa-nobase", ScopeID: "s-nobase", GenerationID: "d-nobase", ObservedAt: t2},
		{FactID: "fa-missing", ScopeID: "s-missing", GenerationID: "d-missing", ObservedAt: t2},
		{FactID: "fa-unmatched", ScopeID: "s-unmatched", GenerationID: "d-unmatched", ObservedAt: t2},
		{FactID: "fa-found", ScopeID: "s-found", GenerationID: "d-found", ObservedAt: t3},
	}
	baseRows := []facts.Envelope{
		{FactID: "fb-mismatch", ScopeID: "s-mismatch", GenerationID: "b-mismatch", StableFactKey: "k-mis", ObservedAt: t1, Payload: map[string]any{"relative_path": "a.go"}},
		{FactID: "fb-wrong-gen", ScopeID: "s-found", GenerationID: "b-other", StableFactKey: "k-other", ObservedAt: t1, Payload: map[string]any{"relative_path": "b.go"}},
		{FactID: "fb-keep", ScopeID: "s-found", GenerationID: "b-found", StableFactKey: "k-keep", ObservedAt: t1, Payload: map[string]any{"relative_path": "untouched.go"}},
		{FactID: "fa-found", ScopeID: "s-found", GenerationID: "b-found", StableFactKey: "k-dup", ObservedAt: t3, Payload: map[string]any{"relative_path": "untouched2.go"}},
	}
	q := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			{Data: [][]any{
				{"s-unmatched", "b-unmatched", "active"},
				{"s-mismatch", "b-mismatch", "active"},
				{"s-found", "b-found", "active"},
			}},
			{Data: [][]any{
				// s-mismatch has no delta_generation repository fact -> ScopeMismatch
				factRow("fr-mis", "s-mismatch", "d-mismatch", "repository", "repo:mis", t2, false, `{}`),
				// s-found has delta_generation repository fact touching touched.go
				factRow("fr-ok", "s-found", "d-found", "repository", "repo:ok", t2, false, `{"delta_generation":true,"path":"/r","delta_relative_paths":["touched.go"]}`),
			}},
		},
	}
	merged, refusals, err := BaseWithRefusals(ctx, Env{DB: q, Logger: logger}, sink, targets, activeRows, baseRows)
	if err != nil {
		t.Fatalf("BaseWithRefusals() error = %v", err)
	}
	if len(refusals) != 2 || refusals[0].Outcome != BaseMissing || refusals[1].Outcome != ScopeMismatch {
		t.Fatalf("refusals = %+v, want [BaseMissing, ScopeMismatch]", refusals)
	}
	// fb-keep (t1) should be sorted before t2 rows and fa-found (t3) should not duplicate.
	if len(merged) != 5 || merged[0].FactID != "fb-keep" || merged[len(merged)-1].FactID != "fa-found" {
		t.Fatalf("merged = %+v", merged)
	}
	if !strings.Contains(logs.String(), "delta base missing") || !strings.Contains(logs.String(), "no delta_generation repository fact") {
		t.Fatalf("expected warn logs, got %q", logs.String())
	}

	// Verify RecordFailure and span events + metrics.
	RecordFailure(ctx, sink)
	span.End()
	spans := spanExporter.GetSpans()
	if len(spans) != 1 || len(spans[0].Events) != 2 {
		t.Fatalf("span events = %d, want 2", len(spans[0].Events))
	}
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect metrics: %v", err)
	}
	if len(rm.ScopeMetrics) == 0 {
		t.Fatal("expected recorded delta-union metrics")
	}
}

func TestBaseIncrementalChainAndErrors(t *testing.T) {
	t.Parallel()

	t1 := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	t2 := t1.Add(time.Second)
	t3 := t2.Add(time.Second)
	sink := Telemetry{Read: "test", Subject: "inc", SpanEvent: "inc.delta_union"}

	// Multi-hop incremental chain F -> D1 -> D2 (3 links -> FoldOverlayCandidates path).
	incTarget := Target{
		ScopeID:          "s-inc",
		GenerationID:     "d2",
		Commits:          deltachain.CommitsFor("c2", "c0"),
		BaseCandidates:   []string{"f0", "d1"},
		DeltaIncremental: true,
	}
	qInc := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			// deltachain.ResolveBatch ReadBatchLinks: (scope_id, generation_id, is_delta, status, source_commit_sha), root first
			{Data: [][]any{
				{"s-inc", "f0", false, "completed", "c0"},
				{"s-inc", "d1", true, "completed", "c1"},
				{"s-inc", "d2", true, "active", "c2"},
			}},
			// readInputs for d1 and d2
			{Data: [][]any{
				factRow("r-d1", "s-inc", "d1", "repository", "repo:inc", t2, false, `{"delta_generation":true,"path":"/r","delta_relative_paths":["a.go"]}`),
				factRow("r-d2", "s-inc", "d2", "repository", "repo:inc", t3, false, `{"delta_generation":true,"path":"/r","delta_relative_paths":["b.go"]}`),
			}},
		},
	}
	active := []facts.Envelope{{FactID: "f-d2", ScopeID: "s-inc", GenerationID: "d2", ObservedAt: t3}}
	base := []facts.Envelope{
		{FactID: "f-f0-keep", ScopeID: "s-inc", GenerationID: "f0", FactKind: "file", StableFactKey: "k-keep", ObservedAt: t1, Payload: map[string]any{"relative_path": "keep.go"}},
		{FactID: "f-f0-drop", ScopeID: "s-inc", GenerationID: "f0", FactKind: "file", StableFactKey: "k-drop", ObservedAt: t1, Payload: map[string]any{"relative_path": "a.go"}},
	}
	merged, err := Base(context.Background(), Env{DB: qInc}, sink, []Target{incTarget}, active, base)
	if err != nil {
		t.Fatalf("incremental Base() error = %v", err)
	}
	if len(merged) != 2 || merged[0].FactID != "f-f0-keep" || merged[1].FactID != "f-d2" {
		t.Fatalf("incremental merged = %+v", merged)
	}

	// Incremental scope mismatch (missing repo fact in d2).
	qMismatch := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			{Data: [][]any{
				{"s-inc", "f0", false, "completed", "c0"},
				{"s-inc", "d1", true, "completed", "c1"},
				{"s-inc", "d2", true, "active", "c2"},
			}},
			{Data: [][]any{
				factRow("r-d1", "s-inc", "d1", "repository", "repo:inc", t2, false, `{"delta_generation":true,"path":"/r","delta_relative_paths":["a.go"]}`),
			}},
		},
	}
	_, refusals, err := BaseWithRefusals(context.Background(), Env{DB: qMismatch}, sink, []Target{incTarget}, active, base)
	if err != nil || len(refusals) != 1 || refusals[0].Outcome != ScopeMismatch {
		t.Fatalf("incremental mismatch = (%+v, %v)", refusals, err)
	}

	// Incremental refused (no root full) + unmatched.
	qRefused := &fake.ExecQueryer{QueryResponses: []fake.Rows{{Data: [][]any{}}}}
	_, refusals, err = BaseWithRefusals(context.Background(), Env{DB: qRefused}, sink, []Target{incTarget}, active, base)
	if err != nil || len(refusals) != 1 || refusals[0].Outcome != BaseMissing {
		t.Fatalf("incremental refused = (%+v, %v)", refusals, err)
	}
	qUnmatched := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{{Data: [][]any{
			{"s-inc", "f0", false, "completed", "c0"},
			{"s-inc", "d2", true, "active", "c2"},
		}}},
	}
	gotUnmatched, refusals, err := BaseWithRefusals(context.Background(), Env{DB: qUnmatched}, sink, []Target{incTarget}, active, nil)
	if err != nil || len(refusals) != 0 || len(gotUnmatched) != 1 {
		t.Fatalf("incremental unmatched = (%+v, %+v, %v)", gotUnmatched, refusals, err)
	}

	// Error propagation: legacy resolve error, incremental resolve error, readInputs error.
	boom := errors.New("db fail")
	if _, err := Base(context.Background(), Env{DB: &fake.ExecQueryer{QueryResponses: []fake.Rows{{FailWith: boom}}}}, sink,
		[]Target{{ScopeID: "s1", GenerationID: "d1", Commits: deltachain.CommitsFor("c1", "")}},
		[]facts.Envelope{{FactID: "f1", ScopeID: "s1"}}, nil); !errors.Is(err, boom) {
		t.Fatalf("legacy resolve err = %v, want %v", err, boom)
	}
	if _, err := Base(context.Background(), Env{DB: &fake.ExecQueryer{QueryResponses: []fake.Rows{{FailWith: boom}}}}, sink,
		[]Target{incTarget}, active, base); !errors.Is(err, boom) {
		t.Fatalf("incremental resolve err = %v, want %v", err, boom)
	}
	if _, err := Base(context.Background(), Env{DB: &fake.ExecQueryer{QueryResponses: []fake.Rows{
		{Data: [][]any{{"s1", "b1", "active"}}},
		{FailWith: boom},
	}}}, sink,
		[]Target{{ScopeID: "s1", GenerationID: "d1", Commits: deltachain.CommitsFor("c1", "")}},
		[]facts.Envelope{{FactID: "f1", ScopeID: "s1", GenerationID: "d1"}},
		[]facts.Envelope{{FactID: "fb", ScopeID: "s1", GenerationID: "b1", StableFactKey: "k1"}}); !errors.Is(err, boom) {
		t.Fatalf("readInputs err = %v, want %v", err, boom)
	}
}

func TestBaseGenerationsAndScopeIDs(t *testing.T) {
	t.Parallel()

	ids, scan := BaseGenerations([]Target{
		{ScopeID: "s0", BaseCandidates: []string{"ignored"}},
		{ScopeID: "s1", Commits: deltachain.CommitsFor("c1", ""), BaseCandidates: []string{"b2", "b1"}},
		{ScopeID: "s2", DeltaIncremental: true, BaseCandidates: []string{"b1", "b3"}},
	})
	if !scan || !reflect.DeepEqual(ids, []string{"b1", "b2", "b3"}) {
		t.Fatalf("BaseGenerations = (%v, %v), want ([b1 b2 b3], true)", ids, scan)
	}
	idsNone, scanNone := BaseGenerations([]Target{{ScopeID: "s0"}})
	if scanNone || len(idsNone) != 0 {
		t.Fatalf("BaseGenerations(no baseline) = (%v, %v)", idsNone, scanNone)
	}

	scopes := ScopeIDs(
		[]facts.Envelope{{ScopeID: "b"}, {ScopeID: "a"}},
		[]facts.Envelope{{ScopeID: "a"}, {ScopeID: "c"}},
	)
	if !reflect.DeepEqual(scopes, []string{"a", "b", "c"}) {
		t.Fatalf("ScopeIDs = %v", scopes)
	}
}
