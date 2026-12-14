// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"

	"github.com/eshu-hq/eshu/go/internal/secretcrypto"
)

// --- fake DB: an in-memory model of identity_provider_configs and
// identity_provider_config_revisions, mutex-serialized per the single-row
// FOR UPDATE conflict domain, so concurrent-writer tests can run under
// `go test -race` and prove the Go-level transaction logic in this package
// serializes correctly (real Postgres row-lock semantics are proven by the
// SQL shape itself — FOR UPDATE — not by this fake).

type fakeProviderConfigRow struct {
	tenantID         string
	providerKind     string
	providerKeyHash  string
	status           string
	activeRevisionID string
	tombstoned       bool
	displayLabel     string
	brandPreset      string
}

type fakeProviderConfigRevisionRow struct {
	status        string
	sealedSecret  string
	configuration string
}

type providerConfigFakeDB struct {
	mu sync.Mutex

	configs   map[string]*fakeProviderConfigRow
	revisions map[string]map[string]*fakeProviderConfigRevisionRow
}

func newProviderConfigFakeDB() *providerConfigFakeDB {
	return &providerConfigFakeDB{
		configs:   make(map[string]*fakeProviderConfigRow),
		revisions: make(map[string]map[string]*fakeProviderConfigRevisionRow),
	}
}

func (database *providerConfigFakeDB) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	switch query {
	case insertProviderConfigRevisionQuery:
		providerConfigID := args[0].(string)
		revisionID := args[1].(string)
		var sealed string
		if args[4] != nil {
			sealed = args[4].(string)
		}
		var configuration string
		if args[5] != nil {
			configuration = args[5].(string)
		}
		if database.revisions[providerConfigID] == nil {
			database.revisions[providerConfigID] = make(map[string]*fakeProviderConfigRevisionRow)
		}
		database.revisions[providerConfigID][revisionID] = &fakeProviderConfigRevisionRow{
			status:        "active",
			sealedSecret:  sealed,
			configuration: configuration,
		}
		return affectedResult{affected: 1}, nil
	case activateProviderConfigActiveRevisionQuery:
		providerConfigID := args[0].(string)
		revisionID := args[2].(string)
		row := database.configs[providerConfigID]
		if row == nil {
			return affectedResult{affected: 0}, nil
		}
		row.activeRevisionID = revisionID
		// Mirrors the real query: changing the active revision always resets
		// status back to draft (see activateProviderConfigActiveRevisionQuery's
		// doc comment) — a fresh Enable + test-connection is required before
		// the provider is trusted again.
		row.status = "draft"
		return affectedResult{affected: 1}, nil
	case setProviderConfigBrandingQuery:
		row := database.configs[args[0].(string)]
		if row == nil || row.tenantID != args[1].(string) {
			return affectedResult{affected: 0}, nil
		}
		if args[2].(bool) {
			row.displayLabel, _ = args[3].(string)
		}
		if args[4].(bool) {
			row.brandPreset, _ = args[5].(string)
		}
		return affectedResult{affected: 1}, nil
	case supersedeProviderConfigRevisionQuery:
		providerConfigID := args[0].(string)
		revisionID := args[1].(string)
		if rev, ok := database.revisions[providerConfigID][revisionID]; ok {
			rev.status = "superseded"
			return affectedResult{affected: 1}, nil
		}
		return affectedResult{affected: 0}, nil
	case activateProviderConfigRevisionQuery:
		providerConfigID := args[0].(string)
		revisionID := args[1].(string)
		if rev, ok := database.revisions[providerConfigID][revisionID]; ok {
			rev.status = "active"
			return affectedResult{affected: 1}, nil
		}
		return affectedResult{affected: 0}, nil
	default:
		return nil, errUnexpectedProviderConfigQuery(query)
	}
}

func (database *providerConfigFakeDB) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	switch query {
	case insertProviderConfigQuery:
		providerConfigID := args[0].(string)
		tenantID := args[1].(string)
		providerKind := args[2].(string)
		providerKeyHash := args[3].(string)
		for id, row := range database.configs {
			if !row.tombstoned && row.tenantID == tenantID && row.providerKind == providerKind && row.providerKeyHash == providerKeyHash {
				_ = id
				return &scalarRows{}, nil // ON CONFLICT DO NOTHING -> zero rows returned
			}
		}
		database.configs[providerConfigID] = &fakeProviderConfigRow{
			tenantID:        tenantID,
			providerKind:    providerKind,
			providerKeyHash: providerKeyHash,
			status:          "draft",
		}
		database.configs[providerConfigID].displayLabel, _ = args[9].(string)
		database.configs[providerConfigID].brandPreset, _ = args[10].(string)
		return &scalarRows{data: [][]any{{providerConfigID}}}, nil
	case activateProviderConfigActiveRevisionQuery:
		providerConfigID := args[0].(string)
		revisionID := args[2].(string)
		row := database.configs[providerConfigID]
		if row == nil {
			return &scalarRows{}, nil
		}
		row.activeRevisionID = revisionID
		// Mirrors the real query: changing the active revision always resets
		// status back to draft (see activateProviderConfigActiveRevisionQuery's
		// doc comment) — a fresh Enable + test-connection is required before
		// the provider is trusted again. UpdateProviderConfig reads this back
		// via RETURNING status (#4988) instead of trusting a pre-transaction
		// value, so this QueryContext case must mirror the real RETURNING
		// clause's post-write value.
		row.status = "draft"
		return &scalarRows{data: [][]any{{row.status}}}, nil
	case selectProviderConfigForUpdateQuery:
		providerConfigID := args[0].(string)
		tenantID := args[1].(string)
		row := database.configs[providerConfigID]
		if row == nil || row.tombstoned || row.tenantID != tenantID {
			return &scalarRows{}, nil
		}
		var activeRevisionID any
		if row.activeRevisionID != "" {
			activeRevisionID = row.activeRevisionID
		}
		return &scalarRows{data: [][]any{{providerConfigID, row.providerKind, row.status, activeRevisionID, row.displayLabel, row.brandPreset}}}, nil
	case selectProviderConfigRevisionExistsQuery:
		providerConfigID := args[0].(string)
		revisionID := args[1].(string)
		if _, ok := database.revisions[providerConfigID][revisionID]; ok {
			return &scalarRows{data: [][]any{{1}}}, nil
		}
		return &scalarRows{}, nil
	case selectProviderConfigDetailQuery:
		providerConfigID := args[0].(string)
		tenantID := args[1].(string)
		row := database.configs[providerConfigID]
		if row == nil || row.tombstoned || row.tenantID != tenantID {
			return &scalarRows{}, nil
		}
		var sealed, configuration any
		if rev, ok := database.revisions[providerConfigID][row.activeRevisionID]; ok {
			if rev.sealedSecret != "" {
				sealed = rev.sealedSecret
			}
			if rev.configuration != "" {
				configuration = rev.configuration
			}
		}
		var activeRevisionID any
		if row.activeRevisionID != "" {
			activeRevisionID = row.activeRevisionID
		}
		now := time.Now().UTC()
		return &scalarRows{data: [][]any{{
			providerConfigID, tenantID, row.providerKind, row.status, activeRevisionID, now, now, sealed, configuration,
			nullTextParam(row.displayLabel), nullTextParam(row.brandPreset),
		}}}, nil
	case setProviderConfigStatusQuery:
		providerConfigID := args[0].(string)
		tenantID := args[1].(string)
		targetStatus := args[2].(string)
		row := database.configs[providerConfigID]
		if row == nil || row.tombstoned || row.tenantID != tenantID {
			return &scalarRows{}, nil
		}
		row.status = targetStatus
		return &scalarRows{data: [][]any{{row.status}}}, nil
	case selectProviderConfigsQuery:
		tenantID := args[0].(string)
		now := time.Now().UTC()
		var data [][]any
		for providerConfigID, row := range database.configs {
			if row.tombstoned || row.tenantID != tenantID {
				continue
			}
			var sealed, configuration any
			if rev, ok := database.revisions[providerConfigID][row.activeRevisionID]; ok {
				if rev.sealedSecret != "" {
					sealed = rev.sealedSecret
				}
				if rev.configuration != "" {
					configuration = rev.configuration
				}
			}
			var activeRevisionID any
			if row.activeRevisionID != "" {
				activeRevisionID = row.activeRevisionID
			}
			data = append(data, []any{providerConfigID, tenantID, row.providerKind, row.status, activeRevisionID, now, now, sealed, configuration, nullTextParam(row.displayLabel), nullTextParam(row.brandPreset)})
		}
		return &scalarRows{data: data}, nil
	case selectProviderConfigRevisionsQuery:
		providerConfigID := args[0].(string)
		tenantID := args[1].(string)
		row := database.configs[providerConfigID]
		if row == nil || row.tombstoned || row.tenantID != tenantID {
			return &scalarRows{}, nil
		}
		now := time.Now().UTC()
		var data [][]any
		for revisionID, rev := range database.revisions[providerConfigID] {
			data = append(data, []any{revisionID, rev.status, rev.sealedSecret != "", now, now, nil})
		}
		return &scalarRows{data: data}, nil
	case selectProviderConfigConnectionTestMaterialQuery:
		providerConfigID := args[0].(string)
		tenantID := args[1].(string)
		row := database.configs[providerConfigID]
		if row == nil || row.tombstoned || row.tenantID != tenantID || row.activeRevisionID == "" {
			return &scalarRows{}, nil
		}
		rev, ok := database.revisions[providerConfigID][row.activeRevisionID]
		if !ok {
			return &scalarRows{}, nil
		}
		var configuration any
		if rev.configuration != "" {
			configuration = rev.configuration
		}
		return &scalarRows{data: [][]any{{row.providerKind, row.activeRevisionID, rev.sealedSecret, configuration}}}, nil
	case selectActiveSAMLProviderConfigForLoginQuery:
		providerConfigID := args[0].(string)
		row := database.configs[providerConfigID]
		if row == nil || row.tombstoned || row.providerKind != "external_saml" || row.status != "active" || row.activeRevisionID == "" {
			return &scalarRows{}, nil
		}
		rev, ok := database.revisions[providerConfigID][row.activeRevisionID]
		if !ok {
			return &scalarRows{}, nil
		}
		var configuration any
		if rev.configuration != "" {
			configuration = rev.configuration
		}
		return &scalarRows{data: [][]any{{row.providerKind, row.activeRevisionID, rev.sealedSecret, configuration}}}, nil
	case selectActiveOIDCBearerProvidersQuery:
		providerConfigIDs := make([]string, 0, len(database.configs))
		for providerConfigID := range database.configs {
			providerConfigIDs = append(providerConfigIDs, providerConfigID)
		}
		sort.Strings(providerConfigIDs)
		var data [][]any
		for _, providerConfigID := range providerConfigIDs {
			row := database.configs[providerConfigID]
			if row.tombstoned || row.providerKind != "external_oidc" || row.status != "active" || row.activeRevisionID == "" {
				continue
			}
			rev, ok := database.revisions[providerConfigID][row.activeRevisionID]
			if !ok {
				continue
			}
			var configuration any
			if rev.configuration != "" {
				configuration = rev.configuration
			}
			data = append(data, []any{providerConfigID, row.tenantID, row.activeRevisionID, configuration})
		}
		return &scalarRows{data: data}, nil
	default:
		return nil, errUnexpectedProviderConfigQuery(query)
	}
}

func (database *providerConfigFakeDB) Begin(context.Context) (db.Transaction, error) {
	database.mu.Lock()
	return &providerConfigFakeTx{database: database}, nil
}

type providerConfigFakeTx struct {
	database *providerConfigFakeDB
}

func (tx *providerConfigFakeTx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return tx.database.ExecContext(ctx, query, args...)
}

func (tx *providerConfigFakeTx) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return tx.database.QueryContext(ctx, query, args...)
}

func (tx *providerConfigFakeTx) Commit() error   { tx.database.mu.Unlock(); return nil }
func (tx *providerConfigFakeTx) Rollback() error { tx.database.mu.Unlock(); return nil }

type unexpectedProviderConfigQueryError string

func (e unexpectedProviderConfigQueryError) Error() string { return "unexpected query: " + string(e) }

func errUnexpectedProviderConfigQuery(query string) error {
	return unexpectedProviderConfigQueryError(query)
}

// testKeyring builds a deterministic 32-byte-key Keyring for tests. Shared
// across every provider-config test file in this package.
func testKeyring(t *testing.T) *secretcrypto.Keyring {
	t.Helper()
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 1)
	}
	kr, err := secretcrypto.NewKeyring("k1", map[secretcrypto.KeyID][]byte{"k1": key})
	if err != nil {
		t.Fatalf("NewKeyring: %v", err)
	}
	return kr
}
