// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package awscarry

import (
	"testing"

	awscarrycontract "github.com/eshu-hq/eshu/go/internal/contract/aws/carry"
)

func TestAWSCarryContractParity(t *testing.T) {
	t.Parallel()

	if len(NonCarriedServices()) != len(awscarrycontract.NonCarriedServices()) {
		t.Fatal("NonCarriedServices diverged from contract/aws/carry")
	}
	if GlobalRegion != awscarrycontract.GlobalRegion {
		t.Fatalf("GlobalRegion = %q, want %q", GlobalRegion, awscarrycontract.GlobalRegion)
	}
}
