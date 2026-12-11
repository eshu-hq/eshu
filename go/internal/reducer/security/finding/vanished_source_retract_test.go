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

// TestVanishedSourceServiceRetractedWhenAbsentFromGeneration proves that:
//  1. On an unsliced scope (e.g., aws:<acct>:<region>), every committed
//     generation is a complete scope snapshot (transient failures are carried
//     forward beforehand), so when a previously active source (guardduty) is
//     absent while another source (securityhub) emits, BOTH services undergo
//     retraction and the absent source retracts with empty activeUIDs.
//  2. On a dedicated single-service slice scope (e.g., ...:guardduty),
//     retraction stays isolated to that slice and sibling services (inspector2,
//     securityhub) are NOT wiped.
//  3. When an unsliced scope carries a completely empty generation, all
//     previously active services are probed and retracted.
func TestVanishedSourceServiceRetractedWhenAbsentFromGeneration(t *testing.T) {
	t.Parallel()

	const scopeID = "aws:123456789012:us-east-1"

	t.Run("partial vanish on unsliced scope when another source still emits", func(t *testing.T) {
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

	t.Run("dedicated single-service slice does not wipe sibling services", func(t *testing.T) {
		t.Parallel()

		const slicedScopeID = "aws:123456789012:us-east-1:guardduty"
		writer := &listingRecordingGraphWriter{
			existingServices: []string{"guardduty", "inspector2", "securityhub"},
		}
		handler := Handler{
			FactLoader: stubFactLoader{envelopes: []facts.Envelope{{
				FactID:        "gd-only-1",
				FactKind:      cloud.SecurityFindingFactKind,
				SchemaVersion: "1.0.0",
				ScopeID:       slicedScopeID,
				GenerationID:  "gen-gd-only",
				Payload: baseFindingPayload(
					"gd-finding-1", "gd:1", "guardduty", "HIGH", "ACTIVE", nil,
				),
			}}},
			GraphWriter: writer,
		}

		if _, err := handler.Handle(context.Background(), reducercontract.Intent{
			IntentID:     "intent-gd-only-sliced",
			Domain:       reducercontract.DomainCloudSecurityFindingMaterialization,
			ScopeID:      slicedScopeID,
			GenerationID: "gen-gd-only",
		}); err != nil {
			t.Fatalf("Handle() error = %v", err)
		}

		var retractedSources []string
		for _, call := range writer.retracts {
			retractedSources = append(retractedSources, call.sourceService)
		}
		if !slices.Equal(retractedSources, []string{"guardduty"}) {
			t.Fatalf("retracted sources = %v, want [guardduty] only (must not wipe inspector2/securityhub)", retractedSources)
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
