// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package resolver

import (
	"context"
	"errors"
	"testing"
)

func TestNilResolverFailsClosed(t *testing.T) {
	r := NewResolver(nil)
	_, err := r.ResolveConfigCommitForBackend(context.Background(), "s3", "hash1")
	if !errors.Is(err, ErrNoConfigRepoOwnsBackend) {
		t.Fatalf("got err = %v, want ErrNoConfigRepoOwnsBackend", err)
	}
	_, _, err = MatchStateKeyOwners(StateKeyRequest{
		Key: BackendStateKey{BackendKind: "s3", StateKey: "k"},
	}, nil)
	if !errors.Is(err, ErrNoConfigRepoOwnsBackend) {
		t.Fatalf("MatchStateKeyOwners(nil) = %v, want ErrNoConfigRepoOwnsBackend", err)
	}
}
