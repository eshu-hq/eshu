// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package registry

import (
	"context"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer/cicdrun"
	"github.com/eshu-hq/eshu/go/internal/reducer/sbomattest"
	"github.com/eshu-hq/eshu/go/internal/reducer/securityalert"
	supplyreadmodel "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/readmodel"
)

type nopSBOMAttachmentWriter struct{}

func (nopSBOMAttachmentWriter) WriteSBOMAttestationAttachments(context.Context, sbomattest.SBOMAttestationAttachmentWrite) (sbomattest.SBOMAttestationAttachmentWriteResult, error) {
	return sbomattest.SBOMAttestationAttachmentWriteResult{}, nil
}

// TestDefaultDomainsWireSupplyChainReadModelProjector proves the one
// projector reaches all three host handlers (#12257), and that a nil
// projector leaves every hook nil rather than a typed-nil interface.
func TestDefaultDomainsWireSupplyChainReadModelProjector(t *testing.T) {
	t.Parallel()

	base := DefaultHandlers{
		FactLoader:               &stubFactLoader{},
		CICDRunCorrelationWriter: &recordingCICDRunCorrelationWriter{},
		SupplyChainSecurityHandlers: SupplyChainSecurityHandlers{
			SBOMAttestationAttachmentWriter:   nopSBOMAttachmentWriter{},
			SecurityAlertReconciliationWriter: &recordingSecurityAlertReconciliationWriter{},
		},
	}
	projector := supplyreadmodel.NewProjector(nil, nil)
	for _, tc := range []struct {
		name      string
		projector *supplyreadmodel.Projector
	}{{"wired", projector}, {"nil", nil}} {
		handlers := base
		handlers.SupplyChainReadModelProjector = tc.projector
		seen := 0
		for _, def := range implementedDefaultDomainDefinitions(handlers) {
			var hook any
			switch h := def.Handler.(type) {
			case sbomattest.SBOMAttestationAttachmentHandler:
				hook = h.ComponentProjector
			case securityalert.SecurityAlertReconciliationHandler:
				hook = h.ScanningAlertProjector
			case cicdrun.CICDRunCorrelationHandler:
				hook = h.ReadModelProjector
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
