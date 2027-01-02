// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/contract/clock"

	"github.com/eshu-hq/eshu-sdk/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/reducer"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/generic"
)

func happySpec() helperSpec {
	return helperSpec{
		Nodes:    []reducer.NodeIntent{workloadNode("n1", "a"), workloadRetract("n2", "old"), namespacedNode("n3", "w")},
		Edges:    []reducer.EdgeIntent{dependsEdge("e1", "a", "b"), dependsRetract("e2", "c", "d")},
		Findings: []reducer.FindingIntent{staleFinding("f1", "a")},
	}
}

func TestHostRunCommitsInFixedOrderThroughARealSubprocess(t *testing.T) {
	rec := &recorder{}
	host := newTestHost(t, helperRunner(t, "emit", happySpec()), allGrants(), rec, nil)
	res, err := host.Run(context.Background(), testInput())
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"retract_edges", "retract_nodes", "write_nodes", "write_edges"}
	if got := rec.names(); !reflect.DeepEqual(got, want) {
		t.Fatalf("write order = %v, want %v", got, want)
	}
	if res.State != reducer.StateComplete || res.Admitted != 6 || res.Committed != 4 || res.Unrouted != 2 {
		t.Fatalf("result = %+v", res)
	}
	if rec.provs[0].EvidenceSource != "reducer/plugin/"+testProducer || rec.provs[0].ScopeID != "scope-1" {
		t.Fatalf("provenance = %+v", rec.provs[0])
	}
}

func TestHostRunIsIdempotentAcrossRetries(t *testing.T) {
	first, second := &recorder{}, &recorder{}
	spec := happySpec()
	for _, rec := range []*recorder{first, second} {
		host := newTestHost(t, helperRunner(t, "emit", spec), allGrants(), rec, nil)
		if _, err := host.Run(context.Background(), testInput()); err != nil {
			t.Fatal(err)
		}
	}
	if !reflect.DeepEqual(first.nodeRows, second.nodeRows) || !reflect.DeepEqual(first.names(), second.names()) {
		t.Fatalf("a retried claim wrote different rows: %v vs %v", first.nodeRows, second.nodeRows)
	}
}

func TestHostRunWriterFailureIsRetryableAndNeverSuccess(t *testing.T) {
	rec := &recorder{failOn: "write_nodes", failWith: errBoom}
	host := newTestHost(t, helperRunner(t, "emit", happySpec()), allGrants(), rec, nil)
	_, err := host.Run(context.Background(), testInput())
	if !errors.Is(err, ErrWrite) || !errors.Is(err, errBoom) || !isRetryable(err) {
		t.Fatalf("err = %v, want retryable ErrWrite wrapping the cause", err)
	}
}

func TestHostRunGrantMatrixAtActivationAndEmission(t *testing.T) {
	expired := liveGrant(reducercontract.ReducerSurfaceLabel, "Workload")
	expired.ExpiresAt = testNow.Add(-time.Hour)
	revoked := liveGrant(reducercontract.ReducerSurfaceLabel, "Workload")
	revoked.Revoked = true
	wrongDomain := liveGrant(reducercontract.ReducerSurfaceLabel, "Workload")
	wrongDomain.Domain = "other_domain"
	wrongScope := liveGrant(reducercontract.ReducerSurfaceLabel, "Workload")
	wrongScope.Scope = "account"
	edge := liveGrant(reducercontract.ReducerSurfaceEdgeType, "DEPENDS_ON")

	tests := []struct {
		name    string
		grants  GrantSource
		stage   Stage
		reason  reducercontract.GrantReason
		atBuild bool
	}{
		{"expired", staticGrants{grants: []reducercontract.ReducerGrant{expired, edge}}, StageActivation, reducercontract.GrantReasonExpired, true},
		{"revoked", staticGrants{grants: []reducercontract.ReducerGrant{revoked, edge}}, StageActivation, reducercontract.GrantReasonRevoked, true},
		{"missing", staticGrants{}, StageActivation, reducercontract.GrantReasonNoMatchingGrant, true},
		{"unreadable", staticGrants{err: errBoom}, StageActivation, reducercontract.GrantReasonGrantsUnreadable, true},
		{"wrong domain", staticGrants{grants: []reducercontract.ReducerGrant{wrongDomain, edge}}, StageActivation, reducercontract.GrantReasonDomainMismatch, false},
		{"wrong scope", staticGrants{grants: []reducercontract.ReducerGrant{wrongScope, edge}}, StageActivation, reducercontract.GrantReasonScopeMismatch, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := &recorder{}
			s := hostManifest()
			cfg := Config{
				Manifest: testManifest(testProducer, s.labels, s.edges, s.findings),
				Runner:   helperRunner(t, "emit", happySpec()), Grants: tt.grants, Nodes: rec, Edges: rec,
				Clock: clock.NowFunc(func() time.Time { return testNow }),
			}
			host, err := NewHost(cfg)
			if tt.atBuild {
				assertDecision(t, err, StageActivation, tt.reason)
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			_, err = host.Run(context.Background(), testInput())
			assertDecision(t, err, tt.stage, tt.reason)
			assertNoWrites(t, rec)
		})
	}
}

func TestHostEmissionGateRereadsGrantsAfterTheStream(t *testing.T) {
	rec := &recorder{}
	now := testNow
	grant := liveGrant(reducercontract.ReducerSurfaceLabel, "Workload")
	grant.ExpiresAt = testNow.Add(10 * time.Second)
	edge := liveGrant(reducercontract.ReducerSurfaceEdgeType, "DEPENDS_ON")
	s := hostManifest()
	runner := runnerFunc(func(ctx context.Context, req []byte, stdout, stderr io.Writer) error {
		// The plugin "takes" 30s: the grant lapses between activation and emission.
		now = now.Add(30 * time.Second)
		return helperRunner(t, "emit", happySpec()).Run(ctx, req, stdout, stderr)
	})
	host, err := NewHost(Config{
		Manifest: testManifest(testProducer, s.labels, s.edges, s.findings), Runner: runner,
		Grants: staticGrants{grants: []reducercontract.ReducerGrant{grant, edge}}, Nodes: rec, Edges: rec,
		Clock: clock.NowFunc(func() time.Time { return now }),
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = host.Run(context.Background(), testInput())
	assertDecision(t, err, StageEmission, reducercontract.GrantReasonExpired)
	assertNoWrites(t, rec)
}

func TestHostEmissionGateDeniesWhenTheGrantChangesDuringTheRun(t *testing.T) {
	revoked := liveGrant(reducercontract.ReducerSurfaceLabel, "Workload")
	revoked.Revoked = true
	edge := liveGrant(reducercontract.ReducerSurfaceEdgeType, "DEPENDS_ON")
	tests := []struct {
		name     string
		manifest testManifestSurfaces
		spec     helperSpec
		after    staticGrants
		reason   reducercontract.GrantReason
	}{
		{"revoked after launch", hostManifest(), happySpec(), staticGrants{grants: []reducercontract.ReducerGrant{revoked, edge}}, reducercontract.GrantReasonRevoked},
		{"store unreadable after launch", hostManifest(), happySpec(), staticGrants{err: errBoom}, reducercontract.GrantReasonGrantsUnreadable},
		{
			"store unreadable after launch, namespaced-only manifest",
			testManifestSurfaces{labels: []string{"dev_acme_widgets_Widget"}},
			helperSpec{Nodes: []reducer.NodeIntent{namespacedNode("n3", "w")}},
			staticGrants{err: errBoom},
			reducercontract.GrantReasonGrantsUnreadable,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := &recorder{}
			grants := &flippingGrants{staticGrants: allGrants()}
			runner := runnerFunc(func(ctx context.Context, req []byte, stdout, stderr io.Writer) error {
				grants.set(tt.after)
				return helperRunner(t, "emit", tt.spec).Run(ctx, req, stdout, stderr)
			})
			host, err := NewHost(Config{
				Manifest: testManifest(testProducer, tt.manifest.labels, tt.manifest.edges, tt.manifest.findings),
				Runner:   runner, Grants: grants, Nodes: rec, Edges: rec,
				Clock: clock.NowFunc(func() time.Time { return testNow }), MaxExecutionDuration: time.Hour,
			})
			if err != nil {
				t.Fatal(err)
			}
			_, err = host.Run(context.Background(), testInput())
			assertDecision(t, err, StageEmission, tt.reason)
			assertNoWrites(t, rec)
		})
	}
}

func TestHostRefusesBuiltinAndForeignClaims(t *testing.T) {
	rec := &recorder{}
	host := newTestHost(t, helperRunner(t, "emit", happySpec()), allGrants(), rec, nil)
	in := testInput()
	in.Claim.Domain = "workload_materialization"
	if _, err := host.Run(context.Background(), in); !errors.Is(err, ErrBuiltinDomain) {
		t.Fatalf("built-in domain: %v", err)
	}
	in = testInput()
	in.Claim.ComponentID = "dev.other.thing"
	if _, err := host.Run(context.Background(), in); !errors.Is(err, ErrConfig) {
		t.Fatalf("foreign component: %v", err)
	}
	assertNoWrites(t, rec)
}

func TestHostPluginReportedFailureCommitsNothing(t *testing.T) {
	for state, retry := range map[reducer.State]bool{reducer.StateRetryable: true, reducer.StateTerminal: false} {
		rec := &recorder{}
		host := newTestHost(t, helperRunner(t, "emit", helperSpec{State: state}), allGrants(), rec, nil)
		res, err := host.Run(context.Background(), testInput())
		var failed *PluginFailedError
		if !errors.As(err, &failed) || failed.State != state || isRetryable(err) != retry || res.State != state {
			t.Fatalf("state %s: err=%v res=%+v", state, err, res)
		}
		assertNoWrites(t, rec)
	}
}

func TestHostLaunchFailuresCommitNothing(t *testing.T) {
	tests := map[string]struct {
		runner Runner
		want   error
		tweak  func(*Config)
	}{
		"non-zero exit":     {helperRunner(t, "exit", nil), ErrLaunch, nil},
		"missing binary":    {ProcessRunner{Command: "/nonexistent/reducer-plugin"}, ErrLaunch, nil},
		"stdout flood":      {helperRunner(t, "flood", nil), ErrStdoutLimit, func(c *Config) { c.MaxStdoutBytes = 1 << 20 }},
		"execution timeout": {helperRunner(t, "sleep", nil), ErrExecutionTimeout, func(c *Config) { c.MaxExecutionDuration = 300 * time.Millisecond; c.Clock = clock.System() }},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			rec := &recorder{}
			host := newTestHost(t, tt.runner, allGrants(), rec, tt.tweak)
			in := testInput()
			if tt.tweak != nil {
				in.Claim.Deadline = time.Now().Add(time.Hour)
			}
			_, err := host.Run(context.Background(), in)
			if !errors.Is(err, tt.want) {
				t.Fatalf("err = %v, want %v", err, tt.want)
			}
			assertNoWrites(t, rec)
		})
	}
}

func TestHostLogsPluginStderrSizeButNeverItsText(t *testing.T) {
	var logs bytes.Buffer
	rec := &recorder{}
	host := newTestHost(t, helperRunner(t, "exit", nil), allGrants(), rec, func(c *Config) {
		c.Logger = slog.New(slog.NewTextHandler(&logs, nil))
	})
	if _, err := host.Run(context.Background(), testInput()); !errors.Is(err, ErrLaunch) {
		t.Fatalf("err = %v, want ErrLaunch", err)
	}
	out := logs.String()
	if !strings.Contains(out, "stderr_bytes=5") || !strings.Contains(out, "stderr_truncated=false") {
		t.Fatalf("stderr size not logged: %s", out)
	}
	if strings.Contains(out, "boom") {
		t.Fatalf("plugin stderr text reached the logs: %s", out)
	}
}

func TestHostReplaysTerminalTelemetryEvenWhenTheClaimFails(t *testing.T) {
	spec := helperSpec{
		// Two intents on one node: admission refuses the claim as a collision.
		Nodes: []reducer.NodeIntent{workloadNode("n1", "a"), workloadNode("n2", "a")},
		Telemetry: &reducer.Telemetry{Counters: []reducer.CounterDelta{
			{Name: "eshu_dp_reducer_plugin_test_total", Value: 2, Labels: map[string]string{"kind": "a"}},
		}},
	}
	meter, collect := testMeter(t)
	rec := &recorder{}
	host := newTestHost(t, helperRunner(t, "emit", spec), allGrants(), rec, func(c *Config) { c.Meter = meter })
	if _, err := host.Run(context.Background(), testInput()); !errors.Is(err, ErrIntentCollision) {
		t.Fatalf("err = %v, want ErrIntentCollision", err)
	}
	assertNoWrites(t, rec)
	got := collect()
	if sum(got["eshu_dp_reducer_plugin_test_total"]) != 2 {
		t.Fatalf("plugin telemetry was not replayed: %v", got)
	}
	if sum(got["eshu_dp_reducer_extension_runs_total"]) != 1 {
		t.Fatalf("runs counter = %v", got["eshu_dp_reducer_extension_runs_total"])
	}
	if series := got["eshu_dp_reducer_extension_runs_total"]; series["outcome=intent_collision"] != 1 {
		t.Fatalf("outcome series = %v", series)
	}
}

func sum(series map[string]float64) float64 {
	total := 0.0
	for _, v := range series {
		total += v
	}
	return total
}

func TestHostOperatorMetricsUseOnlyClosedLabels(t *testing.T) {
	meter, collect := testMeter(t)
	rec := &recorder{}
	host := newTestHost(t, helperRunner(t, "emit", happySpec()), allGrants(), rec, func(c *Config) { c.Meter = meter })
	if _, err := host.Run(context.Background(), testInput()); err != nil {
		t.Fatal(err)
	}
	got := collect()
	intents := got["eshu_dp_reducer_extension_intents_total"]
	wantSeries := map[string]float64{
		"intent_type=node_intent,outcome=committed":                       2,
		"intent_type=edge_intent,outcome=committed":                       2,
		"intent_type=node_intent,outcome=admitted_unrouted_namespaced":    1,
		"intent_type=finding_intent,outcome=admitted_unrouted_namespaced": 1,
	}
	if !reflect.DeepEqual(intents, wantSeries) {
		t.Fatalf("intent series = %v, want %v", intents, wantSeries)
	}
	for series := range got["eshu_dp_reducer_extension_grant_decisions_total"] {
		for _, banned := range []string{"Workload", testProducer, "DEPENDS_ON", "scope-1"} {
			if strings.Contains(series, banned) {
				t.Fatalf("metric label leaked %q: %s", banned, series)
			}
		}
	}
	if sum(got["eshu_dp_reducer_extension_grant_decisions_total"]) == 0 {
		t.Fatal("no grant decisions recorded")
	}
}

var _ = generic.TruthLevelDerived
