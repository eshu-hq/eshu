// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	tfstatecloud "github.com/eshu-hq/eshu/go/internal/contract/cloud/tfstate"
	tfstatebackend "github.com/eshu-hq/eshu/go/internal/tfstate/resolver"
)

func TestAnchoredMultiEnvHCLRemoteStateResolution(t *testing.T) {
	t.Parallel()

	multiEnvDataSources := []byte(`[
		{"data_type":"terraform_remote_state","data_name":"ab_test_proxy","backend":"s3","path":"/data/repos/acme/stack-platform/environments/tier-dev/resources.tf","remote_state_config":{"key":"stack-node/terraform.tfstate"},"remote_state_locator":{"bucket":"${var.env}-terraform-state","bucket_is_literal":false,"key":"stack-node/terraform.tfstate","key_is_literal":true}},
		{"data_type":"terraform_remote_state","data_name":"ab_test_proxy","backend":"s3","path":"/data/repos/acme/stack-platform/environments/tier-qa/resources.tf","remote_state_config":{"key":"stack-node/terraform.tfstate"},"remote_state_locator":{"bucket":"${var.env}-terraform-state","bucket_is_literal":false,"key":"stack-node/terraform.tfstate","key_is_literal":true}},
		{"data_type":"terraform_remote_state","data_name":"ab_test_proxy","backend":"s3","path":"/data/repos/acme/stack-platform/environments/tier-prod/resources.tf","remote_state_config":{"key":"stack-node/terraform.tfstate"},"remote_state_locator":{"bucket":"${var.env}-terraform-state","bucket_is_literal":false,"key":"stack-node/terraform.tfstate","key_is_literal":true}},
		{"data_type":"terraform_remote_state","data_name":"ab_test_proxy","backend":"s3","path":"/data/repos/acme/stack-platform/shared/resources.tf","remote_state_config":{"key":"stack-node/terraform.tfstate"},"remote_state_locator":{"bucket":"${var.env}-terraform-state","bucket_is_literal":false,"key":"stack-node/terraform.tfstate","key_is_literal":true}}
	]`)

	t.Run("stack directory from BackendRelativePath disambiguates two live scopes anchored to the same commit", func(t *testing.T) {
		t.Parallel()

		qaKey := tfstatebackend.BackendLocatorKey{BackendKind: "s3", LocatorHash: "hash-qa-state"}
		prodKey := tfstatebackend.BackendLocatorKey{BackendKind: "s3", LocatorHash: "hash-prod-state"}
		scopeKeys := map[string]tfstatebackend.BackendLocatorKey{
			"state_snapshot:s3:qa":   qaKey,
			"state_snapshot:s3:prod": prodKey,
		}
		resolutions := map[tfstatebackend.BackendLocatorKey]tfstatebackend.BackendCommitResolution{
			qaKey: {Anchor: tfstatebackend.CommitAnchor{
				RepoID: "repo-platform", ScopeID: "scope-platform", CommitID: "gen-platform",
				BackendRelativePath: "environments/tier-qa/backend.tf",
			}},
			prodKey: {Anchor: tfstatebackend.CommitAnchor{
				RepoID: "repo-platform", ScopeID: "scope-platform", CommitID: "gen-platform",
				BackendRelativePath: "environments/tier-prod/backend.tf",
			}},
		}
		db := &fakeExecQueryer{queryResponses: []queueFakeRows{
			// 1. loadHCLRemoteStateLocators for scope-platform/gen-platform
			{rows: [][]any{{multiEnvDataSources}}},
			// 2. applyRemoteStateKeyFallback loadStateScopeContexts for qa & prod scopes
			{rows: [][]any{
				{"state_snapshot:s3:qa", "s3:qa", "terraform_state:terraform-state-tier-qa", []byte(`{"instance_id":"terraform-state-tier-qa"}`)},
				{"state_snapshot:s3:prod", "s3:prod", "terraform_state:terraform-state-tier-prod", []byte(`{"instance_id":"terraform-state-tier-prod"}`)},
			}},
			// 3. ListTerraformBackendsByStateKeys for stack-node/terraform.tfstate
			{rows: [][]any{
				backendRowWithKey("repo-node-dev", "acme-dev-terraform-state", true, "stack-node/terraform.tfstate"),
				backendRowWithKey("repo-node-qa", "acme-qa-terraform-state", true, "stack-node/terraform.tfstate"),
				backendRowWithKey("repo-node-prod", "acme-prod-terraform-state", true, "stack-node/terraform.tfstate"),
			}},
		}}
		var logBuf bytes.Buffer
		store := CrossStackStore{
			DB:              db,
			Logger:          slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug})),
			DriftLoader:     PostgresDriftEvidenceLoader{DB: db},
			BackendResolver: tfstatebackend.NewResolver(PostgresTerraformBackendQuery{DB: db}),
		}
		evidence := tfstatecloud.CrossStackEvidence{RemoteStateReads: []tfstatecloud.RemoteStateReadEvidence{
			{StateScopeID: "state_snapshot:s3:qa", Address: "data.terraform_remote_state.ab_test_proxy"},
			{StateScopeID: "state_snapshot:s3:prod", Address: "data.terraform_remote_state.ab_test_proxy"},
		}}
		if err := store.enrichRemoteStateFromHCLAndStateKeys(context.Background(), scopeKeys, resolutions, nil, &evidence); err != nil {
			t.Fatalf("enrichRemoteStateFromHCLAndStateKeys() error = %v", err)
		}
		if !strings.Contains(logBuf.String(), "tfstate anchored hcl multi-candidate remote_state disambiguated") {
			t.Fatalf("expected multi-candidate debug log, got %q", logBuf.String())
		}
		qaRead := evidence.RemoteStateReads[0]
		prodRead := evidence.RemoteStateReads[1]
		if qaRead.Ambiguous || qaRead.TargetBackendUID == "" || prodRead.Ambiguous || prodRead.TargetBackendUID == "" {
			t.Fatalf("reads = %#v, want both qa and prod resolved without ambiguity", evidence.RemoteStateReads)
		}
		if qaRead.TargetBackendUID == prodRead.TargetBackendUID {
			t.Fatalf("qa and prod resolved to same TargetBackendUID %q, want distinct env backends", qaRead.TargetBackendUID)
		}
	})

	t.Run("lazily loaded live scope context disambiguates when BackendRelativePath is empty", func(t *testing.T) {
		t.Parallel()

		qaKey := tfstatebackend.BackendLocatorKey{BackendKind: "s3", LocatorHash: "hash-qa-state"}
		scopeKeys := map[string]tfstatebackend.BackendLocatorKey{"state_snapshot:s3:qa": qaKey}
		resolutions := map[tfstatebackend.BackendLocatorKey]tfstatebackend.BackendCommitResolution{
			qaKey: {Anchor: tfstatebackend.CommitAnchor{
				RepoID: "repo-platform", ScopeID: "scope-platform", CommitID: "gen-platform",
				BackendRelativePath: "",
			}},
		}
		db := &fakeExecQueryer{queryResponses: []queueFakeRows{
			// 1. loadHCLRemoteStateLocators
			{rows: [][]any{{multiEnvDataSources}}},
			// 2. ensureScopeContextsForMultiCandidateHCL loads state_snapshot:s3:qa (reused by applyRemoteStateKeyFallback)
			{rows: [][]any{
				{"state_snapshot:s3:qa", "s3:qa", "", []byte(`{"instance_id":"terraform-state-tier-qa"}`)},
			}},
			// 3. ListTerraformBackendsByStateKeys
			{rows: [][]any{
				backendRowWithKey("repo-node", "acme-qa-terraform-state", true, "stack-node/terraform.tfstate"),
				backendRowWithKey("repo-node", "acme-prod-terraform-state", true, "stack-node/terraform.tfstate"),
			}},
		}}
		store := CrossStackStore{
			DB:              db,
			DriftLoader:     PostgresDriftEvidenceLoader{DB: db},
			BackendResolver: tfstatebackend.NewResolver(PostgresTerraformBackendQuery{DB: db}),
		}
		evidence := tfstatecloud.CrossStackEvidence{RemoteStateReads: []tfstatecloud.RemoteStateReadEvidence{
			{StateScopeID: "state_snapshot:s3:qa", Address: "data.terraform_remote_state.ab_test_proxy"},
		}}
		if err := store.enrichRemoteStateFromHCLAndStateKeys(context.Background(), scopeKeys, resolutions, nil, &evidence); err != nil {
			t.Fatalf("enrichRemoteStateFromHCLAndStateKeys() error = %v", err)
		}
		if evidence.RemoteStateReads[0].Ambiguous || evidence.RemoteStateReads[0].TargetBackendUID == "" {
			t.Fatalf("qa read = %#v, want resolved via live scope context", evidence.RemoteStateReads[0])
		}
	})

	t.Run("ensureScopeContextsForMultiCandidateHCL wraps loadStateScopeContexts errors", func(t *testing.T) {
		t.Parallel()
		sentinel := errors.New("scope ctx load boom")
		db := &fakeExecQueryer{queryResponses: []queueFakeRows{
			{rows: [][]any{{multiEnvDataSources}}},
			{err: sentinel},
		}}
		qaKey := tfstatebackend.BackendLocatorKey{BackendKind: "s3", LocatorHash: "hash-qa-state"}
		store := CrossStackStore{DB: db, DriftLoader: PostgresDriftEvidenceLoader{DB: db}}
		evidence := tfstatecloud.CrossStackEvidence{RemoteStateReads: []tfstatecloud.RemoteStateReadEvidence{
			{StateScopeID: "state_snapshot:s3:qa", Address: "data.terraform_remote_state.ab_test_proxy"},
		}}
		err := store.enrichRemoteStateFromHCLAndStateKeys(
			context.Background(),
			map[string]tfstatebackend.BackendLocatorKey{"state_snapshot:s3:qa": qaKey},
			map[tfstatebackend.BackendLocatorKey]tfstatebackend.BackendCommitResolution{
				qaKey: {Anchor: tfstatebackend.CommitAnchor{RepoID: "repo-platform", ScopeID: "scope-platform", CommitID: "gen-platform"}},
			},
			nil,
			&evidence,
		)
		if !errors.Is(err, sentinel) {
			t.Fatalf("err = %v, want wrapped %v", err, sentinel)
		}
	})

	t.Run("ambiguous multi-env anchored read without stack dir or live context marks read Ambiguous", func(t *testing.T) {
		t.Parallel()
		qaKey := tfstatebackend.BackendLocatorKey{BackendKind: "s3", LocatorHash: "hash-ambig"}
		db := &fakeExecQueryer{queryResponses: []queueFakeRows{
			{rows: [][]any{{multiEnvDataSources}}},
			{rows: [][]any{{"state_snapshot:s3:unknown", "s3:unknown", "", []byte(`{}`)}}},
		}}
		store := CrossStackStore{DB: db, DriftLoader: PostgresDriftEvidenceLoader{DB: db}}
		evidence := tfstatecloud.CrossStackEvidence{RemoteStateReads: []tfstatecloud.RemoteStateReadEvidence{
			{StateScopeID: "state_snapshot:s3:unknown", Address: "data.terraform_remote_state.ab_test_proxy"},
		}}
		if err := store.enrichRemoteStateFromHCLAndStateKeys(
			context.Background(),
			map[string]tfstatebackend.BackendLocatorKey{"state_snapshot:s3:unknown": qaKey},
			map[tfstatebackend.BackendLocatorKey]tfstatebackend.BackendCommitResolution{
				qaKey: {Anchor: tfstatebackend.CommitAnchor{RepoID: "repo-platform", ScopeID: "scope-platform", CommitID: "gen-platform"}},
			},
			nil,
			&evidence,
		); err != nil {
			t.Fatalf("enrichRemoteStateFromHCLAndStateKeys() error = %v", err)
		}
		if !evidence.RemoteStateReads[0].Ambiguous || evidence.RemoteStateReads[0].TargetBackendUID != "" {
			t.Fatalf("read = %#v, want Ambiguous=true", evidence.RemoteStateReads[0])
		}
	})

	t.Run("loadHCLRemoteStateLocators deduplicates identical entries and lookup rejects malformed address", func(t *testing.T) {
		t.Parallel()
		dupEntry := `{"data_type":"terraform_remote_state","data_name":"dup","backend":"s3","path":"envs/qa/main.tf","remote_state_config":{"bucket":"b","key":"k"}}`
		db := &fakeExecQueryer{queryResponses: []queueFakeRows{{rows: [][]any{{[]byte("[" + dupEntry + "," + dupEntry + "]")}}}}}
		locs, err := (CrossStackStore{DB: db}).loadHCLRemoteStateLocators(context.Background(), "scope-1", "commit-1", nil)
		if err != nil {
			t.Fatalf("loadHCLRemoteStateLocators() error = %v", err)
		}
		if len(locs["data.terraform_remote_state.dup"]) != 1 {
			t.Fatalf("len(dup) = %d, want 1 deduplicated entry", len(locs["data.terraform_remote_state.dup"]))
		}
		if _, ok := lookupHCLRemoteStateLocators(locs, "data.terraform_remote_state.dup[unterminated"); ok {
			t.Fatal("lookupHCLRemoteStateLocators() = ok for malformed address, want false")
		}

		// Single-candidate anchored enrichment must not emit the multi-candidate disambiguation log.
		var logBuf bytes.Buffer
		singleKey := tfstatebackend.BackendLocatorKey{BackendKind: "s3", LocatorHash: "hash-single"}
		singleDB := &fakeExecQueryer{queryResponses: []queueFakeRows{{rows: [][]any{{[]byte("[" + dupEntry + "]")}}}}}
		singleStore := CrossStackStore{
			DB:          singleDB,
			Logger:      slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug})),
			DriftLoader: PostgresDriftEvidenceLoader{DB: singleDB},
		}
		singleEv := tfstatecloud.CrossStackEvidence{RemoteStateReads: []tfstatecloud.RemoteStateReadEvidence{
			{StateScopeID: "state_snapshot:s3:single", Address: "data.terraform_remote_state.dup"},
		}}
		if err := singleStore.enrichRemoteStateFromHCLAndStateKeys(
			context.Background(),
			map[string]tfstatebackend.BackendLocatorKey{"state_snapshot:s3:single": singleKey},
			map[tfstatebackend.BackendLocatorKey]tfstatebackend.BackendCommitResolution{
				singleKey: {Anchor: tfstatebackend.CommitAnchor{RepoID: "repo-1", ScopeID: "scope-1", CommitID: "commit-1"}},
			},
			nil,
			&singleEv,
		); err != nil {
			t.Fatalf("single-candidate enrichRemoteStateFromHCLAndStateKeys() error = %v", err)
		}
		if strings.Contains(logBuf.String(), "tfstate anchored hcl multi-candidate remote_state disambiguated") {
			t.Fatalf("unexpected multi-candidate debug log for single candidate: %q", logBuf.String())
		}
	})
}

func TestSelectHCLRemoteStateLocatorGuardsAndEdgeCases(t *testing.T) {
	t.Parallel()

	t.Run("cleanStackDir and stackDirMatchesAnchor edge cases", func(t *testing.T) {
		t.Parallel()
		if got := cleanStackDir(""); got != "" {
			t.Fatalf("cleanStackDir(\"\") = %q, want empty", got)
		}
		if got := cleanStackDir("/"); got != "" {
			t.Fatalf("cleanStackDir(\"/\") = %q, want empty", got)
		}
		if got := cleanStackDir("backend.tf"); got != "" {
			t.Fatalf("cleanStackDir(backend.tf) = %q, want empty for root", got)
		}
		if got := cleanStackDir(`environments\tier-qa\backend.tf`); got != "environments/tier-qa" {
			t.Fatalf("cleanStackDir(backslash) = %q, want environments/tier-qa", got)
		}
		if stackDirMatchesAnchor("", "") ||
			stackDirMatchesAnchor("", "environments/qa") ||
			stackDirMatchesAnchor("environments/qa", "") {
			t.Fatal("stackDirMatchesAnchor must reject empty dirs")
		}
		if !stackDirMatchesAnchor("environments/qa", "environments/qa") ||
			!stackDirMatchesAnchor("/data/repos/acme/environments/qa", "environments/qa") {
			t.Fatal("stackDirMatchesAnchor must match exact and suffix dirs")
		}
		if stackDirMatchesAnchor("/data/repos/acme/my-environments/qa", "environments/qa") {
			t.Fatal("stackDirMatchesAnchor must require slash boundary")
		}
	})

	t.Run("disagreement, empty survivors, unscoped survivor after filter, and account filter fail closed", func(t *testing.T) {
		t.Parallel()

		// Single candidate normalizes backendKind to lowercase.
		single := selectHCLRemoteStateLocator([]hclRemoteStateLocator{{backendKind: "S3", stateKey: "k"}}, "", stateSnapshotScopeContext{})
		if single.ambiguous || single.backendKind != "s3" {
			t.Fatalf("single = %#v, want non-ambiguous lowercase s3", single)
		}

		// Unmatched stack-dir falls back to all candidates (and resolves when live scope context disambiguates).
		qa := hclRemoteStateLocator{backendKind: "S3", stateKey: "k", readerEnv: "qa", stackDir: "/repo/envs/qa"}
		prod := hclRemoteStateLocator{backendKind: "s3", stateKey: "k", readerEnv: "prod", stackDir: "/repo/envs/prod"}
		if got := narrowHCLCandidatesByStackDir([]hclRemoteStateLocator{qa, prod}, "envs/staging"); len(got) != 2 {
			t.Fatalf("unmatched anchorDir narrowed to %d, want fallback to all 2", len(got))
		}
		if got := narrowHCLCandidatesByStackDir([]hclRemoteStateLocator{qa, prod}, "envs/qa"); len(got) != 1 || got[0].readerEnv != "qa" {
			t.Fatalf("matched anchorDir = %#v, want single qa candidate", got)
		}
		if got := selectHCLRemoteStateLocator([]hclRemoteStateLocator{qa, prod}, "envs/staging", stateSnapshotScopeContext{}); !got.ambiguous {
			t.Fatalf("unmatched anchorDir + empty ctx = %#v, want ambiguous", got)
		}
		// Empty scope env/account still admits multiple agreeing candidates without filtering them out.
		qaDup := hclRemoteStateLocator{backendKind: "s3", stateKey: "k", readerEnv: "QA", stackDir: "/repo/envs/qa"}
		if got := selectHCLRemoteStateLocator([]hclRemoteStateLocator{qa, qaDup}, "", stateSnapshotScopeContext{}); got.ambiguous || got.backendKind != "s3" {
			t.Fatalf("empty scope env with agreeing qa candidates = %#v, want non-ambiguous s3", got)
		}
		// Exact stack-dir match with 2 disagreeing targets in same stack fails closed.
		qaOther := hclRemoteStateLocator{backendKind: "s3", stateKey: "k2", readerEnv: "qa", stackDir: "/repo/envs/qa"}
		if got := selectHCLRemoteStateLocator([]hclRemoteStateLocator{qa, qaOther}, "envs/qa", stateSnapshotScopeContext{environment: "qa"}); !got.ambiguous {
			t.Fatalf("intra-stack target conflict = %#v, want ambiguous", got)
		}
		// Duplicate target in same stack (differing only in BackendKind case) converges cleanly in both orders.
		for _, order := range [][]hclRemoteStateLocator{{qa, qaDup}, {qaDup, qa}} {
			got := selectHCLRemoteStateLocator(order, "envs/qa", stateSnapshotScopeContext{environment: "qa"})
			if got.ambiguous || got.backendKind != "s3" {
				t.Fatalf("duplicate target convergence = %#v, want non-ambiguous s3", got)
			}
		}
		// Zero survivors after env filter fails closed.
		if got := selectHCLRemoteStateLocator([]hclRemoteStateLocator{qa, prod}, "", stateSnapshotScopeContext{environment: "staging"}); !got.ambiguous {
			t.Fatalf("zero survivors = %#v, want ambiguous", got)
		}
		// Filtered env peer with lone unscoped survivor fails closed.
		unscoped := hclRemoteStateLocator{backendKind: "s3", stateKey: "k", readerEnv: "", stackDir: "/repo/common"}
		if got := selectHCLRemoteStateLocator([]hclRemoteStateLocator{prod, unscoped}, "", stateSnapshotScopeContext{environment: "qa"}); !got.ambiguous {
			t.Fatalf("filtered env + unscoped survivor = %#v, want ambiguous", got)
		}
		// Account filtering: selects matching account, admits agreeing accounts when scope account empty, blocks unscoped survivor after drop, blocks disagreement.
		acct1 := hclRemoteStateLocator{backendKind: "s3", stateKey: "k", readerAccount: "111111111111", stackDir: "/repo/a"}
		acct1Dup := hclRemoteStateLocator{backendKind: "S3", stateKey: "k", readerAccount: "111111111111", stackDir: "/repo/a2"}
		acct2 := hclRemoteStateLocator{backendKind: "s3", stateKey: "k", readerAccount: "222222222222", stackDir: "/repo/b"}
		acctEmpty := hclRemoteStateLocator{backendKind: "s3", stateKey: "k", readerAccount: "", stackDir: "/repo/c"}
		if got := selectHCLRemoteStateLocator([]hclRemoteStateLocator{acct1, acct1Dup}, "", stateSnapshotScopeContext{}); got.ambiguous || got.readerAccount != "111111111111" {
			t.Fatalf("empty scope account with agreeing candidates = %#v, want non-ambiguous acct1", got)
		}
		if got := selectHCLRemoteStateLocator([]hclRemoteStateLocator{acct1, acct2}, "", stateSnapshotScopeContext{account: "222222222222"}); got.ambiguous || got.readerAccount != "222222222222" {
			t.Fatalf("account match = %#v, want acct2", got)
		}
		if got := selectHCLRemoteStateLocator([]hclRemoteStateLocator{acct1, acctEmpty}, "", stateSnapshotScopeContext{account: "222222222222"}); !got.ambiguous {
			t.Fatalf("filtered acct + unscoped survivor = %#v, want ambiguous", got)
		}
		if got := selectHCLRemoteStateLocator([]hclRemoteStateLocator{acct1, acct2}, "", stateSnapshotScopeContext{}); !got.ambiguous {
			t.Fatalf("empty scope account with disagreeing accounts = %#v, want ambiguous", got)
		}
	})
}

func BenchmarkSelectHCLRemoteStateLocator(b *testing.B) {
	cands := make([]hclRemoteStateLocator, 0, 16)
	for i := range 16 {
		env := "qa"
		if i%2 == 1 {
			env = "prod"
		}
		cands = append(cands, hclRemoteStateLocator{
			backendKind:   "s3",
			stateKey:      "stack-node/terraform.tfstate",
			readerEnv:     env,
			readerAccount: "111111111111",
			stackDir:      "/data/repos/acme/stack/environments/" + env + "-" + string(rune('a'+i)),
		})
	}
	scCtx := stateSnapshotScopeContext{environment: "qa", account: "111111111111"}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		loc := selectHCLRemoteStateLocator(cands, "environments/qa-a", scCtx)
		if loc.ambiguous {
			b.Fatal("unexpected ambiguous locator")
		}
	}
}
