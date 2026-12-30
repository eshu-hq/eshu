// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package active

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	factload "github.com/eshu-hq/eshu/go/internal/contract/fact/load"
	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	factimpact "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/impact"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

func identityRoutingDB(identityRows int) *supplyChainImpactRoutingDB {
	routed := &supplyChainImpactRoutingDB{
		branchRows: map[string][][2]string{
			"vulnerability_cve_id":      {{"vuln-affected-package:core", "vulnerability.affected_package"}},
			"vulnerability_suppression": {{"vuln-suppression:one", "vulnerability.suppression"}},
		},
		facts: map[string]string{
			"vuln-affected-package:core": "vulnerability.affected_package",
			"vuln-suppression:one":       "vulnerability.suppression",
		},
	}
	for n := 1; n <= identityRows; n++ {
		routed.identity = append(routed.identity, supplyChainImpactSupportID(n))
	}
	return routed
}

// TestListActiveSupplyChainImpactFactsPagesIdentityIndependently pins the
// canonical identity stream's own keyset: it pages to exhaustion with the
// last support ID as the cursor, and the load order stays core, identity,
// suppression.
func TestListActiveSupplyChainImpactFactsPagesIdentityIndependently(t *testing.T) {
	t.Parallel()

	routed := identityRoutingDB(pgshared.ListFactsByKindPageSize + 2)
	loaded, loadStats, err := ListActiveSupplyChainImpactFactsWithStats(context.Background(), Env{DB: routed},
		contractsupply.SupplyChainImpactFactFilter{CVEIDs: []string{"CVE-2026-5466"}, SubjectDigests: []string{"sha256:a"}}, SupplyChainImpactHooks{})
	truncated := loadStats.SuppressionTruncated
	if err != nil {
		t.Fatalf("ListActiveSupplyChainImpactFacts() error = %v, want nil", err)
	}
	if truncated {
		t.Fatal("truncated = true, want false")
	}
	if got, want := len(loaded), pgshared.ListFactsByKindPageSize+4; got != want {
		t.Fatalf("len(loaded) = %d, want %d", got, want)
	}
	if loaded[0].FactID != "vuln-affected-package:core" || loaded[len(loaded)-1].FactID != "vuln-suppression:one" {
		t.Fatalf("load order = %q ... %q, want core first and suppression last", loaded[0].FactID, loaded[len(loaded)-1].FactID)
	}
	identity := routed.callsFor("identity")
	if len(identity) != 2 {
		t.Fatalf("identity pages = %d, want 2", len(identity))
	}
	if got, want := identity[1].Args[5], routed.identity[pgshared.ListFactsByKindPageSize-1]; got != want {
		t.Fatalf("second identity cursor = %q, want %q", got, want)
	}
	if got := identity[0].Args[0].([]string); len(got) != 1 || got[0] != "sha256:a" {
		t.Fatalf("identity digests bound %v, want the subject digests", got)
	}
}

// TestListActiveSupplyChainImpactFactsRejectsInvalidStreams pins the load
// contract errors: a non-suppression statement returning a suppression row,
// a malformed or regressing identity stream, and a payload page that does not
// return a resolved ID.
func TestListActiveSupplyChainImpactFactsRejectsInvalidStreams(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name       string
		mutate     func(*supplyChainImpactRoutingDB)
		wantErr    string
		wantUnwrap bool
	}{
		{
			name: "suppression row from a core branch",
			mutate: func(r *supplyChainImpactRoutingDB) {
				r.branchRows["vulnerability_cve_id"] = append(r.branchRows["vulnerability_cve_id"], [2]string{"vuln-suppression:two", "vulnerability.suppression"})
			},
			wantErr: "branch vulnerability_cve_id returned vulnerability.suppression fact",
		},
		{
			name: "identity row from a core branch",
			mutate: func(r *supplyChainImpactRoutingDB) {
				r.branchRows["vulnerability_cve_id"] = append(r.branchRows["vulnerability_cve_id"], [2]string{"identity:x", supplyChainImpactContainerImageIdentityFactKind})
			},
			wantErr: "returned identity fact",
		},
		{
			name: "malformed identity fact ID",
			mutate: func(r *supplyChainImpactRoutingDB) {
				r.identity = []string{"reducer_container_image_identity_support:zz"}
			},
			wantErr:    "invalid identity fact ID",
			wantUnwrap: true,
		},
		{
			name: "identity cursor regression",
			mutate: func(r *supplyChainImpactRoutingDB) {
				r.identity = []string{supplyChainImpactSupportID(2), supplyChainImpactSupportID(1)}
			},
			wantErr: "identity cursor did not advance",
		},
		{
			name:    "payload page drops a resolved fact",
			mutate:  func(r *supplyChainImpactRoutingDB) { r.missing = map[string]bool{"vuln-affected-package:core": true} },
			wantErr: "payload page returned 0 of 1 facts",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			routed := identityRoutingDB(0)
			test.mutate(routed)
			_, _, err := ListActiveSupplyChainImpactFactsWithStats(context.Background(), Env{DB: routed},
				contractsupply.SupplyChainImpactFactFilter{CVEIDs: []string{"CVE-2026-5466"}}, SupplyChainImpactHooks{})
			if err == nil || !strings.Contains(err.Error(), test.wantErr) {
				t.Fatalf("error = %v, want containing %q", err, test.wantErr)
			}
			if test.wantUnwrap && errors.Unwrap(err) == nil {
				t.Fatalf("error %v has nil Unwrap(), want wrapped parse error", err)
			}
		})
	}
}

// TestListActiveSupplyChainImpactFactsDeduplicatesAcrossBranches pins that a
// fact matching two branches (two keys) is fetched and returned once.
func TestListActiveSupplyChainImpactFactsDeduplicatesAcrossBranches(t *testing.T) {
	t.Parallel()

	routed := identityRoutingDB(0)
	routed.branchRows["affected_package_package_id"] = [][2]string{{"vuln-affected-package:core", "vulnerability.affected_package"}}
	loaded, stats, err := ListActiveSupplyChainImpactFactsWithStats(context.Background(), Env{DB: routed},
		contractsupply.SupplyChainImpactFactFilter{CVEIDs: []string{"CVE-2026-5466"}, PackageIDs: []string{"npm://x"}}, SupplyChainImpactHooks{})
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if got, want := len(loaded), 2; got != want {
		t.Fatalf("len(loaded) = %d, want %d (one core row matched twice, one suppression)", got, want)
	}
	if stats.ResolvedFactIDs != 2 || stats.PayloadPages != 2 {
		t.Fatalf("stats resolved=%d pages=%d, want 2 and 2", stats.ResolvedFactIDs, stats.PayloadPages)
	}
	if routed.commits != 1 {
		t.Fatalf("snapshot commits = %d, want one read-only transaction per call", routed.commits)
	}
}

// TestListActiveSupplyChainImpactFactsGroupsPayloadPagesByDomainFamily pins
// #13035: within a logical payload page, IDs spanning multiple domain families
// are hydrated with one PayloadPageSQL call per family binding scalar
// domain_family ($2) in sorted family order while preserving exact byte order
// in the returned envelopes, and file-fold pages bind domain_family = "code".
func TestListActiveSupplyChainImpactFactsGroupsPayloadPagesByDomainFamily(t *testing.T) {
	t.Parallel()

	routed := &supplyChainImpactRoutingDB{
		branchRows: map[string][][2]string{
			"vulnerability_cve_id":           {{"d-vuln", factimpact.KindAffectedPackage}},
			"package_consumption_package_id": {{"b-cons", factimpact.KindPackageConsumption}},
			"oci_image_digest":               {{"c-oci", factimpact.KindOCIImageManifest}},
			"file_repo_id":                   {{"a-file", factload.FactKindFile}},
		},
		facts: map[string]string{
			"d-vuln": factimpact.KindAffectedPackage,
			"b-cons": factimpact.KindPackageConsumption,
			"c-oci":  factimpact.KindOCIImageManifest,
			"a-file": factload.FactKindFile,
		},
	}
	loaded, stats, err := ListActiveSupplyChainImpactFactsWithStats(context.Background(), Env{DB: routed},
		contractsupply.SupplyChainImpactFactFilter{
			CVEIDs:            []string{"CVE-2026-13035"},
			PackageIDs:        []string{"npm://x"},
			SubjectDigests:    []string{"sha256:abc"},
			FileRepositoryIDs: []string{"repo:a"},
		}, SupplyChainImpactHooks{})
	if err != nil {
		t.Fatalf("ListActiveSupplyChainImpactFactsWithStats() error = %v", err)
	}
	wantOrder := []string{"a-file", "b-cons", "c-oci", "d-vuln"}
	gotOrder := make([]string, len(loaded))
	for i, env := range loaded {
		gotOrder[i] = env.FactID
	}
	if !slices.Equal(gotOrder, wantOrder) {
		t.Fatalf("returned fact ID order = %v, want byte order %v", gotOrder, wantOrder)
	}
	if !slices.IsSortedFunc(gotOrder, func(a, b string) int { return bytes.Compare([]byte(a), []byte(b)) }) {
		t.Fatalf("returned IDs %v not in byte order", gotOrder)
	}
	if stats.PayloadPages != 1 {
		t.Fatalf("stats.PayloadPages = %d, want 1 logical page", stats.PayloadPages)
	}
	calls := routed.callsFor("payload_page")
	if len(calls) != 4 {
		t.Fatalf("payload_page calls = %d, want 4 (one per distinct domain_family)", len(calls))
	}
	wantFamilies := []struct {
		family string
		ids    []string
	}{
		{"code", []string{"a-file"}},
		{"kubernetes_runtime", []string{"c-oci"}},
		{"reducer_derived", []string{"b-cons"}},
		{"supply_chain", []string{"d-vuln"}},
	}
	for i, want := range wantFamilies {
		if len(calls[i].Args) != 2 {
			t.Fatalf("call %d args len = %d, want 2 ($1 ids, $2 domain_family)", i, len(calls[i].Args))
		}
		gotIDs, _ := calls[i].Args[0].([]string)
		gotFam, _ := calls[i].Args[1].(string)
		if gotFam != want.family || !slices.Equal(gotIDs, want.ids) {
			t.Errorf("call %d = (%v, %q), want (%v, %q)", i, gotIDs, gotFam, want.ids, want.family)
		}
	}

	// FileFold path binds scalar "code" as $2 on PayloadPageOrderedSQL.
	foldRouted := &supplyChainImpactRoutingDB{
		branchRows: map[string][][2]string{
			"file_repo_id": {{"file:b", factload.FactKindFile}, {"file:a", factload.FactKindFile}},
		},
		facts: map[string]string{
			"file:a": factload.FactKindFile,
			"file:b": factload.FactKindFile,
		},
	}
	_, _, err = ListActiveSupplyChainImpactFactsWithStats(context.Background(), Env{DB: foldRouted},
		contractsupply.SupplyChainImpactFactFilter{
			FileRepositoryIDs: []string{"repo:a"},
			FileFold:          &fakeFileFold{},
		}, SupplyChainImpactHooks{})
	if err != nil {
		t.Fatalf("file fold load error = %v", err)
	}
	ordered := foldRouted.callsFor("payload_page_ordered")
	if len(ordered) != 1 || len(ordered[0].Args) != 2 || ordered[0].Args[1] != string(facts.DomainFamilyCode) {
		t.Fatalf("payload_page_ordered calls = %+v, want 1 call binding domain_family=%q", ordered, facts.DomainFamilyCode)
	}

	// Unmapped fact_kind fails closed before hydration.
	badRouted := &supplyChainImpactRoutingDB{
		branchRows: map[string][][2]string{
			"vulnerability_cve_id": {{"bad:1", "unmapped.future_kind"}},
		},
	}
	_, _, err = ListActiveSupplyChainImpactFactsWithStats(context.Background(), Env{DB: badRouted},
		contractsupply.SupplyChainImpactFactFilter{CVEIDs: []string{"CVE-2026-13035"}}, SupplyChainImpactHooks{})
	if !errors.Is(err, facts.ErrUnknownFactDomainFamily) {
		t.Fatalf("unmapped kind error = %v, want wrapping ErrUnknownFactDomainFamily", err)
	}
}

type errImpactPayloadQueryer struct {
	queryErr error
	scanErr  error
	rowsErr  error
}

func (q errImpactPayloadQueryer) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	if q.queryErr != nil {
		return nil, q.queryErr
	}
	return &errImpactPayloadRows{scanErr: q.scanErr, err: q.rowsErr}, nil
}

type errImpactPayloadRows struct {
	scanErr error
	err     error
	yielded bool
}

func (r *errImpactPayloadRows) Next() bool {
	if r.scanErr != nil && !r.yielded {
		r.yielded = true
		return true
	}
	return false
}

func (r *errImpactPayloadRows) Scan(...any) error { return r.scanErr }
func (r *errImpactPayloadRows) Err() error        { return r.err }
func (r *errImpactPayloadRows) Close() error      { return nil }

// TestSupplyChainImpactPayloadAndFileFoldWrapErrors pins error wrapping (%w) on
// payload-page query/scan/rows errors and unmapped file-fold fact kinds so
// retry and failure classification preserve underlying causes.
func TestSupplyChainImpactPayloadAndFileFoldWrapErrors(t *testing.T) {
	t.Parallel()

	items := []SupplyChainImpactResolvedID{{ID: "f:1", DomainFamily: string(facts.DomainFamilySupplyChain)}}

	querySentinel := errors.New("payload query failed")
	_, _, err := payloadPage(context.Background(), errImpactPayloadQueryer{queryErr: querySentinel}, items)
	if !errors.Is(err, querySentinel) {
		t.Fatalf("payload query error = %v, want wrapping %v", err, querySentinel)
	}

	scanSentinel := errors.New("payload scan failed")
	_, _, err = payloadPage(context.Background(), errImpactPayloadQueryer{scanErr: scanSentinel}, items)
	if !errors.Is(err, scanSentinel) {
		t.Fatalf("payload scan error = %v, want wrapping %v", err, scanSentinel)
	}

	rowsSentinel := errors.New("payload rows stream failed")
	_, _, err = payloadPage(context.Background(), errImpactPayloadQueryer{rowsErr: rowsSentinel}, items)
	if !errors.Is(err, rowsSentinel) {
		t.Fatalf("payload rows error = %v, want wrapping %v", err, rowsSentinel)
	}

	_, err = foldFilePageForKind(context.Background(), errImpactPayloadQueryer{}, []string{"file:1"}, "unknown.file_kind", nil, nil)
	if !errors.Is(err, facts.ErrUnknownFactDomainFamily) {
		t.Fatalf("file fold unmapped kind error = %v, want wrapping ErrUnknownFactDomainFamily", err)
	}
}

// TestLoadIdentityStreamWrapsPageErrors pins error wrapping (%w) on identity
// page query, scan, and rows errors so retry classification preserves causes.
func TestLoadIdentityStreamWrapsPageErrors(t *testing.T) {
	t.Parallel()

	filter := contractsupply.SupplyChainImpactFactFilter{SubjectDigests: []string{"sha256:a"}}
	for _, tc := range []struct {
		name  string
		query errImpactPayloadQueryer
	}{
		{name: "query", query: errImpactPayloadQueryer{queryErr: errors.New("identity query failed")}},
		{name: "scan", query: errImpactPayloadQueryer{scanErr: errors.New("identity scan failed")}},
		{name: "rows", query: errImpactPayloadQueryer{rowsErr: errors.New("identity rows failed")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sentinel := tc.query.queryErr
			if sentinel == nil {
				sentinel = tc.query.scanErr
			}
			if sentinel == nil {
				sentinel = tc.query.rowsErr
			}
			stats := &contractsupply.SupplyChainImpactActiveEvidenceLoadStats{}
			_, err := loadIdentityStream(context.Background(), tc.query, filter, stats)
			if !errors.Is(err, sentinel) {
				t.Fatalf("identity %s error = %v, want wrapping %v", tc.name, err, sentinel)
			}
		})
	}
}
