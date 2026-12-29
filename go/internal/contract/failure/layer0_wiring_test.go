// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package failure

import (
	"errors"
	"testing"
)

func TestLayer0FailureContract(t *testing.T) {
	if SharedEdgeTargetNotReadyFailureClass == "" {
		t.Fatalf("SharedEdgeTargetNotReadyFailureClass must not be empty")
	}
	if DeployableUnitEdgeWriteUnverifiedFailureClass == "" {
		t.Fatalf("DeployableUnitEdgeWriteUnverifiedFailureClass must not be empty")
	}
	if SharedEdgeTargetNotReadyFailureClass == DeployableUnitEdgeWriteUnverifiedFailureClass {
		t.Fatalf("failure classes must differ")
	}
	if ErrDeployableUnitEdgeVerificationUnavailable == nil {
		t.Fatalf("ErrDeployableUnitEdgeVerificationUnavailable must not be nil")
	}
	if ErrGenerationSuperseded == nil {
		t.Fatalf("ErrGenerationSuperseded must not be nil")
	}
	if errors.Is(ErrGenerationSuperseded, ErrDeployableUnitEdgeVerificationUnavailable) {
		t.Fatalf("sentinels must be distinct")
	}
}
