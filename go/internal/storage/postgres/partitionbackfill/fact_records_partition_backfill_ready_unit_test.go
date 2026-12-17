// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package partitionbackfill

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
)

// Offline unit tests for the shadow readiness probe, the shadow-target
// auto-detection, and the small pure helpers. Every wrapped-error branch
// asserts errors.Is against the scripted sentinel so a %w->%v mutant fails,
// and every boolean return is asserted so a true<->false mutant fails.

func TestQualifiedParentAndLeafQuoteIdentifiers(t *testing.T) {
	t.Parallel()

	stage := partitionShadowTarget{liveSchema: "public", shadowSchema: "eshu_partition_stage", parent: "fact_records", leafPrefix: "fact_records_"}
	if got := stage.qualifiedParent(); got != `"eshu_partition_stage"."fact_records"` {
		t.Fatalf("qualifiedParent = %q, want the quoted stage parent", got)
	}
	if got := stage.qualifiedLeaf("code"); got != `"eshu_partition_stage"."fact_records_code"` {
		t.Fatalf("qualifiedLeaf(code) = %q, want the quoted stage leaf", got)
	}
	isolated := partitionShadowTarget{liveSchema: "tenant", shadowSchema: "tenant", parent: "fact_records_partition_shadow", leafPrefix: "fact_records_partition_shadow_", isolated: true}
	if got := isolated.qualifiedParent(); got != `"tenant"."fact_records_partition_shadow"` {
		t.Fatalf("isolated qualifiedParent = %q, want the quoted shadow parent", got)
	}
	if got := isolated.qualifiedLeaf("supply_chain"); got != `"tenant"."fact_records_partition_shadow_supply_chain"` {
		t.Fatalf("isolated qualifiedLeaf = %q, want the quoted shadow leaf", got)
	}
}

func TestConfigWithDefaultsKeepsLogger(t *testing.T) {
	t.Parallel()

	logger := slog.New(slog.DiscardHandler)
	cfg := Config{Logger: logger}.withDefaults()
	if cfg.Logger != logger {
		t.Fatal("withDefaults replaced an explicit logger")
	}
	if cfg.BatchSize != DefaultBatchSize || cfg.MaxBatches != DefaultMaxBatches || cfg.DeltaBatchSize != DefaultDeltaBatchSize {
		t.Fatalf("withDefaults = %+v, want defaults kept beside the logger", cfg)
	}
}

func TestShadowReadyUnit(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name      string
		queryErr  error
		rows      *fakeBackfillRows
		nilDB     bool
		wantReady bool
		wantErrIs error
		wantText  string
	}{
		{name: "nil queryer fails closed", nilDB: true, wantText: "requires a queryer"},
		{name: "probe query error wraps", queryErr: errFakeBackfillIO, wantErrIs: errFakeBackfillIO},
		{name: "iteration error on empty wraps", rows: &fakeBackfillRows{queryErr: errFakeBackfillIO}, wantErrIs: errFakeBackfillIO},
		{name: "absent marker is not ready", rows: &fakeBackfillRows{}, wantReady: false},
		{name: "scan error wraps", rows: &fakeBackfillRows{data: [][]any{{true}}, scanErr: errFakeBackfillIO}, wantErrIs: errFakeBackfillIO},
		{name: "iterate error after scan wraps", rows: &fakeBackfillRows{data: [][]any{{true}}, queryErr: errFakeBackfillIO}, wantErrIs: errFakeBackfillIO},
		{name: "stamped marker is ready", rows: fakeBackfillRow(true), wantReady: true},
		{name: "unstamped marker is not ready", rows: fakeBackfillRow(false), wantReady: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			if tc.nilDB {
				ready, err := ShadowReady(ctx, nil)
				if err == nil || !strings.Contains(err.Error(), tc.wantText) {
					t.Fatalf("ShadowReady(nil) = (%v, %v), want an error containing %q", ready, err, tc.wantText)
				}
				if ready {
					t.Fatal("ShadowReady(nil) ready = true, want false")
				}
				return
			}
			fake := &fakeBackfillDB{}
			if tc.queryErr != nil {
				fake.steps = []fakeBackfillStep{backfillQueryErrStep("fact_records_partition_backfill_markers", tc.queryErr)}
			} else {
				fake.steps = []fakeBackfillStep{backfillQueryStep("fact_records_partition_backfill_markers", tc.rows)}
			}
			ready, err := ShadowReady(ctx, fake)
			if tc.wantErrIs != nil {
				if !errors.Is(err, tc.wantErrIs) {
					t.Fatalf("ShadowReady = (%v, %v), want an error wrapping the probe failure", ready, err)
				}
				if ready {
					t.Fatal("ShadowReady on error ready = true, want false")
				}
				return
			}
			if err != nil {
				t.Fatalf("ShadowReady = (%v, %v), want no error", ready, err)
			}
			if ready != tc.wantReady {
				t.Fatalf("ShadowReady ready = %v, want %v", ready, tc.wantReady)
			}
		})
	}
}

func resolveSuccessSteps(schema, live, shadow string) []fakeBackfillStep {
	return []fakeBackfillStep{
		backfillQueryStep("current_schema", fakeBackfillRow(schema)),
		backfillQueryStep("to_regclass(format('%I.%I', current_schema(), 'fact_records'))", fakeBackfillRow(live)),
		backfillQueryStep("to_regclass($1)", fakeBackfillRow(shadow)),
	}
}

func TestResolvePartitionShadowTargetUnit(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name      string
		steps     []fakeBackfillStep
		wantErrIs error
		wantText  string
		check     func(t *testing.T, target partitionShadowTarget)
	}{
		{
			name:      "current schema query error wraps",
			steps:     []fakeBackfillStep{backfillQueryErrStep("current_schema", errFakeBackfillIO)},
			wantErrIs: errFakeBackfillIO,
		},
		{
			name: "current schema without a row fails closed",
			steps: []fakeBackfillStep{
				backfillQueryStep("current_schema", &fakeBackfillRows{}),
			},
			wantText: "no row",
		},
		{
			name: "current schema scan error fails closed",
			steps: []fakeBackfillStep{
				backfillQueryStep("current_schema", fakeBackfillRow(int64(1))),
			},
			wantText: "cannot assign",
		},
		{
			name: "current schema iteration error wraps",
			steps: []fakeBackfillStep{
				backfillQueryStep("current_schema", &fakeBackfillRows{data: [][]any{{"public"}}, queryErr: errFakeBackfillIO}),
			},
			wantErrIs: errFakeBackfillIO,
		},
		{
			name: "blank schema fails closed",
			steps: []fakeBackfillStep{
				backfillQueryStep("current_schema", fakeBackfillRow("")),
			},
			wantText: "blank schema",
		},
		{
			name: "live relkind query error wraps",
			steps: []fakeBackfillStep{
				backfillQueryStep("current_schema", fakeBackfillRow("public")),
				backfillQueryErrStep("to_regclass(format('%I.%I', current_schema(), 'fact_records'))", errFakeBackfillIO),
			},
			wantErrIs: errFakeBackfillIO,
		},
		{
			name: "live relkind without a row fails closed",
			steps: []fakeBackfillStep{
				backfillQueryStep("current_schema", fakeBackfillRow("public")),
				backfillQueryStep("to_regclass(format('%I.%I', current_schema(), 'fact_records'))", &fakeBackfillRows{}),
			},
			wantText: "no row",
		},
		{
			name: "live relkind scan error fails closed",
			steps: []fakeBackfillStep{
				backfillQueryStep("current_schema", fakeBackfillRow("public")),
				backfillQueryStep("to_regclass(format('%I.%I', current_schema(), 'fact_records'))", fakeBackfillRow(int64(1))),
			},
			wantText: "cannot assign",
		},
		{
			name: "live relkind iteration error wraps",
			steps: []fakeBackfillStep{
				backfillQueryStep("current_schema", fakeBackfillRow("public")),
				backfillQueryStep("to_regclass(format('%I.%I', current_schema(), 'fact_records'))", &fakeBackfillRows{data: [][]any{{"r"}}, queryErr: errFakeBackfillIO}),
			},
			wantErrIs: errFakeBackfillIO,
		},
		{
			name: "partitioned live table fails closed",
			steps: []fakeBackfillStep{
				backfillQueryStep("current_schema", fakeBackfillRow("public")),
				backfillQueryStep("to_regclass(format('%I.%I', current_schema(), 'fact_records'))", fakeBackfillRow("p")),
			},
			wantText: "already partitioned",
		},
		{
			name: "shadow probe query error wraps",
			steps: []fakeBackfillStep{
				backfillQueryStep("current_schema", fakeBackfillRow("public")),
				backfillQueryStep("to_regclass(format('%I.%I', current_schema(), 'fact_records'))", fakeBackfillRow("r")),
				backfillQueryErrStep("to_regclass($1)", errFakeBackfillIO),
			},
			wantErrIs: errFakeBackfillIO,
		},
		{
			name: "shadow probe iteration error wraps",
			steps: []fakeBackfillStep{
				backfillQueryStep("current_schema", fakeBackfillRow("public")),
				backfillQueryStep("to_regclass(format('%I.%I', current_schema(), 'fact_records'))", fakeBackfillRow("r")),
				backfillQueryStep("to_regclass($1)", &fakeBackfillRows{queryErr: errFakeBackfillIO}),
			},
			wantErrIs: errFakeBackfillIO,
		},
		{
			name: "missing shadow parent fails closed",
			steps: []fakeBackfillStep{
				backfillQueryStep("current_schema", fakeBackfillRow("public")),
				backfillQueryStep("to_regclass(format('%I.%I', current_schema(), 'fact_records'))", fakeBackfillRow("r")),
				backfillQueryStep("to_regclass($1)", &fakeBackfillRows{}),
			},
			wantText: "is missing",
		},
		{
			name: "shadow relkind scan error wraps its cause",
			steps: []fakeBackfillStep{
				backfillQueryStep("current_schema", fakeBackfillRow("public")),
				backfillQueryStep("to_regclass(format('%I.%I', current_schema(), 'fact_records'))", fakeBackfillRow("r")),
				backfillQueryStep("to_regclass($1)", fakeBackfillRow(int64(1))),
			},
			wantText: "scan shadow parent",
		},
		{
			name: "shadow relkind iteration error wraps",
			steps: []fakeBackfillStep{
				backfillQueryStep("current_schema", fakeBackfillRow("public")),
				backfillQueryStep("to_regclass(format('%I.%I', current_schema(), 'fact_records'))", fakeBackfillRow("r")),
				backfillQueryStep("to_regclass($1)", &fakeBackfillRows{data: [][]any{{"p"}}, queryErr: errFakeBackfillIO}),
			},
			wantErrIs: errFakeBackfillIO,
		},
		{
			name: "non-partitioned shadow parent fails closed",
			steps: []fakeBackfillStep{
				backfillQueryStep("current_schema", fakeBackfillRow("public")),
				backfillQueryStep("to_regclass(format('%I.%I', current_schema(), 'fact_records'))", fakeBackfillRow("r")),
				backfillQueryStep("to_regclass($1)", fakeBackfillRow("r")),
			},
			wantText: "has relkind",
		},
		{
			name:  "public schema resolves the stage parent",
			steps: resolveSuccessSteps("public", "r", "p"),
			check: func(t *testing.T, target partitionShadowTarget) {
				t.Helper()
				if target.liveSchema != "public" || target.shadowSchema != "eshu_partition_stage" || target.parent != "fact_records" || target.leafPrefix != "fact_records_" || target.isolated {
					t.Fatalf("public target = %+v, want the stage parent", target)
				}
			},
		},
		{
			name:  "other schema resolves the isolated parent",
			steps: resolveSuccessSteps("tenant", "r", "p"),
			check: func(t *testing.T, target partitionShadowTarget) {
				t.Helper()
				if target.liveSchema != "tenant" || target.shadowSchema != "tenant" || target.parent != "fact_records_partition_shadow" || target.leafPrefix != "fact_records_partition_shadow_" || !target.isolated {
					t.Fatalf("isolated target = %+v, want the schema-local shadow", target)
				}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake := &fakeBackfillDB{steps: tc.steps}
			target, err := resolvePartitionShadowTarget(context.Background(), fake)
			if tc.wantErrIs != nil {
				if !errors.Is(err, tc.wantErrIs) {
					t.Fatalf("resolvePartitionShadowTarget = (%+v, %v), want an error wrapping the probe failure", target, err)
				}
				return
			}
			if tc.wantText != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantText) {
					t.Fatalf("resolvePartitionShadowTarget = (%+v, %v), want an error containing %q", target, err, tc.wantText)
				}
				return
			}
			if err != nil {
				t.Fatalf("resolvePartitionShadowTarget = (%+v, %v), want no error", target, err)
			}
			tc.check(t, target)
		})
	}
}

func TestResolvePartitionShadowTargetScanErrorCarriesTable(t *testing.T) {
	t.Parallel()

	// The shadow-parent scan error path wraps with %w (no sentinel is
	// available offline); the chain must survive so callers keep the cause.
	fake := &fakeBackfillDB{steps: []fakeBackfillStep{
		backfillQueryStep("current_schema", fakeBackfillRow("public")),
		backfillQueryStep("to_regclass(format('%I.%I', current_schema(), 'fact_records'))", fakeBackfillRow("r")),
		backfillQueryStep("to_regclass($1)", fakeBackfillRow(int64(1))),
	}}
	_, err := resolvePartitionShadowTarget(context.Background(), fake)
	if err == nil {
		t.Fatal("resolvePartitionShadowTarget with an int64 relkind = nil, want a scan error")
	}
	if errors.Unwrap(err) == nil {
		t.Fatalf("resolvePartitionShadowTarget error %q drops its cause", err)
	}
}
