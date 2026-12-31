// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package trustchain

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	factsidentity "github.com/eshu-hq/eshu/go/internal/facts/identity"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	secretsiam "github.com/eshu-hq/eshu/go/internal/reducer/security/secret/access"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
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
			"NOT (fact.scope_id = $9 AND fact.generation_id = $10)",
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
	if !strings.Contains(listActiveSecretsIAMTrustChainFactsQuery, "fact.domain_family = 'identity_secrets'") {
		t.Fatalf("first-page query missing domain_family pruning predicate:\n%s", listActiveSecretsIAMTrustChainFactsQuery)
	}
	if !strings.Contains(listActiveSecretsIAMTrustChainFactsQuery, "LIMIT $11") {
		t.Fatalf("first-page query missing LIMIT $11:\n%s", listActiveSecretsIAMTrustChainFactsQuery)
	}
	if !strings.Contains(listActiveSecretsIAMTrustChainFactsCursorQuery, "(fact.observed_at, fact.fact_id) > ($11::timestamptz, $12::text)") {
		t.Fatalf("cursor query missing plain renumbered row comparison:\n%s", listActiveSecretsIAMTrustChainFactsCursorQuery)
	}
	if !strings.Contains(listActiveSecretsIAMTrustChainFactsCursorQuery, "LIMIT $13") {
		t.Fatalf("cursor query missing LIMIT $13:\n%s", listActiveSecretsIAMTrustChainFactsCursorQuery)
	}
	if strings.Contains(listActiveSecretsIAMTrustChainFactsQuery, "(fact.observed_at, fact.fact_id) >") {
		t.Fatalf("first-page query carries a cursor predicate:\n%s", listActiveSecretsIAMTrustChainFactsQuery)
	}
	for _, kind := range secretsIAMTrustChainExpansionFactKinds {
		if !containsSQLForTest(postgres.SecretsIAMTrustChainFactRecordReadIndexesSQL, "'"+kind+"'") {
			t.Fatalf("partial index DDL missing expansion kind %q", kind)
		}
		if !strings.Contains(listActiveSecretsIAMTrustChainFactsQuery, "'"+kind+"'") {
			t.Fatalf("expansion query missing kind %q", kind)
		}
	}
	if !containsSQLForTest(postgres.SecretsIAMTrustChainFactRecordReadIndexesSQL, postgres.SecretsIAMTrustChainExpansionIndexName) {
		t.Fatalf("partial index DDL missing index name %q", postgres.SecretsIAMTrustChainExpansionIndexName)
	}
	if !containsSQLForTest(postgres.SecretsIAMTrustChainFactRecordReadIndexesSQL, "is_tombstone = FALSE") {
		t.Fatal("partial index DDL must exclude tombstones")
	}
	if containsSQLForTest(postgres.SecretsIAMTrustChainFactRecordReadIndexesSQL, "INCLUDE") {
		t.Fatalf("partial index DDL carries useless INCLUDE columns:\n%s", postgres.SecretsIAMTrustChainFactRecordReadIndexesSQL)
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
	db := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			{Data: [][]any{
				secretsIAMTrustChainFactRow(
					"k8s-sa",
					"k8s-scope",
					"k8s-gen",
					factsidentity.KubernetesServiceAccountFactKind,
					`{"service_account_join_key":"sha256:service-account"}`,
				),
			}},
			{Data: [][]any{irsaRow()}},
			{Data: [][]any{irsaRow()}},
		},
	}
	store := newTestEvidenceLoader(db)

	envelopes, stats, err := store.LoadSecretsIAMTrustChainEvidence(context.Background(), reducercontract.Intent{
		ScopeID:      "k8s-scope",
		GenerationID: "k8s-gen",
		Domain:       reducer.DomainSecretsIAMTrustChain,
	})
	if err != nil {
		t.Fatalf("LoadSecretsIAMTrustChainEvidence() error = %v, want nil", err)
	}
	if got, want := len(db.Queries), 3; got != want {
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
	if !slices.Contains(stringsArg(t, db.Queries[1].Args[0]), serviceAccountKey) {
		t.Fatalf("pass 1 missing seed service-account anchor: %#v", db.Queries[1].Args[0])
	}
	if slices.Contains(stringsArg(t, db.Queries[2].Args[0]), serviceAccountKey) {
		t.Fatalf("pass 2 re-queried already-expanded service-account anchor: %#v", db.Queries[2].Args[0])
	}
	if !slices.Contains(stringsArg(t, db.Queries[2].Args[1]), roleARN) {
		t.Fatalf("pass 2 missing frontier role ARN anchor: %#v", db.Queries[2].Args[1])
	}
	if got := db.Queries[1].Args[8]; got != "k8s-scope" {
		t.Fatalf("pass 1 seed scope arg = %#v, want k8s-scope", got)
	}
	if got := db.Queries[1].Args[9]; got != "k8s-gen" {
		t.Fatalf("pass 1 seed generation arg = %#v, want k8s-gen", got)
	}
	if got, want := len(db.Queries[1].Args), 11; got != want {
		t.Fatalf("pass 1 arg count = %d, want %d (no exclusion array)", got, want)
	}
	if got := db.Queries[1].Args[10]; got != pgshared.ListFactsByKindPageSize {
		t.Fatalf("pass 1 limit arg = %#v, want page size %d", got, pgshared.ListFactsByKindPageSize)
	}
}

// TestFactStoreLoadSecretsIAMTrustChainEvidenceNotTruncatedWhenLastPassAddsNoNewAnchors
// pins the #12614 Truncated semantics: Truncated is true only when the last
// allowed pass discovers anchors that were never queried. A last pass that
// still adds facts, but whose anchors were all already queried, expanded
// fully, so the load is not truncated.
func TestFactStoreLoadSecretsIAMTrustChainEvidenceNotTruncatedWhenLastPassAddsNoNewAnchors(t *testing.T) {
	t.Parallel()

	db := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			{Data: [][]any{
				secretsIAMTrustChainFactRow(
					"k8s-sa",
					"k8s-scope",
					"k8s-gen",
					factsidentity.KubernetesServiceAccountFactKind,
					`{"service_account_join_key":"sha256:service-account"}`,
				),
			}},
			{Data: [][]any{
				secretsIAMTrustChainFactRow(
					"k8s-irsa",
					"k8s-scope",
					"k8s-gen",
					factsidentity.EKSIRSAAnnotationFactKind,
					`{"service_account_join_key":"sha256:service-account","role_arn":"arn:aws:iam::123456789012:role/payments-api"}`,
				),
			}},
			{Data: [][]any{
				secretsIAMTrustChainFactRow(
					"vault-role",
					"vault-scope",
					"vault-gen",
					factsidentity.VaultAuthRoleFactKind,
					`{"role_join_key":"sha256:vault-role","bound_service_account_join_keys":["sha256:service-account"],"token_policy_join_keys":["sha256:vault-policy"]}`,
				),
			}},
			{Data: [][]any{
				secretsIAMTrustChainFactRow(
					"vault-policy",
					"vault-scope",
					"vault-gen",
					factsidentity.VaultACLPolicyFactKind,
					`{"policy_join_key":"sha256:vault-policy","rules":[{"path_fingerprint":"sha256:kv-path"}]}`,
				),
			}},
			{Data: [][]any{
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
	store := newTestEvidenceLoader(db)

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
	if got, want := len(db.Queries), secretsIAMTrustChainMaxExpansionPasses+1; got != want {
		t.Fatalf("QueryContext calls = %d, want %d", got, want)
	}
}

// TestSecretsIAMTrustChainExpansionKindsMatchConsumers ties the derived
// expansion list to its real consumers (#12614): the trust-chain build
// (whose switch is probed against its exported list inside secretsiam by
// TestSecretsIAMTrustChainBuildFactKindsMatchBuildSwitch) and the anchor
// extractor, probed here per kind. An empty payload fails every anchor
// decoder, so a decode error — or a harvested anchor — proves addEnvelope
// dispatched on the kind; an ignored kind returns nil with no anchors.
// The expansion list must equal build kinds union anchor-consumed kinds,
// and the anchor-only list must equal anchor-consumed minus build kinds,
// so adding a case to either switch without updating its list fails here
// instead of silently degrading cross-scope chains to partial.
func TestSecretsIAMTrustChainExpansionKindsMatchConsumers(t *testing.T) {
	t.Parallel()

	var anchorConsumed []string
	for _, kind := range factsidentity.SecretsIAMFactKinds() {
		version, _ := factsidentity.SecretsIAMSchemaVersion(kind)
		anchors := emptySecretsIAMTrustChainAnchors()
		err := anchors.addEnvelope(facts.Envelope{
			FactID:        "probe-" + kind,
			FactKind:      kind,
			SchemaVersion: version,
			Payload:       map[string]any{},
		})
		if err != nil || anchors.hasAny() {
			anchorConsumed = append(anchorConsumed, kind)
		}
	}
	slices.Sort(anchorConsumed)

	buildKinds := secretsiam.SecretsIAMTrustChainBuildFactKinds()
	if got := unionSortedFactKinds(buildKinds, anchorConsumed); !slices.Equal(got, secretsIAMTrustChainExpansionFactKinds) {
		t.Fatalf("build union anchor-consumed = %v, want expansion kinds %v", got, secretsIAMTrustChainExpansionFactKinds)
	}
	var anchorOnly []string
	for _, kind := range anchorConsumed {
		if !slices.Contains(buildKinds, kind) {
			anchorOnly = append(anchorOnly, kind)
		}
	}
	wantAnchorOnly := slices.Clone(secretsIAMTrustChainAnchorOnlyFactKinds)
	slices.Sort(wantAnchorOnly)
	if !slices.Equal(anchorOnly, wantAnchorOnly) {
		t.Fatalf("anchor-consumed minus build = %v, want anchor-only kinds %v", anchorOnly, wantAnchorOnly)
	}
}

// TestFactStoreLoadSecretsIAMTrustChainEvidenceCursorPageArgs proves the
// cursor statement wiring hermetically (#12614): a full first expansion
// page forces the cursor query, whose $10/$11 args must be the last row
// of the previous page (observed_at, fact_id) with $12 the page size.
// The 500 returned rows share the seed's service-account anchor, so the
// frontier empties after one pass and no further pass runs.
func TestFactStoreLoadSecretsIAMTrustChainEvidenceCursorPageArgs(t *testing.T) {
	t.Parallel()

	fullPage := make([][]any, 0, pgshared.ListFactsByKindPageSize)
	for i := range pgshared.ListFactsByKindPageSize {
		fullPage = append(fullPage, secretsIAMTrustChainFactRow(
			fmt.Sprintf("expansion-%04d", i),
			"other-scope",
			"other-gen",
			factsidentity.KubernetesServiceAccountFactKind,
			`{"service_account_join_key":"sha256:service-account"}`,
		))
	}
	// The last row gets a later observed_at than the rest, so $10 must come
	// from the last row, not the first.
	lastObservedAt := time.Date(2026, time.June, 2, 12, 0, 1, 0, time.UTC)
	for col, value := range fullPage[len(fullPage)-1] {
		if _, ok := value.(time.Time); ok {
			fullPage[len(fullPage)-1][col] = lastObservedAt
		}
	}
	db := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			{Data: [][]any{
				secretsIAMTrustChainFactRow(
					"k8s-sa",
					"k8s-scope",
					"k8s-gen",
					factsidentity.KubernetesServiceAccountFactKind,
					`{"service_account_join_key":"sha256:service-account"}`,
				),
			}},
			{Data: fullPage},
			{Data: nil},
		},
	}
	store := newTestEvidenceLoader(db)

	envelopes, _, err := store.LoadSecretsIAMTrustChainEvidence(context.Background(), reducercontract.Intent{
		ScopeID:      "k8s-scope",
		GenerationID: "k8s-gen",
		Domain:       reducer.DomainSecretsIAMTrustChain,
	})
	if err != nil {
		t.Fatalf("LoadSecretsIAMTrustChainEvidence() error = %v, want nil", err)
	}
	if got, want := len(envelopes), pgshared.ListFactsByKindPageSize+1; got != want {
		t.Fatalf("len(envelopes) = %d, want %d", got, want)
	}
	if got, want := len(db.Queries), 3; got != want {
		t.Fatalf("QueryContext calls = %d, want %d (seed, first page, cursor page)", got, want)
	}
	firstPage := db.Queries[1]
	if firstPage.Query != listActiveSecretsIAMTrustChainFactsQuery {
		t.Fatalf("page 1 query is not the first-page statement:\n%s", firstPage.Query)
	}
	cursor := db.Queries[2]
	if cursor.Query != listActiveSecretsIAMTrustChainFactsCursorQuery {
		t.Fatalf("page 2 query is not the cursor statement:\n%s", cursor.Query)
	}
	if got, want := len(cursor.Args), 13; got != want {
		t.Fatalf("cursor arg count = %d, want %d", got, want)
	}
	wantObservedAt := lastObservedAt
	wantFactID := fmt.Sprintf("expansion-%04d", pgshared.ListFactsByKindPageSize-1)
	if got, ok := cursor.Args[10].(time.Time); !ok || !got.Equal(wantObservedAt) {
		t.Fatalf("cursor $11 observed_at = %#v, want %v (last row of first page)", cursor.Args[10], wantObservedAt)
	}
	if got := cursor.Args[11]; got != wantFactID {
		t.Fatalf("cursor $12 fact_id = %#v, want %q (last row of first page)", got, wantFactID)
	}
	if got := cursor.Args[12]; got != pgshared.ListFactsByKindPageSize {
		t.Fatalf("cursor $13 limit = %#v, want page size %d", got, pgshared.ListFactsByKindPageSize)
	}
	if got := cursor.Args[8]; got != "k8s-scope" {
		t.Fatalf("cursor seed scope arg = %#v, want k8s-scope", got)
	}
	if got := cursor.Args[9]; got != "k8s-gen" {
		t.Fatalf("cursor seed generation arg = %#v, want k8s-gen", got)
	}
}

// extractFactKindAnyList returns the sorted quoted literals in the first
// fact_kind = ANY (ARRAY[...]) list of sql, failing when absent. The v1
// baseline's pg_dump-normalized index predicate uses the ANY form where
// the retired migration 495 used IN (...).
func extractFactKindAnyList(t *testing.T, sql string) []string {
	t.Helper()
	start := strings.Index(sql, "fact_kind = ANY (ARRAY[")
	if start < 0 {
		t.Fatalf("no fact_kind ANY list in:\n%s", sql)
	}
	rest := sql[start+len("fact_kind = ANY (ARRAY["):]
	end := strings.Index(rest, "])")
	if end < 0 {
		t.Fatalf("unterminated fact_kind ANY list in:\n%s", sql)
	}
	var kinds []string
	for _, part := range strings.Split(rest[:end], "'") {
		part = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(part), ","))
		part = strings.TrimPrefix(part, "::text")
		if part != "" && !strings.HasPrefix(part, "::") {
			kinds = append(kinds, part)
		}
	}
	slices.Sort(kinds)
	return kinds
}

// TestSecretsIAMTrustChainKindListsMatchExactly pins bidirectional set
// equality between secretsIAMTrustChainExpansionFactKinds and each literal
// fact_kind list (query, bootstrap DDL, and the 001 baseline index), so
// drift in either direction fails (#12614). Restored after the Wave 2A
// squash retired migration 495; the baseline predicate is pg_dump
// normalized (ANY (ARRAY[...]) form, lowercase is_tombstone = false).
func TestSecretsIAMTrustChainKindListsMatchExactly(t *testing.T) {
	t.Parallel()

	want := slices.Clone(secretsIAMTrustChainExpansionFactKinds)
	slices.Sort(want)
	var baselineSQL string
	for _, def := range postgres.BootstrapDefinitions() {
		if strings.HasSuffix(def.Path, "001_baseline.sql") {
			baselineSQL = def.SQL
		}
	}
	if baselineSQL == "" {
		t.Fatal("001 baseline missing from postgres.BootstrapDefinitions()")
	}
	start := strings.Index(baselineSQL, "CREATE INDEX IF NOT EXISTS "+postgres.SecretsIAMTrustChainExpansionIndexName+" ON ")
	if start < 0 {
		t.Fatalf("baseline missing %s index", postgres.SecretsIAMTrustChainExpansionIndexName)
	}
	baselineStmt := baselineSQL[start:]
	if end := strings.Index(baselineStmt, ";\n"); end >= 0 {
		baselineStmt = baselineStmt[:end]
	}
	for name, sql := range map[string]string{
		"expansion query": secretsIAMTrustChainExpansionSelect,
		"bootstrap DDL":   postgres.SecretsIAMTrustChainFactRecordReadIndexesSQL,
	} {
		stripped := stripSQLComments(sql)
		if got := extractFactKindINList(t, stripped); !slices.Equal(got, want) {
			t.Fatalf("%s kind list = %v, want %v", name, got, want)
		}
		if !strings.Contains(stripped, "is_tombstone = FALSE") {
			t.Fatalf("%s missing is_tombstone predicate:\n%s", name, sql)
		}
	}
	stripped := stripSQLComments(baselineStmt)
	if got := extractFactKindAnyList(t, stripped); !slices.Equal(got, want) {
		t.Fatalf("baseline index kind list = %v, want %v", got, want)
	}
	if !strings.Contains(stripped, "is_tombstone = false") {
		t.Fatalf("baseline index missing is_tombstone predicate:\n%s", baselineStmt)
	}
	// Negative case: dropping one kind from a copy must break equality.
	mutated := strings.Replace(baselineStmt, "'vault_kv_metadata'::text, ", "", 1)
	if mutated == baselineStmt {
		t.Fatal("negative-case mutation did not change baseline index text")
	}
	if got := extractFactKindAnyList(t, mutated); slices.Equal(got, want) {
		t.Fatalf("mutated kind list still equals want %v", want)
	}
	// Negative case: dropping the tombstone predicate from a copy must
	// break the stripped check.
	mutatedTombstone := strings.Replace(baselineStmt, " AND (is_tombstone = false)", "", 1)
	if mutatedTombstone == baselineStmt {
		t.Fatal("tombstone negative-case mutation did not change baseline index text")
	}
	if strings.Contains(stripSQLComments(mutatedTombstone), "is_tombstone = false") {
		t.Fatalf("mutated baseline index still carries is_tombstone predicate after stripping:\n%s", mutatedTombstone)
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
		if part = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(part), ",")); part != "" {
			kinds = append(kinds, part)
		}
	}
	slices.Sort(kinds)
	return kinds
}
