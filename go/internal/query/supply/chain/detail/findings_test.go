// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package detail

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract/packet"
)

type fakeContentCatalog struct {
	querycontract.ContentStore
	calls   int
	lastIDs []string
	entries []querycontract.RepositoryCatalogEntry
	err     error
}

func (f *fakeContentCatalog) MatchRepositoriesByIDs(_ context.Context, ids []string) ([]querycontract.RepositoryCatalogEntry, error) {
	f.calls++
	f.lastIDs = append([]string(nil), ids...)
	if f.err != nil {
		return nil, f.err
	}
	return f.entries, nil
}

func TestParseFindingsDetail(t *testing.T) {
	t.Parallel()

	cases := []struct {
		raw  string
		want string
		ok   bool
	}{
		{"", ModeFull, true},
		{"   ", ModeFull, true},
		{"handles", ModeHandles, true},
		{"summary", ModeSummary, true},
		{"full", ModeFull, true},
		{"compact", "", false},
		{"HANDLES", "", false},
	}
	for _, tc := range cases {
		got, ok := ParseFindingsDetail(tc.raw)
		if got != tc.want || ok != tc.ok {
			t.Errorf("ParseFindingsDetail(%q) = (%q, %v), want (%q, %v)", tc.raw, got, ok, tc.want, tc.ok)
		}
	}
}

func TestHydrateRepositoryNamesBatchesUniqueIDs(t *testing.T) {
	t.Parallel()

	cat := &fakeContentCatalog{
		entries: []querycontract.RepositoryCatalogEntry{
			{ID: "repo-1", Name: "payments", RepoSlug: "acme/payments"},
			{ID: "repo-2", ScopeID: "scope:repo-2", Name: "billing-service"},
		},
	}
	results := []packet.FindingResult{
		{FindingID: "f1", RepositoryID: "repo-1"},
		{FindingID: "f2", RepositoryID: "repo-1"},
		{FindingID: "f3", RepositoryID: "scope:repo-2"},
		{FindingID: "f4", RepositoryID: ""},
	}
	if err := HydrateRepositoryNames(context.Background(), cat, results); err != nil {
		t.Fatalf("HydrateRepositoryNames error = %v, want nil", err)
	}

	if cat.calls != 1 {
		t.Fatalf("MatchRepositoriesByIDs calls = %d, want 1", cat.calls)
	}
	if len(cat.lastIDs) != 2 {
		t.Fatalf("batched unique IDs = %v, want 2 unique IDs", cat.lastIDs)
	}
	if results[0].RepositoryName != "acme/payments" || results[1].RepositoryName != "acme/payments" {
		t.Fatalf("repo-1 names = %q, %q; want acme/payments", results[0].RepositoryName, results[1].RepositoryName)
	}
	if results[2].RepositoryName != "billing-service" {
		t.Fatalf("repo-2 name = %q, want billing-service", results[2].RepositoryName)
	}
	if results[3].RepositoryName != "" {
		t.Fatalf("empty repo_id got name %q, want empty", results[3].RepositoryName)
	}
}

func TestHydrateRepositoryNamesReturnsWrappedStoreError(t *testing.T) {
	t.Parallel()

	storeErr := errors.New("content catalog unavailable")
	cat := &fakeContentCatalog{err: storeErr}
	results := []packet.FindingResult{
		{FindingID: "f1", RepositoryID: "repo-1"},
	}
	err := HydrateRepositoryNames(context.Background(), cat, results)
	if !errors.Is(err, storeErr) {
		t.Fatalf("HydrateRepositoryNames error = %v, want wrapped %v", err, storeErr)
	}
	if results[0].RepositoryName != "" {
		t.Fatalf("RepositoryName = %q, want empty on store error", results[0].RepositoryName)
	}
}

func TestProjectFindingResultsHandlesSummaryAndFull(t *testing.T) {
	t.Parallel()

	direct := true
	heavy := packet.FindingResult{
		FindingID:        "finding-1",
		CVEID:            "CVE-2024-3094",
		AdvisoryID:       "GHSA-1111-2222-3333",
		RepositoryID:     "repo-1",
		RepositoryName:   "acme/payments",
		PackageID:        "pkg:npm/xz-utils",
		Ecosystem:        "npm",
		PackageName:      "xz-utils",
		PURL:             "pkg:npm/xz-utils@5.6.0",
		ObservedVersion:  "5.6.0",
		FixedVersion:     "5.6.2",
		Status:           "affected_exact",
		Confidence:       "high",
		CVSSScore:        10.0,
		KnownExploited:   true,
		PriorityBucket:   "critical",
		PriorityScore:    98,
		DirectDependency: &direct,
		WorkloadIDs:      []string{"wl-1"},
		Environments:     []string{"prod"},
		DependencyPath:   []string{"root", "mid", "xz-utils"},
		EvidencePath:     []string{"hop1", "hop2", "hop3"},
		EvidenceFactIDs:  []string{strings.Repeat("fact-", 80), strings.Repeat("fact2-", 80)},
		PriorityContributions: []packet.PriorityContribution{
			{ReasonCode: "kev", Input: "kev", Value: "true", Contribution: 40},
		},
		Provenance: &packet.Provenance{
			SelectedSeveritySource: "nvd",
			SelectedSeverityScore:  10.0,
			AlternateSeverities: []packet.AlternateSeverity{
				{Source: "ghsa", Score: 9.8, Vector: "CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H"},
			},
		},
		Remediation: &packet.Remediation{
			FirstPatchedVersion: "5.6.2",
			Confidence:          "exact",
			Reason:              "direct_upgrade_allowed",
		},
		RuntimeContext: &packet.RuntimeContextResult{
			TruthBasis:  "read_time_resolved",
			WorkloadIDs: []string{"wl-1"},
		},
	}

	fullOut, fullOmissions := ProjectFindingResults([]packet.FindingResult{heavy}, ModeFull)
	if len(fullOmissions) != 0 {
		t.Fatalf("full omissions = %+v, want empty", fullOmissions)
	}
	fullBytes, _ := json.Marshal(fullOut)

	handlesOut, handlesOmissions := ProjectFindingResults([]packet.FindingResult{heavy}, ModeHandles)
	handlesRows, ok := handlesOut.([]FindingHandleRow)
	if !ok || len(handlesRows) != 1 {
		t.Fatalf("handlesOut = %T (len=%d)", handlesOut, len(handlesRows))
	}
	if handlesRows[0].RepositoryName != "acme/payments" || handlesRows[0].CVEID != "CVE-2024-3094" {
		t.Fatalf("handles row = %+v", handlesRows[0])
	}
	handlesBytes, _ := json.Marshal(handlesRows[0])
	if len(handlesBytes) > 1024 {
		t.Fatalf("handles row serialized size = %d bytes, want <= 1024 bytes", len(handlesBytes))
	}
	if len(handlesOmissions) == 0 {
		t.Fatalf("expected non-empty truth.omissions for handles mode")
	}

	summaryOut, summaryOmissions := ProjectFindingResults([]packet.FindingResult{heavy}, ModeSummary)
	summaryRows, ok := summaryOut.([]FindingSummaryRow)
	if !ok || len(summaryRows) != 1 {
		t.Fatalf("summaryOut = %T", summaryOut)
	}
	summaryBytes, _ := json.Marshal(summaryOut)
	if len(summaryBytes) >= len(fullBytes) {
		t.Fatalf("summary bytes (%d) should be strictly smaller than full bytes (%d)", len(summaryBytes), len(fullBytes))
	}
	if len(summaryOmissions) == 0 {
		t.Fatalf("expected non-empty truth.omissions for summary mode")
	}
}
