// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package progress

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/security/remediation"
)

func testEscapedEnvelopeBytes(t *testing.T, resp Response, truth *querycontract.TruthEnvelope) int {
	t.Helper()
	compact, err := json.Marshal(querycontract.ResponseEnvelope{Data: resp, Truth: truth})
	if err != nil {
		t.Fatalf("marshal compact envelope: %v", err)
	}
	escaped, err := json.Marshal(string(compact))
	if err != nil {
		t.Fatalf("marshal escaped envelope string: %v", err)
	}
	return len(escaped)
}

func TestFitResponseBudgetTrimsWarningsFirstAndBudgetsEscapedMCPBytes(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)

	t.Run("trims scan_lapse_warnings before primary sections so deltas and tickets are not starved", func(t *testing.T) {
		t.Parallel()

		deltas := make([]remediation.FindingDelta, 25)
		for i := range deltas {
			deltas[i] = remediation.FindingDelta{
				Identity: remediation.FindingIdentity{
					Provider: "aws", SourceService: "inspector2", AccountID: "123456789012",
					Region: "us-east-1", ResourceType: "AWS_EC2_INSTANCE",
					ResourceID: fmt.Sprintf("i-delta-%04d", i), CVEID: fmt.Sprintf("CVE-2026-%04d", i),
					PackageName: "openssl", FindingKey: fmt.Sprintf("fk-%04d", i),
				},
				Classification: remediation.DeltaPatchedOnActive,
				Severity:       "CRITICAL",
				ScanStatus:     "ACTIVE",
				Reason:         "verified_patched_on_active_resource",
			}
		}
		verdicts := make([]remediation.TicketVerification, 20)
		for i := range verdicts {
			verdicts[i] = remediation.TicketVerification{
				WorkItemKey:   fmt.Sprintf("SEC-%04d", i),
				ProjectKey:    "SEC",
				Title:         fmt.Sprintf("Patch critical CVE-%04d across fleet", i),
				Status:        "In Progress",
				Verdict:       remediation.VerdictInProgressActive,
				VerdictReason: "open findings remain within active remediation window",
			}
		}
		unticketed := make([]remediation.UnticketedExposure, 20)
		for i := range unticketed {
			unticketed[i] = remediation.UnticketedExposure{
				AccountID: "123456789012", Region: "us-east-1", ResourceType: "AWS_EC2_INSTANCE",
				ResourceID: fmt.Sprintf("i-unticketed-%04d", i), CriticalCount: 3, HighCount: 5,
				Verdict: remediation.VerdictUnassigned, Reason: "no assigned work item covers resource",
			}
		}
		warnings := make([]remediation.ScanLapseWarning, 1800)
		for i := range warnings {
			warnings[i] = remediation.ScanLapseWarning{
				AccountID: "123456789012", Region: "us-east-1",
				ResourceID: fmt.Sprintf("i-lapsed-%05d", i),
				Scope:      "aws/inspector2/us-east-1/AWS_EC2_INSTANCE",
				ScanStatus: "INACTIVE", Reason: "scan_status_inactive",
				LastScannedAt: &now, AffectedFindingsCount: 2,
			}
		}

		resp := Response{
			ByAccount:           []remediation.AccountRollup{{AccountID: "123456789012", ScanLapsed: true}},
			ByResourceType:      []remediation.ResourceTypeRollup{},
			BySeverity:          []remediation.SeverityRollup{},
			Deltas:              deltas,
			ScanLapseWarnings:   warnings,
			TicketVerdicts:      verdicts,
			UnticketedExposures: unticketed,
		}
		truth := querycontract.BuildTruthEnvelope(querycontract.ProfileProduction, CapabilityRemediationProgress, querycontract.TruthBasisSemanticFacts, "test")

		got, gotTruth := fitResponseBudget(resp, truth)
		if len(got.Deltas) != len(deltas) {
			t.Fatalf("deltas starved: got %d, want %d", len(got.Deltas), len(deltas))
		}
		if len(got.TicketVerdicts) != len(verdicts) {
			t.Fatalf("ticket_verdicts starved: got %d, want %d", len(got.TicketVerdicts), len(verdicts))
		}
		if len(got.UnticketedExposures) != len(unticketed) {
			t.Fatalf("unticketed_exposures starved: got %d, want %d", len(got.UnticketedExposures), len(unticketed))
		}
		if len(got.ScanLapseWarnings) >= len(warnings) {
			t.Fatalf("scan_lapse_warnings not trimmed: got %d, orig %d", len(got.ScanLapseWarnings), len(warnings))
		}
		if !got.ScanLapseWarningsTruncated || got.TotalScanLapseWarnings != len(warnings) {
			t.Fatalf("expected warning truncation metadata: truncated=%v total=%d want=%d",
				got.ScanLapseWarningsTruncated, got.TotalScanLapseWarnings, len(warnings))
		}
		if !got.Truncated || !got.ReportTruth.PartialOrTruncated || gotTruth == nil || !gotTruth.Truncated {
			t.Fatalf("expected Truncated=true on response and truth: resp=%v reportTruth=%v truth=%+v",
				got.Truncated, got.ReportTruth.PartialOrTruncated, gotTruth)
		}
		sawWarningOmission := false
		for _, om := range gotTruth.Omissions {
			if om.Section == "scan_lapse_warnings" && om.Detail == "response_byte_budget" && om.Total == len(warnings) {
				sawWarningOmission = true
			}
			if om.Section == "deltas" || om.Section == "ticket_verdicts" || om.Section == "unticketed_exposures" {
				t.Fatalf("unexpected primary-section omission %+v when trimming warnings sufficed", om)
			}
		}
		if !sawWarningOmission {
			t.Fatalf("missing scan_lapse_warnings omission in %+v", gotTruth.Omissions)
		}
		if escapedBytes := testEscapedEnvelopeBytes(t, got, gotTruth); escapedBytes >= MaxResponseBytes-2048 {
			t.Fatalf("escaped MCP ResourceOnly bytes = %d, want < %d", escapedBytes, MaxResponseBytes-2048)
		}
	})

	t.Run("accounts for JSON-string escaping near the 256 KiB ceiling", func(t *testing.T) {
		t.Parallel()

		// Build a quote-dense payload whose compact raw JSON sits around ~245 KiB
		// (< 260,096) while JSON-string-escaped Resource.Text inflates past 262,144.
		warnings := make([]remediation.ScanLapseWarning, 1120)
		for i := range warnings {
			warnings[i] = remediation.ScanLapseWarning{
				AccountID: "123456789012", Region: "us-east-1",
				ResourceID: fmt.Sprintf("i-dense-%05d", i),
				Scope:      "aws/inspector2/us-east-1/AWS_EC2_INSTANCE",
				ScanStatus: "INACTIVE", Reason: "scan_status_inactive",
				AffectedFindingsCount: 1,
			}
		}
		resp := Response{
			ByAccount:           []remediation.AccountRollup{},
			ByResourceType:      []remediation.ResourceTypeRollup{},
			BySeverity:          []remediation.SeverityRollup{},
			Deltas:              []remediation.FindingDelta{},
			ScanLapseWarnings:   warnings,
			TicketVerdicts:      []remediation.TicketVerification{},
			UnticketedExposures: []remediation.UnticketedExposure{},
		}
		truth := querycontract.BuildTruthEnvelope(querycontract.ProfileProduction, CapabilityRemediationProgress, querycontract.TruthBasisSemanticFacts, "test")

		rawCompact, err := json.Marshal(querycontract.ResponseEnvelope{Data: resp, Truth: truth})
		if err != nil {
			t.Fatalf("marshal compact: %v", err)
		}
		rawEscaped := testEscapedEnvelopeBytes(t, resp, truth)
		if len(rawCompact) >= MaxResponseBytes-2048 || rawEscaped <= MaxResponseBytes {
			t.Fatalf("test fixture must sit in raw-vs-escaped cliff: compact=%d escaped=%d", len(rawCompact), rawEscaped)
		}

		got, gotTruth := fitResponseBudget(resp, truth)
		if escapedBytes := testEscapedEnvelopeBytes(t, got, gotTruth); escapedBytes >= MaxResponseBytes-2048 {
			t.Fatalf("fitted escaped bytes = %d, want < %d", escapedBytes, MaxResponseBytes-2048)
		}
		if !got.Truncated || gotTruth == nil || !gotTruth.Truncated {
			t.Fatalf("expected truncation for escaping cliff: resp=%v truth=%+v", got.Truncated, gotTruth)
		}
	})

	t.Run("handler forwards DefaultMaxScanLapseWarnings and preserves service TotalScanLapseWarnings", func(t *testing.T) {
		t.Parallel()

		eval := &stubEvaluator{
			report: remediation.ProgressReport{
				ScanLapseWarnings: []remediation.ScanLapseWarning{{
					AccountID: "123456789012", Region: "us-east-1", ResourceID: "i-001",
					Scope: "aws/inspector2/us-east-1/AWS_EC2_INSTANCE", Reason: "scan_status_inactive",
				}},
				TotalScanLapseWarnings:     500,
				ScanLapseWarningsTruncated: true,
				Truncated:                  true,
				Truth: remediation.TruthMetadata{
					BaselineAvailable:  true,
					CurrentMode:        "live",
					ScanLapseDetected:  true,
					PartialOrTruncated: true,
					TruncationReasons:  []string{"scan_lapse_warnings_limit_reached"},
					EvaluatedAt:        now,
				},
			},
		}
		mux := http.NewServeMux()
		(&Handler{Service: eval, Profile: querycontract.ProfileProduction}).Mount(mux)

		req := httptest.NewRequest(http.MethodGet, "/api/v0/security/remediation/progress", nil)
		req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
		}
		if eval.lastReq.MaxScanLapseWarnings != DefaultMaxScanLapseWarnings {
			t.Fatalf("MaxScanLapseWarnings = %d, want %d", eval.lastReq.MaxScanLapseWarnings, DefaultMaxScanLapseWarnings)
		}
		var env struct {
			Data  Response                     `json:"data"`
			Truth *querycontract.TruthEnvelope `json:"truth"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if env.Data.TotalScanLapseWarnings != 500 || !env.Data.ScanLapseWarningsTruncated {
			t.Fatalf("warning metadata = (total=%d trunc=%v), want (500, true)",
				env.Data.TotalScanLapseWarnings, env.Data.ScanLapseWarningsTruncated)
		}
		sawLimitOmission := false
		for _, om := range env.Truth.Omissions {
			if om.Section == "truncation" && om.Detail == "scan_lapse_warnings_limit_reached" && om.Total == 500 {
				sawLimitOmission = true
			}
		}
		if !sawLimitOmission {
			t.Fatalf("expected scan_lapse_warnings_limit_reached omission with Total=500, got %+v", env.Truth.Omissions)
		}
	})

	t.Run("handler honors limit param and rejects out-of-range limit", func(t *testing.T) {
		t.Parallel()

		eval := &stubEvaluator{report: remediation.ProgressReport{Truth: remediation.TruthMetadata{EvaluatedAt: now}}}
		mux := http.NewServeMux()
		(&Handler{Service: eval, Profile: querycontract.ProfileProduction}).Mount(mux)

		req := httptest.NewRequest(http.MethodGet, "/api/v0/security/remediation/progress?limit=7", nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("limit=7 status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		if eval.lastReq.MaxDeltas != 7 || eval.lastReq.MaxTickets != 7 {
			t.Fatalf("MaxDeltas=%d MaxTickets=%d, want 7 and 7", eval.lastReq.MaxDeltas, eval.lastReq.MaxTickets)
		}
		for _, bad := range []string{"0", "-1", "501", "abc"} {
			req = httptest.NewRequest(http.MethodGet, "/api/v0/security/remediation/progress?limit="+bad, nil)
			rec = httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("limit=%s status = %d, want 400; body=%s", bad, rec.Code, rec.Body.String())
			}
		}
	})
}
