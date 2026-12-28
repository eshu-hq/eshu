// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/correlation/drift/tfconfigstate"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

func externalResolutionModuleRows() queueFakeRows {
	return queueFakeRows{rows: [][]any{{fixtureModuleCallsArray(
		fixtureModuleCallRowWithMeta("service", "./modules/service", "envs/prod/main.tf", "mod-local", 5),
		fixtureModuleCallRowWithMeta("app", "terraform-aws-modules/autoscaling/aws", "envs/prod/modules/service/main.tf", "mod-asg-ext", 12),
	)}}}
}

func TestLoadModulePrefixAndExternalCallsKeepsRecorderAndReturnsBoth(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{queryResponses: []queueFakeRows{externalResolutionModuleRows()}}
	recorder := &fakeUnresolvedRecorder{}
	loader := PostgresDriftEvidenceLoader{DB: db}

	prefixMap, confidenceMap, calls, err := loader.LoadModulePrefixAndExternalCalls(
		context.Background(), "repository:app", "gen-1", "repo-app", recorder,
	)
	if err != nil {
		t.Fatalf("LoadModulePrefixAndExternalCalls() error = %v, want nil", err)
	}
	if got := prefixMap["envs/prod/modules/service"]; !slices.Contains(got, "module.service") {
		t.Fatalf("prefixMap[envs/prod/modules/service] = %v, want module.service; full map %v", got, prefixMap)
	}
	if confidenceMap == nil {
		t.Fatal("confidenceMap = nil, want initialized map from the prefix build")
	}
	if len(calls) != 1 || calls[0].ModuleAddress != "module.service.module.app" || calls[0].ModuleUID != "mod-asg-ext" {
		t.Fatalf("calls = %+v, want [module.service.module.app -> mod-asg-ext]", calls)
	}
	if got := recorder.reasons(); !slices.Contains(got, unresolvedReasonExternalRegistry) {
		t.Fatalf("recorder reasons = %v, want %q recorded through the caller-supplied recorder", got, unresolvedReasonExternalRegistry)
	}
	if got := len(db.queries); got != 1 {
		t.Fatalf("query count = %d, want 1 (module entries loaded once)", got)
	}
}

func TestLoadModulePrefixAndExternalCallsNilRecorder(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{queryResponses: []queueFakeRows{externalResolutionModuleRows()}}
	loader := PostgresDriftEvidenceLoader{DB: db}

	_, _, calls, err := loader.LoadModulePrefixAndExternalCalls(
		context.Background(), "repository:app", "gen-1", "repo-app", nil,
	)
	if err != nil {
		t.Fatalf("LoadModulePrefixAndExternalCalls(nil recorder) error = %v, want nil", err)
	}
	if len(calls) != 1 {
		t.Fatalf("len(calls) = %d, want 1 with a nil recorder", len(calls))
	}
}

func TestLoadModulePrefixAndExternalCallsPropagatesLoadError(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("module calls query offline")
	db := &fakeExecQueryer{queryResponses: []queueFakeRows{{err: sentinel}}}
	loader := PostgresDriftEvidenceLoader{DB: db}

	prefixMap, confidenceMap, calls, err := loader.LoadModulePrefixAndExternalCalls(
		context.Background(), "repository:app", "gen-1", "repo-app", nil,
	)
	if !errors.Is(err, sentinel) {
		t.Fatalf("error = %v, want wrapped %v", err, sentinel)
	}
	if prefixMap != nil || confidenceMap != nil || calls != nil {
		t.Fatalf("results = (%v, %v, %+v), want all nil on load error", prefixMap, confidenceMap, calls)
	}
}

func TestListIndexedGitModuleReposHappyPath(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{queryResponses: []queueFakeRows{{rows: [][]any{
		{"repository:tf-rds", "tf-rds", "gen-1", "https://github.com/org/tf-rds.git", "org/tf-rds"},
	}}}}
	loader := PostgresDriftEvidenceLoader{DB: db}

	repos, err := loader.ListIndexedGitModuleRepos(context.Background())
	if err != nil {
		t.Fatalf("ListIndexedGitModuleRepos() error = %v, want nil", err)
	}
	want := IndexedGitModuleRepo{
		ScopeID: "repository:tf-rds", RepoID: "tf-rds", GenerationID: "gen-1",
		RemoteURL: "https://github.com/org/tf-rds.git", RepoSlug: "org/tf-rds",
	}
	if len(repos) != 1 || repos[0] != want {
		t.Fatalf("repos = %+v, want [%+v]", repos, want)
	}
}

func TestListIndexedGitModuleReposWrapsQueryScanAndIterateErrors(t *testing.T) {
	t.Parallel()

	queryErr := errors.New("list scopes query offline")
	scanErr := errors.New("list scopes scan mismatch")
	iterErr := errors.New("list scopes iterate reset")

	cases := []struct {
		name   string
		loader PostgresDriftEvidenceLoader
		want   error
	}{
		{
			name:   "query",
			loader: PostgresDriftEvidenceLoader{DB: &fakeExecQueryer{queryResponses: []queueFakeRows{{err: queryErr}}}},
			want:   queryErr,
		},
		{
			name:   "scan",
			loader: PostgresDriftEvidenceLoader{DB: &pendingScanErrQueryer{scanErr: scanErr}},
			want:   scanErr,
		},
		{
			name: "iterate",
			loader: PostgresDriftEvidenceLoader{DB: &fakeExecQueryer{queryResponses: []queueFakeRows{{
				rows:    [][]any{{"repository:tf-rds", "tf-rds", "gen-1", "https://github.com/org/tf-rds.git", "org/tf-rds"}},
				iterErr: iterErr,
			}}}},
			want: iterErr,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			repos, err := tc.loader.ListIndexedGitModuleRepos(context.Background())
			if !errors.Is(err, tc.want) {
				t.Fatalf("error = %v, want wrapped %v (%%w must preserve the cause)", err, tc.want)
			}
			if repos != nil {
				t.Fatalf("repos = %+v, want nil on %s error", repos, tc.name)
			}
		})
	}
}

func TestOverlaidConfigExternalModuleCallsGuards(t *testing.T) {
	t.Parallel()

	external := []moduleCallEntry{
		{name: "app", source: "terraform-aws-modules/autoscaling/aws", path: "main.tf", uid: "mod-app", lineNumber: 3},
	}
	cases := []struct {
		name   string
		config OverlaidConfig
		want   int
	}{
		{name: "has_modules_false_with_entries", config: OverlaidConfig{moduleEntries: external}, want: 0},
		{name: "has_modules_false_empty", config: OverlaidConfig{}, want: 0},
		{name: "has_modules_true_empty", config: NewOverlaidConfig(nil, nil, nil).WithModuleEntries(nil), want: 0},
		{name: "has_modules_true_with_entries", config: NewOverlaidConfig(nil, nil, nil).WithModuleEntries(external), want: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			calls, err := tc.config.ExternalModuleCalls(context.Background(), "repo-app")
			if err != nil {
				t.Fatalf("ExternalModuleCalls() error = %v, want nil", err)
			}
			if len(calls) != tc.want {
				t.Fatalf("len(calls) = %d, want %d; calls = %+v", len(calls), tc.want, calls)
			}
			if tc.want == 1 && (calls[0].ModuleAddress != "module.app" || calls[0].ModuleUID != "mod-app") {
				t.Fatalf("calls = %+v, want [module.app -> mod-app]", calls)
			}
		})
	}
}

func TestOverlaidConfigConfigByAddressForSubdirRootForms(t *testing.T) {
	t.Parallel()

	byAddress := map[string]*tfconfigstate.ResourceRow{
		"aws_s3_bucket.root": {Address: "aws_s3_bucket.root", ResourceType: "aws_s3_bucket"},
	}
	config := NewOverlaidConfig(byAddress, nil, nil)

	for _, subdir := range []string{"", ".", "/", "  "} {
		got, err := config.ConfigByAddressForSubdir(context.Background(), subdir)
		if err != nil {
			t.Fatalf("ConfigByAddressForSubdir(%q) error = %v, want nil", subdir, err)
		}
		if len(got) != 1 || got["aws_s3_bucket.root"] == nil {
			t.Fatalf("ConfigByAddressForSubdir(%q) = %+v, want the full root byAddress map", subdir, got)
		}
	}

	got, err := config.ConfigByAddressForSubdir(context.Background(), "modules/cluster")
	if err != nil {
		t.Fatalf("ConfigByAddressForSubdir(modules/cluster) error = %v, want nil", err)
	}
	if len(got) != 0 {
		t.Fatalf("ConfigByAddressForSubdir(modules/cluster) without resource entries = %+v, want empty", got)
	}
}

func TestLoadConfigByAddressForSubdirRootFormsLoadRoot(t *testing.T) {
	t.Parallel()

	for _, subdir := range []string{"", ".", "/"} {
		db := &fakeExecQueryer{queryResponses: []queueFakeRows{
			{rows: [][]any{}},
			{rows: [][]any{}},
		}}
		loader := PostgresDriftEvidenceLoader{DB: db}
		got, err := loader.LoadConfigByAddressForSubdir(context.Background(), "repository:tf-rds", "gen-1", subdir)
		if err != nil {
			t.Fatalf("LoadConfigByAddressForSubdir(%q) error = %v, want nil", subdir, err)
		}
		if got == nil || len(got) != 0 {
			t.Fatalf("LoadConfigByAddressForSubdir(%q) = %+v, want empty root map", subdir, got)
		}
		if got := len(db.queries); got != 2 {
			t.Fatalf("LoadConfigByAddressForSubdir(%q) query count = %d, want 2 (prefix map + root config)", subdir, got)
		}
	}
}

type secondQueryScanErrQueryer struct {
	calls   int
	scanErr error
}

func (q *secondQueryScanErrQueryer) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, errors.New("unexpected ExecContext")
}

func (q *secondQueryScanErrQueryer) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	q.calls++
	if q.calls == 1 {
		return &queueFakeRows{rows: [][]any{}}, nil
	}
	return &pendingScanErrRows{scanErr: q.scanErr}, nil
}

func TestLoadConfigByAddressForSubdirWrapsQueryScanAndIterateErrors(t *testing.T) {
	t.Parallel()

	queryErr := errors.New("subdir resources query offline")
	scanErr := errors.New("subdir resources scan mismatch")
	iterErr := errors.New("subdir resources iterate reset")

	cases := []struct {
		name   string
		loader PostgresDriftEvidenceLoader
		want   error
	}{
		{
			name: "query",
			loader: PostgresDriftEvidenceLoader{DB: &fakeExecQueryer{queryResponses: []queueFakeRows{
				{rows: [][]any{}},
				{err: queryErr},
			}}},
			want: queryErr,
		},
		{
			name:   "scan",
			loader: PostgresDriftEvidenceLoader{DB: &secondQueryScanErrQueryer{scanErr: scanErr}},
			want:   scanErr,
		},
		{
			name: "iterate",
			loader: PostgresDriftEvidenceLoader{DB: &fakeExecQueryer{queryResponses: []queueFakeRows{
				{rows: [][]any{}},
				{rows: [][]any{{[]byte(`[]`)}}, iterErr: iterErr},
			}}},
			want: iterErr,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := tc.loader.LoadConfigByAddressForSubdir(context.Background(), "repository:tf-rds", "gen-1", "modules/cluster")
			if !errors.Is(err, tc.want) {
				t.Fatalf("error = %v, want wrapped %v (%%w must preserve the cause)", err, tc.want)
			}
			if got != nil {
				t.Fatalf("result = %+v, want nil on %s error", got, tc.name)
			}
		})
	}
}
