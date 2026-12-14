// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	vaultinventory "github.com/eshu-hq/eshu/go/internal/reducer/vault/inventory"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	pggcpiam "github.com/eshu-hq/eshu/go/internal/storage/postgres/gcp/iam/readmodel"
	pgvault "github.com/eshu-hq/eshu/go/internal/storage/postgres/vault/readmodel"
	pgworkitem "github.com/eshu-hq/eshu/go/internal/storage/postgres/workitem/readmodel"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// newWorkItemReadModelWriter builds the #12262 work_items_current store
// over the transactional Postgres database.
func newWorkItemReadModelWriter(database db.ExecQueryer) *pgworkitem.Store {
	return pgworkitem.NewStore(database)
}

// newGCPIAMBindingReadModelWriter builds the #12262 gcp_iam_bindings_current
// store over the transactional Postgres database.
func newGCPIAMBindingReadModelWriter(database db.ExecQueryer) *pggcpiam.Store {
	return pggcpiam.NewStore(database)
}

// newVaultInventoryProjector builds the #12262 vault_inventory_current
// projector the secrets_iam_trust_chain handler runs after its own write.
// It reads the generation's Vault facts through the reducer fact store.
func newVaultInventoryProjector(database db.ExecQueryer, facts factload.FactLoader, instruments *telemetry.Instruments) *vaultinventory.Projector {
	return vaultinventory.NewProjector(facts, pgvault.NewStore(database), instruments)
}
