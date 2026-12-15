// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	supplychain "github.com/eshu-hq/eshu/go/internal/query/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/impact"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// postureLegOutcomesMetricName is the counter the harness swaps in. It must
// equal the literal registered in ensureTelemetryInstruments, which repeats it
// because the telemetry coverage verifier reads names from the call site.
const postureLegOutcomesMetricName = "eshu_dp_query_security_posture_leg_outcomes_total"

// postureLegExpectation names one non-fatal posture leg, the truth.omissions
// section it degrades into, and the subject its omission detail starts with.
type postureLegExpectation struct {
	leg     string
	section string
	subject string
}

var nonFatalPostureLegs = []postureLegExpectation{
	{leg: "code_supply_chain", section: "code_supply_chain", subject: "supply-chain impact aggregate"},
	{leg: "hardcoded_secrets", section: "hardcoded_secrets", subject: "hardcoded secret candidate"},
	{leg: "collector_readiness", section: "collector_readiness", subject: "collector readiness summary"},
	{leg: "container_images", section: "correlation_coverage.oci_labeled_pct", subject: "container image identity aggregate"},
	{leg: "sbom_attachments", section: "correlation_coverage.sbom_coverage_pct", subject: "SBOM attachment aggregate"},
	{leg: "security_alerts", section: "correlation_coverage.dependabot_matched_pct", subject: "security alert reconciliation aggregate"},
	{leg: "k8s_coverage", section: "correlation_coverage.k8s_workload_linked_pct", subject: "kubernetes workload link coverage"},
	{leg: "iac_coverage", section: "correlation_coverage.iac_owned_pct", subject: "cloud resource IaC ownership coverage"},
}

// postureTelemetryHarness swaps the package tracer and leg-outcome counter for
// recording ones. Callers must not run in parallel.
type postureTelemetryHarness struct {
	spans  *tracetest.SpanRecorder
	reader *sdkmetric.ManualReader
}

func newPostureTelemetryHarness(t *testing.T) *postureTelemetryHarness {
	t.Helper()
	ensureTelemetryInstruments()
	recorder := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	counter, err := mp.Meter("test").Int64Counter(postureLegOutcomesMetricName)
	if err != nil {
		t.Fatalf("create counter: %v", err)
	}
	origTracer, origCounter := queryHandlerTracer, postureLegOutcomesCounter
	queryHandlerTracer = tp.Tracer("test")
	postureLegOutcomesCounter = counter
	t.Cleanup(func() {
		queryHandlerTracer = origTracer
		postureLegOutcomesCounter = origCounter
		_ = tp.Shutdown(context.Background())
		_ = mp.Shutdown(context.Background())
	})
	return &postureTelemetryHarness{spans: recorder, reader: reader}
}

// legOutcomeCounts returns counter totals keyed "leg/outcome".
func (h *postureTelemetryHarness) legOutcomeCounts(t *testing.T) map[string]int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := h.reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect metrics: %v", err)
	}
	out := map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != postureLegOutcomesMetricName {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("%s data = %T, want Sum[int64]", m.Name, m.Data)
			}
			for _, dp := range sum.DataPoints {
				leg, _ := dp.Attributes.Value(attribute.Key("leg"))
				outcome, _ := dp.Attributes.Value(attribute.Key("outcome"))
				out[leg.AsString()+"/"+outcome.AsString()] += dp.Value
			}
		}
	}
	return out
}

// postureSpanLegErrors returns, per posture leg, the number of exception
// events recorded on the composite posture span.
func (h *postureTelemetryHarness) postureSpanLegErrors(t *testing.T) map[string]int {
	t.Helper()
	out := map[string]int{}
	found := false
	for _, span := range h.spans.Ended() {
		if span.Name() != telemetry.SpanQuerySecurityPosture {
			continue
		}
		found = true
		for _, ev := range span.Events() {
			if ev.Name != "exception" {
				continue
			}
			for _, kv := range ev.Attributes {
				if kv.Key == "eshu.posture_leg" {
					out[kv.Value.AsString()]++
				}
			}
		}
	}
	if !found {
		t.Fatalf("no %s span recorded", telemetry.SpanQuerySecurityPosture)
	}
	return out
}

func decodeLogRecords(t *testing.T, buf *bytes.Buffer) []map[string]any {
	t.Helper()
	var out []map[string]any
	sc := bufio.NewScanner(bytes.NewReader(buf.Bytes()))
	for sc.Scan() {
		var rec map[string]any
		if err := json.Unmarshal(sc.Bytes(), &rec); err != nil {
			t.Fatalf("decode log line %q: %v", sc.Text(), err)
		}
		out = append(out, rec)
	}
	return out
}

// failingPostureHandler wires every non-fatal posture leg to fail with err
// while the fatal cloud_findings and toxic_hosts legs succeed.
func failingPostureHandler(err error, logger *slog.Logger) *Handler {
	return &Handler{
		Neo4j: &stubPostureGraph{
			runSingleFn: func(_ context.Context, cypher string, _ map[string]any) (map[string]any, error) {
				if strings.Contains(cypher, "ToxicCombinationFinding") {
					return map[string]any{"total_findings": int64(0)}, nil
				}
				return nil, err
			},
		},
		Content: &stubSecretContentStore{err: err},
		ImpactAggregates: &stubImpactAggregateStore{
			countFn: func(context.Context, impact.AggregateFilter) (impact.AggregateCount, error) {
				return impact.AggregateCount{}, err
			},
		},
		ContainerImageAggregates: &stubContainerImageAggStore{err: err},
		SBOMAttachmentAggregates: &stubSBOMAggStore{err: err},
		SecurityAlertAggregates:  &stubSecurityAlertAggStore{err: err},
		CollectorReadiness:       &stubCollectorReadinessSummaryStore{err: err},
		PostureTimeout:           DefaultPostureTimeout,
		Profile:                  querycontract.ProfileLocalAuthoritative,
		Logger:                   logger,
	}
}

func TestSecurityPostureLegFailuresAreObservable(t *testing.T) {
	cases := []struct {
		name    string
		err     error
		outcome string
		detail  string
	}{
		{name: "deadline", err: fmt.Errorf("neo4j read: %w", context.DeadlineExceeded), outcome: "timeout", detail: "timed out after 15s"},
		{name: "canceled", err: fmt.Errorf("pg read: %w", context.Canceled), outcome: "canceled", detail: "request canceled"},
		{name: "storage", err: errors.New("ERROR: permission denied for table fact_records (SQLSTATE 42501)"), outcome: "error", detail: "read failed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			harness := newPostureTelemetryHarness(t)
			var logBuf bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))
			h := failingPostureHandler(tc.err, logger)
			mux := http.NewServeMux()
			h.Mount(mux)
			req := httptest.NewRequest(http.MethodGet, "/api/v0/security/posture", nil)
			req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200 with omissions; body=%s", rec.Code, rec.Body.String())
			}
			var env struct {
				Truth *querycontract.TruthEnvelope `json:"truth"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
				t.Fatalf("decode: %v", err)
			}
			if env.Truth == nil {
				t.Fatal("missing truth envelope")
			}

			warns := map[string]map[string]any{}
			for _, record := range decodeLogRecords(t, &logBuf) {
				if record["level"] != "WARN" || record["msg"] != postureLegDegradedLogMessage {
					continue
				}
				leg, _ := record["leg"].(string)
				warns[leg] = record
			}
			counts := harness.legOutcomeCounts(t)
			spanErrors := harness.postureSpanLegErrors(t)

			for _, want := range nonFatalPostureLegs {
				wantDetail := want.subject + " " + tc.detail
				foundOmission := false
				for _, om := range env.Truth.Omissions {
					if om.Section == want.section && om.Detail == wantDetail {
						foundOmission = true
					}
				}
				if !foundOmission {
					t.Errorf("%s: omission %q/%q missing; got %+v", want.leg, want.section, wantDetail, env.Truth.Omissions)
				}
				record, ok := warns[want.leg]
				if !ok {
					t.Errorf("%s: no structured WARN %q logged", want.leg, postureLegDegradedLogMessage)
					continue
				}
				if record["outcome"] != tc.outcome {
					t.Errorf("%s: log outcome = %v, want %s", want.leg, record["outcome"], tc.outcome)
				}
				if _, ok := record["duration_seconds"].(float64); !ok {
					t.Errorf("%s: log duration_seconds = %v, want a number", want.leg, record["duration_seconds"])
				}
				if errText, _ := record["error"].(string); !strings.Contains(errText, tc.err.Error()) {
					t.Errorf("%s: log error = %q, want it to carry %q", want.leg, errText, tc.err.Error())
				}
				if got := counts[want.leg+"/"+tc.outcome]; got != 1 {
					t.Errorf("%s: outcome counter %s = %d, want 1 (all=%v)", want.leg, tc.outcome, got, counts)
				}
				if spanErrors[want.leg] != 1 {
					t.Errorf("%s: span exception events = %d, want 1 (all=%v)", want.leg, spanErrors[want.leg], spanErrors)
				}
			}
			for _, leg := range []string{"cloud_findings", "toxic_hosts"} {
				if got := counts[leg+"/ok"]; got != 1 {
					t.Errorf("%s: ok counter = %d, want 1 (all=%v)", leg, got, counts)
				}
			}
		})
	}
}

func TestSecurityPostureFatalLegFailureIsObservable(t *testing.T) {
	harness := newPostureTelemetryHarness(t)
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	readErr := fmt.Errorf("neo4j run: %w", context.DeadlineExceeded)
	h := &Handler{
		Neo4j: &stubPostureGraph{
			runFn: func(context.Context, string, map[string]any) ([]map[string]any, error) {
				return nil, readErr
			},
		},
		Profile: querycontract.ProfileLocalAuthoritative,
		Logger:  logger,
	}
	mux := http.NewServeMux()
	h.Mount(mux)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v0/security/posture", nil))
	if rec.Code == http.StatusOK {
		t.Fatalf("fatal cloud_findings failure returned 200; body=%s", rec.Body.String())
	}
	logged := false
	for _, record := range decodeLogRecords(t, &logBuf) {
		if record["msg"] == postureLegDegradedLogMessage && record["leg"] == "cloud_findings" && record["outcome"] == "timeout" && record["level"] == "WARN" {
			logged = true
		}
	}
	if !logged {
		t.Fatalf("no WARN for fatal cloud_findings timeout; log=%s", logBuf.String())
	}
	if got := harness.legOutcomeCounts(t)["cloud_findings/timeout"]; got != 1 {
		t.Fatalf("cloud_findings/timeout counter = %d, want 1", got)
	}
	if got := harness.postureSpanLegErrors(t)["cloud_findings"]; got != 1 {
		t.Fatalf("cloud_findings span exception events = %d, want 1", got)
	}
}

func TestSecurityPostureLegOutcomeCounterCoversOKAndNotConfigured(t *testing.T) {
	harness := newPostureTelemetryHarness(t)
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	h := &Handler{
		Neo4j:                    &stubPostureGraph{},
		ContainerImageAggregates: &stubContainerImageAggStore{count: supplychain.ContainerImageIdentityAggregateCount{TotalIdentities: 1, ByOutcome: map[string]int{"exact_digest": 1}}},
		Profile:                  querycontract.ProfileLocalAuthoritative,
		Logger:                   logger,
	}
	mux := http.NewServeMux()
	h.Mount(mux)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v0/security/posture", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	counts := harness.legOutcomeCounts(t)
	for _, key := range []string{
		"cloud_findings/ok", "toxic_hosts/ok", "container_images/ok", "k8s_coverage/ok", "iac_coverage/ok",
		"code_supply_chain/not_configured", "hardcoded_secrets/not_configured", "collector_readiness/not_configured",
		"sbom_attachments/not_configured", "security_alerts/not_configured",
	} {
		if counts[key] != 1 {
			t.Errorf("counter %s = %d, want 1 (all=%v)", key, counts[key], counts)
		}
	}
	if strings.Contains(logBuf.String(), postureLegDegradedLogMessage) {
		t.Fatalf("ok/not_configured legs must not log a degraded WARN; log=%s", logBuf.String())
	}
}

func TestClassifyPostureLegError(t *testing.T) {
	t.Parallel()
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	cases := []struct {
		name string
		ctx  context.Context
		err  error
		want string
	}{
		{name: "nil", ctx: context.Background(), err: nil, want: "ok"},
		{name: "wrapped deadline", ctx: context.Background(), err: fmt.Errorf("x: %w", context.DeadlineExceeded), want: "timeout"},
		{name: "wrapped cancel", ctx: context.Background(), err: fmt.Errorf("x: %w", context.Canceled), want: "canceled"},
		{name: "unwrapped driver error under canceled ctx", ctx: canceledCtx, err: errors.New("connection reset"), want: "canceled"},
		{name: "storage", ctx: context.Background(), err: errors.New("SQLSTATE 42501"), want: "error"},
	}
	for _, tc := range cases {
		if got := classifyPostureLegError(tc.ctx, tc.err); got != tc.want {
			t.Errorf("%s: classify = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestTruncatePostureLegError(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("x", 1000) + " SQLSTATE 42501"
	got := truncatePostureLegError(errors.New(long))
	if len([]rune(got)) > postureLegErrorMaxRunes+3 {
		t.Fatalf("truncated length = %d, want <= %d", len([]rune(got)), postureLegErrorMaxRunes+3)
	}
	if short := truncatePostureLegError(errors.New("SQLSTATE 42501")); short != "SQLSTATE 42501" {
		t.Fatalf("short error changed: %q", short)
	}
}
