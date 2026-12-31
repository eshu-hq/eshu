// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

// De-enrolled from the live-postgres-readiness plan under the drift-gate
// option A (PR #9544, steer 6530394665, second round): the no-policy
// plain-write API assertions are suspended while the no-policy path stays
// proven end to end by the enrolled Disengaged handler test, and the code
// below stays to re-enroll in the post-refit follow-up.

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/eshu-hq/eshu/go/internal/facts"
	supplyimpact "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/impact"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

// staticOnlyExpansion, onboardingProofIntent, and checkPlainStaticLoad are
// shared root helpers in impact_fill_helpers_test.go; this legacy-scheduled
// file stays at its root path so the frozen exemption digest keeps binding
// it, and the helpers moved there once instead of being duplicated.

// TestAuthorizedImpactLoaderWithoutAuthorityTablesLeavesPlainWriteLive
// repeats the proof on an isolated schema where the authority layout is
// skipped entirely, so the engagement probe meets a missing relation
// instead of an empty one.
func TestAuthorizedImpactLoaderWithoutAuthorityTablesLeavesPlainWriteLive(t *testing.T) {
	adminDSN := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if adminDSN == "" {
		t.Skip("set ESHU_POSTGRES_DSN and ESHU_POSTGRES_DISPOSABLE=1 to run the loader onboarding proof")
	}
	if os.Getenv("ESHU_POSTGRES_DISPOSABLE") != "1" {
		t.Skip("set ESHU_POSTGRES_DISPOSABLE=1 to run this proof on a disposable PostgreSQL database (absent opt-in skips, never fails)")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	t.Cleanup(cancel)
	admin, err := sql.Open("pgx", adminDSN)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	// Pin pg_trgm in public before creating the schema, like the shared
	// isolated-schema helper: without it the content trigram index in
	// migration 004 fails with gin_trgm_ops does not exist (42704).
	postgresproof.InstallTrigramExtension(ctx, t, admin)
	schema := fmt.Sprintf("onboarding_noschema_%d", time.Now().UnixNano())
	if _, err := admin.ExecContext(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatalf("create schema: %v", err)
	}
	t.Cleanup(func() {
		_, _ = admin.ExecContext(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
	})
	sep := "?"
	if strings.Contains(adminDSN, "?") {
		sep = "&"
	}
	isolated, err := sql.Open("pgx", adminDSN+sep+"search_path="+schema+",public")
	if err != nil {
		t.Fatalf("open isolated pool: %v", err)
	}
	t.Cleanup(func() { _ = isolated.Close() })
	if err := ApplyBootstrap(ctx, SQLDB{DB: isolated}); err != nil {
		t.Fatalf("apply bootstrap schema: %v", err)
	}
	loader := supplyimpact.NewAuthorizedSupplyChainImpactEvidenceLoader(SQLDB{DB: isolated}, AuthorizedImpactFactStoreSeams())
	if loader == nil {
		t.Fatal("authorized impact loader is unavailable on a repeatable-read store")
	}
	envelopes := []facts.Envelope{{FactID: "onboarding-static-fact-1", ScopeID: "onboarding-proof-scope", GenerationID: "onboarding-proof-generation-1"}}
	loaded, err := loader.ListAuthorizedSupplyChainImpactEvidence(ctx, onboardingProofIntent(), staticOnlyExpansion(envelopes))
	if err != nil {
		t.Fatalf("loader without authority tables: %v", err)
	}
	checkPlainStaticLoad(t, loaded)
}
