// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	tfstatecloud "github.com/eshu-hq/eshu/go/internal/contract/cloud/tfstate"
	tfstatebackend "github.com/eshu-hq/eshu/go/internal/tfstate/resolver"
)

func TestAnchoredMultiEnvHCLRemoteStateResolution(t *testing.T) {
	t.Parallel()

	multiEnvDataSources := []byte(`[
		{"data_type":"terraform_remote_state","data_name":"ab_test_proxy","backend":"s3","path":"/data/repos/acme/stack-platform/environments/tier-dev/resources.tf","remote_state_config":{"key":"stack-node-dev/terraform.tfstate"},"remote_state_locator":{"bucket":"${var.env}-terraform-state","bucket_is_literal":false,"key":"stack-node-dev/terraform.tfstate","key_is_literal":true}},
		{"data_type":"terraform_remote_state","data_name":"ab_test_proxy","backend":"s3","path":"/data/repos/acme/stack-platform/environments/tier-qa/resources.tf","remote_state_config":{"key":"stack-node-qa/terraform.tfstate"},"remote_state_locator":{"bucket":"${var.env}-terraform-state","bucket_is_literal":false,"key":"stack-node-qa/terraform.tfstate","key_is_literal":true}},
		{"data_type":"terraform_remote_state","data_name":"ab_test_proxy","backend":"s3","path":"/data/repos/acme/stack-platform/environments/tier-prod/resources.tf","remote_state_config":{"key":"stack-node-prod/terraform.tfstate"},"remote_state_locator":{"bucket":"${var.env}-terraform-state","bucket_is_literal":false,"key":"stack-node-prod/terraform.tfstate","key_is_literal":true}},
		{"data_type":"terraform_remote_state","data_name":"ab_test_proxy","backend":"s3","path":"/data/repos/acme/stack-platform/shared/resources.tf","remote_state_config":{"key":"stack-node-shared/terraform.tfstate"},"remote_state_locator":{"bucket":"${var.env}-terraform-state","bucket_is_literal":false,"key":"stack-node-shared/terraform.tfstate","key_is_literal":true}}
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
			{rows: [][]any{{multiEnvDataSources}}},
			{rows: [][]any{
				{"state_snapshot:s3:qa", "s3:qa", "terraform_state:terraform-state-tier-qa", []byte(`{"instance_id":"terraform-state-tier-qa"}`)},
				{"state_snapshot:s3:prod", "s3:prod", "terraform_state:terraform-state-tier-prod", []byte(`{"instance_id":"terraform-state-tier-prod"}`)},
			}},
			{rows: [][]any{
				backendRowWithKey("repo-node-dev", "acme-dev-terraform-state", true, "stack-node-dev/terraform.tfstate"),
				backendRowWithKey("repo-node-qa", "acme-qa-terraform-state", true, "stack-node-qa/terraform.tfstate"),
				backendRowWithKey("repo-node-prod", "acme-prod-terraform-state", true, "stack-node-prod/terraform.tfstate"),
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
		logs := logBuf.String()
		for _, want := range []string{
			`msg="tfstate anchored hcl multi-candidate remote_state evaluated"`,
			`state_scope_id=state_snapshot:s3:qa`,
			`address=data.terraform_remote_state.ab_test_proxy`,
			`candidate_count=4`,
			`anchor_dir=environments/tier-qa`,
			`ambiguous=false`,
		} {
			if !strings.Contains(logs, want) {
				t.Fatalf("debug log missing %q; got:\n%s", want, logs)
			}
		}
		qaRead := evidence.RemoteStateReads[0]
		prodRead := evidence.RemoteStateReads[1]
		if qaRead.Ambiguous || qaRead.TargetBackendUID != "tb-repo-node-qa" {
			t.Fatalf("qaRead = %#v, want TargetBackendUID=tb-repo-node-qa", qaRead)
		}
		if prodRead.Ambiguous || prodRead.TargetBackendUID != "tb-repo-node-prod" {
			t.Fatalf("prodRead = %#v, want TargetBackendUID=tb-repo-node-prod", prodRead)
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
			{rows: [][]any{{multiEnvDataSources}}},
			{rows: [][]any{{"state_snapshot:s3:qa", "s3:qa", "", []byte(`{"instance_id":"terraform-state-tier-qa"}`)}}},
			{rows: [][]any{
				backendRowWithKey("repo-node-qa", "acme-qa-terraform-state", true, "stack-node-qa/terraform.tfstate"),
				backendRowWithKey("repo-node-prod", "acme-prod-terraform-state", true, "stack-node-prod/terraform.tfstate"),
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
		if evidence.RemoteStateReads[0].Ambiguous || evidence.RemoteStateReads[0].TargetBackendUID != "tb-repo-node-qa" {
			t.Fatalf("qa read = %#v, want TargetBackendUID=tb-repo-node-qa", evidence.RemoteStateReads[0])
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

	t.Run("loadHCLRemoteStateLocators deduplicates identical entries and single candidate emits no multi-candidate log", func(t *testing.T) {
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
		if strings.Contains(logBuf.String(), "tfstate anchored hcl multi-candidate remote_state evaluated") {
			t.Fatalf("unexpected multi-candidate debug log for single candidate: %q", logBuf.String())
		}
	})
}

func TestSelectHCLRemoteStateLocatorGuardsAndEdgeCases(t *testing.T) {
	t.Parallel()

	t.Run("cleanStackDir and stackDirMatchesAnchor exact, root, and absolute suffix rules", func(t *testing.T) {
		t.Parallel()
		if got := cleanStackDir(""); got != "" {
			t.Fatalf("cleanStackDir(\"\") = %q, want empty", got)
		}
		if got := cleanStackDir("/"); got != "" {
			t.Fatalf("cleanStackDir(\"/\") = %q, want empty", got)
		}
		if got := cleanStackDir("backend.tf"); got != "." {
			t.Fatalf("cleanStackDir(backend.tf) = %q, want .", got)
		}
		if got := cleanStackDir(`environments\tier-qa\backend.tf`); got != "environments/tier-qa" {
			t.Fatalf("cleanStackDir(backslash) = %q, want environments/tier-qa", got)
		}
		if stackDirMatchesAnchor("", "") || stackDirMatchesAnchor("", "environments/qa") || stackDirMatchesAnchor("environments/qa", "") {
			t.Fatal("stackDirMatchesAnchor must reject empty dirs")
		}
		if !stackDirMatchesAnchor(".", ".") || stackDirMatchesAnchor("environments/qa", ".") || stackDirMatchesAnchor("/data/repos/acme", ".") {
			t.Fatal("stackDirMatchesAnchor root matching mismatch")
		}
		if !stackDirMatchesAnchor("environments/qa", "environments/qa") ||
			!stackDirMatchesAnchor("/data/repos/acme/environments/qa", "environments/qa") {
			t.Fatal("stackDirMatchesAnchor must match exact and absolute-path suffix dirs")
		}
		if stackDirMatchesAnchor("nested/environments/qa", "environments/qa") {
			t.Fatal("stackDirMatchesAnchor must reject suffix match on repo-relative nested paths")
		}
		if stackDirMatchesAnchor("/data/repos/acme/my-environments/qa", "environments/qa") {
			t.Fatal("stackDirMatchesAnchor must require slash boundary")
		}
	})

	t.Run("unmatched anchorDir fail-closed and scope-context guards", func(t *testing.T) {
		t.Parallel()

		single := selectHCLRemoteStateLocator([]hclRemoteStateLocator{{backendKind: "S3", stateKey: "k"}}, "", stateSnapshotScopeContext{})
		if single.ambiguous || single.backendKind != "s3" {
			t.Fatalf("single = %#v, want non-ambiguous lowercase s3", single)
		}

		qa := hclRemoteStateLocator{backendKind: "S3", stateKey: "k", readerEnv: "qa", stackDir: "/repo/envs/qa"}
		prod := hclRemoteStateLocator{backendKind: "s3", stateKey: "k", readerEnv: "prod", stackDir: "/repo/envs/prod"}
		prod2 := hclRemoteStateLocator{backendKind: "s3", stateKey: "k", readerEnv: "prod", stackDir: "/repo/envs/prod-b"}
		if got, matched := narrowHCLCandidatesByStackDir([]hclRemoteStateLocator{qa, prod}, ""); matched || len(got) != 2 {
			t.Fatalf("empty anchorDir = (%d, %v), want (2, false)", len(got), matched)
		}
		if got, matched := narrowHCLCandidatesByStackDir([]hclRemoteStateLocator{qa, prod}, "envs/staging"); matched || len(got) != 2 {
			t.Fatalf("unmatched anchorDir = (%d, %v), want (2, false)", len(got), matched)
		}
		if got, matched := narrowHCLCandidatesByStackDir([]hclRemoteStateLocator{qa, prod}, "envs/qa"); !matched || len(got) != 1 || got[0].readerEnv != "qa" {
			t.Fatalf("matched anchorDir = (%#v, %v), want single qa candidate", got, matched)
		}
		// Unmatched anchorDir with two agreeing wrong-env candidates and empty scCtx must fail closed.
		if got := selectHCLRemoteStateLocator([]hclRemoteStateLocator{prod, prod2}, "environments/tier-qa", stateSnapshotScopeContext{}); !got.ambiguous {
			t.Fatalf("unmatched qa anchorDir + agreeing prod cands = %#v, want ambiguous", got)
		}
		// Unmatched envless anchorDir + agreeing scoped candidates + empty scCtx must fail closed.
		if got := selectHCLRemoteStateLocator([]hclRemoteStateLocator{prod, prod2}, "stacks/alpha", stateSnapshotScopeContext{}); !got.ambiguous {
			t.Fatalf("unmatched envless anchorDir + agreeing prod cands = %#v, want ambiguous", got)
		}
		// Live scCtx.environment takes precedence over an unmatched anchorDir env token.
		if got := selectHCLRemoteStateLocator([]hclRemoteStateLocator{qa, prod}, "environments/tier-prod-other", stateSnapshotScopeContext{environment: "qa"}); got.ambiguous || got.readerEnv != "qa" {
			t.Fatalf("live scCtx env over unmatched anchorDir = %#v, want qa", got)
		}
		// Unmatched anchorDir + agreeing unscoped shared-module candidates converges cleanly.
		sharedA := hclRemoteStateLocator{backendKind: "s3", stateKey: "k", stackDir: "/repo/modules/shared-a"}
		sharedB := hclRemoteStateLocator{backendKind: "S3", stateKey: "k", stackDir: "/repo/modules/shared-b"}
		if got := selectHCLRemoteStateLocator([]hclRemoteStateLocator{sharedA, sharedB}, "environments/tier-qa", stateSnapshotScopeContext{}); got.ambiguous || got.backendKind != "s3" {
			t.Fatalf("unmatched anchorDir + agreeing unscoped shared cands = %#v, want non-ambiguous s3", got)
		}
		// Empty anchorDir + agreeing candidates with empty scope env converges cleanly.
		qaDup := hclRemoteStateLocator{backendKind: "s3", stateKey: "k", readerEnv: "QA", stackDir: "/repo/envs/qa"}
		if got := selectHCLRemoteStateLocator([]hclRemoteStateLocator{qa, qaDup}, "", stateSnapshotScopeContext{}); got.ambiguous || got.backendKind != "s3" {
			t.Fatalf("empty anchorDir + agreeing qa candidates = %#v, want non-ambiguous s3", got)
		}
		// Intra-stack conflict fails closed; duplicate target converges in both orders.
		qaOther := hclRemoteStateLocator{backendKind: "s3", stateKey: "k2", readerEnv: "qa", stackDir: "/repo/envs/qa"}
		if got := selectHCLRemoteStateLocator([]hclRemoteStateLocator{qa, qaOther}, "envs/qa", stateSnapshotScopeContext{environment: "qa"}); !got.ambiguous {
			t.Fatalf("intra-stack target conflict = %#v, want ambiguous", got)
		}
		for _, order := range [][]hclRemoteStateLocator{{qa, qaDup}, {qaDup, qa}} {
			if got := selectHCLRemoteStateLocator(order, "envs/qa", stateSnapshotScopeContext{environment: "qa"}); got.ambiguous || got.backendKind != "s3" {
				t.Fatalf("duplicate target convergence = %#v, want non-ambiguous s3", got)
			}
		}
		// Zero survivors and filtered env + unscoped survivor fail closed.
		if got := selectHCLRemoteStateLocator([]hclRemoteStateLocator{qa, prod}, "", stateSnapshotScopeContext{environment: "staging"}); !got.ambiguous {
			t.Fatalf("zero survivors = %#v, want ambiguous", got)
		}
		unscoped := hclRemoteStateLocator{backendKind: "s3", stateKey: "k", stackDir: "/repo/common"}
		if got := selectHCLRemoteStateLocator([]hclRemoteStateLocator{prod, unscoped}, "", stateSnapshotScopeContext{environment: "qa"}); !got.ambiguous {
			t.Fatalf("filtered env + unscoped survivor = %#v, want ambiguous", got)
		}
		// Account filtering + unmatched account anchorDir rules.
		acct1 := hclRemoteStateLocator{backendKind: "s3", stateKey: "k", readerAccount: "111111111111", stackDir: "/repo/a"}
		acct1Dup := hclRemoteStateLocator{backendKind: "S3", stateKey: "k", readerAccount: "111111111111", stackDir: "/repo/a2"}
		acct2 := hclRemoteStateLocator{backendKind: "s3", stateKey: "k", readerAccount: "222222222222", stackDir: "/repo/b"}
		acctEmpty := hclRemoteStateLocator{backendKind: "s3", stateKey: "k", stackDir: "/repo/c"}
		if got := selectHCLRemoteStateLocator([]hclRemoteStateLocator{acct1, acct1Dup}, "", stateSnapshotScopeContext{}); got.ambiguous || got.readerAccount != "111111111111" {
			t.Fatalf("empty scope account + agreeing candidates = %#v, want acct1", got)
		}
		if got := selectHCLRemoteStateLocator([]hclRemoteStateLocator{acct1, acct1Dup}, "stacks/alpha", stateSnapshotScopeContext{}); !got.ambiguous {
			t.Fatalf("unmatched accountless anchorDir + agreeing account cands = %#v, want ambiguous", got)
		}
		if got := selectHCLRemoteStateLocator([]hclRemoteStateLocator{acct1, acct2}, "accounts/222222222222", stateSnapshotScopeContext{}); got.ambiguous || got.readerAccount != "222222222222" {
			t.Fatalf("unmatched anchorDir with account token = %#v, want acct2", got)
		}
		if got := selectHCLRemoteStateLocator([]hclRemoteStateLocator{acct1, acct2}, "", stateSnapshotScopeContext{account: "222222222222"}); got.ambiguous || got.readerAccount != "222222222222" {
			t.Fatalf("account match = %#v, want acct2", got)
		}
		if got := selectHCLRemoteStateLocator([]hclRemoteStateLocator{acct1, acctEmpty}, "", stateSnapshotScopeContext{account: "222222222222"}); !got.ambiguous {
			t.Fatalf("filtered acct + unscoped survivor = %#v, want ambiguous", got)
		}
		if got := selectHCLRemoteStateLocator([]hclRemoteStateLocator{acct1, acct2}, "", stateSnapshotScopeContext{}); !got.ambiguous {
			t.Fatalf("empty scope account + disagreeing accounts = %#v, want ambiguous", got)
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
			stackDir:      fmt.Sprintf("/data/repos/acme/stack/environments/%s-%d", env, i),
		})
	}
	scCtx := stateSnapshotScopeContext{environment: "qa", account: "111111111111"}

	b.Run("stack_dir_fast_path", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if loc := selectHCLRemoteStateLocator(cands, "environments/qa-0", scCtx); loc.ambiguous {
				b.Fatal("unexpected ambiguous locator")
			}
		}
	})

	b.Run("multi_candidate_scope_context_filter", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if loc := selectHCLRemoteStateLocator(cands, "", scCtx); loc.ambiguous {
				b.Fatal("unexpected ambiguous locator")
			}
		}
	})

	b.Run("load_hcl_dedup_256_stacks", func(b *testing.B) {
		var buf bytes.Buffer
		buf.WriteByte('[')
		for i := range 256 {
			if i > 0 {
				buf.WriteByte(',')
			}
			fmt.Fprintf(&buf, `{"data_type":"terraform_remote_state","data_name":"shared","backend":"s3","path":"/data/repos/acme/monorepo/stacks/s-%03d/main.tf","remote_state_config":{"bucket":"acme-state","key":"k-%03d/terraform.tfstate"}}`, i, i)
		}
		buf.WriteByte(']')
		raw := buf.Bytes()
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			db := &fakeExecQueryer{queryResponses: []queueFakeRows{{rows: [][]any{{raw}}}}}
			locs, err := (CrossStackStore{DB: db}).loadHCLRemoteStateLocators(context.Background(), "scope-1", "commit-1", nil)
			if err != nil || len(locs["data.terraform_remote_state.shared"]) != 256 {
				b.Fatalf("loadHCLRemoteStateLocators() err=%v len=%d", err, len(locs["data.terraform_remote_state.shared"]))
			}
		}
	})
}
