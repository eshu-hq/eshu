// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package advisory

import (
	"fmt"
	"reflect"
	"slices"
	"testing"
)

const dedupCVE = "CVE-2026-1200"

// dedupWindowIDs returns one fact ID per collection window, in a deliberately
// non-sorted order so tests prove the merge sorts rather than inherits scan
// order.
func dedupWindowIDs(prefix string) []string {
	return []string{prefix + "-w3", prefix + "-w1", prefix + "-w2"}
}

func dedupOSVSource(factID string) EvidenceFactRow {
	return cov7FactRow(factID, "vulnerability.cve", `{
		"source":"osv","advisory_id":"GHSA-aaaa-bbbb-cccc","cve_id":"`+dedupCVE+`",
		"aliases":["`+dedupCVE+`"],"severity_label":"HIGH","cvss_score":7.5,
		"cvss_vector":"CVSS:3.1/AV:N","modified_at":"2026-05-01T00:00:00Z"}`)
}

func dedupOSVPackage(factID, packageID, fixed string) EvidenceFactRow {
	return cov7FactRow(factID, "vulnerability.affected_package", fmt.Sprintf(`{
		"source":"osv","advisory_id":"GHSA-aaaa-bbbb-cccc","cve_id":%q,
		"ecosystem":"npm","package_id":%q,"purl":"pkg:npm/%s",
		"affected_range":"<%s","fixed_versions":[%q]}`, dedupCVE, packageID, packageID, fixed, fixed))
}

// TestBuildEvidenceRowsMergesRepeatedSourceFacts proves OSV facts observed in
// several collection windows collapse into one source row that keeps every
// contributing fact ID, sorted and unique.
func TestBuildEvidenceRowsMergesRepeatedSourceFacts(t *testing.T) {
	t.Parallel()

	var facts []EvidenceFactRow
	for _, id := range dedupWindowIDs("src") {
		facts = append(facts, dedupOSVSource(id))
	}
	rows := BuildEvidenceRows(facts)
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(rows))
	}
	row := rows[0]
	if len(row.Sources) != 1 {
		t.Fatalf("sources = %d, want 1 merged row: %#v", len(row.Sources), row.Sources)
	}
	wantIDs := []string{"src-w1", "src-w2", "src-w3"}
	if !slices.Equal(row.Sources[0].SourceFactIDs, wantIDs) {
		t.Fatalf("source_fact_ids = %v, want %v", row.Sources[0].SourceFactIDs, wantIDs)
	}
	if !slices.Equal(row.EvidenceFactIDs, wantIDs) {
		t.Fatalf("evidence_fact_ids = %v, want all contributing ids %v", row.EvidenceFactIDs, wantIDs)
	}
}

// TestBuildEvidenceRowsKeepsDistinctSourceObservations proves a changed
// severity or modified_at stays a separate source row, and that the same
// repeated fact ID does not duplicate in source_fact_ids.
func TestBuildEvidenceRowsKeepsDistinctSourceObservations(t *testing.T) {
	t.Parallel()

	rows := BuildEvidenceRows([]EvidenceFactRow{
		dedupOSVSource("a"),
		dedupOSVSource("a"),
		cov7FactRow("b", "vulnerability.cve", `{
			"source":"osv","advisory_id":"GHSA-aaaa-bbbb-cccc","cve_id":"`+dedupCVE+`",
			"aliases":["`+dedupCVE+`"],"severity_label":"CRITICAL","cvss_score":9.8,
			"cvss_vector":"CVSS:3.1/AV:N","modified_at":"2026-06-01T00:00:00Z"}`),
	})
	if len(rows) != 1 || len(rows[0].Sources) != 2 {
		t.Fatalf("rows = %#v, want one row with two distinct source observations", rows)
	}
	for _, src := range rows[0].Sources {
		if src.SeverityLabel == "HIGH" && !slices.Equal(src.SourceFactIDs, []string{"a"}) {
			t.Fatalf("HIGH source_fact_ids = %v, want [a] with no duplicate", src.SourceFactIDs)
		}
	}
}

// TestBuildEvidenceRowsMergesRepeatedAffectedPackages proves repeated package
// facts collapse, retain the lowest contributing fact id as the handle, and
// leave distinct fixed versions apart.
func TestBuildEvidenceRowsMergesRepeatedAffectedPackages(t *testing.T) {
	t.Parallel()

	var facts []EvidenceFactRow
	for _, id := range dedupWindowIDs("pkg") {
		facts = append(facts, dedupOSVPackage(id, "left-pad", "1.3.0"))
	}
	facts = append(facts, dedupOSVPackage("pkg-other", "left-pad", "1.4.0"))
	rows := BuildEvidenceRows(facts)
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(rows))
	}
	pkgs := rows[0].AffectedPackages
	if len(pkgs) != 2 {
		t.Fatalf("affected packages = %d, want 2 (one per fixed version): %#v", len(pkgs), pkgs)
	}
	byFixed := map[string]AffectedPackage{}
	for _, pkg := range pkgs {
		byFixed[pkg.FixedVersions[0]] = pkg
	}
	if got := byFixed["1.3.0"].SourceFactID; got != "pkg-w1" {
		t.Fatalf("merged package source_fact_id = %q, want lowest contributing id pkg-w1", got)
	}
	if got := byFixed["1.4.0"].SourceFactID; got != "pkg-other" {
		t.Fatalf("distinct package source_fact_id = %q, want pkg-other", got)
	}
	for _, want := range []string{"pkg-w1", "pkg-w2", "pkg-w3", "pkg-other"} {
		if !slices.Contains(rows[0].EvidenceFactIDs, want) {
			t.Fatalf("evidence_fact_ids = %v, want %q retained", rows[0].EvidenceFactIDs, want)
		}
	}
}

// TestBuildEvidenceRowsKeepsPackagesWithDifferentRanges proves two package
// facts that differ only in their structured affected_ranges (the OSV shape,
// where affected_range is empty) are not collapsed.
func TestBuildEvidenceRowsKeepsPackagesWithDifferentRanges(t *testing.T) {
	t.Parallel()

	rows := BuildEvidenceRows([]EvidenceFactRow{
		cov7FactRow("r1", "vulnerability.affected_package", `{
			"source":"osv","advisory_id":"OSV-7","cve_id":"`+dedupCVE+`","ecosystem":"npm",
			"package_id":"pkg:npm/x","affected_ranges":[{"type":"SEMVER","introduced":"1.0.0"}]}`),
		cov7FactRow("r2", "vulnerability.affected_package", `{
			"source":"osv","advisory_id":"OSV-7","cve_id":"`+dedupCVE+`","ecosystem":"npm",
			"package_id":"pkg:npm/x","affected_ranges":[{"type":"SEMVER","introduced":"3.0.0"}]}`),
	})
	if len(rows) != 1 || len(rows[0].AffectedPackages) != 2 {
		t.Fatalf("packages = %#v, want 2 distinct range entries kept", rows[0].AffectedPackages)
	}
}

// TestBuildEvidenceRowsMergesRepeatedReferencesEPSSKEVAndProducts proves the
// remaining observation lists dedupe on their identity fields and keep
// provenance, while distinct observations survive.
func TestBuildEvidenceRowsMergesRepeatedReferencesEPSSKEVAndProducts(t *testing.T) {
	t.Parallel()

	var facts []EvidenceFactRow
	for _, id := range dedupWindowIDs("ref") {
		facts = append(facts, cov7FactRow(id, "vulnerability.reference", `{
			"source":"osv","advisory_id":"GHSA-aaaa-bbbb-cccc","cve_id":"`+dedupCVE+`",
			"reference_type":"ADVISORY","url":"https://example.test/advisory"}`))
	}
	facts = append(facts, cov7FactRow("ref-web", "vulnerability.reference", `{
		"source":"osv","advisory_id":"GHSA-aaaa-bbbb-cccc","cve_id":"`+dedupCVE+`",
		"reference_type":"WEB","url":"https://example.test/advisory"}`))
	for _, id := range dedupWindowIDs("epss") {
		facts = append(facts, cov7FactRow(id, "vulnerability.epss_score", `{
			"source":"first","cve_id":"`+dedupCVE+`","probability":"0.4",
			"percentile":"0.9","score_date":"2026-05-01"}`))
	}
	facts = append(facts, cov7FactRow("epss-new", "vulnerability.epss_score", `{
		"source":"first","cve_id":"`+dedupCVE+`","probability":"0.5",
		"percentile":"0.95","score_date":"2026-05-02"}`))
	for _, id := range dedupWindowIDs("kev") {
		facts = append(facts, cov7FactRow(id, "vulnerability.known_exploited", `{
			"source":"cisa","cve_id":"`+dedupCVE+`","date_added":"2026-04-01",
			"required_action":"patch","due_date":"2026-06-01"}`))
	}
	for _, id := range dedupWindowIDs("prod") {
		facts = append(facts, cov7FactRow(id, "vulnerability.affected_product", `{
			"source":"nvd","cve_id":"`+dedupCVE+`","criteria":"cpe:2.3:a:x",
			"match_criteria_id":"m1","vulnerable":true}`))
	}
	rows := BuildEvidenceRows(facts)
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(rows))
	}
	row := rows[0]
	if len(row.References) != 2 {
		t.Fatalf("references = %#v, want ADVISORY and WEB kept apart, repeats merged", row.References)
	}
	if len(row.EPSS) != 2 || row.EPSS[0].ScoreDate != "2026-05-01" || row.EPSS[0].FactID != "epss-w1" {
		t.Fatalf("epss = %#v, want two observations, merged one carrying lowest fact id epss-w1", row.EPSS)
	}
	if len(row.KEV) != 1 || row.KEV[0].FactID != "kev-w1" {
		t.Fatalf("kev = %#v, want one merged observation with fact id kev-w1", row.KEV)
	}
	if len(row.AffectedProducts) != 1 || row.AffectedProducts[0].SourceFactID != "prod-w1" {
		t.Fatalf("products = %#v, want one merged product with fact id prod-w1", row.AffectedProducts)
	}
	if len(row.EvidenceFactIDs) != 14 {
		t.Fatalf("evidence_fact_ids = %v, want all 14 contributing facts", row.EvidenceFactIDs)
	}
}

// TestBuildEvidenceRowsKeepsSourcesSeparate proves identical payloads from two
// different sources are not merged, and that cross-source severity
// disagreement still surfaces when each source repeats across windows.
func TestBuildEvidenceRowsKeepsSourcesSeparate(t *testing.T) {
	t.Parallel()

	var facts []EvidenceFactRow
	for _, id := range dedupWindowIDs("osv") {
		facts = append(facts, dedupOSVSource(id))
	}
	for _, id := range dedupWindowIDs("ghsa") {
		facts = append(facts, cov7FactRow(id, "vulnerability.cve", `{
			"source":"ghsa","advisory_id":"GHSA-aaaa-bbbb-cccc","cve_id":"`+dedupCVE+`",
			"aliases":["`+dedupCVE+`"],"severity_label":"LOW","cvss_score":3.1,
			"cvss_vector":"CVSS:3.1/AV:L","modified_at":"2026-05-01T00:00:00Z"}`))
		facts = append(facts, cov7FactRow(id+"-ref", "vulnerability.reference", `{
			"source":"ghsa","advisory_id":"GHSA-aaaa-bbbb-cccc","cve_id":"`+dedupCVE+`",
			"reference_type":"ADVISORY","url":"https://example.test/advisory"}`))
	}
	facts = append(facts, cov7FactRow("osv-ref", "vulnerability.reference", `{
		"source":"osv","advisory_id":"GHSA-aaaa-bbbb-cccc","cve_id":"`+dedupCVE+`",
		"reference_type":"ADVISORY","url":"https://example.test/advisory"}`))
	rows := BuildEvidenceRows(facts)
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(rows))
	}
	row := rows[0]
	if len(row.Sources) != 2 {
		t.Fatalf("sources = %#v, want one merged row per source", row.Sources)
	}
	if len(row.References) != 2 {
		t.Fatalf("references = %#v, want the same URL kept once per source", row.References)
	}
	if len(row.SourceDisagreements) != 1 || row.SourceDisagreements[0].Field != "severity" {
		t.Fatalf("disagreements = %#v, want the genuine cross-source severity split", row.SourceDisagreements)
	}
}

// TestBuildEvidenceRowsDedupIsOrderIndependent proves the merged output does
// not depend on the order facts are scanned in.
func TestBuildEvidenceRowsDedupIsOrderIndependent(t *testing.T) {
	t.Parallel()

	var facts []EvidenceFactRow
	for _, id := range dedupWindowIDs("o") {
		facts = append(facts,
			dedupOSVSource(id+"-s"),
			dedupOSVPackage(id+"-p", "left-pad", "1.3.0"),
			cov7FactRow(id+"-r", "vulnerability.reference", `{
				"source":"osv","advisory_id":"GHSA-aaaa-bbbb-cccc","cve_id":"`+dedupCVE+`",
				"reference_type":"WEB","url":"https://example.test/a"}`),
			cov7FactRow(id+"-e", "vulnerability.epss_score", `{
				"source":"first","cve_id":"`+dedupCVE+`","probability":"0.4",
				"percentile":"0.9","score_date":"2026-05-01"}`),
		)
	}
	want := BuildEvidenceRows(facts)
	reversed := slices.Clone(facts)
	slices.Reverse(reversed)
	if got := BuildEvidenceRows(reversed); !reflect.DeepEqual(got, want) {
		t.Fatalf("reversed scan order changed output:\n got %#v\nwant %#v", got, want)
	}
}

// TestHandlesProjectionAfterDedupDoesNotTruncateDistinctPackages is the
// regression for repeated windows pushing distinct packages past
// EvidenceHandlesMaxItems: ten distinct packages seen in five windows each are
// fifty raw facts but only ten handles, with no truncation flag.
func TestHandlesProjectionAfterDedupDoesNotTruncateDistinctPackages(t *testing.T) {
	t.Parallel()

	const distinct, windows = 10, 5
	var facts []EvidenceFactRow
	for w := range windows {
		for p := range distinct {
			facts = append(facts, dedupOSVPackage(
				fmt.Sprintf("w%d-p%02d", w, p), fmt.Sprintf("pkg-%02d", p), "2.0.0"))
		}
		facts = append(facts, cov7FactRow(fmt.Sprintf("w%d-ref", w), "vulnerability.reference", `{
			"source":"osv","advisory_id":"GHSA-aaaa-bbbb-cccc","cve_id":"`+dedupCVE+`",
			"reference_type":"WEB","url":"https://example.test/a"}`))
	}
	rows := BuildEvidenceRows(facts)
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(rows))
	}
	projected, _ := ProjectEvidenceRows(rows, EvidenceDetailHandles)
	handles, ok := projected.([]EvidenceHandleRow)
	if !ok || len(handles) != 1 {
		t.Fatalf("projected = %#v, want one handle row", projected)
	}
	handle := handles[0]
	if len(handle.AffectedPackages) != distinct || handle.AffectedPackagesTruncated {
		t.Fatalf("handle packages = %d truncated=%v, want %d untruncated",
			len(handle.AffectedPackages), handle.AffectedPackagesTruncated, distinct)
	}
	if len(handle.References) != 1 || handle.ReferencesTruncated {
		t.Fatalf("handle references = %#v, want one untruncated reference", handle.References)
	}
	seen := map[string]bool{}
	for _, pkg := range handle.AffectedPackages {
		if seen[pkg.PackageID] {
			t.Fatalf("package %q duplicated in handles", pkg.PackageID)
		}
		seen[pkg.PackageID] = true
	}
	wantFacts := distinct*windows + windows
	if len(handle.EvidenceFactIDs) != EvidenceHandlesMaxItems || !handle.EvidenceFactIDsTruncated {
		t.Fatalf("evidence_fact_ids = %d truncated=%v, want provenance of all %d facts capped at %d",
			len(handle.EvidenceFactIDs), handle.EvidenceFactIDsTruncated, wantFacts, EvidenceHandlesMaxItems)
	}
	if handle.EvidenceFactCount != wantFacts {
		t.Fatalf("evidence_fact_count = %d, want %d", handle.EvidenceFactCount, wantFacts)
	}
}

func TestLowestFactIDPrefersLowestNonEmpty(t *testing.T) {
	t.Parallel()

	cases := []struct{ a, b, want string }{
		{"", "", ""},
		{"", "b", "b"},
		{"a", "", "a"},
		{"a", "b", "a"},
		{"b", "a", "a"},
		{"a", "a", "a"},
	}
	for _, tc := range cases {
		got := tc.a
		keepLexicographicallyLower(&got, tc.b)
		if got != tc.want {
			t.Errorf("keepLexicographicallyLower(%q, %q) = %q, want %q", tc.a, tc.b, got, tc.want)
		}
	}
}

// TestCollapseObservationsOrdersByKeyAndMergesRepeats pins the generic helper:
// repeats fold into the first item of their group, groups come back ordered by
// key, and short inputs pass through untouched.
func TestCollapseObservationsOrdersByKeyAndMergesRepeats(t *testing.T) {
	t.Parallel()

	type item struct {
		key   string
		count int
	}
	key := func(v item) string { return v.key }
	merge := func(dst *item, src item) { dst.count += src.count }

	if got := collapseObservations([]item(nil), key, merge); got != nil {
		t.Fatalf("nil input = %#v, want nil preserved", got)
	}
	single := []item{{"x", 1}}
	if got := collapseObservations(single, key, merge); !reflect.DeepEqual(got, single) {
		t.Fatalf("single input = %#v, want unchanged", got)
	}
	got := collapseObservations([]item{{"b", 1}, {"a", 1}, {"b", 2}, {"a", 4}}, key, merge)
	want := []item{{"a", 5}, {"b", 3}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("collapsed = %#v, want %#v", got, want)
	}
}

// TestBuildEvidenceRowsMergeKeepsEmptyFactIDsOut proves a fact with a blank id
// never leaks an empty string into merged provenance.
func TestBuildEvidenceRowsMergeKeepsEmptyFactIDsOut(t *testing.T) {
	t.Parallel()

	rows := BuildEvidenceRows([]EvidenceFactRow{dedupOSVSource(""), dedupOSVSource("z")})
	if len(rows) != 1 || len(rows[0].Sources) != 1 {
		t.Fatalf("rows = %#v, want one merged source", rows)
	}
	if got := rows[0].Sources[0].SourceFactIDs; !slices.Equal(got, []string{"z"}) {
		t.Fatalf("source_fact_ids = %v, want [z]", got)
	}
}
