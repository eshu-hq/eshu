// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	projectorintent "github.com/eshu-hq/eshu/go/internal/projector/intent"
)

func findingWarningWithClass(factID, service, warningKind, errorClass string) facts.Envelope {
	return facts.Envelope{
		FactID:        factID,
		FactKind:      cloud.AWSWarningFactKind,
		SchemaVersion: cloud.AWSWarningSchemaVersion,
		SourceRef:     facts.Ref{SourceSystem: "aws"},
		Payload: map[string]any{
			"account_id":   "123456789012",
			"region":       "us-east-1",
			"service_kind": service,
			"warning_kind": warningKind,
			"error_class":  errorClass,
		},
	}
}

// TestTransientTAWarningSchedulesNoIntent proves a transient Trusted Advisor
// warning alone schedules no finding materialization pass, while a covering
// TA warning, or a transient warning next to a covering one, does (#12523).
func TestTransientTAWarningSchedulesNoIntent(t *testing.T) {
	t.Parallel()

	const (
		scopeID      = "aws:123456789012:us-east-1"
		generationID = "gen-ta-transient-1"
	)

	for _, tt := range []struct {
		name      string
		envelopes []facts.Envelope
		wantOK    bool
	}{
		{
			name:      "throttled TA only",
			envelopes: []facts.Envelope{findingWarningWithClass("w-ta", "trustedadvisor", "loader_failed", "throttled")},
		},
		{
			name:      "network timeout TA only",
			envelopes: []facts.Envelope{findingWarningWithClass("w-ta", "trusted_advisor", "loader_failed", "network_timeout")},
		},
		{
			name: "covering TA schedules",
			envelopes: []facts.Envelope{
				findingWarningWithClass("w-ta", "trustedadvisor", "service_skipped", "not_found"),
			},
			wantOK: true,
		},
		{
			name: "mixed transient and covering TA schedules",
			envelopes: []facts.Envelope{
				findingWarningWithClass("w-ta-t", "trustedadvisor", "loader_failed", "throttled"),
				findingWarningWithClass("w-ta-c", "trustedadvisor", "permission_denied", "access_denied"),
			},
			wantOK: true,
		},
		{
			name: "transient guardduty still schedules",
			envelopes: []facts.Envelope{
				findingWarningWithClass("w-gd", "guardduty", "loader_failed", "throttled"),
			},
			wantOK: true,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			lookup := projectorintent.NewFactLookup(tt.envelopes)
			if _, ok := BuildCloudSecurityFindingMaterializationReducerIntent(scopeID, generationID, lookup); ok != tt.wantOK {
				t.Fatalf("ok = %v, want %v", ok, tt.wantOK)
			}
		})
	}
}
