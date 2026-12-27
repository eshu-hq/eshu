// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reachabilitystore_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	reachabilitystore "github.com/eshu-hq/eshu/go/internal/storage/postgres/code/reachability"
)

// domainTipStatsName is migration 522's dependency-statistics object on the
// shared_projection_intents run key (#12926).
const domainTipStatsName = "shared_projection_intents_acceptance_domain_stats"

// preTipLatestProbe is the #7547 per-run probe that #12926 replaced: one
// max(completed_at) over a two-value projection_domain IN list. It is the
// only hand-written part of the pre-#12926 oracle; everything around it is
// cut from the shipped constant (preTipCandidateSQL).
const preTipLatestProbe = `    CROSS JOIN LATERAL (
        SELECT max(intent.completed_at) AS completed_at
        FROM shared_projection_intents AS intent
        WHERE intent.scope_id = ready.scope_id
          AND intent.acceptance_unit_id = ready.acceptance_unit_id
          AND intent.source_run_id = ready.source_run_id
          AND intent.generation_id = ready.generation_id
          AND intent.projection_domain IN ('code_calls', 'inheritance_edges')
          AND intent.completed_at IS NOT NULL
    `

// preTipCandidateSQL derives the pre-#12926 candidate statement from the
// shipped one by swapping only the LATERAL latest probe, so the ready gate,
// watermark join, ordering, and LIMIT stay byte-identical to production.
func preTipCandidateSQL(t *testing.T) string {
	t.Helper()
	prod := reachabilitystore.ListPendingCodeReachabilityInputsSQL
	start := strings.Index(prod, "    CROSS JOIN LATERAL (\n")
	end := strings.Index(prod, ") AS latest")
	if start < 0 || end < start {
		t.Fatalf("shipped candidate statement has no LATERAL latest probe:\n%s", prod)
	}
	oracle := prod[:start] + preTipLatestProbe + prod[end:]
	if oracle == prod {
		t.Fatalf("pre-#12926 oracle equals the shipped statement: the probe swap is vacuous")
	}
	return oracle
}

// TestCodeReachabilityDomainTipMatchesPreTipStatement is the #12926 row-set
// differential: the per-domain probe returns exactly the rows the #7547
// IN-list probe returned, order and LIMIT included, across one-domain,
// both-domain, no-code-edge, other-domain, watermark, epoch, delta, pending,
// and missing-work-item runs. Complete runs are also checked against the
// pre-#7547 legacy oracle so the chain of rewrites stays anchored.
func TestCodeReachabilityDomainTipMatchesPreTipStatement(t *testing.T) {
	ctx, db := openRouteLivenessLiveDB(t)
	suffix := routeLivenessTestSuffix(t)
	epoch := reachabilitystore.CodeReachabilityVerdictSchemaEpoch
	at := func(m int) *time.Time {
		v := loaderGateBase.Add(time.Duration(m) * time.Minute)
		return &v
	}
	complete := []loaderGateRun{
		{name: "calls-only", completedAt: *at(1)},
		{name: "inheritance-only", noCalls: true, completedAt: *at(2), inheritanceAt: at(2)},
		{name: "calls-newer", completedAt: *at(4), inheritanceAt: at(3)},
		{name: "inheritance-newer", completedAt: *at(3), inheritanceAt: at(5)},
		{name: "no-code-edge", noCalls: true, completedAt: *at(6), otherDomainAt: at(6)},
		{name: "other-domain-newer", completedAt: *at(6), otherDomainAt: at(30)},
		{name: "watermark-older", completedAt: *at(7), inheritanceAt: at(8), watermark: &loaderGateWatermark{*at(7), epoch}},
		{name: "watermark-equal", completedAt: *at(8), inheritanceAt: at(9), watermark: &loaderGateWatermark{*at(9), epoch}},
		{name: "watermark-newer", completedAt: *at(9), watermark: &loaderGateWatermark{*at(10), epoch}},
		{name: "stale-epoch", completedAt: *at(10), inheritanceAt: at(11), watermark: &loaderGateWatermark{*at(12), epoch - 1}},
		{name: "old-generation", completedAt: *at(12), inheritanceAt: at(11), oldGeneration: true},
		{name: "stray-run", noCalls: true, completedAt: *at(13), inheritanceAt: at(13), strayRunIntent: true},
		{name: "tie-b", completedAt: *at(14)},
		{name: "tie-a", noCalls: true, completedAt: *at(14), inheritanceAt: at(14)},
		{name: "delta", isDelta: true, completedAt: *at(15), inheritanceAt: at(16)},
	}
	incomplete := []loaderGateRun{
		{name: "inheritance-pending", completedAt: *at(17), inheritanceAt: at(18), pending: "inheritance_edges"},
		{
			name: "inheritance-item-missing", noCalls: true, completedAt: *at(19), inheritanceAt: at(19),
			workItems: map[string]string{"code_call_materialization": "succeeded"},
		},
	}
	completeScopes, all := map[string]bool{}, map[string]bool{}
	for _, run := range complete {
		scope := seedLoaderGateRun(t, ctx, db, suffix, run)
		completeScopes[scope], all[scope] = true, true
	}
	for _, run := range incomplete {
		all[seedLoaderGateRun(t, ctx, db, suffix, run)] = true
	}

	oracle := preTipCandidateSQL(t)
	for _, e := range []int{0, epoch, epoch + 1} {
		for _, limit := range []int{100000, 3} {
			want := queryLoaderGateRows(t, ctx, db, oracle, limit, e, all)
			got := queryLoaderGateRows(t, ctx, db, reachabilitystore.ListPendingCodeReachabilityInputsSQL, limit, e, all)
			assertLoaderGateRowsEqual(t, fmt.Sprintf("pre-tip epoch %d limit %d", e, limit), got, want)
			legacy := queryLoaderGateRows(t, ctx, db, legacyListPendingCodeReachabilityInputsSQL, limit, e, completeScopes)
			onComplete := queryLoaderGateRows(t, ctx, db, reachabilitystore.ListPendingCodeReachabilityInputsSQL, limit, e, completeScopes)
			assertLoaderGateRowsEqual(t, fmt.Sprintf("legacy epoch %d limit %d", e, limit), onComplete, legacy)
		}
	}
	// Non-vacuous: at the current epoch the per-domain cases are admitted
	// with the newer domain's completed_at, and the no-code-edge and
	// watermark-current runs stay out.
	got := queryLoaderGateRows(t, ctx, db, reachabilitystore.ListPendingCodeReachabilityInputsSQL, 100000, epoch, all)
	byName := map[string]time.Time{}
	for _, row := range got {
		byName[strings.TrimSuffix(strings.TrimPrefix(row.ScopeID, "scope-"), "-"+suffix)] = row.CompletedAt
	}
	for name, want := range map[string]*time.Time{
		"inheritance-only": at(2), "calls-newer": at(4), "inheritance-newer": at(5),
		"other-domain-newer": at(6), "watermark-older": at(8), "stale-epoch": at(11),
		"delta": at(16),
	} {
		if gotAt, ok := byName[name]; !ok || !gotAt.Equal(*want) {
			t.Errorf("run %s: completed_at %v (scheduled=%t), want %v", name, gotAt, ok, *want)
		}
	}
	for _, name := range []string{"no-code-edge", "watermark-equal", "watermark-newer", "inheritance-pending", "inheritance-item-missing"} {
		if _, ok := byName[name]; ok {
			t.Errorf("run %s scheduled, want it held back", name)
		}
	}
}

// assertLoaderGateRowsEqual fails unless got and want hold the same rows in
// the same order.
func assertLoaderGateRowsEqual(t *testing.T, label string, got, want []loaderGateRow) {
	t.Helper()
	if len(want) == 0 {
		t.Fatalf("%s: oracle returned no rows", label)
	}
	if len(got) != len(want) {
		t.Fatalf("%s: got %d rows, want %d\ngot  %+v\nwant %+v", label, len(got), len(want), got, want)
	}
	for i := range want {
		if got[i].ScopeID != want[i].ScopeID || got[i].SourceRunID != want[i].SourceRunID ||
			got[i].GenerationID != want[i].GenerationID || got[i].RepositoryID != want[i].RepositoryID ||
			!got[i].CompletedAt.Equal(want[i].CompletedAt) {
			t.Fatalf("%s row %d: got %+v want %+v", label, i, got[i], want[i])
		}
	}
}

// explainNode is the part of a PostgreSQL EXPLAIN (FORMAT JSON) plan node
// the #12926 plan proof reads.
type explainNode struct {
	NodeType      string        `json:"Node Type"`
	Relation      string        `json:"Relation Name"`
	Alias         string        `json:"Alias"`
	IndexName     string        `json:"Index Name"`
	ScanDirection string        `json:"Scan Direction"`
	PlanRows      float64       `json:"Plan Rows"`
	ActualRows    float64       `json:"Actual Rows"`
	ActualLoops   float64       `json:"Actual Loops"`
	SharedHit     float64       `json:"Shared Hit Blocks"`
	SharedRead    float64       `json:"Shared Read Blocks"`
	Plans         []explainNode `json:"Plans"`
}

// explainCandidate runs EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) of statement
// and returns every plan node, flattened, plus the execution time in ms.
func explainCandidate(t *testing.T, ctx context.Context, db *sql.DB, statement string, epoch int) ([]explainNode, float64) {
	t.Helper()
	var raw []byte
	if err := db.QueryRowContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+statement, 100, epoch).Scan(&raw); err != nil {
		t.Fatalf("explain candidates: %v", err)
	}
	var doc []struct {
		Plan          explainNode `json:"Plan"`
		ExecutionTime float64     `json:"Execution Time"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil || len(doc) != 1 {
		t.Fatalf("decode explain json (%d docs): %v\n%s", len(doc), err, raw)
	}
	var nodes []explainNode
	var walk func(n explainNode)
	walk = func(n explainNode) {
		nodes = append(nodes, n)
		for _, child := range n.Plans {
			walk(child)
		}
	}
	walk(doc[0].Plan)
	return nodes, doc[0].ExecutionTime
}

// latestProbeNodes keeps the scans of the per-run latest probe: the
// candidate's only reads of shared_projection_intents aliased intent*
// (the gate's pending probe is aliased pending).
func latestProbeNodes(nodes []explainNode) []explainNode {
	var probes []explainNode
	for _, n := range nodes {
		if n.Relation == "shared_projection_intents" && strings.HasPrefix(n.Alias, "intent") {
			probes = append(probes, n)
		}
	}
	return probes
}
