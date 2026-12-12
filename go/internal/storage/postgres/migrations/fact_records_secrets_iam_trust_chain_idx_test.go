// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/coordination"
)

// TestSecretsIAMTrustChainIndexMigrationShape pins migration 495 (#12614) as
// one isolated concurrent-index statement whose partial predicate covers
// exactly the secrets/IAM kinds the trust-chain expansion consumes and
// excludes tombstones. The Go bootstrap DDL and the expansion query carry
// the same literal list; the postgres package tests pin that side.
func TestSecretsIAMTrustChainIndexMigrationShape(t *testing.T) {
	t.Parallel()

	var migration string
	for _, def := range BootstrapDefinitions() {
		if strings.HasSuffix(def.Path, "495_fact_records_secrets_iam_trust_chain_idx.sql") {
			migration = def.SQL
			break
		}
	}
	if migration == "" {
		t.Fatal("migration 495 not found in BootstrapDefinitions()")
	}
	if !coordination.IsSoleConcurrentIndexStatement(migration) {
		t.Fatalf("migration 495 is not one concurrent index statement:\n%s", migration)
	}
	code := strings.TrimSpace(sqlLineCommentPattern.ReplaceAllString(migration, ""))
	if strings.Count(code, ";") != 1 {
		t.Fatalf("migration 495 must hold exactly one statement, got %d semicolons:\n%s", strings.Count(code, ";"), code)
	}
	if strings.Contains(code, "INCLUDE") {
		t.Fatalf("migration 495 carries useless INCLUDE columns:\n%s", code)
	}
	for _, want := range []string{
		"CREATE INDEX CONCURRENTLY IF NOT EXISTS fact_records_secrets_iam_trust_chain_idx",
		"ON fact_records (observed_at ASC, fact_id ASC)",
		"is_tombstone = FALSE",
		"'aws_iam_principal'",
		"'k8s_service_account'",
		"'k8s_service_account_token_posture'",
		"'vault_kv_metadata'",
		"'secrets_iam_coverage_warning'",
	} {
		if !strings.Contains(code, want) {
			t.Fatalf("migration 495 missing %q:\n%s", want, code)
		}
	}
	for _, unwanted := range []string{"'vault_auth_mount'", "'k8s_rbac_role'", "'aws_iam_instance_profile'", "'vault_identity_entity'"} {
		if strings.Contains(code, unwanted) {
			t.Fatalf("migration 495 widens to unconsumed kind %s:\n%s", unwanted, code)
		}
	}
}
