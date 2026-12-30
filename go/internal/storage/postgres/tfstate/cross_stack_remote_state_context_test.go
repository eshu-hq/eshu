// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"

	tfstatecloud "github.com/eshu-hq/eshu/go/internal/contract/cloud/tfstate"
	tfremote "github.com/eshu-hq/eshu/go/internal/tfstate/remote"
	tfstatebackend "github.com/eshu-hq/eshu/go/internal/tfstate/resolver"
)

func corpusReadRow(repo, path, dataName, stateKey, bucket string, bucketLiteral bool, cfgExtra string) []any {
	cfg := `"key":"` + stateKey + `"`
	if bucketLiteral {
		cfg += `,"bucket":"` + bucket + `"`
	}
	if cfgExtra != "" {
		cfg += "," + cfgExtra
	}
	locBucket := bucket
	if !bucketLiteral && locBucket == "" {
		locBucket = "${var.aws_profile}-terraform-state"
	}
	return []any{
		repo, "repository:" + repo, "gen-" + repo, path,
		[]byte(`[{"data_type":"terraform_remote_state","data_name":"` + dataName + `","backend":"s3",` +
			`"remote_state_config":{` + cfg + `},` +
			`"remote_state_locator":{"bucket":"` + locBucket + `","bucket_is_literal":` + boolJSON(bucketLiteral) +
			`,"key":"` + stateKey + `","key_is_literal":true}}]`),
	}
}

func runCorpusEnrich(t *testing.T, db *fakeExecQueryer, scopeID, address string) tfstatecloud.RemoteStateReadEvidence {
	t.Helper()
	store := CrossStackStore{
		DB:              db,
		DriftLoader:     PostgresDriftEvidenceLoader{DB: db},
		BackendResolver: tfstatebackend.NewResolver(PostgresTerraformBackendQuery{DB: db}),
	}
	evidence := tfstatecloud.CrossStackEvidence{RemoteStateReads: []tfstatecloud.RemoteStateReadEvidence{{
		StateScopeID: scopeID,
		Address:      address,
	}}}
	if err := store.enrichRemoteStateFromHCLAndStateKeys(
		context.Background(),
		map[string]tfstatebackend.BackendLocatorKey{},
		map[tfstatebackend.BackendLocatorKey]tfstatebackend.BackendCommitResolution{},
		nil,
		&evidence,
	); err != nil {
		t.Fatalf("enrichRemoteStateFromHCLAndStateKeys() error = %v", err)
	}
	return evidence.RemoteStateReads[0]
}

func TestParseStateSnapshotScopeContextInstanceID(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name         string
		sourceKey    string
		partitionKey string
		payload      string
		wantAcct     string
		wantEnv      string
	}{
		{
			name:      "hashed source_key extracts env from top-level instance_id and ignores component_id",
			sourceKey: "s3:0123456789abcdef0123456789abcdef",
			payload:   `{"instance_id":"terraform-state-tier-qa","component_id":"dev.eshu.collector.terraform-state"}`,
			wantEnv:   "qa",
		},
		{
			name:      "hashed source_key extracts env and account from metadata collector_instance_id",
			sourceKey: "s3:0123456789abcdef0123456789abcdef",
			payload:   `{"metadata":{"collector_instance_id":"terraform-state-111122223333-prod"}}`,
			wantAcct:  "111122223333",
			wantEnv:   "prod",
		},
		{
			name:      "explicit payload environment overrides instance_id",
			sourceKey: "s3:0123456789abcdef0123456789abcdef",
			payload:   `{"environment":"prod","instance_id":"terraform-state-tier-qa"}`,
			wantEnv:   "prod",
		},
		{
			name:      "real S3 source_key bucket overrides instance_id",
			sourceKey: "s3://acme-prod-terraform-state/stack-alpha/terraform.tfstate",
			payload:   `{"instance_id":"terraform-state-tier-qa"}`,
			wantEnv:   "prod",
		},
		{
			name:      "conflicting tokens inside instance_id fail closed",
			sourceKey: "s3:0123456789abcdef0123456789abcdef",
			payload:   `{"instance_id":"terraform-state-dev-prod"}`,
			wantEnv:   "",
		},
		{
			name:      "component_id alone never supplies environment",
			sourceKey: "s3:0123456789abcdef0123456789abcdef",
			payload:   `{"component_id":"dev.eshu.collector.terraform-state"}`,
			wantEnv:   "",
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := parseStateSnapshotScopeContext(tc.sourceKey, tc.partitionKey, []byte(tc.payload))
			if got.account != tc.wantAcct || got.environment != tc.wantEnv {
				t.Fatalf("parseStateSnapshotScopeContext(%q, %q, %s) = (acct=%q, env=%q), want (acct=%q, env=%q)",
					tc.sourceKey, tc.partitionKey, tc.payload, got.account, got.environment, tc.wantAcct, tc.wantEnv)
			}
		})
	}
}

func TestCorpusSharedTargetConvergenceResolvesThirdPartyOwner(t *testing.T) {
	t.Parallel()

	t.Run("multiple consumer repos targeting identical stack converge and disambiguate via instance_id", func(t *testing.T) {
		t.Parallel()
		owners := [][]any{
			backendRowWithKey("repo-owner-qa", "${var.aws_profile}-terraform-state", false, "stack-alpha/terraform.tfstate"),
			backendRowWithKey("repo-owner-prod", "${var.aws_profile}-terraform-state", false, "stack-alpha/terraform.tfstate"),
		}
		varInputs := [][]any{
			{"repository:repo-owner-qa", "gen-repo-owner-qa", "repo-owner-qa", "envs/qa.tfvars", "aws_profile = \"acme-qa\"\n", []byte(`[]`)},
			{"repository:repo-owner-prod", "gen-repo-owner-prod", "repo-owner-prod", "envs/prod.tfvars", "aws_profile = \"acme-prod\"\n", []byte(`[]`)},
		}
		db := &fakeExecQueryer{queryResponses: []queueFakeRows{
			{rows: [][]any{{
				"state_snapshot:s3:deadbeef", "s3:deadbeef", "",
				[]byte(`{"instance_id":"terraform-state-tier-qa","component_id":"dev.eshu.collector.terraform-state"}`),
			}}},
			{rows: [][]any{
				corpusReadRow("repo-a", "envs/qa/main.tf", "stack_alpha", "stack-alpha/terraform.tfstate", "", false, ""),
				corpusReadRow("repo-b", "envs/qa/data.tf", "stack_alpha", "stack-alpha/terraform.tfstate", "", false, ""),
				corpusReadRow("repo-c", "envs/prod/main.tf", "stack_alpha", "stack-alpha/terraform.tfstate", "", false, ""),
			}},
			{rows: owners},
			{rows: varInputs},
		}}
		got := runCorpusEnrich(t, db, "state_snapshot:s3:deadbeef", "data.terraform_remote_state.stack_alpha")
		if got.Ambiguous || got.TargetBackendUID != "tb-repo-owner-qa" {
			t.Fatalf("converged read = %#v, want TargetBackendUID=tb-repo-owner-qa", got)
		}
		if got.LocatorHash != expectedLocatorHash("acme-qa-terraform-state", "stack-alpha/terraform.tfstate") {
			t.Fatalf("converged read LocatorHash = %q, want QA exact hash", got.LocatorHash)
		}
	})

	t.Run("exact literal bucket shared across consumer repos resolves third-party owner", func(t *testing.T) {
		t.Parallel()
		db := &fakeExecQueryer{queryResponses: []queueFakeRows{
			{rows: [][]any{{"state_snapshot:s3:cafebabe", "s3:cafebabe", "", []byte(`{}`)}}},
			{rows: [][]any{
				corpusReadRow("repo-a", "main.tf", "stack_shared", "stack-shared/terraform.tfstate", "acme-shared-state", true, ""),
				corpusReadRow("repo-b", "data.tf", "stack_shared", "stack-shared/terraform.tfstate", "acme-shared-state", true, ""),
			}},
			{rows: [][]any{
				backendRowWithKey("repo-owner", "acme-shared-state", true, "stack-shared/terraform.tfstate"),
			}},
		}}
		got := runCorpusEnrich(t, db, "state_snapshot:s3:cafebabe", "data.terraform_remote_state.stack_shared")
		if got.Ambiguous || got.TargetBackendUID != "tb-repo-owner" {
			t.Fatalf("shared literal target read = %#v, want TargetBackendUID=tb-repo-owner", got)
		}
		if got.ResolutionMode != "backend_config_exact" {
			t.Fatalf("shared literal target ResolutionMode = %q, want backend_config_exact", got.ResolutionMode)
		}
	})
}

func TestCorpusSharedTargetConvergenceSelfOwnerExclusion(t *testing.T) {
	t.Parallel()

	t.Run("refuses fail-closed when any candidate consumer owns resolved backend", func(t *testing.T) {
		t.Parallel()
		db := &fakeExecQueryer{queryResponses: []queueFakeRows{
			{rows: [][]any{{
				"state_snapshot:s3:deadbeef", "s3:deadbeef", "",
				[]byte(`{"instance_id":"terraform-state-tier-qa"}`),
			}}},
			{rows: [][]any{
				corpusReadRow("repo-a", "envs/qa/main.tf", "stack_alpha", "stack-alpha/terraform.tfstate", "", false, ""),
				corpusReadRow("repo-b", "envs/qa/data.tf", "stack_alpha", "stack-alpha/terraform.tfstate", "", false, ""),
			}},
			{rows: [][]any{
				backendRowWithKey("repo-b", "acme-qa-terraform-state", true, "stack-alpha/terraform.tfstate"),
			}},
		}}
		got := runCorpusEnrich(t, db, "state_snapshot:s3:deadbeef", "data.terraform_remote_state.stack_alpha")
		if got.Ambiguous || got.TargetBackendUID != "" || got.LocatorHash != "" {
			t.Fatalf("self-owned converged read = %#v, want unresolved fail-closed", got)
		}
		if len(db.queries) != 3 {
			t.Fatalf("queries = %d, want 3 (reaching post-resolution self-owner exclusion)", len(db.queries))
		}
	})

	t.Run("marks ambiguous when candidate consumer and third-party both own key", func(t *testing.T) {
		t.Parallel()
		db := &fakeExecQueryer{queryResponses: []queueFakeRows{
			{rows: [][]any{{
				"state_snapshot:s3:deadbeef", "s3:deadbeef", "",
				[]byte(`{"instance_id":"terraform-state-tier-qa"}`),
			}}},
			{rows: [][]any{
				corpusReadRow("repo-a", "envs/qa/main.tf", "stack_alpha", "stack-alpha/terraform.tfstate", "", false, ""),
				corpusReadRow("repo-b", "envs/qa/data.tf", "stack_alpha", "stack-alpha/terraform.tfstate", "", false, ""),
			}},
			{rows: [][]any{
				backendRowWithKey("repo-b", "acme-qa-terraform-state", true, "stack-alpha/terraform.tfstate"),
				backendRowWithKey("repo-owner", "acme-qa-terraform-state", true, "stack-alpha/terraform.tfstate"),
			}},
		}}
		got := runCorpusEnrich(t, db, "state_snapshot:s3:deadbeef", "data.terraform_remote_state.stack_alpha")
		if !got.Ambiguous || got.TargetBackendUID != "" {
			t.Fatalf("competing consumer+third-party owner read = %#v, want Ambiguous=true and no target", got)
		}
	})
}

func TestCorpusSharedTargetDisagreementFailsClosed(t *testing.T) {
	t.Parallel()

	disagreeCases := []struct {
		name    string
		payload string
		rows    [][]any
	}{
		{
			name:    "different state keys",
			payload: `{"instance_id":"terraform-state-tier-qa"}`,
			rows: [][]any{
				corpusReadRow("repo-a", "envs/qa/main.tf", "stack_alpha", "stack-alpha/terraform.tfstate", "", false, ""),
				corpusReadRow("repo-b", "envs/qa/main.tf", "stack_alpha", "stack-beta/terraform.tfstate", "", false, ""),
			},
		},
		{
			name:    "different literal buckets",
			payload: `{"instance_id":"terraform-state-tier-qa"}`,
			rows: [][]any{
				corpusReadRow("repo-a", "envs/qa/main.tf", "stack_alpha", "stack-alpha/terraform.tfstate", "bucket-alpha-qa", true, ""),
				corpusReadRow("repo-b", "envs/qa/main.tf", "stack_alpha", "stack-alpha/terraform.tfstate", "bucket-beta-qa", true, ""),
			},
		},
		{
			name:    "literal vs interpolated bucket",
			payload: `{"instance_id":"terraform-state-tier-qa"}`,
			rows: [][]any{
				corpusReadRow("repo-a", "envs/qa/main.tf", "stack_alpha", "stack-alpha/terraform.tfstate", "bucket-alpha-qa", true, ""),
				corpusReadRow("repo-b", "envs/qa/main.tf", "stack_alpha", "stack-alpha/terraform.tfstate", "", false, ""),
			},
		},
		{
			name:    "different reader environments without live env",
			payload: `{}`,
			rows: [][]any{
				corpusReadRow("repo-a", "envs/qa/main.tf", "stack_alpha", "stack-alpha/terraform.tfstate", "", false, ""),
				corpusReadRow("repo-b", "envs/prod/main.tf", "stack_alpha", "stack-alpha/terraform.tfstate", "", false, ""),
			},
		},
		{
			name:    "different reader accounts without live account",
			payload: `{"instance_id":"terraform-state-tier-qa"}`,
			rows: [][]any{
				corpusReadRow("repo-a", "envs/qa/main.tf", "stack_alpha", "stack-alpha/terraform.tfstate", "", false, `"account_id":"111122223333"`),
				corpusReadRow("repo-b", "envs/qa/main.tf", "stack_alpha", "stack-alpha/terraform.tfstate", "", false, `"account_id":"222233334444"`),
			},
		},
		{
			name:    "converged unknown-env survivors still fail closed after env peer dropped",
			payload: `{"instance_id":"terraform-state-tier-qa"}`,
			rows: [][]any{
				corpusReadRow("repo-prod", "envs/prod/main.tf", "stack_alpha", "stack-alpha/terraform.tfstate", "", false, ""),
				corpusReadRow("repo-a", "modules/shared/main.tf", "stack_alpha", "stack-alpha/terraform.tfstate", "", false, ""),
				corpusReadRow("repo-b", "modules/shared/main.tf", "stack_alpha", "stack-alpha/terraform.tfstate", "", false, ""),
			},
		},
		{
			name:    "converged unknown-account survivors still fail closed after account peer dropped",
			payload: `{"instance_id":"terraform-state-111122223333-qa"}`,
			rows: [][]any{
				corpusReadRow("repo-other-acct", "envs/qa/main.tf", "stack_alpha", "stack-alpha/terraform.tfstate", "", false, `"account_id":"222233334444"`),
				corpusReadRow("repo-a", "envs/qa/main.tf", "stack_alpha", "stack-alpha/terraform.tfstate", "", false, ""),
				corpusReadRow("repo-b", "envs/qa/main.tf", "stack_alpha", "stack-alpha/terraform.tfstate", "", false, ""),
			},
		},
	}

	for _, tc := range disagreeCases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			db := &fakeExecQueryer{queryResponses: []queueFakeRows{
				{rows: [][]any{{"state_snapshot:s3:deadbeef", "s3:deadbeef", "", []byte(tc.payload)}}},
				{rows: tc.rows},
			}}
			got := runCorpusEnrich(t, db, "state_snapshot:s3:deadbeef", "data.terraform_remote_state.stack_alpha")
			if got.TargetBackendUID != "" || got.Ambiguous {
				t.Fatalf("%s: read = %#v, want unresolved fail-closed", tc.name, got)
			}
		})
	}
}

func TestSelectCorpusKeyCandidateDisagreeingBackendKindOrReaderBucket(t *testing.T) {
	t.Parallel()

	base := tfremote.TerraformRemoteStateRead{
		ReaderRepoID: "repo-a",
		DataName:     "stack_alpha",
		Request: tfstatebackend.StateKeyRequest{
			Key:               tfstatebackend.BackendStateKey{BackendKind: "s3", StateKey: "stack-alpha/terraform.tfstate"},
			ConsumerRepoID:    "repo-a",
			ReaderBucket:      "bucket-qa-1",
			ReaderEnvironment: "qa",
		},
	}

	t.Run("different backend kind fails closed", func(t *testing.T) {
		t.Parallel()
		peer := base
		peer.ReaderRepoID = "repo-b"
		peer.Request.ConsumerRepoID = "repo-b"
		peer.Request.Key.BackendKind = "gcs"
		if _, _, ok := selectCorpusKeyCandidate([]tfremote.TerraformRemoteStateRead{base, peer}, "stack_alpha", stateSnapshotScopeContext{environment: "qa"}); ok {
			t.Fatal("selectCorpusKeyCandidate() = ok, want false on disagreeing BackendKind")
		}
	})

	t.Run("different reader bucket fails closed", func(t *testing.T) {
		t.Parallel()
		peer := base
		peer.ReaderRepoID = "repo-b"
		peer.Request.ConsumerRepoID = "repo-b"
		peer.Request.ReaderBucket = "bucket-qa-2"
		if _, _, ok := selectCorpusKeyCandidate([]tfremote.TerraformRemoteStateRead{base, peer}, "stack_alpha", stateSnapshotScopeContext{environment: "qa"}); ok {
			t.Fatal("selectCorpusKeyCandidate() = ok, want false on disagreeing ReaderBucket")
		}
	})

	t.Run("same target with case-normalized env and reader bucket converges with both consumers excluded", func(t *testing.T) {
		t.Parallel()
		peer := base
		peer.ReaderRepoID = "repo-b"
		peer.Request.ConsumerRepoID = "repo-b"
		peer.Request.Key.BackendKind = "S3"
		peer.Request.ReaderBucket = "BUCKET-QA-1"
		peer.Request.ReaderEnvironment = "QA"
		for name, order := range map[string][]tfremote.TerraformRemoteStateRead{
			"base_then_peer": {base, peer},
			"peer_then_base": {peer, base},
		} {
			req, consumers, ok := selectCorpusKeyCandidate(order, "stack_alpha", stateSnapshotScopeContext{environment: "qa"})
			if !ok {
				t.Fatalf("%s: selectCorpusKeyCandidate() = false, want ok for agreeing normalized targets", name)
			}
			if req.Key.BackendKind != "s3" {
				t.Fatalf("%s: req.Key.BackendKind = %q, want normalized lowercase s3", name, req.Key.BackendKind)
			}
			if req.ConsumerRepoID != "" {
				t.Fatalf("%s: req.ConsumerRepoID = %q, want empty when multiple consumer repos converged", name, req.ConsumerRepoID)
			}
			if _, hasA := consumers["repo-a"]; !hasA || len(consumers) != 2 {
				t.Fatalf("%s: consumers = %v, want both repo-a and repo-b", name, consumers)
			}
		}
	})
}

func TestCorpusFallbackAndInstanceIDHintEmitDebugLogs(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	db := &fakeExecQueryer{queryResponses: []queueFakeRows{
		{rows: [][]any{{"state_snapshot:s3:deadbeef", "s3:deadbeef", "", []byte(`{"instance_id":"terraform-state-tier-qa"}`)}}},
		{rows: [][]any{
			corpusReadRow("repo-consumer-a", "envs/qa/main.tf", "stack_alpha", "stack-alpha/terraform.tfstate", "", false, ""),
			corpusReadRow("repo-consumer-b", "envs/qa/main.tf", "stack_alpha", "stack-alpha/terraform.tfstate", "", false, ""),
		}},
		{rows: [][]any{
			backendRowWithKey("repo-consumer-b", "acme-qa-terraform-state", true, "stack-alpha/terraform.tfstate"),
		}},
	}}
	store := CrossStackStore{
		DB:              db,
		DriftLoader:     PostgresDriftEvidenceLoader{DB: db},
		Logger:          logger,
		BackendResolver: tfstatebackend.NewResolver(PostgresTerraformBackendQuery{DB: db}),
	}
	evidence := tfstatecloud.CrossStackEvidence{RemoteStateReads: []tfstatecloud.RemoteStateReadEvidence{{
		StateScopeID: "state_snapshot:s3:deadbeef",
		Address:      "data.terraform_remote_state.stack_alpha",
	}}}
	if err := store.enrichRemoteStateFromHCLAndStateKeys(
		context.Background(),
		map[string]tfstatebackend.BackendLocatorKey{},
		map[tfstatebackend.BackendLocatorKey]tfstatebackend.BackendCommitResolution{},
		nil,
		&evidence,
	); err != nil {
		t.Fatalf("enrichRemoteStateFromHCLAndStateKeys() error = %v", err)
	}
	if evidence.RemoteStateReads[0].TargetBackendUID != "" {
		t.Fatalf("converged self-owned backend was not rejected: %#v", evidence.RemoteStateReads[0])
	}
	logs := buf.String()
	if !strings.Contains(logs, "tfstate scope context derived from collector instance_id") ||
		!strings.Contains(logs, "account_from_instance_id=false") ||
		!strings.Contains(logs, "environment_from_instance_id=true") {
		t.Fatalf("expected instance_id env hint debug log, got: %s", logs)
	}
	if !strings.Contains(logs, "tfstate corpus fallback rejected converged self-owned backend") {
		t.Fatalf("expected converged self-owner rejection debug log, got: %s", logs)
	}

	// Verify account_from_instance_id=true and no-hint silent path.
	buf.Reset()
	acctDB := &fakeExecQueryer{queryResponses: []queueFakeRows{{rows: [][]any{
		{"state_snapshot:s3:acct", "s3:acct", "", []byte(`{"collector_instance_id":"terraform-state-111122223333"}`)},
		{"state_snapshot:s3:plain", "s3://acme-111122223333-qa/app/terraform.tfstate", "", []byte(`{"instance_id":"terraform-state-tier-qa"}`)},
	}}}}
	acctStore := CrossStackStore{DB: acctDB, Logger: logger}
	if _, err := acctStore.loadStateScopeContexts(context.Background(), []string{"state_snapshot:s3:acct", "state_snapshot:s3:plain"}); err != nil {
		t.Fatalf("loadStateScopeContexts() error = %v", err)
	}
	logs = buf.String()
	if !strings.Contains(logs, "scope_id=state_snapshot:s3:acct") ||
		!strings.Contains(logs, "account_from_instance_id=true") ||
		!strings.Contains(logs, "environment_from_instance_id=false") {
		t.Fatalf("expected account_from_instance_id=true log for state_snapshot:s3:acct, got: %s", logs)
	}
	if strings.Contains(logs, "scope_id=state_snapshot:s3:plain") {
		t.Fatalf("unexpected instance_id hint log when locator already provided account+env: %s", logs)
	}
}
