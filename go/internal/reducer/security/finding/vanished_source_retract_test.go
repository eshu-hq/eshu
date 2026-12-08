// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"context"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

type listingRecordingGraphWriter struct {
	recordingGraphWriter
	existingServices []string
}

func (w *listingRecordingGraphWriter) ListScopeSourceServices(
	_ context.Context,
	_ []string,
	_ []string,
) ([]string, error) {
	return append([]string(nil), w.existingServices...), nil
}

// TestVanishedSourceServiceRetractedWhenAbsentFromGeneration proves that when a
// previously active source service (e.g., guardduty) emits zero envelopes in a
// newer generation — whether another source still emits or the entire generation
// carries zero cloud_security_finding facts — the reducer probes existing scope
// sources and invokes RetractSourceRecords with empty activeUIDs so stale ACTIVE
// nodes are removed.
func TestVanishedSourceServiceRetractedWhenAbsentFromGeneration(t *testing.T) {
	t.Parallel()

	const scopeID = "aws:123456789012:us-east-1"

	t.Run("partial vanish when another source still emits", func(t *testing.T) {
		t.Parallel()

		writer := &listingRecordingGraphWriter{
			existingServices: []string{"guardduty", "securityhub"},
		}
		handler := Handler{
			FactLoader: stubFactLoader{envelopes: []facts.Envelope{{
				FactID:        "sh-1",
				FactKind:      cloud.SecurityFindingFactKind,
				SchemaVersion: "1.0.0",
				ScopeID:       scopeID,
				GenerationID:  "gen-2",
				Payload: baseFindingPayload(
					"sh-finding-1", "sh:1", "securityhub", "HIGH", "ACTIVE", nil,
				),
			}}},
			GraphWriter: writer,
		}

		if _, err := handler.Handle(context.Background(), reducercontract.Intent{
			IntentID:     "intent-partial-vanish",
			Domain:       reducercontract.DomainCloudSecurityFindingMaterialization,
			ScopeID:      scopeID,
			GenerationID: "gen-2",
		}); err != nil {
			t.Fatalf("Handle() error = %v", err)
		}

		var retractedSources []string
		var gdActiveUIDs []string
		for _, call := range writer.retracts {
			retractedSources = append(retractedSources, call.sourceService)
			if call.sourceService == "guardduty" {
				gdActiveUIDs = call.activeUIDs
			}
		}
		if !slices.Equal(retractedSources, []string{"guardduty", "securityhub"}) {
			t.Fatalf("retracted sources = %v, want [guardduty securityhub]", retractedSources)
		}
		if len(gdActiveUIDs) != 0 {
			t.Fatalf("vanished guardduty activeUIDs = %v, want empty", gdActiveUIDs)
		}
	})

	t.Run("total vanish when generation has zero findings", func(t *testing.T) {
		t.Parallel()

		writer := &listingRecordingGraphWriter{
			existingServices: []string{"guardduty", "inspector2"},
		}
		handler := Handler{
			FactLoader:  stubFactLoader{envelopes: nil},
			GraphWriter: writer,
		}

		if _, err := handler.Handle(context.Background(), reducercontract.Intent{
			IntentID:     "intent-total-vanish",
			Domain:       reducercontract.DomainCloudSecurityFindingMaterialization,
			ScopeID:      scopeID,
			GenerationID: "gen-3",
		}); err != nil {
			t.Fatalf("Handle() error = %v", err)
		}

		var retractedSources []string
		for _, call := range writer.retracts {
			retractedSources = append(retractedSources, call.sourceService)
			if len(call.activeUIDs) != 0 {
				t.Fatalf("total vanish source %q activeUIDs = %v, want empty", call.sourceService, call.activeUIDs)
			}
		}
		if !slices.Equal(retractedSources, []string{"guardduty", "inspector2"}) {
			t.Fatalf("retracted sources = %v, want [guardduty inspector2]", retractedSources)
		}
	})
}
