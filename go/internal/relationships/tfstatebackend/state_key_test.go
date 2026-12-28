// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstatebackend

import (
	"context"
	"errors"
	"fmt"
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

// TestMatchStateKeyOwnersCompetingAfterEmptyFirstOwner pins the set-based
// hasCompetingOwners scan: an owner slice whose first element leaves a
// disambiguation field empty while later elements diverge from each other
// on that field is still competing and must fail closed as ambiguous.
func TestMatchStateKeyOwnersCompetingAfterEmptyFirstOwner(t *testing.T) {
	t.Parallel()

	base := func() StateKeyOwner {
		o := stateKeyOwner("repo-net", "", false)
		o.Row.BackendUID = "tb-net"
		o.Row.LocatorHash = "hash-net"
		return o
	}
	withField := func(values [3]func(*StateKeyOwner)) []StateKeyOwner {
		owners := make([]StateKeyOwner, 3)
		for i, apply := range values {
			owners[i] = base()
			apply(&owners[i])
		}
		return owners
	}
	noop := func(*StateKeyOwner) {}
	cases := []struct {
		name   string
		owners []StateKeyOwner
	}{
		{name: "empty env then qa and prod", owners: withField([3]func(*StateKeyOwner){
			noop,
			func(o *StateKeyOwner) { o.Environment = "qa" },
			func(o *StateKeyOwner) { o.Environment = "prod" },
		})},
		{name: "empty uid then uid-a and uid-b", owners: withField([3]func(*StateKeyOwner){
			func(o *StateKeyOwner) { o.Row.BackendUID = "" },
			func(o *StateKeyOwner) { o.Row.BackendUID = "uid-a" },
			func(o *StateKeyOwner) { o.Row.BackendUID = "uid-b" },
		})},
		{name: "empty locator hash then hash-a and hash-b", owners: withField([3]func(*StateKeyOwner){
			func(o *StateKeyOwner) { o.Row.LocatorHash = "" },
			func(o *StateKeyOwner) { o.Row.LocatorHash = "hash-a" },
			func(o *StateKeyOwner) { o.Row.LocatorHash = "hash-b" },
		})},
		{name: "empty account then acct-a and acct-b", owners: withField([3]func(*StateKeyOwner){
			noop,
			func(o *StateKeyOwner) { o.Account = "111122223333" },
			func(o *StateKeyOwner) { o.Account = "999988887777" },
		})},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if !hasCompetingOwners(tc.owners) {
				t.Fatalf("hasCompetingOwners(%+v) = false, want true", tc.owners)
			}
			_, _, err := MatchStateKeyOwners(stateKeyRequest("", false), tc.owners)
			if !errors.Is(err, ErrAmbiguousBackendOwner) {
				t.Fatalf("MatchStateKeyOwners() err = %v, want ErrAmbiguousBackendOwner", err)
			}
		})
	}
}

func TestMatchStateKeyOwnersContextDisambiguation(t *testing.T) {
	t.Parallel()

	ownerWithCtx := func(repo, bucket string, exact bool, account, env, uid string) StateKeyOwner {
		o := stateKeyOwner(repo, bucket, exact)
		o.Account = account
		o.Environment = env
		if uid != "" {
			o.Row.BackendUID = uid
		}
		return o
	}

	qaOwner := ownerWithCtx("repo-net-qa", "acme-qa-terraform-state", true, "111122223333", "qa", "tb-qa")
	prodOwner := ownerWithCtx("repo-net-prod", "acme-prod-terraform-state", true, "999988887777", "prod", "tb-prod")

	cases := []struct {
		name     string
		req      StateKeyRequest
		owners   []StateKeyOwner
		wantRepo string
		wantUID  string
		wantMode StateKeyResolutionMode
		wantErr  error
	}{
		{
			name: "reader bucket disambiguates QA vs prod shared state key",
			req: StateKeyRequest{
				Key:               BackendStateKey{BackendKind: "s3", StateKey: "stack-a/terraform.tfstate"},
				ConsumerRepoID:    "repo-app-qa",
				ReaderBucket:      "acme-qa-terraform-state",
				ReaderEnvironment: "qa",
			},
			owners:   []StateKeyOwner{qaOwner, prodOwner},
			wantRepo: "repo-net-qa",
			wantUID:  "tb-qa",
			wantMode: StateKeyModeUniqueKeyFallback,
		},
		{
			name: "reader account disambiguates shared state key across accounts",
			req: StateKeyRequest{
				Key:            BackendStateKey{BackendKind: "s3", StateKey: "stack-a/terraform.tfstate"},
				ConsumerRepoID: "repo-app-prod",
				ReaderAccount:  "999988887777",
			},
			owners:   []StateKeyOwner{qaOwner, prodOwner},
			wantRepo: "repo-net-prod",
			wantUID:  "tb-prod",
			wantMode: StateKeyModeUniqueKeyFallback,
		},
		{
			name: "reader environment disambiguates when buckets differ by service prefix",
			req: StateKeyRequest{
				Key:               BackendStateKey{BackendKind: "s3", StateKey: "stack-a/terraform.tfstate"},
				ConsumerRepoID:    "repo-app-qa",
				ReaderBucket:      "app-qa-terraform-state",
				ReaderEnvironment: "qa",
			},
			owners:   []StateKeyOwner{qaOwner, prodOwner},
			wantRepo: "repo-net-qa",
			wantUID:  "tb-qa",
			wantMode: StateKeyModeUniqueKeyFallback,
		},
		{
			name: "single monorepo multi-env backend disambiguates winning BackendUID",
			req: StateKeyRequest{
				Key:               BackendStateKey{BackendKind: "s3", StateKey: "stack-a/terraform.tfstate"},
				ConsumerRepoID:    "repo-app-qa",
				ReaderBucket:      "acme-qa-terraform-state",
				ReaderEnvironment: "qa",
			},
			owners: []StateKeyOwner{
				ownerWithCtx("repo-monorepo", "acme-qa-terraform-state", true, "111122223333", "qa", "tb-mono-qa"),
				ownerWithCtx("repo-monorepo", "acme-prod-terraform-state", true, "999988887777", "prod", "tb-mono-prod"),
			},
			wantRepo: "repo-monorepo",
			wantUID:  "tb-mono-qa",
			wantMode: StateKeyModeUniqueKeyFallback,
		},
		{
			name: "negative: staging reader against qa and prod owners fails closed",
			req: StateKeyRequest{
				Key:               BackendStateKey{BackendKind: "s3", StateKey: "stack-a/terraform.tfstate"},
				ConsumerRepoID:    "repo-app-staging",
				ReaderBucket:      "acme-staging-terraform-state",
				ReaderEnvironment: "staging",
			},
			owners:  []StateKeyOwner{qaOwner, prodOwner},
			wantErr: ErrAmbiguousBackendOwner,
		},
		{
			name: "negative: genuine ambiguity with two qa owners in same bucket fails closed",
			req: StateKeyRequest{
				Key:               BackendStateKey{BackendKind: "s3", StateKey: "stack-a/terraform.tfstate"},
				ConsumerRepoID:    "repo-app-qa",
				ReaderBucket:      "acme-qa-terraform-state",
				ReaderEnvironment: "qa",
			},
			owners: []StateKeyOwner{
				qaOwner,
				ownerWithCtx("repo-net-qa-dup", "acme-qa-terraform-state", true, "111122223333", "qa", "tb-qa-dup"),
			},
			wantErr: ErrAmbiguousBackendOwner,
		},
		{
			name: "negative: unresolved unknown-context competitor still fails closed",
			req: StateKeyRequest{
				Key:               BackendStateKey{BackendKind: "s3", StateKey: "stack-a/terraform.tfstate"},
				ConsumerRepoID:    "repo-app-qa",
				ReaderBucket:      "acme-qa-terraform-state",
				ReaderEnvironment: "qa",
			},
			owners: []StateKeyOwner{
				qaOwner,
				ownerWithCtx("repo-net-unknown", "", false, "", "", "tb-unknown"),
			},
			wantErr: ErrAmbiguousBackendOwner,
		},
		{
			name: "negative: conflicting AWS accounts do not cross-link on environment alone",
			req: StateKeyRequest{
				Key:               BackendStateKey{BackendKind: "s3", StateKey: "stack-a/terraform.tfstate"},
				ConsumerRepoID:    "repo-app-sandbox",
				ReaderAccount:     "333344445555",
				ReaderEnvironment: "qa",
			},
			owners:  []StateKeyOwner{qaOwner, prodOwner},
			wantErr: ErrAmbiguousBackendOwner,
		},
		{
			name: "negative: non-prod reader never matches prod owner",
			req: StateKeyRequest{
				Key:            BackendStateKey{BackendKind: "s3", StateKey: "stack-a/terraform.tfstate"},
				ConsumerRepoID: "repo-app-nonprod",
				ReaderBucket:   "acme-non-prod-terraform-state",
			},
			owners:  []StateKeyOwner{qaOwner, prodOwner},
			wantErr: ErrAmbiguousBackendOwner,
		},
		{
			name: "negative: pre-prod reader never matches sole prod owner",
			req: StateKeyRequest{
				Key:            BackendStateKey{BackendKind: "s3", StateKey: "stack-a/terraform.tfstate"},
				ConsumerRepoID: "repo-app-preprod",
				ReaderBucket:   "acme-pre-prod-terraform-state",
			},
			owners:  []StateKeyOwner{prodOwner},
			wantErr: ErrNoConfigRepoOwnsBackend,
		},
		{
			name: "negative: single-repo multi-env tfvars staging reader fails closed as ambiguous",
			req: StateKeyRequest{
				Key:               BackendStateKey{BackendKind: "s3", StateKey: "stack-a/terraform.tfstate"},
				ConsumerRepoID:    "repo-app-staging",
				ReaderBucket:      "acme-staging-terraform-state",
				ReaderEnvironment: "staging",
			},
			owners: []StateKeyOwner{
				func() StateKeyOwner {
					o := ownerWithCtx("repo-net", "acme-qa-terraform-state", true, "111122223333", "qa", "tb-net")
					o.Row.LocatorHash = "hash-qa"
					return o
				}(),
				func() StateKeyOwner {
					o := ownerWithCtx("repo-net", "acme-prod-terraform-state", true, "999988887777", "prod", "tb-net")
					o.Row.LocatorHash = "hash-prod"
					return o
				}(),
			},
			wantErr: ErrAmbiguousBackendOwner,
		},
		{
			name: "negative: single-repo multi-env tfvars context-less reader fails closed as ambiguous",
			req: StateKeyRequest{
				Key:            BackendStateKey{BackendKind: "s3", StateKey: "stack-a/terraform.tfstate"},
				ConsumerRepoID: "repo-app",
			},
			owners: []StateKeyOwner{
				func() StateKeyOwner {
					o := ownerWithCtx("repo-net", "acme-qa-terraform-state", true, "111122223333", "qa", "tb-net")
					o.Row.LocatorHash = "hash-qa"
					return o
				}(),
				func() StateKeyOwner {
					o := ownerWithCtx("repo-net", "acme-prod-terraform-state", true, "999988887777", "prod", "tb-net")
					o.Row.LocatorHash = "hash-prod"
					return o
				}(),
			},
			wantErr: ErrAmbiguousBackendOwner,
		},
		{
			name: "negative: monorepo multi-env staging reader fails closed as ambiguous",
			req: StateKeyRequest{
				Key:               BackendStateKey{BackendKind: "s3", StateKey: "stack-a/terraform.tfstate"},
				ConsumerRepoID:    "repo-app-staging",
				ReaderBucket:      "acme-staging-terraform-state",
				ReaderEnvironment: "staging",
			},
			owners: []StateKeyOwner{
				ownerWithCtx("repo-monorepo", "acme-qa-terraform-state", true, "111122223333", "qa", "tb-mono-qa"),
				ownerWithCtx("repo-monorepo", "acme-prod-terraform-state", true, "999988887777", "prod", "tb-mono-prod"),
			},
			wantErr: ErrAmbiguousBackendOwner,
		},
		{
			name: "negative: monorepo multi-env context-less reader fails closed as ambiguous",
			req: StateKeyRequest{
				Key:            BackendStateKey{BackendKind: "s3", StateKey: "stack-a/terraform.tfstate"},
				ConsumerRepoID: "repo-app",
			},
			owners: []StateKeyOwner{
				ownerWithCtx("repo-monorepo", "acme-qa-terraform-state", true, "111122223333", "qa", "tb-mono-qa"),
				ownerWithCtx("repo-monorepo", "acme-prod-terraform-state", true, "999988887777", "prod", "tb-mono-prod"),
			},
			wantErr: ErrAmbiguousBackendOwner,
		},
		{
			name: "negative: tier 2 does not exclude unknown-account competitor by bucket mismatch when tier 1 missed",
			req: StateKeyRequest{
				Key:               BackendStateKey{BackendKind: "s3", StateKey: "stack-a/terraform.tfstate"},
				ConsumerRepoID:    "repo-app-qa",
				ReaderBucket:      "app-qa-terraform-state",
				ReaderAccount:     "111122223333",
				ReaderEnvironment: "qa",
			},
			owners: []StateKeyOwner{
				ownerWithCtx("repo-net-qa", "net-qa-terraform-state", true, "111122223333", "qa", "tb-net-qa"),
				ownerWithCtx("repo-net-unknown", "other-terraform-state", true, "", "", "tb-net-unknown"),
			},
			wantErr: ErrAmbiguousBackendOwner,
		},
		{
			name: "positive: tier 2 excludes unknown-account competitor with conflicting environment",
			req: StateKeyRequest{
				Key:               BackendStateKey{BackendKind: "s3", StateKey: "stack-a/terraform.tfstate"},
				ConsumerRepoID:    "repo-app-qa",
				ReaderBucket:      "app-qa-terraform-state",
				ReaderAccount:     "111122223333",
				ReaderEnvironment: "qa",
			},
			owners: []StateKeyOwner{
				ownerWithCtx("repo-net-qa", "net-qa-terraform-state", true, "111122223333", "qa", "tb-net-qa"),
				ownerWithCtx("repo-net-prod", "net-prod-terraform-state", true, "", "prod", "tb-net-prod"),
			},
			wantRepo: "repo-net-qa",
			wantUID:  "tb-net-qa",
			wantMode: StateKeyModeUniqueKeyFallback,
		},
		{
			name: "negative: single-owner fallback rejects prod reader against qa-only sole owner",
			req: StateKeyRequest{
				Key:               BackendStateKey{BackendKind: "s3", StateKey: "stack-a/terraform.tfstate"},
				ConsumerRepoID:    "repo-app-prod",
				ReaderBucket:      "acme-prod-terraform-state",
				ReaderEnvironment: "prod",
			},
			owners:  []StateKeyOwner{qaOwner},
			wantErr: ErrNoConfigRepoOwnsBackend,
		},
		{
			name: "negative: single-owner fallback rejects conflicting account against sole owner",
			req: StateKeyRequest{
				Key:            BackendStateKey{BackendKind: "s3", StateKey: "stack-a/terraform.tfstate"},
				ConsumerRepoID: "repo-app-other",
				ReaderAccount:  "999988887777",
			},
			owners:  []StateKeyOwner{qaOwner},
			wantErr: ErrNoConfigRepoOwnsBackend,
		},
	}

	for _, tc := range cases {
		tc := tc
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
			if anchor.RepoID != tc.wantRepo || anchor.BackendUID != tc.wantUID || mode != tc.wantMode {
				t.Fatalf("MatchStateKeyOwners() = (repo=%q uid=%q mode=%q), want (repo=%q uid=%q mode=%q)",
					anchor.RepoID, anchor.BackendUID, mode, tc.wantRepo, tc.wantUID, tc.wantMode)
			}
		})
	}
}

// BenchmarkResolveStateKeyOwnersMultiStack exercises shared state-key
// disambiguation across 100 stacks, each with a QA and a prod owner sharing
// one state key, resolved in one batched ResolveStateKeyOwners call per
// iteration with QA reader context.
func BenchmarkResolveStateKeyOwnersMultiStack(b *testing.B) {
	const stacks = 100
	owners := make(map[BackendStateKey][]StateKeyOwner, stacks)
	reqs := make([]StateKeyRequest, 0, stacks)
	for i := 0; i < stacks; i++ {
		stateKey := fmt.Sprintf("stack-%03d/terraform.tfstate", i)
		key := BackendStateKey{BackendKind: "s3", StateKey: stateKey}
		qaRepo := fmt.Sprintf("repo-net-%03d-qa", i)
		prodRepo := fmt.Sprintf("repo-net-%03d-prod", i)
		qa := stateKeyOwner(qaRepo, "acme-qa-terraform-state", true)
		qa.StateKey = stateKey
		qa.Account = "111122223333"
		qa.Environment = "qa"
		qa.Row.BackendUID = fmt.Sprintf("tb-%03d-qa", i)
		prod := stateKeyOwner(prodRepo, "acme-prod-terraform-state", true)
		prod.StateKey = stateKey
		prod.Account = "999988887777"
		prod.Environment = "prod"
		prod.Row.BackendUID = fmt.Sprintf("tb-%03d-prod", i)
		owners[key] = []StateKeyOwner{qa, prod}
		reqs = append(reqs, StateKeyRequest{
			Key:               key,
			ConsumerRepoID:    fmt.Sprintf("repo-app-%03d-qa", i),
			ReaderBucket:      "acme-qa-terraform-state",
			ReaderAccount:     "111122223333",
			ReaderEnvironment: "qa",
		})
	}
	resolver := NewResolver(&stubStateKeyQuery{owners: owners})
	ctx := context.Background()
	got, err := resolver.ResolveStateKeyOwners(ctx, reqs)
	if err != nil || len(got) != stacks {
		b.Fatalf("warmup ResolveStateKeyOwners() = (%d, %v), want (%d, nil)", len(got), err, stacks)
	}
	for i, req := range reqs {
		res := got[req]
		wantUID := fmt.Sprintf("tb-%03d-qa", i)
		if res.Err != nil || res.Anchor.BackendUID != wantUID {
			b.Fatalf("warmup stack %d = %+v, want BackendUID=%q err=nil", i, res, wantUID)
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		got, err := resolver.ResolveStateKeyOwners(ctx, reqs)
		if err != nil {
			b.Fatalf("ResolveStateKeyOwners() error = %v", err)
		}
		if len(got) != stacks {
			b.Fatalf("ResolveStateKeyOwners() returned %d resolutions, want %d", len(got), stacks)
		}
	}
}
