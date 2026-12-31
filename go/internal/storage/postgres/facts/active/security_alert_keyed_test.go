// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package active

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	alertmatch "github.com/eshu-hq/eshu/go/internal/contract/pkg/identity/alert"
	"github.com/eshu-hq/eshu/go/internal/facts"
	factkeys "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/keys"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/fanout"
)

func withSupplyChainImpactSupportsCallMaxActiveRows(t *testing.T, max int) {
	t.Helper()
	old := fanout.SupplyChainImpactSupportsCallMaxActiveRows
	fanout.SupplyChainImpactSupportsCallMaxActiveRows = max
	t.Cleanup(func() { fanout.SupplyChainImpactSupportsCallMaxActiveRows = old })
}

// TestSecurityAlertReconciliationKindFilterMatchesQuery proves the Go kind
// filter and the SQL IN list name the same two kinds: a kind the query
// reads but the writer skips (or vice versa) is a wrong answer in one
// direction (#10875). The supply-chain impact finding kind is gone from both
// (#11198, #11200): the reconciliation loader reads those rows from the
// per-support table.
func TestSecurityAlertReconciliationKindFilterMatchesQuery(t *testing.T) {
	t.Parallel()

	for _, kind := range SecurityAlertReconciliationFactKinds {
		if !strings.Contains(ListActiveSecurityAlertReconciliationFactsQuery, "'"+kind+"'") {
			t.Errorf("legacy query lacks kind %q named by the writer filter", kind)
		}
		if !strings.Contains(ListActiveSecurityAlertReconciliationFactsKeyedQuery, "'"+kind+"'") {
			t.Errorf("keyed query lacks kind %q named by the writer filter", kind)
		}
	}
	for _, kind := range []string{
		"security_alert.repository_alert",
		"reducer_package_consumption_correlation",
	} {
		if !slices.Contains(SecurityAlertReconciliationFactKinds, kind) {
			t.Errorf("writer filter lacks kind %q read by the query", kind)
		}
	}
	if got := len(SecurityAlertReconciliationFactKinds); got != 2 {
		t.Errorf("writer filter names %d kinds, want 2", got)
	}
}

// TestSecurityAlertReconciliationPathsReadNoFindingFacts is the #11198 and
// #11200 census: none of the facts-side statements of the reconciliation path
// names the supply-chain impact finding kind, so the path keeps working once
// those facts are no longer written.
func TestSecurityAlertReconciliationPathsReadNoFindingFacts(t *testing.T) {
	t.Parallel()

	// The fact statements read facts only: the impact findings come from the
	// supports statement, drained on its own cursor. The legacy statement
	// must not merge a second stream (no UNION ALL); the keyed statement
	// merges only its own four sidecar arms with UNION ALL (#13034) and
	// still must never read the supports table.
	if strings.Contains(ListActiveSecurityAlertReconciliationFactsQuery, "reducer_supply_chain_impact_finding") {
		t.Errorf("legacy fact statement names reducer_supply_chain_impact_finding")
	}
	if strings.Contains(ListActiveSecurityAlertReconciliationFactsQuery, "supply_chain_impact_finding_supports") || strings.Contains(ListActiveSecurityAlertReconciliationFactsQuery, "UNION ALL") {
		t.Errorf("legacy fact statement reads the supports table or merges a second stream; the streams drain separately")
	}
	if strings.Contains(ListActiveSecurityAlertReconciliationFactsKeyedQuery, "reducer_supply_chain_impact_finding") {
		t.Errorf("keyed fact statement names reducer_supply_chain_impact_finding")
	}
	if strings.Contains(ListActiveSecurityAlertReconciliationFactsKeyedQuery, "supply_chain_impact_finding_supports") {
		t.Errorf("keyed fact statement reads the supports table; the streams drain separately")
	}
}

// TestSecurityAlertReconciliationKeyedQueryUsesUnionAllWithDistinctDedup pins
// #13034: candidate_keys merges its four arms with UNION ALL (no dedup hash
// over hot churn rows) while active_candidates deduplicates with SELECT
// DISTINCT, and no LIMIT is pushed into active_candidates before the outer
// fact_records kind/tombstone filters can drop rows.
func TestSecurityAlertReconciliationKeyedQueryUsesUnionAllWithDistinctDedup(t *testing.T) {
	t.Parallel()

	query := ListActiveSecurityAlertReconciliationFactsKeyedQuery
	if got := strings.Count(query, "UNION ALL"); got != 3 {
		t.Errorf("UNION ALL count = %d, want 3 (four sidecar arms merged without dedup)", got)
	}
	if strings.Contains(query, "UNION\n") {
		t.Errorf("keyed query still uses bare UNION dedup in candidate_keys")
	}
	if !strings.Contains(query, "active_candidates AS MATERIALIZED (") || !strings.Contains(query, "SELECT DISTINCT ck.fact_id, ck.scope_id, ck.generation_id") {
		t.Errorf("keyed query must keep the MATERIALIZED SELECT DISTINCT dedup in active_candidates:\n%s", query)
	}
	activeStart := strings.Index(query, "active_candidates AS MATERIALIZED")
	activeEnd := strings.Index(query[activeStart:], ")\nSELECT")
	if activeStart < 0 || activeEnd < 0 {
		t.Fatalf("cannot locate active_candidates body:\n%s", query)
	}
	if strings.Contains(query[activeStart:activeStart+activeEnd], "LIMIT") {
		t.Errorf("active_candidates must not carry a LIMIT before the outer fact_records filters")
	}
}

// TestSecurityAlertReconciliationKeyedQueryDomainFamilyDerived pins #13034:
// the outer fact.domain_family predicate is derived from
// facts.DomainFamilyForFactKind for the two read kinds, not hardcoded
// unchecked, so a remapping of either kind fails here instead of silently
// pruning the wrong partition leaf.
func TestSecurityAlertReconciliationKeyedQueryDomainFamilyDerived(t *testing.T) {
	t.Parallel()

	families, err := securityAlertReconciliationDomainFamilies()
	if err != nil {
		t.Fatalf("securityAlertReconciliationDomainFamilies() error = %v", err)
	}
	want := map[string]bool{}
	for _, kind := range SecurityAlertReconciliationFactKinds {
		family, err := facts.DomainFamilyForFactKind(kind)
		if err != nil {
			t.Fatalf("DomainFamilyForFactKind(%q) error = %v", kind, err)
		}
		want[family] = true
	}
	if len(families) != len(want) {
		t.Fatalf("derived families = %v, want distinct families %v", families, want)
	}
	for _, family := range families {
		if !want[family] {
			t.Errorf("derived family %q is not a read kind's family %v", family, want)
		}
		if !strings.Contains(ListActiveSecurityAlertReconciliationFactsKeyedQuery, "fact.domain_family IN") ||
			!strings.Contains(ListActiveSecurityAlertReconciliationFactsKeyedQuery, "'"+family+"'") {
			t.Errorf("keyed query lacks fact.domain_family predicate for derived family %q:\n%s", family, ListActiveSecurityAlertReconciliationFactsKeyedQuery)
		}
	}
}

func TestKeyedSecurityAlertReconciliationDrainStatsKeysCountsFilterArrays(t *testing.T) {
	t.Parallel()

	filter := alertmatch.SecurityAlertReconciliationFactFilter{
		PackageIDs: []string{"pkg-a", "pkg-b"},
		CVEIDs:     []string{"CVE-1", "CVE-2", "CVE-3"},
		GHSAIDs:    []string{"GHSA-1", "GHSA-2", "GHSA-3", "GHSA-4", "GHSA-5"},
	}
	db := &fake.ExecQueryer{QueryResponses: []fake.Rows{
		{Data: [][]any{reconciliationFactRow("fact-1", "security_alert.repository_alert", `{"repository_id":"acme/app"}`)}},
	}}
	tracker := &fanout.SupplyChainImpactSupportsCallTracker{Max: 10}
	loaded, drainStats, err := drainActiveSecurityAlertReconciliationFacts(context.Background(), Env{DB: db}, filter, tracker, "test")
	if err != nil || len(loaded) != 1 {
		t.Fatalf("drain = (len=%d, err=%v), want one loaded fact and nil error", len(loaded), err)
	}
	if drainStats.Keys != 10 {
		t.Fatalf("drainStats.Keys = %d, want 10 (2 packages + 3 CVEs + 5 GHSAs)", drainStats.Keys)
	}
}

// TestListActiveSecurityAlertReconciliationFactsKeyedQueryDrivesFromKeys
// proves the keyed reader drives from security_alert_reconciliation_keys via
// four UNION arms over security_alert_reconciliation_keys_lookup_idx and
// deduplicates active candidates in a MATERIALIZED CTE before probing
// fact_records by primary key (#10875, #12901). It must never fall back to
// OR-ed correlated EXISTS SubPlans or a bare key-table JOIN that would
// duplicate rows and corrupt ORDER BY fact_id cursor paging.
func TestListActiveSecurityAlertReconciliationFactsKeyedQueryDrivesFromKeys(t *testing.T) {
	t.Parallel()

	upper := strings.ToUpper(ListActiveSecurityAlertReconciliationFactsKeyedQuery)
	if strings.Contains(upper, "OR EXISTS (") || strings.Contains(upper, "EXISTS (") {
		t.Fatal("keyed query must drive from security_alert_reconciliation_keys, not correlated EXISTS SubPlans")
	}
	if strings.Contains(upper, "JOIN SECURITY_ALERT_RECONCILIATION_KEYS") {
		t.Fatal("keyed query must not bare-join the key table; deduplicate candidates first so cursor paging stays exact")
	}
	if strings.Contains(upper, "ORDER BY CK.FACT_ID") {
		t.Fatal("keyed query must not sort inside active_candidates without LIMIT; the outer query orders by fact.fact_id ASC")
	}
	for _, clause := range []string{
		"WITH candidate_keys AS (",
		"WHERE keys.key_kind = 'repository' AND keys.key_value = ANY($1::text[])",
		"WHERE keys.key_kind = 'package' AND keys.key_value = ANY($2::text[])",
		"WHERE keys.key_kind = 'cve' AND keys.key_value = ANY($3::text[])",
		"WHERE keys.key_kind = 'advisory' AND keys.key_value = ANY($4::text[])",
		"active_candidates AS MATERIALIZED (",
		"SELECT DISTINCT ck.fact_id, ck.scope_id, ck.generation_id",
		"($5 = '' OR ck.fact_id > $5)",
		"ORDER BY fact.fact_id ASC",
		"LIMIT $6",
	} {
		if !strings.Contains(ListActiveSecurityAlertReconciliationFactsKeyedQuery, clause) {
			t.Errorf("keyed query lacks required clause %q", clause)
		}
	}
	rewritten, err := ProtectedImpactStaticFactSQL(true, ListActiveSecurityAlertReconciliationFactsKeyedQuery)
	if err != nil {
		t.Fatalf("ProtectedImpactStaticFactSQL(keyed query) error = %v", err)
	}
	if !strings.Contains(rewritten, "WHERE fact.scope_id NOT LIKE 'image://derived/%'") {
		t.Fatalf("ProtectedImpactStaticFactSQL(keyed query) omitted derived-scope fence:\n%s", rewritten)
	}
}

// keyedFactQueries returns the recorded keyed fact queries.
func keyedFactQueries(database *fake.ExecQueryer) []fake.QueryCall {
	var out []fake.QueryCall
	for _, q := range database.Queries {
		if q.Query == ListActiveSecurityAlertReconciliationFactsKeyedQuery {
			out = append(out, q)
		}
	}
	return out
}

// TestKeyedSecurityAlertReconciliationDrainIsSinglePass pins #13034: the
// keyed reader runs one statement capped at remaining+1 (the +1 is the
// truncation probe) instead of re-running candidate_keys per 500-row page,
// while tracker accounting and fail-fast truncation stay verbatim.
// Uses >= pgshared.ListFactsByKindPageSize (500) rows so deleting `if keyed { return }`
// would loop a second page and fail this test.
func TestKeyedSecurityAlertReconciliationDrainIsSinglePass(t *testing.T) {
	for _, tc := range []struct {
		name      string
		maxActive int
		rows      int
	}{
		{name: "full_page_under_budget", maxActive: pgshared.ListFactsByKindPageSize + 5, rows: pgshared.ListFactsByKindPageSize},
		{name: "exact_cap_full_page", maxActive: pgshared.ListFactsByKindPageSize, rows: pgshared.ListFactsByKindPageSize},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withSupplyChainImpactSupportsCallMaxActiveRows(t, tc.maxActive)

			page := make([][]any, 0, tc.rows)
			for i := range tc.rows {
				page = append(page, reconciliationFactRow(
					fmt.Sprintf("fact-%04d", i),
					"security_alert.repository_alert",
					`{"repository_id":"acme/app"}`,
				))
			}
			database := &fake.ExecQueryer{QueryResponses: []fake.Rows{
				{Data: page},
				{}, // supports drain: empty, short page ends it
			}}
			got, err := ListActiveSecurityAlertReconciliationFacts(context.Background(), Env{DB: database},
				alertmatch.SecurityAlertReconciliationFactFilter{RepositoryIDs: []string{"acme/app"}})
			if err != nil {
				t.Fatalf("ListActiveSecurityAlertReconciliationFacts() error = %v, want nil", err)
			}
			if len(got) != tc.rows {
				t.Fatalf("loaded = %d envelopes, want %d", len(got), tc.rows)
			}
			queries := keyedFactQueries(database)
			if len(queries) != 1 {
				t.Fatalf("keyed queries = %d, want exactly 1 single-pass statement", len(queries))
			}
			if limit := queries[0].Args[len(queries[0].Args)-1]; limit != tc.maxActive+1 {
				t.Fatalf("keyed LIMIT arg = %v, want %d (remaining %d + 1 truncation probe)", limit, tc.maxActive+1, tc.maxActive)
			}
		})
	}
}

func TestSecurityAlertReconciliationKeyedLimitClampsSpentBudget(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name      string
		max       int
		delivered int
		want      int
	}{
		{name: "remaining_positive", max: 10, delivered: 3, want: 8},
		{name: "remaining_zero", max: 10, delivered: 10, want: 1},
		{name: "remaining_negative", max: 10, delivered: 14, want: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tracker := &fanout.SupplyChainImpactSupportsCallTracker{Max: tc.max, Delivered: tc.delivered}
			if got := securityAlertReconciliationKeyedLimit(tracker); got != tc.want {
				t.Fatalf("securityAlertReconciliationKeyedLimit(%d, %d) = %d, want %d", tc.max, tc.delivered, got, tc.want)
			}
		})
	}
}

// TestKeyedSecurityAlertReconciliationDrainTruncatesAtRemainingPlusOne pins
// the fail-fast half of #13034: a single-pass page of remaining+1 rows cuts
// to the budget, reports the last delivered fact id as the resume cursor,
// and serves nothing.
func TestKeyedSecurityAlertReconciliationDrainTruncatesAtRemainingPlusOne(t *testing.T) {
	withSupplyChainImpactSupportsCallMaxActiveRows(t, 2)

	database := &fake.ExecQueryer{QueryResponses: []fake.Rows{
		{Data: [][]any{
			reconciliationFactRow("fact-a", "security_alert.repository_alert", `{"repository_id":"acme/app"}`),
			reconciliationFactRow("fact-b", "security_alert.repository_alert", `{"repository_id":"acme/app"}`),
			reconciliationFactRow("fact-c", "security_alert.repository_alert", `{"repository_id":"acme/app"}`),
		}},
	}}
	got, err := ListActiveSecurityAlertReconciliationFacts(context.Background(), Env{DB: database},
		alertmatch.SecurityAlertReconciliationFactFilter{RepositoryIDs: []string{"acme/app"}})
	var truncated *fanout.SupplyChainImpactSupportsDrainTruncatedError
	if !errors.As(err, &truncated) {
		t.Fatalf("error = %v, want *fanout.SupplyChainImpactSupportsDrainTruncatedError", err)
	}
	if got != nil {
		t.Fatalf("loaded = %d, want nil on truncation", len(got))
	}
	if truncated.ResumeCursorFactID != "fact-b" {
		t.Fatalf("resume cursor = %q, want fact-b (last delivered id)", truncated.ResumeCursorFactID)
	}
	if truncated.Stats.ActiveRows != 2 {
		t.Fatalf("activeRows = %d, want 2", truncated.Stats.ActiveRows)
	}
	queries := keyedFactQueries(database)
	if len(queries) != 1 {
		t.Fatalf("keyed queries = %d, want exactly 1", len(queries))
	}
	if limit := queries[0].Args[len(queries[0].Args)-1]; limit != 3 {
		t.Fatalf("keyed LIMIT arg = %v, want 3 (remaining 2 + 1)", limit)
	}
	for _, q := range database.Queries {
		if strings.Contains(q.Query, "supply_chain_impact_finding_supports AS s") {
			t.Fatalf("supports statement ran after the fact stream truncated; the call must fail fast")
		}
	}
}

func TestSecurityAlertReconciliationDomainFamiliesForKindsDedupAndError(t *testing.T) {
	t.Parallel()

	dedup, err := securityAlertReconciliationDomainFamiliesForKinds([]string{
		"security_alert.repository_alert",
		"vulnerability.cve",
		"reducer_package_consumption_correlation",
	})
	if err != nil {
		t.Fatalf("dedup error = %v, want nil", err)
	}
	if !slices.Equal(dedup, []string{"reducer_derived", "supply_chain"}) {
		t.Fatalf("dedup = %v, want [reducer_derived supply_chain]", dedup)
	}
	if _, err := securityAlertReconciliationDomainFamiliesForKinds([]string{"no.such.kind"}); err == nil || errors.Unwrap(err) == nil {
		t.Fatalf("unknown kind error = %v, want wrapped unknown-kind error", err)
	}
}

func TestListActiveSecurityAlertReconciliationFactsPageKeyedErrorsAndDrainStats(t *testing.T) {
	t.Parallel()

	filter := alertmatch.SecurityAlertReconciliationFactFilter{RepositoryIDs: []string{"acme/app"}}
	sentinel := errors.New("boom")

	t.Run("query error wraps sentinel", func(t *testing.T) {
		t.Parallel()
		db := &fake.ExecQueryer{QueryResponses: []fake.Rows{
			{FailWith: sentinel},
		}}
		_, err := listActiveSecurityAlertReconciliationFactsPageKeyed(context.Background(), Env{DB: db}, filter, "", 10)
		if !errors.Is(err, sentinel) {
			t.Fatalf("query error = %v, want wrapped %v", err, sentinel)
		}
	})

	t.Run("scan error wraps scan err", func(t *testing.T) {
		t.Parallel()
		db := &fake.ExecQueryer{QueryResponses: []fake.Rows{
			{Data: [][]any{{123}}}, // wrong type for fact_id string
		}}
		_, err := listActiveSecurityAlertReconciliationFactsPageKeyed(context.Background(), Env{DB: db}, filter, "", 10)
		if err == nil || errors.Unwrap(err) == nil {
			t.Fatalf("scan error = %v, want wrapped scan err", err)
		}
	})

	t.Run("rows.Err wraps sentinel", func(t *testing.T) {
		t.Parallel()
		db := &fake.ExecQueryer{QueryResponses: []fake.Rows{
			{IterErr: sentinel},
		}}
		_, err := listActiveSecurityAlertReconciliationFactsPageKeyed(context.Background(), Env{DB: db}, filter, "", 10)
		if !errors.Is(err, sentinel) {
			t.Fatalf("rows.Err = %v, want wrapped %v", err, sentinel)
		}
	})

	t.Run("keyed drain returns failed=false and truncated=false", func(t *testing.T) {
		t.Parallel()
		db := &fake.ExecQueryer{QueryResponses: []fake.Rows{
			{Data: [][]any{reconciliationFactRow("fact-1", "security_alert.repository_alert", `{"repository_id":"acme/app"}`)}},
		}}
		tracker := &fanout.SupplyChainImpactSupportsCallTracker{Max: 10}
		loaded, drainStats, err := drainActiveSecurityAlertReconciliationFacts(context.Background(), Env{DB: db}, filter, tracker, "test")
		if err != nil || len(loaded) != 1 || drainStats.Failed || drainStats.Truncated {
			t.Fatalf("drain = (len=%d, stats=%+v, err=%v), want len=1 failed=false truncated=false err=nil", len(loaded), drainStats, err)
		}
	})

	t.Run("keyed drain query error returns failed=true and truncated=false", func(t *testing.T) {
		t.Parallel()
		db := &fake.ExecQueryer{QueryResponses: []fake.Rows{
			{FailWith: sentinel},
		}}
		tracker := &fanout.SupplyChainImpactSupportsCallTracker{Max: 10}
		_, drainStats, err := drainActiveSecurityAlertReconciliationFacts(context.Background(), Env{DB: db}, filter, tracker, "test")
		if !errors.Is(err, sentinel) || !drainStats.Failed || drainStats.Truncated {
			t.Fatalf("drain error = (stats=%+v, err=%v), want failed=true truncated=false wrapped %v", drainStats, err, sentinel)
		}
	})

	t.Run("keyed drain truncation returns failed=false and truncated=true", func(t *testing.T) {
		t.Parallel()
		db := &fake.ExecQueryer{QueryResponses: []fake.Rows{
			{Data: [][]any{
				reconciliationFactRow("fact-1", "security_alert.repository_alert", `{"repository_id":"acme/app"}`),
				reconciliationFactRow("fact-2", "security_alert.repository_alert", `{"repository_id":"acme/app"}`),
			}},
		}}
		tracker := &fanout.SupplyChainImpactSupportsCallTracker{Max: 1}
		_, drainStats, err := drainActiveSecurityAlertReconciliationFacts(context.Background(), Env{DB: db}, filter, tracker, "test")
		var truncErr *fanout.SupplyChainImpactSupportsDrainTruncatedError
		if !errors.As(err, &truncErr) || drainStats.Failed || !drainStats.Truncated || truncErr.Stats.Failed || !truncErr.Stats.Truncated {
			t.Fatalf("drain truncation = (stats=%+v, err=%v), want truncated error with failed=false truncated=true", drainStats, err)
		}
	})
}

// TestListActiveSecurityAlertReconciliationFactsSupportsBudgetTruncationWraps
// pins the supports-phase call-budget cut: the truncation error stays
// unwrappable (%w) through the loader's wrap so handlers can errors.As it.
func TestListActiveSecurityAlertReconciliationFactsSupportsBudgetTruncationWraps(t *testing.T) {
	withSupplyChainImpactSupportsCallMaxActiveRows(t, 1)

	database := &fake.ExecQueryer{QueryResponses: []fake.Rows{
		{Data: [][]any{
			reconciliationFactRow("fact-a", "security_alert.repository_alert", `{"repository_id":"acme/app"}`),
		}},
		{Data: [][]any{
			supportsPageRowForTest("fact-c", true, `{"repository_id":"acme/app","package_id":"pkg:npm/x","cve_id":"CVE-1"}`),
		}},
	}}
	_, err := ListActiveSecurityAlertReconciliationFacts(context.Background(), Env{DB: database},
		alertmatch.SecurityAlertReconciliationFactFilter{RepositoryIDs: []string{"acme/app"}})
	var truncated *fanout.SupplyChainImpactSupportsDrainTruncatedError
	if !errors.As(err, &truncated) {
		t.Fatalf("error = %v, want unwrappable *fanout.SupplyChainImpactSupportsDrainTruncatedError", err)
	}
	if truncated.ResumeCursorFactID != "fact-a" {
		t.Fatalf("resume cursor = %q, want fact-a (last delivered fact-stream row)", truncated.ResumeCursorFactID)
	}
}

func TestSecurityAlertReconciliationFactKindsMatchesFactKeys(t *testing.T) {
	t.Parallel()

	if !slices.Equal(SecurityAlertReconciliationFactKinds, factkeys.SecurityAlertReconciliationFactKinds) {
		t.Fatalf("SecurityAlertReconciliationFactKinds = %v, want %v", SecurityAlertReconciliationFactKinds, factkeys.SecurityAlertReconciliationFactKinds)
	}
}
