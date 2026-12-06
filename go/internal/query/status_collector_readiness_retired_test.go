// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	statuspkg "github.com/eshu-hq/eshu/go/internal/status"
	"github.com/eshu-hq/eshu/go/internal/status/collector"
)

// TestCollectorReadinessRetiredDisabledLegacyNotBlockingAndRedactedForScoped
// pins #12218 on GET /api/v0/status/collector-readiness: when a retired disabled
// legacy instance coexists with an enabled active instance of the same family,
// the active instance stays implemented with retired historical metadata on
// unscoped requests, and scoped callers see retired_disabled_count without
// leaking any instance_id.
func TestCollectorReadinessRetiredDisabledLegacyNotBlockingAndRedactedForScoped(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 6, 15, 0, 0, 0, time.UTC)
	retiredAt := now.Add(-48 * time.Hour)
	const retiredID = "collector-aws-retired-legacy"
	const activeID = "ext-aws-satellite"
	reader := fakeStatusReader{snapshot: statuspkg.RawSnapshot{
		AsOf: now,
		Coordinator: &statuspkg.CoordinatorSnapshot{
			CollectorInstances: []collector.InstanceSummary{
				{
					InstanceID: retiredID, CollectorKind: "aws", Mode: "claim",
					Enabled: false, ClaimsEnabled: false, DeactivatedAt: retiredAt,
					LastObservedAt: retiredAt, UpdatedAt: retiredAt,
				},
				{
					InstanceID: activeID, CollectorKind: "aws", Mode: "claim",
					Enabled: true, ClaimsEnabled: true,
					LastObservedAt: now.Add(-2 * time.Minute), UpdatedAt: now.Add(-2 * time.Minute),
				},
				{
					InstanceID: "collector-sbom-only-disabled", CollectorKind: "sbom_attestation", Mode: "claim",
					Enabled: false, ClaimsEnabled: false, DeactivatedAt: retiredAt,
					LastObservedAt: retiredAt, UpdatedAt: retiredAt,
				},
			},
		},
		CollectorFactEvidence: []collector.FactEvidence{{
			InstanceID: activeID, CollectorKind: "aws", EvidenceSource: "reducer_facts",
			SourceSystems: []string{"aws"}, ObservationCount: 15,
			LastObservedAt: now.Add(-time.Minute), UpdatedAt: now.Add(-time.Minute),
		}},
	}}

	handler := &StatusHandler{StatusReader: reader}
	mux := http.NewServeMux()
	handler.Mount(mux)

	doAs := func(scoped bool) []byte {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/v0/status/collector-readiness", nil)
		if scoped {
			req = req.WithContext(ContextWithAuthContext(req.Context(),
				AuthContext{Mode: AuthModeScoped, TenantID: "tenant-a", WorkspaceID: "workspace-a"}))
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		return rec.Body.Bytes()
	}

	unscopedBody := doAs(false)
	var unscopedPayload struct {
		Readiness []map[string]any `json:"readiness"`
	}
	if err := json.Unmarshal(unscopedBody, &unscopedPayload); err != nil {
		t.Fatalf("json.Unmarshal(unscoped) error = %v", err)
	}
	var awsRows []map[string]any
	var sbomRows []map[string]any
	for _, entry := range unscopedPayload.Readiness {
		switch entry["collector_kind"] {
		case "aws":
			awsRows = append(awsRows, entry)
		case "sbom_attestation":
			sbomRows = append(sbomRows, entry)
		}
	}
	if len(awsRows) != 1 {
		t.Fatalf("unscoped aws readiness rows = %d, want 1 (no blocking disabled legacy row): %#v", len(awsRows), awsRows)
	}
	aws := awsRows[0]
	if aws["instance_id"] != activeID || aws["promotion_state"] != collector.PromotionImplemented {
		t.Fatalf("unscoped aws = %#v, want %s implemented", aws, activeID)
	}
	if aws["retired_disabled_count"] != float64(1) {
		t.Fatalf("unscoped aws retired_disabled_count = %v, want 1", aws["retired_disabled_count"])
	}
	retired, ok := aws["retired_disabled_instances"].([]any)
	if !ok || len(retired) != 1 || retired[0].(map[string]any)["instance_id"] != retiredID {
		t.Fatalf("unscoped aws retired_disabled_instances = %#v, want [%s]", aws["retired_disabled_instances"], retiredID)
	}
	if len(sbomRows) != 1 || sbomRows[0]["promotion_state"] != collector.PromotionDisabled {
		t.Fatalf("all-disabled sbom_attestation rows = %#v, want single disabled row", sbomRows)
	}

	scopedBody := doAs(true)
	if strings.Contains(string(scopedBody), retiredID) || strings.Contains(string(scopedBody), activeID) {
		t.Fatalf("scoped collector readiness leaked instance id: %s", scopedBody)
	}
	scopedByKind := collectorReadinessByKind(t, scopedBody)
	awsScoped := scopedByKind["aws"]
	if awsScoped["promotion_state"] != collector.PromotionImplemented {
		t.Fatalf("scoped aws promotion_state = %v, want implemented", awsScoped["promotion_state"])
	}
	if awsScoped["retired_disabled_count"] != float64(1) {
		t.Fatalf("scoped aws retired_disabled_count = %v, want 1", awsScoped["retired_disabled_count"])
	}
	if _, leaked := awsScoped["retired_disabled_instances"]; leaked {
		t.Fatalf("scoped aws exposed retired_disabled_instances: %#v", awsScoped)
	}
}
