// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"context"
	"io"
	"log/slog"
	"slices"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	testlogging "github.com/eshu-hq/eshu/go/internal/testutil/logging"
)

type recordingQuarantineWriter struct {
	records []factdecode.QuarantinedFactRecord
}

func (w *recordingQuarantineWriter) WriteQuarantinedFacts(_ context.Context, records []factdecode.QuarantinedFactRecord) error {
	w.records = append(w.records, records...)
	return nil
}

func malformedAWSResourceEnvelope(factID string, payload map[string]any) facts.Envelope {
	return facts.Envelope{
		FactID:        factID,
		FactKind:      cloud.AWSResourceFactKind,
		SchemaVersion: "1.0.0",
		ScopeID:       warningScopeID,
		GenerationID:  warningGenID,
		Payload:       payload,
	}
}

func malformedTACheckEnvelope(factID string) facts.Envelope {
	return without(taCheckEnvelope(factID, "dk-ta-bad"), "check_id")
}

func malformedTAResourceEnvelope(factID string) facts.Envelope {
	return facts.Envelope{
		FactID:        factID,
		FactKind:      cloud.TrustedAdvisorResourceFactKind,
		SchemaVersion: "1.0.0",
		ScopeID:       warningScopeID,
		GenerationID:  warningGenID,
		Payload: map[string]any{
			"provider":   "aws",
			"account_id": "123456789012",
			"status":     "ERROR",
		},
	}
}

type allStoresRun struct {
	writer    *extendedRecordingGraphWriter
	findings  *stubFindingStore
	postures  *stubPostureStore
	snapshots *stubSnapshotStore
	taChecks  *stubTAChecksStore
	taRes     *stubTAResourcesStore
	accounts  *stubAccountMetadataStore
	result    reducercontract.Result
}

func runAllStoresPass(
	t *testing.T,
	ctx context.Context,
	scopeID string,
	envelopes []facts.Envelope,
	existing []string,
	instruments *telemetry.Instruments,
) (allStoresRun, error) {
	t.Helper()
	scoped := slices.Clone(envelopes)
	for i := range scoped {
		scoped[i].ScopeID = scopeID
	}
	run := allStoresRun{
		writer:    &extendedRecordingGraphWriter{listedScopeSources: existing},
		findings:  &stubFindingStore{},
		postures:  &stubPostureStore{},
		snapshots: &stubSnapshotStore{},
		taChecks:  &stubTAChecksStore{},
		taRes:     &stubTAResourcesStore{},
		accounts:  &stubAccountMetadataStore{},
	}
	handler := Handler{
		FactLoader:                   kindFilteringFactLoader{stubFactLoader{envelopes: scoped}},
		GraphWriter:                  run.writer,
		FindingStore:                 run.findings,
		PostureStore:                 run.postures,
		SnapshotStore:                run.snapshots,
		TrustedAdvisorChecksStore:    run.taChecks,
		TrustedAdvisorResourcesStore: run.taRes,
		AccountMetadataStore:         run.accounts,
		Instruments:                  instruments,
	}
	res, err := handler.Handle(ctx, warningIntent(scopeID))
	run.result = res
	return run, err
}

func requireZeroRetractionsAndWrites(t *testing.T, run allStoresRun) {
	t.Helper()
	if len(run.writer.retracts) != 0 {
		t.Fatalf("graph finding retracts = %+v, want none", run.writer.retracts)
	}
	if len(run.writer.postureRetracts) != 0 {
		t.Fatalf("graph posture retracts = %+v, want none", run.writer.postureRetracts)
	}
	if len(run.writer.taRetracts) != 0 {
		t.Fatalf("graph TA retracts = %+v, want none", run.writer.taRetracts)
	}
	if len(run.findings.writes) != 0 {
		t.Fatalf("finding store writes = %+v, want none", run.findings.writes)
	}
	if len(run.postures.writes) != 0 {
		t.Fatalf("posture store writes = %+v, want none", run.postures.writes)
	}
	if len(run.snapshots.batches) != 0 {
		t.Fatalf("snapshot store batches = %+v, want none", run.snapshots.batches)
	}
	if len(run.taChecks.writes) != 0 {
		t.Fatalf("TA checks store writes = %+v, want none", run.taChecks.writes)
	}
	if len(run.taRes.writes) != 0 {
		t.Fatalf("TA resources store writes = %+v, want none", run.taRes.writes)
	}
	if len(run.accounts.writes) != 0 {
		t.Fatalf("account metadata store writes = %+v, want none", run.accounts.writes)
	}
}

func inputInvalidCountByFactKind(t *testing.T, reader *sdkmetric.ManualReader) map[string]int64 {
	t.Helper()
	var collected metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &collected); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	out := make(map[string]int64)
	for _, scope := range collected.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "eshu_dp_reducer_input_invalid_facts_total" {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("%s data = %T, want int64 sum", m.Name, m.Data)
			}
			for _, pt := range sum.DataPoints {
				kind, _ := pt.Attributes.Value(attribute.Key(telemetry.MetricDimensionFactKind))
				out[kind.AsString()] += pt.Value
			}
		}
	}
	return out
}

// TestUndecodableAWSResourceIsQuarantinedThroughInputInvalidPath proves
// undecodable aws_resource facts use the shared input_invalid quarantine path
// (SubSignals, counter metric, structured error log, durable writer) without
// poisoning valid facts, while an unsupported schema major fails fatally
// (eshu-hq/eshu#12524).
func TestUndecodableAWSResourceIsQuarantinedThroughInputInvalidPath(t *testing.T) {
	capHandler := &captureLogHandler{}
	_ = testlogging.CaptureSlogDefault(t, func(_ io.Writer) slog.Handler { return capHandler })

	reader := sdkmetric.NewManualReader()
	instruments, err := telemetry.NewInstruments(
		sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"),
	)
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}

	qWriter := &recordingQuarantineWriter{}
	ctx := factdecode.WithQuarantineWriter(context.Background(), qWriter)

	missingType := malformedAWSResourceEnvelope("res-missing-type", map[string]any{
		"account_id":  "123456789012",
		"region":      "us-east-1",
		"resource_id": "det-1",
	})
	badAccountType := malformedAWSResourceEnvelope("res-bad-acct", map[string]any{
		"account_id":    12345,
		"region":        "us-east-1",
		"resource_type": "aws_guardduty_detector",
		"resource_id":   "det-2",
	})

	run, err := runAllStoresPass(t, ctx, warningScopeID, []facts.Envelope{
		warningFindingEnvelope("gd-1", "guardduty"),
		missingType,
		badAccountType,
	}, []string{"guardduty"}, instruments)
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}

	if got := run.result.SubSignals["input_invalid_facts"]; got != 2 {
		t.Fatalf("SubSignals[input_invalid_facts] = %v, want 2", got)
	}
	if counts := inputInvalidCountByFactKind(t, reader); counts[cloud.AWSResourceFactKind] != 2 {
		t.Fatalf("input_invalid counter by fact_kind = %v, want aws_resource=2", counts)
	}
	if len(qWriter.records) != 2 {
		t.Fatalf("durable quarantine records = %+v, want 2", qWriter.records)
	}
	for _, rec := range qWriter.records {
		if rec.FactKind != cloud.AWSResourceFactKind || rec.FailureClass != "input_invalid" {
			t.Fatalf("quarantine record = %+v, want fact_kind=aws_resource failure_class=input_invalid", rec)
		}
	}

	// Valid finding beside undecodable aws_resource facts still materialized and retracted.
	if len(run.writer.writes) != 1 || len(run.writer.writes[0]) != 1 {
		t.Fatalf("valid finding writes = %+v, want 1 row", run.writer.writes)
	}
	if len(run.writer.retracts) != 1 || run.writer.retracts[0].sourceService != "guardduty" {
		t.Fatalf("finding retracts = %+v, want guardduty retract", run.writer.retracts)
	}

	capHandler.mu.Lock()
	var quarantinedErrors int
	var sawOldWarn bool
	for _, rec := range capHandler.records {
		if rec.level == slog.LevelError && rec.msg == "reducer input_invalid fact quarantined" &&
			rec.attrs["fact_kind"] == cloud.AWSResourceFactKind {
			quarantinedErrors++
		}
		if rec.level == slog.LevelWarn && rec.msg == "skipping undecodable aws_resource envelope during cloud security control-plane extraction" {
			sawOldWarn = true
		}
	}
	capHandler.mu.Unlock()
	if quarantinedErrors != 2 {
		t.Fatalf("quarantined error logs for aws_resource = %d, want 2", quarantinedErrors)
	}
	if sawOldWarn {
		t.Fatal("saw legacy WARN-only skip log for undecodable aws_resource; must route through quarantine path")
	}

	// Unsupported schema major on aws_resource must fail fatally and retract nothing.
	futureRes := warningResourceEnvelope("res-v99", "aws_guardduty_detector")
	futureRes.SchemaVersion = "99.0.0"
	fatalRun, err := runAllStoresPass(t, context.Background(), warningScopeID, []facts.Envelope{
		warningFindingEnvelope("gd-1", "guardduty"),
		futureRes,
	}, []string{"guardduty"}, nil)
	if err == nil {
		t.Fatal("Handle() error = nil for unsupported aws_resource schema major, want fatal error")
	}
	requireZeroRetractionsAndWrites(t, fatalRun)
}

// TestAllUndecodableGenerationRetractsNothingAcrossScopesAndStores proves a
// generation containing only undecodable facts never counts as empty and
// retracts nothing in graph or Postgres stores on unsliced, multi-service, or
// dedicated sliced scopes (eshu-hq/eshu#12524).
func TestAllUndecodableGenerationRetractsNothingAcrossScopesAndStores(t *testing.T) {
	t.Parallel()

	listed := []string{"guardduty", "inspector2", "securityhub"}
	scopes := []struct {
		name    string
		scopeID string
	}{
		{"unsliced", warningScopeID},
		{"multi-service core", warningScopeID + ":core"},
		{"guardduty slice", warningScopeID + ":guardduty"},
		{"securityhub slice", warningScopeID + ":securityhub"},
		{"inspector2 slice", warningScopeID + ":inspector2"},
		{"config slice", warningScopeID + ":config"},
		{"health slice", warningScopeID + ":health"},
		{"trustedadvisor slice", warningScopeID + ":trustedadvisor"},
		{"organizations slice", warningScopeID + ":organizations"},
	}

	batches := []struct {
		name      string
		envelopes func() []facts.Envelope
		wantBad   float64
	}{
		{
			name: "only undecodable aws_resource missing resource_type",
			envelopes: func() []facts.Envelope {
				return []facts.Envelope{
					malformedAWSResourceEnvelope("bad-res-1", map[string]any{
						"account_id": "123456789012", "region": "us-east-1", "resource_id": "det-1",
					}),
				}
			},
			wantBad: 1,
		},
		{
			name: "only undecodable aws_resource malformed account_id",
			envelopes: func() []facts.Envelope {
				return []facts.Envelope{
					malformedAWSResourceEnvelope("bad-res-2", map[string]any{
						"account_id": 12345, "region": "us-east-1", "resource_type": "aws_guardduty_detector", "resource_id": "det-1",
					}),
				}
			},
			wantBad: 1,
		},
		{
			name: "only undecodable finding",
			envelopes: func() []facts.Envelope {
				return []facts.Envelope{malformedServiceFinding("guardduty")}
			},
			wantBad: 1,
		},
		{
			name: "only undecodable posture",
			envelopes: func() []facts.Envelope {
				return []facts.Envelope{malformedPosture()}
			},
			wantBad: 1,
		},
		{
			name: "only undecodable trusted advisor check and resource",
			envelopes: func() []facts.Envelope {
				return []facts.Envelope{malformedTACheckEnvelope("bad-ta-1"), malformedTAResourceEnvelope("bad-ta-res-1")}
			},
			wantBad: 2,
		},
		{
			name: "mixed all undecodable facts",
			envelopes: func() []facts.Envelope {
				return []facts.Envelope{
					malformedAWSResourceEnvelope("bad-res-mix", map[string]any{"account_id": "123456789012"}),
					malformedServiceFinding("guardduty"),
					malformedPosture(),
					malformedTACheckEnvelope("bad-ta-mix"),
				}
			},
			wantBad: 4,
		},
		{
			name: "undecodable aws_resource beside non-control-plane bucket and tombstone",
			envelopes: func() []facts.Envelope {
				tombstone := warningResourceEnvelope("tomb-det", "aws_guardduty_detector")
				tombstone.IsTombstone = true
				return []facts.Envelope{
					warningResourceEnvelope("bucket-1", "aws_s3_bucket"),
					tombstone,
					malformedAWSResourceEnvelope("bad-res-3", map[string]any{"account_id": "123456789012"}),
				}
			},
			wantBad: 1,
		},
	}

	for _, sc := range scopes {
		for _, batch := range batches {
			t.Run(sc.name+"/"+batch.name, func(t *testing.T) {
				t.Parallel()
				run, err := runAllStoresPass(t, context.Background(), sc.scopeID, batch.envelopes(), listed, nil)
				if err != nil {
					t.Fatalf("Handle() error = %v", err)
				}
				if got := run.result.SubSignals["input_invalid_facts"]; got != batch.wantBad {
					t.Fatalf("input_invalid_facts = %v, want %v", got, batch.wantBad)
				}
				requireZeroRetractionsAndWrites(t, run)
			})
		}
	}

	// Undecodable covered aws_warning alone on unsliced and matching slice scopes.
	for _, tc := range []struct {
		name    string
		scopeID string
		service string
	}{
		{"unsliced undecodable guardduty warning", warningScopeID, "guardduty"},
		{"guardduty slice undecodable guardduty warning", warningScopeID + ":guardduty", "guardduty"},
		{"trustedadvisor slice undecodable ta warning", warningScopeID + ":trustedadvisor", "trustedadvisor"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			run, err := runAllStoresPass(t, context.Background(), tc.scopeID, []facts.Envelope{
				undecodableServiceWarning(tc.service),
			}, listed, nil)
			if err != nil {
				t.Fatalf("Handle() error = %v", err)
			}
			if got := run.result.SubSignals["input_invalid_facts"]; got != 1 {
				t.Fatalf("input_invalid_facts = %v, want 1", got)
			}
			requireZeroRetractionsAndWrites(t, run)
		})
	}
}

// TestValidEmptyGenerationStillRetractsAcrossScopes pins that a genuinely empty
// generation (0 facts, 0 quarantined) retains existing retraction behavior on
// unsliced, multi-service, and dedicated sliced scopes.
func TestValidEmptyGenerationStillRetractsAcrossScopes(t *testing.T) {
	t.Parallel()

	listed := []string{"guardduty", "inspector2", "securityhub"}

	for _, scopeID := range []string{warningScopeID, warningScopeID + ":core"} {
		t.Run("multi-service "+scopeID, func(t *testing.T) {
			t.Parallel()
			run, err := runAllStoresPass(t, context.Background(), scopeID, nil, listed, nil)
			if err != nil {
				t.Fatalf("Handle() error = %v", err)
			}
			if run.result.SubSignals != nil {
				t.Fatalf("SubSignals = %v, want nil", run.result.SubSignals)
			}
			if len(run.writer.retracts) != 3 {
				t.Fatalf("finding retracts = %+v, want 3", run.writer.retracts)
			}
			if len(run.findings.writes) != 1 || !run.findings.writes[0].Complete || len(run.findings.writes[0].Rows) != 0 {
				t.Fatalf("finding store writes = %+v, want 1 complete empty write", run.findings.writes)
			}
			if len(run.writer.postureRetracts) != 1 || len(run.postures.writes) != 1 || !run.postures.writes[0].Complete {
				t.Fatalf("posture retracts=%d writes=%+v, want 1 each", len(run.writer.postureRetracts), run.postures.writes)
			}
		})
	}

	t.Run("dedicated guardduty slice", func(t *testing.T) {
		t.Parallel()
		run, err := runAllStoresPass(t, context.Background(), warningScopeID+":guardduty", nil, listed, nil)
		if err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if len(run.writer.retracts) != 1 || run.writer.retracts[0].sourceService != "guardduty" {
			t.Fatalf("finding retracts = %+v, want [guardduty]", run.writer.retracts)
		}
		if len(run.findings.writes) != 1 || !run.findings.writes[0].Complete {
			t.Fatalf("finding writes = %+v, want 1 complete write", run.findings.writes)
		}
		if len(run.writer.postureRetracts) != 0 || len(run.postures.writes) != 0 {
			t.Fatalf("guardduty slice must not touch postures")
		}
	})

	t.Run("dedicated inspector2 slice", func(t *testing.T) {
		t.Parallel()
		run, err := runAllStoresPass(t, context.Background(), warningScopeID+":inspector2", nil, listed, nil)
		if err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if len(run.writer.retracts) != 2 || run.writer.retracts[0].sourceService != "inspector" || run.writer.retracts[1].sourceService != "inspector2" {
			t.Fatalf("finding retracts = %+v, want [inspector inspector2]", run.writer.retracts)
		}
		if len(run.writer.postureRetracts) != 1 || len(run.postures.writes) != 1 || !run.postures.writes[0].Complete {
			t.Fatalf("inspector2 slice must retract postures")
		}
	})

	t.Run("dedicated trustedadvisor slice", func(t *testing.T) {
		t.Parallel()
		run, err := runAllStoresPass(t, context.Background(), warningScopeID+":trustedadvisor", nil, listed, nil)
		if err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if len(run.writer.taRetracts) != 1 || len(run.taChecks.writes) != 1 || len(run.taRes.writes) != 1 {
			t.Fatalf("trustedadvisor slice must retract TA graph + stores")
		}
		if len(run.writer.retracts) != 0 || len(run.findings.writes) != 0 {
			t.Fatalf("trustedadvisor slice must not touch findings")
		}
	})

	t.Run("dedicated organizations slice", func(t *testing.T) {
		t.Parallel()
		run, err := runAllStoresPass(t, context.Background(), warningScopeID+":organizations", nil, listed, nil)
		if err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if len(run.accounts.writes) != 1 || !run.accounts.writes[0].Complete {
			t.Fatalf("organizations slice must replace account metadata store")
		}
		if len(run.writer.retracts) != 0 || len(run.findings.writes) != 0 {
			t.Fatalf("organizations slice must not touch findings")
		}
	})
}
