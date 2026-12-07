// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

//eshu:readiness-helper live-postgres-readiness
//eshu:readiness-helper:reason #7533 helper-only source with no Test root; exercised by the enrolled TestSupplyChainSuppressionPathsPerformanceLive proof in the preimplementation main run at 271d54e5 (readiness run 38997937360, shard 1 job 117294524860: 24.070s PASS); source dependency pinned in the live-postgres-readiness helper inventory

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
)

const (
	// suppressionPathsMaxProofBudget caps the proof context budget so both
	// generous go test -timeout shards (for example 15m) and unset deadlines
	// (-timeout=0) fail closed inside a single bounded window (#12093).
	suppressionPathsMaxProofBudget = 8 * time.Minute
	// suppressionPathsCleanupHeadroom reserves time before t.Deadline() so
	// the test context cancels cleanly and lets t.Cleanup drop the disposable
	// proof database before go test terminates the binary (#12093).
	suppressionPathsCleanupHeadroom = 45 * time.Second
)

// suppressionPathsProofDeadline derives the proof context deadline from
// t.Deadline(), reserving cleanup headroom so t.Cleanup can force-drop the
// disposable database before go test panics, while clamping the derived budget
// at suppressionPathsMaxProofBudget. When t.Deadline() is absent (-timeout=0),
// it uses the same suppressionPathsMaxProofBudget so local and CI runs fail
// closed identically (#7553, #12093).
func suppressionPathsProofDeadline(now, testDeadline time.Time, hasTestDeadline bool) time.Time {
	maxDeadline := now.Add(suppressionPathsMaxProofBudget)
	if !hasTestDeadline {
		return maxDeadline
	}
	if testDeadline.Sub(now) <= suppressionPathsCleanupHeadroom {
		return testDeadline
	}
	d := testDeadline.Add(-suppressionPathsCleanupHeadroom)
	if d.Sub(now) > suppressionPathsMaxProofBudget {
		return maxDeadline
	}
	return d
}

type suppressionQueryPlanProof struct {
	ExecutionTime float64 `json:"Execution Time"`
	PlanningTime  float64 `json:"Planning Time"`
	Plan          struct {
		NodeType          string  `json:"Node Type"`
		ActualRows        float64 `json:"Actual Rows"`
		SharedHitBlocks   int64   `json:"Shared Hit Blocks"`
		SharedReadBlocks  int64   `json:"Shared Read Blocks"`
		TempReadBlocks    int64   `json:"Temp Read Blocks"`
		TempWrittenBlocks int64   `json:"Temp Written Blocks"`
	} `json:"Plan"`
}

// explainSuppressionQueryPlanAndTypes runs one EXPLAIN and returns both
// the top-level buffer proof and the sorted whole-tree node-type multiset,
// so each gated run observes a single plan execution (#7553).
func explainSuppressionQueryPlanAndTypes(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	query string,
	args ...any,
) (suppressionQueryPlanProof, []string) {
	t.Helper()
	var payload []byte
	if err := db.QueryRowContext(
		ctx,
		"EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+query,
		args...,
	).Scan(&payload); err != nil {
		t.Fatalf("explain suppression query: %v", err)
	}
	var plans []suppressionQueryPlanProof
	if err := json.Unmarshal(payload, &plans); err != nil {
		t.Fatalf("decode suppression query plan: %v", err)
	}
	if len(plans) != 1 {
		t.Fatalf("suppression query plans = %d, want 1", len(plans))
	}
	var docs []struct {
		Plan suppressionPlanTree `json:"Plan"`
	}
	if err := json.Unmarshal(payload, &docs); err != nil || len(docs) != 1 {
		t.Fatalf("decode suppression query plan: plans=%d err=%v", len(docs), err)
	}
	types := docs[0].Plan.appendTypes(nil)
	sort.Strings(types)
	return plans[0], types
}

// suppressionPlanTree is one EXPLAIN JSON plan node with its children.
type suppressionPlanTree struct {
	NodeType string                `json:"Node Type"`
	Plans    []suppressionPlanTree `json:"Plans"`
}

func (n suppressionPlanTree) appendTypes(into []string) []string {
	into = append(into, n.NodeType)
	for _, child := range n.Plans {
		into = child.appendTypes(into)
	}
	return into
}

// suppressionCallerPlanArgs derives the trailing caller-authorization
// arguments from production instead of hand-freezing them: the query
// templates grew $25+ authority placeholders under these vectors once
// already, and a hand-frozen copy drifts silently while a derived one
// fails loudly on arity. The proof runs without an auth context, so this
// resolves to the shared-mode defaults production uses for the same call.
func suppressionCallerPlanArgs() []any {
	return supplyChainImpactCallerAuthorizationArgs(context.Background())
}

func suppressionListPlanArgs(
	filter FindingFilter,
	readAt time.Time,
) []any {
	return append([]any{
		FindingFactKind,
		filter.CVEID,
		filter.PackageID,
		filter.RepositoryID,
		filter.SubjectDigest,
		filter.Status,
		filter.AdvisoryID,
		filter.Ecosystem,
		filter.ServiceID,
		filter.WorkloadID,
		filter.Environment,
		filter.Severity,
		filter.DetectionProfile,
		filter.PriorityBucket,
		filter.MinPriorityScore,
		filter.ImageRef,
		filter.AfterFindingID,
		NormalizeSort(filter.Sort),
		filter.Limit,
		filter.SuppressionState,
		filter.IncludeSuppressed,
		array.Of(filter.AllowedRepositoryIDs),
		array.Of(filter.AllowedScopeIDs),
		readAt,
	}, append(suppressionCallerPlanArgs(), filter.KEV, filter.Reachability)...)
}

func suppressionAggregatePlanArgs(
	filter AggregateFilter,
	readAt time.Time,
) []any {
	return append([]any{
		filter.CVEID,
		filter.PackageID,
		filter.RepositoryID,
		filter.SubjectDigest,
		filter.Status,
		filter.AdvisoryID,
		filter.Ecosystem,
		filter.ServiceID,
		filter.WorkloadID,
		filter.Environment,
		filter.Severity,
		filter.DetectionProfile,
		filter.PriorityBucket,
		filter.MinPriorityScore,
		filter.SuppressionState,
		filter.IncludeSuppressed,
		filter.ImageRef,
		array.Of(filter.AllowedRepositoryIDs),
		array.Of(filter.AllowedScopeIDs),
		readAt,
	}, append(suppressionCallerPlanArgs(), filter.KEV, filter.Reachability)...)
}

func suppressionExplainPlanArgs(readAt time.Time) []any {
	return append([]any{
		FindingFactKind,
		"finding:000501",
		"",
		"",
		"",
		"",
		"",
		"",
		"",
		"",
		array.Of([]string(nil)),
		array.Of([]string(nil)),
		readAt,
	}, suppressionCallerPlanArgs()...)
}

// assertSuppressionPlanShape gates one path on runner-local EXPLAIN runs:
// identical node set, shared touches within 1 percent, and temp under the
// per-path rule: Temp == 0 where the query does not spill at stock 4MB
// work_mem (materialized_list, explain), run-to-run stability within
// 1 percent where it does (direct_list temp 2194/3383, aggregate_count
// 1839/1843, aggregate_priority_facet 1716/1720, measured 2026-10-12 on
// PostgreSQL 18.6), so Temp == 0 cannot gate those paths (#7553 verdict C).
// The hit/read split shifts with cache warmth, so the gate uses the total.
func assertSuppressionPlanShape(t *testing.T, name string, first, second suppressionQueryPlanProof, firstTypes, secondTypes []string) {
	t.Helper()
	if !slices.Equal(firstTypes, secondTypes) {
		t.Fatalf("%s node set drifted between runs:\nfirst=%v\nsecond=%v", name, firstTypes, secondTypes)
	}
	firstShared := first.Plan.SharedHitBlocks + first.Plan.SharedReadBlocks
	secondShared := second.Plan.SharedHitBlocks + second.Plan.SharedReadBlocks
	assertSuppressionBlocksWithinPercent(t, name, "shared", firstShared, secondShared)
	if breach := suppressionTempGateBreach(name, first, second); breach != "" {
		t.Fatalf("%s temp gate breach: %s", name, breach)
	}
	t.Logf("%s nodes=%v shared=%d/%d temp_read=%d/%d temp_written=%d/%d",
		name, firstTypes, firstShared, secondShared,
		first.Plan.TempReadBlocks, second.Plan.TempReadBlocks, first.Plan.TempWrittenBlocks, second.Plan.TempWrittenBlocks)
}

// suppressionBlockNoiseFloor is the block count below which the 1-percent
// gate does not fire: a path that touches a handful of blocks on one run
// and none on the other has not drifted. Seeded regressions move thousands
// of blocks, so the floor costs no signal (#7553).
const suppressionBlockNoiseFloor = 16

// suppressionTempGateZero reports whether a plan-gated path must not spill
// any temp blocks: only the paths that measure 0/0 at stock 4MB work_mem
// qualify, so a spill there is always a regression (#7553 verdict C).
func suppressionTempGateZero(name string) bool {
	return name == "materialized_list" || name == "explain"
}

// suppressionTempGateBreach checks temp observations against the per-path
// rule and returns "" on pass: Temp == 0 on both runs for zero-gated paths,
// within-1-percent run-to-run stability for the spilling paths.
func suppressionTempGateBreach(name string, first, second suppressionQueryPlanProof) string {
	if suppressionTempGateZero(name) {
		if first.Plan.TempReadBlocks != 0 || first.Plan.TempWrittenBlocks != 0 ||
			second.Plan.TempReadBlocks != 0 || second.Plan.TempWrittenBlocks != 0 {
			return fmt.Sprintf("temp blocks read=%d/%d written=%d/%d, want 0",
				first.Plan.TempReadBlocks, second.Plan.TempReadBlocks,
				first.Plan.TempWrittenBlocks, second.Plan.TempWrittenBlocks)
		}
		return ""
	}
	if suppressionBlocksDrifted(first.Plan.TempReadBlocks, second.Plan.TempReadBlocks) {
		return fmt.Sprintf("temp_read drifted: %d vs %d, want within 1 percent",
			first.Plan.TempReadBlocks, second.Plan.TempReadBlocks)
	}
	if suppressionBlocksDrifted(first.Plan.TempWrittenBlocks, second.Plan.TempWrittenBlocks) {
		return fmt.Sprintf("temp_written drifted: %d vs %d, want within 1 percent",
			first.Plan.TempWrittenBlocks, second.Plan.TempWrittenBlocks)
	}
	return ""
}

// suppressionBlocksDrifted is the pure predicate behind the 1-percent gate:
// drift beyond 1 percent at or above the noise floor.
func suppressionBlocksDrifted(first, second int64) bool {
	diff := first - second
	if diff < 0 {
		diff = -diff
	}
	ceiling := max(first, second)
	return ceiling >= suppressionBlockNoiseFloor && diff*100 > ceiling
}

func assertSuppressionBlocksWithinPercent(t *testing.T, name, kind string, first, second int64) {
	t.Helper()
	if suppressionBlocksDrifted(first, second) {
		t.Fatalf("%s %s drifted: %d vs %d, want within 1 percent", name, kind, first, second)
	}
}

func measureSuppressionPath(t *testing.T, run func() error) []float64 {
	t.Helper()
	// Two runs: wall time is reported, never gated (#7553).
	values := make([]float64, 2)
	for i := range values {
		started := time.Now()
		if err := run(); err != nil {
			t.Fatalf("measure suppression path run %d: %v", i, err)
		}
		values[i] = float64(time.Since(started).Microseconds()) / 1_000
	}
	return values
}

func suppressionPathMedian(values []float64) float64 {
	sorted := append([]float64(nil), values...)
	sort.Float64s(sorted)
	return (sorted[len(sorted)/2-1] + sorted[len(sorted)/2]) / 2
}

func suppressionPathP95(values []float64) float64 {
	sorted := append([]float64(nil), values...)
	sort.Float64s(sorted)
	index := (len(sorted)*95+99)/100 - 1
	return sorted[index]
}
