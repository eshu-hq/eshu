// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/local"
	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

func TestTranslateExternalIdentityErrorKeepsBothSentinels(t *testing.T) {
	t.Parallel()
	cases := []struct {
		store error
		want  error
	}{
		{pgstatus.ErrExternalIdentityInactive, local.ErrExternalIdentityInactive},
		{pgstatus.ErrExternalIdentityNoDurableRoles, local.ErrExternalIdentityNoDurableRoles},
	}
	for _, tc := range cases {
		got := translateExternalIdentityError(tc.store)
		if !errors.Is(got, tc.want) || !errors.Is(got, tc.store) {
			t.Fatalf("translate(%v) = %v, want both the handler and store sentinels reachable", tc.store, got)
		}
	}
	other := errors.New("connection reset")
	if got := translateExternalIdentityError(other); got != other {
		t.Fatalf("translate(other) = %v, want it passed through unchanged", got)
	}
	if got := translateExternalIdentityError(nil); got != nil {
		t.Fatalf("translate(nil) = %v, want nil", got)
	}
}

func TestEnsureExternalIdentityUserRefusesNonProvisionableClassBeforeAnyWrite(t *testing.T) {
	t.Parallel()
	// A nil-database store would fail loudly if the adapter reached it, so a
	// returned classification error proves nothing was written.
	adapter := &postgresLocalIdentityAdapter{store: pgstatus.NewIdentitySubjectStore(nil)}
	for _, class := range []string{"external_saml", "local_user", ""} {
		_, err := adapter.EnsureExternalIdentityUser(context.Background(), local.ExternalIdentityProvision{SubjectClass: class})
		if err == nil {
			t.Fatalf("class %q: error = nil, want a refusal", class)
		}
	}
}

func TestSubjectClassConstantsMatchStoreMapping(t *testing.T) {
	t.Parallel()
	for _, class := range []string{local.SubjectClassExternalGitHubUser, local.SubjectClassExternalOIDCUser} {
		if _, ok := pgstatus.ExternalIdentitySourceForSubjectClass(class); !ok {
			t.Fatalf("handler class %q has no store source; the two string tables drifted", class)
		}
	}
}

func TestLocalIdentityHandlerStoreCanProvisionExternalIdentities(t *testing.T) {
	t.Parallel()
	// The handler discovers provisioning by type assertion on its Store, so a
	// wrapper added around the adapter would silently disable SSO tokens.
	handler := newLocalIdentityHandler(&sql.DB{}, nil, nil, "")
	if _, ok := any(handler.Store).(local.ExternalIdentityProvisioner); !ok {
		t.Fatalf("handler store %T does not implement ExternalIdentityProvisioner", handler.Store)
	}
}
