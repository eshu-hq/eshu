// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var waitingItemsDMLPattern = regexp.MustCompile(`(?i)\b(DELETE\s+FROM|UPDATE)\s+reducer_waiting_items\b`)

// waitingItemsMutationAllowlist lists every non-test Go file under go/ allowed
// to issue UPDATE or DELETE statements against reducer_waiting_items (#11250).
var waitingItemsMutationAllowlist = map[string]string{
	"internal/storage/postgres/queue/reducer/store.go":             "WakeWaitingByKey (ReopenWaitingRowsQuery)",
	"internal/storage/postgres/queue/reducer/narrow.go":            "WakeNarrowedCorpusWaitsForScope",
	"internal/storage/postgres/queue/reducer/winners_wake.go":      "WakeWinnersWatermark",
	"internal/storage/postgres/queue/reducer/producer_terminal.go": "WakeProducerTerminalCrossScope",
	"internal/storage/postgres/queue/reducer/audit.go":             "reconcileWaitingRow (deleteWaitingRowQuery)",
	"internal/storage/postgres/retirement/store/purge_sql.go":      "scope retirement purge",
	"internal/storage/postgres/standalone_retirements_purge.go":    "standalone scope retirement purge",
}

// TestWaitingItemsMutationSitesCensused walks every non-test Go file under go/
// and fails if any new UPDATE or DELETE on reducer_waiting_items is introduced
// outside the audited wake, audit-reconcile, and retirement-purge files (#11250).
func TestWaitingItemsMutationSitesCensused(t *testing.T) {
	t.Parallel()
	goRoot := filepath.Join("..", "..", "..", "..", "..")
	seen := map[string]bool{}
	err := filepath.WalkDir(goRoot, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		body, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		if !waitingItemsDMLPattern.Match(body) {
			return nil
		}
		rel, relErr := filepath.Rel(goRoot, path)
		if relErr != nil {
			return relErr
		}
		rel = filepath.ToSlash(rel)
		seen[rel] = true
		if _, ok := waitingItemsMutationAllowlist[rel]; !ok {
			t.Errorf("%s issues UPDATE/DELETE on reducer_waiting_items outside waitingItemsMutationAllowlist (#11250)", rel)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk go/: %v", err)
	}
	for rel := range waitingItemsMutationAllowlist {
		if !seen[rel] {
			t.Errorf("stale waitingItemsMutationAllowlist entry: %s", rel)
		}
	}
}
