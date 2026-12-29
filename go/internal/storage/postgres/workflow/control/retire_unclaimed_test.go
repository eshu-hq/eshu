// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package control

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/testutil/logging"
	"github.com/eshu-hq/eshu/go/internal/workflow"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// TestRetireUnclaimedWorkItemsRefusesUnknownInstance fails closed when no
// collector_instances row exists for the (kind, instance) pair: retiring
// for a never-existing instance is a typo, and the sanctioned path is valid
// only once the instance is deconfigured (eshu-hq/eshu#10532).
func TestRetireUnclaimedWorkItemsRefusesUnknownInstance(t *testing.T) {
	t.Parallel()

	database := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{{Data: [][]any{{false, false}}}},
	}
	store := NewWorkflowControlStore(database)

	_, err := store.RetireUnclaimedWorkItems(context.Background(), scope.CollectorSBOMAttestation, "sbom-gone", "operator note")
	if !errors.Is(err, ErrWorkflowRetireUnknownInstance) {
		t.Fatalf("RetireUnclaimedWorkItems() error = %v, want ErrWorkflowRetireUnknownInstance", err)
	}
	if len(database.Execs) != 0 {
		t.Fatalf("refused retire issued %d writes, want 0", len(database.Execs))
	}
}

// TestRetireUnclaimedWorkItemsRefusesActiveInstance fails closed while the
// instance row is still enabled and not deactivated: a live collector may
// still claim those pending rows, so the disposition is not valid yet
// (eshu-hq/eshu#10532).
func TestRetireUnclaimedWorkItemsRefusesActiveInstance(t *testing.T) {
	t.Parallel()

	database := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{{Data: [][]any{{true, true}}}},
	}
	store := NewWorkflowControlStore(database)

	_, err := store.RetireUnclaimedWorkItems(context.Background(), scope.CollectorSBOMAttestation, "sbom-live", "operator note")
	if !errors.Is(err, ErrWorkflowRetireInstanceActive) {
		t.Fatalf("RetireUnclaimedWorkItems() error = %v, want ErrWorkflowRetireInstanceActive", err)
	}
	if len(database.Execs) != 0 {
		t.Fatalf("refused retire issued %d writes, want 0", len(database.Execs))
	}
}

// TestRetireUnclaimedWorkItemsRequiresIdentity rejects empty kind or
// instance before touching the database.
func TestRetireUnclaimedWorkItemsRequiresIdentity(t *testing.T) {
	t.Parallel()

	database := &fake.ExecQueryer{}
	store := NewWorkflowControlStore(database)

	if _, err := store.RetireUnclaimedWorkItems(context.Background(), "", "sbom-gone", "note"); err == nil {
		t.Fatal("RetireUnclaimedWorkItems() with empty kind error = nil, want non-nil")
	}
	if _, err := store.RetireUnclaimedWorkItems(context.Background(), scope.CollectorSBOMAttestation, "  ", "note"); err == nil {
		t.Fatal("RetireUnclaimedWorkItems() with blank instance error = nil, want non-nil")
	}
	if len(database.Queries) != 0 {
		t.Fatalf("identity refusal issued %d reads, want 0", len(database.Queries))
	}
}

// TestRetireUnclaimedWorkItemsLocksSelectedRowsInWorkItemOrder pins the
// lock discipline the claim-versus-retire race depends on: the retire
// selects candidates newest first, locks the still-eligible rows in
// work_item_id COLLATE "C" order under SKIP LOCKED (the order the
// collector claim path locks in, so the two can never deadlock), and
// rechecks every predicate on the locked row before the terminal update
// (eshu-hq/eshu#10532).
func TestRetireUnclaimedWorkItemsLocksSelectedRowsInWorkItemOrder(t *testing.T) {
	t.Parallel()

	database := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			{Data: [][]any{{true, false}}},
			{Data: [][]any{{"w-2", "scope-b"}, {"w-1", "scope-a"}}},
		},
	}
	store := NewWorkflowControlStore(database)

	retired, err := store.RetireUnclaimedWorkItems(context.Background(), scope.CollectorSBOMAttestation, "sbom-gone", "operator note")
	if err != nil {
		t.Fatalf("RetireUnclaimedWorkItems() error = %v, want nil", err)
	}
	if len(retired) != 2 || retired[0].WorkItemID != "w-2" || retired[1].WorkItemID != "w-1" {
		t.Fatalf("retired = %+v, want [w-2 scope-b, w-1 scope-a]", retired)
	}

	var retireSQL string
	var retireArgs []any
	for _, q := range database.Queries {
		if strings.Contains(q.Query, "failed_terminal") {
			retireSQL = q.Query
			retireArgs = q.Args
		}
	}
	if retireSQL == "" {
		t.Fatal("retire issued no failed_terminal statement")
	}
	for _, want := range []string{
		`status = 'pending'`,
		`attempt_count = 0`,
		`current_claim_id IS NULL`,
		`ORDER BY work.work_item_id COLLATE "C"`,
		`FOR NO KEY UPDATE`,
		`SKIP LOCKED`,
		`failed_terminal`,
		// The in-statement deconfiguration recheck (eshu-hq/eshu#10532
		// F2, #12884): a reactivation that commits between the gate probe and
		// this statement must retire nothing.
		`NOT EXISTS`,
		`collector_instances`,
		`inst.claims_enabled`,
		`deactivated_at IS NULL`,
	} {
		if !strings.Contains(retireSQL, want) {
			t.Errorf("retire SQL missing %q", want)
		}
	}
	// The failure class and operation ride as bound parameters from the
	// workflow consts, never string-interpolated, so assert the args.
	assertRetireArg(t, retireArgs, string(scope.CollectorSBOMAttestation))
	assertRetireArg(t, retireArgs, "sbom-gone")
	assertRetireArg(t, retireArgs, workflow.FailureClassOperatorRetiredUnclaimed)
	assertRetireArg(t, retireArgs, workflow.FailureOperationOperatorRetire)
}

func assertRetireArg(t *testing.T, args []any, want string) {
	t.Helper()
	for _, arg := range args {
		if s, ok := arg.(string); ok && s == want {
			return
		}
	}
	t.Errorf("retire statement args missing %q; got %v", want, args)
}

// TestRetireUnclaimedWorkItemsEmptyIsIdempotent proves the second call (or
// a call with nothing eligible) retires nothing and reports zero: the
// mutation is state-idempotent like the admin skip (eshu-hq/eshu#10532).
func TestRetireUnclaimedWorkItemsEmptyIsIdempotent(t *testing.T) {
	t.Parallel()

	database := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			{Data: [][]any{{true, false}}},
			{Data: nil},
		},
	}
	store := NewWorkflowControlStore(database)

	retired, err := store.RetireUnclaimedWorkItems(context.Background(), scope.CollectorSBOMAttestation, "sbom-gone", "note")
	if err != nil {
		t.Fatalf("RetireUnclaimedWorkItems() error = %v, want nil", err)
	}
	if len(retired) != 0 {
		t.Fatalf("retired = %+v, want empty", retired)
	}
}

// TestTruncateRetireUnclaimedNoteKeepsRunesIntact proves the operator note
// clamp never splits a multi-byte rune: a 600-rune note of 2-byte runes
// clamps to exactly 500 runes of valid UTF-8, not 500 bytes of mojibake
// (eshu-hq/eshu#10532 F5).
func TestTruncateRetireUnclaimedNoteKeepsRunesIntact(t *testing.T) {
	t.Parallel()

	note := strings.Repeat("é", 600)
	got := truncateRetireUnclaimedNote(note)
	if !utf8.ValidString(got) {
		t.Fatalf("truncated note is not valid UTF-8: %q", got[len(got)-8:])
	}
	if n := utf8.RuneCountInString(got); n != retireUnclaimedOperatorNoteLimit {
		t.Fatalf("truncated note holds %d runes, want %d", n, retireUnclaimedOperatorNoteLimit)
	}
}

// TestRecordUnclaimedRetiredSkipsCounterOnZeroCount proves a zero-count
// retirement logs without touching the counter: a Sum data point with value
// 0 would claim work moved that never moved (eshu-hq/eshu#10532 F6).
func TestRecordUnclaimedRetiredSkipsCounterOnZeroCount(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	instruments, err := telemetry.NewInstruments(
		sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v, want nil", err)
	}
	store := NewWorkflowControlStore(&fake.ExecQueryer{})
	store.Instruments = instruments

	store.recordUnclaimedRetired(context.Background(), "sbom_attestation", "sbom-gone", 0)

	var collected metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &collected); err != nil {
		t.Fatalf("Collect() error = %v, want nil", err)
	}
	for _, scopeMetrics := range collected.ScopeMetrics {
		for _, m := range scopeMetrics.Metrics {
			if m.Name == "eshu_dp_workflow_unclaimed_retired_total" {
				t.Fatalf("zero-count retire emitted %s; want no data point", m.Name)
			}
		}
	}
}

// TestRecordUnclaimedRetiredEmitsCountAndLabels proves the positive path the
// zero-count skip must not break: a count of 2 emits one Sum data point with
// value 2 labeled by kind and instance, never a scope id
// (eshu-hq/eshu#10532 F1/F6).
func TestRecordUnclaimedRetiredEmitsCountAndLabels(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	instruments, err := telemetry.NewInstruments(
		sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v, want nil", err)
	}
	store := NewWorkflowControlStore(&fake.ExecQueryer{})
	store.Instruments = instruments

	store.recordUnclaimedRetired(context.Background(), "sbom_attestation", "sbom-gone", 2)

	var collected metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &collected); err != nil {
		t.Fatalf("Collect() error = %v, want nil", err)
	}
	var sum metricdata.Sum[int64]
	found := false
	for _, scopeMetrics := range collected.ScopeMetrics {
		for _, m := range scopeMetrics.Metrics {
			if m.Name != "eshu_dp_workflow_unclaimed_retired_total" {
				continue
			}
			found = true
			var ok bool
			sum, ok = m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("retired metric data = %T, want Sum[int64]", m.Data)
			}
		}
	}
	if !found {
		t.Fatal("eshu_dp_workflow_unclaimed_retired_total not emitted for count 2; saw nothing")
	}
	if len(sum.DataPoints) != 1 || sum.DataPoints[0].Value != 2 {
		t.Fatalf("retired sum = %+v, want one data point with value 2", sum.DataPoints)
	}
	attrs := map[string]string{}
	for _, attr := range sum.DataPoints[0].Attributes.ToSlice() {
		attrs[string(attr.Key)] = attr.Value.AsString()
	}
	if attrs["collector_kind"] != "sbom_attestation" || attrs["collector_instance_id"] != "sbom-gone" {
		t.Fatalf("retired labels = %v, want collector_kind and collector_instance_id", attrs)
	}
	if _, ok := attrs["scope_id"]; ok {
		t.Fatalf("retired labels carry scope_id: scope ids must never be metric labels")
	}
}

// TestRetireUnclaimedNonClaimingWorkItemsPinsSQLAndMetrics proves #12884:
// automatic retirement of never-claimed pending items for non-claiming
// instances checks enabled, claims_enabled, and deactivated_at under #8261
// lock ordering and records per-instance counter increments.
func TestRetireUnclaimedNonClaimingWorkItemsPinsSQLAndMetrics(t *testing.T) {
	logBuf := logging.CaptureSlogDefault(t, func(w io.Writer) slog.Handler {
		return slog.NewTextHandler(w, nil)
	})

	reader := sdkmetric.NewManualReader()
	instruments, err := telemetry.NewInstruments(
		sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v, want nil", err)
	}

	database := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			{Data: [][]any{
				{"w-1", "scope-a", "ci_cd_run", "cicd-run-paused-b"},
				{"w-2", "scope-b", "sbom_attestation", "sbom-paused-a"},
				{"w-3", "scope-c", "ci_cd_run", "cicd-run-paused-a"},
				{"w-4", "scope-d", "ci_cd_run", "cicd-run-paused-a"},
			}},
			{Data: nil},
		},
	}
	store := NewWorkflowControlStore(database)
	store.Instruments = instruments

	retired, err := store.RetireUnclaimedNonClaimingWorkItems(context.Background(), time.Date(2026, time.December, 15, 22, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("RetireUnclaimedNonClaimingWorkItems() error = %v, want nil", err)
	}
	if retired != 4 {
		t.Fatalf("retired = %d, want 4", retired)
	}
	for _, want := range []string{
		`WITH non_claiming AS`,
		`CROSS JOIN LATERAL`,
		`NOT inst.enabled OR NOT inst.claims_enabled OR inst.deactivated_at IS NOT NULL`,
		`work.status = 'pending'`,
		`work.attempt_count = 0`,
		`work.current_claim_id IS NULL`,
		`ORDER BY work.work_item_id COLLATE "C"`,
		`FOR NO KEY UPDATE OF work SKIP LOCKED`,
		`failed_terminal`,
	} {
		if !strings.Contains(database.Queries[0].Query, want) {
			t.Errorf("non-claiming retire SQL missing %q", want)
		}
	}
	if !strings.Contains(retireUnclaimedInstanceGateQuery, "AND claims_enabled") {
		t.Fatalf("retireUnclaimedInstanceGateQuery missing claims_enabled check")
	}

	second, err := store.RetireUnclaimedNonClaimingWorkItems(context.Background(), time.Date(2026, time.December, 15, 22, 1, 0, 0, time.UTC))
	if err != nil || second != 0 {
		t.Fatalf("second RetireUnclaimedNonClaimingWorkItems() = (%d, %v), want (0, nil)", second, err)
	}

	var collected metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &collected); err != nil {
		t.Fatalf("Collect() error = %v, want nil", err)
	}
	gotByInstance := map[string]int64{}
	for _, sm := range collected.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "eshu_dp_workflow_unclaimed_retired_total" {
				continue
			}
			sum := m.Data.(metricdata.Sum[int64])
			for _, dp := range sum.DataPoints {
				var inst string
				for _, attr := range dp.Attributes.ToSlice() {
					if string(attr.Key) == "collector_instance_id" {
						inst = attr.Value.AsString()
					}
				}
				gotByInstance[inst] = dp.Value
			}
		}
	}
	if gotByInstance["cicd-run-paused-a"] != 2 || gotByInstance["cicd-run-paused-b"] != 1 || gotByInstance["sbom-paused-a"] != 1 {
		t.Fatalf("metric counts = %v, want paused-a=2 paused-b=1 sbom-paused-a=1", gotByInstance)
	}
	logOut := logBuf.String()
	idxA := strings.Index(logOut, "collector_instance_id=cicd-run-paused-a trigger=automatic retired_count=2")
	idxB := strings.Index(logOut, "collector_instance_id=cicd-run-paused-b trigger=automatic retired_count=1")
	idxS := strings.Index(logOut, "collector_instance_id=sbom-paused-a trigger=automatic retired_count=1")
	if idxA < 0 || idxB < 0 || idxS < 0 || idxA >= idxB || idxB >= idxS {
		t.Fatalf("expected sorted automatic retirement logs (paused-a < paused-b < sbom-paused-a), got:\n%s", logOut)
	}
}

type retireNonClaimingErrQueryer struct {
	*fake.ExecQueryer
	queryErr error
	rows     db.Rows
}

func (r retireNonClaimingErrQueryer) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	if r.queryErr != nil {
		return nil, r.queryErr
	}
	if r.rows != nil {
		return r.rows, nil
	}
	return r.ExecQueryer.QueryContext(ctx, query, args...)
}

type retireNonClaimingErrRows struct {
	nextCalled bool
	scanErr    error
	rowsErr    error
}

func (r *retireNonClaimingErrRows) Next() bool {
	if r.scanErr != nil && !r.nextCalled {
		r.nextCalled = true
		return true
	}
	return false
}

func (r *retireNonClaimingErrRows) Scan(...any) error { return r.scanErr }
func (r *retireNonClaimingErrRows) Err() error        { return r.rowsErr }
func (r *retireNonClaimingErrRows) Close() error      { return nil }

func TestRetireUnclaimedNonClaimingWorkItemsErrorsWrapped(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 15, 22, 0, 0, 0, time.UTC)
	nilStore := &WorkflowControlStore{}
	if _, err := nilStore.RetireUnclaimedNonClaimingWorkItems(context.Background(), now); err == nil {
		t.Fatal("nil database error = nil, want non-nil")
	}

	queryBoom := errors.New("query boom")
	qStore := NewWorkflowControlStore(retireNonClaimingErrQueryer{ExecQueryer: &fake.ExecQueryer{}, queryErr: queryBoom})
	if _, err := qStore.RetireUnclaimedNonClaimingWorkItems(context.Background(), now); !errors.Is(err, queryBoom) {
		t.Fatalf("query error = %v, want wrapped %v", err, queryBoom)
	}

	scanBoom := errors.New("scan boom")
	sStore := NewWorkflowControlStore(retireNonClaimingErrQueryer{ExecQueryer: &fake.ExecQueryer{}, rows: &retireNonClaimingErrRows{scanErr: scanBoom}})
	if _, err := sStore.RetireUnclaimedNonClaimingWorkItems(context.Background(), now); !errors.Is(err, scanBoom) {
		t.Fatalf("scan error = %v, want wrapped %v", err, scanBoom)
	}

	rowsBoom := errors.New("rows boom")
	rStore := NewWorkflowControlStore(retireNonClaimingErrQueryer{ExecQueryer: &fake.ExecQueryer{}, rows: &retireNonClaimingErrRows{rowsErr: rowsBoom}})
	if _, err := rStore.RetireUnclaimedNonClaimingWorkItems(context.Background(), now); !errors.Is(err, rowsBoom) {
		t.Fatalf("rows.Err error = %v, want wrapped %v", err, rowsBoom)
	}
}
