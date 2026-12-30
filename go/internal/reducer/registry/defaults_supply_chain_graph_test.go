// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package registry

import (
	"context"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer/cicd/run"
	"github.com/eshu-hq/eshu/go/internal/reducer/security/alert"
	advisorygroup "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/advisory/group"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/graphmodel"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/sbom"
)

// TestDefaultDomainsWireSupplyChainGraphProjector proves the one graph
// projector reaches all three host handlers (#12258), and that a nil
// projector leaves every hook nil rather than a typed-nil interface.
func TestDefaultDomainsWireSupplyChainGraphProjector(t *testing.T) {
	t.Parallel()

	base := DefaultHandlers{
		FactLoader:               &stubFactLoader{},
		CICDRunCorrelationWriter: &recordingCICDRunCorrelationWriter{},
		SupplyChainSecurityHandlers: SupplyChainSecurityHandlers{
			SBOMAttestationAttachmentWriter:   nopSBOMAttachmentWriter{},
			SecurityAlertReconciliationWriter: &recordingSecurityAlertReconciliationWriter{},
		},
	}
	projector := graphmodel.NewProjector(nil, nil)
	for _, tc := range []struct {
		name      string
		projector *graphmodel.Projector
	}{{"wired", projector}, {"nil", nil}} {
		handlers := base
		handlers.SupplyChainGraphProjector = tc.projector
		seen := 0
		for _, def := range implementedDefaultDomainDefinitions(handlers) {
			var hook any
			switch h := def.Handler.(type) {
			case sbom.SBOMAttestationAttachmentHandler:
				hook = h.GraphProjector
			case alert.SecurityAlertReconciliationHandler:
				hook = h.GraphProjector
			case run.CICDRunCorrelationHandler:
				hook = h.GraphProjector
			default:
				continue
			}
			seen++
			if tc.projector == nil && hook != nil {
				t.Fatalf("%s: %s hook = %#v, want nil", tc.name, def.Domain, hook)
			}
			if tc.projector != nil && hook != tc.projector {
				t.Fatalf("%s: %s hook = %#v, want the wired projector", tc.name, def.Domain, hook)
			}
		}
		if seen != 3 {
			t.Fatalf("%s: saw %d host handlers, want 3", tc.name, seen)
		}
	}
}

type registrationImpactWriter struct{ calls int }

func (w *registrationImpactWriter) ReconcileAdvisoryGroupImpactEdges(context.Context, advisorygroup.Group) (advisorygroup.WriteStats, error) {
	w.calls++
	return advisorygroup.WriteStats{}, nil
}

func TestAdvisoryGroupRegistrationCarriesTheImpactWriter(t *testing.T) {
	t.Parallel()

	impact := &registrationImpactWriter{}
	for _, tc := range []struct {
		name   string
		writer advisorygroup.ImpactWriter
	}{{"wired", impact}, {"nil", nil}} {
		definitions := implementedDefaultDomainDefinitions(DefaultHandlers{
			CodeEvidenceHandlers: CodeEvidenceHandlers{
				AdvisoryGroupWinnersReader: &registrationAdvisoryWinners{},
				AdvisoryGroupWriter:        &registrationAdvisoryWriter{},
			},
			AdvisoryGroupImpactWriter: tc.writer,
		})
		found := false
		for _, definition := range definitions {
			handler, ok := definition.Handler.(advisorygroup.Handler)
			if !ok {
				continue
			}
			found = true
			if handler.ImpactWriter != tc.writer {
				t.Fatalf("%s: impact writer = %#v, want %#v", tc.name, handler.ImpactWriter, tc.writer)
			}
		}
		if !found {
			t.Fatalf("%s: no advisory group registration", tc.name)
		}
	}
}
