// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backfill

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"reflect"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	payloadstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/payload"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/testutil/logging"
)

func newTestArgoCDInstruments(t *testing.T) (*telemetry.Instruments, *metric.ManualReader) {
	t.Helper()
	reader := metric.NewManualReader()
	provider := metric.NewMeterProvider(metric.WithReader(reader))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
	inst, err := telemetry.NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	return inst, reader
}

func attrsMatch(set attribute.Set, want map[string]string) bool {
	for k, v := range want {
		val, exists := set.Value(attribute.Key(k))
		if !exists || val.AsString() != v {
			return false
		}
	}
	return true
}

func collectMetricData(t *testing.T, reader *metric.ManualReader, metricName string) []metricdata.Aggregation {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect metrics: %v", err)
	}
	var out []metricdata.Aggregation
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name == metricName {
				out = append(out, m.Data)
			}
		}
	}
	return out
}

func sumCounterByAttrs(t *testing.T, reader *metric.ManualReader, metricName string, wantAttrs map[string]string) int64 {
	t.Helper()
	var total int64
	for _, data := range collectMetricData(t, reader, metricName) {
		if sum, ok := data.(metricdata.Sum[int64]); ok {
			for _, dp := range sum.DataPoints {
				if attrsMatch(dp.Attributes, wantAttrs) {
					total += dp.Value
				}
			}
		}
	}
	return total
}

func countHistogramByAttrs(t *testing.T, reader *metric.ManualReader, metricName string, wantAttrs map[string]string) uint64 {
	t.Helper()
	var total uint64
	for _, data := range collectMetricData(t, reader, metricName) {
		if hist, ok := data.(metricdata.Histogram[float64]); ok {
			for _, dp := range hist.DataPoints {
				if attrsMatch(dp.Attributes, wantAttrs) {
					total += dp.Count
				}
			}
		}
	}
	return total
}

func TestArgoCDManifestScopeObserverClassifiesFactsAccurately(t *testing.T) {
	t.Parallel()

	type customPayloadStruct struct {
		APIVersion string `json:"apiVersion"`
	}

	t.Run("detects_signals_config_paths_and_matches_sql_json_text_parity", func(t *testing.T) {
		cases := []struct {
			name        string
			env         facts.Envelope
			wantBearing bool
			wantConfig  bool
			wantPaths   []string
		}{
			{
				name:        "argoproj_io_mixed_case_in_content",
				env:         facts.Envelope{FactKind: "content", Payload: map[string]any{"content_path": "gitops/appset.YAML", "content_body": "apiVersion: ArgoProj.IO/v1alpha1\nkind: ApplicationSet"}},
				wantBearing: true, wantConfig: true, wantPaths: []string{"gitops/appset.YAML"},
			},
			{
				name:        "argoproj_io_in_map_key_and_nested_containers",
				env:         facts.Envelope{FactKind: "content", Payload: map[string]any{"metadata": map[string]any{"ArgoProj.io/tracking-id": "app-1"}}},
				wantBearing: true, wantConfig: false,
			},
			{
				name:        "argoproj_io_in_typed_slices_maps_raw_json_and_struct",
				env:         facts.Envelope{FactKind: "content", Payload: map[string]any{"tags": []string{"k8s", "https://ARGOPROJ.IO/docs"}}},
				wantBearing: true, wantConfig: false,
			},
			{
				name:        "argoproj_io_in_map_string_string",
				env:         facts.Envelope{FactKind: "content", Payload: map[string]any{"labels": map[string]string{"owner": "argoproj.io"}}},
				wantBearing: true, wantConfig: false,
			},
			{
				name:        "argoproj_io_in_json_raw_message",
				env:         facts.Envelope{FactKind: "content", Payload: map[string]any{"raw": json.RawMessage(`{"group":"argoproj.io"}`)}},
				wantBearing: true, wantConfig: false,
			},
			{
				name:        "argoproj_io_in_custom_struct_fallback",
				env:         facts.Envelope{FactKind: "content", Payload: map[string]any{"custom": customPayloadStruct{APIVersion: "argoproj.io/v1alpha1"}}},
				wantBearing: true, wantConfig: false,
			},
			{
				name:        "near_matches_and_bytes_base64_do_not_match",
				env:         facts.Envelope{FactKind: "content", Payload: map[string]any{"a": "argoproj.in", "b": "argoproj", "c": ".io", "d": "argoproj\\.io", "raw_bytes": []byte("argoproj.io"), "n": 42, "ok": true}},
				wantBearing: false, wantConfig: false,
			},
			{
				name:        "parsed_file_data_applicationsets_non_empty",
				env:         facts.Envelope{FactKind: "file", Payload: map[string]any{"relative_path": "deploy/appset.yml", "parsed_file_data": map[string]any{"argocd_applicationsets": []any{map[string]any{"name": "a"}}, "argocd_applications": []any{}}}},
				wantBearing: true, wantConfig: true, wantPaths: []string{"deploy/appset.yml"},
			},
			{
				name:        "parsed_file_data_applications_non_empty",
				env:         facts.Envelope{FactKind: "file", Payload: map[string]any{"relative_path": "deploy/app.json", "parsed_file_data": map[string]any{"argocd_applicationsets": nil, "argocd_applications": []any{map[string]any{"name": "b"}}}}},
				wantBearing: true, wantConfig: true, wantPaths: []string{"deploy/app.json"},
			},
			{
				name:        "artifact_type_argocd_case_insensitive",
				env:         facts.Envelope{FactKind: "content", Payload: map[string]any{"artifact_type": "ArgoCD", "content_path": "plain.txt"}},
				wantBearing: true, wantConfig: false,
			},
			{
				name:        "gcp_cloud_relationship_argoproj_signal",
				env:         facts.Envelope{FactKind: "gcp_cloud_relationship", Payload: map[string]any{"target_full_resource_name": "argoproj.io/app", "content_path": "ignored.yaml"}},
				wantBearing: true, wantConfig: false,
			},
			{
				name:        "empty_arrays_and_scalars_never_flag_bearing",
				env:         facts.Envelope{FactKind: "file", Payload: map[string]any{"relative_path": "src/main.go", "parsed_file_data": map[string]any{"argocd_applications": []any{}, "argocd_applicationsets": "scalar"}}},
				wantBearing: false, wantConfig: false,
			},
			{
				name:        "content_path_empty_string_wins_over_relative_path_coalesce",
				env:         facts.Envelope{FactKind: "content", Payload: map[string]any{"content_path": "", "relative_path": "fallback.yaml"}},
				wantBearing: false, wantConfig: false,
			},
			{
				name:        "tombstone_matching_signal_matches_legacy_sql_parity",
				env:         facts.Envelope{FactKind: "content", IsTombstone: true, Payload: map[string]any{"content_path": "deleted/config.yaml", "content": "argoproj.io/v1alpha1"}},
				wantBearing: true, wantConfig: true, wantPaths: []string{"deleted/config.yaml"},
			},
			{
				name:        "ineligible_fact_kind_ignored",
				env:         facts.Envelope{FactKind: "content_entity", Payload: map[string]any{"content_path": "config.yaml", "content": "argoproj.io/v1alpha1"}},
				wantBearing: false, wantConfig: false,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				obs := NewArgoCDManifestScopeObserver()
				if err := obs.Observe([]facts.Envelope{tc.env}); err != nil {
					t.Fatalf("Observe: %v", err)
				}
				entry := obs.Entry("scope-1", "gen-1")
				if entry.HasArgoCDManifest != tc.wantBearing {
					t.Fatalf("HasArgoCDManifest = %v, want %v", entry.HasArgoCDManifest, tc.wantBearing)
				}
				if entry.HasGeneratorConfig != tc.wantConfig {
					t.Fatalf("HasGeneratorConfig = %v, want %v", entry.HasGeneratorConfig, tc.wantConfig)
				}
				if !reflect.DeepEqual(entry.GeneratorConfigPaths, tc.wantPaths) {
					t.Fatalf("GeneratorConfigPaths = %v, want %v", entry.GeneratorConfigPaths, tc.wantPaths)
				}
				// Cross-check direct walker against marshaled JSON lower(payload::text).
				if isArgoCDBearingFactKind(tc.env.FactKind) && tc.env.Payload != nil {
					gotWalk, err := mapContainsArgoProjIO(tc.env.Payload)
					if err != nil {
						t.Fatalf("mapContainsArgoProjIO: %v", err)
					}
					raw, err := payloadstore.MarshalPayload(tc.env.Payload)
					if err != nil {
						t.Fatalf("MarshalPayload: %v", err)
					}
					wantSQL := strings.Contains(strings.ToLower(string(raw)), "argoproj.io")
					if gotWalk != wantSQL {
						t.Fatalf("direct walker=%v != SQL lower(payload::text)=%v for payload %s", gotWalk, wantSQL, string(raw))
					}
				}
			})
		}
	})

	t.Run("caps_generator_config_paths_compactly_while_preserving_boolean", func(t *testing.T) {
		obs := NewArgoCDManifestScopeObserver()
		envelopes := make([]facts.Envelope, 0, 100)
		for i := 0; i < 100; i++ {
			envelopes = append(envelopes, facts.Envelope{
				FactKind: "file",
				Payload:  map[string]any{"relative_path": fmt.Sprintf("apps/svc-%03d/config.yaml", i)},
			})
		}
		if err := obs.Observe(envelopes); err != nil {
			t.Fatalf("Observe: %v", err)
		}
		entry := obs.Entry("scope-1", "gen-1")
		if !entry.HasGeneratorConfig || len(entry.GeneratorConfigPaths) != MaxArgoCDGeneratorConfigPaths {
			t.Fatalf("entry = (%v, len=%d), want (true, %d)", entry.HasGeneratorConfig, len(entry.GeneratorConfigPaths), MaxArgoCDGeneratorConfigPaths)
		}
	})
}

type argoCDIndexProbeStub struct {
	indexRows       [][]any
	legacyRows      [][]any
	parityRows      [][]any
	sampleRows      [][]any
	cfgPageRows     [][]any
	cfgCountRows    [][]any
	backfillResults []int64
	indexQueries    int
	legacyQueries   int
	parityQueries   int
	cfgCountQueries int
	backfillCalls   int
}

func (s *argoCDIndexProbeStub) ExecContext(_ context.Context, query string, _ ...any) (sql.Result, error) {
	if query == BackfillArgoCDManifestScopeIndexBatchQuery {
		var affected int64
		if s.backfillCalls < len(s.backfillResults) {
			affected = s.backfillResults[s.backfillCalls]
		}
		s.backfillCalls++
		return stubRowsAffected(affected), nil
	}
	return nil, fmt.Errorf("unexpected exec: %s", firstLine(query))
}

type stubRowsAffected int64

func (r stubRowsAffected) LastInsertId() (int64, error) { return 0, nil }
func (r stubRowsAffected) RowsAffected() (int64, error) { return int64(r), nil }

func (s *argoCDIndexProbeStub) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	switch query {
	case LookupArgoCDManifestScopeIndexQuery:
		s.indexQueries++
		return &queueFakeRows{rows: s.indexRows}, nil
	case ListArgoCDBearingPartitionsQuery:
		s.legacyQueries++
		return &queueFakeRows{rows: s.legacyRows}, nil
	case CountActiveUnindexedArgoCDPartitionsQuery:
		return &queueFakeRows{rows: [][]any{{int64(0)}}}, nil
	case ListArgoCDBearingPartitionsParityOracleQuery:
		s.parityQueries++
		return &queueFakeRows{rows: s.parityRows}, nil
	case ListArgoCDManifestScopeIndexParitySampleQuery:
		return &queueFakeRows{rows: s.sampleRows}, nil
	case ListArgoCDGeneratorConfigFactRecordsFirstPageQuery:
		return &queueFakeRows{rows: s.cfgPageRows}, nil
	case LookupArgoCDGeneratorConfigScopeIndexCountsQuery:
		s.cfgCountQueries++
		return &queueFakeRows{rows: s.cfgCountRows}, nil
	default:
		return nil, fmt.Errorf("unexpected query: %s", firstLine(query))
	}
}

func TestLoadArgoCDBearingPartitionsUsesIndexAndFallsBackOnlyForUnindexed(t *testing.T) {
	t.Parallel()

	pIndexedBearing := ScopeGenerationPartition{ScopeID: "scope-hit-yes", GenerationID: "gen-1"}
	pIndexedPlain := ScopeGenerationPartition{ScopeID: "scope-hit-no", GenerationID: "gen-2"}
	pUnindexed := ScopeGenerationPartition{ScopeID: "scope-miss", GenerationID: "gen-3"}
	pSuperseded := ScopeGenerationPartition{ScopeID: "scope-sup", GenerationID: "gen-old"}

	t.Run("all_indexed_skips_legacy_query_and_emits_telemetry", func(t *testing.T) {
		inst, reader := newTestArgoCDInstruments(t)
		stub := &argoCDIndexProbeStub{
			indexRows: [][]any{
				{pIndexedBearing.ScopeID, pIndexedBearing.GenerationID, true, true},
				{pIndexedPlain.ScopeID, pIndexedPlain.GenerationID, true, false},
			},
		}
		ctx := WithArgoCDScopeIndexInstruments(context.Background(), inst)
		got, err := LoadArgoCDBearingPartitions(ctx, stub, []ScopeGenerationPartition{pIndexedBearing, pIndexedPlain, pSuperseded})
		if err != nil {
			t.Fatalf("LoadArgoCDBearingPartitions: %v", err)
		}
		if stub.indexQueries != 1 || stub.legacyQueries != 0 {
			t.Fatalf("queries index=%d legacy=%d, want index=1 legacy=0", stub.indexQueries, stub.legacyQueries)
		}
		if !reflect.DeepEqual(got, map[ScopeGenerationPartition]struct{}{pIndexedBearing: {}}) {
			t.Fatalf("bearing = %v, want %v", got, pIndexedBearing)
		}
		if hits := sumCounterByAttrs(t, reader, "eshu_dp_argocd_manifest_scope_index_lookups_total", map[string]string{
			"operation": "bearing_probe", "result": "index_hit",
		}); hits != 2 {
			t.Fatalf("index_hit counter = %d, want 2", hits)
		}
	})

	t.Run("unindexed_fails_conservative_without_legacy_query", func(t *testing.T) {
		inst, reader := newTestArgoCDInstruments(t)
		stub := &argoCDIndexProbeStub{indexRows: [][]any{
			{pIndexedBearing.ScopeID, pIndexedBearing.GenerationID, true, true},
			{pIndexedPlain.ScopeID, pIndexedPlain.GenerationID, true, false},
			{pUnindexed.ScopeID, pUnindexed.GenerationID, false, false},
		}}
		got, err := LoadArgoCDBearingPartitions(WithArgoCDScopeIndexInstruments(context.Background(), inst), stub, []ScopeGenerationPartition{pIndexedBearing, pIndexedPlain, pUnindexed})
		if err != nil {
			t.Fatalf("LoadArgoCDBearingPartitions: %v", err)
		}
		if stub.indexQueries != 1 || stub.legacyQueries != 0 {
			t.Fatalf("queries index=%d legacy=%d, want index=1 legacy=0", stub.indexQueries, stub.legacyQueries)
		}
		if !reflect.DeepEqual(got, map[ScopeGenerationPartition]struct{}{pIndexedBearing: {}, pUnindexed: {}}) {
			t.Fatalf("bearing = %v, want bearing+unindexed conservative", got)
		}
		if hits := sumCounterByAttrs(t, reader, "eshu_dp_argocd_manifest_scope_index_lookups_total", map[string]string{"operation": "bearing_probe", "result": "index_hit"}); hits != 2 {
			t.Fatalf("index_hit = %d, want 2", hits)
		}
		if unidx := sumCounterByAttrs(t, reader, "eshu_dp_argocd_manifest_scope_index_lookups_total", map[string]string{"operation": "bearing_probe", "result": "conservative_unindexed"}); unidx != 1 {
			t.Fatalf("conservative_unindexed = %d, want 1", unidx)
		}
	})
}

func TestLoadArgoCDGeneratorConfigFactsEmitsHonestCoverageAndWarnsOnUnindexed(t *testing.T) {
	t.Run("all_indexed_records_hits_without_warn", func(t *testing.T) {
		logs := logging.CaptureSlogDefault(t, func(w io.Writer) slog.Handler { return slog.NewTextHandler(w, nil) })
		inst, reader := newTestArgoCDInstruments(t)
		stub := &argoCDIndexProbeStub{
			cfgPageRows:  [][]any{contentFactRow("cfg-1", "scope-cfg", "gen-cfg", "content", `{"repo_id":"repo:cfg","content_path":"apps/cfg.yaml"}`)},
			cfgCountRows: [][]any{{int64(2), int64(0)}},
		}
		loaded, err := LoadArgoCDGeneratorConfigFacts(WithArgoCDScopeIndexInstruments(context.Background(), inst), stub, []string{"repo:cfg", "repo:plain"})
		if err != nil || len(loaded) != 1 || stub.cfgCountQueries != 1 {
			t.Fatalf("loaded=%d cfgCountQueries=%d err=%v, want 1/1/nil", len(loaded), stub.cfgCountQueries, err)
		}
		if hits := sumCounterByAttrs(t, reader, "eshu_dp_argocd_manifest_scope_index_lookups_total", map[string]string{"operation": "generator_config", "result": "index_hit"}); hits != 2 {
			t.Fatalf("generator_config index_hit = %d, want 2", hits)
		}
		if unidx := sumCounterByAttrs(t, reader, "eshu_dp_argocd_manifest_scope_index_lookups_total", map[string]string{"operation": "generator_config", "result": "conservative_unindexed"}); unidx != 0 {
			t.Fatalf("generator_config conservative_unindexed = %d, want 0", unidx)
		}
		if strings.Contains(logs.String(), "argocd_manifest_scope_index_generator_config_unindexed") {
			t.Fatalf("unexpected unindexed warn log: %s", logs.String())
		}
	})

	t.Run("unindexed_records_conservative_unindexed_and_warns", func(t *testing.T) {
		logs := logging.CaptureSlogDefault(t, func(w io.Writer) slog.Handler { return slog.NewTextHandler(w, nil) })
		inst, reader := newTestArgoCDInstruments(t)
		stub := &argoCDIndexProbeStub{
			cfgPageRows:  [][]any{contentFactRow("cfg-1", "scope-cfg", "gen-cfg", "content", `{"repo_id":"repo:cfg","content_path":"apps/cfg.yaml"}`)},
			cfgCountRows: [][]any{{int64(2), int64(1)}},
		}
		loaded, err := LoadArgoCDGeneratorConfigFacts(WithArgoCDScopeIndexInstruments(context.Background(), inst), stub, []string{"repo:cfg", "repo:plain", "repo:unindexed"})
		if err != nil || len(loaded) != 1 || stub.cfgCountQueries != 1 {
			t.Fatalf("loaded=%d cfgCountQueries=%d err=%v, want 1/1/nil", len(loaded), stub.cfgCountQueries, err)
		}
		if hits := sumCounterByAttrs(t, reader, "eshu_dp_argocd_manifest_scope_index_lookups_total", map[string]string{"operation": "generator_config", "result": "index_hit"}); hits != 2 {
			t.Fatalf("generator_config index_hit = %d, want 2 (unindexed repo must not count as index_hit)", hits)
		}
		if unidx := sumCounterByAttrs(t, reader, "eshu_dp_argocd_manifest_scope_index_lookups_total", map[string]string{"operation": "generator_config", "result": "conservative_unindexed"}); unidx != 1 {
			t.Fatalf("generator_config conservative_unindexed = %d, want 1", unidx)
		}
		if dur := countHistogramByAttrs(t, reader, "eshu_dp_argocd_manifest_scope_probe_duration_seconds", map[string]string{"operation": "generator_config", "outcome": "success"}); dur != 1 {
			t.Fatalf("generator_config probe duration count = %d, want 1", dur)
		}
		gotLog := logs.String()
		for _, want := range []string{"level=WARN", "argocd_manifest_scope_index_generator_config_unindexed", "unindexed_count=1", "indexed_candidate_count=2", "config_repo_count=3"} {
			if !strings.Contains(gotLog, want) {
				t.Fatalf("expected WARN log containing %q, got:\n%s", want, gotLog)
			}
		}
	})
}

func TestRunAllRelationshipEvidenceWiresArgoCDScopeIndexInstruments(t *testing.T) {
	t.Parallel()

	inst, reader := newTestArgoCDInstruments(t)
	store, database := newBlockPassStore(t)
	database.factsByScope["scope-infra"] = append(database.factsByScope["scope-infra"],
		contentFactRow("appset-1", "scope-infra", "gen-infra", "content",
			`{"repo_id":"repo-infra","content_path":"apps/appset.yaml","content_body":"apiVersion: argoproj.io/v1alpha1\nkind: ApplicationSet\nspec:\n  generators:\n    - git:\n        repoURL: https://github.com/org/app-repo.git\n        files:\n          - path: apps/*/config.yaml","parsed_file_data":{"argocd_applicationsets":[{"name":"appset","generator_source_repos":"https://github.com/org/app-repo.git","generator_source_paths":"apps/*/config.yaml"}]}}`),
	)
	if _, err := store.RunAllRelationshipEvidence(context.Background(), nil, inst); err != nil {
		t.Fatalf("RunAllRelationshipEvidence: %v", err)
	}
	if durCount := countHistogramByAttrs(t, reader, "eshu_dp_argocd_manifest_scope_probe_duration_seconds", map[string]string{
		"operation": "generator_config", "outcome": "success",
	}); durCount != 1 {
		t.Fatalf("generator_config probe duration from RunAllRelationshipEvidence = %d, want 1", durCount)
	}
	if durCount := countHistogramByAttrs(t, reader, "eshu_dp_argocd_manifest_scope_probe_duration_seconds", map[string]string{
		"operation": "bearing_probe", "outcome": "success",
	}); durCount == 0 {
		t.Fatal("expected bearing_probe duration sample from RunAllRelationshipEvidence")
	}
}

func TestVerifyArgoCDManifestScopeIndexParityAndMaintainer(t *testing.T) {
	t.Parallel()

	pMatch := ScopeGenerationPartition{ScopeID: "scope-match", GenerationID: "gen-1"}
	pIndexOnly := ScopeGenerationPartition{ScopeID: "scope-idx-only", GenerationID: "gen-2"}
	pLegacyOnly := ScopeGenerationPartition{ScopeID: "scope-leg-only", GenerationID: "gen-3"}

	inst, reader := newTestArgoCDInstruments(t)
	stub := &argoCDIndexProbeStub{
		backfillResults: []int64{5, 0},
		sampleRows:      [][]any{{pMatch.ScopeID, pMatch.GenerationID}, {pIndexOnly.ScopeID, pIndexOnly.GenerationID}, {pLegacyOnly.ScopeID, pLegacyOnly.GenerationID}},
		indexRows: [][]any{
			{pMatch.ScopeID, pMatch.GenerationID, true, true},
			{pIndexOnly.ScopeID, pIndexOnly.GenerationID, true, true},
			{pLegacyOnly.ScopeID, pLegacyOnly.GenerationID, true, false},
		},
		parityRows: [][]any{
			{pMatch.ScopeID, pMatch.GenerationID},
			{pLegacyOnly.ScopeID, pLegacyOnly.GenerationID},
		},
	}
	maintainer := ArgoCDManifestScopeIndexMaintainer{DB: stub, BatchLimit: 10, ParitySampleLimit: 10, Instruments: inst}
	// Pass 1 drains backfill without auditing yet.
	r1, err := maintainer.RunOnce(context.Background())
	if err != nil || r1.Backfilled != 5 || r1.Audited != 0 {
		t.Fatalf("RunOnce pass 1 = (%+v, %v), want backfilled=5 audited=0", r1, err)
	}
	// Pass 2 observes 0 unindexed rows and runs bounded parity audit.
	r2, err := maintainer.RunOnce(context.Background())
	if err != nil || r2.Backfilled != 0 || r2.Audited != 3 {
		t.Fatalf("RunOnce pass 2 = (%+v, %v), want backfilled=0 audited=3", r2, err)
	}
	if len(r2.Drift.IndexOnly) != 1 || r2.Drift.IndexOnly[0] != pIndexOnly || len(r2.Drift.LegacyOnly) != 1 || r2.Drift.LegacyOnly[0] != pLegacyOnly {
		t.Fatalf("drift = %+v, want index_only=[%v] legacy_only=[%v]", r2.Drift, pIndexOnly, pLegacyOnly)
	}
	if stub.parityQueries != 1 || stub.legacyQueries != 0 {
		t.Fatalf("parityQueries=%d legacyQueries=%d, want 1/0", stub.parityQueries, stub.legacyQueries)
	}
	if got := sumCounterByAttrs(t, reader, "eshu_dp_argocd_manifest_scope_parity_drift_total", map[string]string{"direction": "index_only"}); got != 1 {
		t.Fatalf("drift index_only counter = %d, want 1", got)
	}
	if got := sumCounterByAttrs(t, reader, "eshu_dp_argocd_manifest_scope_parity_drift_total", map[string]string{"direction": "legacy_only"}); got != 1 {
		t.Fatalf("drift legacy_only counter = %d, want 1", got)
	}
}
