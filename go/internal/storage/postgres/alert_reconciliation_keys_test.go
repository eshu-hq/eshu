// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/securityalert"
)

// TestSecurityAlertReconciliationKeyRowsMapsAllSixArms proves every legacy
// six-arm predicate value lands in the sidecar verbatim: repository_id,
// package_id, each cve_ids element plus the scalar cve_id in one 'cve'
// space, each ghsa_ids element plus the scalar advisory_id in one
// 'advisory' space (#10875).
func TestSecurityAlertReconciliationKeyRowsMapsAllSixArms(t *testing.T) {
	t.Parallel()

	rows := securityAlertReconciliationKeyRows([]facts.Envelope{{
		FactID:       "fact-1",
		ScopeID:      "scope",
		GenerationID: "gen",
		FactKind:     "security_alert.repository_alert",
		Payload: map[string]any{
			"repository_id": "  acme/app  ",
			"package_id":    "pkg:npm/left-pad",
			"cve_ids":       []any{"CVE-2024-0001", "CVE-2024-0002"},
			"cve_id":        "CVE-2024-0003",
			"ghsa_ids":      []any{"GHSA-aaaa-bbbb-cccc"},
			"advisory_id":   "GHSA-dddd-eeee-ffff",
		},
	}})
	got := make(map[string]map[string]bool)
	for _, row := range rows {
		if got[row.KeyKind] == nil {
			got[row.KeyKind] = make(map[string]bool)
		}
		got[row.KeyKind][row.KeyValue] = true
	}
	for kind, want := range map[string][]string{
		"repository": {"  acme/app  "},
		"package":    {"pkg:npm/left-pad"},
		"cve":        {"CVE-2024-0001", "CVE-2024-0002", "CVE-2024-0003"},
		"advisory":   {"GHSA-aaaa-bbbb-cccc", "GHSA-dddd-eeee-ffff"},
	} {
		for _, value := range want {
			if !got[kind][value] {
				t.Errorf("missing (%s, %q) in %v", kind, value, rows)
			}
		}
	}
	if len(rows) != 7 {
		t.Fatalf("len(rows) = %d, want 7", len(rows))
	}
}

// TestSecurityAlertReconciliationKeyRowsMirrorExistsSemantics proves the
// extraction mirrors ?| exactly: array string elements become values,
// object keys become values, and any other array/object shape yields nothing
// (#10875). Scalar arms instead coerce numbers and bools the way ->>
// renders them, so the numeric cve_id below lands as its text form.
func TestSecurityAlertReconciliationKeyRowsMirrorExistsSemantics(t *testing.T) {
	t.Parallel()

	rows := securityAlertReconciliationKeyRows([]facts.Envelope{{
		FactID:       "fact-1",
		ScopeID:      "scope",
		GenerationID: "gen",
		FactKind:     "reducer_package_consumption_correlation",
		Payload: map[string]any{
			"cve_ids":    map[string]any{"CVE-2024-0001": map[string]any{}, "other": 1},
			"ghsa_ids":   []any{"GHSA-1", 42, nil, map[string]any{}},
			"cve_id":     42,
			"package_id": []any{"not-a-string"},
		},
	}})
	got := make(map[string]bool)
	for _, row := range rows {
		got[row.KeyKind+"\x00"+row.KeyValue] = true
	}
	for _, want := range []string{"cve\x00CVE-2024-0001", "cve\x00other", "cve\x0042", "advisory\x00GHSA-1"} {
		if !got[want] {
			t.Errorf("missing %q in %v", want, rows)
		}
	}
	if len(rows) != 4 {
		t.Fatalf("len(rows) = %d, want 4 (only array/object shapes yield nothing)", len(rows))
	}
}

// TestSecurityAlertReconciliationKeyRowsCoerceScalarIDsLikeArrowArrow proves
// the scalar arms coerce JSON scalars the way the legacy query's payload->>
// renders them: numbers and bools become their text form instead of
// vanishing, while null, missing, and compound values still yield nothing
// (issue #10875). The sibling relationshipReferencePayloadText sets the
// contract (fmt.Sprint); this writer matches it.
//
// Boundary pinned here, not hidden: float64 cannot preserve a scaled lexeme
// (12345.0 decodes to 12345 and renders "12345" while ->> renders
// "12345.0") nor >2^53 precision (9007199254740993 rounds before either
// side renders). A corpus census over the QA environment (88M facts, every
// id field of all 7.7M security-kind facts 100% strings) shows these shapes
// do not occur in practice, so keyed/legacy exactness holds on real data;
// the coercion below is defense-in-depth for off-path payloads.
func TestSecurityAlertReconciliationKeyRowsCoerceScalarIDsLikeArrowArrow(t *testing.T) {
	t.Parallel()

	rows := securityAlertReconciliationKeyRows([]facts.Envelope{{
		FactID:       "fact-1",
		ScopeID:      "scope",
		GenerationID: "gen",
		FactKind:     "security_alert.repository_alert",
		Payload: map[string]any{
			"repository_id": float64(12345),
			"package_id":    true,
			"cve_id":        "CVE-2024-0001",
			"advisory_id":   nil,
		},
	}, {
		FactID:       "fact-2",
		ScopeID:      "scope",
		GenerationID: "gen",
		FactKind:     "security_alert.repository_alert",
		Payload: map[string]any{
			"repository_id": map[string]any{"nested": "object"},
			"package_id":    []any{"array"},
		},
	}, {
		FactID:       "fact-3",
		ScopeID:      "scope",
		GenerationID: "gen",
		FactKind:     "security_alert.repository_alert",
		Payload: map[string]any{
			"repository_id": float64(12345),
			"package_id":    1e21,
			"cve_id":        float64(9007199254740993),
		},
	}})
	got := make(map[string]map[string]bool)
	for _, row := range rows {
		if got[row.FactID] == nil {
			got[row.FactID] = make(map[string]bool)
		}
		got[row.FactID][row.KeyKind+"\x00"+row.KeyValue] = true
	}
	for _, want := range []string{
		"repository\x0012345",
		"package\x00true",
		"cve\x00CVE-2024-0001",
	} {
		if !got["fact-1"][want] {
			t.Errorf("missing %q in %v", want, rows)
		}
	}
	for _, want := range []string{
		"repository\x0012345",
		"package\x001000000000000000000000",
		"cve\x009007199254740992",
	} {
		if !got["fact-3"][want] {
			t.Errorf("missing %q in %v", want, rows)
		}
	}
	if len(rows) != 6 {
		t.Fatalf("len(rows) = %d, want 6 (nil and compound scalars yield nothing)", len(rows))
	}
}

// TestSecurityAlertReconciliationKeyRowsSkipIneligible proves tombstones,
// other kinds, and empty identifiers yield no rows (#10875).
func TestSecurityAlertReconciliationKeyRowsSkipIneligible(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			FactID: "tombstone", ScopeID: "scope", GenerationID: "gen",
			FactKind: "security_alert.repository_alert", IsTombstone: true,
			Payload: map[string]any{"repository_id": "acme/app"},
		},
		{
			FactID: "other-kind", ScopeID: "scope", GenerationID: "gen",
			FactKind: "content",
			Payload:  map[string]any{"repository_id": "acme/app"},
		},
		{
			FactID: "empty", ScopeID: "scope", GenerationID: "gen",
			FactKind: "security_alert.repository_alert",
			Payload:  map[string]any{"repository_id": "", "cve_ids": []any{}},
		},
	}
	if rows := securityAlertReconciliationKeyRows(envelopes); len(rows) != 0 {
		t.Fatalf("securityAlertReconciliationKeyRows() = %v, want no rows", rows)
	}
}

// TestSecurityAlertReconciliationKindFilterMatchesQuery proves the Go kind
// filter and the SQL IN list name the same two kinds: a kind the query
// reads but the writer skips (or vice versa) is a wrong answer in one
// direction (#10875). The supply-chain impact finding kind is gone from both
// (#11198, #11200): the reconciliation loader reads those rows from the
// per-support table.
func TestSecurityAlertReconciliationKindFilterMatchesQuery(t *testing.T) {
	t.Parallel()

	for _, kind := range securityAlertReconciliationFactKinds {
		if !strings.Contains(listActiveSecurityAlertReconciliationFactsQuery, "'"+kind+"'") {
			t.Errorf("legacy query lacks kind %q named by the writer filter", kind)
		}
		if !strings.Contains(listActiveSecurityAlertReconciliationFactsKeyedQuery, "'"+kind+"'") {
			t.Errorf("keyed query lacks kind %q named by the writer filter", kind)
		}
	}
	for _, kind := range []string{
		"security_alert.repository_alert",
		"reducer_package_consumption_correlation",
	} {
		if !isSecurityAlertReconciliationFactKind(kind) {
			t.Errorf("writer filter lacks kind %q read by the query", kind)
		}
	}
	if got := len(securityAlertReconciliationFactKinds); got != 2 {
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
	if strings.Contains(listActiveSecurityAlertReconciliationFactsQuery, "reducer_supply_chain_impact_finding") {
		t.Errorf("legacy fact statement names reducer_supply_chain_impact_finding")
	}
	if strings.Contains(listActiveSecurityAlertReconciliationFactsQuery, "supply_chain_impact_finding_supports") || strings.Contains(listActiveSecurityAlertReconciliationFactsQuery, "UNION ALL") {
		t.Errorf("legacy fact statement reads the supports table or merges a second stream; the streams drain separately")
	}
	if strings.Contains(listActiveSecurityAlertReconciliationFactsKeyedQuery, "reducer_supply_chain_impact_finding") {
		t.Errorf("keyed fact statement names reducer_supply_chain_impact_finding")
	}
	if strings.Contains(listActiveSecurityAlertReconciliationFactsKeyedQuery, "supply_chain_impact_finding_supports") {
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

	query := listActiveSecurityAlertReconciliationFactsKeyedQuery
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
	for _, kind := range securityAlertReconciliationFactKinds {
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
		if !strings.Contains(listActiveSecurityAlertReconciliationFactsKeyedQuery, "fact.domain_family IN") ||
			!strings.Contains(listActiveSecurityAlertReconciliationFactsKeyedQuery, "'"+family+"'") {
			t.Errorf("keyed query lacks fact.domain_family predicate for derived family %q:\n%s", family, listActiveSecurityAlertReconciliationFactsKeyedQuery)
		}
	}
}

// TestRefreshSecurityAlertReconciliationKeysReplacesRows proves refresh
// deletes the batch's rows before inserting the derived keys in the same
// call, so a retyped fact leaves no stale keys (#10875).
func TestRefreshSecurityAlertReconciliationKeysReplacesRows(t *testing.T) {
	t.Parallel()

	database := &relationshipReferenceExecRecorder{}
	err := refreshSecurityAlertReconciliationKeys(context.Background(), database, []facts.Envelope{
		{
			FactID:       "fact-live",
			ScopeID:      "scope",
			GenerationID: "gen",
			FactKind:     "security_alert.repository_alert",
			Payload:      map[string]any{"repository_id": "acme/app"},
		},
		{
			FactID:       "fact-retyped",
			ScopeID:      "scope",
			GenerationID: "gen",
			FactKind:     "content",
			Payload:      map[string]any{"repository_id": "acme/app"},
		},
	})
	if err != nil {
		t.Fatalf("refreshSecurityAlertReconciliationKeys() error = %v, want nil", err)
	}
	if got, want := len(database.execs), 2; got != want {
		t.Fatalf("exec count = %d, want %d", got, want)
	}
	if !strings.Contains(database.execs[0].query, "DELETE FROM security_alert_reconciliation_keys") {
		t.Fatalf("first exec query = %q, want security key delete", database.execs[0].query)
	}
	if !strings.Contains(database.execs[1].query, "INSERT INTO security_alert_reconciliation_keys") {
		t.Fatalf("second exec query = %q, want security key insert", database.execs[1].query)
	}
}

func TestRefreshSecurityAlertReconciliationKeysDeleteErrorWraps(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("delete boom")
	database := &fakeExecQueryer{execErrors: []error{sentinel}}
	err := refreshSecurityAlertReconciliationKeys(context.Background(), database, []facts.Envelope{
		{
			FactID:       "fact-live",
			ScopeID:      "scope",
			GenerationID: "gen",
			FactKind:     "security_alert.repository_alert",
			Payload:      map[string]any{"repository_id": "acme/app"},
		},
	})
	if !errors.Is(err, sentinel) || !strings.Contains(err.Error(), "delete security alert reconciliation keys: ") {
		t.Fatalf("refreshSecurityAlertReconciliationKeys() error = %v, want wrapped delete failure", err)
	}
}

func TestKeyedSecurityAlertReconciliationDrainStatsKeysCountsFilterArrays(t *testing.T) {
	t.Parallel()

	filter := securityalert.SecurityAlertReconciliationFactFilter{
		PackageIDs: []string{"pkg-a", "pkg-b"},
		CVEIDs:     []string{"CVE-1", "CVE-2", "CVE-3"},
		GHSAIDs:    []string{"GHSA-1", "GHSA-2", "GHSA-3", "GHSA-4", "GHSA-5"},
	}
	db := &fakeExecQueryer{queryResponses: []queueFakeRows{
		{rows: [][]any{reconciliationFactRow("fact-1", "security_alert.repository_alert", `{"repository_id":"acme/app"}`)}},
	}}
	tracker := &supplyChainImpactSupportsCallTracker{Max: 10}
	loaded, drainStats, err := NewFactStore(db).drainActiveSecurityAlertReconciliationFacts(context.Background(), filter, tracker, "test")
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

	upper := strings.ToUpper(listActiveSecurityAlertReconciliationFactsKeyedQuery)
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
		if !strings.Contains(listActiveSecurityAlertReconciliationFactsKeyedQuery, clause) {
			t.Errorf("keyed query lacks required clause %q", clause)
		}
	}
	protected := FactStore{impactStaticSnapshot: true}
	rewritten, err := protected.protectedImpactStaticFactSQL(listActiveSecurityAlertReconciliationFactsKeyedQuery)
	if err != nil {
		t.Fatalf("protectedImpactStaticFactSQL(keyed query) error = %v", err)
	}
	if !strings.Contains(rewritten, "WHERE fact.scope_id NOT LIKE 'image://derived/%'") {
		t.Fatalf("protectedImpactStaticFactSQL(keyed query) omitted derived-scope fence:\n%s", rewritten)
	}
}

// TestSecurityAlertReconciliationKeyRowsStoreVerbatimValues proves padded
// values land in the sidecar untouched: the legacy arms compare exact values
// and the filter side already trims its inputs, so the fact side must not
// normalize (issue #10875). A whitespace-only value can never match a cleaned
// filter, but storing it verbatim keeps the sidecar a pure function of the
// fact instead of reimplementing filter cleaning.
func TestSecurityAlertReconciliationKeyRowsStoreVerbatimValues(t *testing.T) {
	t.Parallel()

	rows := securityAlertReconciliationKeyRows([]facts.Envelope{{
		FactID:       "fact-1",
		ScopeID:      "scope",
		GenerationID: "gen",
		FactKind:     "security_alert.repository_alert",
		Payload:      map[string]any{"repository_id": "   "},
	}})
	if len(rows) != 1 || rows[0].KeyValue != "   " {
		t.Fatalf("securityAlertReconciliationKeyRows() = %v, want one verbatim row", rows)
	}
}

// keyedFactQueries returns the recorded keyed fact queries.
func keyedFactQueries(database *fakeExecQueryer) []fakeQueryCall {
	var out []fakeQueryCall
	for _, q := range database.queries {
		if q.query == listActiveSecurityAlertReconciliationFactsKeyedQuery {
			out = append(out, q)
		}
	}
	return out
}

// TestKeyedSecurityAlertReconciliationDrainIsSinglePass pins #13034: the
// keyed reader runs one statement capped at remaining+1 (the +1 is the
// truncation probe) instead of re-running candidate_keys per 500-row page,
// while tracker accounting and fail-fast truncation stay verbatim.
// Uses >= listFactsByKindPageSize (500) rows so deleting `if keyed { return }`
// would loop a second page and fail this test.
func TestKeyedSecurityAlertReconciliationDrainIsSinglePass(t *testing.T) {
	for _, tc := range []struct {
		name      string
		maxActive int
		rows      int
	}{
		{name: "full_page_under_budget", maxActive: listFactsByKindPageSize + 5, rows: listFactsByKindPageSize},
		{name: "exact_cap_full_page", maxActive: listFactsByKindPageSize, rows: listFactsByKindPageSize},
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
			database := &fakeExecQueryer{queryResponses: []queueFakeRows{
				{rows: page},
				{rows: nil}, // supports drain: empty, short page ends it
			}}
			store := NewFactStore(database)
			got, err := store.ListActiveSecurityAlertReconciliationFacts(context.Background(),
				securityalert.SecurityAlertReconciliationFactFilter{RepositoryIDs: []string{"acme/app"}})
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
			if limit := queries[0].args[len(queries[0].args)-1]; limit != tc.maxActive+1 {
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
			tracker := &supplyChainImpactSupportsCallTracker{Max: tc.max, Delivered: tc.delivered}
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

	database := &fakeExecQueryer{queryResponses: []queueFakeRows{
		{rows: [][]any{
			reconciliationFactRow("fact-a", "security_alert.repository_alert", `{"repository_id":"acme/app"}`),
			reconciliationFactRow("fact-b", "security_alert.repository_alert", `{"repository_id":"acme/app"}`),
			reconciliationFactRow("fact-c", "security_alert.repository_alert", `{"repository_id":"acme/app"}`),
		}},
	}}
	store := NewFactStore(database)
	got, err := store.ListActiveSecurityAlertReconciliationFacts(context.Background(),
		securityalert.SecurityAlertReconciliationFactFilter{RepositoryIDs: []string{"acme/app"}})
	var truncated *SupplyChainImpactSupportsDrainTruncatedError
	if !errors.As(err, &truncated) {
		t.Fatalf("error = %v, want *SupplyChainImpactSupportsDrainTruncatedError", err)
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
	if limit := queries[0].args[len(queries[0].args)-1]; limit != 3 {
		t.Fatalf("keyed LIMIT arg = %v, want 3 (remaining 2 + 1)", limit)
	}
	for _, q := range database.queries {
		if strings.Contains(q.query, "supply_chain_impact_finding_supports AS s") {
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

	filter := securityalert.SecurityAlertReconciliationFactFilter{RepositoryIDs: []string{"acme/app"}}
	sentinel := errors.New("boom")

	t.Run("query error wraps sentinel", func(t *testing.T) {
		t.Parallel()
		db := &fakeExecQueryer{queryResponses: []queueFakeRows{
			{err: sentinel},
		}}
		_, err := NewFactStore(db).listActiveSecurityAlertReconciliationFactsPageKeyed(context.Background(), filter, "", 10)
		if !errors.Is(err, sentinel) {
			t.Fatalf("query error = %v, want wrapped %v", err, sentinel)
		}
	})

	t.Run("scan error wraps scan err", func(t *testing.T) {
		t.Parallel()
		db := &fakeExecQueryer{queryResponses: []queueFakeRows{
			{rows: [][]any{{123}}}, // wrong type for fact_id string
		}}
		_, err := NewFactStore(db).listActiveSecurityAlertReconciliationFactsPageKeyed(context.Background(), filter, "", 10)
		if err == nil || errors.Unwrap(err) == nil {
			t.Fatalf("scan error = %v, want wrapped scan err", err)
		}
	})

	t.Run("rows.Err wraps sentinel", func(t *testing.T) {
		t.Parallel()
		db := &fakeExecQueryer{queryResponses: []queueFakeRows{
			{rows: nil, rowErr: sentinel},
		}}
		_, err := NewFactStore(db).listActiveSecurityAlertReconciliationFactsPageKeyed(context.Background(), filter, "", 10)
		if !errors.Is(err, sentinel) {
			t.Fatalf("rows.Err = %v, want wrapped %v", err, sentinel)
		}
	})

	t.Run("keyed drain returns failed=false and truncated=false", func(t *testing.T) {
		t.Parallel()
		db := &fakeExecQueryer{queryResponses: []queueFakeRows{
			{rows: [][]any{reconciliationFactRow("fact-1", "security_alert.repository_alert", `{"repository_id":"acme/app"}`)}},
		}}
		tracker := &supplyChainImpactSupportsCallTracker{Max: 10}
		loaded, drainStats, err := NewFactStore(db).drainActiveSecurityAlertReconciliationFacts(context.Background(), filter, tracker, "test")
		if err != nil || len(loaded) != 1 || drainStats.Failed || drainStats.Truncated {
			t.Fatalf("drain = (len=%d, stats=%+v, err=%v), want len=1 failed=false truncated=false err=nil", len(loaded), drainStats, err)
		}
	})

	t.Run("keyed drain query error returns failed=true and truncated=false", func(t *testing.T) {
		t.Parallel()
		db := &fakeExecQueryer{queryResponses: []queueFakeRows{
			{err: sentinel},
		}}
		tracker := &supplyChainImpactSupportsCallTracker{Max: 10}
		_, drainStats, err := NewFactStore(db).drainActiveSecurityAlertReconciliationFacts(context.Background(), filter, tracker, "test")
		if !errors.Is(err, sentinel) || !drainStats.Failed || drainStats.Truncated {
			t.Fatalf("drain error = (stats=%+v, err=%v), want failed=true truncated=false wrapped %v", drainStats, err, sentinel)
		}
	})

	t.Run("keyed drain truncation returns failed=false and truncated=true", func(t *testing.T) {
		t.Parallel()
		db := &fakeExecQueryer{queryResponses: []queueFakeRows{
			{rows: [][]any{
				reconciliationFactRow("fact-1", "security_alert.repository_alert", `{"repository_id":"acme/app"}`),
				reconciliationFactRow("fact-2", "security_alert.repository_alert", `{"repository_id":"acme/app"}`),
			}},
		}}
		tracker := &supplyChainImpactSupportsCallTracker{Max: 1}
		_, drainStats, err := NewFactStore(db).drainActiveSecurityAlertReconciliationFacts(context.Background(), filter, tracker, "test")
		var truncErr *SupplyChainImpactSupportsDrainTruncatedError
		if !errors.As(err, &truncErr) || drainStats.Failed || !drainStats.Truncated || truncErr.Stats.Failed || !truncErr.Stats.Truncated {
			t.Fatalf("drain truncation = (stats=%+v, err=%v), want truncated error with failed=false truncated=true", drainStats, err)
		}
	})
}

// TestSecurityAlertReconciliationUnconvergedQueryShape pins the retired-
// backfill guard census to the writer contract: identifier-less facts derive
// zero key rows and must never flag, both covered kinds count, and completed
// databases short-circuit on the marker via CASE (#12922).
func TestSecurityAlertReconciliationUnconvergedQueryShape(t *testing.T) {
	t.Parallel()

	for _, want := range []string{
		"CASE WHEN EXISTS",
		"security_alert_reconciliation_key_backfill_markers",
		"'security_alert.repository_alert', 'reducer_package_consumption_correlation'",
		"jsonb_typeof(f.payload->'repository_id')",
		"jsonb_typeof(f.payload->'package_id')",
		"jsonb_typeof(f.payload->'cve_id')",
		"jsonb_typeof(f.payload->'advisory_id')",
		"jsonb_array_elements(f.payload->'cve_ids')",
		"jsonb_array_elements(f.payload->'ghsa_ids')",
	} {
		if !strings.Contains(securityAlertReconciliationUnconvergedQuery, want) {
			t.Fatalf("unconverged query missing %q:\n%s", want, securityAlertReconciliationUnconvergedQuery)
		}
	}
}

func TestCheckRetiredKeyBackfillConvergence(t *testing.T) {
	t.Parallel()
	sentinel := errors.New("db unreachable")

	t.Run("converged returns false/false", func(t *testing.T) {
		t.Parallel()
		db := &fakeExecQueryer{queryResponses: []queueFakeRows{
			{rows: [][]any{{false}}},
			{rows: [][]any{{false}}},
		}}
		got, err := CheckRetiredKeyBackfillConvergence(context.Background(), db)
		if err != nil || got.AlertReconciliationUnconverged || got.RelationshipReferenceUnconverged {
			t.Fatalf("got = (%+v, %v), want false/false nil", got, err)
		}
	})

	t.Run("unconverged flags propagate independently", func(t *testing.T) {
		t.Parallel()
		db := &fakeExecQueryer{queryResponses: []queueFakeRows{
			{rows: [][]any{{true}}},
			{rows: [][]any{{true}}},
		}}
		got, err := CheckRetiredKeyBackfillConvergence(context.Background(), db)
		if err != nil || !got.AlertReconciliationUnconverged || !got.RelationshipReferenceUnconverged {
			t.Fatalf("got = (%+v, %v), want true/true nil", got, err)
		}
	})

	t.Run("wraps alert and relref query, scan, and rows errors", func(t *testing.T) {
		t.Parallel()
		for name, responses := range map[string][]queueFakeRows{
			"alert query":  {{err: sentinel}},
			"alert scan":   {{rows: [][]any{{"not-a-bool"}}}},
			"alert rows":   {{rows: nil, rowErr: sentinel}},
			"relref query": {{rows: [][]any{{false}}}, {err: sentinel}},
			"relref scan":  {{rows: [][]any{{false}}}, {rows: [][]any{{"not-a-bool"}}}},
			"relref rows":  {{rows: [][]any{{false}}}, {rows: nil, rowErr: sentinel}},
		} {
			db := &fakeExecQueryer{queryResponses: responses}
			got, err := CheckRetiredKeyBackfillConvergence(context.Background(), db)
			if err == nil || got.AlertReconciliationUnconverged || got.RelationshipReferenceUnconverged {
				t.Fatalf("%s: got = (%+v, %v), want zero status + error", name, got, err)
			}
			if !strings.Contains(name, "scan") && !errors.Is(err, sentinel) {
				t.Fatalf("%s: err = %v, want wrapped %v", name, err, sentinel)
			}
		}
	})
}
