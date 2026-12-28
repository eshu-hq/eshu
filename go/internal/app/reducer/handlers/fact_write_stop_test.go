// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package handlers

import "testing"

func TestResetFactWriteStopWatchForTestResetsBinding(t *testing.T) {
	ResetFactWriteStopWatchForTest()
	first := factWriteStopWatchFor(&fakeReducerDB{}, nil)
	ResetFactWriteStopWatchForTest()
	second := factWriteStopWatchFor(&fakeReducerDB{}, nil)
	if first == second {
		t.Fatal("ResetFactWriteStopWatchForTest did not reset process-global watch")
	}
}
