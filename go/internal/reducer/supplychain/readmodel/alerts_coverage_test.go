// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import (
	"context"
	"io"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	pgsupply "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/readmodel"
	testlogging "github.com/eshu-hq/eshu/go/internal/testutil/logging"
)

// codeAlertEnvelope builds one code scanning fact carrying coverage stamps.
func codeAlertEnvelope(id string, coverage map[string]any) facts.Envelope {
	payload := map[string]any{
		"repository_id": "repository:r_1", "rule_id": "js/xss", "provider": "github",
		"provider_alert_number": 3, "provider_state": "open", "severity": "high",
	}
	for k, v := range coverage {
		payload[k] = v
	}
	return envelope(id, facts.SecurityAlertCodeScanningAlertFactKind, payload)
}

func TestProjectScanningAlertsAggregatesCoverage(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		envelopes []facts.Envelope
		whole     bool
		wantState string
		wantWhole bool
	}{
		{"all complete stamps prove complete", []facts.Envelope{
			codeAlertEnvelope("a1", map[string]any{"collection_coverage_state": "complete"}),
			codeAlertEnvelope("a2", map[string]any{"collection_coverage_state": "complete", "collection_pages_fetched": 2}),
		}, true, pgsupply.CoverageStateComplete, true},
		{"page capped is incomplete", []facts.Envelope{
			codeAlertEnvelope("a1", map[string]any{"collection_coverage_state": "complete", "collection_truncated": true}),
		}, true, pgsupply.CoverageStateIncomplete, true},
		{"incomplete stamp wins over complete", []facts.Envelope{
			codeAlertEnvelope("a1", map[string]any{"collection_coverage_state": "complete"}),
			codeAlertEnvelope("a2", map[string]any{"collection_coverage_state": "incomplete", "collection_incomplete_reasons": []any{"page_cap"}}),
		}, true, pgsupply.CoverageStateIncomplete, true},
		{"unstamped legacy stays unstamped", []facts.Envelope{
			codeAlertEnvelope("a1", nil),
		}, true, "", true},
		{"partial stamp coverage is incomplete", []facts.Envelope{
			codeAlertEnvelope("a1", map[string]any{"collection_coverage_state": "complete"}),
			codeAlertEnvelope("a2", nil),
		}, true, pgsupply.CoverageStateIncomplete, true},
		{"single partition is not whole generation", []facts.Envelope{
			codeAlertEnvelope("a1", map[string]any{"collection_coverage_state": "complete"}),
		}, false, pgsupply.CoverageStateComplete, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			writer := &recordingWriter{}
			_, err := NewProjector(writer, nil).ProjectScanningAlerts(context.Background(), ScanningAlertsRequest{
				ScopeID: "scope-1", GenerationID: "gen-1", Envelopes: tc.envelopes, WholeGeneration: tc.whole,
			})
			if err != nil {
				t.Fatalf("project: %v", err)
			}
			if len(writer.alerts) != 1 || len(writer.alerts[0].Coverage) != 1 {
				t.Fatalf("writes=%+v, want one write with one coverage entry", writer.alerts)
			}
			cov := writer.alerts[0].Coverage[0]
			if cov.State != tc.wantState || cov.WholeGeneration != tc.wantWhole || cov.AlertKind != pgsupply.AlertKindCodeScanning || cov.Provider != "github" {
				t.Fatalf("coverage = %+v, want state %q whole %v", cov, tc.wantState, tc.wantWhole)
			}
			if cov.QuarantineCount != 0 {
				t.Fatalf("QuarantineCount = %d, want 0", cov.QuarantineCount)
			}
		})
	}
}

func TestProjectScanningAlertsQuarantineBlocksSweepSignal(t *testing.T) {
	t.Parallel()
	writer := &recordingWriter{}
	bad := envelope("bad", facts.SecurityAlertSecretScanningAlertFactKind, map[string]any{
		"repository_id": "repository:r_1", "secret_type": "example_token", "secret": "must-not-pass",
	})
	result, err := NewProjector(writer, nil).ProjectScanningAlerts(context.Background(), ScanningAlertsRequest{
		ScopeID: "scope-1", GenerationID: "gen-1", WholeGeneration: true,
		Envelopes: []facts.Envelope{
			codeAlertEnvelope("a1", map[string]any{"collection_coverage_state": "complete"}),
			bad,
		},
	})
	if err != nil {
		t.Fatalf("project: %v", err)
	}
	if len(result.Quarantined) != 1 {
		t.Fatalf("quarantined = %+v, want the secret fact", result.Quarantined)
	}
	if len(writer.alerts) != 1 || len(writer.alerts[0].Coverage) == 0 {
		t.Fatalf("writes=%+v, want one write with coverage", writer.alerts)
	}
	cov := writer.alerts[0].Coverage[0]
	if cov.QuarantineCount != 1 {
		t.Fatalf("QuarantineCount = %d, want 1 so the store fails closed", cov.QuarantineCount)
	}
	if cov.State != pgsupply.CoverageStateIncomplete || !slices.Contains(cov.IncompleteReasons, "quarantined_facts_present") {
		t.Fatalf("coverage = %+v, want State=incomplete with quarantined_facts_present when facts quarantined", cov)
	}
}

// TestProjectScanningAlertsStampedSecretAlertQuarantinesAndBlocksSweep pins
// the pre-bump closed-world safety behavior (#12785, eshu-hq/eshu-sdk#136):
// under the pinned factschema v0.1.0-rc.27 closed-key decode, a secret
// scanning alert carrying collection_coverage_state quarantines (never drops
// silently) and its quarantine count blocks sweeping for the generation.
func TestProjectScanningAlertsStampedSecretAlertQuarantinesAndBlocksSweep(t *testing.T) {
	t.Parallel()
	writer := &recordingWriter{}
	stampedSecret := envelope("secret-stamped", facts.SecurityAlertSecretScanningAlertFactKind, map[string]any{
		"repository_id":             "repository:r_1",
		"secret_type":               "example_token",
		"collection_coverage_state": "complete",
	})
	result, err := NewProjector(writer, nil).ProjectScanningAlerts(context.Background(), ScanningAlertsRequest{
		ScopeID: "scope-1", GenerationID: "gen-1", WholeGeneration: true,
		Envelopes: []facts.Envelope{
			codeAlertEnvelope("a1", map[string]any{"collection_coverage_state": "complete"}),
			stampedSecret,
		},
	})
	if err != nil {
		t.Fatalf("project: %v", err)
	}
	if len(result.Quarantined) != 1 || result.Quarantined[0].FactID != "secret-stamped" {
		t.Fatalf("quarantined = %+v, want secret-stamped quarantined by closed-key decode", result.Quarantined)
	}
	if len(writer.alerts) != 1 || len(writer.alerts[0].Coverage) == 0 {
		t.Fatalf("writes=%+v, want one write with coverage", writer.alerts)
	}
	cov := writer.alerts[0].Coverage[0]
	if cov.QuarantineCount != 1 {
		t.Fatalf("QuarantineCount = %d, want 1 so the store fails closed", cov.QuarantineCount)
	}
	if cov.State != pgsupply.CoverageStateIncomplete || !slices.Contains(cov.IncompleteReasons, "quarantined_facts_present") {
		t.Fatalf("coverage = %+v, want State=incomplete with quarantined_facts_present", cov)
	}
}

func TestProjectScanningAlertsEmptyCompleteBypassesBuiltZero(t *testing.T) {
	t.Parallel()
	writer := &recordingWriter{}
	result, err := NewProjector(writer, nil).ProjectScanningAlerts(context.Background(), ScanningAlertsRequest{
		ScopeID: "scope-1", GenerationID: "gen-1", WholeGeneration: true,
		Coverage: []pgsupply.ScanningAlertCoverage{{
			Fence:     pgsupply.Fence{GenerationID: "gen-1", Token: 1, ObservedAt: observed},
			AlertKind: pgsupply.AlertKindCodeScanning, Provider: "github",
			State: pgsupply.CoverageStateComplete, WholeGeneration: true,
		}},
	})
	if err != nil {
		t.Fatalf("project: %v", err)
	}
	if result.Built != 0 {
		t.Fatalf("Built = %d, want 0", result.Built)
	}
	if len(writer.alerts) != 1 {
		t.Fatalf("writer calls = %d, want 1: proven-complete empty generation must reach the store to sweep", len(writer.alerts))
	}
}

func TestProjectScanningAlertsEmptyWithoutCompleteSignalSkipsWriter(t *testing.T) {
	t.Parallel()
	writer := &recordingWriter{}
	if _, err := NewProjector(writer, nil).ProjectScanningAlerts(context.Background(), ScanningAlertsRequest{
		ScopeID: "scope-1", GenerationID: "gen-1",
	}); err != nil {
		t.Fatalf("project: %v", err)
	}
	if len(writer.alerts) != 0 {
		t.Fatalf("writer calls = %d, want 0 for an empty unstamped generation", len(writer.alerts))
	}
}

func TestProjectScanningAlertsPagesFetchedReasonsAndCoverageProvesComplete(t *testing.T) {
	t.Parallel()

	writer := &recordingWriter{}
	_, err := NewProjector(writer, nil).ProjectScanningAlerts(context.Background(), ScanningAlertsRequest{
		ScopeID: "scope-1", GenerationID: "gen-1", WholeGeneration: true,
		Envelopes: []facts.Envelope{
			codeAlertEnvelope("a1", map[string]any{"collection_coverage_state": "complete", "collection_pages_fetched": 2}),
			codeAlertEnvelope("a2", map[string]any{"collection_coverage_state": "complete", "collection_pages_fetched": 5, "collection_incomplete_reasons": []any{"  ", "page_cap"}}),
			codeAlertEnvelope("a3", map[string]any{"collection_coverage_state": "complete", "collection_pages_fetched": 3}),
		},
	})
	if err != nil {
		t.Fatalf("project: %v", err)
	}
	cov := writer.alerts[0].Coverage[0]
	if cov.PagesFetched == nil || *cov.PagesFetched != 5 {
		t.Fatalf("PagesFetched = %v, want 5", cov.PagesFetched)
	}
	if !slices.Equal(cov.IncompleteReasons, []string{"page_cap"}) {
		t.Fatalf("IncompleteReasons = %v, want [page_cap] (blank trimmed)", cov.IncompleteReasons)
	}

	base := pgsupply.ScanningAlertCoverage{
		Fence:     pgsupply.Fence{GenerationID: "gen-1", Token: 1, ObservedAt: observed},
		AlertKind: pgsupply.AlertKindCodeScanning, Provider: "github",
		State: pgsupply.CoverageStateComplete, WholeGeneration: true,
	}
	if !coverageProvesComplete([]pgsupply.ScanningAlertCoverage{base}) {
		t.Fatal("base verdict must prove complete")
	}
	for _, tc := range []struct {
		name   string
		mutate func(*pgsupply.ScanningAlertCoverage)
	}{
		{"wrong state", func(v *pgsupply.ScanningAlertCoverage) { v.State = pgsupply.CoverageStateIncomplete }},
		{"truncated", func(v *pgsupply.ScanningAlertCoverage) { v.Truncated = true }},
		{"incomplete reasons", func(v *pgsupply.ScanningAlertCoverage) { v.IncompleteReasons = []string{"page_cap"} }},
		{"not whole generation", func(v *pgsupply.ScanningAlertCoverage) { v.WholeGeneration = false }},
		{"quarantined", func(v *pgsupply.ScanningAlertCoverage) { v.QuarantineCount = 1 }},
		{"empty provider", func(v *pgsupply.ScanningAlertCoverage) { v.Provider = "" }},
	} {
		v := base
		tc.mutate(&v)
		if coverageProvesComplete([]pgsupply.ScanningAlertCoverage{v}) {
			t.Fatalf("coverageProvesComplete(%s) = true, want false", tc.name)
		}
	}
}

type sweepResultWriter struct {
	recordingWriter
	result pgsupply.WriteResult
}

func (w *sweepResultWriter) UpsertScanningAlerts(_ context.Context, write pgsupply.ScanningAlertWrite) (pgsupply.WriteResult, error) {
	w.alerts = append(w.alerts, write)
	return w.result, nil
}

func TestProjectScanningAlertsLogsSweepAndLegacyRetained(t *testing.T) {
	for _, tc := range []struct {
		name       string
		swept      int64
		legacy     int64
		wantLogged bool
	}{
		{"neither", 0, 0, false},
		{"swept only", 2, 0, true},
		{"legacy only", 0, 3, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			buf := testlogging.CaptureSlogDefault(t, func(w io.Writer) slog.Handler {
				return slog.NewTextHandler(w, nil)
			})

			writer := &sweepResultWriter{
				result: pgsupply.WriteResult{Tables: map[string]pgsupply.TableResult{
					pgsupply.TableSecurityScanningAlerts: {Swept: tc.swept, LegacyRetained: tc.legacy},
				}},
			}
			_, err := NewProjector(writer, nil).ProjectScanningAlerts(context.Background(), ScanningAlertsRequest{
				ScopeID: "scope-1", GenerationID: "gen-1", WholeGeneration: true,
				Envelopes: []facts.Envelope{codeAlertEnvelope("a1", map[string]any{"collection_coverage_state": "complete"})},
			})
			if err != nil {
				t.Fatalf("project: %v", err)
			}
			got := strings.Contains(buf.String(), "scanning alert coverage sweep applied")
			if got != tc.wantLogged {
				t.Fatalf("logged=%v, want %v (buf=%q)", got, tc.wantLogged, buf.String())
			}
		})
	}
}
