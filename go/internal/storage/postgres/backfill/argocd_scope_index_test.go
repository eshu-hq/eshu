// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backfill

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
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

func sumCounterByAttrs(t *testing.T, reader *metric.ManualReader, metricName string, wantAttrs map[string]string) int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect metrics: %v", err)
	}
	var total int64
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != metricName {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				continue
			}
			for _, dp := range sum.DataPoints {
				matched := true
				for k, v := range wantAttrs {
					val, exists := dp.Attributes.Value(attribute.Key(k))
					if !exists || val.AsString() != v {
						matched = false
						break
					}
				}
				if matched {
					total += dp.Value
				}
			}
		}
	}
	return total
}

func TestArgoCDManifestScopeObserverClassifiesFactsAccurately(t *testing.T) {
	t.Parallel()

	t.Run("detects_all_four_argocd_bearing_signals_and_config_paths", func(t *testing.T) {
		cases := []struct {
			name        string
			env         facts.Envelope
			wantBearing bool
			wantConfig  bool
			wantPaths   []string
		}{
			{
				name: "argoproj_io_mixed_case_in_content",
				env: facts.Envelope{
					FactKind: "content",
					Payload: map[string]any{
						"content_path": "gitops/appset.YAML",
						"content_body": "apiVersion: ArgoProj.IO/v1alpha1\nkind: ApplicationSet",
					},
				},
				wantBearing: true,
				wantConfig:  true,
				wantPaths:   []string{"gitops/appset.YAML"},
			},
			{
				name: "parsed_file_data_applicationsets_non_empty",
				env: facts.Envelope{
					FactKind: "file",
					Payload: map[string]any{
						"relative_path": "deploy/appset.yml",
						"parsed_file_data": map[string]any{
							"argocd_applicationsets": []any{map[string]any{"name": "a"}},
							"argocd_applications":    []any{},
						},
					},
				},
				wantBearing: true,
				wantConfig:  true,
				wantPaths:   []string{"deploy/appset.yml"},
			},
			{
				name: "parsed_file_data_applications_non_empty",
				env: facts.Envelope{
					FactKind: "file",
					Payload: map[string]any{
						"relative_path": "deploy/app.json",
						"parsed_file_data": map[string]any{
							"argocd_applicationsets": nil,
							"argocd_applications":    []any{map[string]any{"name": "b"}},
						},
					},
				},
				wantBearing: true,
				wantConfig:  true,
				wantPaths:   []string{"deploy/app.json"},
			},
			{
				name: "artifact_type_argocd_case_insensitive",
				env: facts.Envelope{
					FactKind: "content",
					Payload: map[string]any{
						"artifact_type": "ArgoCD",
						"content_path":  "plain.txt",
					},
				},
				wantBearing: true,
				wantConfig:  false,
			},
			{
				name: "gcp_cloud_relationship_argoproj_signal",
				env: facts.Envelope{
					FactKind: "gcp_cloud_relationship",
					Payload: map[string]any{
						"target_full_resource_name": "argoproj.io/app",
						"content_path":              "ignored.yaml",
					},
				},
				wantBearing: true,
				wantConfig:  false, // only content/file contribute generator config
			},
			{
				name: "empty_arrays_and_scalars_never_flag_bearing",
				env: facts.Envelope{
					FactKind: "file",
					Payload: map[string]any{
						"relative_path": "src/main.go",
						"parsed_file_data": map[string]any{
							"argocd_applications":    []any{},
							"argocd_applicationsets": "scalar",
						},
					},
				},
				wantBearing: false,
				wantConfig:  false,
			},
			{
				name: "content_path_empty_string_wins_over_relative_path_coalesce",
				env: facts.Envelope{
					FactKind: "content",
					Payload: map[string]any{
						"content_path":  "",
						"relative_path": "fallback.yaml",
					},
				},
				wantBearing: false,
				wantConfig:  false,
			},
			{
				name: "tombstone_matching_signal_matches_legacy_sql_parity",
				env: facts.Envelope{
					FactKind:    "content",
					IsTombstone: true,
					Payload: map[string]any{
						"content_path": "deleted/config.yaml",
						"content":      "argoproj.io/v1alpha1",
					},
				},
				wantBearing: true,
				wantConfig:  true,
				wantPaths:   []string{"deleted/config.yaml"},
			},
			{
				name: "ineligible_fact_kind_ignored",
				env: facts.Envelope{
					FactKind: "content_entity",
					Payload: map[string]any{
						"content_path": "config.yaml",
						"content":      "argoproj.io/v1alpha1",
					},
				},
				wantBearing: false,
				wantConfig:  false,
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
			})
		}
	})

	t.Run("caps_generator_config_paths_compactly_while_preserving_boolean", func(t *testing.T) {
		obs := NewArgoCDManifestScopeObserver()
		envelopes := make([]facts.Envelope, 0, 100)
		for i := 0; i < 100; i++ {
			envelopes = append(envelopes, facts.Envelope{
				FactKind: "file",
				Payload: map[string]any{
					"relative_path": fmt.Sprintf("apps/svc-%03d/config.yaml", i),
				},
			})
		}
		if err := obs.Observe(envelopes); err != nil {
			t.Fatalf("Observe: %v", err)
		}
		entry := obs.Entry("scope-1", "gen-1")
		if !entry.HasGeneratorConfig {
			t.Fatal("HasGeneratorConfig = false, want true")
		}
		if len(entry.GeneratorConfigPaths) != MaxArgoCDGeneratorConfigPaths {
			t.Fatalf("len(GeneratorConfigPaths) = %d, want %d", len(entry.GeneratorConfigPaths), MaxArgoCDGeneratorConfigPaths)
		}
	})
}

type argoCDIndexProbeStub struct {
	indexRows        [][]any
	legacyRows       [][]any
	indexQueries     int
	legacyQueries    int
	lastLegacyScopes []string
}

func (s *argoCDIndexProbeStub) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	switch query {
	case LookupArgoCDManifestScopeIndexQuery:
		s.indexQueries++
		return &queueFakeRows{rows: s.indexRows}, nil
	case ListArgoCDBearingPartitionsQuery:
		s.legacyQueries++
		if len(args) > 0 {
			if arr, ok := args[0].(interface{ StringSlice() []string }); ok {
				s.lastLegacyScopes = arr.StringSlice()
			}
		}
		return &queueFakeRows{rows: s.legacyRows}, nil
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
		want := map[ScopeGenerationPartition]struct{}{pIndexedBearing: {}}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("bearing = %v, want %v", got, want)
		}
		if hits := sumCounterByAttrs(t, reader, "eshu_dp_argocd_manifest_scope_index_lookups_total", map[string]string{
			"operation": "bearing_probe", "result": "index_hit",
		}); hits != 2 {
			t.Fatalf("index_hit counter = %d, want 2", hits)
		}
	})

	t.Run("mixed_indexed_and_unindexed_falls_back_only_for_unindexed", func(t *testing.T) {
		inst, reader := newTestArgoCDInstruments(t)
		stub := &argoCDIndexProbeStub{
			indexRows: [][]any{
				{pIndexedBearing.ScopeID, pIndexedBearing.GenerationID, true, true},
				{pUnindexed.ScopeID, pUnindexed.GenerationID, false, false},
			},
			legacyRows: [][]any{
				{pUnindexed.ScopeID, pUnindexed.GenerationID},
			},
		}
		ctx := WithArgoCDScopeIndexInstruments(context.Background(), inst)
		got, err := LoadArgoCDBearingPartitions(ctx, stub, []ScopeGenerationPartition{pIndexedBearing, pUnindexed})
		if err != nil {
			t.Fatalf("LoadArgoCDBearingPartitions: %v", err)
		}
		if stub.indexQueries != 1 || stub.legacyQueries != 1 {
			t.Fatalf("queries index=%d legacy=%d, want index=1 legacy=1", stub.indexQueries, stub.legacyQueries)
		}
		want := map[ScopeGenerationPartition]struct{}{
			pIndexedBearing: {},
			pUnindexed:      {},
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("bearing = %v, want %v", got, want)
		}
		if fallbacks := sumCounterByAttrs(t, reader, "eshu_dp_argocd_manifest_scope_index_lookups_total", map[string]string{
			"operation": "bearing_probe", "result": "fallback",
		}); fallbacks != 1 {
			t.Fatalf("fallback counter = %d, want 1", fallbacks)
		}
	})
}

func TestVerifyArgoCDManifestScopeIndexParityRecordsDriftMetric(t *testing.T) {
	t.Parallel()

	pMatch := ScopeGenerationPartition{ScopeID: "scope-match", GenerationID: "gen-1"}
	pIndexOnly := ScopeGenerationPartition{ScopeID: "scope-idx-only", GenerationID: "gen-2"}
	pLegacyOnly := ScopeGenerationPartition{ScopeID: "scope-leg-only", GenerationID: "gen-3"}

	inst, reader := newTestArgoCDInstruments(t)
	stub := &argoCDIndexProbeStub{
		indexRows: [][]any{
			{pMatch.ScopeID, pMatch.GenerationID, true, true},
			{pIndexOnly.ScopeID, pIndexOnly.GenerationID, true, true},
			{pLegacyOnly.ScopeID, pLegacyOnly.GenerationID, true, false},
		},
		legacyRows: [][]any{
			{pMatch.ScopeID, pMatch.GenerationID},
			{pLegacyOnly.ScopeID, pLegacyOnly.GenerationID},
		},
	}

	drift, err := VerifyArgoCDManifestScopeIndexParity(
		context.Background(), stub,
		[]ScopeGenerationPartition{pMatch, pIndexOnly, pLegacyOnly},
		inst,
	)
	if err != nil {
		t.Fatalf("VerifyArgoCDManifestScopeIndexParity: %v", err)
	}
	if len(drift.IndexOnly) != 1 || drift.IndexOnly[0] != pIndexOnly {
		t.Fatalf("IndexOnly = %v, want [%v]", drift.IndexOnly, pIndexOnly)
	}
	if len(drift.LegacyOnly) != 1 || drift.LegacyOnly[0] != pLegacyOnly {
		t.Fatalf("LegacyOnly = %v, want [%v]", drift.LegacyOnly, pLegacyOnly)
	}
	if got := sumCounterByAttrs(t, reader, "eshu_dp_argocd_manifest_scope_parity_drift_total", map[string]string{"direction": "index_only"}); got != 1 {
		t.Fatalf("drift index_only counter = %d, want 1", got)
	}
	if got := sumCounterByAttrs(t, reader, "eshu_dp_argocd_manifest_scope_parity_drift_total", map[string]string{"direction": "legacy_only"}); got != 1 {
		t.Fatalf("drift legacy_only counter = %d, want 1", got)
	}
}

func TestArgoCDGeneratorConfigQueryNarrowsViaScopeIndexWithUnindexedFallback(t *testing.T) {
	t.Parallel()

	for name, query := range map[string]string{
		"base":   ListArgoCDGeneratorConfigFactRecordsQuery,
		"first":  ListArgoCDGeneratorConfigFactRecordsFirstPageQuery,
		"cursor": ListArgoCDGeneratorConfigFactRecordsCursorPageQuery,
	} {
		for _, want := range []string{
			"FROM argocd_manifest_scope_index AS scope_idx",
			"NOT EXISTS (",
			"NOT scope_idx.has_generator_config",
		} {
			if !strings.Contains(query, want) {
				t.Fatalf("argocd config %s query missing %q:\n%s", name, want, query)
			}
		}
	}
}
