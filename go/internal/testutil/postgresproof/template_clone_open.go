// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgresproof

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"
	"time"
)

// keepCloneEnv names the opt-in that leaves an opened clone database in place.
const keepCloneEnv = "ESHU_PROOF_KEEP_DB"

// OpenBootstrapTemplateClone clones template and returns the open handle,
// registering the close and the force-drop on the test's cleanup. An absent
// DSN skips like the other disposable openers. opts adjust the clone handle's
// connections; the administrative connection is not affected.
func OpenBootstrapTemplateClone(
	t testing.TB,
	adminDSN, optIn string,
	timeout time.Duration,
	template string,
	opts ...OpenOption,
) (context.Context, *sql.DB) {
	t.Helper()
	if strings.TrimSpace(adminDSN) == "" {
		t.Skip(missingAdminDSNSkipMessage())
	}
	settings, err := resolveOpenOptions(opts)
	if err != nil {
		t.Fatalf("open bootstrap template clone: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	t.Cleanup(cancel)
	db, clone, cleanup, err := cloneBootstrapTemplate(ctx, adminDSN, optIn, template, settings)
	if err != nil {
		t.Fatalf("clone bootstrap template database: %v", err)
	}
	settings.log(t)
	// ESHU_PROOF_KEEP_DB=1 keeps the clone for a lab run that measures against the seeded
	// database afterwards: the handle is closed at the end of the test and the database is
	// left in place, named in the test log. The operator drops it by hand. Unset, the
	// clone is dropped and verified as before.
	if os.Getenv(keepCloneEnv) == "1" {
		t.Logf("%s=1: keeping clone database %q; drop it by hand when finished", keepCloneEnv, clone)
		t.Cleanup(func() { _ = db.Close() })
		return ctx, db
	}
	// t.Cleanup runs LIFO: registerCloneTeardown registers the drop
	// verification first so it runs after the clone cleanup and reports a
	// leaked clone loudly, matching the DiscardBootstrapTemplates contract.
	registerCloneTeardown(t, func() { verifyCloneDropped(t, adminDSN, optIn, clone) }, cleanup)
	return ctx, db
}
