// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	pgsupply "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/readmodel"
)

func scanningCoverageEnvelope(id, alertKind, provider, state string, truncated bool, extra map[string]any) facts.Envelope {
	payload := map[string]any{
		"alert_kind":                alertKind,
		"provider":                  provider,
		"collection_coverage_state": state,
		"collection_truncated":      truncated,
	}
	for k, v := range extra {
		payload[k] = v
	}
	return envelope(id, facts.SecurityAlertScanningCoverageFactKind, payload)
}

func TestProjectScanningAlertsExplicitCoverageZeroAlertAndMixed(t *testing.T) {
	t.Parallel()

	t.Run("literal zero-alert generation with complete scanning_coverage writes complete verdict", func(t *testing.T) {
		t.Parallel()
		writer := &recordingWriter{}
		covEnv := scanningCoverageEnvelope("cov-1", "code_scanning", "github_code_scanning", "complete", false, map[string]any{
			"collection_pages_fetched": int64(1),
			"collection_state_filter":  "all",
			"source_freshness":         "active",
			"alert_count":              int64(0),
		})
		res, err := NewProjector(writer, nil).ProjectScanningAlerts(context.Background(), ScanningAlertsRequest{
			ScopeID: "scope-1", GenerationID: "gen-1", WholeGeneration: true, Envelopes: []facts.Envelope{covEnv},
		})
		if err != nil {
			t.Fatalf("project: %v", err)
		}
		if res.Built != 0 || len(res.Quarantined) != 0 {
			t.Fatalf("Built=%d Quarantined=%+v, want 0/0", res.Built, res.Quarantined)
		}
		if len(writer.alerts) != 1 || len(writer.alerts[0].Alerts) != 0 || len(writer.alerts[0].Deletions) != 0 || len(writer.alerts[0].Coverage) != 1 {
			t.Fatalf("writes = %+v, want 1 write with 0 alerts and 1 coverage verdict", writer.alerts)
		}
		cov := writer.alerts[0].Coverage[0]
		if cov.AlertKind != pgsupply.AlertKindCodeScanning || cov.Provider != "github_code_scanning" ||
			cov.State != pgsupply.CoverageStateComplete || cov.Truncated || !cov.WholeGeneration ||
			cov.PagesFetched == nil || *cov.PagesFetched != 1 || cov.StateFilter != "all" ||
			cov.SourceFreshness != "active" || cov.QuarantineCount != 0 {
			t.Fatalf("coverage = %+v, want complete code_scanning verdict", cov)
		}
	})

	t.Run("mixed generation with code alerts and secret zero-alert complete coverage", func(t *testing.T) {
		t.Parallel()
		writer := &recordingWriter{}
		codeAlert := codeAlertEnvelope("a1", map[string]any{"collection_coverage_state": "complete", "source_freshness": "active"})
		secretCov := scanningCoverageEnvelope("cov-secret", "secret_scanning", "github_secret_scanning", "complete", false, map[string]any{
			"collection_pages_fetched": int64(1),
			"collection_state_filter":  "all",
			"source_freshness":         "active",
			"alert_count":              int64(0),
		})
		res, err := NewProjector(writer, nil).ProjectScanningAlerts(context.Background(), ScanningAlertsRequest{
			ScopeID: "scope-1", GenerationID: "gen-1", WholeGeneration: true, Envelopes: []facts.Envelope{codeAlert, secretCov},
		})
		if err != nil {
			t.Fatalf("project: %v", err)
		}
		if res.Built != 1 || len(res.Quarantined) != 0 || len(writer.alerts) != 1 || len(writer.alerts[0].Coverage) != 2 {
			t.Fatalf("res=%+v writes=%+v, want Built=1 and 2 coverage verdicts", res, writer.alerts)
		}
		byKind := map[string]pgsupply.ScanningAlertCoverage{}
		for _, c := range writer.alerts[0].Coverage {
			byKind[c.AlertKind] = c
		}
		if byKind[pgsupply.AlertKindCodeScanning].State != pgsupply.CoverageStateComplete ||
			byKind[pgsupply.AlertKindSecretScanning].State != pgsupply.CoverageStateComplete {
			t.Fatalf("coverage by kind = %+v, want both complete", byKind)
		}
	})
}

func TestProjectScanningAlertsExplicitCoverageFailClosedAndMerge(t *testing.T) {
	t.Parallel()

	t.Run("unavailable incomplete and truncated explicit coverage fail closed", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name        string
			env         facts.Envelope
			wantTrunc   bool
			wantReasons []string
		}{
			{
				name: "unavailable",
				env: scanningCoverageEnvelope("cov-unavail", "code_scanning", "github_code_scanning", "incomplete", false, map[string]any{
					"collection_incomplete_reasons": []string{"code_scanning_unavailable"},
					"source_freshness":              "partial",
				}),
				wantReasons: []string{"code_scanning_unavailable"},
			},
			{
				name: "truncated overrides complete",
				env: scanningCoverageEnvelope("cov-trunc", "secret_scanning", "github_secret_scanning", "complete", true, map[string]any{
					"collection_incomplete_reasons": []string{"secret_scanning_page_limit_reached"},
				}),
				wantTrunc:   true,
				wantReasons: []string{"secret_scanning_page_limit_reached"},
			},
			{
				name: "reasons override complete",
				env: scanningCoverageEnvelope("cov-reason", "code_scanning", "github_code_scanning", "complete", false, map[string]any{
					"collection_incomplete_reasons": []string{"partial_org_fanout"},
				}),
				wantReasons: []string{"partial_org_fanout"},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				writer := &recordingWriter{}
				res, err := NewProjector(writer, nil).ProjectScanningAlerts(context.Background(), ScanningAlertsRequest{
					ScopeID: "scope-1", GenerationID: "gen-1", WholeGeneration: true, Envelopes: []facts.Envelope{tc.env},
				})
				if err != nil {
					t.Fatalf("project: %v", err)
				}
				if res.Built != 0 || len(writer.alerts) != 1 || len(writer.alerts[0].Coverage) != 1 {
					t.Fatalf("res=%+v writes=%+v, want 1 incomplete coverage verdict", res, writer.alerts)
				}
				cov := writer.alerts[0].Coverage[0]
				if cov.State != pgsupply.CoverageStateIncomplete || cov.Truncated != tc.wantTrunc || !slices.Equal(cov.IncompleteReasons, tc.wantReasons) {
					t.Fatalf("coverage = %+v, want incomplete trunc=%v reasons=%v", cov, tc.wantTrunc, tc.wantReasons)
				}
			})
		}
	})

	t.Run("tombstoned explicit coverage never proves completeness", func(t *testing.T) {
		t.Parallel()
		tomb := scanningCoverageEnvelope("cov-tomb", "code_scanning", "github_code_scanning", "complete", false, nil)
		tomb.IsTombstone = true
		writer := &recordingWriter{}
		res, err := NewProjector(writer, nil).ProjectScanningAlerts(context.Background(), ScanningAlertsRequest{
			ScopeID: "scope-1", GenerationID: "gen-1", WholeGeneration: true, Envelopes: []facts.Envelope{tomb},
		})
		if err != nil {
			t.Fatalf("project: %v", err)
		}
		if res.Built != 0 || len(res.Quarantined) != 0 || len(writer.alerts) != 0 {
			t.Fatalf("tombstoned coverage-only: res=%+v writes=%+v, want 0 writes and 0 quarantined", res, writer.alerts)
		}
	})

	t.Run("quarantined explicit coverage downgrades sibling verdicts and skips empty write alone", func(t *testing.T) {
		t.Parallel()
		bad := scanningCoverageEnvelope("cov-bad", "secret_scanning", "github_secret_scanning", "complete", false, map[string]any{
			"undeclared_secret": "must-quarantine",
		})
		soloWriter := &recordingWriter{}
		soloRes, err := NewProjector(soloWriter, nil).ProjectScanningAlerts(context.Background(), ScanningAlertsRequest{
			ScopeID: "scope-1", GenerationID: "gen-1", WholeGeneration: true, Envelopes: []facts.Envelope{bad},
		})
		if err != nil {
			t.Fatalf("project solo bad: %v", err)
		}
		if len(soloRes.Quarantined) != 1 || len(soloWriter.alerts) != 0 {
			t.Fatalf("solo bad: quarantined=%+v writes=%d, want 1/0", soloRes.Quarantined, len(soloWriter.alerts))
		}
		good := scanningCoverageEnvelope("cov-good", "code_scanning", "github_code_scanning", "complete", false, nil)
		pairWriter := &recordingWriter{}
		pairRes, err := NewProjector(pairWriter, nil).ProjectScanningAlerts(context.Background(), ScanningAlertsRequest{
			ScopeID: "scope-1", GenerationID: "gen-1", WholeGeneration: true, Envelopes: []facts.Envelope{good, bad},
		})
		if err != nil {
			t.Fatalf("project pair: %v", err)
		}
		if len(pairRes.Quarantined) != 1 || len(pairWriter.alerts) != 1 || len(pairWriter.alerts[0].Coverage) != 1 {
			t.Fatalf("pair: quarantined=%+v writes=%+v", pairRes.Quarantined, pairWriter.alerts)
		}
		cov := pairWriter.alerts[0].Coverage[0]
		if cov.State != pgsupply.CoverageStateIncomplete || cov.QuarantineCount != 1 || !slices.Contains(cov.IncompleteReasons, "quarantined_facts_present") {
			t.Fatalf("sibling coverage = %+v, want incomplete with quarantined_facts_present", cov)
		}
	})

	t.Run("merge explicit coverage with alerts in same group respects fail-closed rules and metadata", func(t *testing.T) {
		t.Parallel()
		// 1. Unstamped alert + complete explicit coverage -> incomplete with unstamped_alerts_present.
		w1 := &recordingWriter{}
		_, err := NewProjector(w1, nil).ProjectScanningAlerts(context.Background(), ScanningAlertsRequest{
			ScopeID: "scope-1", GenerationID: "gen-1", WholeGeneration: true,
			Envelopes: []facts.Envelope{
				codeAlertEnvelope("a1", nil),
				scanningCoverageEnvelope("c1", "code_scanning", "github", "complete", false, nil),
			},
		})
		if err != nil {
			t.Fatalf("unstamped+explicit: %v", err)
		}
		c1 := w1.alerts[0].Coverage[0]
		if c1.State != pgsupply.CoverageStateIncomplete || !slices.Equal(c1.IncompleteReasons, []string{"unstamped_alerts_present"}) {
			t.Fatalf("unstamped+explicit = %+v, want incomplete with unstamped_alerts_present", c1)
		}

		// 2. Complete alert + complete explicit coverage -> complete; max fence, max pages, partial freshness wins over active in both orders.
		later := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
		alertActive := codeAlertEnvelope("a2", map[string]any{
			"collection_coverage_state": "complete",
			"collection_pages_fetched":  int64(2),
			"source_freshness":          "active",
		})
		covPartial := scanningCoverageEnvelope("c2", "code_scanning", "github", "complete", false, map[string]any{
			"collection_pages_fetched": int64(5),
			"collection_state_filter":  "all",
			"source_freshness":         "partial",
		})
		covPartial.FencingToken = 9
		covPartial.ObservedAt = later

		for _, tc := range []struct {
			name string
			envs []facts.Envelope
		}{
			{"active then partial", []facts.Envelope{alertActive, covPartial}},
			{"partial then active", []facts.Envelope{covPartial, alertActive}},
		} {
			w := &recordingWriter{}
			if _, err := NewProjector(w, nil).ProjectScanningAlerts(context.Background(), ScanningAlertsRequest{
				ScopeID: "scope-1", GenerationID: "gen-1", WholeGeneration: true, Envelopes: tc.envs,
			}); err != nil {
				t.Fatalf("%s: %v", tc.name, err)
			}
			got := w.alerts[0].Coverage[0]
			if got.State != pgsupply.CoverageStateComplete || got.Token != 9 || !got.ObservedAt.Equal(later) ||
				got.PagesFetched == nil || *got.PagesFetched != 5 || got.StateFilter != "all" || got.SourceFreshness != "partial" {
				t.Fatalf("%s coverage = %+v, want complete token=9 observed=%v pages=5 filter=all freshness=partial", tc.name, got, later)
			}
		}

		// 3. Complete alert + incomplete explicit coverage -> incomplete (even without reasons).
		w3 := &recordingWriter{}
		if _, err := NewProjector(w3, nil).ProjectScanningAlerts(context.Background(), ScanningAlertsRequest{
			ScopeID: "scope-1", GenerationID: "gen-1", WholeGeneration: true,
			Envelopes: []facts.Envelope{
				codeAlertEnvelope("a3", map[string]any{"collection_coverage_state": "complete"}),
				scanningCoverageEnvelope("c3", "code_scanning", "github", "incomplete", false, nil),
			},
		}); err != nil {
			t.Fatalf("complete alert + incomplete explicit: %v", err)
		}
		if got := w3.alerts[0].Coverage[0]; got.State != pgsupply.CoverageStateIncomplete {
			t.Fatalf("complete+incomplete = %+v, want incomplete", got)
		}

		// 4. Incomplete alert + complete explicit coverage -> incomplete.
		w4 := &recordingWriter{}
		if _, err := NewProjector(w4, nil).ProjectScanningAlerts(context.Background(), ScanningAlertsRequest{
			ScopeID: "scope-1", GenerationID: "gen-1", WholeGeneration: true,
			Envelopes: []facts.Envelope{
				codeAlertEnvelope("a4", map[string]any{"collection_coverage_state": "incomplete"}),
				scanningCoverageEnvelope("c4", "code_scanning", "github", "complete", false, nil),
			},
		}); err != nil {
			t.Fatalf("incomplete alert + complete explicit: %v", err)
		}
		if got := w4.alerts[0].Coverage[0]; got.State != pgsupply.CoverageStateIncomplete {
			t.Fatalf("incomplete+complete = %+v, want incomplete", got)
		}

		// 5. ScanningAlertFactKinds includes SecurityAlertScanningCoverageFactKind.
		if !slices.Contains(ScanningAlertFactKinds(), facts.SecurityAlertScanningCoverageFactKind) {
			t.Fatalf("ScanningAlertFactKinds() = %v, want %q included", ScanningAlertFactKinds(), facts.SecurityAlertScanningCoverageFactKind)
		}
	})
}
