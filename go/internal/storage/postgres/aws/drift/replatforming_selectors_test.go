// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package drift_test

import (
	"context"
	"regexp"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/aws/drift"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
)

func TestAWSCloudRuntimeDriftFindingStoreListsActiveReplatformingScopes(t *testing.T) {
	t.Parallel()

	db := &fake.ExecQueryer{QueryResponses: []fake.Rows{{Data: [][]any{
		{"aws:123456789012:us-east-1:lambda", "123456789012", "us-east-1", "lambda", 3},
		{"aws:123456789012:us-west-2:s3", "123456789012", "us-west-2", "s3", 0},
		{"aws:210987654321:us-east-2:ec2", "210987654321", "us-east-2", "ec2", 1},
	}}}}
	store := drift.NewAWSCloudRuntimeDriftFindingStore(db)

	page, err := store.ListActiveReplatformingScopesPage(context.Background(), 2, 0, nil)
	if err != nil {
		t.Fatalf("ListActiveReplatformingScopesPage() error = %v, want nil", err)
	}
	if got, want := len(page.Scopes), 2; got != want {
		t.Fatalf("len(page.Scopes) = %d, want %d", got, want)
	}
	if !page.Truncated {
		t.Fatal("page.Truncated = false, want true")
	}
	if got, want := page.Scopes[0].FindingCount, 3; got != want {
		t.Fatalf("page.Scopes[0].FindingCount = %d, want %d", got, want)
	}
	if got, want := page.Scopes[1].FindingCount, 0; got != want {
		t.Fatalf("page.Scopes[1].FindingCount = %d, want authoritative empty scope", got)
	}

	if got, want := len(db.Queries), 1; got != want {
		t.Fatalf("query count = %d, want %d", got, want)
	}
	query := db.Queries[0].Query
	for _, required := range []string{
		"FROM ingestion_scopes AS scope",
		"scope.source_system = 'aws'",
		"scope.collector_kind = 'aws'",
		"scope.scope_kind = 'region'",
		"scope.status = 'active'",
		"scope.active_generation_id IS NOT NULL",
		"fact.scope_id = scope.scope_id",
		"fact.generation_id = scope.active_generation_id",
		"fact.domain_family = 'reducer_derived'",
		"fact.fact_kind = $1",
		"ORDER BY scope.scope_id",
		"LIMIT $2",
	} {
		if !strings.Contains(query, required) {
			t.Fatalf("selector query missing %q:\n%s", required, query)
		}
	}
	if got, want := db.Queries[0].Args, []any{drift.AWSCloudRuntimeDriftFindingFactKind, 3}; !equalAnySlice(got, want) {
		t.Fatalf("query args = %#v, want %#v", got, want)
	}
}

func TestAWSCloudRuntimeDriftFindingStoreScopesReplatformingSelectorsToExactGrants(t *testing.T) {
	t.Parallel()

	db := &fake.ExecQueryer{QueryResponses: []fake.Rows{{}}}
	store := drift.NewAWSCloudRuntimeDriftFindingStore(db)
	allowedScopeIDs := []string{
		"aws:123456789012:us-east-1:lambda",
		"aws:210987654321:us-west-2:s3",
	}

	if _, err := store.ListActiveReplatformingScopesPage(context.Background(), 25, 0, allowedScopeIDs); err != nil {
		t.Fatalf("ListActiveReplatformingScopesPage() error = %v, want nil", err)
	}
	if got, want := len(db.Queries), 1; got != want {
		t.Fatalf("query count = %d, want %d", got, want)
	}
	query := db.Queries[0].Query
	for _, required := range []string{"scope.scope_id = ANY($2)", "LIMIT $3"} {
		if !strings.Contains(query, required) {
			t.Fatalf("scoped selector query missing %q:\n%s", required, query)
		}
	}
	args := db.Queries[0].Args
	if got, want := len(args), 3; got != want {
		t.Fatalf("query args length = %d, want %d", got, want)
	}
	if got, want := args[0], any(drift.AWSCloudRuntimeDriftFindingFactKind); got != want {
		t.Fatalf("query arg[0] = %#v, want %#v", got, want)
	}
	grants, ok := args[1].(array.StringArray)
	if !ok {
		t.Fatalf("query arg[1] type = %T, want array.StringArray", args[1])
	}
	if got, want := []string(grants), allowedScopeIDs; !equalStringSlice(got, want) {
		t.Fatalf("query arg[1] = %#v, want %#v", got, want)
	}
	if got, want := args[2], any(26); got != want {
		t.Fatalf("query arg[2] = %#v, want %#v", got, want)
	}
}

func TestAWSCloudRuntimeDriftFindingStoreSelectorSQLRegexAccepts3PartAnd4PartScopes(t *testing.T) {
	t.Parallel()

	const wantPattern = `^aws:[0-9]{12}:[a-z0-9-]+(?::[a-z0-9-]+)?$`
	wantClause := "scope.scope_id ~ '" + wantPattern + "'"

	for _, tc := range []struct {
		name string
		sql  string
	}{
		{name: "unscoped", sql: drift.ListActiveReplatformingScopesSQL},
		{name: "scoped", sql: drift.ListScopedActiveReplatformingScopesSQL},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if !strings.Contains(tc.sql, wantClause) {
				t.Fatalf("%s SQL missing widened 3-part/4-part regex %q:\n%s", tc.name, wantClause, tc.sql)
			}
		})
	}

	re := regexp.MustCompile(wantPattern)
	for _, valid := range []string{
		"aws:123456789012:us-east-1",
		"aws:123456789012:us-east-1:ec2",
		"aws:123456789012:ap-southeast-2:rds",
	} {
		if !re.MatchString(valid) {
			t.Fatalf("pattern %q did not match valid scope %q", wantPattern, valid)
		}
	}
	for _, invalid := range []string{
		"aws:123456789012:us-east-1:",
		"aws:123456789012:",
		"aws:123456789012",
		"aws:12345678901:us-east-1",
		"aws:123456789012:us-east-1:ec2:extra",
		"aws:123456789012:US-EAST-1",
	} {
		if re.MatchString(invalid) {
			t.Fatalf("pattern %q matched invalid scope %q", wantPattern, invalid)
		}
	}

	db := &fake.ExecQueryer{QueryResponses: []fake.Rows{{Data: [][]any{
		{"aws:123456789012:us-east-1", "123456789012", "us-east-1", "", 4},
	}}}}
	store := drift.NewAWSCloudRuntimeDriftFindingStore(db)
	page, err := store.ListActiveReplatformingScopesPage(context.Background(), 10, 0, []string{"aws:123456789012:us-east-1"})
	if err != nil {
		t.Fatalf("ListActiveReplatformingScopesPage() error = %v, want nil", err)
	}
	if got, want := len(page.Scopes), 1; got != want {
		t.Fatalf("len(page.Scopes) = %d, want %d", got, want)
	}
	row := page.Scopes[0]
	if row.ScopeID != "aws:123456789012:us-east-1" || row.AccountID != "123456789012" || row.Region != "us-east-1" || row.Service != "" || row.FindingCount != 4 {
		t.Fatalf("scanned 3-part row = %+v, want regional scope with empty Service and FindingCount=4", row)
	}
}

func TestAWSCloudRuntimeDriftFindingStoreListsActiveReplatformingScopesPageWithOffset(t *testing.T) {
	t.Parallel()

	db := &fake.ExecQueryer{QueryResponses: []fake.Rows{
		{Data: [][]any{
			{"aws:123456789012:us-west-2:s3", "123456789012", "us-west-2", "s3", 0},
		}},
		{Data: [][]any{}},
	}}
	store := drift.NewAWSCloudRuntimeDriftFindingStore(db)

	page, err := store.ListActiveReplatformingScopesPage(context.Background(), 2, 1, nil)
	if err != nil {
		t.Fatalf("ListActiveReplatformingScopesPage() error = %v, want nil", err)
	}
	if len(page.Scopes) != 1 || page.Truncated {
		t.Fatalf("page = %+v, want 1 row and Truncated=false", page)
	}
	if !strings.Contains(db.Queries[0].Query, "LIMIT $2\nOFFSET $3") {
		t.Fatalf("unscoped offset query missing LIMIT/OFFSET:\n%s", db.Queries[0].Query)
	}
	if got, want := db.Queries[0].Args, []any{drift.AWSCloudRuntimeDriftFindingFactKind, 3, 1}; !equalAnySlice(got, want) {
		t.Fatalf("unscoped offset args = %#v, want %#v", got, want)
	}

	allowed := []string{"aws:123456789012:us-west-2:s3"}
	if _, err := store.ListActiveReplatformingScopesPage(context.Background(), 5, 4, allowed); err != nil {
		t.Fatalf("scoped ListActiveReplatformingScopesPage() error = %v, want nil", err)
	}
	if !strings.Contains(db.Queries[1].Query, "LIMIT $3\nOFFSET $4") {
		t.Fatalf("scoped offset query missing LIMIT/OFFSET:\n%s", db.Queries[1].Query)
	}
	if len(db.Queries[1].Args) != 4 || db.Queries[1].Args[2] != 6 || db.Queries[1].Args[3] != 4 {
		t.Fatalf("scoped offset args = %#v", db.Queries[1].Args)
	}
}

func equalStringSlice(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

func equalAnySlice(got, want []any) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}
