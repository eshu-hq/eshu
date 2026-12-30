// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package drift

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/testfixtures"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

// driftLiveProofFlavour keys the process bootstrap template for the drift
// live proofs. It is distinct from every other proof flavour so the full
// shipped bootstrap below never shares a template with a proof that applies
// a different flavour.
const driftLiveProofFlavour = "drift_live_proof"

// openDriftLiveDB opens a fresh disposable bootstrapped database for the
// drift live proofs, cloning the process template so the full bootstrap
// below runs once per process. Every proof seeds its own uniquely-suffixed
// fixtures, so no proof depends on shared-schema state: a private database
// is strictly stronger isolation than the shared working schema the
// pre-extraction openers used, and it keeps the EvalPlanQual and Claim
// proofs hermetic against rows another test (or an earlier run) left behind
// (#7479).
//
// Internal (package drift) test files cannot import the root postgres
// package for ApplyBootstrap — root now imports this package — so the
// template seed replays the shipped migration definitions through the shared
// testfixtures applier, which is exact on a fresh empty public database.
// The environment contract mirrors root's openIsolatedLiveDB: skip when
// ESHU_POSTGRES_DSN is unset, skip (never fail) when
// ESHU_POSTGRES_DISPOSABLE is absent.
func openDriftLiveDB(t *testing.T) (*sql.DB, context.Context) {
	t.Helper()
	dsn := os.Getenv("ESHU_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the real-Postgres aws_cloud_runtime_drift proofs")
	}
	if os.Getenv("ESHU_POSTGRES_DISPOSABLE") != "1" {
		t.Skip("set ESHU_POSTGRES_DISPOSABLE=1 to run this proof on a disposable PostgreSQL database (absent opt-in skips, never fails)")
	}
	admin, err := postgresproof.WithDatabase(dsn, "postgres")
	if err != nil {
		t.Fatalf("retarget drift proof DSN: %v", err)
	}
	template := postgresproof.OpenBootstrapTemplate(t, admin, "1", 5*time.Minute,
		driftLiveProofFlavour, testfixtures.ApplyShippedMigrations)
	_, database := postgresproof.OpenBootstrapTemplateClone(t, admin, "1", 5*time.Minute, template)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	t.Cleanup(cancel)
	return database, ctx
}
