// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package auth

import (
	"database/sql"
	"net/http"
	"testing"
	"time"
)

// TestNewCoreProviderConfigConnectionTesterNilProbe proves the wiring
// fail-closed: with a database but no probe client the tester is literal
// nil (test-connection/enable then answer the existing audited 503), and
// with a probe client it is built. Never a synthesized default client
// (issue #11862).
func TestNewCoreProviderConfigConnectionTesterNilProbe(t *testing.T) {
	t.Parallel()
	database, err := sql.Open("authfail", "")
	if err != nil {
		t.Fatalf("open fixture db: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	if tester := newCoreProviderConfigConnectionTester(database, nil, nil); tester != nil {
		t.Fatalf("newCoreProviderConfigConnectionTester(db, nil, nil) = %T, want literal nil interface", tester)
	}
	if tester := newCoreProviderConfigConnectionTester(nil, nil, &http.Client{Timeout: time.Second}); tester != nil {
		t.Fatalf("newCoreProviderConfigConnectionTester(nil, nil, probe) = %T, want literal nil interface", tester)
	}
	if tester := newCoreProviderConfigConnectionTester(database, nil, &http.Client{Timeout: time.Second}); tester == nil {
		t.Fatal("newCoreProviderConfigConnectionTester(db, nil, probe) = nil, want non-nil tester")
	}
}
