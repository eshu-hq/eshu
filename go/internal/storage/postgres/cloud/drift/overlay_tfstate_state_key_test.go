// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package drift

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"testing"
	"time"

	tfstatecloud "github.com/eshu-hq/eshu/go/internal/reducer/cloud/tfstate"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	factoverlay "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/overlay"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
	coretfstate "github.com/eshu-hq/eshu/go/internal/tfstate"
)

// TestStateKeyOwnersFromDriftRowsAnchorsLiveGeneration pins issue #12701 on
// the delta overlay: a backend whose bucket is interpolated still owns its
// literal key, the owner row anchors at the scope's live delta generation,
// and a backend with a different key is not returned.
func TestStateKeyOwnersFromDriftRowsAnchorsLiveGeneration(t *testing.T) {
	t.Parallel()

	observed := time.Date(2026, time.December, 1, 9, 0, 0, 0, time.UTC)
	rows := []driftOverlayRow{
		{
			factID: "f-1", repoID: "repo-owner", scopeID: "scope-owner", generationID: "gen-base",
			observedAt: observed, repoLocalPath: "/repos/repo-owner",
			contextPayload: []byte(`{"terraform_backends":[{"backend_kind":"s3","bucket":"${var.env}-tfstate","bucket_is_literal":false,` +
				`"key":"stack-a/terraform.tfstate","key_is_literal":true,"path":"/repos/repo-owner/backend.tf","line_number":3,"uid":"tb-owner"}]}`),
		},
		{
			factID: "f-2", repoID: "repo-other", scopeID: "scope-other", generationID: "gen-other",
			observedAt: observed, repoLocalPath: "/repos/repo-other",
			contextPayload: []byte(`{"terraform_backends":[{"backend_kind":"s3","bucket":"tfstate","bucket_is_literal":true,` +
				`"key":"stack-b/terraform.tfstate","key_is_literal":true,"path":"/repos/repo-other/backend.tf","line_number":3,"uid":"tb-other"}]}`),
		},
	}
	targets := []factoverlay.Target{{ScopeID: "scope-owner", GenerationID: "gen-delta"}}
	key := tfstatebackend.BackendStateKey{BackendKind: "s3", StateKey: "stack-a/terraform.tfstate"}
	out := map[tfstatebackend.BackendStateKey][]tfstatebackend.StateKeyOwner{}

	groups, err := groupDriftCanonicalRows(rows, targets)
	if err != nil {
		t.Fatalf("groupDriftCanonicalRows() error = %v", err)
	}
	for _, group := range groups {
		tfstate.AppendStateKeyOwnersFromContext(
			out, group.repoID, group.scopeID, group.commitID, group.observedAt,
			group.repoLocalPath, group.context, map[tfstatebackend.BackendStateKey]struct{}{key: {}},
		)
	}
	owners := out[key]
	if len(owners) != 1 || len(out) != 1 {
		t.Fatalf("owners = %#v, want exactly one owner for stack-a", out)
	}
	got := owners[0]
	if got.Row.RepoID != "repo-owner" || got.Row.CommitID != "gen-delta" || got.Row.BackendUID != "tb-owner" {
		t.Fatalf("owner row = %#v, want repo-owner at live generation gen-delta with uid tb-owner", got.Row)
	}
	if got.BucketExact || got.Row.LocatorHash != tfstate.StateKeyLocatorHash("s3", key.StateKey) {
		t.Fatalf("owner = %#v, want unresolved bucket with the key-scoped locator hash", got)
	}
}

func TestListTerraformBackendsByStateKeysRequiresStore(t *testing.T) {
	t.Parallel()

	if _, err := (TerraformDriftOverlay{}).ListTerraformBackendsByStateKeys(context.Background(), nil); err == nil {
		t.Fatal("ListTerraformBackendsByStateKeys() error = nil, want a missing-store error")
	}
}

// TestGroupDriftCanonicalRowsOrdersGroupsByRepoThenScope pins that the
// canonical groups come back in a deterministic (repo, scope) order whatever
// order the rows arrive in, so the owner list built from them and the
// ambiguity decision over it never depend on query row order (#12701).
func TestGroupDriftCanonicalRowsOrdersGroupsByRepoThenScope(t *testing.T) {
	t.Parallel()

	observed := time.Date(2026, time.December, 1, 9, 0, 0, 0, time.UTC)
	empty := []byte(`{"terraform_backends":[]}`)
	rows := []driftOverlayRow{
		{factID: "f-1", repoID: "repo-b", scopeID: "scope-a", generationID: "gen-1", observedAt: observed, contextPayload: empty},
		{factID: "f-2", repoID: "repo-a", scopeID: "scope-z", generationID: "gen-1", observedAt: observed, contextPayload: empty},
		{factID: "f-3", repoID: "repo-a", scopeID: "scope-b", generationID: "gen-1", observedAt: observed, contextPayload: empty},
	}

	groups, err := groupDriftCanonicalRows(rows, nil)
	if err != nil {
		t.Fatalf("groupDriftCanonicalRows() error = %v", err)
	}
	var got []string
	for _, group := range groups {
		got = append(got, group.repoID+"/"+group.scopeID)
	}
	want := []string{"repo-a/scope-b", "repo-a/scope-z", "repo-b/scope-a"}
	if !slices.Equal(got, want) {
		t.Fatalf("group order = %v, want %v", got, want)
	}
}

// TestGroupDriftCanonicalRowsMergesContextsInDeterministicRowOrder pins the
// merge order inside one (repo, scope) group: generation, then observed time,
// then fact id. Backend contexts are appended in that order, so the owner
// rows and any duplicate-key tie-break downstream never depend on the order
// the database returned the rows (#12701).
func TestGroupDriftCanonicalRowsMergesContextsInDeterministicRowOrder(t *testing.T) {
	t.Parallel()

	early := time.Date(2026, time.December, 1, 9, 0, 0, 0, time.UTC)
	late := early.Add(time.Hour)
	backend := func(uid string) []byte {
		return []byte(`{"terraform_backends":[{"backend_kind":"s3","uid":"` + uid + `"}]}`)
	}
	row := func(factID, generationID, uid string, observedAt time.Time) driftOverlayRow {
		return driftOverlayRow{
			factID: factID, repoID: "repo-a", scopeID: "scope-a", generationID: generationID,
			observedAt: observedAt, contextPayload: backend(uid),
		}
	}
	cases := []struct {
		name string
		rows []driftOverlayRow
		want []string
	}{
		{"generation first", []driftOverlayRow{row("f-1", "gen-2", "g2", early), row("f-2", "gen-1", "g1", early)}, []string{"g1", "g2"}},
		{"then observed time", []driftOverlayRow{row("f-1", "gen-1", "late", late), row("f-2", "gen-1", "early", early)}, []string{"early", "late"}},
		{"then fact id", []driftOverlayRow{row("f-2", "gen-1", "f2", early), row("f-1", "gen-1", "f1", early)}, []string{"f1", "f2"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			groups, err := groupDriftCanonicalRows(tc.rows, nil)
			if err != nil || len(groups) != 1 {
				t.Fatalf("groupDriftCanonicalRows() = %d groups, error %v, want one group", len(groups), err)
			}
			var got []string
			for _, backend := range groups[0].context.Backends {
				got = append(got, backend["uid"].(string))
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("merged backend order = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestGroupDriftCanonicalRowsSkipsRowsWithABlankGroupingID pins the input
// hygiene shared with the active-only reader: a row missing any one of repo
// id, scope id, or generation id cannot form a phantom group, while a
// complete row beside it still does.
func TestGroupDriftCanonicalRowsSkipsRowsWithABlankGroupingID(t *testing.T) {
	t.Parallel()

	observed := time.Date(2026, time.December, 1, 9, 0, 0, 0, time.UTC)
	row := func(factID, repoID, scopeID, generationID string) driftOverlayRow {
		return driftOverlayRow{
			factID: factID, repoID: repoID, scopeID: scopeID, generationID: generationID,
			observedAt: observed, contextPayload: []byte(`{"terraform_backends":[]}`),
		}
	}
	rows := []driftOverlayRow{
		row("f-ok", "repo-ok", "scope-ok", "gen-ok"),
		row("f-no-repo", " ", "scope-a", "gen-a"),
		row("f-no-scope", "repo-a", " ", "gen-a"),
		row("f-no-generation", "repo-a", "scope-a", " "),
	}

	groups, err := groupDriftCanonicalRows(rows, nil)
	if err != nil {
		t.Fatalf("groupDriftCanonicalRows() error = %v", err)
	}
	if len(groups) != 1 || groups[0].repoID != "repo-ok" {
		t.Fatalf("groups = %+v, want only the complete repo-ok row", groups)
	}
}

// TestGroupDriftCanonicalRowsAnchorsPathAndTimeOnTheLiveGeneration pins what a
// merged (repo, scope) group reports: the commit is the scope's live delta
// generation when one is targeted, the checkout root prefers the live
// generation's row (a blank path never overwrites a known one), and the
// observed time is the earliest of the merged rows.
func TestGroupDriftCanonicalRowsAnchorsPathAndTimeOnTheLiveGeneration(t *testing.T) {
	t.Parallel()

	early := time.Date(2026, time.December, 1, 9, 0, 0, 0, time.UTC)
	late := early.Add(time.Hour)
	row := func(factID, generationID, path string, observedAt time.Time) driftOverlayRow {
		return driftOverlayRow{
			factID: factID, repoID: "repo-a", scopeID: "scope-a", generationID: generationID,
			observedAt: observedAt, repoLocalPath: path, contextPayload: []byte(`{"terraform_backends":[]}`),
		}
	}
	live := []factoverlay.Target{{ScopeID: "scope-a", GenerationID: "gen-delta"}}
	cases := []struct {
		name       string
		rows       []driftOverlayRow
		targets    []factoverlay.Target
		wantCommit string
		wantPath   string
		wantTime   time.Time
	}{
		{"live generation's path wins over base", []driftOverlayRow{
			row("f-1", "gen-base", "/checkout/base", late), row("f-2", "gen-delta", "/checkout/delta", early),
		}, live, "gen-delta", "/checkout/delta", early},
		{"base path kept when the live row has none", []driftOverlayRow{
			row("f-1", "gen-base", "/checkout/base", early), row("f-2", "gen-delta", "", late),
		}, live, "gen-delta", "/checkout/base", early},
		{"first path kept when no generation is live", []driftOverlayRow{
			row("f-1", "gen-1", "/checkout/one", early), row("f-2", "gen-2", "/checkout/two", late),
		}, nil, "gen-1", "/checkout/one", early},
		{"blank path never wins over a later path", []driftOverlayRow{
			row("f-1", "gen-1", "", early), row("f-2", "gen-2", "/checkout/two", late),
		}, nil, "gen-1", "/checkout/two", early},
		{"earliest observed time of later rows", []driftOverlayRow{
			row("f-1", "gen-1", "/checkout/one", late), row("f-2", "gen-2", "/checkout/two", early),
		}, nil, "gen-1", "/checkout/one", early},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			groups, err := groupDriftCanonicalRows(tc.rows, tc.targets)
			if err != nil || len(groups) != 1 {
				t.Fatalf("groupDriftCanonicalRows() = %d groups, error %v, want one group", len(groups), err)
			}
			got := groups[0]
			if got.commitID != tc.wantCommit || got.repoLocalPath != tc.wantPath || !got.observedAt.Equal(tc.wantTime) {
				t.Fatalf("group = commit %q path %q observed %v, want commit %q path %q observed %v",
					got.commitID, got.repoLocalPath, got.observedAt, tc.wantCommit, tc.wantPath, tc.wantTime)
			}
		})
	}
}

// TestListTerraformBackendsByStateKeysReturnsEmptyWithoutReadingForNoKeys pins
// the empty-request short circuit: no usable key means an empty, non-nil
// answer and no database round trip (the store here has no database, so any
// read would fail).
func TestListTerraformBackendsByStateKeysReturnsEmptyWithoutReadingForNoKeys(t *testing.T) {
	t.Parallel()

	overlay := TerraformDriftOverlay{DB: &fakeExecQueryer{}}
	for name, keys := range map[string][]tfstatebackend.BackendStateKey{
		"nil":        nil,
		"blank keys": {{BackendKind: "s3", StateKey: " "}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, err := overlay.ListTerraformBackendsByStateKeys(context.Background(), keys)
			if err != nil {
				t.Fatalf("ListTerraformBackendsByStateKeys() error = %v, want nil", err)
			}
			if got == nil || len(got) != 0 {
				t.Fatalf("ListTerraformBackendsByStateKeys() = %#v, want an empty non-nil map", got)
			}
		})
	}
}

type driftCrossStackRoutingQueryer struct {
	route func(query string, args []any) queueFakeRows
}

func (q driftCrossStackRoutingQueryer) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, nil
}

func (q driftCrossStackRoutingQueryer) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	resp := q.route(query, args)
	if resp.err != nil {
		return nil, resp.err
	}
	return &queueFakeRows{rows: resp.rows}, nil
}

func (q driftCrossStackRoutingQueryer) BeginReadOnlyRepeatableRead(context.Context) (db.Transaction, error) {
	return driftCrossStackRoutingTx{driftCrossStackRoutingQueryer: q}, nil
}

type driftCrossStackRoutingTx struct{ driftCrossStackRoutingQueryer }

func (driftCrossStackRoutingTx) Commit() error   { return nil }
func (driftCrossStackRoutingTx) Rollback() error { return nil }

// TestCrossStackStoreThroughTerraformDriftOverlayResolvesTfvarsReads exercises
// the production cmd/reducer wiring (CrossStackStore + tfstatebackend.NewResolver
// backed by TerraformDriftOverlay) for both redacted and unredacted
// data.terraform_remote_state reads targeting backends whose buckets resolve
// through *.tfvars (fact_kind = 'content') and Terragrunt inputs, including
// delta-active repository generations.
func TestCrossStackStoreThroughTerraformDriftOverlayResolvesTfvarsReads(t *testing.T) {
	t.Parallel()

	observed := time.Date(2026, time.December, 1, 9, 0, 0, 0, time.UTC)
	appQAScope := "state_snapshot:s3:" + coretfstate.ScopeLocatorHash(coretfstate.BackendS3, "s3://acme-qa-terraform-state/app/terraform.tfstate")
	netQALocatorHash := coretfstate.ScopeLocatorHash(coretfstate.BackendS3, "s3://acme-qa-terraform-state/stack-a/terraform.tfstate")

	activeCanonicalRows := [][]any{
		{
			"repo-app-a", "repository:repo-app-a", "gen-app-a", observed, "/repos/repo-app-a",
			[]byte(`{"terraform_backends":[{"backend_kind":"s3","bucket":"${var.aws_profile}-terraform-state","bucket_is_literal":false,"key":"app/terraform.tfstate","key_is_literal":true,"region":"us-east-1","region_is_literal":true,"path":"/repos/repo-app-a/backend.tf","line_number":2,"uid":"tb-app-a"}],"terraform_variables":[],"terraform_locals":[]}`),
			"f-app-a", "file:repo-app-a:backend.tf", false, "backend.tf",
		},
		{
			"repo-net-a", "repository:repo-net-a", "gen-net-a-delta", observed, "/repos/repo-net-a",
			[]byte(`{"terraform_backends":[{"backend_kind":"s3","bucket":"${var.aws_profile}-terraform-state","bucket_is_literal":false,"key":"stack-a/terraform.tfstate","key_is_literal":true,"region":"us-east-1","region_is_literal":true,"path":"/repos/repo-net-a/backend.tf","line_number":2,"uid":"tb-net-a"}],"terraform_variables":[],"terraform_locals":[]}`),
			"f-net-a-delta", "file:repo-net-a:backend.tf", false, "backend.tf",
		},
		{
			"repo-net-b", "repository:repo-net-b", "gen-net-b", observed, "/repos/repo-net-b",
			[]byte(`{"terraform_backends":[{"backend_kind":"s3","bucket":"${var.aws_profile}-terraform-state","bucket_is_literal":false,"key":"stack-a/terraform.tfstate","key_is_literal":true,"region":"us-east-1","region_is_literal":true,"path":"/repos/repo-net-b/backend.tf","line_number":2,"uid":"tb-net-b"}],"terraform_variables":[],"terraform_locals":[]}`),
			"f-net-b", "file:repo-net-b:backend.tf", false, "backend.tf",
		},
	}

	activeVarInputRows := [][]any{
		{
			"c-app-a", "repository:repo-app-a", "gen-app-a", "content", "content:repo-app-a:envs/qa.tfvars", false,
			"envs/qa.tfvars", "repo-app-a", "aws_profile = \"acme-qa\"\n", []byte(`[]`), observed,
		},
		{
			"f-net-b-tg", "repository:repo-net-b", "gen-net-b", "file", "file:repo-net-b:envs/prod/terragrunt.hcl", false,
			"envs/prod/terragrunt.hcl", "repo-net-b", "",
			[]byte(`[{"name":"aws_profile","value":"acme-prod","path":"envs/prod/terragrunt.hcl"}]`), observed,
		},
	}

	// Base full generation for delta-active repo-net-a holds the untouched
	// skeletonized envs/qa.tfvars content fact.
	baseVarInputRows := [][]any{
		{
			"c-net-a-base", "repository:repo-net-a", "gen-net-a-base", "content", "content:repo-net-a:envs/qa.tfvars", false,
			"envs/qa.tfvars", "repo-net-a", "REDACTED_secret_literal\naws_profile = \"acme-qa\"\n", []byte(`[]`), observed.Add(-time.Hour),
		},
	}

	deltaTargets := [][]any{{
		"repository:repo-net-a", "gen-net-a-delta", "sha-base", "", `["gen-net-a-base"]`, false,
	}}
	deltaBaseResolution := [][]any{{
		"repository:repo-net-a", "gen-net-a-base", "completed",
	}}
	deltaInputs := [][]any{{
		"repo-fact-delta", "repository:repo-net-a", "gen-net-a-delta", "repository",
		"repository:repo-net-a", "v1", "git", int64(1), "high", "git", "repo", "/repos/repo-net-a", "",
		observed, false,
		[]byte(`{"repo_id":"repo-net-a","path":"/repos/repo-net-a","delta_generation":true,"delta_relative_paths":["backend.tf"],"delta_deleted_relative_paths":[]}`),
	}}

	makeStore := func(remoteStateRow []byte) tfstate.CrossStackStore {
		queryer := driftCrossStackRoutingQueryer{
			route: func(query string, _ []any) queueFakeRows {
				switch {
				case strings.Contains(query, "COALESCE(fact.payload->>'type', '') = 'terraform_remote_state'"):
					return queueFakeRows{rows: [][]any{{
						"rs-1", appQAScope, "gen-state-1", "lin-app-qa", remoteStateRow,
					}}}
				case strings.Contains(query, "delta_baseline_commit_sha"):
					return queueFakeRows{rows: deltaTargets}
				case strings.Contains(query, "source_commit_sha"):
					return queueFakeRows{rows: deltaBaseResolution}
				case strings.Contains(query, "fact.fact_kind IN ('repository', 'repositoryFact')"):
					return queueFakeRows{rows: deltaInputs}
				case strings.Contains(query, "terragrunt_inputs"):
					if strings.Contains(query, "active_delta") {
						return queueFakeRows{rows: baseVarInputRows}
					}
					return queueFakeRows{rows: activeVarInputRows}
				case strings.Contains(query, "terraform_backend_context"):
					if strings.Contains(query, "active_delta") {
						return queueFakeRows{}
					}
					return queueFakeRows{rows: activeCanonicalRows}
				case strings.Contains(query, "ingestion_scopes AS scope") && strings.Contains(query, "scope.source_key"):
					return queueFakeRows{rows: [][]any{{
						appQAScope, "s3://acme-qa-terraform-state/app/terraform.tfstate", "qa", []byte(`{}`),
					}}}
				case strings.Contains(query, "terraform_data_sources"):
					return queueFakeRows{rows: [][]any{{[]byte(`[{"name":"terraform_remote_state.stack_a","data_type":"terraform_remote_state","data_name":"stack_a","backend":"s3","remote_state_config":{"key":"stack-a/terraform.tfstate"},"remote_state_locator":{"bucket":"${var.aws_profile}-terraform-state","bucket_is_literal":false,"key":"stack-a/terraform.tfstate","key_is_literal":true},"path":"main.tf","line_number":10}]`)}}}
				case strings.Contains(query, "terraform_modules"):
					return queueFakeRows{}
				default:
					return queueFakeRows{}
				}
			},
		}
		store := tfstate.NewCrossStackStore(queryer)
		driftOverlay := TerraformDriftOverlay{
			DB:     queryer,
			Caller: tfstate.TerraformBackendCallerReducer,
		}
		store.BackendResolver = tfstatebackend.NewResolver(driftOverlay)
		return store
	}

	t.Run("redacted remote state read resolves delta-overlaid tfvars owner", func(t *testing.T) {
		t.Parallel()
		redactedRow := []byte(`{"mode":"data","type":"terraform_remote_state","address":"data.terraform_remote_state.stack_a","attributes":{"backend":{"redacted":true},"config":{"redacted":true}}}`)
		evidence, err := makeStore(redactedRow).LoadCrossStackEvidence(context.Background(), tfstatecloud.CrossStackQuery{})
		if err != nil {
			t.Fatalf("LoadCrossStackEvidence() error = %v", err)
		}
		if len(evidence.RemoteStateReads) != 1 {
			t.Fatalf("RemoteStateReads = %#v, want 1", evidence.RemoteStateReads)
		}
		got := evidence.RemoteStateReads[0]
		if got.Ambiguous || got.TargetBackendUID != "tb-net-a" || got.LocatorHash != netQALocatorHash {
			t.Fatalf("redacted read = %#v, want TargetBackendUID=tb-net-a LocatorHash=%s", got, netQALocatorHash)
		}
	})

	t.Run("unredacted remote state read resolves delta-overlaid tfvars owner", func(t *testing.T) {
		t.Parallel()
		unredactedRow := []byte(`{"mode":"data","type":"terraform_remote_state","address":"data.terraform_remote_state.stack_a","attributes":{"backend":"s3","config":{"bucket":"acme-qa-terraform-state","key":"stack-a/terraform.tfstate"}}}`)
		evidence, err := makeStore(unredactedRow).LoadCrossStackEvidence(context.Background(), tfstatecloud.CrossStackQuery{})
		if err != nil {
			t.Fatalf("LoadCrossStackEvidence() error = %v", err)
		}
		if len(evidence.RemoteStateReads) != 1 {
			t.Fatalf("RemoteStateReads = %#v, want 1", evidence.RemoteStateReads)
		}
		got := evidence.RemoteStateReads[0]
		if got.Ambiguous || got.TargetBackendUID != "tb-net-a" || got.LocatorHash != netQALocatorHash {
			t.Fatalf("unredacted read = %#v, want TargetBackendUID=tb-net-a LocatorHash=%s", got, netQALocatorHash)
		}
	})

	t.Run("negative: unredacted read with disagreeing literal bucket never matches tfvars owners", func(t *testing.T) {
		t.Parallel()
		unredactedMismatch := []byte(`{"mode":"data","type":"terraform_remote_state","address":"data.terraform_remote_state.stack_a","attributes":{"backend":"s3","config":{"bucket":"acme-other-terraform-state","key":"stack-a/terraform.tfstate"}}}`)
		evidence, err := makeStore(unredactedMismatch).LoadCrossStackEvidence(context.Background(), tfstatecloud.CrossStackQuery{})
		if err != nil {
			t.Fatalf("LoadCrossStackEvidence() error = %v", err)
		}
		if len(evidence.RemoteStateReads) != 1 {
			t.Fatalf("RemoteStateReads = %#v, want 1", evidence.RemoteStateReads)
		}
		got := evidence.RemoteStateReads[0]
		if got.Ambiguous || got.TargetBackendUID != "" {
			t.Fatalf("mismatched unredacted read = %#v, want unresolved (Ambiguous=false, empty TargetBackendUID)", got)
		}
	})
}
