// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"strings"
	"testing"
)

func TestIdentitySubjectStoreEnsureSchemaUsesDefinitionSQL(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{}
	store := NewIdentitySubjectStore(db)
	if err := store.EnsureSchema(context.Background()); err != nil {
		t.Fatalf("EnsureSchema() error = %v", err)
	}
	if len(db.execs) != 1 {
		t.Fatalf("exec count = %d, want 1", len(db.execs))
	}
	if db.execs[0].query != IdentitySubjectSchemaSQL() {
		t.Fatal("EnsureSchema() did not execute IdentitySubjectSchemaSQL()")
	}
	if strings.Contains(strings.ToLower(db.execs[0].query), "token_value") {
		t.Fatal("EnsureSchema() SQL stores token values")
	}
}

func TestIdentitySubjectSchemaSQLIncludesSAMLSSO(t *testing.T) {
	t.Parallel()

	sql := IdentitySubjectSchemaSQL()
	for _, want := range []string{
		"CREATE TABLE IF NOT EXISTS identity_saml_authn_requests",
		"identity_saml_authn_requests_relay_state_idx",
		"identity_saml_authn_requests_pending_idx",
		"CREATE TABLE IF NOT EXISTS identity_saml_replay_keys",
		"identity_saml_replay_keys_expiry_idx",
		"ALTER TABLE identity_saml_authn_requests\n    ADD COLUMN IF NOT EXISTS return_to_path TEXT NULL;",
	} {
		if !strings.Contains(sql, want) {
			t.Fatalf("IdentitySubjectSchemaSQL() missing SAML SSO DDL marker %q", want)
		}
	}
}
