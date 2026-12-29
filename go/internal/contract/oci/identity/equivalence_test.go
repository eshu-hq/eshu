// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package identity

import "testing"

func TestShouldEmitIdentityCompletion(t *testing.T) {
	t.Parallel()

	if ShouldEmitIdentityCompletion(true, map[string]float64{SupportChangedSignal: 1}) {
		t.Fatal("superseded result must not emit identity completion")
	}
	if !ShouldEmitIdentityCompletion(false, nil) {
		t.Fatal("absent signal must fail open and emit identity completion")
	}
	if ShouldEmitIdentityCompletion(false, map[string]float64{SupportChangedSignal: 0}) {
		t.Fatal("explicit zero signal must suppress identity completion")
	}
	if !ShouldEmitIdentityCompletion(false, map[string]float64{SupportChangedSignal: 1}) {
		t.Fatal("positive signal must emit identity completion")
	}
}
