// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"slices"
	"strings"
	"testing"

	factsidentity "github.com/eshu-hq/eshu/go/internal/facts/identity"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

// TestSecretsIAMTrustChainExpansionQueriesSplitAndSelective pins the #12614
// query shape: separate first-page and cursor statements with no folded
// IS NULL OR predicate (#6154 generic-plan trap), a literal fact-kind IN list
// the planner can prove against the partial index predicate, the active
// generation check as an EXISTS probe, and seed-generation exclusion. There
// is deliberately no already-loaded fact_id exclusion: a parameter array
// there costs a linear per-row compare under a generic plan, and the loader
// de-dupes in Go instead. The partial index carries no INCLUDE columns,
// because the query selects payload, so no index-only scan is possible.
func TestSecretsIAMTrustChainExpansionQueriesSplitAndSelective(t *testing.T) {
	t.Parallel()

	for name, query := range map[string]string{
		"first page": listActiveSecretsIAMTrustChainFactsQuery,
		"cursor":     listActiveSecretsIAMTrustChainFactsCursorQuery,
	} {
		if strings.Contains(query, "IS NULL") {
			t.Fatalf("%s query folds the cursor with IS NULL:\n%s", name, query)
		}
		if strings.Contains(query, "<> ALL") {
			t.Fatalf("%s query excludes already-loaded fact IDs in SQL:\n%s", name, query)
		}
		for _, want := range []string{
			"fact.fact_kind IN (",
			"'k8s_service_account'",
			"'aws_iam_principal'",
			"'vault_kv_metadata'",
			"EXISTS (",
			"scope.active_generation_id = fact.generation_id",
			"generation.status = 'active'",
			"fact.is_tombstone = FALSE",
			"NOT (fact.scope_id = $8 AND fact.generation_id = $9)",
		} {
			if !strings.Contains(query, want) {
				t.Fatalf("%s query missing %q:\n%s", name, want, query)
			}
		}
		for _, unwanted := range []string{"'vault_auth_mount'", "'k8s_rbac_role'", "'aws_iam_instance_profile'"} {
			if strings.Contains(query, unwanted) {
				t.Fatalf("%s query widens to unconsumed kind %s:\n%s", name, unwanted, query)
			}
		}
	}
	if !strings.Contains(listActiveSecretsIAMTrustChainFactsQuery, "LIMIT $10") {
		t.Fatalf("first-page query missing LIMIT $10:\n%s", listActiveSecretsIAMTrustChainFactsQuery)
	}
	if !strings.Contains(listActiveSecretsIAMTrustChainFactsCursorQuery, "(fact.observed_at, fact.fact_id) > ($10::timestamptz, $11::text)") {
		t.Fatalf("cursor query missing plain renumbered row comparison:\n%s", listActiveSecretsIAMTrustChainFactsCursorQuery)
	}
	if !strings.Contains(listActiveSecretsIAMTrustChainFactsCursorQuery, "LIMIT $12") {
		t.Fatalf("cursor query missing LIMIT $12:\n%s", listActiveSecretsIAMTrustChainFactsCursorQuery)
	}
	if strings.Contains(listActiveSecretsIAMTrustChainFactsQuery, "(fact.observed_at, fact.fact_id) >") {
		t.Fatalf("first-page query carries a cursor predicate:\n%s", listActiveSecretsIAMTrustChainFactsQuery)
	}
	for _, kind := range secretsIAMTrustChainExpansionFactKinds {
		if !strings.Contains(secretsIAMTrustChainFactRecordReadIndexesSQL, "'"+kind+"'") {
			t.Fatalf("partial index DDL missing expansion kind %q", kind)
		}
		if !strings.Contains(listActiveSecretsIAMTrustChainFactsQuery, "'"+kind+"'") {
			t.Fatalf("expansion query missing kind %q", kind)
		}
	}
	if !strings.Contains(secretsIAMTrustChainFactRecordReadIndexesSQL, secretsIAMTrustChainExpansionIndexName) {
		t.Fatalf("partial index DDL missing index name %q", secretsIAMTrustChainExpansionIndexName)
	}
	if !strings.Contains(secretsIAMTrustChainFactRecordReadIndexesSQL, "is_tombstone = FALSE") {
		t.Fatal("partial index DDL must exclude tombstones")
	}
	if strings.Contains(secretsIAMTrustChainFactRecordReadIndexesSQL, "INCLUDE") {
		t.Fatalf("partial index DDL carries useless INCLUDE columns:\n%s", secretsIAMTrustChainFactRecordReadIndexesSQL)
	}
}

// TestFactStoreLoadSecretsIAMTrustChainEvidenceFrontierOnlyPasses proves pass
// N>0 queries only anchors discovered by the previous pass instead of
// re-expanding every accumulated anchor from a null cursor (#12614). A later
// pass may re-read a row an earlier pass already loaded when a frontier
// anchor also matches it; the loader drops that duplicate in Go, so the SQL
// needs no already-loaded exclusion parameter.
func TestFactStoreLoadSecretsIAMTrustChainEvidenceFrontierOnlyPasses(t *testing.T) {
	t.Parallel()

	serviceAccountKey := "sha256:service-account"
	roleARN := "arn:aws:iam::123456789012:role/payments-api"
	irsaRow := func() []any {
		return secretsIAMTrustChainFactRow(
			"k8s-irsa",
			"other-scope",
			"other-gen",
			factsidentity.EKSIRSAAnnotationFactKind,
			`{"service_account_join_key":"sha256:service-account","role_arn":"arn:aws:iam::123456789012:role/payments-api"}`,
		)
	}
	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{rows: [][]any{
				secretsIAMTrustChainFactRow(
					"k8s-sa",
					"k8s-scope",
					"k8s-gen",
					factsidentity.KubernetesServiceAccountFactKind,
					`{"service_account_join_key":"sha256:service-account"}`,
				),
			}},
			{rows: [][]any{irsaRow()}},
			{rows: [][]any{irsaRow()}},
		},
	}
	store := NewFactStore(db)

	envelopes, stats, err := store.LoadSecretsIAMTrustChainEvidence(context.Background(), reducercontract.Intent{
		ScopeID:      "k8s-scope",
		GenerationID: "k8s-gen",
		Domain:       reducer.DomainSecretsIAMTrustChain,
	})
	if err != nil {
		t.Fatalf("LoadSecretsIAMTrustChainEvidence() error = %v, want nil", err)
	}
	if got, want := len(db.queries), 3; got != want {
		t.Fatalf("QueryContext calls = %d, want %d", got, want)
	}
	if got, want := stats.ExpansionPasses, 2; got != want {
		t.Fatalf("ExpansionPasses = %d, want %d", got, want)
	}
	if got, want := len(envelopes), 2; got != want {
		t.Fatalf("len(envelopes) = %d, want %d (re-read row de-duped in Go)", got, want)
	}
	if got, want := stats.LoadedFactCount, 2; got != want {
		t.Fatalf("LoadedFactCount = %d, want %d", got, want)
	}
	if !slices.Contains(stringsArg(t, db.queries[1].args[0]), serviceAccountKey) {
		t.Fatalf("pass 1 missing seed service-account anchor: %#v", db.queries[1].args[0])
	}
	if slices.Contains(stringsArg(t, db.queries[2].args[0]), serviceAccountKey) {
		t.Fatalf("pass 2 re-queried already-expanded service-account anchor: %#v", db.queries[2].args[0])
	}
	if !slices.Contains(stringsArg(t, db.queries[2].args[1]), roleARN) {
		t.Fatalf("pass 2 missing frontier role ARN anchor: %#v", db.queries[2].args[1])
	}
	if got := db.queries[1].args[7]; got != "k8s-scope" {
		t.Fatalf("pass 1 seed scope arg = %#v, want k8s-scope", got)
	}
	if got := db.queries[1].args[8]; got != "k8s-gen" {
		t.Fatalf("pass 1 seed generation arg = %#v, want k8s-gen", got)
	}
	if got, want := len(db.queries[1].args), 10; got != want {
		t.Fatalf("pass 1 arg count = %d, want %d (no exclusion array)", got, want)
	}
	if got := db.queries[1].args[9]; got != listFactsByKindPageSize {
		t.Fatalf("pass 1 limit arg = %#v, want page size %d", got, listFactsByKindPageSize)
	}
}

// TestFactStoreLoadSecretsIAMTrustChainEvidenceNotTruncatedWhenLastPassAddsNoNewAnchors
// pins the #12614 Truncated semantics: Truncated is true only when the last
// allowed pass discovers anchors that were never queried. A last pass that
// still adds facts, but whose anchors were all already queried, expanded
// fully, so the load is not truncated.
func TestFactStoreLoadSecretsIAMTrustChainEvidenceNotTruncatedWhenLastPassAddsNoNewAnchors(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{rows: [][]any{
				secretsIAMTrustChainFactRow(
					"k8s-sa",
					"k8s-scope",
					"k8s-gen",
					factsidentity.KubernetesServiceAccountFactKind,
					`{"service_account_join_key":"sha256:service-account"}`,
				),
			}},
			{rows: [][]any{
				secretsIAMTrustChainFactRow(
					"k8s-irsa",
					"k8s-scope",
					"k8s-gen",
					factsidentity.EKSIRSAAnnotationFactKind,
					`{"service_account_join_key":"sha256:service-account","role_arn":"arn:aws:iam::123456789012:role/payments-api"}`,
				),
			}},
			{rows: [][]any{
				secretsIAMTrustChainFactRow(
					"vault-role",
					"vault-scope",
					"vault-gen",
					factsidentity.VaultAuthRoleFactKind,
					`{"role_join_key":"sha256:vault-role","bound_service_account_join_keys":["sha256:service-account"],"token_policy_join_keys":["sha256:vault-policy"]}`,
				),
			}},
			{rows: [][]any{
				secretsIAMTrustChainFactRow(
					"vault-policy",
					"vault-scope",
					"vault-gen",
					factsidentity.VaultACLPolicyFactKind,
					`{"policy_join_key":"sha256:vault-policy","rules":[{"path_fingerprint":"sha256:kv-path"}]}`,
				),
			}},
			{rows: [][]any{
				secretsIAMTrustChainFactRow(
					"vault-policy-same-anchors",
					"vault-scope",
					"vault-gen",
					factsidentity.VaultACLPolicyFactKind,
					`{"policy_join_key":"sha256:vault-policy","rules":[{"path_fingerprint":"sha256:kv-path"}]}`,
				),
			}},
		},
	}
	store := NewFactStore(db)

	_, stats, err := store.LoadSecretsIAMTrustChainEvidence(context.Background(), reducercontract.Intent{
		ScopeID:      "k8s-scope",
		GenerationID: "k8s-gen",
		Domain:       reducer.DomainSecretsIAMTrustChain,
	})
	if err != nil {
		t.Fatalf("LoadSecretsIAMTrustChainEvidence() error = %v, want nil", err)
	}
	if stats.Truncated {
		t.Fatal("Truncated = true, want false when the last pass adds facts but no un-queried anchors")
	}
	if got, want := stats.ExpansionPasses, secretsIAMTrustChainMaxExpansionPasses; got != want {
		t.Fatalf("ExpansionPasses = %d, want %d", got, want)
	}
	if got, want := stats.LoadedFactCount, 5; got != want {
		t.Fatalf("LoadedFactCount = %d, want %d", got, want)
	}
	if got, want := len(db.queries), secretsIAMTrustChainMaxExpansionPasses+1; got != want {
		t.Fatalf("QueryContext calls = %d, want %d", got, want)
	}
}

// extractFactKindINList returns the sorted quoted literals in the first
// fact_kind IN (...) list of sql, failing when that list is absent.
func extractFactKindINList(t *testing.T, sql string) []string {
	t.Helper()
	start := strings.Index(sql, "fact_kind IN (")
	if start < 0 {
		t.Fatalf("no fact_kind IN list in:\n%s", sql)
	}
	rest := sql[start+len("fact_kind IN ("):]
	end := strings.Index(rest, ")")
	if end < 0 {
		t.Fatalf("unterminated fact_kind IN list in:\n%s", sql)
	}
	var kinds []string
	for _, part := range strings.Split(rest[:end], "'") {
		if part = strings.Trim(part, " , \n\t"); part != "" {
			kinds = append(kinds, part)
		}
	}
	slices.Sort(kinds)
	return kinds
}

// TestSecretsIAMTrustChainKindListsMatchExactly pins bidirectional set
// equality between secretsIAMTrustChainExpansionFactKinds and each literal
// fact_kind IN list (query, bootstrap DDL, migration 495), so drift in
// either direction fails (#12614). The query qualifies the tombstone
// predicate (fact.is_tombstone) while the indexes do not, so that match is
// on the unqualified predicate text.
func TestSecretsIAMTrustChainKindListsMatchExactly(t *testing.T) {
	t.Parallel()

	want := slices.Clone(secretsIAMTrustChainExpansionFactKinds)
	slices.Sort(want)
	migration := MigrationSQL("fact_records_secrets_iam_trust_chain_idx")
	sources := map[string]string{
		"expansion query": secretsIAMTrustChainExpansionSelect,
		"bootstrap DDL":   secretsIAMTrustChainFactRecordReadIndexesSQL,
		"migration 495":   migration,
	}
	for name, sql := range sources {
		stripped := stripSQLComments(sql)
		if got := extractFactKindINList(t, stripped); !slices.Equal(got, want) {
			t.Fatalf("%s kind list = %v, want %v", name, got, want)
		}
		if !strings.Contains(stripped, "is_tombstone = FALSE") {
			t.Fatalf("%s missing is_tombstone predicate:\n%s", name, sql)
		}
	}
	// Negative case: dropping one kind from a copy must break equality.
	mutated := strings.Replace(migration, "'vault_kv_metadata',\n", "", 1)
	if mutated == migration {
		t.Fatal("negative-case mutation did not change migration text")
	}
	if got := extractFactKindINList(t, mutated); slices.Equal(got, want) {
		t.Fatalf("mutated kind list still equals want %v", want)
	}
	// Negative case: dropping the tombstone predicate from a copy must
	// break the stripped check. The migration comment also mentions
	// is_tombstone = FALSE, so this only holds on comment-stripped text.
	mutatedTombstone := strings.Replace(migration, "AND is_tombstone = FALSE", "", 1)
	if mutatedTombstone == migration {
		t.Fatal("tombstone negative-case mutation did not change migration text")
	}
	if strings.Contains(stripSQLComments(mutatedTombstone), "is_tombstone = FALSE") {
		t.Fatalf("mutated migration still carries is_tombstone predicate after stripping:\n%s", mutatedTombstone)
	}
}
