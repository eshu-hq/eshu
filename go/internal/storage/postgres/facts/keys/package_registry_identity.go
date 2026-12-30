// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factkeys

import (
	"context"
	"fmt"
	"strings"

	packageidentity "github.com/eshu-hq/eshu/go/internal/contract/pkg/identity"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

const (
	packageRegistryIdentityKeyColumns   = 6
	packageRegistryIdentityKeyBatchSize = 500
)

// PackageRegistryIdentityKeyRow is one row written to package_registry_identity_keys.
type PackageRegistryIdentityKeyRow struct {
	FactID       string
	ScopeID      string
	GenerationID string
	Ecosystem    string
	PackageName  string
	PackageID    string
}

// PackageRegistryIdentityKeyRows derives registry identity key rows for envelopes.
func PackageRegistryIdentityKeyRows(envelopes []facts.Envelope) []PackageRegistryIdentityKeyRow {
	var rows []PackageRegistryIdentityKeyRow
	for _, envelope := range envelopes {
		if envelope.FactKind != chain.PackageRegistryPackageFactKind || envelope.IsTombstone {
			continue
		}
		packageID := PackageManifestPayloadString(envelope.Payload, "package_id")
		if packageID == "" {
			continue
		}
		keys := packageidentity.ConsumptionKeysForRegistryIdentity(
			PackageManifestPayloadString(envelope.Payload, "ecosystem"),
			PackageManifestPayloadString(envelope.Payload, "raw_name"),
			PackageManifestPayloadString(envelope.Payload, "normalized_name"),
			PackageManifestPayloadString(envelope.Payload, "namespace"),
		)
		for _, key := range keys {
			rows = append(rows, PackageRegistryIdentityKeyRow{envelope.FactID, envelope.ScopeID, envelope.GenerationID, string(key.Ecosystem), key.PackageName, packageID})
		}
	}
	return rows
}

// RefreshPackageRegistryIdentityKeys replaces package_registry_identity_keys rows for envelopes.
func RefreshPackageRegistryIdentityKeys(ctx context.Context, database db.ExecQueryer, envelopes []facts.Envelope) error {
	if database == nil || len(envelopes) == 0 {
		return nil
	}
	factIDs := AcceptedFactIDs(envelopes)
	if len(factIDs) == 0 {
		return nil
	}
	if _, err := database.ExecContext(ctx, deletePackageRegistryIdentityKeysSQL, array.StringArray(factIDs)); err != nil {
		return fmt.Errorf("delete package registry identity keys: %w", err)
	}
	rows := PackageRegistryIdentityKeyRows(envelopes)
	for start := 0; start < len(rows); start += packageRegistryIdentityKeyBatchSize {
		end := min(start+packageRegistryIdentityKeyBatchSize, len(rows))
		if err := insertPackageRegistryIdentityKeyBatch(ctx, database, rows[start:end]); err != nil {
			return err
		}
	}
	return nil
}

func insertPackageRegistryIdentityKeyBatch(ctx context.Context, database db.ExecQueryer, rows []PackageRegistryIdentityKeyRow) error {
	if len(rows) == 0 {
		return nil
	}
	args := make([]any, 0, len(rows)*packageRegistryIdentityKeyColumns)
	var values strings.Builder
	for index, row := range rows {
		if index > 0 {
			values.WriteString(", ")
		}
		offset := index * packageRegistryIdentityKeyColumns
		fmt.Fprintf(&values, "($%d, $%d, $%d, $%d, $%d, $%d)", offset+1, offset+2, offset+3, offset+4, offset+5, offset+6)
		args = append(args, row.FactID, row.ScopeID, row.GenerationID, row.Ecosystem, row.PackageName, row.PackageID)
	}
	if _, err := database.ExecContext(ctx, insertPackageRegistryIdentityKeyPrefix+values.String()+insertPackageRegistryIdentityKeySuffix, args...); err != nil {
		return fmt.Errorf("insert package registry identity key batch (%d rows): %w", len(rows), err)
	}
	return nil
}

const (
	deletePackageRegistryIdentityKeysSQL   = `DELETE FROM package_registry_identity_keys WHERE fact_id = ANY($1::text[])`
	insertPackageRegistryIdentityKeyPrefix = `INSERT INTO package_registry_identity_keys (fact_id, scope_id, generation_id, ecosystem, package_name, package_id) VALUES `
	insertPackageRegistryIdentityKeySuffix = `ON CONFLICT (fact_id, ecosystem, package_name, package_id) DO UPDATE SET scope_id=EXCLUDED.scope_id, generation_id=EXCLUDED.generation_id`
)
