// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package identity

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	capabilitycatalog "github.com/eshu-hq/eshu/go/internal/conformance/catalog"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

var loadAuthorizationCatalog = capabilitycatalog.Load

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
