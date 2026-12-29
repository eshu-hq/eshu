// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cicd

import "testing"

func TestShouldEmitCompletion(t *testing.T) {
	t.Parallel()

	if ShouldEmitCompletion(true, map[string]float64{CompletionChangedSignal: 1}) {
		t.Fatal("superseded result must not emit completion")
	}
	if !ShouldEmitCompletion(false, nil) {
		t.Fatal("absent signal must fail open and emit completion")
	}
	if ShouldEmitCompletion(false, map[string]float64{CompletionChangedSignal: 0}) {
		t.Fatal("explicit zero signal must suppress completion")
	}
	if !ShouldEmitCompletion(false, map[string]float64{CompletionChangedSignal: 1}) {
		t.Fatal("positive signal must emit completion")
	}
}
