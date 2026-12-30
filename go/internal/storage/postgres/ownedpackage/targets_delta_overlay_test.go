// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownedpackage

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	factoverlay "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/overlay"

	"github.com/jackc/pgx/v5"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	pgdb "github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/workflow"
	"github.com/eshu-hq/eshu/go/internal/workflow/vulnconfig"
)

func TestOwnedPackageBaseCandidatesQueryDerivesCleanly(t *testing.T) {
	t.Parallel()

	derived, err := factoverlay.DeriveBaseQuery(ownedPackageBaseCandidatesActiveQuery, ownedPackageBaseCandidatesScopeParam)
	if err != nil {
		t.Fatalf("factoverlay.DeriveBaseQuery() error = %v", err)
	}
	if violations := deltaOverlayBaseBindingViolations(derived); len(violations) > 0 {
		t.Fatalf("derived base binding violations: %v", violations)
	}
	for _, want := range []string{
		"(fact.domain_family = 'code' OR fact.domain_family IS NULL)",
		"fact.fact_kind = 'content_entity'",
		"fact.source_system = 'git'",
		"fact.is_tombstone = FALSE",
		"fact.payload->>'entity_type' = 'Variable'",
		"fact.payload->'entity_metadata'->>'config_kind' = 'dependency'",
		"fact.payload->'entity_metadata'->>'package_manager' = ANY($1::text[])",
		"AND fact.generation_id = ANY($2::text[])",
		"JOIN scope_generations AS active_delta",
	} {
		if !strings.Contains(derived, want) {
			t.Fatalf("derived base candidates query missing %q:\n%s", want, derived)
		}
	}
}

func TestDeriveOwnedPackageOverlaidQueryShapeAndFailClosed(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name            string
		versionSpecific bool
		expandAliases   bool
		slotProgress    bool
		param           int
	}{
		{"clock package-level aliases", false, true, false, 5},
		{"clock version-specific raw", true, false, false, 5},
		{"slot-progress version-specific aliases", true, true, true, 9},
		{"slot-progress package-level raw", false, false, true, 9},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			active := ListDependencyTargetsQuery(tc.versionSpecific, tc.expandAliases)
			if tc.slotProgress {
				active = listOwnedPackageDependencySlotProgressQuery(tc.versionSpecific, tc.expandAliases)
			}
			overlaid, err := deriveOwnedPackageOverlaidQuery(active, tc.expandAliases, tc.param)
			if err != nil {
				t.Fatalf("deriveOwnedPackageOverlaidQuery() error = %v", err)
			}
			_, activeTail, ok := strings.Cut(active, ownedPackageActiveDependenciesCloseMarker)
			if !ok {
				t.Fatalf("active query missing close marker")
			}
			if !strings.HasSuffix(overlaid, ownedPackageActiveDependenciesCloseMarker+activeTail) {
				t.Fatalf("overlaid query altered CTE chain after active_dependencies")
			}
			if !strings.Contains(overlaid, "UNION ALL") ||
				!strings.Contains(overlaid, "WHERE (fact.domain_family = 'code' OR fact.domain_family IS NULL)") ||
				!strings.Contains(overlaid, "AND fact.fact_id = ANY($"+string(rune('0'+tc.param))+"::text[])") {
				t.Fatalf("overlaid query missing UNION ALL base arm:\n%s", overlaid)
			}
		})
	}

	clock := ListDependencyTargetsQuery(true, true)
	progress := listOwnedPackageDependencySlotProgressQuery(true, true)
	for name, err := range map[string]error{
		"zero placeholder":       func() error { _, e := deriveOwnedPackageOverlaidQuery(clock, true, 0); return e }(),
		"negative placeholder":   func() error { _, e := deriveOwnedPackageOverlaidQuery(clock, true, -1); return e }(),
		"clock bound $4":         func() error { _, e := deriveOwnedPackageOverlaidQuery(clock, true, 4); return e }(),
		"slot-progress bound $8": func() error { _, e := deriveOwnedPackageOverlaidQuery(progress, true, 8); return e }(),
		"missing marker":         func() error { _, e := deriveOwnedPackageOverlaidQuery("SELECT 1", true, 5); return e }(),
		"duplicate marker": func() error {
			_, e := deriveOwnedPackageOverlaidQuery(clock+ownedPackageActiveDependenciesCloseMarker, true, 5)
			return e
		}(),
	} {
		if err == nil {
			t.Fatalf("%s: expected error, got nil", name)
		}
	}
}

func ownedPackageClockFakeRow(eco, pkg, ver, factID string, hash int64, total, slotCount, slot, slotSize int64) []any {
	ns := func(s string) sql.NullString { return sql.NullString{String: s, Valid: true} }
	return []any{
		ns(eco), ns(pkg), ns(ver),
		sql.NullBool{Bool: true, Valid: true},
		ns("scope-1"), ns(factID), ns("package.json"), ns(""), ns(""),
		sql.NullInt64{Int64: hash, Valid: true},
		total, slotCount, slot, slotSize,
	}
}

func ownedPackageProgressFakeRow(eco, pkg, ver, factID string, hash int64, total, slotCount, slot, slotSize int64, mode, picked string) []any {
	return append(ownedPackageClockFakeRow(eco, pkg, ver, factID, hash, total, slotCount, slot, slotSize),
		mode, picked, sql.NullInt64{Int64: 0, Valid: true}, int64(0))
}

func ownedPackageBaseCandidateFakeRow(factID, scopeID, genID, stableKey, relPath string) []any {
	return []any{factID, scopeID, genID, "content_entity", stableKey, time.Date(2026, time.November, 1, 9, 0, 0, 0, time.UTC), relPath}
}

func TestListOwnedPackageDependencyTargetsFastPathSkipsOverlayStatements(t *testing.T) {
	t.Parallel()

	for _, slotProgress := range []bool{false, true} {
		name := "clock"
		if slotProgress {
			name = "slot_progress"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			hash := int64(ownedPackageRegistryKeyHashLow24("npm", "lodash"))
			row := ownedPackageClockFakeRow("npm", "lodash", "4.17.21", "f-1", hash, 1, 1, 0, 1)
			filter := workflow.OwnedPackageDependencyTargetFilter{
				Ecosystems:                  []string{"npm"},
				Limit:                       20,
				TargetLimit:                 10,
				ExpandPackageManagerAliases: true,
			}
			wantQuery := ListDependencyTargetsQuery(false, true)
			if slotProgress {
				hash = int64(ownedPackageSlotKeyHashLow24("npm", "lodash", "4.17.21"))
				row = ownedPackageProgressFakeRow("npm", "lodash", "4.17.21", "f-1", hash, 1, 1, 0, 1, vulnconfig.SlotSelectionOldest, "0,1")
				filter.VersionSpecific = true
				filter.SlotProgress = vulnconfig.OwnedTargetSlotSelector{
					CollectorInstanceID: "osv-1",
					DerivationKind:      vulnconfig.SlotDerivationKindVulnerability,
					WindowStartUnix:     1000,
				}
				wantQuery = listOwnedPackageDependencySlotProgressQuery(true, true)
			}
			db := &fakeExecQueryer{queryResponses: []queueFakeRows{
				{}, // factoverlay.TargetsQuery: zero delta-active scopes
				{rows: [][]any{row}},
			}}
			page, err := NewStore(db).ListOwnedPackageDependencyTargets(context.Background(), filter)
			if err != nil {
				t.Fatalf("ListOwnedPackageDependencyTargets() error = %v", err)
			}
			if len(page.Targets) != 1 || page.Targets[0].PackageName != "lodash" {
				t.Fatalf("targets = %+v, want [lodash]", page.Targets)
			}
			if got := len(db.queries); got != 2 {
				t.Fatalf("statements = %d, want 2 (targets lookup + unchanged window query)", got)
			}
			if db.queries[0].query != factoverlay.TargetsQuery {
				t.Fatalf("statement 1 = %q, want factoverlay.TargetsQuery", db.queries[0].query)
			}
			if db.queries[1].query != wantQuery {
				t.Fatalf("statement 2 differed from unchanged fast-path query")
			}
			if db.queries[1].hasExecMode {
				t.Fatalf("fast-path window query must not set custom exec mode")
			}
		})
	}
}

func TestListOwnedPackageDependencyTargetsDeltaOverlaySkipsBaseScanWhenNoCandidates(t *testing.T) {
	t.Parallel()

	hash := int64(ownedPackageRegistryKeyHashLow24("npm", "pkg-1"))
	windowRow := ownedPackageClockFakeRow("npm", "pkg-1", "1.0.0", "f-1", hash, 1, 1, 0, 1)
	filter := workflow.OwnedPackageDependencyTargetFilter{Ecosystems: []string{"npm"}, Limit: 20, TargetLimit: 10}

	cases := []struct {
		name      string
		responses []queueFakeRows
		wantStmts int
	}{
		{
			name: "legacy delta without baseline",
			responses: []queueFakeRows{
				{rows: [][]any{{"scope-1", "delta-1", "", "", `["base-1"]`}}},
				{rows: [][]any{windowRow}},
			},
			wantStmts: 2,
		},
		{
			name: "baseline delta with empty base candidates list",
			responses: []queueFakeRows{
				{rows: [][]any{{"scope-1", "delta-1", "c0", "", `[]`}}},
				{rows: [][]any{windowRow}},
			},
			wantStmts: 2,
		},
		{
			name: "base candidate scan returns zero rows",
			responses: []queueFakeRows{
				{rows: [][]any{{"scope-1", "delta-1", "c0", "", `["base-1"]`}}},
				{}, // base candidates query returns 0 rows
				{rows: [][]any{windowRow}},
			},
			wantStmts: 3,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			db := &fakeExecQueryer{queryResponses: tc.responses}
			page, err := NewStore(db).ListOwnedPackageDependencyTargets(context.Background(), filter)
			if err != nil {
				t.Fatalf("ListOwnedPackageDependencyTargets() error = %v", err)
			}
			if len(page.Targets) != 1 || len(db.queries) != tc.wantStmts {
				t.Fatalf("targets=%d stmts=%d, want 1 and %d", len(page.Targets), len(db.queries), tc.wantStmts)
			}
			last := db.queries[len(db.queries)-1]
			if last.query != ListDependencyTargetsQuery(false, false) {
				t.Fatalf("final query must remain unchanged fast-path when no base rows survive")
			}
		})
	}
}

func TestListOwnedPackageDependencyTargetsDeltaOverlayBindsSurvivingBaseFactIDs(t *testing.T) {
	t.Parallel()

	for _, slotProgress := range []bool{false, true} {
		name := "clock"
		if slotProgress {
			name = "slot_progress"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			hash := int64(ownedPackageRegistryKeyHashLow24("npm", "express"))
			windowRow := ownedPackageClockFakeRow("npm", "express", "4.19.2", "base-keep", hash, 1, 1, 0, 1)
			filter := workflow.OwnedPackageDependencyTargetFilter{
				Ecosystems:                  []string{"npm"},
				Limit:                       20,
				TargetLimit:                 10,
				ExpandPackageManagerAliases: true,
			}
			wantParam := 5
			if slotProgress {
				hash = int64(ownedPackageSlotKeyHashLow24("npm", "express", "4.19.2"))
				windowRow = ownedPackageProgressFakeRow("npm", "express", "4.19.2", "base-keep", hash, 1, 1, 0, 1, vulnconfig.SlotSelectionOldest, "0,1")
				filter.VersionSpecific = true
				filter.SlotProgress = vulnconfig.OwnedTargetSlotSelector{
					CollectorInstanceID: "osv-1",
					DerivationKind:      vulnconfig.SlotDerivationKindVulnerability,
					WindowStartUnix:     1000,
				}
				wantParam = 9
			}
			repoRow := []any{
				"delta-1:repository", "scope-1", "delta-1", "repository", "repository:scope-1",
				"1.0.0", "git", int64(0), "unknown", "git", "repository:scope-1", "", "",
				time.Date(2026, time.November, 1, 11, 0, 0, 0, time.UTC), false,
				[]byte(`{"path":"/repo","delta_generation":true,"delta_relative_paths":["changed/package.json"]}`),
			}
			db := &fakeExecQueryer{queryResponses: []queueFakeRows{
				{rows: [][]any{{"scope-1", "delta-1", "c0", "", `["base-1"]`}}},
				{rows: [][]any{
					ownedPackageBaseCandidateFakeRow("base-keep", "scope-1", "base-1", "dep:keep", "unchanged/package.json"),
					ownedPackageBaseCandidateFakeRow("base-drop", "scope-1", "base-1", "dep:drop", "changed/package.json"),
				}},
				{rows: [][]any{{"scope-1", "base-1", "active"}}},
				{rows: [][]any{repoRow}},
				{rows: [][]any{windowRow}},
			}}
			page, err := NewStore(db).ListOwnedPackageDependencyTargets(context.Background(), filter)
			if err != nil {
				t.Fatalf("ListOwnedPackageDependencyTargets() error = %v", err)
			}
			if len(page.Targets) != 1 || page.Targets[0].FactID != "base-keep" {
				t.Fatalf("targets = %+v, want [base-keep]", page.Targets)
			}
			if got := len(db.queries); got != 5 {
				t.Fatalf("statements = %d, want 5", got)
			}
			baseCall := db.queries[1]
			if !baseCall.hasExecMode || baseCall.execMode != pgx.QueryExecModeCacheDescribe {
				t.Fatalf("base candidate call exec mode = (%v, %v), want QueryExecModeCacheDescribe", baseCall.hasExecMode, baseCall.execMode)
			}
			if got, want := baseCall.args[1], []string{"base-1"}; !reflect.DeepEqual(got, want) {
				t.Fatalf("base candidate $2 = %v, want %v", got, want)
			}
			windowCall := db.queries[4]
			if !windowCall.hasExecMode || windowCall.execMode != pgx.QueryExecModeCacheDescribe {
				t.Fatalf("overlaid window call exec mode = (%v, %v), want QueryExecModeCacheDescribe", windowCall.hasExecMode, windowCall.execMode)
			}
			if got, want := windowCall.args[wantParam-1], []string{"base-keep"}; !reflect.DeepEqual(got, want) {
				t.Fatalf("overlaid window $%d = %v, want %v (dropped changed manifest row)", wantParam, got, want)
			}
			if !strings.Contains(windowCall.query, "UNION ALL") {
				t.Fatalf("overlaid window query missing UNION ALL")
			}
		})
	}
}

func TestListOwnedPackageDependencyTargetsDeltaOverlayErrorsWrapAndRecordSpan(t *testing.T) {
	sentinel := errors.New("boom-sentinel")
	filter := workflow.OwnedPackageDependencyTargetFilter{Ecosystems: []string{"npm"}, Limit: 20, TargetLimit: 10}
	targetRow := queueFakeRows{rows: [][]any{{"scope-1", "delta-1", "c0", "", `["base-1"]`}}}
	baseRow := queueFakeRows{rows: [][]any{ownedPackageBaseCandidateFakeRow("base-1-f", "scope-1", "base-1", "dep:1", "unchanged/package.json")}}

	cases := []struct {
		name      string
		responses []queueFakeRows
		wantEvent bool
	}{
		{
			name:      "delta targets query fails",
			responses: []queueFakeRows{{err: sentinel}},
			wantEvent: true,
		},
		{
			name:      "base candidates query fails",
			responses: []queueFakeRows{targetRow, {err: sentinel}},
			wantEvent: true,
		},
		{
			name:      "base candidates scan fails",
			responses: []queueFakeRows{targetRow},
			wantEvent: true,
		},
		{
			name:      "base candidates rows.Err fails",
			responses: []queueFakeRows{targetRow, {rowErr: sentinel}},
			wantEvent: true,
		},
		{
			name:      "resolveDeltaBases fails",
			responses: []queueFakeRows{targetRow, baseRow, {err: sentinel}},
			wantEvent: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			recorder := tracetest.NewSpanRecorder()
			previous := otel.GetTracerProvider()
			otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder)))
			defer otel.SetTracerProvider(previous)

			var db pgdb.ExecQueryer = &fakeExecQueryer{queryResponses: tc.responses}
			if tc.name == "base candidates scan fails" {
				db = &singleShotScanErrQueryer{
					inner:     &fakeExecQueryer{queryResponses: tc.responses},
					failCall:  1,
					scanError: sentinel,
				}
			}
			_, err := NewStore(db).ListOwnedPackageDependencyTargets(context.Background(), filter)
			if err == nil {
				t.Fatalf("%s: expected error, got nil", tc.name)
			}
			if !errors.Is(err, sentinel) {
				t.Fatalf("%s: error = %v, want wrapped %v", tc.name, err, sentinel)
			}
			if tc.wantEvent {
				found := false
				for _, span := range recorder.Ended() {
					for _, ev := range span.Events() {
						if ev.Name == "owned_package_targets.delta_union" {
							found = true
						}
					}
				}
				if !found {
					t.Fatalf("%s: expected owned_package_targets.delta_union span event", tc.name)
				}
			}
		})
	}
}

type singleShotScanErrQueryer struct {
	inner     *fakeExecQueryer
	calls     int
	failCall  int
	scanError error
}

func (q *singleShotScanErrQueryer) BeginReadOnlyRepeatableRead(context.Context) (pgdb.Transaction, error) {
	return q, nil
}

func (q *singleShotScanErrQueryer) Commit() error   { return nil }
func (q *singleShotScanErrQueryer) Rollback() error { return nil }

func (q *singleShotScanErrQueryer) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return q.inner.ExecContext(ctx, query, args...)
}

func (q *singleShotScanErrQueryer) QueryContext(ctx context.Context, query string, args ...any) (pgdb.Rows, error) {
	call := q.calls
	q.calls++
	if call == q.failCall {
		return &singleShotScanErrRows{err: q.scanError}, nil
	}
	return q.inner.QueryContext(ctx, query, args...)
}

type singleShotScanErrRows struct {
	yielded bool
	err     error
}

func (r *singleShotScanErrRows) Next() bool {
	if r.yielded {
		return false
	}
	r.yielded = true
	return true
}

func (r *singleShotScanErrRows) Scan(...any) error { return r.err }
func (r *singleShotScanErrRows) Err() error        { return nil }
func (r *singleShotScanErrRows) Close() error      { return nil }
