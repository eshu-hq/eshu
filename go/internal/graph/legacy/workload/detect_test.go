// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package workload

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// fakeGraph answers the detection reads from in-memory rows and records every
// statement so tests can assert on the bound parameters.
type fakeGraph struct {
	candidates    []map[string]any // id, name, repo_id
	edgeInst      []string
	propInst      []string
	edgeInstRows  []map[string]any // full rows overriding edgeInst when set
	propInstRows  []map[string]any // full rows overriding propInst when set
	twins         []map[string]any // id, repo_id
	instanceTwins []map[string]any // id, workload_id, repo_id
	rels          []map[string]any
	instRels      []map[string]any
	calls         []string
	failOn        string
}

func (g *fakeGraph) Run(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	g.calls = append(g.calls, cypher)
	for _, key := range []string{"ids", "twin_ids", "twin_instance_ids", "instance_ids"} {
		if v, ok := params[key]; ok {
			if list, isList := v.([]string); !isList || list == nil {
				return nil, fmt.Errorf("param %s must be a non-nil []string, got %T", key, v)
			}
		}
	}
	if g.failOn != "" && strings.Contains(cypher, g.failOn) {
		return nil, errors.New("boom")
	}
	switch cypher {
	case candidatePageCypher:
		after, _ := params["after"].(string)
		limit, _ := params["limit"].(int)
		var out []map[string]any
		for _, row := range g.candidates {
			if row["id"].(string) > after && len(out) < limit {
				out = append(out, row)
			}
		}
		return out, nil
	case candidatesByIDsCypher:
		ids := params["ids"].([]string)
		var out []map[string]any
		for _, row := range g.candidates {
			if slices.Contains(ids, row["id"].(string)) {
				out = append(out, row)
			}
		}
		return out, nil
	case instanceEdgeCypher:
		if len(g.edgeInstRows) > 0 {
			return filterByID(g.edgeInstRows, params["ids"].([]string)), nil
		}
		return idRows(g.edgeInst, params["ids"].([]string)), nil
	case instancePropertyCypher:
		if len(g.propInstRows) > 0 {
			return filterByID(g.propInstRows, params["ids"].([]string)), nil
		}
		return idRows(g.propInst, params["ids"].([]string)), nil
	case twinCypher:
		return filterByID(g.twins, params["twin_ids"].([]string)), nil
	case twinInstanceCypher:
		return filterByID(g.instanceTwins, params["twin_instance_ids"].([]string)), nil
	case instanceRelationshipsCypher:
		return filterByID(g.instRels, params["instance_ids"].([]string)), nil
	case relationshipsCypher:
		return filterByID(g.rels, params["ids"].([]string)), nil
	}
	return nil, fmt.Errorf("unexpected statement %q", cypher)
}

func filterByID(rows []map[string]any, asked []string) []map[string]any {
	var out []map[string]any
	for _, row := range rows {
		if slices.Contains(asked, row["id"].(string)) {
			out = append(out, row)
		}
	}
	return out
}

func idRows(have, asked []string) []map[string]any {
	var out []map[string]any
	for _, id := range have {
		if slices.Contains(asked, id) {
			out = append(out, map[string]any{"id": id})
		}
	}
	return out
}

func candRow(i int) map[string]any {
	name := fmt.Sprintf("svc%03d", i)
	return map[string]any{"id": "workload:" + name, "name": name, "repo_id": fmt.Sprintf("repository:r%03d", i)}
}

func twinRow(i int) map[string]any {
	name := fmt.Sprintf("svc%03d", i)
	repo := fmt.Sprintf("repository:r%03d", i)
	return map[string]any{"id": TwinID(repo, name), "repo_id": repo}
}

func definesRow(i int) map[string]any {
	c := candRow(i)
	return map[string]any{"id": c["id"], "type": "DEFINES", "outgoing": false, "other_id": c["repo_id"], "other_labels": []any{"Repository"}}
}

func TestDetectPagesTheWholeLabelAndEvaluatesEveryPage(t *testing.T) {
	g := &fakeGraph{}
	for i := 0; i < 25; i++ {
		g.candidates = append(g.candidates, candRow(i))
		g.twins = append(g.twins, twinRow(i))
		g.rels = append(g.rels, definesRow(i))
	}
	g.edgeInst = []string{"workload:svc003"}
	g.propInst = []string{"workload:svc004"}

	report, err := Detect(context.Background(), g, Options{PageSize: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Verdicts) != 25 || report.Truncated {
		t.Fatalf("verdicts=%d truncated=%v, want 25 and not truncated", len(report.Verdicts), report.Truncated)
	}
	if got := report.Eligible(); got != 23 {
		t.Fatalf("eligible = %d, want 23 (two blocked by instances)", got)
	}
	if got := report.WithScopedTwin(); got != 23 {
		t.Fatalf("WithScopedTwin = %d, want 23", got)
	}
}

func TestDetectTruncatesAtTheExaminedCap(t *testing.T) {
	g := &fakeGraph{}
	for i := 0; i < 25; i++ {
		g.candidates = append(g.candidates, candRow(i))
	}
	report, err := Detect(context.Background(), g, Options{PageSize: 10, MaxExamined: 15})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Verdicts) != 15 || !report.Truncated {
		t.Fatalf("verdicts=%d truncated=%v, want 15 and truncated", len(report.Verdicts), report.Truncated)
	}
}

func TestDetectStopsAtMaxEligibleButKeepsBlockedOnes(t *testing.T) {
	g := &fakeGraph{}
	for i := 0; i < 30; i++ {
		g.candidates = append(g.candidates, candRow(i))
		if i >= 12 { // the first twelve have no twin and block ahead of the eligible ones
			g.twins = append(g.twins, twinRow(i))
			g.rels = append(g.rels, definesRow(i))
		}
	}
	report, err := Detect(context.Background(), g, Options{PageSize: 10, MaxEligible: 5})
	if err != nil {
		t.Fatal(err)
	}
	if got := report.Eligible(); got < 5 {
		t.Fatalf("eligible = %d, want at least 5 past the twelve blocked head nodes", got)
	}
	if !report.Truncated {
		t.Fatal("more candidates remain: want truncated")
	}
	blocked := 0
	for _, v := range report.Verdicts {
		if !v.Eligible {
			blocked++
		}
	}
	if blocked != 12 {
		t.Fatalf("blocked verdicts listed = %d, want the twelve blocked head nodes kept", blocked)
	}
}

func TestDetectByIDsOnlyEvaluatesNamedNodesAndIgnoresShapeMismatch(t *testing.T) {
	g := &fakeGraph{}
	for i := 0; i < 5; i++ {
		g.candidates = append(g.candidates, candRow(i))
		g.twins = append(g.twins, twinRow(i))
		g.rels = append(g.rels, definesRow(i))
	}
	// A row whose id is not the exact handle shape must never become a candidate.
	g.candidates = append(g.candidates, map[string]any{"id": "workload:repository:r:svc", "name": "svc", "repo_id": "repository:r"})
	report, err := Detect(context.Background(), g, Options{IDs: []string{"workload:svc002", "workload:svc002", "workload:repository:r:svc"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Verdicts) != 1 || report.Verdicts[0].ID != "workload:svc002" || !report.Verdicts[0].Eligible {
		t.Fatalf("verdicts = %+v, want exactly the eligible svc002", report.Verdicts)
	}
}

func TestDetectBindsNonNilListsEvenWhenNothingMatches(t *testing.T) {
	g := &fakeGraph{}
	g.candidates = append(g.candidates, map[string]any{"id": "workload:x", "name": "x", "repo_id": ""})
	// fakeGraph rejects nil/null parameters, so a clean run proves every list
	// is bound non-nil even for a candidate with no twin id.
	report, err := Detect(context.Background(), g, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Verdicts) != 1 || report.Verdicts[0].BlockedReason != BlockedNoTwin {
		t.Fatalf("verdicts = %+v, want one no_twin", report.Verdicts)
	}
	for _, call := range g.calls {
		if call == twinCypher {
			t.Fatal("twin read must be skipped when no candidate can have a twin id")
		}
	}
}

func TestDetectEmptyGraphIsCleanAndErrorsPropagate(t *testing.T) {
	report, err := Detect(context.Background(), &fakeGraph{}, Options{})
	if err != nil || len(report.Verdicts) != 0 || report.Truncated {
		t.Fatalf("clean graph: report=%+v err=%v", report, err)
	}
	g := &fakeGraph{candidates: []map[string]any{candRow(1)}, failOn: "INSTANCE_OF"}
	if _, err := Detect(context.Background(), g, Options{}); err == nil {
		t.Fatal("want the instance-edge read failure to propagate")
	}
	if _, err := Detect(context.Background(), nil, Options{}); err == nil {
		t.Fatal("want an error for a nil reader")
	}
}

func instRow(wID, name, repo, env, workloadID string, hasGen bool) map[string]any {
	return map[string]any{
		"id":                      wID,
		"instance_id":             "workload-instance:" + name + ":" + env,
		"instance_name":           name,
		"instance_repo_id":        repo,
		"instance_environment":    env,
		"instance_workload_id":    workloadID,
		"instance_has_generation": hasGen,
	}
}

func TestDetectSkipsInstanceTwinAndRelQueriesWhenUnneeded(t *testing.T) {
	t.Run("stub rows with empty instance_id fail closed and skip new queries", func(t *testing.T) {
		g := &fakeGraph{
			candidates: []map[string]any{candRow(1)},
			edgeInst:   []string{"workload:svc001"},
			twins:      []map[string]any{twinRow(1)},
			rels:       []map[string]any{definesRow(1)},
		}
		report, err := Detect(context.Background(), g, Options{})
		if err != nil {
			t.Fatal(err)
		}
		if len(report.Verdicts) != 1 || report.Verdicts[0].BlockedReason != BlockedHasInstances {
			t.Fatalf("verdicts = %+v, want blocked has_instances", report.Verdicts)
		}
		for _, call := range g.calls {
			if call == twinInstanceCypher || call == instanceRelationshipsCypher {
				t.Fatalf("must skip instance twin/relationship queries for stub rows, saw %q", call)
			}
		}
	})

	t.Run("concrete instance on candidate without twin skips new queries", func(t *testing.T) {
		g := &fakeGraph{
			candidates:   []map[string]any{candRow(1)},
			edgeInstRows: []map[string]any{instRow("workload:svc001", "svc001", "repository:r001", "prod", "workload:svc001", false)},
		}
		report, err := Detect(context.Background(), g, Options{})
		if err != nil {
			t.Fatal(err)
		}
		if len(report.Verdicts) != 1 || report.Verdicts[0].BlockedReason != BlockedHasInstances {
			t.Fatalf("verdicts = %+v, want blocked has_instances", report.Verdicts)
		}
		for _, call := range g.calls {
			if call == twinInstanceCypher || call == instanceRelationshipsCypher {
				t.Fatalf("must skip instance twin/relationship queries without scoped workload twin, saw %q", call)
			}
		}
	})
}

func TestDetectEvaluatesSupersededAndBlockedLegacyInstances(t *testing.T) {
	// svc001: eligible via superseded multi-instance (edge + prop dedup + prop-only).
	// svc002: blocked by missing canonical instance twin.
	// svc003: blocked by unsafe instance relationship (USES -> CloudResource).
	g := &fakeGraph{
		candidates: []map[string]any{candRow(1), candRow(2), candRow(3)},
		twins:      []map[string]any{twinRow(1), twinRow(2), twinRow(3)},
		edgeInstRows: []map[string]any{
			instRow("workload:svc001", "svc001", "repository:r001", "prod", "workload:svc001", false),
			instRow("workload:svc002", "svc002", "repository:r002", "prod", "workload:svc002", false),
			instRow("workload:svc003", "svc003", "repository:r003", "prod", "workload:svc003", false),
		},
		propInstRows: []map[string]any{
			instRow("workload:svc001", "svc001", "repository:r001", "prod", "workload:svc001", false),
			instRow("workload:svc001", "svc001", "repository:r001", "staging", "workload:svc001", false),
		},
		instanceTwins: []map[string]any{
			{"id": TwinInstanceID("repository:r001", "svc001", "prod"), "workload_id": TwinID("repository:r001", "svc001"), "repo_id": "repository:r001"},
			{"id": TwinInstanceID("repository:r001", "svc001", "staging"), "workload_id": TwinID("repository:r001", "svc001"), "repo_id": "repository:r001"},
			{"id": TwinInstanceID("repository:r003", "svc003", "prod"), "workload_id": TwinID("repository:r003", "svc003"), "repo_id": "repository:r003"},
		},
		rels: []map[string]any{
			definesRow(1),
			{"id": "workload:svc001", "type": "INSTANCE_OF", "outgoing": false, "other_id": "workload-instance:svc001:prod", "other_labels": []any{"WorkloadInstance"}},
			definesRow(2),
			{"id": "workload:svc002", "type": "INSTANCE_OF", "outgoing": false, "other_id": "workload-instance:svc002:prod", "other_labels": []any{"WorkloadInstance"}},
			definesRow(3),
			{"id": "workload:svc003", "type": "INSTANCE_OF", "outgoing": false, "other_id": "workload-instance:svc003:prod", "other_labels": []any{"WorkloadInstance"}},
		},
		instRels: []map[string]any{
			{"id": "workload-instance:svc001:prod", "type": "INSTANCE_OF", "outgoing": true, "other_id": "workload:svc001", "other_labels": []any{"Workload"}},
			{"id": "workload-instance:svc001:prod", "type": "DEPLOYMENT_SOURCE", "outgoing": true, "other_id": "repository:r001", "other_labels": []any{"Repository"}},
			{"id": "workload-instance:svc001:prod", "type": "RUNS_ON", "outgoing": true, "other_id": "platform:eks", "other_labels": []any{"Platform"}},
			{"id": "workload-instance:svc003:prod", "type": "INSTANCE_OF", "outgoing": true, "other_id": "workload:svc003", "other_labels": []any{"Workload"}},
			{"id": "workload-instance:svc003:prod", "type": "USES", "outgoing": true, "other_id": "cloud:db", "other_labels": []any{"CloudResource"}},
		},
	}

	report, err := Detect(context.Background(), g, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Verdicts) != 3 {
		t.Fatalf("verdicts = %d, want 3", len(report.Verdicts))
	}
	if !report.Verdicts[0].Eligible || report.Verdicts[0].BlockedReason != BlockedNone {
		t.Fatalf("svc001 = %+v, want eligible", report.Verdicts[0])
	}
	if report.Verdicts[1].Eligible || report.Verdicts[1].BlockedReason != BlockedHasInstances {
		t.Fatalf("svc002 = %+v, want blocked has_instances", report.Verdicts[1])
	}
	if report.Verdicts[2].Eligible || report.Verdicts[2].BlockedReason != BlockedHasInstances {
		t.Fatalf("svc003 = %+v, want blocked has_instances", report.Verdicts[2])
	}
	if got := report.WithScopedTwin(); got != 1 {
		t.Fatalf("WithScopedTwin() = %d, want 1", got)
	}
	if !slices.Contains(g.calls, twinInstanceCypher) || !slices.Contains(g.calls, instanceRelationshipsCypher) {
		t.Fatalf("expected both twinInstanceCypher and instanceRelationshipsCypher to run, calls=%d", len(g.calls))
	}
}
