// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package handlers

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

func TestFactWriteStopWatchForBindsDatabase(t *testing.T) {
	firstDB := &fakeReducerDB{}
	secondDB := &fakeReducerDB{}

	first := factWriteStopWatchFor(firstDB, nil)
	second := factWriteStopWatchFor(secondDB, nil)

	if first == second {
		t.Fatal("factWriteStopWatchFor returned the same watch for two databases")
	}
	if first.DB != db.Queryer(firstDB) {
		t.Fatal("first watch is not bound to the first database")
	}
	if second.DB != db.Queryer(secondDB) {
		t.Fatal("second watch is not bound to the second database")
	}
}
