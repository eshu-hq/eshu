// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package secretsiam

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	factsidentity "github.com/eshu-hq/eshu/go/internal/facts/identity"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
)

type recordingVaultInventoryProjector struct {
	calls        int
	scopeID      string
	generationID string
	quarantined  int
	err          error
	order        *[]string
}

func (r *recordingVaultInventoryProjector) ProjectVaultInventory(_ context.Context, scopeID, generationID string) ([]factdecode.QuarantinedFact, error) {
	r.calls++
	r.scopeID, r.generationID = scopeID, generationID
	if r.order != nil {
		*r.order = append(*r.order, "vault_inventory")
	}
	var out []factdecode.QuarantinedFact
	for i := range r.quarantined {
		out = append(out, factdecode.QuarantinedFact{FactID: fmt.Sprintf("vault-quarantined-%d", i), FactKind: "vault_auth_role", Field: "role_join_key", Classification: "input_invalid"})
	}
	return out, r.err
}

type orderingFollowUp struct{ order *[]string }

func (o orderingFollowUp) EnqueueGraphProjectionFollowUp(context.Context, string, string, string) error {
	*o.order = append(*o.order, "follow_up")
	return nil
}

func vaultInventoryTestHandler(projector VaultInventoryProjector, followUp GraphProjectionFollowUpWriter) SecretsIAMTrustChainHandler {
	return SecretsIAMTrustChainHandler{
		EvidenceLoader: &recordingSecretsIAMTrustChainEvidenceLoader{
			envelopes: []facts.Envelope{
				secretsIAMReducerFact("coverage", factsidentity.SecretsIAMCoverageWarningFactKind, "vault-scope", "vault-gen", map[string]any{
					"provider": "vault", "warning_kind": "permission_denied", "source_state": "partial", "resource_scope": "sys/mounts",
				}),
			},
			stats: SecretsIAMTrustChainLoadStats{SeedFactCount: 1, LoadedFactCount: 1},
		},
		Writer:                  &recordingSecretsIAMTrustChainWriter{},
		GraphProjectionFollowUp: followUp,
		VaultInventory:          projector,
	}
}

func vaultInventoryIntent() reducercontract.Intent {
	return reducercontract.Intent{
		IntentID: "intent-1", ScopeID: "vault-scope", GenerationID: "vault-gen",
		Domain: reducercontract.DomainSecretsIAMTrustChain, SourceSystem: "vault",
	}
}

// TestSecretsIAMTrustChainHandlerProjectsVaultInventory proves the #12262
// hook runs for the intent's scope generation after the trust-chain write
// and before the graph follow-up, and that its quarantined facts reach the
// result's input_invalid sub-signal.
func TestSecretsIAMTrustChainHandlerProjectsVaultInventory(t *testing.T) {
	t.Parallel()
	var order []string
	projector := &recordingVaultInventoryProjector{quarantined: 2, order: &order}
	result, err := vaultInventoryTestHandler(projector, orderingFollowUp{order: &order}).Handle(context.Background(), vaultInventoryIntent())
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if projector.calls != 1 || projector.scopeID != "vault-scope" || projector.generationID != "vault-gen" {
		t.Fatalf("projector calls=%d scope=%q gen=%q", projector.calls, projector.scopeID, projector.generationID)
	}
	if len(order) != 2 || order[0] != "vault_inventory" || order[1] != "follow_up" {
		t.Fatalf("phase order = %v, want vault_inventory before follow_up", order)
	}
	if got := result.SubSignals["input_invalid_facts"]; got != 2 {
		t.Fatalf("input_invalid_facts = %v, want 2", got)
	}
}

func TestSecretsIAMTrustChainHandlerVaultInventoryErrorFailsHandle(t *testing.T) {
	t.Parallel()
	boom := errors.New("vault inventory unavailable")
	var order []string
	_, err := vaultInventoryTestHandler(&recordingVaultInventoryProjector{err: boom}, orderingFollowUp{order: &order}).Handle(context.Background(), vaultInventoryIntent())
	if !errors.Is(err, boom) {
		t.Fatalf("Handle() error = %v, want wrapped projector error", err)
	}
	if len(order) != 0 {
		t.Fatalf("follow-up ran after a failed vault inventory projection: %v", order)
	}
}

func TestSecretsIAMTrustChainHandlerSkipsVaultInventoryWhenUnwired(t *testing.T) {
	t.Parallel()
	if _, err := vaultInventoryTestHandler(nil, nil).Handle(context.Background(), vaultInventoryIntent()); err != nil {
		t.Fatalf("Handle() without a vault inventory projector error = %v", err)
	}
}
