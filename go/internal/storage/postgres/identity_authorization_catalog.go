// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/capabilitycatalog"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

var loadAuthorizationCatalog = capabilitycatalog.Load

var defaultAuthorizationCatalogPolicyRevisionHash = func() string {
	sum := sha256.Sum256([]byte(BootstrapAdminTenantID + ":" + BootstrapAdminWorkspaceID))
	return "sha256:" + hex.EncodeToString(sum[:])
}()

// ReconcileBuiltInAuthorizationCatalog backfills the catalog roles and grants
// for every active tenant. It only inserts missing built-in rows; custom rows,
// existing grants, and deliberately inactive built-in rows are left unchanged.
// On a db.Beginner each tenant seeds in its own short transaction, while on a
// caller-owned db.Transaction all tenants share that transaction.
func (s *IdentitySubjectStore) ReconcileBuiltInAuthorizationCatalog(ctx context.Context) (int, error) {
	if s.database == nil {
		return 0, errors.New("identity subject store database is required")
	}
	rows, err := s.database.QueryContext(ctx, listActiveTenantPolicyRevisionsQuery)
	if err != nil {
		return 0, fmt.Errorf("list tenants for authorization catalog reconciliation: %w", err)
	}
	tenants, err := scanAuthorizationCatalogTenants(ctx, rows)
	if err != nil {
		return 0, err
	}
	for _, tenant := range tenants {
		if err := s.seedBuiltInAuthorizationCatalogInTx(
			ctx, tenant.tenantID, tenant.policyRevisionHash, time.Now().UTC(),
		); err != nil {
			return 0, fmt.Errorf("reconcile authorization catalog for tenant %q: %w", tenant.tenantID, err)
		}
	}
	return len(tenants), nil
}

// ensureDeclarativeTenantQuery and ensureDeclarativeWorkspaceQuery insert
// the tenant/workspace slot only when missing. Unlike the bootstrap
// upserts they never update an existing row: declarative reconciliation
// runs on every startup and must not clobber an operator's tenant status
// or policy revision hash just to satisfy the provider-config FK.
const ensureDeclarativeTenantQuery = `
INSERT INTO tenants (tenant_id, status, display_handle_hash, policy_revision_hash, created_at, updated_at, tombstoned_at)
VALUES ($1, 'active', NULL, $2, $3, $3, NULL)
ON CONFLICT (tenant_id) DO NOTHING
`

const ensureDeclarativeWorkspaceQuery = `
INSERT INTO workspaces (tenant_id, workspace_id, status, display_handle_hash, policy_revision_hash, created_at, updated_at, tombstoned_at)
VALUES ($1, $2, 'active', NULL, $3, $4, $4, NULL)
ON CONFLICT (tenant_id, workspace_id) DO NOTHING
`

// EnsureTenantCatalogForDeclarativeProviders makes one tenant/workspace
// slot safe for declarative provider writes on a completely fresh
// database: it inserts the tenants and workspaces rows when missing
// (never updating existing rows) and seeds the built-in authorization
// catalog so group-role mapping role validation succeeds. This is the
// sso-only/disabled bootstrap-mode path, where BootstrapLocalIdentity —
// the usual creator of the default tenant — is skipped. Every statement
// is conflict-safe, so concurrent replicas may call it at once.
func (s *IdentitySubjectStore) EnsureTenantCatalogForDeclarativeProviders(
	ctx context.Context,
	tenantID string,
	workspaceID string,
	policyRevisionHash string,
	now time.Time,
) error {
	if s.database == nil {
		return errors.New("identity subject store database is required")
	}
	tenantID = strings.TrimSpace(tenantID)
	workspaceID = strings.TrimSpace(workspaceID)
	policyRevisionHash = strings.TrimSpace(policyRevisionHash)
	if tenantID == "" || workspaceID == "" || policyRevisionHash == "" {
		return errors.New("tenant_id, workspace_id, and policy_revision_hash are required")
	}
	// The tenant/workspace inserts below run on s.database outside the
	// catalog seed transaction: they and the catalog seed are NOT atomic,
	// and a seed failure leaves those rows in place for the next retry.
	if _, err := s.database.ExecContext(ctx, ensureDeclarativeTenantQuery, tenantID, policyRevisionHash, now.UTC()); err != nil {
		return fmt.Errorf("ensure tenant for declarative providers: %w", err)
	}
	if _, err := s.database.ExecContext(ctx, ensureDeclarativeWorkspaceQuery, tenantID, workspaceID, policyRevisionHash, now.UTC()); err != nil {
		return fmt.Errorf("ensure workspace for declarative providers: %w", err)
	}
	if err := s.SeedBuiltInAuthorizationCatalog(ctx, tenantID, policyRevisionHash, now.UTC()); err != nil {
		return fmt.Errorf("seed authorization catalog for declarative providers: %w", err)
	}
	return nil
}

// SeedBuiltInAuthorizationCatalog inserts the generated catalog's built-in
// roles and grants for one tenant. Inserts are conflict-safe and never update
// an existing role or grant, so retries do not overwrite operator changes.
func (s *IdentitySubjectStore) SeedBuiltInAuthorizationCatalog(
	ctx context.Context,
	tenantID string,
	policyRevisionHash string,
	createdAt time.Time,
) error {
	return s.seedBuiltInAuthorizationCatalogInTx(ctx, tenantID, policyRevisionHash, createdAt)
}

// seedBuiltInAuthorizationCatalogInTx validates inputs before opening any
// transaction, so missing-input errors win over the transaction-required
// error. A caller-owned transaction runs inline; a beginner gets a short
// transaction; anything else fails closed.
func (s *IdentitySubjectStore) seedBuiltInAuthorizationCatalogInTx(
	ctx context.Context, tenantID, policyRevisionHash string, createdAt time.Time,
) error {
	if s.database == nil {
		return errors.New("identity subject store database is required")
	}
	tenantID = strings.TrimSpace(tenantID)
	policyRevisionHash = strings.TrimSpace(policyRevisionHash)
	if tenantID == "" || policyRevisionHash == "" || createdAt.IsZero() {
		return errors.New("tenant_id, policy_revision_hash, and created_at are required for authorization catalog seeding")
	}
	if tx, ok := s.database.(db.Transaction); ok {
		return seedBuiltInAuthorizationCatalog(ctx, tx, tenantID, policyRevisionHash, createdAt)
	}
	if beginner, ok := s.database.(db.Beginner); ok {
		tx, err := beginner.Begin(ctx)
		if err != nil {
			return fmt.Errorf("begin authorization catalog seed transaction: %w", err)
		}
		defer func() { _ = tx.Rollback() }()
		if err := seedBuiltInAuthorizationCatalog(ctx, tx, tenantID, policyRevisionHash, createdAt); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("commit authorization catalog seed transaction: %w", err)
		}
		return nil
	}
	return ErrLocalIdentityTransactionRequired
}

type authorizationCatalogTenant struct {
	tenantID           string
	policyRevisionHash string
}

func scanAuthorizationCatalogTenants(ctx context.Context, rows db.Rows) ([]authorizationCatalogTenant, error) {
	defer func() { _ = rows.Close() }()
	tenants := make([]authorizationCatalogTenant, 0)
	for rows.Next() {
		var tenant authorizationCatalogTenant
		if err := rows.Scan(&tenant.tenantID, &tenant.policyRevisionHash); err != nil {
			return nil, fmt.Errorf("scan tenants for authorization catalog reconciliation: %w", err)
		}
		tenant.tenantID = strings.TrimSpace(tenant.tenantID)
		tenant.policyRevisionHash = strings.TrimSpace(tenant.policyRevisionHash)
		if tenant.tenantID == "" {
			return nil, errors.New("active tenant authorization catalog row requires tenant_id")
		}
		if tenant.policyRevisionHash == "" {
			tenant.policyRevisionHash = defaultAuthorizationCatalogPolicyRevisionHash
			slog.WarnContext(ctx,
				"legacy tenant has no policy revision; falling back to default bootstrap authorization catalog policy",
				"tenant_id", tenant.tenantID,
				"policy_revision_hash", tenant.policyRevisionHash,
			)
		}
		tenants = append(tenants, tenant)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("scan tenants for authorization catalog reconciliation: %w", err)
	}
	return tenants, nil
}

func seedBuiltInAuthorizationCatalog(
	ctx context.Context,
	tx db.Transaction,
	tenantID string,
	policyRevisionHash string,
	createdAt time.Time,
) error {
	tenantID = strings.TrimSpace(tenantID)
	policyRevisionHash = strings.TrimSpace(policyRevisionHash)
	if tenantID == "" || policyRevisionHash == "" || createdAt.IsZero() {
		return errors.New("tenant_id, policy_revision_hash, and created_at are required for authorization catalog seeding")
	}
	catalog, err := loadAuthorizationCatalog()
	if err != nil {
		return fmt.Errorf("load embedded authorization catalog: %w", err)
	}
	roles := append([]capabilitycatalog.BuiltInRole(nil), catalog.Authorization.Roles...)
	sort.Slice(roles, func(i, j int) bool { return roles[i].Role < roles[j].Role })
	for _, role := range roles {
		if err := lockLocalIdentityRoleUpsert(ctx, tx, tenantID, role.Role); err != nil {
			return fmt.Errorf("seed authorization catalog role %q lock: %w", role.Role, err)
		}
		if _, err := tx.ExecContext(
			ctx,
			seedBuiltInAuthorizationRoleQuery,
			tenantID,
			role.Role,
			localIdentityRoleKeyHash(role.Role),
			policyRevisionHash,
			createdAt,
		); err != nil {
			return fmt.Errorf("seed authorization catalog role %q: %w", role.Role, err)
		}
	}
	for _, grant := range catalogAuthorizationGrants(catalog.Authorization) {
		if _, err := tx.ExecContext(
			ctx,
			seedBuiltInAuthorizationGrantQuery,
			tenantID,
			grant.roleID,
			grant.grantID,
			grant.action,
			grant.feature,
			grant.dataClass,
			grant.scopeClass,
			policyRevisionHash,
			createdAt,
		); err != nil {
			return fmt.Errorf("seed authorization catalog grant %q/%q: %w", grant.roleID, grant.grantID, err)
		}
	}
	return nil
}

type authorizationCatalogGrant struct {
	roleID     string
	grantID    string
	action     string
	feature    string
	dataClass  string
	scopeClass string
}

func catalogAuthorizationGrants(catalog capabilitycatalog.AuthorizationCatalog) []authorizationCatalogGrant {
	familiesByAction := make(map[string][]capabilitycatalog.PermissionFamily)
	for _, family := range catalog.PermissionFamilies {
		familiesByAction[family.Action] = append(familiesByAction[family.Action], family)
	}
	grants := make([]authorizationCatalogGrant, 0)
	for _, role := range catalog.Roles {
		for _, roleGrant := range role.Grants {
			features := matchingAuthorizationFamilies(familiesByAction[roleGrant.Action], roleGrant)
			if len(features) == 0 {
				features = []string{roleGrant.Action}
			}
			for _, feature := range features {
				for _, dataClass := range roleGrant.DataClasses {
					for _, scopeClass := range roleGrant.ScopeLevels {
						grantID := authorizationCatalogGrantID(role.Role, feature, dataClass, scopeClass)
						grants = append(grants, authorizationCatalogGrant{
							roleID:     role.Role,
							grantID:    grantID,
							action:     roleGrant.Action,
							feature:    feature,
							dataClass:  dataClass,
							scopeClass: scopeClass,
						})
					}
				}
			}
		}
	}
	sort.Slice(grants, func(i, j int) bool {
		if grants[i].roleID != grants[j].roleID {
			return grants[i].roleID < grants[j].roleID
		}
		return grants[i].grantID < grants[j].grantID
	})
	return grants
}

func matchingAuthorizationFamilies(
	families []capabilitycatalog.PermissionFamily,
	roleGrant capabilitycatalog.RoleGrant,
) []string {
	matched := make([]string, 0, len(families))
	for _, family := range families {
		if !containsAll(roleGrant.DataClasses, family.DataClasses) ||
			!containsAll(roleGrant.ScopeLevels, family.ScopeLevels) {
			continue
		}
		matched = append(matched, family.Family)
	}
	sort.Strings(matched)
	return matched
}

func containsAll(have, wants []string) bool {
	values := make(map[string]struct{}, len(have))
	for _, value := range have {
		values[value] = struct{}{}
	}
	for _, want := range wants {
		if _, ok := values[want]; !ok {
			return false
		}
	}
	return true
}

func authorizationCatalogGrantID(roleID, feature, dataClass, scopeClass string) string {
	sum := sha256.Sum256([]byte(strings.Join([]string{roleID, feature, dataClass, scopeClass}, "\x00")))
	return "catalog:" + hex.EncodeToString(sum[:])
}

const listActiveTenantPolicyRevisionsQuery = `
SELECT tenant_id, policy_revision_hash
FROM tenants
WHERE status = 'active'
  AND tombstoned_at IS NULL
ORDER BY tenant_id ASC
`

// seedBuiltInAuthorizationRoleQuery skips on any conflict without
// touching the existing row. identity_roles carries two unique
// constraints: PRIMARY KEY (tenant_id, role_id) and the partial unique
// index identity_roles_tenant_key_idx on (tenant_id, role_key_hash)
// WHERE tombstoned_at IS NULL. Arbitrating only the PK leaks 23505 on
// the hash index when a divergent role_id already claims the same hash
// under concurrent startup, while arbitrating the partial index would
// miss PK conflicts from tombstoned built-in rows (excluded from that
// index). The bare ON CONFLICT DO NOTHING handles both safely.
const seedBuiltInAuthorizationRoleQuery = `
INSERT INTO identity_roles (
    tenant_id,
    role_id,
    role_key_hash,
    status,
    built_in,
    policy_revision_hash,
    created_at,
    updated_at,
    tombstoned_at
) VALUES ($1, $2, $3, 'active', true, $4, $5, $5, NULL)
ON CONFLICT DO NOTHING
`

const seedBuiltInAuthorizationGrantQuery = `
INSERT INTO identity_role_grants (
    tenant_id,
    role_id,
    grant_id,
    action,
    feature,
    data_class,
    scope_class,
    scope_id_hash,
    repository_id_hash,
    status,
    policy_revision_hash,
    effective_at,
    expires_at,
    tombstoned_at,
    created_at,
    updated_at
) VALUES ($1, $2, $3, $4, $5, $6, $7, NULL, NULL, 'active', $8, $9, NULL, NULL, $9, $9)
ON CONFLICT (tenant_id, role_id, grant_id) DO NOTHING
`
