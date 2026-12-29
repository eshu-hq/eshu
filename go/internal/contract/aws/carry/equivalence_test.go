// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package carry

import (
	"errors"
	"testing"
)

func TestCarryErrorContracts(t *testing.T) {
	err := &SourceChangedError{ScopeID: "s1", GenerationID: "g2", SourceGenerationID: "g1"}
	if !errors.Is(err, ErrSourceChanged) {
		t.Fatal("SourceChangedError must unwrap to ErrSourceChanged")
	}
	if err.FailureClass() != FailureClassSourceChanged || err.TerminalFailure() {
		t.Fatalf("unexpected error classification: class=%q terminal=%v", err.FailureClass(), err.TerminalFailure())
	}
	if CanonicalServiceKind("trusted_advisor") != ServiceTrustedAdvisor {
		t.Fatal("trusted_advisor must fold to trustedadvisor")
	}
	var nilObs *NonCarriedFailureObserver
	if nilObs.WarningCount() != 0 || nilObs.HasFailedSlices() || len(nilObs.FailedSlices()) != 0 {
		t.Fatal("nil observer must return zero values")
	}
}
