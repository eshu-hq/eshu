// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"context"
	"strings"
	"testing"
	"time"
)

// regionDynamicBackend returns an S3 backend whose bucket and key are
// literal and whose region resolves only through var.aws_region, which has
// no default. Only *.tfvars can complete the candidate.
func regionDynamicBackend() map[string]any {
	return map[string]any{
		"backend_kind":      "s3",
		"bucket":            "app-tfstate-prod",
		"bucket_is_literal": true,
		"key":               "services/api/terraform.tfstate",
		"key_is_literal":    true,
		"region":            "var.aws_region",
		"region_is_literal": false,
		"path":              "backend.tf",
	}
}

func regionDynamicContext() terraformBackendFactContext {
	return terraformBackendFactContext{
		Backends:  []map[string]any{regionDynamicBackend()},
		Variables: []map[string]any{{"name": "aws_region", "path": "variables.tf"}},
	}
}

func TestContextNeedsBackendVarInputs(t *testing.T) {
	t.Parallel()

	literal := regionDynamicBackend()
	literal["region"] = "us-east-1"
	literal["region_is_literal"] = true

	withTfvars := regionDynamicContext()
	withTfvars.Tfvars = []map[string]any{{"path": "prod.tfvars", "content": `{"aws_region":"us-east-1"}`}}
	withTG := regionDynamicContext()
	withTG.TerragruntInputs = []map[string]any{{"name": "aws_region", "value": "us-east-1"}}

	cases := []struct {
		name string
		ctx  terraformBackendFactContext
		full bool
		want bool
	}{
		{"empty backends full", terraformBackendFactContext{}, true, false},
		{"empty backends state key", terraformBackendFactContext{}, false, false},
		{"tfvars already populated", withTfvars, true, false},
		{"terragrunt already populated", withTG, true, false},
		{"region dynamic needs inputs for locator", regionDynamicContext(), true, true},
		{"region dynamic not needed for state key", regionDynamicContext(), false, false},
		{"all literal full", terraformBackendFactContext{Backends: []map[string]any{literal}}, true, false},
		{"all literal state key", terraformBackendFactContext{Backends: []map[string]any{literal}}, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := contextNeedsBackendVarInputs("repo-a", "", tc.ctx, tc.full); got != tc.want {
				t.Fatalf("contextNeedsBackendVarInputs(full=%v) = %v, want %v", tc.full, got, tc.want)
			}
		})
	}
}

func TestContextNeedsBackendVarInputsStringFlags(t *testing.T) {
	t.Parallel()

	backend := regionDynamicBackend()
	backend["bucket_is_literal"] = "true"
	backend["key_is_literal"] = "true"
	backend["region_is_literal"] = "false"
	ctx := terraformBackendFactContext{
		Backends:  []map[string]any{backend},
		Variables: []map[string]any{{"name": "aws_region", "path": "variables.tf"}},
	}
	if !contextNeedsBackendVarInputs("repo-a", "", ctx, true) {
		t.Fatal("string \"false\" region flag must still need var inputs for locator lookup")
	}
	backend["region_is_literal"] = "true"
	backend["region"] = "us-east-1"
	if contextNeedsBackendVarInputs("repo-a", "", ctx, true) {
		t.Fatal("string \"true\" flags on every attribute must not need var inputs")
	}
}

func TestBackendBoolFlag(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		m    map[string]any
		want bool
	}{
		{"bool true", map[string]any{"k": true}, true},
		{"bool false", map[string]any{"k": false}, false},
		{"string true", map[string]any{"k": "true"}, true},
		{"string TRUE padded", map[string]any{"k": " TRUE "}, true},
		{"string false", map[string]any{"k": "false"}, false},
		{"string other", map[string]any{"k": "yes"}, false},
		{"missing", map[string]any{}, false},
		{"non bool number", map[string]any{"k": float64(1)}, false},
		{"nil value", map[string]any{"k": nil}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := backendBoolFlag(tc.m, "k"); got != tc.want {
				t.Fatalf("backendBoolFlag() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestAppendBackendVarInputToContextTfvars(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		relPath string
		content string
		want    int
	}{
		{"tfvars with structured scalars", "envs/prod.tfvars", `{"aws_region":"us-east-1"}`, 1},
		{"tfvars empty object is not structured scalars", "envs/prod.tfvars", `{}`, 0},
		{"tfvars invalid json object", "envs/prod.tfvars", `{`, 0},
		{"tfvars empty structured scalars", "envs/prod.tfvars", "", 0},
		{"tfvars whitespace content", "envs/prod.tfvars", "  \n\t ", 0},
		{"tfvars json with content", "envs/prod.tfvars.json", `{"aws_region":"us-east-1"}`, 1},
		{"tfvars json empty content", "envs/prod.tfvars.json", "", 0},
		{"non tfvars path", "backend.tf", `{"aws_region":"us-east-1"}`, 0},
		{"tfvars uppercase suffix", "envs/PROD.TFVARS", `{"aws_region":"us-east-1"}`, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var dst terraformBackendFactContext
			appendBackendVarInputToContext(&dst, tc.relPath, tc.content, nil)
			if len(dst.Tfvars) != tc.want {
				t.Fatalf("Tfvars = %#v, want %d entries", dst.Tfvars, tc.want)
			}
			if tc.want == 1 && dst.Tfvars[0]["path"] != strings.TrimSpace(tc.relPath) {
				t.Fatalf("Tfvars path = %v, want %q", dst.Tfvars[0]["path"], tc.relPath)
			}
			if len(dst.TerragruntInputs) != 0 {
				t.Fatalf("TerragruntInputs = %#v, want none", dst.TerragruntInputs)
			}
		})
	}
}

func TestAppendBackendVarInputToContextTerragrunt(t *testing.T) {
	t.Parallel()

	for _, raw := range []string{"", "   ", "[]", " [] ", "null", " null "} {
		var dst terraformBackendFactContext
		appendBackendVarInputToContext(&dst, "terragrunt.hcl", "", []byte(raw))
		if len(dst.TerragruntInputs) != 0 {
			t.Fatalf("rawTG %q appended %#v, want none", raw, dst.TerragruntInputs)
		}
	}

	var dst terraformBackendFactContext
	appendBackendVarInputToContext(&dst, "envs/prod/terragrunt.hcl", "",
		[]byte(`[{"name":"aws_region","value":"us-east-1"},{"name":"env","value":"prod","path":"envs/prod/terragrunt.hcl"}]`))
	if len(dst.TerragruntInputs) != 2 {
		t.Fatalf("TerragruntInputs = %#v, want 2 entries", dst.TerragruntInputs)
	}
	if got := dst.TerragruntInputs[0]["path"]; got != "envs/prod/terragrunt.hcl" {
		t.Fatalf("missing path must be filled from relPath, got %v", got)
	}
	if got := dst.TerragruntInputs[1]["path"]; got != "envs/prod/terragrunt.hcl" {
		t.Fatalf("existing path must be preserved, got %v", got)
	}

	var existing terraformBackendFactContext
	appendBackendVarInputToContext(&existing, "other/terragrunt.hcl", "",
		[]byte(`[{"name":"env","value":"prod","path":"original.hcl"}]`))
	if got := existing.TerragruntInputs[0]["path"]; got != "original.hcl" {
		t.Fatalf("existing path overwritten: got %v, want original.hcl", got)
	}

	var noRel terraformBackendFactContext
	appendBackendVarInputToContext(&noRel, "  ", "",
		[]byte(`[{"name":"aws_region","value":"us-east-1"}]`))
	if len(noRel.TerragruntInputs) != 1 {
		t.Fatalf("TerragruntInputs = %#v, want 1 entry", noRel.TerragruntInputs)
	}
	if _, has := noRel.TerragruntInputs[0]["path"]; has {
		t.Fatalf("blank relPath must not set path, got %#v", noRel.TerragruntInputs[0])
	}
}

// TestListTerraformBackendsByLocatorsFetchesTfvarsForRegionOnly pins
// requireFullCandidate=true on the canonical locator path: bucket and key
// are literal, only region needs *.tfvars, and the lookup must still issue
// the var-input query and resolve the owner.
func TestListTerraformBackendsByLocatorsFetchesTfvarsForRegionOnly(t *testing.T) {
	t.Parallel()

	bucket := "app-tfstate-prod"
	key := "services/api/terraform.tfstate"
	hash := expectedLocatorHash(bucket, key)
	observed := time.Date(2026, time.December, 1, 9, 0, 0, 0, time.UTC)
	db := &fakeExecQueryer{queryResponses: []queueFakeRows{
		{rows: [][]any{{
			"repo-infra", "repository:repo-infra", "gen-abc", observed, "",
			[]byte(`{"terraform_variables":[{"name":"aws_region","path":"variables.tf"}],` +
				`"terraform_backends":[{"backend_kind":"s3","bucket":"app-tfstate-prod","bucket_is_literal":true,` +
				`"key":"services/api/terraform.tfstate","key_is_literal":true,"region":"var.aws_region",` +
				`"region_is_literal":false,"path":"backend.tf"}]}`),
		}}},
		{rows: [][]any{{
			"repository:repo-infra", "gen-abc", "repo-infra",
			"envs/prod.tfvars", `{"aws_region":"us-east-1"}`, []byte(`[]`),
		}}},
	}}
	query := PostgresTerraformBackendQuery{DB: db}

	rows, err := query.ListTerraformBackendsByLocator(context.Background(), "s3", hash)
	if err != nil {
		t.Fatalf("ListTerraformBackendsByLocator() error = %v, want nil", err)
	}
	if len(rows) != 1 || rows[0].RepoID != "repo-infra" || rows[0].LocatorHash != hash {
		t.Fatalf("rows = %#v, want one repo-infra owner for %s", rows, hash)
	}
	if len(db.queries) != 2 {
		t.Fatalf("queries = %d, want canonical + var-input queries", len(db.queries))
	}
	if !strings.Contains(db.queries[1].query, "terragrunt_inputs") {
		t.Fatalf("second query must be the var-input query, got: %s", db.queries[1].query)
	}
}

// TestContextNeedsBackendVarInputsTrustsLiteralFlags pins the
// !requireFullCandidate || region_is_literal pre-filter: the literal flags
// decide whether a backend is dynamic at all, even when a flagged-literal
// value would not resolve.
func TestContextNeedsBackendVarInputsTrustsLiteralFlags(t *testing.T) {
	t.Parallel()

	flaggedLiteral := regionDynamicContext()
	flaggedLiteral.Backends[0]["region_is_literal"] = true
	if contextNeedsBackendVarInputs("repo-a", "", flaggedLiteral, true) {
		t.Fatal("region flagged literal must not need var inputs for locator lookup")
	}

	stateKey := regionDynamicContext()
	stateKey.Backends[0]["bucket"] = "var.state_bucket"
	if contextNeedsBackendVarInputs("repo-a", "", stateKey, false) {
		t.Fatal("bucket flagged literal must not need var inputs for state-key lookup")
	}
}
