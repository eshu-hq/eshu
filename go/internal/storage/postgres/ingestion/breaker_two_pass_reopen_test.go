// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ingestion

// Multi-pass proof of the maintenance reopen storm bound (#11593, #11728).
//
// The #11593 breaker parked a pass that would reopen most of a non-trivial
// pool and relied on the next pass to re-list the parked rows. It did not:
// the next pass memo-skipped them (#11728). The fix defers the wave's
// overflow into the durable owed set. These tests drive the real
// RunDeferredRelationshipMaintenance over a stateful fake database (memo
// rows, evidence rows and owed rows persist between passes; a reopen
// transaction's owed writes and reopens apply only on commit) and assert that
// every wanted replay lands within ceil(pool/budget)+1 passes. The stateful
// fake lives in ingestion_reopen_two_pass_fake_test.go.

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/testutil/logging"
)

// TestMaintenanceReopenBreakerParkedRowsReopenOnNextPass is the mandatory
// multi-pass proof of the storm bound (#11593, #11728), for both relationship
// domains.
//
// Pass 1 is clean (not degraded), lists 25 succeeded rows per domain, every
// partition a memo miss with new evidence. The wave admits floor(0.5 x 25) =
// 12 and defers 13 into the owed set. The reducer drains between passes.
// Pass 2 runs on the same catalog fingerprint, so every partition is a memo
// hit with no new evidence: before #11728 it reopened 0 rows and the parked
// replays were lost. Now the owed partitions stay wanted, so pass 2 replays 12
// of the 13 owed partitions and pass 3 the last one: every row reopens within
// ceil(25/12)+1 = 4 passes and the owed set ends empty.
func TestMaintenanceReopenBreakerParkedRowsReopenOnNextPass(t *testing.T) {
	logs := logging.CaptureStandardLogger(t)

	database := newTwoPassDB()
	store := NewIngestionStore(database)
	now := time.Date(2026, time.November, 28, 12, 0, 0, 0, time.UTC)
	store.Now = func() time.Time { return now }

	database.setPass(1)
	if err := store.RunDeferredRelationshipMaintenance(context.Background(), nil, nil); err != nil {
		t.Fatalf("pass 1 error = %v, want nil\nunknown=%v", err, database.unknown)
	}
	if got := database.insertedPerPass[1]; got < twoPassPartitions {
		t.Fatalf("pass 1 inserted evidence rows = %d, want >= %d\nlogs:\n%s", got, twoPassPartitions, logs.String())
	}
	if got := len(database.reopened[1]); got != 2*12 {
		t.Fatalf("pass 1 reopened %d rows, want 24 (12 per domain: floor(0.5 x 25))\nlogs:\n%s", got, logs.String())
	}
	for _, domain := range []string{"deployment_mapping", "code_import_repo_edge"} {
		if !strings.Contains(logs.String(), "maintenance_reopen_circuit_breaker_open domain="+domain) {
			t.Fatalf("pass 1 did not defer %s; storm-bound line missing\nlogs:\n%s", domain, logs.String())
		}
	}
	if got := len(database.owed); got != 2*13 {
		t.Fatalf("pass 1 owed rows = %d, want 26 (13 deferred per domain)", got)
	}
	if len(database.memo) != twoPassPartitions {
		t.Fatalf("pass 1 memo rows = %d, want %d", len(database.memo), twoPassPartitions)
	}

	replayed := map[string]int{}
	for _, id := range database.reopened[1] {
		replayed[id]++
	}
	const passBound = 4 // ceil(25/12)+1
	for pass := 2; pass <= passBound; pass++ {
		database.drain()
		database.setPass(pass)
		if err := store.RunDeferredRelationshipMaintenance(context.Background(), nil, nil); err != nil {
			t.Fatalf("pass %d error = %v, want nil\nunknown=%v", pass, err, database.unknown)
		}
		if pass == 2 && len(database.reopened[2]) != 2*12 {
			t.Fatalf("pass 2 reopened %d rows, want 24: the 13 owed partitions per domain must stay wanted "+
				"although every partition is now a memo hit with no new evidence (#11728)\nlogs:\n%s",
				len(database.reopened[2]), logs.String())
		}
		for _, id := range database.reopened[pass] {
			replayed[id]++
		}
	}
	for i := 0; i < twoPassPartitions; i++ {
		for _, id := range []string{fmt.Sprintf("wi-dm-%02d", i), fmt.Sprintf("wi-ci-%02d", i)} {
			if replayed[id] == 0 {
				t.Fatalf("%s never reopened within %d passes: a deferred replay was dropped\nlogs:\n%s", id, passBound, logs.String())
			}
		}
	}
	if got := len(database.owed); got != 0 {
		t.Fatalf("owed rows after the drain = %d, want 0", got)
	}
}
