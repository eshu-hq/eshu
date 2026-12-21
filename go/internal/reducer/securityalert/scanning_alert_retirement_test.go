// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package securityalert

import (
	"context"
	"errors"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	supplyreadmodel "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/readmodel"
	"github.com/eshu-hq/eshu/go/internal/scope/org/shard"
)

func TestSecurityAlertReconciliationRetirementIntentPurgesScanningReadModel(t *testing.T) {
	t.Parallel()

	const (
		scopeID = "security-alert:github:acme/deleted"
		genID   = "security_alert:gen-retire-1"
	)

	t.Run("retirement intent purges scanning alerts without loading scanning facts or catalog", func(t *testing.T) {
		t.Parallel()
		loader := &repositoryAlertLoader{
			kindFilteringAlertLoader: kindFilteringAlertLoader{
				scanningLoadErr: errors.New("must not load scanning alert facts on retirement"),
			},
		}
		writer := &capturingScanningAlertWriter{}
		handler := SecurityAlertReconciliationHandler{
			FactLoader:                  loader,
			Writer:                      &recordingSecurityAlertReconciliationWriter{},
			ExtractManifestConsumptions: func([]ProviderSecurityAlert, []facts.Envelope) []SecurityAlertConsumption { return nil },
			ScanningAlertProjector:      supplyreadmodel.NewProjector(writer, nil),
		}
		res, err := handler.Handle(context.Background(), reducercontract.Intent{
			IntentID:     "intent-retire-1",
			ScopeID:      scopeID,
			GenerationID: genID,
			Domain:       reducercontract.DomainSecurityAlertReconciliation,
			AttemptCount: 1,
			Payload:      map[string]any{reducercontract.PayloadKeyScopeRetirement: true},
		})
		if err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if res.Status != reducercontract.ResultStatusSucceeded {
			t.Fatalf("Status = %q, want succeeded", res.Status)
		}
		if loader.calls != 0 {
			t.Fatalf("catalog loads = %d, want 0", loader.calls)
		}
		if len(writer.writes) != 0 {
			t.Fatalf("UpsertScanningAlerts writes = %d, want 0", len(writer.writes))
		}
		if len(writer.purges) != 1 {
			t.Fatalf("PurgeRetiredScopeScanningAlerts calls = %d, want 1", len(writer.purges))
		}
		got := writer.purges[0]
		if got[0] != scopeID || got[1] != genID || got[2] != shard.RetirementFreshnessHint {
			t.Fatalf("purge args = %v, want [%s %s %s]", got, scopeID, genID, shard.RetirementFreshnessHint)
		}
	})

	t.Run("retirement purge error fails the intent closed and wraps cause", func(t *testing.T) {
		t.Parallel()
		boom := errors.New("purge failed")
		projector := &recordingScanningAlertProjector{purgeErr: boom}
		handler := SecurityAlertReconciliationHandler{
			FactLoader:                  &kindFilteringAlertLoader{},
			Writer:                      &recordingSecurityAlertReconciliationWriter{},
			ExtractManifestConsumptions: func([]ProviderSecurityAlert, []facts.Envelope) []SecurityAlertConsumption { return nil },
			ScanningAlertProjector:      projector,
		}
		_, err := handler.Handle(context.Background(), reducercontract.Intent{
			IntentID:     "intent-retire-err",
			ScopeID:      scopeID,
			GenerationID: genID,
			Domain:       reducercontract.DomainSecurityAlertReconciliation,
			AttemptCount: 1,
			Payload:      map[string]any{reducercontract.PayloadKeyScopeRetirement: true},
		})
		if !errors.Is(err, boom) {
			t.Fatalf("Handle() error = %v, want %v wrapped", err, boom)
		}
	})

	t.Run("non-retirement empty intent never calls purge", func(t *testing.T) {
		t.Parallel()
		projector := &recordingScanningAlertProjector{}
		handler := SecurityAlertReconciliationHandler{
			FactLoader:                  &kindFilteringAlertLoader{},
			Writer:                      &recordingSecurityAlertReconciliationWriter{},
			ExtractManifestConsumptions: func([]ProviderSecurityAlert, []facts.Envelope) []SecurityAlertConsumption { return nil },
			ScanningAlertProjector:      projector,
		}
		if _, err := handler.Handle(context.Background(), reducercontract.Intent{
			IntentID:     "intent-empty-normal",
			ScopeID:      scopeID,
			GenerationID: genID,
			Domain:       reducercontract.DomainSecurityAlertReconciliation,
			AttemptCount: 1,
		}); err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if len(projector.purges) != 0 {
			t.Fatalf("purges = %d, want 0 on non-retirement empty intent", len(projector.purges))
		}
	})
}
