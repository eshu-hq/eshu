// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"testing"
	"time"
)

func awaitLoadStarted(t *testing.T, q *flightQueryer) {
	t.Helper()
	select {
	case <-q.loadStarted:
	case <-time.After(10 * time.Second):
		t.Fatal("load never started")
	}
}
