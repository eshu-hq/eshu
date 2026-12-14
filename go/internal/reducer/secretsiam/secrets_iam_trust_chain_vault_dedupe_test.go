// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package secretsiam

import (
	"context"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	factsidentity "github.com/eshu-hq/eshu/go/internal/facts/identity"
	"github.com/eshu-hq/eshu/go/internal/reducer/vault/inventory"
	pgvault "github.com/eshu-hq/eshu/go/internal/storage/postgres/vault/readmodel"
)

type sharedVaultFactLoader struct{ envelopes []facts.Envelope }

func (s sharedVaultFactLoader) ListFacts(context.Context, string, string) ([]facts.Envelope, error) {
	return s.envelopes, nil
}

type nopVaultInventoryWriter struct{}

func (nopVaultInventoryWriter) Replace(context.Context, pgvault.Write) (pgvault.Result, error) {
	return pgvault.Result{}, nil
}

// TestSecretsIAMTrustChainHandlerCountsSharedMalformedVaultFactsOnce proves
// a malformed vault_auth_role, vault_acl_policy, or vault_kv_metadata fact,
// which both BuildSecretsIAMTrustChainReadModels and the Vault inventory
// projector decode, is recorded as input_invalid once, not twice.
func TestSecretsIAMTrustChainHandlerCountsSharedMalformedVaultFactsOnce(t *testing.T) {
	t.Parallel()
	for name, kind := range map[string]string{
		"vault_auth_role":   factsidentity.VaultAuthRoleFactKind,
		"vault_acl_policy":  factsidentity.VaultACLPolicyFactKind,
		"vault_kv_metadata": factsidentity.VaultKVMetadataFactKind,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			malformed := secretsIAMReducerFact("malformed-"+name, kind, "vault-scope", "vault-gen", map[string]any{"provider": "vault"})
			envelopes := []facts.Envelope{malformed}
			handler := vaultInventoryTestHandler(
				inventory.NewProjector(sharedVaultFactLoader{envelopes: envelopes}, nopVaultInventoryWriter{}, nil),
				nil,
			)
			handler.EvidenceLoader = &recordingSecretsIAMTrustChainEvidenceLoader{
				envelopes: envelopes,
				stats:     SecretsIAMTrustChainLoadStats{SeedFactCount: 1, LoadedFactCount: 1},
			}
			result, err := handler.Handle(context.Background(), vaultInventoryIntent())
			if err != nil {
				t.Fatalf("Handle() error = %v", err)
			}
			if got := result.SubSignals["input_invalid_facts"]; got != 1 {
				t.Fatalf("input_invalid_facts = %v, want 1 (one malformed fact, decoded twice)", got)
			}
		})
	}
}
