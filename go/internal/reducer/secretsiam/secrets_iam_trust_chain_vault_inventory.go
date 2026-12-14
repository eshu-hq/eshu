// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package secretsiam

import (
	"context"
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
)

// VaultInventoryProjector projects a scope generation's Vault structural
// facts into vault_inventory_current (#12262). It returns the facts it
// quarantined as input_invalid without recording them; the handler merges
// them with its own quarantine list (both decode the same Vault facts) and
// records each malformed fact once. *inventory.Projector in
// go/internal/reducer/vault/inventory implements it.
type VaultInventoryProjector interface {
	ProjectVaultInventory(ctx context.Context, scopeID, generationID string) ([]factdecode.QuarantinedFact, error)
}

// projectVaultInventory runs the optional Vault inventory hook. A nil
// projector is a no-op. An error fails the intent so the queue retries it;
// the projection is idempotent under retry.
func (h SecretsIAMTrustChainHandler) projectVaultInventory(ctx context.Context, scopeID, generationID string) ([]factdecode.QuarantinedFact, error) {
	if h.VaultInventory == nil {
		return nil, nil
	}
	quarantined, err := h.VaultInventory.ProjectVaultInventory(ctx, scopeID, generationID)
	if err != nil {
		return quarantined, fmt.Errorf("project vault inventory read model: %w", err)
	}
	return quarantined, nil
}
