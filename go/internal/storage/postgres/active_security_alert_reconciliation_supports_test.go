// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"

	"github.com/eshu-hq/eshu-sdk/factschema"
	reducerderivedv1 "github.com/eshu-hq/eshu-sdk/factschema/reducerderived/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/securityalert"
)

// reconciliationFactRow is one fact_records row as the reconciliation loader
// reads it (the full envelope select list).
func reconciliationFactRow(factID, kind, payloadJSON string) []any {
	return supplyChainImpactFindingFactRowForTest(factID, kind, payloadJSON)
}

// supportsPageRowForTest is one supports page row in the page statement's select
// list: fact id, scope, generation, source confidence, is_active, payload (nil
// when the row is not active).
func supportsPageRowForTest(factID string, active bool, payloadJSON string) []any {
	var payload []byte
	if active {
		payload = []byte(payloadJSON)
	}
	return []any{factID, "scope-1", "gen-1", "exact", active, payload}
}

// TestListActiveSecurityAlertReconciliationFactsReadsImpactFromSupports pins
// #11198 and the hot-key ruling: the alert and consumption facts come from their
// own statement and cursor, the impact findings from the supports page statement
// on its own raw cursor, and the loader returns the fact rows then the supports
// rows, each in the statement's order. An inactive raw row is read and dropped.
func TestListActiveSecurityAlertReconciliationFactsReadsImpactFromSupports(t *testing.T) {
	t.Parallel()

	impactPayload := `{"repository_id":"acme/app","package_id":"pkg:npm/x","cve_id":"CVE-1","impact_status":"affected_exact"}`
	database := &fakeExecQueryer{queryResponses: []queueFakeRows{
		{rows: [][]any{{true}}},  // supports readiness
		{rows: [][]any{{false}}}, // keyed sidecar not ready: the legacy fact statement
		{rows: [][]any{
			reconciliationFactRow("fact-a", "security_alert.repository_alert", `{"repository_id":"acme/app"}`),
			reconciliationFactRow("fact-m", "reducer_package_consumption_correlation", `{"repository_id":"acme/app","package_id":"pkg:npm/x"}`),
		}},
		{rows: [][]any{
			supportsPageRowForTest("fact-b", false, ""),
			supportsPageRowForTest("fact-c", true, impactPayload),
		}},
	}}
	store := NewFactStore(database)

	got, err := store.ListActiveSecurityAlertReconciliationFacts(context.Background(),
		securityalert.SecurityAlertReconciliationFactFilter{RepositoryIDs: []string{"acme/app"}})
	if err != nil {
		t.Fatalf("ListActiveSecurityAlertReconciliationFacts() error = %v, want nil", err)
	}
	var order []string
	for _, envelope := range got {
		order = append(order, envelope.FactID)
	}
	if want := "fact-a,fact-m,fact-c"; strings.Join(order, ",") != want {
		t.Fatalf("fact order = %v, want %s (fact rows, then the active supports rows)", order, want)
	}
	if got[2].FactKind != facts.ReducerSupplyChainImpactFindingFactKind || got[2].Payload["impact_status"] != "affected_exact" {
		t.Fatalf("impact envelope = %+v, want the impact kind with the verbatim payload", got[2])
	}
	// Two data statements, one per stream: the legacy fact statement and the
	// first-page supports statement.
	var data []string
	for _, q := range database.queries {
		if strings.Contains(q.query, "fact_records") || strings.Contains(q.query, "supply_chain_impact_finding_supports AS s") {
			data = append(data, q.query)
		}
	}
	supportsFirst := supplyChainImpactSupportsPageQuery(securityAlertReconciliationSupportsArms, 0)
	if len(data) != 2 || data[0] != listActiveSecurityAlertReconciliationFactsQuery || data[1] != supportsFirst {
		t.Fatalf("data statements = %d, want the legacy fact statement then the first supports page", len(data))
	}
}

// TestSecurityAlertReconciliationSupportsDrainsOnTheRawCursor pins the reader
// contract of the hot-key ruling: the cursor advances on the last RAW fact id,
// and the drain stops only on a raw page shorter than the page size. A full raw
// page of inactive rows (superseded generations) must not end the drain, and a
// page of active rows below the page size must not either when the raw page is
// full.
func TestSecurityAlertReconciliationSupportsDrainsOnTheRawCursor(t *testing.T) {
	t.Parallel()

	var inactive [][]any
	for i := 0; i < listFactsByKindPageSize; i++ {
		inactive = append(inactive, supportsPageRowForTest(fmt.Sprintf("fact-%04d", i), false, ""))
	}
	database := &fakeExecQueryer{queryResponses: []queueFakeRows{
		{rows: [][]any{{true}}},
		{rows: [][]any{{false}}},
		{rows: nil}, // the fact stream: empty
		{rows: inactive},
		{rows: [][]any{supportsPageRowForTest("fact-9999", true, `{"repository_id":"acme/app"}`)}},
	}}
	store := NewFactStore(database)

	got, err := store.ListActiveSecurityAlertReconciliationFacts(context.Background(),
		securityalert.SecurityAlertReconciliationFactFilter{RepositoryIDs: []string{"acme/app"}})
	if err != nil {
		t.Fatalf("ListActiveSecurityAlertReconciliationFacts() error = %v, want nil", err)
	}
	if len(got) != 1 || got[0].FactID != "fact-9999" {
		t.Fatalf("loaded = %+v, want the one active row of the second page", got)
	}
	var pages []fakeQueryCall
	for _, q := range database.queries {
		if strings.Contains(q.query, "supply_chain_impact_finding_supports AS s") {
			pages = append(pages, q)
		}
	}
	if len(pages) != 2 {
		t.Fatalf("supports pages = %d, want 2: a full raw page of inactive rows must continue the drain", len(pages))
	}
	if last := pages[1].args[len(pages[1].args)-1]; last != fmt.Sprintf("fact-%04d", listFactsByKindPageSize-1) {
		t.Fatalf("second page cursor = %v, want the last RAW fact id of page 1", last)
	}
}

// TestListActiveSecurityAlertReconciliationFactsRefusesWhenSupportsNotReady
// pins the fail-closed contract: a not-ready supports table returns the
// retryable refusal and reads nothing else.
func TestListActiveSecurityAlertReconciliationFactsRefusesWhenSupportsNotReady(t *testing.T) {
	t.Parallel()

	database := &fakeExecQueryer{queryResponses: []queueFakeRows{{rows: [][]any{{false}}}}}
	store := NewFactStore(database)

	_, err := store.ListActiveSecurityAlertReconciliationFacts(context.Background(),
		securityalert.SecurityAlertReconciliationFactFilter{RepositoryIDs: []string{"acme/app"}})
	var notReady *supplychaincore.SupplyChainImpactSupportsNotReadyError
	if !errors.As(err, &notReady) || !notReady.Retryable() {
		t.Fatalf("error = %v, want the retryable *supplychaincore.SupplyChainImpactSupportsNotReadyError", err)
	}
	if len(database.queries) != 1 {
		t.Fatalf("queries = %d, want only the readiness probe", len(database.queries))
	}
}

// supplyChainImpactFindingFactRowForTest is a fact_records row in the loader's
// full select-list order.
func supplyChainImpactFindingFactRowForTest(factID, kind, payloadJSON string) []any {
	return []any{
		factID, "scope-1", "gen-1", kind, "stable:" + factID, "1.0.0", "reducer", int64(0),
		"exact", "reducer", "key:" + factID, "", "", fixedFactObservedAtForTest(), false, []byte(payloadJSON),
	}
}

func fixedFactObservedAtForTest() time.Time {
	return time.Date(2026, time.November, 1, 12, 0, 0, 0, time.UTC)
}

// TestSecurityAlertReconciliationSupportsDrainScopesSharedKeysToAlertRepos pins
// NEW-1: when the reconciliation filter names repositories alongside package,
// CVE or advisory keys, the supports drain runs the repository arm alone over
// the alert repositories, so a hot shared package recorded by many
// repositories cannot spend the shared call budget on rows the handler must
// drop (and truncate with supply_chain_impact_supports_drain_truncated). The
// lateral fence carries no filter — the page still stops after N index
// entries per repository key — and the key predicate filters in Go. A filter
// with no repositories, or with repositories but no other keys, keeps the
// pinned static statement: scoping an empty key set is a no-op.
func TestSecurityAlertReconciliationSupportsDrainScopesSharedKeysToAlertRepos(t *testing.T) {
	t.Parallel()

	reposOnly := securityalert.SecurityAlertReconciliationFactFilter{RepositoryIDs: []string{"acme/app"}}
	if got, match := securityAlertReconciliationSupportsDrainForFilter(nil, "test", reposOnly); match != nil {
		t.Fatalf("repos-only read is scoped: scoping an empty key set must be a no-op")
	} else if !reflect.DeepEqual(got.arms, securityAlertReconciliationSupportsArms) {
		t.Fatalf("repos-only arms differ from the static arms: scoping an empty key set must be a no-op")
	}
	packageOnly := securityalert.SecurityAlertReconciliationFactFilter{PackageIDs: []string{"pkg:npm/hot"}}
	if got, match := securityAlertReconciliationSupportsDrainForFilter(nil, "test", packageOnly); match != nil {
		t.Fatalf("package-only read is scoped: with no repository set there is nothing to intersect")
	} else if !reflect.DeepEqual(got.arms, securityAlertReconciliationSupportsArms) {
		t.Fatalf("package-only arms differ from the static arms: with no repository set there is nothing to intersect")
	}
	hot := securityalert.SecurityAlertReconciliationFactFilter{
		RepositoryIDs: []string{"acme/app"},
		PackageIDs:    []string{"pkg:npm/hot"},
		CVEIDs:        []string{"CVE-1"},
		GHSAIDs:       []string{"GHSA-1"},
	}
	drain, match := securityAlertReconciliationSupportsDrainForFilter(nil, "test", hot)
	if match == nil {
		t.Fatal("hot read is unscoped: the hot shared key would drain every repository")
	}
	if len(drain.arms) != 1 || drain.arms[0].column != "repository_id" {
		t.Fatalf("scoped arms = %+v, want the repository arm alone: only the (repository_id, fact_id) composite bounds the page", drain.arms)
	}
	if len(drain.keyArgs) != 1 || !reflect.DeepEqual(drain.keyArgs[0], []string{"acme/app"}) {
		t.Fatalf("scoped key args = %+v, want the alert repositories alone", drain.keyArgs)
	}
	statement := drain.firstQuery
	if strings.Contains(statement, "ANY($") {
		t.Fatalf("scoped statement filters inside the lateral fence: a hot shared key would walk its whole index range for one page:\n%s", statement)
	}
	// The scoped statement is byte-identical to the service-catalog one-arm
	// page: the repository-arm plan guard and buffer bounds cover this exact
	// text, so the scoped read inherits them without a second hot corpus.
	if statement != supplyChainImpactSupportsPageQuery(supplyChainAdvisoriesForReposArms, 0) {
		t.Fatalf("scoped statement differs from the guarded service-catalog one-arm page:\nscoped:\n%s\nservice catalog:\n%s",
			statement, supplyChainImpactSupportsPageQuery(supplyChainAdvisoriesForReposArms, 0))
	}
	if want := "WHERE s.repository_id = k.v AND s.repository_id <> ''"; !strings.Contains(statement, want) {
		t.Fatalf("scoped statement missing the repository fence %q:\n%s", want, statement)
	}
	// The key predicate keeps what the downstream admission predicate can
	// accept and drops what the handler must drop: the repository is implied
	// by the arm, so it is not rechecked.
	for _, tc := range []struct {
		name    string
		payload map[string]any
		want    bool
	}{
		{"package and cve", map[string]any{"repository_id": "acme/app", "package_id": "pkg:npm/hot", "cve_id": "CVE-1"}, true},
		{"package and advisory", map[string]any{"repository_id": "acme/app", "package_id": "pkg:npm/hot", "advisory_id": "GHSA-1"}, true},
		{"wrong package", map[string]any{"repository_id": "acme/app", "package_id": "pkg:npm/other", "cve_id": "CVE-1"}, false},
		{"wrong identifiers", map[string]any{"repository_id": "acme/app", "package_id": "pkg:npm/hot", "cve_id": "CVE-2"}, false},
		{"other repository still matches: the arm implies it", map[string]any{"repository_id": "other/app", "package_id": "pkg:npm/hot", "cve_id": "CVE-1"}, true},
	} {
		if got := match(tc.payload); got != tc.want {
			t.Errorf("match(%s) = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// TestListActiveSecurityAlertReconciliationFactsScopesSupportsDrainToAlertRepos
// pins the NEW-1 wiring: a hot shared package recorded by other repositories
// alongside the alert repository serves only the alert repository's
// key-matching rows with no truncation, and the other repositories' rows never
// reach the shared call budget.
func TestListActiveSecurityAlertReconciliationFactsScopesSupportsDrainToAlertRepos(t *testing.T) {
	t.Parallel()

	database := &fakeExecQueryer{queryResponses: []queueFakeRows{
		{rows: [][]any{{true}}},  // supports readiness
		{rows: [][]any{{false}}}, // keyed sidecar not ready: the legacy fact statement
		{rows: nil},              // the fact stream: empty
		{rows: [][]any{
			// One page of the alert repository as the repository arm reads
			// it: the arm already excluded every other repository's rows
			// (pinned by the statement and args assertions below), so the
			// page holds the alert row and a row of the alert repository
			// that matches no key. Only the alert row is served, and the
			// dropped row never reaches the shared call budget.
			supportsPageRowForTest("fact-hot", true, `{"repository_id":"acme/app","package_id":"pkg:npm/hot","cve_id":"CVE-1","impact_status":"affected_exact"}`),
			supportsPageRowForTest("fact-nokey", true, `{"repository_id":"acme/app","package_id":"pkg:npm/cold","cve_id":"CVE-9","impact_status":"affected_exact"}`),
		}}, // supports first page, short: the drain ends
	}}
	store := NewFactStore(database)

	got, err := store.ListActiveSecurityAlertReconciliationFacts(context.Background(),
		securityalert.SecurityAlertReconciliationFactFilter{
			RepositoryIDs: []string{"acme/app"},
			PackageIDs:    []string{"pkg:npm/hot"},
			CVEIDs:        []string{"CVE-1"},
		})
	if err != nil {
		t.Fatalf("ListActiveSecurityAlertReconciliationFacts() error = %v, want nil (the scoped drain serves the alert row, not a truncation)", err)
	}
	if len(got) != 1 || got[0].FactID != "fact-hot" {
		t.Fatalf("loaded = %+v, want the alert repository's key-matching row only", got)
	}
	var supports []fakeQueryCall
	for _, q := range database.queries {
		if strings.Contains(q.query, "supply_chain_impact_finding_supports AS s") {
			supports = append(supports, q)
		}
	}
	if len(supports) != 1 {
		t.Fatalf("supports pages = %d, want 1", len(supports))
	}
	if strings.Contains(supports[0].query, "ANY($") {
		t.Fatalf("supports page filters inside the lateral fence:\n%s", supports[0].query)
	}
	if len(supports[0].args) != 1 || !reflect.DeepEqual(supports[0].args[0], []string{"acme/app"}) {
		t.Fatalf("supports page args = %+v, want the alert repositories alone", supports[0].args)
	}
}

// TestListActiveSecurityAlertReconciliationFactsServesCaseFoldedIDs pins the
// RULING3 follow-up to #12346: the scoped drain's Go key predicate folds CVE
// and advisory identifiers exactly like the downstream admission predicate
// (SecurityAlertIDMatches, case-insensitive), so a case-divergent copy the
// admission would accept is served instead of dropped. Dropping it would flip
// a matched decision to unmatched/provider_only on the scoped path alone.
func TestListActiveSecurityAlertReconciliationFactsServesCaseFoldedIDs(t *testing.T) {
	t.Parallel()

	database := &fakeExecQueryer{queryResponses: []queueFakeRows{
		{rows: [][]any{{true}}},  // supports readiness
		{rows: [][]any{{false}}}, // keyed sidecar not ready: the legacy fact statement
		{rows: nil},              // the fact stream: empty
		{rows: [][]any{
			supportsPageRowForTest("fact-fold", true, `{"repository_id":"acme/app","package_id":"pkg:npm/hot","cve_id":"cve-2026-0001","impact_status":"affected_exact"}`),
		}}, // supports first page, short: the drain ends
	}}
	store := NewFactStore(database)

	got, err := store.ListActiveSecurityAlertReconciliationFacts(context.Background(),
		securityalert.SecurityAlertReconciliationFactFilter{
			RepositoryIDs: []string{"acme/app"},
			PackageIDs:    []string{"pkg:npm/hot"},
			CVEIDs:        []string{"CVE-2026-0001"},
		})
	if err != nil {
		t.Fatalf("ListActiveSecurityAlertReconciliationFacts() error = %v, want nil (the pre-fix predicate silently drops the case-divergent row: nil error, empty result)", err)
	}
	if len(got) != 1 || got[0].FactID != "fact-fold" {
		t.Fatalf("loaded = %+v, want the case-divergent key-matching row only", got)
	}
}

// TestSecurityAlertReconciliationSupportsScopeIsExactRepositoryID pins the
// exact-id scope contract for both repository spellings. The scoped drain
// binds the alert repository id alone — the consumption-resolved spelling is
// unknowable when the filter is built — and the key predicate passes both
// spellings, so the only thing excluding a differently spelled consumption
// id's impact is the arm's scope: the drain never reads it, and the decision
// degrades to unmatched with missing impact evidence, never to a fabricated
// matched verdict. End-to-end serving of the exact-id impact is pinned by
// TestListActiveSecurityAlertReconciliationFactsScopesSupportsDrainToAlertRepos.
func TestSecurityAlertReconciliationSupportsScopeIsExactRepositoryID(t *testing.T) {
	t.Parallel()

	filter := securityalert.SecurityAlertReconciliationFactFilter{
		RepositoryIDs: []string{"acme/app"},
		PackageIDs:    []string{"pkg:npm/hot"},
		CVEIDs:        []string{"CVE-1"},
	}
	drain, match := securityAlertReconciliationSupportsDrainForFilter(nil, "test", filter)
	if match == nil {
		t.Fatal("read is unscoped, want the scoped drain for the both-ids filter")
	}
	if len(drain.keyArgs) != 1 || !reflect.DeepEqual(drain.keyArgs[0], []string{"acme/app"}) {
		t.Fatalf("scoped key args = %+v, want the alert repository id alone: the consumption-resolved spelling is unknowable at load", drain.keyArgs)
	}
	// The predicate passes both spellings: it does not recheck the repository
	// (the arm implies it), so the exact-id impact is served however the
	// consumption spelled the repository, and the only thing excluding a
	// differently spelled consumption id's impact is the arm's scope — the
	// drain never reads it, and the decision degrades to unmatched with
	// missing impact evidence downstream.
	for _, tc := range []struct {
		name    string
		payload map[string]any
	}{
		{"exact alert id", map[string]any{"repository_id": "acme/app", "package_id": "pkg:npm/hot", "cve_id": "CVE-1"}},
		{"divergent consumption id", map[string]any{"repository_id": "other/app", "package_id": "pkg:npm/hot", "cve_id": "CVE-1"}},
	} {
		if !match(tc.payload) {
			t.Errorf("match(%s) = false, want true: the arm scopes the repository, the predicate must not recheck it", tc.name)
		}
	}
}

// scopedReconciliationWant narrows the frozen unscoped oracle to the scoped
// supports contract: fact-stream rows pass through; an impact row passes only
// for the filter's repositories AND the Go key predicate.
func scopedReconciliationWant(
	t *testing.T,
	filter securityalert.SecurityAlertReconciliationFactFilter,
	want []b2cRow,
) []b2cRow {
	t.Helper()
	if !securityAlertReconciliationSupportsScoped(filter) {
		return want
	}
	var out []b2cRow
	for _, row := range want {
		if row.Kind != facts.ReducerSupplyChainImpactFindingFactKind {
			out = append(out, row)
			continue
		}
		var payload map[string]any
		if err := json.Unmarshal([]byte(row.Payload), &payload); err != nil {
			t.Fatalf("decode oracle impact payload: %v", err)
		}
		if slices.Contains(filter.RepositoryIDs, payloadString(payload, "repository_id")) &&
			securityalert.SecurityAlertSupportsKeyMatches(filter, payload) {
			out = append(out, row)
		}
	}
	return out
}

// TestSupplyChainImpactFindingPayloadCarriesNoIDArrays pins why the supports
// loader drops the two legacy payload array arms (payload->'cve_ids' and
// 'ghsa_ids'): the typed finding payload the writer encodes has no such field,
// so those arms never matched a finding fact. A new field with either name
// fails here, and the supports query must regain the arm.
func TestSupplyChainImpactFindingPayloadCarriesNoIDArrays(t *testing.T) {
	t.Parallel()

	encoded, err := factschema.EncodeReducerSupplyChainImpactFinding(reducerderivedv1.SupplyChainImpactFinding{})
	if err != nil {
		t.Fatalf("EncodeReducerSupplyChainImpactFinding() error = %v, want nil", err)
	}
	typ := reflect.TypeOf(reducerderivedv1.SupplyChainImpactFinding{})
	for i := 0; i < typ.NumField(); i++ {
		tag := strings.Split(typ.Field(i).Tag.Get("json"), ",")[0]
		if tag == "cve_ids" || tag == "ghsa_ids" {
			t.Fatalf("finding payload field %q exists: the supports reconciliation query must reproduce the legacy %s arm", tag, tag)
		}
	}
	for _, key := range []string{"cve_ids", "ghsa_ids"} {
		if _, present := encoded[key]; present {
			t.Fatalf("encoded empty finding carries %q", key)
		}
	}
}

// TestSupplyChainImpactSupportsPackageIndexMatchesTheArm pins that the package
// arm of the reconciliation read carries the exact predicate of the partial
// package_id btree, so the planner can use the index for it (#10880 PR-B2c).
func TestSupplyChainImpactSupportsPackageIndexMatchesTheArm(t *testing.T) {
	t.Parallel()

	want := "WHERE s.package_id = k.v AND s." + supplyChainImpactSupportsPackageIndexPredicate
	for name, statement := range map[string]string{
		"first page": supplyChainImpactSupportsPageQuery(securityAlertReconciliationSupportsArms, 0),
		"next page":  supplyChainImpactSupportsPageQuery(securityAlertReconciliationSupportsArms, 5),
	} {
		if !strings.Contains(statement, want) {
			t.Errorf("%s statement missing the guarded package arm %q", name, want)
		}
	}
	if supplyChainImpactSupportsPackageIndexPredicate != "package_id <> ''" {
		t.Errorf("package index predicate = %q, want %q", supplyChainImpactSupportsPackageIndexPredicate, "package_id <> ''")
	}
}
