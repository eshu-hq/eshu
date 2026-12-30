// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package run

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	factwrite "github.com/eshu-hq/eshu/go/internal/reducer/facts/write"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	payloadstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/payload"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// storedFact is one fact_records row the fake transaction returns.
type storedFact struct {
	scopeID      string
	generationID string
	tombstone    bool
	payload      []byte
}

// verdictDB is a fake beginner whose transaction serves stored rows by fact id
// or by prior-generation live-row lookup, and records upserts, commit and
// rollback. Each err field fails that step.
type verdictDB struct {
	stored                                                   map[string]storedFact
	priorGen                                                 map[string]string
	beginErr, queryErr, scanErr, rowsErr, execErr, commitErr error
	execs                                                    int
	committed, rolledBack                                    bool
	autocommitExecs                                          int
}

// ExecContext is the autocommit path; the verdict path must not use it.
func (d *verdictDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	d.autocommitExecs++
	return driverResult(1), nil
}

func (d *verdictDB) Begin(context.Context) (db.Transaction, error) {
	if d.beginErr != nil {
		return nil, d.beginErr
	}
	return verdictTx{d}, nil
}

type verdictTx struct{ d *verdictDB }

func (t verdictTx) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	if t.d.execErr != nil {
		return nil, t.d.execErr
	}
	t.d.execs++
	return driverResult(1), nil
}

func (t verdictTx) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	if t.d.queryErr != nil {
		return nil, t.d.queryErr
	}
	rows := &verdictRows{scanErr: t.d.scanErr, err: t.d.rowsErr}
	if query == listPriorGenerationCICDRunCorrelationRowsQuery {
		scopeID := args[0].(string)
		genID := args[1].(string)
		limit := args[2].(int)
		targetGen := t.d.priorGen[genID]
		if targetGen == "" && len(t.d.priorGen) > 0 {
			return rows, nil
		}
		ids := make([]string, 0, len(t.d.stored))
		for id, fact := range t.d.stored {
			if fact.tombstone {
				continue
			}
			if fact.scopeID != "" && fact.scopeID != scopeID {
				continue
			}
			if targetGen != "" && fact.generationID != targetGen {
				continue
			}
			if targetGen == "" && fact.generationID == genID {
				continue
			}
			ids = append(ids, id)
		}
		sort.Strings(ids)
		if len(ids) > limit {
			ids = ids[:limit]
		}
		for _, id := range ids {
			rows.ids = append(rows.ids, id)
			rows.facts = append(rows.facts, t.d.stored[id])
		}
		return rows, nil
	}
	for _, id := range args[0].([]string) {
		if fact, ok := t.d.stored[id]; ok {
			rows.ids = append(rows.ids, id)
			rows.facts = append(rows.facts, fact)
		}
	}
	return rows, nil
}

func (t verdictTx) Commit() error {
	if t.d.commitErr != nil {
		return t.d.commitErr
	}
	t.d.committed = true
	return nil
}

func (t verdictTx) Rollback() error {
	if !t.d.committed {
		t.d.rolledBack = true
	}
	return nil
}

type verdictRows struct {
	ids     []string
	facts   []storedFact
	next    int
	scanErr error
	err     error
}

func (r *verdictRows) Next() bool { r.next++; return r.next <= len(r.ids) }

func (r *verdictRows) Scan(dest ...any) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	*dest[0].(*string) = r.ids[r.next-1]
	*dest[1].(*bool) = r.facts[r.next-1].tombstone
	*dest[2].(*[]byte) = r.facts[r.next-1].payload
	return nil
}
func (r *verdictRows) Err() error   { return r.err }
func (r *verdictRows) Close() error { return nil }

type driverResult int64

func (r driverResult) LastInsertId() (int64, error) { return 0, nil }
func (r driverResult) RowsAffected() (int64, error) { return int64(r), nil }

// owedMarker records each recorder it builds and how often it ran.
type owedMarker struct {
	err       error
	workItems []string
	claimedAt []time.Time
	recorded  int
}

func (m *owedMarker) Recorder(workItemID string, claimedAt time.Time) CompletionOwedRecorder {
	m.workItems = append(m.workItems, workItemID)
	m.claimedAt = append(m.claimedAt, claimedAt)
	return owedRecorder{m}
}

type owedRecorder struct{ m *owedMarker }

func (r owedRecorder) RecordCompletionOwed(context.Context, factwrite.Execer) error {
	if r.m.err != nil {
		return r.m.err
	}
	r.m.recorded++
	return nil
}

var gateClaimedAt = time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC)

func gateWrite(environment string) CICDRunCorrelationWrite {
	return CICDRunCorrelationWrite{
		IntentID: "intent-1", ScopeID: "scope-1", GenerationID: "gen-1", SourceSystem: "ci_cd_run",
		ClaimedAt: gateClaimedAt,
		Decisions: []CICDRunCorrelationDecision{{
			Provider: "github_actions", RunID: "run-1", RunAttempt: "1", RepositoryID: "repository:r",
			ArtifactDigest: "sha256:a", ImageRef: "img:1", Environment: environment, Outcome: CICDRunCorrelationExact,
		}},
	}
}

// storedAs returns the stored rows a previous write of write would have left.
func storedAs(t *testing.T, write CICDRunCorrelationWrite) map[string]storedFact {
	t.Helper()
	stored := map[string]storedFact{}
	for _, decision := range write.Decisions {
		payload, err := json.Marshal(cicdRunCorrelationPayload(write, decision))
		if err != nil {
			t.Fatal(err)
		}
		stored[cicdRunCorrelationFactID(write, decision)] = storedFact{scopeID: write.ScopeID, generationID: write.GenerationID, payload: payload}
	}
	return stored
}

func writeVerdict(t *testing.T, d *verdictDB, marker *owedMarker, write CICDRunCorrelationWrite) (CICDRunCorrelationWriteResult, error) {
	t.Helper()
	writer := PostgresCICDRunCorrelationWriter{DB: d, Beginner: d}
	if marker != nil {
		writer.CompletionOwed = marker
	}
	return writer.WriteCICDRunCorrelations(context.Background(), write)
}

// TestWriteWithVerdictRecordsTheMarkerOnlyForAChangedWrite drives the writer's
// transactional path: a write with no stored rows is changed, commits its rows
// and records the owed marker for its own item and claim; a rewrite of the same
// consumer truth from a later pass is unchanged and records no marker; a
// changed environment is changed again.
func TestWriteWithVerdictRecordsTheMarkerOnlyForAChangedWrite(t *testing.T) {
	t.Parallel()

	first := &verdictDB{}
	marker := &owedMarker{}
	result, err := writeVerdict(t, first, marker, gateWrite("prod"))
	if err != nil {
		t.Fatalf("first write: %v", err)
	}
	if result.CompletionChanged == nil || !*result.CompletionChanged || !first.committed || first.execs == 0 || first.autocommitExecs != 0 {
		t.Fatalf("first write: changed=%v committed=%v execs=%d autocommit=%d, want changed rows committed in the transaction",
			result.CompletionChanged, first.committed, first.execs, first.autocommitExecs)
	}
	if marker.recorded != 1 || marker.workItems[0] != "intent-1" || !marker.claimedAt[0].Equal(gateClaimedAt) {
		t.Fatalf("marker = %+v, want one record for intent-1 at the claim", marker)
	}

	rewrite := gateWrite("prod")
	rewrite.IntentID, rewrite.Cause = "intent-2", "a later pass"
	again := &verdictDB{stored: storedAs(t, gateWrite("prod"))}
	marker = &owedMarker{}
	result, err = writeVerdict(t, again, marker, rewrite)
	if err != nil {
		t.Fatalf("rewrite: %v", err)
	}
	if *result.CompletionChanged || marker.recorded != 0 || !again.committed {
		t.Fatalf("rewrite: changed=%v marker=%d committed=%v, want unchanged, no marker, committed", *result.CompletionChanged, marker.recorded, again.committed)
	}

	moved := &verdictDB{stored: storedAs(t, gateWrite("prod"))}
	result, err = writeVerdict(t, moved, nil, gateWrite("staging"))
	if err != nil || !*result.CompletionChanged {
		t.Fatalf("environment change: changed=%v err=%v, want changed", result.CompletionChanged, err)
	}
}

// TestWriteWithVerdictRollsBackOnEveryFailure: any failed step fails the write
// and commits nothing, so no rows and no marker land without the other.
func TestWriteWithVerdictRollsBackOnEveryFailure(t *testing.T) {
	t.Parallel()

	boom := errors.New("boom")
	cases := map[string]func() (*verdictDB, *owedMarker){
		"begin":       func() (*verdictDB, *owedMarker) { return &verdictDB{beginErr: boom}, nil },
		"read stored": func() (*verdictDB, *owedMarker) { return &verdictDB{queryErr: boom}, nil },
		"scan stored": func() (*verdictDB, *owedMarker) {
			return &verdictDB{stored: storedAs(t, gateWrite("prod")), scanErr: boom}, nil
		},
		"stored rows": func() (*verdictDB, *owedMarker) { return &verdictDB{rowsErr: boom}, nil },
		"upsert":      func() (*verdictDB, *owedMarker) { return &verdictDB{execErr: boom}, nil },
		"commit":      func() (*verdictDB, *owedMarker) { return &verdictDB{commitErr: boom}, nil },
		"lost lease":  func() (*verdictDB, *owedMarker) { return &verdictDB{}, &owedMarker{err: boom} },
		"corrupt stored": func() (*verdictDB, *owedMarker) {
			d := &verdictDB{stored: storedAs(t, gateWrite("prod"))}
			for id := range d.stored {
				d.stored[id] = storedFact{payload: []byte("{not json")}
			}
			return d, nil
		},
	}
	for name, build := range cases {
		d, marker := build()
		_, err := writeVerdict(t, d, marker, gateWrite("prod"))
		if err == nil {
			t.Fatalf("%s: write succeeded, want an error", name)
		}
		if name == "corrupt stored" {
			if !errors.Is(err, payloadstore.ErrInvalidFactPayload) {
				t.Fatalf("%s: err = %v, want wrapped ErrInvalidFactPayload", name, err)
			}
		} else if !errors.Is(err, boom) {
			t.Fatalf("%s: err = %v, want wrapped %v", name, err, boom)
		}
		if d.committed {
			t.Fatalf("%s: transaction committed after a failure", name)
		}
	}
	// Direct writeWithVerdict checks ensure non-empty and empty read errors return false/nil/wrapped err.
	for _, rows := range [][]factwrite.Row{{{FactID: "f1", Payload: `{}`}}, nil} {
		w := PostgresCICDRunCorrelationWriter{Beginner: &verdictDB{queryErr: boom}}
		if changed, keys, err := w.writeWithVerdict(context.Background(), gateWrite("prod"), rows); changed || keys != nil || !errors.Is(err, boom) {
			t.Fatalf("writeWithVerdict(rows=%d) = (%v, %+v, %v), want (false, nil, %v)", len(rows), changed, keys, err, boom)
		}
	}
}

// TestWriteCICDRunCorrelationsRequiresADatabase: no database is an error, not
// a silent no-op.
func TestWriteCICDRunCorrelationsRequiresADatabase(t *testing.T) {
	t.Parallel()

	if _, err := (PostgresCICDRunCorrelationWriter{}).WriteCICDRunCorrelations(context.Background(), gateWrite("prod")); err == nil {
		t.Fatal("write without a database succeeded")
	}
}

// TestCompletionSubSignalsCarryTheVerdictAndCountSuppression: a changed write
// carries 1, an unchanged one carries 0 and counts one suppressed event for
// the ci_cd domain, and a write without a verdict leaves the signals as they
// were so the ack emits.
func TestCompletionSubSignalsCarryTheVerdictAndCountSuppression(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	instruments, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	handler := CICDRunCorrelationHandler{Instruments: instruments}
	changed, unchanged := true, false
	ctx := context.Background()

	if got := handler.completionSubSignals(ctx, CICDRunCorrelationWriteResult{}, map[string]float64{"other": 2}); len(got) != 1 || got["other"] != 2 {
		t.Fatalf("no verdict: signals = %v, want them untouched", got)
	}
	if got := handler.completionSubSignals(ctx, CICDRunCorrelationWriteResult{CompletionChanged: &changed}, nil); got[CompletionChangedSignal] != 1 {
		t.Fatalf("changed: signals = %v, want %s=1", got, CompletionChangedSignal)
	}
	got := handler.completionSubSignals(ctx, CICDRunCorrelationWriteResult{CompletionChanged: &unchanged}, nil)
	if value, ok := got[CompletionChangedSignal]; !ok || value != 0 {
		t.Fatalf("unchanged: signals = %v, want %s=0", got, CompletionChangedSignal)
	}
	if !ShouldEmitCompletion(reducercontract.Result{SubSignals: map[string]float64{CompletionChangedSignal: 1}}) {
		t.Fatal("a changed signal must emit")
	}

	var resources metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &resources); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if total := suppressedTotal(resources, string(reducercontract.DomainCICDRunCorrelation)); total != 1 {
		t.Fatalf("suppressed counter for ci_cd = %d, want 1 (only the unchanged pass)", total)
	}
	// A handler without instruments still sets the signal.
	if got := (CICDRunCorrelationHandler{}).completionSubSignals(ctx, CICDRunCorrelationWriteResult{CompletionChanged: &unchanged}, nil); got[CompletionChangedSignal] != 0 {
		t.Fatalf("no instruments: signals = %v", got)
	}
}

func suppressedTotal(resources metricdata.ResourceMetrics, domain string) int64 {
	var total int64
	for _, scope := range resources.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "eshu_dp_cross_scope_completion_suppressed_total" {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				continue
			}
			for _, point := range sum.DataPoints {
				if value, ok := point.Attributes.Value("domain"); ok && value.AsString() == domain {
					total += point.Value
				}
			}
		}
	}
	return total
}

// TestClaimedAtOfReturnsTheClaimIdentity: the marker fences on the claim's
// last_attempt_at; an intent without a claim yields the zero time.
func TestClaimedAtOfReturnsTheClaimIdentity(t *testing.T) {
	t.Parallel()

	local := gateClaimedAt.In(time.FixedZone("x", 3600))
	if got := claimedAtOf(reducercontract.Intent{ClaimedAt: &local}); !got.Equal(gateClaimedAt) || got.Location() != time.UTC {
		t.Fatalf("claimedAtOf = %v, want %v in UTC", got, gateClaimedAt)
	}
	if got := claimedAtOf(reducercontract.Intent{}); !got.IsZero() {
		t.Fatalf("claimedAtOf(no claim) = %v, want zero", got)
	}
}

// TestWriteWithVerdictEmptyPassChecksPriorScopeRows drives the real
// writeWithVerdict path when a generation produces zero decisions (#12876):
//   - a scope with no prior live rows is a true no-op (changed=false, no marker);
//   - a scope with prior-generation live rows detects the deletion and emits
//     their exact bounded target keys (changed=true, marker recorded);
//   - a scope whose prior live rows exceed MaxCrossScopeTargetingKeys fails
//     open to unbounded while exact cap stays bounded;
//   - a query error during the prior-row lookup fails and rolls back cleanly.
func TestWriteWithVerdictEmptyPassChecksPriorScopeRows(t *testing.T) {
	t.Parallel()

	emptyNext := CICDRunCorrelationWrite{
		IntentID: "intent-empty", ScopeID: "scope-1", GenerationID: "gen-2",
		SourceSystem: "ci_cd_run", ClaimedAt: gateClaimedAt,
	}

	// (a) No prior live rows (including only tombstones or other-scope rows) -> no-op.
	otherScope := gateWrite("prod")
	otherScope.ScopeID = "scope-other"
	noPrior := &verdictDB{stored: storedAs(t, otherScope)}
	noPrior.stored["tombstone-row"] = storedFact{scopeID: "scope-1", tombstone: true, payload: []byte(`{"artifact_digest":"sha256:dead"}`)}
	marker := &owedMarker{}
	res, err := writeVerdict(t, noPrior, marker, emptyNext)
	if err != nil {
		t.Fatalf("empty no-prior write: %v", err)
	}
	if res.CompletionChanged == nil || *res.CompletionChanged || res.ChangedKeys != nil || marker.recorded != 0 || !noPrior.committed {
		t.Fatalf("empty no-prior = changed=%v keys=%+v marker=%d committed=%v, want false/nil/0/true",
			res.CompletionChanged, res.ChangedKeys, marker.recorded, noPrior.committed)
	}

	// (b) Prior generation (gen-1) held live correlation rows -> gen-2 empty pass
	// detects deletion and extracts bounded deleted keys.
	priorGen := gateWrite("prod")
	priorGen.GenerationID = "gen-1"
	withPrior := &verdictDB{stored: storedAs(t, priorGen)}
	marker = &owedMarker{}
	res, err = writeVerdict(t, withPrior, marker, emptyNext)
	if err != nil {
		t.Fatalf("empty deletion write: %v", err)
	}
	if res.CompletionChanged == nil || !*res.CompletionChanged || res.ChangedKeys == nil || res.ChangedKeys.Unbounded {
		t.Fatalf("empty deletion = changed=%v keys=%+v, want bounded changed=true", res.CompletionChanged, res.ChangedKeys)
	}
	if !reflect.DeepEqual(res.ChangedKeys.Digests, []string{"sha256:a"}) ||
		!reflect.DeepEqual(res.ChangedKeys.ImageRefs, []string{"img:1"}) ||
		!reflect.DeepEqual(res.ChangedKeys.RepositoryIDs, []string{"r"}) {
		t.Fatalf("empty deletion keys = %+v, want [sha256:a]/[img:1]/[r]", res.ChangedKeys)
	}
	if marker.recorded != 1 || !withPrior.committed {
		t.Fatalf("empty deletion marker=%d committed=%v, want 1/true", marker.recorded, withPrior.committed)
	}

	// (c) Exact cap (MaxCrossScopeTargetingKeys rows) stays bounded; cap+1 rows
	// sharing the same repo triggers truncation fail-open to unbounded.
	seedRows := func(n int) *verdictDB {
		s := make(map[string]storedFact, n)
		payload := []byte(`{"repository_id":"repository:org/same"}`)
		for i := range n {
			s[fmt.Sprintf("fact-%04d", i)] = storedFact{scopeID: "scope-1", payload: payload}
		}
		return &verdictDB{stored: s}
	}
	atCapRes, err := writeVerdict(t, seedRows(reducercontract.MaxCrossScopeTargetingKeys), nil, emptyNext)
	if err != nil || atCapRes.CompletionChanged == nil || !*atCapRes.CompletionChanged || atCapRes.ChangedKeys == nil || atCapRes.ChangedKeys.Unbounded {
		t.Fatalf("at-cap empty deletion = changed=%v keys=%+v err=%v, want bounded changed=true", atCapRes.CompletionChanged, atCapRes.ChangedKeys, err)
	}
	overCapRes, err := writeVerdict(t, seedRows(reducercontract.MaxCrossScopeTargetingKeys+1), nil, emptyNext)
	if err != nil || overCapRes.CompletionChanged == nil || !*overCapRes.CompletionChanged || overCapRes.ChangedKeys == nil || !overCapRes.ChangedKeys.Unbounded {
		t.Fatalf("over-cap empty deletion = changed=%v keys=%+v err=%v, want unbounded changed=true", overCapRes.CompletionChanged, overCapRes.ChangedKeys, err)
	}

	// (d) Query error on empty pass wraps cause and rolls back cleanly.
	boom := errors.New("boom")
	failing := &verdictDB{queryErr: boom}
	if _, err := writeVerdict(t, failing, nil, emptyNext); !errors.Is(err, boom) || failing.committed {
		t.Fatalf("failing empty pass = err=%v committed=%v, want wrapped boom + uncommitted", err, failing.committed)
	}
}
