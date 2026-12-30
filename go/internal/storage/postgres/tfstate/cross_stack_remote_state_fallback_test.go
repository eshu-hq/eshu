// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"context"
	"errors"
	"strconv"
	"testing"

	tfstatecloud "github.com/eshu-hq/eshu/go/internal/contract/cloud/tfstate"
	tfremote "github.com/eshu-hq/eshu/go/internal/tfstate/remote"
	tfstatebackend "github.com/eshu-hq/eshu/go/internal/tfstate/resolver"
)

func TestCrossStackRemoteStateFallbackGuardsAndErrorWrapping(t *testing.T) {
	t.Parallel()

	t.Run("resolveBackendsAndModules wraps backend resolver error", func(t *testing.T) {
		t.Parallel()
		sentinel := errors.New("backend resolver boom")
		db := &fakeExecQueryer{queryResponses: []queueFakeRows{{err: sentinel}}}
		store := CrossStackStore{
			DB:              db,
			BackendResolver: tfstatebackend.NewResolver(PostgresTerraformBackendQuery{DB: db}),
		}
		ev := &tfstatecloud.CrossStackEvidence{
			RemoteStateReads: []tfstatecloud.RemoteStateReadEvidence{{
				StateScopeID: "scope-1",
				Address:      "data.terraform_remote_state.net",
				BackendKind:  "s3",
				LocatorHash:  "hash-1",
			}},
		}
		err := store.resolveBackendsAndModules(context.Background(), []string{"scope-1"}, nil, ev)
		if !errors.Is(err, sentinel) {
			t.Fatalf("resolveBackendsAndModules err = %v, want wrapped %v", err, sentinel)
		}
	})

	t.Run("loadHCLRemoteStateLocators skips entries missing data_name or backend", func(t *testing.T) {
		t.Parallel()
		db := &fakeExecQueryer{queryResponses: []queueFakeRows{{
			rows: [][]any{{
				[]byte(`[
					{"data_type":"terraform_remote_state","data_name":"","backend":"s3","remote_state_config":{"bucket":"b","key":"k"}},
					{"data_type":"terraform_remote_state","data_name":"no_backend","backend":"","remote_state_config":{"bucket":"b","key":"k"}},
					{"data_type":"terraform_remote_state","data_name":"valid","backend":"s3","remote_state_config":{"bucket":"b","key":"k"}}
				]`),
			}},
		}}}
		locs, err := (CrossStackStore{DB: db}).loadHCLRemoteStateLocators(context.Background(), "scope-1", "commit-1", nil)
		if err != nil {
			t.Fatalf("loadHCLRemoteStateLocators error = %v", err)
		}
		if len(locs) != 1 || len(locs["data.terraform_remote_state.valid"]) != 1 || locs["data.terraform_remote_state.valid"][0].locatorHash == "" {
			t.Fatalf("locs = %#v, want only 1 'data.terraform_remote_state.valid' entry", locs)
		}
	})

	t.Run("scopeHasUsableConfigAnchor requires no error and non-empty scope and commit", func(t *testing.T) {
		t.Parallel()
		bKey := tfstatebackend.BackendLocatorKey{BackendKind: "s3", LocatorHash: "h1"}
		scopeKeys := map[string]tfstatebackend.BackendLocatorKey{"sc": bKey}
		cases := []struct {
			name string
			res  tfstatebackend.BackendCommitResolution
			want bool
		}{
			{"resolution error", tfstatebackend.BackendCommitResolution{Err: errors.New("ambig"), Anchor: tfstatebackend.CommitAnchor{ScopeID: "s", CommitID: "c"}}, false},
			{"missing commit", tfstatebackend.BackendCommitResolution{Anchor: tfstatebackend.CommitAnchor{ScopeID: "s", CommitID: ""}}, false},
			{"missing scope", tfstatebackend.BackendCommitResolution{Anchor: tfstatebackend.CommitAnchor{ScopeID: "", CommitID: "c"}}, false},
			{"usable anchor", tfstatebackend.BackendCommitResolution{Anchor: tfstatebackend.CommitAnchor{ScopeID: "s", CommitID: "c"}}, true},
		}
		for _, tc := range cases {
			got := scopeHasUsableConfigAnchor(scopeKeys, map[tfstatebackend.BackendLocatorKey]tfstatebackend.BackendCommitResolution{bKey: tc.res}, "sc")
			if got != tc.want {
				t.Fatalf("%s: scopeHasUsableConfigAnchor = %v, want %v", tc.name, got, tc.want)
			}
		}
	})

	t.Run("recoverUnresolvedReaderScopesViaStateKeys handles nil resolutions map without panicking", func(t *testing.T) {
		t.Parallel()
		db := &fakeExecQueryer{queryResponses: []queueFakeRows{
			{rows: [][]any{{"state-scope-nil-res", "s3://acme-qa-terraform-state/stack-a/terraform.tfstate", "qa", []byte(`{}`)}}},
			{rows: [][]any{backendRow("repo-app", "acme-qa-terraform-state", true)}},
		}}
		store := CrossStackStore{
			DB:              db,
			BackendResolver: tfstatebackend.NewResolver(PostgresTerraformBackendQuery{DB: db}),
		}
		reads := []tfstatecloud.RemoteStateReadEvidence{{
			StateScopeID: "state-scope-nil-res",
			Address:      "data.terraform_remote_state.stack_a",
		}}
		scopeKeys := map[string]tfstatebackend.BackendLocatorKey{}
		if err := store.recoverUnresolvedReaderScopesViaStateKeys(
			context.Background(), scopeKeys, nil, map[string]stateSnapshotScopeContext{}, nil, reads,
		); err != nil {
			t.Fatalf("recoverUnresolvedReaderScopesViaStateKeys error = %v", err)
		}
		if len(scopeKeys) != 0 {
			t.Fatalf("scopeKeys = %#v, want empty when resolutions map is nil", scopeKeys)
		}
	})

	t.Run("appendCorpusKeyFallbackRequests filters ambiguous, resolved, and exact-locator reads", func(t *testing.T) {
		t.Parallel()
		db := &fakeExecQueryer{}
		store := CrossStackStore{DB: db}
		reads := []tfstatecloud.RemoteStateReadEvidence{
			{StateScopeID: "s1", Address: "data.terraform_remote_state.a", Ambiguous: true},
			{StateScopeID: "s2", Address: "data.terraform_remote_state.b", TargetBackendUID: "backend-1"},
			{StateScopeID: "s3", Address: "data.terraform_remote_state.c", BackendKind: "s3", LocatorHash: "h1"},
		}
		dst := map[int]tfstatebackend.StateKeyRequest{}
		if _, err := store.appendCorpusKeyFallbackRequests(context.Background(), nil, map[string]stateSnapshotScopeContext{}, dst, reads); err != nil {
			t.Fatalf("appendCorpusKeyFallbackRequests error = %v", err)
		}
		if len(db.queries) != 0 || len(dst) != 0 {
			t.Fatalf("queries=%d dst=%v, want 0/empty when all reads are ineligible", len(db.queries), dst)
		}
	})

	t.Run("appendCorpusKeyFallbackRequests includes partially populated backend or hash reads and wraps corpus query error", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name string
			read tfstatecloud.RemoteStateReadEvidence
		}{
			{"backend kind without hash", tfstatecloud.RemoteStateReadEvidence{StateScopeID: "s1", Address: "data.terraform_remote_state.a", BackendKind: "s3", LocatorHash: ""}},
			{"hash without backend kind", tfstatecloud.RemoteStateReadEvidence{StateScopeID: "s1", Address: "data.terraform_remote_state.a", BackendKind: "", LocatorHash: "h1"}},
		} {
			sentinel := errors.New("corpus query boom")
			db := &fakeExecQueryer{queryResponses: []queueFakeRows{{err: sentinel}}}
			store := CrossStackStore{DB: db}
			_, err := store.appendCorpusKeyFallbackRequests(
				context.Background(), nil, map[string]stateSnapshotScopeContext{},
				map[int]tfstatebackend.StateKeyRequest{}, []tfstatecloud.RemoteStateReadEvidence{tc.read},
			)
			if !errors.Is(err, sentinel) {
				t.Fatalf("%s: err = %v, want wrapped %v", tc.name, err, sentinel)
			}
		}
	})

	t.Run("appendCorpusKeyFallbackRequests wraps scope context error and skips empty scope IDs", func(t *testing.T) {
		t.Parallel()
		corpusRow := []any{
			"repo-consumer", "repository:repo-consumer", "gen-1", "main.tf",
			[]byte(`[{"data_type":"terraform_remote_state","data_name":"stack_a","backend":"s3","remote_state_config":{"key":"stack-a/terraform.tfstate"},"remote_state_locator":{"bucket":"${var.b}","bucket_is_literal":false,"key":"stack-a/terraform.tfstate","key_is_literal":true}}]`),
		}
		sentinel := errors.New("scope ctx boom")
		db := &fakeExecQueryer{queryResponses: []queueFakeRows{
			{rows: [][]any{corpusRow}},
			{err: sentinel},
		}}
		store := CrossStackStore{DB: db}
		reads := []tfstatecloud.RemoteStateReadEvidence{
			{StateScopeID: "", Address: "data.terraform_remote_state.stack_a"},
			{StateScopeID: "state-scope-1", Address: "data.terraform_remote_state.stack_a"},
		}
		_, err := store.appendCorpusKeyFallbackRequests(
			context.Background(), nil, map[string]stateSnapshotScopeContext{},
			map[int]tfstatebackend.StateKeyRequest{}, reads,
		)
		if !errors.Is(err, sentinel) {
			t.Fatalf("err = %v, want wrapped %v", err, sentinel)
		}
		if len(db.queries) != 2 {
			t.Fatalf("queries = %d, want 2", len(db.queries))
		}
	})

	t.Run("appendCorpusKeyFallbackRequests skips scope context query when cached and admits single unknown-env read when nothing filtered", func(t *testing.T) {
		t.Parallel()
		corpusRow := []any{
			"repo-consumer", "repository:repo-consumer", "gen-1", "main.tf",
			[]byte(`[{"data_type":"terraform_remote_state","data_name":"stack_a","backend":"s3","remote_state_config":{"key":"stack-a/terraform.tfstate"},"remote_state_locator":{"bucket":"${var.b}","bucket_is_literal":false,"key":"stack-a/terraform.tfstate","key_is_literal":true}}]`),
		}
		db := &fakeExecQueryer{queryResponses: []queueFakeRows{
			{rows: [][]any{corpusRow}},
		}}
		store := CrossStackStore{DB: db}
		reads := []tfstatecloud.RemoteStateReadEvidence{
			{StateScopeID: "state-scope-cached", Address: "data.terraform_remote_state.stack_a"},
			{StateScopeID: "", Address: "data.terraform_remote_state.stack_a"},
		}
		scopeContexts := map[string]stateSnapshotScopeContext{
			"state-scope-cached": {environment: "qa"},
		}
		dst := map[int]tfstatebackend.StateKeyRequest{}
		if _, err := store.appendCorpusKeyFallbackRequests(context.Background(), nil, scopeContexts, dst, reads); err != nil {
			t.Fatalf("appendCorpusKeyFallbackRequests error = %v", err)
		}
		if len(db.queries) != 1 {
			t.Fatalf("queries = %d, want 1 (cached scope + empty scope should not trigger scope context query)", len(db.queries))
		}
		if len(dst) != 2 || dst[0].Key.StateKey != "stack-a/terraform.tfstate" {
			t.Fatalf("dst = %#v, want single unknown-env corpus candidate admitted when no peer was dropped", dst)
		}
	})
}

func TestSelectCorpusKeyCandidateAndHelpersMutationGuards(t *testing.T) {
	t.Parallel()

	t.Run("normalizeCorpusEnvironment distinguishes canonical aliases from custom names", func(t *testing.T) {
		t.Parallel()
		if got := normalizeCorpusEnvironment("  "); got != "" {
			t.Fatalf("empty = %q, want empty", got)
		}
		if got := normalizeCorpusEnvironment("Production"); got != "prod" {
			t.Fatalf("Production = %q, want prod", got)
		}
		if got := normalizeCorpusEnvironment("  Custom-Tier  "); got != "custom-tier" {
			t.Fatalf("Custom-Tier = %q, want custom-tier", got)
		}
	})

	t.Run("remoteStateKeyTemplate rejects empty, trailing slash, Go template, and uninterpolated keys", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name string
			key  string
			want string
		}{
			{name: "empty", key: "   ", want: ""},
			{name: "trailing_slash", key: "env/${each.key}/", want: ""},
			{name: "go_template", key: "env/{{env}}/${each.key}.tfstate", want: ""},
			{name: "no_interpolation", key: "env/static/terraform.tfstate", want: ""},
			{name: "valid_each_key", key: "env/${each.key}/terraform.tfstate", want: "env/${each.key}/terraform.tfstate"},
			{name: "valid_count_index", key: "env/${count.index}/terraform.tfstate", want: "env/${count.index}/terraform.tfstate"},
		}
		for _, tc := range cases {
			entry := map[string]any{
				"remote_state_locator": map[string]any{
					"key":            tc.key,
					"key_is_literal": false,
				},
			}
			if got := remoteStateKeyTemplate("s3", entry); got != tc.want {
				t.Fatalf("%s: remoteStateKeyTemplate() = %q, want %q", tc.name, got, tc.want)
			}
		}
	})

	t.Run("selectCorpusKeyCandidate enforces no-match, filtered unknown env/account, and ConsumerRepoID fallback", func(t *testing.T) {
		t.Parallel()
		if _, _, ok := selectCorpusKeyCandidate(nil, "stack_a", stateSnapshotScopeContext{}); ok {
			t.Fatal("expected ok=false when no corpus candidate matches")
		}

		// Filtered conflicting env peer must block lone unscoped survivor.
		envCorpus := []tfremote.TerraformRemoteStateRead{
			{
				DataName:     "stack_a",
				ReaderRepoID: "repo-prod",
				Request: tfstatebackend.StateKeyRequest{
					Key:               tfstatebackend.BackendStateKey{BackendKind: "s3", StateKey: "stack-a/terraform.tfstate"},
					ReaderEnvironment: "prod",
				},
			},
			{
				DataName:     "stack_a",
				ReaderRepoID: "repo-unscoped",
				Request: tfstatebackend.StateKeyRequest{
					Key:               tfstatebackend.BackendStateKey{BackendKind: "s3", StateKey: "stack-a/terraform.tfstate"},
					ReaderEnvironment: "",
				},
			},
		}
		if _, _, ok := selectCorpusKeyCandidate(envCorpus, "stack_a", stateSnapshotScopeContext{environment: "qa"}); ok {
			t.Fatal("expected ok=false when env filter dropped a peer and lone survivor has empty ReaderEnvironment")
		}

		// Account filtering: drops conflicting account, keeps matching account, blocks lone empty-account survivor.
		acctCorpus := []tfremote.TerraformRemoteStateRead{
			{
				DataName:     "stack_a",
				ReaderRepoID: "repo-acct-1",
				Request: tfstatebackend.StateKeyRequest{
					Key:           tfstatebackend.BackendStateKey{BackendKind: "s3", StateKey: "stack-a/terraform.tfstate"},
					ReaderAccount: "111111111111",
				},
			},
			{
				DataName:     "stack_a",
				ReaderRepoID: "repo-acct-empty",
				Request: tfstatebackend.StateKeyRequest{
					Key:           tfstatebackend.BackendStateKey{BackendKind: "s3", StateKey: "stack-a/terraform.tfstate"},
					ReaderAccount: "",
				},
			},
		}
		if _, _, ok := selectCorpusKeyCandidate(acctCorpus, "stack_a", stateSnapshotScopeContext{account: "222222222222"}); ok {
			t.Fatal("expected ok=false when account filter dropped a peer and lone survivor has empty ReaderAccount")
		}
		acctMatchCorpus := []tfremote.TerraformRemoteStateRead{
			acctCorpus[0],
			{
				DataName:     "stack_a",
				ReaderRepoID: "",
				Request: tfstatebackend.StateKeyRequest{
					Key:            tfstatebackend.BackendStateKey{BackendKind: "s3", StateKey: "stack-a/terraform.tfstate"},
					ReaderAccount:  "222222222222",
					ConsumerRepoID: "repo-from-request",
				},
			},
		}
		req, excluded, ok := selectCorpusKeyCandidate(acctMatchCorpus, "stack_a", stateSnapshotScopeContext{account: "222222222222"})
		if !ok || req.ConsumerRepoID != "repo-from-request" || excluded != nil {
			t.Fatalf("account match + ConsumerRepoID fallback = (%#v, %#v, %v), want ConsumerRepoID=repo-from-request, nil, true", req, excluded, ok)
		}
		// Empty scope account admits a lone candidate that carries a ReaderAccount.
		singleAcctReq, _, ok := selectCorpusKeyCandidate(acctCorpus[:1], "stack_a", stateSnapshotScopeContext{account: ""})
		if !ok || singleAcctReq.ReaderAccount != "111111111111" {
			t.Fatalf("empty scope account with lone account-scoped candidate = (%#v, %v), want ok=true", singleAcctReq, ok)
		}
		// Empty scope account does not filter out candidates with ReaderAccount (conflict across distinct accounts -> fail closed).
		if _, _, ok := selectCorpusKeyCandidate(acctMatchCorpus, "stack_a", stateSnapshotScopeContext{account: ""}); ok {
			t.Fatal("expected ok=false when scope account is empty and candidates disagree on ReaderAccount")
		}
	})
}

func BenchmarkSelectCorpusKeyCandidate100x1000(b *testing.B) {
	corpus := make([]tfremote.TerraformRemoteStateRead, 1000)
	for i := range corpus {
		env := "prod"
		if (i/100)%2 == 0 {
			env = "qa"
		}
		corpus[i] = tfremote.TerraformRemoteStateRead{
			ReaderRepoID: "repo-" + strconv.Itoa(i),
			DataName:     "stack_" + strconv.Itoa(i%100),
			Request: tfstatebackend.StateKeyRequest{
				Key: tfstatebackend.BackendStateKey{
					BackendKind: "s3",
					StateKey:    "stack-" + strconv.Itoa(i%100) + "/terraform.tfstate",
				},
				ConsumerRepoID:    "repo-" + strconv.Itoa(i),
				ReaderEnvironment: env,
			},
		}
	}
	scCtx := stateSnapshotScopeContext{environment: "qa"}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		matched := 0
		for p := range 100 {
			if _, _, ok := selectCorpusKeyCandidate(corpus, "stack_"+strconv.Itoa(p), scCtx); ok {
				matched++
			}
		}
		if matched != 100 {
			b.Fatalf("matched = %d, want 100", matched)
		}
	}
}
