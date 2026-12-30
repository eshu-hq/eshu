// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate_test

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	scevaluate "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/findingtest"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
)

func TestBuildSupplyChainImpactFindingsUsesJSTSPackageAPIReachability(t *testing.T) {
	t.Parallel()

	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-js-reach", "CVE-2026-118501", 8.8),
		testutil.VulnerabilityAffectedPackageFact(
			"affected-js-reach",
			"CVE-2026-118501",
			"pkg:npm/@scope/vulnerable-api",
			"npm",
			"@scope/vulnerable-api",
			"1.2.3",
			"1.3.0",
		),
		testutil.PackageConsumptionFactWithChain(
			"consume-js-reach",
			"pkg:npm/@scope/vulnerable-api",
			testutil.RepositoryID,
			"1.2.3",
			[]string{"@scope/vulnerable-api"},
			1,
			true,
		),
		testutil.JSTSPackageAPIFileFact(
			"file-js-reach",
			testutil.RepositoryID,
			"src/server.ts",
			"typescript",
			[]map[string]any{{
				"name":   "default",
				"alias":  "vulnerableAPI",
				"source": "@scope/vulnerable-api",
			}},
			[]map[string]any{{
				"name":      "vulnerableAPI",
				"full_name": "vulnerableAPI.createServer",
			}},
			nil,
		),
	})

	got := findingtest.SupplyChainImpactFindingsByCVE(findings)["CVE-2026-118501"]
	findingtest.AssertSupplyChainImpactStatus(t, got, scfinding.SupplyChainImpactAffectedExact)
	if got.Confidence != "exact" {
		t.Fatalf("Confidence = %q, want exact impact confidence", got.Confidence)
	}
	if got.Reachability == nil {
		t.Fatal("Reachability = nil, want JS/TS parser envelope")
	}
	if got.Reachability.State != scfinding.SupplyChainReachabilityReachable {
		t.Fatalf("Reachability.State = %q, want reachable", got.Reachability.State)
	}
	if got.Reachability.Source != "parser_js_ts" {
		t.Fatalf("Reachability.Source = %q, want parser_js_ts", got.Reachability.Source)
	}
	if got.Reachability.Confidence != "partial" {
		t.Fatalf("Reachability.Confidence = %q, want partial", got.Reachability.Confidence)
	}
	if !testutil.StringSliceContains(got.PriorityReasonCodes, "reachable_code_evidence") {
		t.Fatalf("PriorityReasonCodes = %#v, want reachable_code_evidence", got.PriorityReasonCodes)
	}
}

func TestBuildSupplyChainImpactFindingsKeepsJSTSMissingAndAmbiguousEvidenceExplicit(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		cveID        string
		packageID    string
		packageName  string
		files        []facts.Envelope
		wantState    scfinding.SupplyChainReachabilityState
		wantEvidence string
		wantMissing  string
	}{
		{
			name:         "parser evidence exists but no matching package API identity",
			cveID:        "CVE-2026-118502",
			packageID:    "pkg:npm/vulnerable-api",
			packageName:  "vulnerable-api",
			files:        []facts.Envelope{testutil.JSTSPackageAPIFileFact("file-js-negative", testutil.RepositoryID, "src/index.js", "javascript", []map[string]any{{"name": "other", "source": "other-api"}}, nil, nil)},
			wantState:    scfinding.SupplyChainReachabilityUnknown,
			wantEvidence: "package_api_unknown",
			wantMissing:  "javascript/typescript package API evidence missing",
		},
		{
			name:        "similar unscoped import does not prove scoped package identity",
			cveID:       "CVE-2026-118503",
			packageID:   "pkg:npm/@scope/vulnerable-api",
			packageName: "@scope/vulnerable-api",
			files: []facts.Envelope{testutil.JSTSPackageAPIFileFact(
				"file-js-ambiguous",
				testutil.RepositoryID,
				"src/index.ts",
				"typescript",
				[]map[string]any{{"name": "vulnerable", "source": "vulnerable-api"}},
				nil,
				nil,
			)},
			wantState:    scfinding.SupplyChainReachabilityUnknown,
			wantEvidence: "package_api_ambiguous",
			wantMissing:  "javascript/typescript package API identity ambiguous",
		},
		{
			name:         "no parser or SCIP facts keeps missing evidence visible",
			cveID:        "CVE-2026-118504",
			packageID:    "pkg:npm/vulnerable-api",
			packageName:  "vulnerable-api",
			wantState:    scfinding.SupplyChainReachabilityMissingEvidence,
			wantEvidence: "package_api_missing_evidence",
			wantMissing:  "javascript/typescript parser or SCIP package API evidence missing",
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			envelopes := []facts.Envelope{
				testutil.VulnerabilityCVEFact("cve-"+tc.cveID, tc.cveID, 7.5),
				testutil.VulnerabilityAffectedPackageFact(
					"affected-"+tc.cveID,
					tc.cveID,
					tc.packageID,
					"npm",
					tc.packageName,
					"1.2.3",
					"1.3.0",
				),
				testutil.PackageConsumptionFactWithChain(
					"consume-"+tc.cveID,
					tc.packageID,
					testutil.RepositoryID,
					"1.2.3",
					[]string{tc.packageName},
					1,
					true,
				),
			}
			envelopes = append(envelopes, tc.files...)

			got := findingtest.SupplyChainImpactFindingsByCVE(scevaluate.BuildSupplyChainImpactFindings(envelopes))[tc.cveID]
			findingtest.AssertSupplyChainImpactStatus(t, got, scfinding.SupplyChainImpactAffectedExact)
			if got.Reachability == nil {
				t.Fatal("Reachability = nil, want JS/TS parser envelope")
			}
			if got.Reachability.State != tc.wantState {
				t.Fatalf("Reachability.State = %q, want %q", got.Reachability.State, tc.wantState)
			}
			if got.Reachability.Evidence != tc.wantEvidence {
				t.Fatalf("Reachability.Evidence = %q, want %q", got.Reachability.Evidence, tc.wantEvidence)
			}
			if !testutil.StringSliceContains(got.Reachability.MissingEvidence, tc.wantMissing) {
				t.Fatalf("Reachability.MissingEvidence = %#v, want %q", got.Reachability.MissingEvidence, tc.wantMissing)
			}
			if testutil.StringSliceContains(got.PriorityReasonCodes, "reachability_not_called") {
				t.Fatalf("PriorityReasonCodes = %#v, JS/TS parser evidence must not emit not_called", got.PriorityReasonCodes)
			}
		})
	}
}
