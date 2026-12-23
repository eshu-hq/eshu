// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudflare

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudflare"
)

// TestBuildOriginIndexPreservesExactInt64Port proves an ALB listener port
// above 2^53 survives the origin-candidate payload decode exactly through
// PayloadInt. Through a plain json.Unmarshal the port became a float64
// whose scientific rendering no longer parses as an integer.
func TestBuildOriginIndexPreservesExactInt64Port(t *testing.T) {
	t.Parallel()

	const wantPort = 9007199254740993
	const albARN = "arn:aws:elasticloadbalancing:us-east-1:123456789012:loadbalancer/app/demo/abc"
	const listenerARN = albARN + "/listener/def"
	idx := buildTestOriginIndex(t, []cloudflare.OriginCandidateFact{
		awsListenerFact(albARN, listenerARN, wantPort, nil),
	})
	listeners := idx.listenersByALB[albARN]
	if len(listeners) != 1 {
		t.Fatalf("listenersByALB[%s] = %d listeners, want 1", albARN, len(listeners))
	}
	if listeners[0].Port != wantPort {
		t.Fatalf("Port = %d, want %d", listeners[0].Port, wantPort)
	}
}
