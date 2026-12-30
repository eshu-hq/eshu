// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package writer

import (
	"context"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/contract/canonical"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/testkit"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/tfstate"
)

type stubOwnershipResolver struct{}

func (stubOwnershipResolver) ResolveOwningRepoID(context.Context, string, string) (string, canonical.TerraformStateOwnershipOutcome) {
	return "", 0
}

type stubBackendOwnershipResolver struct{ stubOwnershipResolver }

func (stubBackendOwnershipResolver) ResolveOwningBackend(context.Context, string, string) (string, string, canonical.TerraformStateOwnershipOutcome) {
	return "", "", 0
}

type stubConfigMatchResolver struct{}

func (stubConfigMatchResolver) CountConfigMatchCandidates(context.Context, []tfstate.TerraformStateConfigMatchQuery) (map[string]int, error) {
	return nil, nil
}

// TestCanonicalNodeWriterTerraformStateResolversConfigured proves the #5443
// wiring-visibility contract: TerraformStateResolversConfigured must report
// each resolver's presence independently and must not panic on a nil
// receiver, since cmd/* wiring-level tests type-assert the constructed
// runtime.CanonicalWriter and call this accessor to prove their canonical
// writer construction actually attached both MATCHES_STATE resolvers rather
// than silently leaving them nil (see WithTerraformStateOwnershipResolver's
// "no MATCHES_STATE edges written" degradation).
func TestCanonicalNodeWriterTerraformStateResolversConfigured(t *testing.T) {
	t.Parallel()

	t.Run("neither wired", func(t *testing.T) {
		t.Parallel()
		writer := NewCanonicalNodeWriter(&testkit.RecordingExecutor{}, 500, nil)
		ownership, configMatch := writer.TerraformStateResolversConfigured()
		if ownership || configMatch {
			t.Fatalf("TerraformStateResolversConfigured() = (%v, %v), want (false, false)", ownership, configMatch)
		}
		if writer.TerraformStateBackendOwnershipConfigured() {
			t.Fatal("TerraformStateBackendOwnershipConfigured() = true, want false when unwired")
		}
	})

	t.Run("bare ownership resolver without backend resolution", func(t *testing.T) {
		t.Parallel()
		writer := NewCanonicalNodeWriter(&testkit.RecordingExecutor{}, 500, nil).
			WithTerraformStateOwnershipResolver(stubOwnershipResolver{}).
			WithTerraformStateConfigMatchResolver(stubConfigMatchResolver{})
		ownership, configMatch := writer.TerraformStateResolversConfigured()
		if !ownership || !configMatch {
			t.Fatalf("TerraformStateResolversConfigured() = (%v, %v), want (true, true)", ownership, configMatch)
		}
		if writer.TerraformStateBackendOwnershipConfigured() {
			t.Fatal("TerraformStateBackendOwnershipConfigured() = true, want false when ownership resolver omits ResolveOwningBackend")
		}
	})

	t.Run("backend ownership resolver wired", func(t *testing.T) {
		t.Parallel()
		writer := NewCanonicalNodeWriter(&testkit.RecordingExecutor{}, 500, nil).
			WithTerraformStateOwnershipResolver(&stubBackendOwnershipResolver{}).
			WithTerraformStateConfigMatchResolver(stubConfigMatchResolver{})
		ownership, configMatch := writer.TerraformStateResolversConfigured()
		if !ownership || !configMatch {
			t.Fatalf("TerraformStateResolversConfigured() = (%v, %v), want (true, true)", ownership, configMatch)
		}
		if !writer.TerraformStateBackendOwnershipConfigured() {
			t.Fatal("TerraformStateBackendOwnershipConfigured() = false, want true when ownership resolver implements tfstate.TerraformStateBackendOwnershipResolver")
		}
	})

	t.Run("nil receiver", func(t *testing.T) {
		t.Parallel()
		var writer *CanonicalNodeWriter
		ownership, configMatch := writer.TerraformStateResolversConfigured()
		if ownership || configMatch {
			t.Fatalf("TerraformStateResolversConfigured() on nil = (%v, %v), want (false, false)", ownership, configMatch)
		}
		if writer.TerraformStateBackendOwnershipConfigured() {
			t.Fatal("TerraformStateBackendOwnershipConfigured() on nil = true, want false")
		}
	})
}
