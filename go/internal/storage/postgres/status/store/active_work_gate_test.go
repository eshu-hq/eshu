// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	statuspkg "github.com/eshu-hq/eshu/go/internal/status"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// SHA-256 of the #7009 S5 shim renders of the gated a2v variant (harness
// 7009-c3-shim-src, render_s5.py), re-rendered for #8954 (the blockage fragment
// now names the fence holder), #9292 (the outstanding-age aggregates read
// COALESCE(reopened_at, created_at) and the active work CTE carries reopened_at),
// #9320 (the shared-projection pending age reads COALESCE(reopened_at, created_at)),
// #11703 (activeFactWorkItemsScopeJoinWhere hides unleased reducer rows on
// retired scopes where active_generation_id IS NULL and
// stale_generation.status = 'superseded'), #11903
// (reducerClaimReadinessRequirementsSQL enrolls aws_cloud_image_materialization),
// #12231 (it enrolls kubernetes_topology_materialization), and #12462 (it
// enrolls cloud_resource_ownership_correlation), #12919 (the blockage
// fragment applies the shared #12876 observability-only exemption), #11233
// (active_work_stale_candidate_scopes gates the grouped LATERAL probe on
// active_fact_work_items_scope_state), and #13681 (both
// activeFactWorkItemsScopeJoinWhere and active_work_stale_candidate_scopes
// include stage = 'projector'),
// so these no longer match the historical shim files byte for byte; the only
// differences are those fragments. The measured statement has no mode section;
// activeWorkSummaryMeasuredText removes it before hashing.
const (
	shimA2vThresholdSHA256     = "e65f119c4e96dcec0e447696b239d478001ed79add1b50a4514896124f12a62b" // s5_a2v_T.sql, T=0.4 (#13681)
	shimA2vForcedGroupedSHA256 = "4ba65a1291b6b6a2998eb086ba5e059b775e0d524caf20e816dc1b671d3c6e1f" // s5_a2v_g.sql (#13681)
	shimA2vForcedDetailSHA256  = "da2f592e81314f04082de98dd42479abf75ded7f653542cdf870b09f1aa53507" // s5_a2v_d.sql (#13681)
	shimA2vMutDropHistorySHA   = "b5e3910832c4c58d5d1a4290b0ee7ac503c2a7684d172d294a3500f3a1f166fa" // s5_mut_a2v_b_drop_hist_notin.sql (#13681)
	shimA2vMutGateNullSHA      = "cb8e080afaf887f6967eb49608d96c9356ad8c38a7efc0c236d71809bf8b426a" // s5_mut_a2v_c_gate_null.sql (#13681)
	shimA2vMutGroupedNullSHA   = "217ad2627721e8c03c1ece95430b57da4de238754389b5ca57c69c8ef6f51163" // s5_mut_a2v_c2_grouped_null.sql (#13681)
)

// Forced-branch threshold literals of the shim's _g/_d renderings: the MCV
// frequency sum is always in [0, 1], so "< 2" always groups and "< -1" never
// does. Same pg_stats lookup, only the literal differs.
const (
	activeWorkForceGrouped = "2"
	activeWorkForceDetail  = "-1"
)

// activeWorkSummaryModeUnion is the result-stream arm of the mode section.
const activeWorkSummaryModeUnion = "UNION ALL\nSELECT '" + ActiveWorkSectionMode + "', ordinal, section_json::text FROM active_work_mode\n"

// replaceOnce replaces old with replacement when old occurs exactly once.
func replaceOnce(query, old, replacement string) (string, error) {
	if n := strings.Count(query, old); n != 1 {
		return "", fmt.Errorf("anchor matched %d times, want 1: %q", n, old)
	}
	return strings.Replace(query, old, replacement, 1), nil
}

// activeWorkSummaryMeasuredText removes the mode section (#7009 S5 ruling
// D5.2), which the S5 shim did not measure, leaving the measured statement.
func activeWorkSummaryMeasuredText(query string) (string, error) {
	query, err := replaceOnce(query, ",\n"+ActiveWorkSummaryModeSection, "")
	if err != nil {
		return "", err
	}
	return replaceOnce(query, activeWorkSummaryModeUnion, "")
}

// activeWorkSummaryForcedGate renders the summary with the gate threshold
// literal replaced by activeWorkForceGrouped or activeWorkForceDetail. Test
// only: production never forces a branch.
func activeWorkSummaryForcedGate(query, threshold string) (string, error) {
	return replaceOnce(query, " < "+ActiveWorkGroupedThreshold+" AS grouped", " < "+threshold+" AS grouped")
}

// activeWorkGateMutant is one seeded S5 mutation (ruling D5.6) of the gated
// summary; wantEqual says whether it must still equal the oracle.
type activeWorkGateMutant struct {
	name             string
	old, replacement string
	wantEqual        bool
	shimSHA          string
}

// activeWorkGateMutants are mutations (b), (c), and (c2). Mutation (a), the
// forced wrong branch, is the forced renders every differential case runs.
func activeWorkGateMutants() []activeWorkGateMutant {
	history := "  WHERE status_group.status NOT IN " + ActiveWorkDetailStatuses + "\n  GROUP BY status_group.stage, status_group.status"
	return []activeWorkGateMutant{
		{
			name:        "(b) drop the history NOT IN (six) predicate",
			old:         history,
			replacement: "  GROUP BY status_group.stage, status_group.status",
			shimSHA:     shimA2vMutDropHistorySHA,
		},
		{
			name:        "(c) gate stats subquery returns NULL",
			old:         ActiveWorkLiveFractionEstimate + " < " + ActiveWorkGroupedThreshold + " AS grouped",
			replacement: "COALESCE((SELECT NULL::real), 0) < " + ActiveWorkGroupedThreshold + " AS grouped",
			wantEqual:   true,
			shimSHA:     shimA2vMutGateNullSHA,
		},
		{
			name:        "(c2) the grouped flag itself is NULL",
			old:         "), 0) < " + ActiveWorkGroupedThreshold + " AS grouped",
			replacement: "), 0) < " + ActiveWorkGroupedThreshold + " AND NULL AS grouped",
			shimSHA:     shimA2vMutGroupedNullSHA,
		},
	}
}

func sha256Hex(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

// TestActiveWorkSummaryIsTheMeasuredA2vRender binds the shipped statement to
// the S5 shim text after restoring its historical threshold. The forced
// renders remain byte-identical, and the gate mutations stay pinned.
func TestActiveWorkSummaryIsTheMeasuredA2vRender(t *testing.T) {
	t.Parallel()

	measured, err := activeWorkSummaryMeasuredText(ActiveWorkSummaryQuery)
	if err != nil {
		t.Fatalf("strip mode section: %v", err)
	}
	historical, err := replaceOnce(measured, " < "+ActiveWorkGroupedThreshold+" AS grouped", " < 0.4 AS grouped")
	if err != nil {
		t.Fatalf("restore S5 threshold: %v", err)
	}
	if got := sha256Hex(historical); got != shimA2vThresholdSHA256 {
		t.Fatalf("historical text sha256 = %s, want s5_a2v_T.sql %s", got, shimA2vThresholdSHA256)
	}
	for threshold, want := range map[string]string{
		activeWorkForceGrouped: shimA2vForcedGroupedSHA256,
		activeWorkForceDetail:  shimA2vForcedDetailSHA256,
	} {
		forced, err := activeWorkSummaryForcedGate(measured, threshold)
		if err != nil {
			t.Fatalf("force threshold %s: %v", threshold, err)
		}
		if got := sha256Hex(forced); got != want {
			t.Errorf("forced threshold %s sha256 = %s, want %s", threshold, got, want)
		}
	}
	for _, m := range activeWorkGateMutants() {
		mutated, err := replaceOnce(measured, m.old, m.replacement)
		if err != nil {
			t.Fatalf("%s: %v", m.name, err)
		}
		historicalMutant, err := replaceOnce(mutated, " < "+ActiveWorkGroupedThreshold, " < 0.4")
		if err != nil {
			t.Fatalf("%s historical threshold: %v", m.name, err)
		}
		if got := sha256Hex(historicalMutant); got != m.shimSHA {
			t.Errorf("%s sha256 = %s, want shim %s", m.name, got, m.shimSHA)
		}
	}
}

// TestActiveWorkSummaryGateShape pins the gate properties the S5 ruling
// requires: first CTE, table resolved by regclass (never current_schema()),
// a non-nullable COALESCEd estimate, the threshold constant, both one-time
// filtered arms, the gated grouped pass, and the branch-aware queue counts.
func TestActiveWorkSummaryGateShape(t *testing.T) {
	t.Parallel()

	query := ActiveWorkSummaryQuery
	if !strings.HasPrefix(query, "\nWITH fact_work_summary_mode AS MATERIALIZED (\n") {
		t.Fatalf("the gate must be the first CTE:\n%.200s", query)
	}
	if strings.Contains(query, "current_schema()") {
		t.Errorf("the gate must resolve fact_work_items by regclass, not current_schema()")
	}
	grouped := "(SELECT grouped FROM fact_work_summary_mode)"
	for name, want := range map[string]string{
		"threshold":          "), 0) < " + ActiveWorkGroupedThreshold + " AS grouped\n)",
		"grouped detail arm": "(SELECT * FROM fact_work_items WHERE status IN " + ActiveWorkDetailStatuses + " AND " + grouped + ")",
		"detail arm":         "(SELECT * FROM fact_work_items WHERE NOT " + grouped + ")",
		"grouped pass gated": "  FROM fact_work_items\n  WHERE " + grouped + "\n  GROUP BY scope_id, generation_id, stage, status",
		"total by branch":    "SELECT CASE WHEN " + grouped + "\n            THEN (SELECT COALESCE(SUM(row_count), 0)::BIGINT FROM fact_work_status_groups)\n            ELSE (SELECT COUNT(*) FROM fact_work_items) END AS total_count",
		"succeeded both":     "WHERE status = 'succeeded')\n         + COUNT(*) FILTER (WHERE status = 'succeeded') AS succeeded_count",
		"mode section":       "SELECT '" + ActiveWorkSectionMode + "', ordinal, section_json::text FROM active_work_mode",
	} {
		if strings.Count(query, want) != 1 {
			t.Errorf("%s: want exactly one %q in the summary query", name, want)
		}
	}
	// The estimate is COALESCEd to 0 so the gate is never NULL: a NULL gate
	// drops both detail arms (S5 mutation c2). It appears in the gate and in
	// the mode section's estimate.
	if strings.Count(ActiveWorkLiveFractionEstimate, "WHERE c.oid = 'fact_work_items'::regclass)") != 1 {
		t.Errorf("the gate estimate must resolve the schema of 'fact_work_items'::regclass:\n%s", ActiveWorkLiveFractionEstimate)
	}
	if !strings.HasPrefix(ActiveWorkLiveFractionEstimate, "COALESCE((SELECT SUM(m.f) FROM pg_stats AS s") ||
		!strings.HasSuffix(ActiveWorkLiveFractionEstimate, "), 0)") ||
		strings.Count(query, ActiveWorkLiveFractionEstimate) != 2 {
		t.Errorf("gate estimate must be one COALESCE(..., 0) shared by the gate and the mode row:\n%s", ActiveWorkLiveFractionEstimate)
	}
	if ActiveWorkGroupedThreshold != "0.45" {
		t.Errorf("threshold = %s, want calibrated 0.45", ActiveWorkGroupedThreshold)
	}
}

// TestActiveWorkSummaryDecodesTheModeRow covers the mode section decoder:
// both branch values and the estimate decode, and a value outside the closed
// set, a missing estimate, or a text estimate is rejected.
func TestActiveWorkSummaryDecodesTheModeRow(t *testing.T) {
	t.Parallel()

	var summary ActiveWorkSummary
	if err := summary.Add(ActiveWorkSectionMode, `{"mode":"detail","estimate":0.8019}`); err != nil {
		t.Fatalf("add(mode) error = %v", err)
	}
	if summary.Mode != ActiveWorkModeDetail || summary.Estimate != 0.8019 {
		t.Fatalf("mode row decoded to %q %v, want detail 0.8019", summary.Mode, summary.Estimate)
	}
	if err := summary.Add(ActiveWorkSectionMode, `{"mode":"grouped","estimate":0}`); err != nil || summary.Mode != ActiveWorkModeGrouped {
		t.Fatalf("grouped mode row: mode %q err %v", summary.Mode, err)
	}
	for name, raw := range map[string]string{
		"unknown mode":     `{"mode":"sometimes","estimate":0.1}`,
		"missing estimate": `{"mode":"grouped"}`,
		"estimate is text": `{"mode":"grouped","estimate":"0.1"}`,
	} {
		var bad ActiveWorkSummary
		if err := bad.Add(ActiveWorkSectionMode, raw); err == nil {
			t.Errorf("%s: accepted %s", name, raw)
		}
	}
}

// modeQueryer answers the active-work summary with a stage row and, when
// modeRow is set, a mode row; everything else returns no rows.
type modeQueryer struct{ modeRow string }

func (q modeQueryer) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	if query != ActiveWorkSummaryQuery {
		return &fakeRows{}, nil
	}
	rows := [][]any{{"stage", int64(1), `{"stage":"reducer","status":"pending","count":1}`}}
	if q.modeRow != "" {
		rows = append(rows, []any{"mode", int64(1), q.modeRow})
	}
	return &fakeRows{rows: rows}, nil
}

// TestReadStatusSnapshotRecordsActiveWorkSummaryMode proves an operator can
// see which gate branch a status poll took and what the gate estimated: the
// span active on the read context carries both attributes, and the snapshot
// the API serves is unchanged by the mode row.
func TestReadStatusSnapshotRecordsActiveWorkSummaryMode(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		modeRow  string
		wantMode string
		wantEst  float64
	}{
		"detail branch":  {`{"mode":"detail","estimate":0.8019}`, "detail", 0.8019},
		"grouped branch": {`{"mode":"grouped","estimate":0.001}`, "grouped", 0.001},
		"no mode row":    {"", "", 0},
	} {
		recorder := tracetest.NewSpanRecorder()
		provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
		ctx, span := provider.Tracer("test").Start(context.Background(), "postgres.status_snapshot")
		snapshot, err := NewStatusStore(modeQueryer{modeRow: tc.modeRow}).ReadStatusSnapshotFiltered(
			ctx, time.Date(2026, 10, 6, 0, 0, 0, 0, time.UTC), statuspkg.FullSnapshotSelection())
		span.End()
		if err != nil {
			t.Fatalf("%s: ReadStatusSnapshotFiltered() error = %v", name, err)
		}
		if len(snapshot.StageCounts) != 1 {
			t.Fatalf("%s: stage counts = %#v, want the one stage row", name, snapshot.StageCounts)
		}
		attrs := map[attribute.Key]attribute.Value{}
		for _, kv := range recorder.Ended()[0].Attributes() {
			attrs[kv.Key] = kv.Value
		}
		mode, hasMode := attrs[statusActiveWorkSummaryModeKey]
		estimate, hasEstimate := attrs[statusActiveWorkSummaryEstimateKey]
		if tc.wantMode == "" {
			if hasMode || hasEstimate {
				t.Errorf("%s: recorded %v without a mode row", name, attrs)
			}
			continue
		}
		if !hasMode || mode.AsString() != tc.wantMode {
			t.Errorf("%s: %s = %v, want %s", name, statusActiveWorkSummaryModeKey, mode.String(), tc.wantMode)
		}
		if !hasEstimate || estimate.AsFloat64() != tc.wantEst {
			t.Errorf("%s: %s = %v, want %v", name, statusActiveWorkSummaryEstimateKey, estimate.String(), tc.wantEst)
		}
	}
}
