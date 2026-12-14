// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package auth

import (
	"context"
	"errors"
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/query/local"
	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

var _ local.ExternalIdentityProvisioner = (*corePostgresLocalIdentityAdapter)(nil)

// EnsureExternalIdentityUser implements local.ExternalIdentityProvisioner: it
// makes a GitHub or OIDC SSO subject durable so it can own a personal API
// token (#12783). A SubjectClass that must not be provisioned (SAML, local) is
// refused before any write.
func (a *corePostgresLocalIdentityAdapter) EnsureExternalIdentityUser(
	ctx context.Context,
	provision local.ExternalIdentityProvision,
) (string, error) {
	source, ok := pgstatus.ExternalIdentitySourceForSubjectClass(provision.SubjectClass)
	if !ok {
		return "", fmt.Errorf("subject class %q cannot be provisioned as an external identity", provision.SubjectClass)
	}
	userID, err := a.store.EnsureExternalIdentityUser(ctx, pgstatus.ExternalIdentityProvision{
		NewUserID:          provision.NewUserID,
		TenantID:           provision.TenantID,
		WorkspaceID:        provision.WorkspaceID,
		SubjectIDHash:      provision.SubjectIDHash,
		Source:             source,
		PolicyRevisionHash: provision.PolicyRevisionHash,
		RoleIDs:            append([]string(nil), provision.RoleIDs...),
		ObservedAt:         provision.ObservedAt,
	})
	return userID, translateExternalIdentityError(err)
}

// translateExternalIdentityError maps the store's refusal sentinels onto the
// handler's, keeping the store error in the chain.
func translateExternalIdentityError(err error) error {
	switch {
	case errors.Is(err, pgstatus.ErrExternalIdentityInactive):
		return fmt.Errorf("%w: %w", local.ErrExternalIdentityInactive, err)
	case errors.Is(err, pgstatus.ErrExternalIdentityNoDurableRoles):
		return fmt.Errorf("%w: %w", local.ErrExternalIdentityNoDurableRoles, err)
	default:
		return err
	}
}
