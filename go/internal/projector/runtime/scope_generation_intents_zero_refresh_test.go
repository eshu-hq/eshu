// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runtime

import (
	"bytes"
	"context"
	"log/slog"
	"reflect"
	"strings"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/facts"
	factsincident "github.com/eshu-hq/eshu/go/internal/facts/incident"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// zeroRefreshIntentKey is the identity a zero-refresh parity case asserts:
// one (domain, entity key, fact id, zero-refresh marker) per emitted intent.
type zeroRefreshIntentKey struct {
	Domain      reducercontract.Domain
	EntityKey   string
	FactID      string
	ZeroRefresh bool
}

// zeroRefreshIntentKeys keeps only the two #12436 lanes so unrelated
// builders (for example observability coverage materialization) do not make
// the parity cases brittle.
func zeroRefreshIntentKeys(intents []ReducerIntent) []zeroRefreshIntentKey {
	keys := make([]zeroRefreshIntentKey, 0, len(intents))
	for _, intent := range intents {
		if intent.Domain != reducercontract.DomainObservabilityCoverageCorrelation &&
			intent.Domain != reducercontract.DomainIncidentRoutingMaterialization {
			continue
		}
		keys = append(keys, zeroRefreshIntentKey{
			Domain:      intent.Domain,
			EntityKey:   intent.EntityKey,
			FactID:      intent.FactID,
			ZeroRefresh: reducercontract.IsZeroRefresh(intent.Payload),
		})
	}
	return keys
}

// TestAppendScopeGenerationReducerIntentsZeroRefreshParity is R2: the
// scope-generation fan-out emits the #12436 zero-refresh intent for exactly
// the eligible empty-lane generations, and the fact-triggered intent (never
// both) when lane facts are present.
func TestAppendScopeGenerationReducerIntentsZeroRefreshParity(t *testing.T) {
	t.Parallel()

	observedAt := time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC)
	scopeFor := func(id string, kind scope.CollectorKind, prior bool) scope.IngestionScope {
		return scope.IngestionScope{ScopeID: id, SourceSystem: string(kind), CollectorKind: kind, PreviousGenerationExists: prior}
	}
	generationFor := func(id string, delta bool) scope.ScopeGeneration {
		return scope.ScopeGeneration{ScopeID: id, GenerationID: "gen-2", ObservedAt: observedAt, IsDelta: delta}
	}
	obsKey := func(id string, factID string, zero bool) zeroRefreshIntentKey {
		return zeroRefreshIntentKey{Domain: reducercontract.DomainObservabilityCoverageCorrelation, EntityKey: "observability_coverage_correlation:" + id, FactID: factID, ZeroRefresh: zero}
	}
	routingKey := func(id string, factID string, zero bool) zeroRefreshIntentKey {
		return zeroRefreshIntentKey{Domain: reducercontract.DomainIncidentRoutingMaterialization, EntityKey: "incident_routing_materialization:" + id, FactID: factID, ZeroRefresh: zero}
	}
	dashboard := func(id string) facts.Envelope {
		version, _ := facts.ObservabilitySchemaVersion(facts.ObservabilityDeclaredDashboardFactKind)
		return facts.Envelope{FactID: "dash-1", ScopeID: id, GenerationID: "gen-2", FactKind: facts.ObservabilityDeclaredDashboardFactKind, SchemaVersion: version, CollectorKind: "git", SourceRef: facts.Ref{SourceSystem: "git"}, Payload: map[string]any{"provider": "grafana"}}
	}
	sourceInstance := func(id string) facts.Envelope {
		version, _ := facts.ObservabilitySchemaVersion(facts.ObservabilitySourceInstanceFactKind)
		return facts.Envelope{FactID: "si-1", ScopeID: id, GenerationID: "gen-2", FactKind: facts.ObservabilitySourceInstanceFactKind, SchemaVersion: version, CollectorKind: "grafana", Payload: map[string]any{}}
	}
	incidentRecord := func(id string) facts.Envelope {
		return facts.Envelope{FactID: "inc-1", ScopeID: id, GenerationID: "gen-2", FactKind: factsincident.IncidentRecordFactKind, CollectorKind: "pagerduty", SourceRef: facts.Ref{SourceSystem: "pagerduty"}, Payload: map[string]any{"provider": "pagerduty"}}
	}
	deltaRepo := func(id string) facts.Envelope {
		return facts.Envelope{FactID: "repo-1", ScopeID: id, GenerationID: "gen-2", FactKind: "repository", Payload: map[string]any{"delta_generation": true, "path": "/r"}}
	}

	cases := []struct {
		name       string
		scope      scope.IngestionScope
		generation scope.ScopeGeneration
		facts      func(id string) []facts.Envelope
		want       []zeroRefreshIntentKey
	}{
		{name: "git empty", scope: scopeFor("git-empty", scope.CollectorGit, true), generation: generationFor("git-empty", false), want: []zeroRefreshIntentKey{obsKey("git-empty", "", true)}},
		{name: "git with dashboard", scope: scopeFor("git-dash", scope.CollectorGit, true), generation: generationFor("git-dash", false), facts: func(id string) []facts.Envelope { return []facts.Envelope{dashboard(id)} }, want: []zeroRefreshIntentKey{obsKey("git-dash", "dash-1", false)}},
		{name: "pagerduty empty", scope: scopeFor("pd-empty", scope.CollectorPagerDuty, true), generation: generationFor("pd-empty", false), want: []zeroRefreshIntentKey{routingKey("pd-empty", "", true)}},
		{name: "pagerduty with incident", scope: scopeFor("pd-inc", scope.CollectorPagerDuty, true), generation: generationFor("pd-inc", false), facts: func(id string) []facts.Envelope { return []facts.Envelope{incidentRecord(id)} }, want: []zeroRefreshIntentKey{routingKey("pd-inc", "inc-1", false)}},
		{name: "tfstate empty", scope: scopeFor("tf-empty", scope.CollectorTerraformState, true), generation: generationFor("tf-empty", false), want: []zeroRefreshIntentKey{routingKey("tf-empty", "", true)}},
		{name: "git delta empty (IsDelta)", scope: scopeFor("git-delta", scope.CollectorGit, true), generation: generationFor("git-delta", true), want: nil},
		{name: "git delta empty (repository fact)", scope: scopeFor("git-delta-fact", scope.CollectorGit, true), generation: generationFor("git-delta-fact", false), facts: func(id string) []facts.Envelope { return []facts.Envelope{deltaRepo(id)} }, want: nil},
		{name: "first generation empty", scope: scopeFor("git-first", scope.CollectorGit, false), generation: generationFor("git-first", false), want: nil},
		{name: "grafana source_instance only", scope: scopeFor("graf-si", scope.CollectorGrafana, true), generation: generationFor("graf-si", false), facts: func(id string) []facts.Envelope { return []facts.Envelope{sourceInstance(id)} }, want: nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var input []facts.Envelope
			if tc.facts != nil {
				input = tc.facts(tc.scope.ScopeID)
			}
			got := zeroRefreshIntentKeys(appendScopeGenerationReducerIntents(nil, tc.scope, tc.generation, input))
			if len(got) == 0 && len(tc.want) == 0 {
				return
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("intents = %#v\nwant %#v", got, tc.want)
			}
		})
	}
}

// TestBuildProjectionZeroRefreshDeterministic is R3: projecting the same
// zero-refresh generation twice yields an identical sorted intent slice, so
// the reducer work_item_id (scope, generation, domain, entity key) is stable
// across projector retries.
func TestBuildProjectionZeroRefreshDeterministic(t *testing.T) {
	t.Parallel()

	scopeValue := scope.IngestionScope{
		ScopeID: "pagerduty:account:zero", SourceSystem: "pagerduty",
		ScopeKind: scope.ScopeKind("incident_provider"), CollectorKind: scope.CollectorPagerDuty,
		PartitionKey: "pagerduty:account:zero", PreviousGenerationExists: true,
	}
	generation := scope.ScopeGeneration{
		ScopeID: scopeValue.ScopeID, GenerationID: "gen-2",
		ObservedAt: time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC),
		IngestedAt: time.Date(2026, time.December, 1, 12, 0, 1, 0, time.UTC),
		Status:     scope.GenerationStatusPending, TriggerKind: scope.TriggerKindSnapshot,
	}
	first, err := buildProjection(scopeValue, generation, nil)
	if err != nil {
		t.Fatalf("buildProjection() error = %v", err)
	}
	second, err := buildProjection(scopeValue, generation, nil)
	if err != nil {
		t.Fatalf("buildProjection() second error = %v", err)
	}
	if !reflect.DeepEqual(first.reducerIntents, second.reducerIntents) {
		t.Fatalf("reducer intents differ across projections:\n%#v\n%#v", first.reducerIntents, second.reducerIntents)
	}
	want := []zeroRefreshIntentKey{{
		Domain: reducercontract.DomainIncidentRoutingMaterialization, EntityKey: "incident_routing_materialization:pagerduty:account:zero",
		FactID: "", ZeroRefresh: true,
	}}
	if got := zeroRefreshIntentKeys(first.reducerIntents); !reflect.DeepEqual(got, want) {
		t.Fatalf("reducer intents = %#v, want %#v", got, want)
	}
}

// TestProjectRecordsZeroRefreshEmitted proves Runtime.Project counts each
// enqueued zero-refresh intent on eshu_dp_read_model_zero_refresh_total
// {lane, outcome="emitted"} and logs zero_refresh_intent_count on the
// build_projection stage.
func TestProjectRecordsZeroRefreshEmitted(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	instruments, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	var logs bytes.Buffer
	intents := &recordingIntentWriter{result: IntentResult{Count: 1}}
	rt := Runtime{
		CanonicalWriter: &recordingCanonicalWriter{},
		ContentWriter:   &recordingContentWriter{},
		IntentWriter:    intents,
		Instruments:     instruments,
		Logger:          slog.New(slog.NewJSONHandler(&logs, nil)),
	}
	scopeValue := scope.IngestionScope{
		ScopeID: "pagerduty:account:zero", SourceSystem: "pagerduty",
		ScopeKind: scope.ScopeKind("incident_provider"), CollectorKind: scope.CollectorPagerDuty,
		PartitionKey: "pagerduty:account:zero", PreviousGenerationExists: true,
	}
	generation := scope.ScopeGeneration{
		ScopeID: scopeValue.ScopeID, GenerationID: "gen-2",
		ObservedAt: time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC),
		IngestedAt: time.Date(2026, time.December, 1, 12, 0, 1, 0, time.UTC),
		Status:     scope.GenerationStatusPending, TriggerKind: scope.TriggerKindSnapshot,
	}
	if _, err := rt.Project(context.Background(), scopeValue, generation, nil); err != nil {
		t.Fatalf("Project() error = %v", err)
	}
	if len(intents.calls) != 1 || len(intents.calls[0]) != 1 || !reducercontract.IsZeroRefresh(intents.calls[0][0].Payload) {
		t.Fatalf("enqueued = %#v, want one zero-refresh intent", intents.calls)
	}
	if !strings.Contains(logs.String(), `"zero_refresh_intent_count":1`) {
		t.Fatalf("build_projection log missing zero_refresh_intent_count=1: %s", logs.String())
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	for _, scopeMetrics := range rm.ScopeMetrics {
		for _, m := range scopeMetrics.Metrics {
			if m.Name != "eshu_dp_read_model_zero_refresh_total" {
				continue
			}
			sum := m.Data.(metricdata.Sum[int64])
			if len(sum.DataPoints) != 1 {
				t.Fatalf("points = %#v, want 1", sum.DataPoints)
			}
			lane, _ := sum.DataPoints[0].Attributes.Value("lane")
			outcome, _ := sum.DataPoints[0].Attributes.Value("outcome")
			if sum.DataPoints[0].Value != 1 || lane.AsString() != telemetry.ReadModelZeroRefreshLanePagerDuty || outcome.AsString() != telemetry.ReadModelZeroRefreshOutcomeEmitted {
				t.Fatalf("point = %#v, want 1 pagerduty/emitted", sum.DataPoints[0])
			}
			return
		}
	}
	t.Fatal("eshu_dp_read_model_zero_refresh_total not recorded")
}
