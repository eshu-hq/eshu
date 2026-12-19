// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"strings"
	"testing"
)

// bootstrapCredentialSQLConstants enumerates every SQL constant in
// identity_bootstrap_credential_sql.go by name so the #12822 invariant below
// covers the whole file: a new constant added there must be added here and
// thereby classified as reading or not reading the ciphertext column.
func bootstrapCredentialSQLConstants() map[string]string {
	return map[string]string{
		"bootstrapCredentialLockQuery":                  bootstrapCredentialLockQuery,
		"generateBootstrapCredentialQuery":              generateBootstrapCredentialQuery,
		"selectBootstrapCredentialQuery":                selectBootstrapCredentialQuery,
		"consumeBootstrapCredentialQuery":               consumeBootstrapCredentialQuery,
		"selectBootstrapCredentialUsernameHashQuery":    selectBootstrapCredentialUsernameHashQuery,
		"selectBootstrapCredentialSubjectQuery":         selectBootstrapCredentialSubjectQuery,
		"selectSetupNeededQuery":                        selectSetupNeededQuery,
		"selectSetupClaimOpenQuery":                     selectSetupClaimOpenQuery,
		"selectBootstrapSetupCompletedBySlotQuery":      selectBootstrapSetupCompletedBySlotQuery,
		"selectBootstrapSetupStateBySlotQuery":          selectBootstrapSetupStateBySlotQuery,
		"selectBootstrapSetupCompletedStateQuery":       selectBootstrapSetupCompletedStateQuery,
		"completeSetupSealQuery":                        completeSetupSealQuery,
		"completeSetupSealBySlotQuery":                  completeSetupSealBySlotQuery,
		"consumeSetupBootstrapCredentialDeferredQuery":  consumeSetupBootstrapCredentialDeferredQuery,
		"reopenSetupQuery":                              reopenSetupQuery,
		"selectLocalIdentitySubjectCollisionQuery":      selectLocalIdentitySubjectCollisionQuery,
		"renameLocalIdentityUserQuery":                  renameLocalIdentityUserQuery,
		"updateBootstrapCredentialSubjectQuery":         updateBootstrapCredentialSubjectQuery,
		"selectBootstrapCredentialOwnerUserIDQuery":     selectBootstrapCredentialOwnerUserIDQuery,
		"resetBootstrapCredentialQuery":                 resetBootstrapCredentialQuery,
		"rotateBootstrapCredentialPasswordQuery":        rotateBootstrapCredentialPasswordQuery,
		"revokeBootstrapCredentialRecoveryFactorsQuery": revokeBootstrapCredentialRecoveryFactorsQuery,
		"revokeBootstrapCredentialRecoveryCodesQuery":   revokeBootstrapCredentialRecoveryCodesQuery,
	}
}

// whereClauseOf returns the text of query from its first WHERE keyword
// onward — the predicate tail whose column references Postgres charges as
// reads for privilege checks — or "" when the statement has no WHERE.
func whereClauseOf(query string) string {
	idx := strings.Index(query, "WHERE")
	if idx < 0 {
		return ""
	}
	return query[idx:]
}

// TestOnlySelectBootstrapCredentialReadsSealedCredential is the hermetic half
// of #12822: across every SQL constant in identity_bootstrap_credential_
// sql.go, only selectBootstrapCredentialQuery (the operator retrieval path)
// may read sealed_credential. Concretely, no other constant's WHERE tail may
// reference the ciphertext column — writes stay confined to SET / INSERT
// column lists, which need only UPDATE / INSERT privilege — and
// reopenSetupQuery, whose old CASE read the column in its SET expression,
// must not reference it anywhere. The login-role statements instead gate on
// envelope_present. The live half
// (TestIdentityBootstrapEnvelopePresentLeastPrivilegeLive) proves the same
// contract against Postgres column privileges.
func TestOnlySelectBootstrapCredentialReadsSealedCredential(t *testing.T) {
	t.Parallel()

	constants := bootstrapCredentialSQLConstants()

	// Positive control: the retrieval query really does read the ciphertext,
	// so a renamed column cannot turn every assertion below vacuous.
	if !strings.Contains(selectBootstrapCredentialQuery, "sealed_credential") {
		t.Fatalf("selectBootstrapCredentialQuery must read sealed_credential:\n%s", selectBootstrapCredentialQuery)
	}

	for name, query := range constants {
		if name == "selectBootstrapCredentialQuery" {
			continue
		}
		if tail := whereClauseOf(query); strings.Contains(tail, "sealed_credential") {
			t.Errorf("%s WHERE clause reads sealed_credential; only selectBootstrapCredentialQuery may:\n%s", name, query)
		}
	}

	if strings.Contains(reopenSetupQuery, "sealed_credential") {
		t.Errorf("reopenSetupQuery must never reference sealed_credential:\n%s", reopenSetupQuery)
	}
	if !strings.Contains(reopenSetupQuery, "NOT envelope_present") {
		t.Errorf("reopenSetupQuery must gate on NOT envelope_present:\n%s", reopenSetupQuery)
	}
	if tail := whereClauseOf(consumeBootstrapCredentialQuery); !strings.Contains(tail, "envelope_present = TRUE") {
		t.Errorf("consumeBootstrapCredentialQuery WHERE must gate on envelope_present = TRUE:\n%s", consumeBootstrapCredentialQuery)
	}
}
