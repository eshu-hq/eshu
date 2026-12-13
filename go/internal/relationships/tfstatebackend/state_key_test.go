// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstatebackend

import (
	"context"
	"errors"
	"testing"
	"time"
)

func stateKeyOwner(repo, bucket string, exact bool) StateKeyOwner {
	return StateKeyOwner{
		Row:         TerraformBackendRow{RepoID: repo, ScopeID: repo + "-scope", CommitID: repo + "-c1", BackendKind: "s3", LocatorHash: repo + "-hash", BackendUID: repo + "-uid"},
		StateKey:    "stack-a/terraform.tfstate",
		Bucket:      bucket,
		BucketExact: exact,
	}
}

func stateKeyRequest(bucket string, exact bool) StateKeyRequest {
	return StateKeyRequest{
		Key:            BackendStateKey{BackendKind: "s3", StateKey: "stack-a/terraform.tfstate"},
		Bucket:         bucket,
		BucketExact:    exact,
		ConsumerRepoID: "consumer",
	}
}

func TestMatchStateKeyOwners(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		req      StateKeyRequest
		owners   []StateKeyOwner
		wantRepo string
		wantMode StateKeyResolutionMode
		wantErr  error
	}{
		{
			name:     "literal bucket and key match exactly",
			req:      stateKeyRequest("tfstate", true),
			owners:   []StateKeyOwner{stateKeyOwner("owner", "tfstate", true)},
			wantRepo: "owner",
			wantMode: StateKeyModeExactLocator,
		},
		{
			name:     "interpolated consumer bucket falls back to the unique key owner",
			req:      stateKeyRequest("", false),
			owners:   []StateKeyOwner{stateKeyOwner("owner", "tfstate", true)},
			wantRepo: "owner",
			wantMode: StateKeyModeUniqueKeyFallback,
		},
		{
			name:     "both buckets interpolated fall back to the unique key owner",
			req:      stateKeyRequest("", false),
			owners:   []StateKeyOwner{stateKeyOwner("owner", "", false)},
			wantRepo: "owner",
			wantMode: StateKeyModeUniqueKeyFallback,
		},
		{
			name:     "literal consumer bucket falls back when the owner bucket is interpolated",
			req:      stateKeyRequest("tfstate", true),
			owners:   []StateKeyOwner{stateKeyOwner("owner", "", false)},
			wantRepo: "owner",
			wantMode: StateKeyModeUniqueKeyFallback,
		},
		{
			name:    "literal buckets that disagree never match",
			req:     stateKeyRequest("tfstate-a", true),
			owners:  []StateKeyOwner{stateKeyOwner("owner", "tfstate-b", true)},
			wantErr: ErrNoConfigRepoOwnsBackend,
		},
		{
			name:    "self owner is excluded",
			req:     stateKeyRequest("", false),
			owners:  []StateKeyOwner{stateKeyOwner("consumer", "", false)},
			wantErr: ErrNoConfigRepoOwnsBackend,
		},
		{
			name:    "no owner",
			req:     stateKeyRequest("", false),
			wantErr: ErrNoConfigRepoOwnsBackend,
		},
		{
			name:    "two non-self key owners are ambiguous",
			req:     stateKeyRequest("", false),
			owners:  []StateKeyOwner{stateKeyOwner("owner-1", "", false), stateKeyOwner("owner-2", "x", true), stateKeyOwner("consumer", "", false)},
			wantErr: ErrAmbiguousBackendOwner,
		},
		{
			name:     "exact owner wins over a fallback-only owner",
			req:      stateKeyRequest("tfstate", true),
			owners:   []StateKeyOwner{stateKeyOwner("fallback", "", false), stateKeyOwner("exact", "tfstate", true)},
			wantRepo: "exact",
			wantMode: StateKeyModeExactLocator,
		},
		{
			name:    "two exact owners are ambiguous",
			req:     stateKeyRequest("tfstate", true),
			owners:  []StateKeyOwner{stateKeyOwner("exact-1", "tfstate", true), stateKeyOwner("exact-2", "tfstate", true)},
			wantErr: ErrAmbiguousBackendOwner,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			anchor, mode, err := MatchStateKeyOwners(tc.req, tc.owners)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("MatchStateKeyOwners() err = %v, want %v", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("MatchStateKeyOwners() err = %v, want nil", err)
			}
			if anchor.RepoID != tc.wantRepo || mode != tc.wantMode {
				t.Fatalf("MatchStateKeyOwners() = (%q, %q), want (%q, %q)", anchor.RepoID, mode, tc.wantRepo, tc.wantMode)
			}
		})
	}
}

type stubStateKeyQuery struct {
	stubQuery
	owners map[BackendStateKey][]StateKeyOwner
	calls  int
}

func (s *stubStateKeyQuery) ListTerraformBackendsByStateKeys(
	_ context.Context, keys []BackendStateKey,
) (map[BackendStateKey][]StateKeyOwner, error) {
	s.calls++
	out := make(map[BackendStateKey][]StateKeyOwner, len(keys))
	for _, key := range keys {
		out[key] = s.owners[key]
	}
	return out, nil
}

func TestResolveStateKeyOwnersBatchesOneQuery(t *testing.T) {
	t.Parallel()

	newer := stateKeyOwner("owner", "", false)
	newer.Row.CommitID = "owner-c2"
	newer.Row.CommitObservedAt = time.Unix(200, 0)
	older := stateKeyOwner("owner", "", false)
	older.Row.CommitObservedAt = time.Unix(100, 0)
	query := &stubStateKeyQuery{owners: map[BackendStateKey][]StateKeyOwner{
		{BackendKind: "s3", StateKey: "stack-a/terraform.tfstate"}: {older, newer},
	}}
	resolver := NewResolver(query)
	req := stateKeyRequest("", false)
	unknown := StateKeyRequest{Key: BackendStateKey{BackendKind: "s3", StateKey: "missing.tfstate"}, ConsumerRepoID: "consumer"}

	got, err := resolver.ResolveStateKeyOwners(context.Background(), []StateKeyRequest{req, unknown, req})
	if err != nil {
		t.Fatalf("ResolveStateKeyOwners() err = %v", err)
	}
	if query.calls != 1 {
		t.Fatalf("query calls = %d, want 1 batched call", query.calls)
	}
	if res := got[req]; res.Err != nil || res.Anchor.CommitID != "owner-c2" || res.Mode != StateKeyModeUniqueKeyFallback {
		t.Fatalf("resolution = %#v, want latest owner commit via unique-key fallback", res)
	}
	if res := got[unknown]; !errors.Is(res.Err, ErrNoConfigRepoOwnsBackend) {
		t.Fatalf("unknown resolution err = %v, want ErrNoConfigRepoOwnsBackend", res.Err)
	}
}

func TestResolveStateKeyOwnersWithoutPortFailsClosed(t *testing.T) {
	t.Parallel()

	req := stateKeyRequest("", false)
	got, err := NewResolver(&stubQuery{}).ResolveStateKeyOwners(context.Background(), []StateKeyRequest{req})
	if err != nil {
		t.Fatalf("ResolveStateKeyOwners() err = %v", err)
	}
	if !errors.Is(got[req].Err, ErrNoConfigRepoOwnsBackend) {
		t.Fatalf("err = %v, want ErrNoConfigRepoOwnsBackend when the port has no state-key read", got[req].Err)
	}
}
