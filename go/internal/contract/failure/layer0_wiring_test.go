// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package failure

import (
	"errors"
	"testing"
)

func TestLayer0FailureContract(t *testing.T) {
	if SharedEdgeTargetNotReadyFailureClass != "shared_edge_target_not_ready" {
		t.Fatalf("SharedEdgeTargetNotReadyFailureClass = %q, want %q", SharedEdgeTargetNotReadyFailureClass, "shared_edge_target_not_ready")
	}
	if DeployableUnitEdgeWriteUnverifiedFailureClass != "deployable_unit_edge_write_unverified" {
		t.Fatalf("DeployableUnitEdgeWriteUnverifiedFailureClass = %q, want %q", DeployableUnitEdgeWriteUnverifiedFailureClass, "deployable_unit_edge_write_unverified")
	}
	if SharedEdgeTargetNotReadyFailureClass == DeployableUnitEdgeWriteUnverifiedFailureClass {
		t.Fatalf("failure classes must differ")
	}
	if ErrDeployableUnitEdgeVerificationUnavailable == nil || ErrDeployableUnitEdgeVerificationUnavailable.Error() != "deployable unit edge verification unavailable: graph executor has no probe capability" {
		t.Fatalf("ErrDeployableUnitEdgeVerificationUnavailable = %q, want %q", ErrDeployableUnitEdgeVerificationUnavailable, "deployable unit edge verification unavailable: graph executor has no probe capability")
	}
	if ErrGenerationSuperseded == nil || ErrGenerationSuperseded.Error() != "semantic entity write superseded by a newer generation" {
		t.Fatalf("ErrGenerationSuperseded = %q, want %q", ErrGenerationSuperseded, "semantic entity write superseded by a newer generation")
	}
	if errors.Is(ErrGenerationSuperseded, ErrDeployableUnitEdgeVerificationUnavailable) {
		t.Fatalf("sentinels must be distinct")
	}
}
