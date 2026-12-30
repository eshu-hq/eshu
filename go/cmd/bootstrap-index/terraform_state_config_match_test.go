// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"testing"

	cyphercyphertfstate "github.com/eshu-hq/eshu/go/internal/storage/cypher/tfstate"
)

var (
	_ cyphercyphertfstate.TerraformStateConfigMatchResolver         = bootstrapTerraformStateConfigMatchResolver{}
	_ cyphercyphertfstate.TerraformStateExternalModuleMatchResolver = bootstrapTerraformStateConfigMatchResolver{}
)

// TestBootstrapTerraformStateConfigMatchResolverEmptyQueriesDoNotDialDriver proves both resolver methods return
// cleanly on an empty batch without touching the (nil) Bolt driver: the
// canonical writer may call them with zero candidates, and dialing would
// panic on the nil driver used here.
func TestBootstrapTerraformStateConfigMatchResolverEmptyQueriesDoNotDialDriver(t *testing.T) {
	t.Parallel()

	resolver := bootstrapTerraformStateConfigMatchResolver{}
	ctx := context.Background()

	counts, err := resolver.CountConfigMatchCandidates(ctx, nil)
	if err != nil {
		t.Fatalf("CountConfigMatchCandidates(nil) error = %v, want nil", err)
	}
	if counts != nil {
		t.Fatalf("CountConfigMatchCandidates(nil) = %v, want nil", counts)
	}

	counts, err = resolver.CountConfigMatchCandidates(ctx, []cyphercyphertfstate.TerraformStateConfigMatchQuery{})
	if err != nil || counts != nil {
		t.Fatalf("CountConfigMatchCandidates(empty) = (%v, %v), want (nil, nil)", counts, err)
	}

	matches, err := resolver.ResolveExternalModuleConfigMatches(ctx, nil)
	if err != nil {
		t.Fatalf("ResolveExternalModuleConfigMatches(nil) error = %v, want nil", err)
	}
	if matches != nil {
		t.Fatalf("ResolveExternalModuleConfigMatches(nil) = %v, want nil", matches)
	}

	matches, err = resolver.ResolveExternalModuleConfigMatches(ctx, []cyphercyphertfstate.TerraformStateExternalModuleMatchQuery{})
	if err != nil || matches != nil {
		t.Fatalf("ResolveExternalModuleConfigMatches(empty) = (%v, %v), want (nil, nil)", matches, err)
	}
}
