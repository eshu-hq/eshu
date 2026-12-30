// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ssmhost

import (
	"testing"
	"time"

	factsssm "github.com/eshu-hq/eshu/go/internal/contract/aws/ssmhost"
)

func TestSSMHostIndexUsesLayer1SSMHostBounds(t *testing.T) {
	t.Parallel()

	bounds := factsssm.Bounds{
		MaxCaptureAge:             time.Hour,
		MaxCrossTypeSkew:          15 * time.Minute,
		MaxPlatformObservationAge: time.Hour,
	}
	idx, err := BuildInventoryIndex(nil, bounds, time.Now().UTC())
	if err != nil || len(idx.Hosts) != 0 {
		t.Fatalf("BuildInventoryIndex(nil) = (%+v, %v)", idx, err)
	}
}
