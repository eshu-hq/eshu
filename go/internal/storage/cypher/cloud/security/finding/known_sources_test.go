// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"context"
	"slices"
	"testing"
)

// TestListScopeSourceServicesWithoutReaderNamesEveryFeed pins the closed set a
// writer without a read probe retracts from. It includes the legacy inspector
// token, which the Postgres finding store prunes on an inspector2 slice, so the
// graph must retract it too (eshu-hq/eshu#12543). The reducer's slice parity
// test carries a copy of this list.
func TestListScopeSourceServicesWithoutReaderNamesEveryFeed(t *testing.T) {
	t.Parallel()

	got, err := NewGraphWriter(nil, nil, 0).ListScopeSourceServices(
		context.Background(), []string{"aws:123456789012:us-east-1"}, nil,
	)
	if err != nil {
		t.Fatalf("ListScopeSourceServices() error = %v", err)
	}
	want := []string{"config", "guardduty", "health", "inspector", "inspector2", "securityhub"}
	if !slices.Equal(got, want) {
		t.Fatalf("ListScopeSourceServices() = %v, want %v", got, want)
	}
}
